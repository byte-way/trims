package webhooks

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A refused private address must not echo the IP the host resolved to. The
// test server listens on loopback, which the SSRF guard refuses, so this goes
// through the real client and checks that errors.Is sees the guard's error
// under net/http's wrapping.
func TestHumanizeWebhookErrorBlockedAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/hook", nil)
	resp, err := testClient.Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatal("the SSRF guard let a loopback request through")
	}
	got := humanizeWebhookError(err)
	if got != "the address is private or reserved" {
		t.Fatalf("got %q", got)
	}
	if strings.Contains(got, "127.0.0.1") {
		t.Fatalf("message names the address: %q", got)
	}
	// Other errors keep their own reasons.
	if got := humanizeWebhookError(errors.New("dial tcp 203.0.113.9:443: connect: connection refused")); got != "no server is listening at that address" {
		t.Fatalf("connection refused: got %q", got)
	}
}

func TestValidWebhookURL(t *testing.T) {
	for u, want := range map[string]bool{
		"https://example.com/hook":         true,
		"https://user:token@example.com/h": true,
		"http://localhost:3000/hook":       true,
		"http://example.com/hook":          false,
		"http://localhost.evil.example/h":  false, // passed the old prefix check
		"http://localhost@evil.example/h":  false, // so did this one
		"ftp://example.com/":               false,
		"https://":                         false,
		"not a url":                        false,
	} {
		if got := validWebhookURL(u); got != want {
			t.Errorf("validWebhookURL(%q) = %v, want %v", u, got, want)
		}
	}
}

// The plan check must fail closed when the plan cannot be read (no database here).
func TestRequireWebhooksFeatureFailsClosed(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/webhooks", nil)
	if requireWebhooksFeature(w, r, "11111111-1111-1111-1111-111111111111") {
		t.Fatal("must not pass without a plan")
	}
	if w.Code == http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
}

func TestMaskWebhookURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://hooks.slack.com/services/T000/B000/XXXXSECRET": "https://hooks.slack.com/…",
		"https://discord.com/api/webhooks/123/token":            "https://discord.com/…",
		"not a url": "",
	} {
		if got := maskWebhookURL(raw); got != want {
			t.Errorf("maskWebhookURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

// Rows written by an integration install need admin on the generic webhook
// endpoints; plain user webhooks keep the editor rule.
func TestIsIntegrationReceiver(t *testing.T) {
	for receiver, want := range map[string]bool{
		"":        false,
		"user":    false,
		"slack":   true,
		"zapier":  true,
		"make":    true,
		"segment": true,
		"discord": true,
	} {
		if got := isIntegrationReceiver(receiver); got != want {
			t.Errorf("isIntegrationReceiver(%q) = %v, want %v", receiver, got, want)
		}
	}
}
