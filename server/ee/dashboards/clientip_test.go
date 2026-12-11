package dashboards

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The public-dashboard password lockout is keyed on auditClientIP. Trusting the
// leftmost X-Forwarded-For from anyone would let a guesser send a new value on
// every request and get a fresh attempt budget each time.
func TestAuditClientIPIgnoresSpoofedForwardedFor(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/d/some-dashboard", nil)
	r.RemoteAddr = "203.0.113.9:4242"
	r.Header.Set("X-Forwarded-For", "198.51.100.1")
	if got := auditClientIP(r); got != "203.0.113.9" {
		t.Fatalf("auditClientIP = %q, want the connection address", got)
	}
}
