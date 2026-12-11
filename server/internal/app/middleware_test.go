package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/byte-way/trims/server/internal/security"
	"github.com/redis/go-redis/v9"
)

// /internal/ gating still holds after the refactor

func TestInternalPrefixStillGated(t *testing.T) {
	original := cfg
	t.Cleanup(func() { cfg = original })
	cfg.TrustedProxyCIDRs = nil

	remote := httptest.NewRequest(http.MethodGet, "/internal/tls-check?domain=x.test", nil)
	remote.RemoteAddr = "198.51.100.20:1234"
	if isInternalCallerAllowed(remote) {
		t.Fatalf("remote callers must not reach /internal/")
	}
}

// The bot rate counter is keyed on the salted IP hash, never the raw address.
func TestBotRateCounterStoresNoRawIP(t *testing.T) {
	mr := miniredis.RunT(t)
	withCacheClient(t, redis.NewClient(&redis.Options{Addr: mr.Addr()}))

	r := httptest.NewRequest("GET", "/abc", nil)
	r.RemoteAddr = "203.0.113.7:51234"
	ip := getClientIP(r)
	enqueueAnalyticsWithSecurity("abc1234", r)

	want := "trims:bot:rate:" + security.HashIPForSpam(ip, cfg.IPSalt)
	deadline := time.Now().Add(2 * time.Second)
	for !mr.Exists(want) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !mr.Exists(want) {
		t.Fatalf("expected the hashed counter key %q, keys: %v", want, mr.Keys())
	}
	for _, k := range mr.Keys() {
		if strings.Contains(k, ip) {
			t.Fatalf("a Redis key holds the raw IP: %q", k)
		}
	}
}

// Rate-limit key must not be client-controlled

func TestRateLimitKeyIgnoresClientHeaders(t *testing.T) {
	original := cfg
	t.Cleanup(func() { cfg = original })
	cfg.IPSalt = "test-salt"
	cfg.TrustedProxy = false

	newReq := func(ua, lang string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
		r.RemoteAddr = "198.51.100.7:5555"
		r.Header.Set("User-Agent", ua)
		r.Header.Set("Accept-Language", lang)
		return r
	}

	a := requestRateLimitKey(newReq("Mozilla/5.0", "en"))
	b := requestRateLimitKey(newReq("curl/8.0 rotated", "fr"))
	if a != b {
		t.Fatalf("rate-limit key changed with client headers (%s vs %s); an attacker could rotate into a fresh bucket", a, b)
	}

	other := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	other.RemoteAddr = "203.0.113.9:5555"
	if requestRateLimitKey(other) == a {
		t.Fatalf("rate-limit key did not change with the client IP")
	}
}

// CSRF exemption must not honour Referer

func TestCSRFOriginExemptionIgnoresReferer(t *testing.T) {
	original := cfg
	t.Cleanup(func() { cfg = original })
	cfg.BaseURL = "https://app.example.com"
	cfg.CORSOrigins = []string{"https://app.example.com"}

	// Referer alone must not qualify for the CSRF exemption.
	r := httptest.NewRequest(http.MethodPost, "/api/links", nil)
	r.Header.Set("Referer", "https://app.example.com/dashboard")
	if isTrustedCSRFOrigin(r) {
		t.Fatalf("Referer must not grant a CSRF exemption")
	}

	// A genuine Origin still does.
	r2 := httptest.NewRequest(http.MethodPost, "/api/links", nil)
	r2.Header.Set("Origin", "https://app.example.com")
	if !isTrustedCSRFOrigin(r2) {
		t.Fatalf("same-origin Origin header should be trusted")
	}

	// A foreign Origin never does.
	r3 := httptest.NewRequest(http.MethodPost, "/api/links", nil)
	r3.Header.Set("Origin", "https://evil.example.com")
	if isTrustedCSRFOrigin(r3) {
		t.Fatalf("foreign origin must not be trusted")
	}
}

// /internal/ must be loopback-only

func TestInternalPrefixRestrictedToLocalCallers(t *testing.T) {
	original := cfg
	t.Cleanup(func() { cfg = original })
	cfg.TrustedProxyCIDRs = nil

	// Caddy's on-demand TLS "ask": straight to the listener, Host 127.0.0.1:8080.
	local := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/internal/tls-check?domain=x.test", nil)
	local.RemoteAddr = "127.0.0.1:4444"
	if !isInternalCallerAllowed(local) {
		t.Fatalf("direct local caller should be allowed")
	}

	// A public request proxied by Caddy is also loopback at the TCP level. It must
	// not count as local: this is how /metrics and /internal were reachable from
	// the internet.
	proxied := httptest.NewRequest(http.MethodGet, "https://api.trims.app/internal/tls-check?domain=x.test", nil)
	proxied.RemoteAddr = "127.0.0.1:4444"
	proxied.Header.Set("X-Forwarded-For", "198.51.100.7")
	if isInternalCallerAllowed(proxied) {
		t.Fatalf("a request proxied from the internet must not reach /internal")
	}
	noHeaders := httptest.NewRequest(http.MethodGet, "https://api.trims.app/metrics", nil)
	noHeaders.RemoteAddr = "127.0.0.1:4444"
	if isDirectLocalRequest(noHeaders) {
		t.Fatalf("a public Host must not count as a direct local request")
	}

	remote := httptest.NewRequest(http.MethodGet, "/internal/tls-check?domain=x.test", nil)
	remote.RemoteAddr = "203.0.113.10:4444"
	if isInternalCallerAllowed(remote) {
		t.Fatalf("remote caller must not reach the /internal prefix")
	}
}

// Body limits must match the upload handlers

func TestMaxBodyBytesForPath(t *testing.T) {
	if got := maxBodyBytesForPath("/api/links/import"); got != csvImportMaxBytes {
		t.Errorf("CSV import limit = %d, want %d", got, csvImportMaxBytes)
	}
	if got := maxBodyBytesForPath("/api/users/me"); got != uploadMaxBodyBytes {
		t.Errorf("avatar upload limit = %d, want %d", got, uploadMaxBodyBytes)
	}
	if got := maxBodyBytesForPath("/api/links"); got != defaultMaxBodyBytes {
		t.Errorf("default limit = %d, want %d", got, defaultMaxBodyBytes)
	}
}

// Request ID sanitisation

func TestSanitizeRequestID(t *testing.T) {
	if got := sanitizeRequestID("abc-123_x.y"); got != "abc-123_x.y" {
		t.Errorf("valid id was altered: %q", got)
	}
	if got := sanitizeRequestID("bad\r\nX-Injected: 1"); strings.ContainsAny(got, "\r\n:") {
		t.Errorf("header-injection characters survived: %q", got)
	}
	if got := sanitizeRequestID(strings.Repeat("a", 200)); len(got) > 64 {
		t.Errorf("id was not length-capped: %d chars", len(got))
	}
}
