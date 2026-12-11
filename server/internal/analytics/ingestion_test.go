package analytics

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSessionIDFromRequestUsesCookie(t *testing.T) {
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(&http.Cookie{Name: "trims_sid", Value: "cookie-session-id"})

	got := SessionIDFromRequest("203.0.113.10", req)
	if got != "cookie-session-id" {
		t.Fatalf("expected cookie session id, got %q", got)
	}
}

func TestSessionIDFromRequestDeterministicWithoutCookie(t *testing.T) {
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	a := SessionIDFromRequest("203.0.113.10", req)
	b := SessionIDFromRequest("203.0.113.10", req)
	if a != b {
		t.Fatalf("expected deterministic fallback session ID for identical request fingerprints within the same time window")
	}
	c := SessionIDFromRequest("203.0.113.11", req)
	if c == a {
		t.Fatalf("expected fallback session IDs to differ for different clients")
	}
}

func TestIsLikelyDarkSocial(t *testing.T) {
	if isLikelyDarkSocial("https://example.com", "cross-site", "WhatsApp/2.24", false) {
		t.Fatalf("expected request with referer to not be dark social")
	}
	if !isLikelyDarkSocial("", "cross-site", "WhatsApp/2.24", false) {
		t.Fatalf("expected messaging-app no-referer request to be dark social")
	}
	if isLikelyDarkSocial("", "cross-site", "curl/8.0", false) {
		t.Fatalf("expected unknown source to not be dark social")
	}
}
