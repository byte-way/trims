package postbacks

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/byte-way/trims/server/internal/events"
)

// The plan check reads the target workspace's plan and must fail closed when
// it cannot (no database here).
func TestRequirePostbacksFeatureFailsClosed(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/postbacks", nil)
	if requirePostbacksFeature(w, r, "11111111-1111-1111-1111-111111111111") {
		t.Fatal("must not pass without a plan")
	}
	if w.Code == http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
}

// postback_events is readable by every member, so the stored reason must not
// carry the postback URL (its query often holds the receiver's token) or the
// private address a host resolved to.
func TestDeliveryErrorDropsURLAndAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/pb?token=SECRET", nil)
	resp, err := outboundClient.Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatal("the SSRF guard let a loopback request through")
	}
	if got := deliveryError(err); got != "the address is private or reserved" {
		t.Fatalf("blocked address: got %q", got)
	}

	err = &url.Error{Op: "Post", URL: "https://tracker.example/pb?token=SECRET", Err: errors.New("read: connection reset by peer")}
	got := deliveryError(err)
	if strings.Contains(got, "SECRET") || strings.Contains(got, "tracker.example/pb") {
		t.Fatalf("reason carries the URL: %q", got)
	}
	if got != "Post: read: connection reset by peer" {
		t.Fatalf("got %q", got)
	}

	if _, err := http.NewRequest(http.MethodPost, "https://tracker.example/pb?token=SECRET\x7f", nil); err == nil {
		t.Fatal("expected a parse error")
	} else if got := deliveryError(err); strings.Contains(got, "SECRET") {
		t.Fatalf("parse error carries the URL: %q", got)
	}
}

// A postback is a POST of the event as JSON, signed like a webhook when the
// config has a secret.
func TestSendPostbackPostsSignedJSON(t *testing.T) {
	type request struct {
		method, event, signature string
		body                     []byte
	}
	got := make(chan request, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- request{r.Method, r.Header.Get(events.EventHeader), r.Header.Get(events.SignatureHeader), body}
	}))
	defer srv.Close()
	orig := outboundClient
	outboundClient = srv.Client() // the production client refuses loopback
	defer func() { outboundClient = orig }()

	sendPostback("ws-1", "cfg-1", srv.URL+"/pb", "shh", "sale.created", map[string]any{"saleId": "sale-1"})

	r := <-got
	if r.method != http.MethodPost || r.event != "sale.created" {
		t.Fatalf("method %q, event header %q", r.method, r.event)
	}
	if !events.VerifySignature("shh", r.body, r.signature, time.Minute) {
		t.Fatalf("signature %q does not verify", r.signature)
	}
	var sent struct {
		Event string            `json:"event"`
		Data  map[string]string `json:"data"`
	}
	if err := json.Unmarshal(r.body, &sent); err != nil || sent.Event != "sale.created" || sent.Data["saleId"] != "sale-1" {
		t.Fatalf("body %s (%v)", r.body, err)
	}
}

func TestMaskPostbackURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://tracker.example/pb?click={click_id}&token=SECRET": "https://tracker.example/…",
		"https://user:pass@tracker.example:8443/pb":                "https://tracker.example:8443/…",
		"not a url": "",
	} {
		if got := maskPostbackURL(raw); got != want {
			t.Errorf("maskPostbackURL(%q) = %q, want %q", raw, got, want)
		}
	}
}
