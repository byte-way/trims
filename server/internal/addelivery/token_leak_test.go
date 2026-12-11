package addelivery

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

const leakTestToken = "EAAGleakTestTOKEN0123456789"

// failingTransport fails every request the way a DNS failure or reset does,
// which net/http reports as a *url.Error carrying the full request URL.
type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("read: connection reset by peer")
}

// The Meta token is in the request URL, so transport errors must not carry that
// URL into last_error / last_response, the /test response or the logs.
func TestMetaSendErrorsDoNotContainToken(t *testing.T) {
	orig := metaClient
	metaClient = &http.Client{Timeout: 5 * time.Second, Transport: failingTransport{}}
	t.Cleanup(func() { metaClient = orig })

	ev := ConversionEvent{EventID: "evt_1", EventType: "lead", EventName: "Lead", Email: "a@b.com"}
	for _, pixel := range []string{"PIXEL1", "PIXEL\n1"} { // a newline makes url.Parse fail
		err := MetaSender{}.Send(context.Background(),
			Destination{ID: "d1", AccountID: pixel, AccessToken: leakTestToken}, ev)
		if err == nil {
			t.Fatalf("pixel %q: expected an error", pixel)
		}
		if strings.Contains(err.Error(), leakTestToken) {
			t.Fatalf("pixel %q: error leaks the access token: %v", pixel, err)
		}
		if IsPermanent(err) {
			t.Fatalf("pixel %q: a transport error must stay retryable: %v", pixel, err)
		}
	}
}

func TestMetaSpendErrorsDoNotContainToken(t *testing.T) {
	orig := spendClient
	spendClient = &http.Client{Timeout: 5 * time.Second, Transport: failingTransport{}}
	t.Cleanup(func() { spendClient = orig })

	_, err := fetchMetaSpend(context.Background(),
		Destination{ID: "d1", AdAccountID: "123", AccessToken: leakTestToken},
		time.Now().Add(-24*time.Hour), time.Now())
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), leakTestToken) {
		t.Fatalf("spend sync error leaks the access token: %v", err)
	}
}

func TestWithoutRequestURLKeepsCause(t *testing.T) {
	_, err := http.NewRequest(http.MethodGet, "https://graph.facebook.com/v19.0/x\n/events?access_token="+leakTestToken, nil)
	if err == nil || !strings.Contains(err.Error(), leakTestToken) {
		t.Fatalf("precondition: net/url errors print the URL, got %v", err)
	}
	clean := withoutRequestURL(err)
	if strings.Contains(clean.Error(), leakTestToken) {
		t.Fatalf("token still present: %v", clean)
	}
	if !strings.Contains(clean.Error(), "invalid control character") {
		t.Fatalf("cause dropped: %v", clean)
	}
	plain := errors.New("x")
	if withoutRequestURL(plain) != plain {
		t.Fatal("non-url errors must pass through")
	}
}
