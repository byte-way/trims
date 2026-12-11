package addelivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The permanent/transient split decides whether a failed delivery retries or
// dead-letters. Getting it wrong is expensive in both directions: retrying a
// permanent failure burns the queue forever on a call that can't succeed, and
// dead-lettering a transient one drops a real conversion. So it is tested
// against the exact HTTP statuses Meta returns.
func TestMetaSendClassifiesFailures(t *testing.T) {
	cases := []struct {
		status        int
		body          string
		wantErr       bool
		wantPermanent bool
	}{
		{200, `{"events_received":1}`, false, false},
		{401, `{"error":{"message":"bad token"}}`, true, true}, // never succeeds until token fixed
		{403, `{"error":{"message":"no perm"}}`, true, true},
		{400, `{"error":{"message":"bad pixel"}}`, true, true},  // malformed, permanent for this event
		{429, `{"error":{"message":"slow down"}}`, true, false}, // rate limited, retry
		{500, `{"error":{"message":"oops"}}`, true, false},      // meta-side, retry
		{503, `{"error":{"message":"down"}}`, true, false},
	}

	for _, c := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Confirm the event id and value are in the payload.
			b, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(b), "evt_123") {
				t.Errorf("status %d: event_id missing from payload: %s", c.status, b)
			}
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		// Point the shared client at the test server by overriding the URL builder is
		// not possible without a seam, so drive Send through a wrapper that swaps the
		// graph host. Simplest seam: a custom client with a RoundTripper that rewrites
		// the request URL to the test server.
		orig := metaClient
		metaClient = &http.Client{
			Timeout:   5 * time.Second,
			Transport: rewriteHost{to: srv.URL},
		}

		err := MetaSender{}.Send(context.Background(),
			Destination{ID: "d1", AccountID: "PIXEL1", AccessToken: "tok"},
			ConversionEvent{EventID: "evt_123", EventType: "sale", EventName: "Purchase",
				AmountMinor: 4900, Currency: "usd", Email: "a@b.com"})

		metaClient = orig
		srv.Close()

		if c.wantErr && err == nil {
			t.Errorf("status %d: expected error, got nil", c.status)
		}
		if !c.wantErr && err != nil {
			t.Errorf("status %d: expected success, got %v", c.status, err)
		}
		if got := IsPermanent(err); got != c.wantPermanent {
			t.Errorf("status %d: IsPermanent=%v want %v (err=%v)", c.status, got, c.wantPermanent, err)
		}
	}
}

// rewriteHost sends every request to the test server instead of graph.facebook.com,
// preserving the path and body so the payload assertions still run.
type rewriteHost struct{ to string }

func (rh rewriteHost) RoundTrip(req *http.Request) (*http.Response, error) {
	u, _ := req.URL.Parse(rh.to)
	req.URL.Scheme = u.Scheme
	req.URL.Host = u.Host
	return http.DefaultTransport.RoundTrip(req)
}

// An event Meta cannot match (no email, no ip, no cookies) must be a permanent
// failure, not a retry loop: there is nothing to send it with, and retrying changes
// nothing. It also must never reach the network.
func TestMetaSendRejectsUnmatchableEventWithoutSending(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(200)
	}))
	defer srv.Close()
	orig := metaClient
	metaClient = &http.Client{Transport: rewriteHost{to: srv.URL}}
	defer func() { metaClient = orig }()

	err := MetaSender{}.Send(context.Background(),
		Destination{ID: "d1", AccountID: "PIXEL1", AccessToken: "tok"},
		ConversionEvent{EventID: "evt_1", EventType: "lead", EventName: "Lead"})

	if err == nil || !IsPermanent(err) {
		t.Fatalf("an unmatchable event must fail permanently, got %v", err)
	}
	if called {
		t.Error("must not call Meta for an event with no user data")
	}
}

// A missing token or pixel id is permanent and must not hit the network.
func TestMetaSendRequiresCredentials(t *testing.T) {
	for _, d := range []Destination{
		{ID: "d", AccountID: "PIXEL1", AccessToken: ""},
		{ID: "d", AccountID: "", AccessToken: "tok"},
	} {
		err := MetaSender{}.Send(context.Background(), d,
			ConversionEvent{EventID: "e", EventName: "Lead", Email: "a@b.com"})
		if err == nil || !IsPermanent(err) {
			t.Errorf("missing credential must be permanent, got %v", err)
		}
	}
}

// The email that reaches Meta must be the SHA-256 of the normalised address, never
// the address itself. This is a privacy guarantee, so it is asserted on the wire.
func TestMetaHashesEmailOnTheWire(t *testing.T) {
	var seen string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = string(b)
		w.WriteHeader(200)
	}))
	defer srv.Close()
	orig := metaClient
	metaClient = &http.Client{Transport: rewriteHost{to: srv.URL}}
	defer func() { metaClient = orig }()

	_ = MetaSender{}.Send(context.Background(),
		Destination{ID: "d", AccountID: "P", AccessToken: "tok"},
		ConversionEvent{EventID: "e", EventType: "sale", EventName: "Purchase",
			AmountMinor: 100, Currency: "usd", Email: "Person@Example.com "})

	if strings.Contains(strings.ToLower(seen), "person@example.com") {
		t.Fatal("raw email must never be sent to Meta")
	}
	want := sha256.Sum256([]byte("person@example.com"))
	if !strings.Contains(seen, hex.EncodeToString(want[:])) {
		t.Errorf("expected hashed email in payload, got: %s", seen)
	}
	// Value must be in major units (dollars), not cents.
	var parsed map[string]any
	_ = json.Unmarshal([]byte(seen), &parsed)
	data := parsed["data"].([]any)[0].(map[string]any)
	cd, _ := data["custom_data"].(map[string]any)
	if cd == nil || cd["value"].(float64) != 1.0 {
		t.Errorf("expected value 1.00 (100 cents), got %v", cd)
	}
}

func TestHashEmailNormalises(t *testing.T) {
	a := hashEmail("  Foo@Bar.com ")
	b := hashEmail("foo@bar.com")
	if a == "" || a != b {
		t.Errorf("hash should normalise case/space: %q vs %q", a, b)
	}
	if hashEmail("not-an-email") != "" {
		t.Error("a non-email must hash to empty so the field is omitted")
	}
}

// Backoff must be monotonic and bounded, or retries either stampede or never end.
func TestBackoffIsIncreasingAndBounded(t *testing.T) {
	prev := time.Duration(0)
	for a := 1; a <= 8; a++ {
		d := backoff(a)
		if d < prev {
			t.Errorf("backoff decreased at attempt %d: %v < %v", a, d, prev)
		}
		if d > 6*time.Hour {
			t.Errorf("backoff exceeded ceiling at attempt %d: %v", a, d)
		}
		prev = d
	}
}
