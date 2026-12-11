package clientip

import (
	"net/http"
	"testing"
)

// The single-redirect edge path: the frontend Worker proxies a short link to the
// backend instead of bouncing the browser to api.trims.app. Cloudflare rewrites
// CF-Connecting-IP on that subrequest to the Worker's own address, so without
// the forwarded header every click would be attributed to a Cloudflare
// datacenter IP: mislocating the visitor and tripping the VPN/proxy classifier,
// because Cloudflare's ASN is in the datacenter dataset.
const (
	edgeSecret  = "an-edge-secret-of-sufficient-length"
	workerEdgeV = "172.69.94.81" // stands in for the Worker address CF substitutes
)

func edgeSettings(t *testing.T) Settings {
	t.Helper()
	s := prodSettings(t)
	s.EdgeSecret = edgeSecret
	return s
}

func TestFrom_TrustedEdgeHeaderWinsOverSubstitutedCFConnectingIP(t *testing.T) {
	configure(t, edgeSettings(t))

	got := From(req("127.0.0.1:44321", map[string]string{
		HeaderEdgeSecret:   edgeSecret,
		HeaderClientIP:     realClient,
		"CF-Connecting-IP": workerEdgeV,
	}))
	if got != realClient {
		t.Fatalf("got %q, want %q", got, realClient)
	}
}

// Without a configured secret the header must be inert, so an unconfigured
// backend cannot be told who the visitor is by an unauthenticated caller.
func TestFrom_EdgeHeaderIgnoredWhenNoSecretConfigured(t *testing.T) {
	configure(t, prodSettings(t))

	got := From(req("127.0.0.1:44321", map[string]string{
		HeaderEdgeSecret:   edgeSecret,
		HeaderClientIP:     "9.9.9.9",
		"CF-Connecting-IP": realClient,
	}))
	if got != realClient {
		t.Fatalf("got %q, want %q", got, realClient)
	}
}

func TestFrom_EdgeHeaderIgnoredOnSecretMismatch(t *testing.T) {
	configure(t, edgeSettings(t))

	got := From(req("127.0.0.1:44321", map[string]string{
		HeaderEdgeSecret:   edgeSecret + "x",
		HeaderClientIP:     "9.9.9.9",
		"CF-Connecting-IP": realClient,
	}))
	if got == "9.9.9.9" {
		t.Fatalf("honoured a forwarded IP presented with the wrong secret")
	}
	if got != realClient {
		t.Fatalf("got %q, want %q", got, realClient)
	}
}

// The secret alone is not enough: the connection itself must still come from a
// trusted proxy. A direct caller that somehow learned the secret gets nothing.
func TestFrom_EdgeHeaderIgnoredFromUntrustedSource(t *testing.T) {
	configure(t, edgeSettings(t))

	direct := "203.0.113.7"
	got := From(req(direct+":51000", map[string]string{
		HeaderEdgeSecret: edgeSecret,
		HeaderClientIP:   "9.9.9.9",
	}))
	if got != direct {
		t.Fatalf("got %q, want %q", got, direct)
	}
}

// A garbage or proxy-shaped forwarded value must fall through to the normal
// chain rather than being recorded, or a bug at the edge would poison
// analytics with our own hop.
func TestFrom_EdgeHeaderFallsThroughOnUnusableValue(t *testing.T) {
	configure(t, edgeSettings(t))

	for _, claimed := range []string{"", "not-an-ip", cloudflareEdge} {
		got := From(req("127.0.0.1:44321", map[string]string{
			HeaderEdgeSecret:   edgeSecret,
			HeaderClientIP:     claimed,
			"CF-Connecting-IP": realClient,
		}))
		if got != realClient {
			t.Fatalf("claimed=%q: got %q, want %q", claimed, got, realClient)
		}
	}
}

// Header lookup must be case-insensitive in practice, which it is via
// http.Header canonicalisation: pinned so a rename to a non-canonical constant
// cannot quietly disable the whole path.
func TestFrom_EdgeHeaderNamesAreCanonical(t *testing.T) {
	configure(t, edgeSettings(t))

	r, _ := http.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "127.0.0.1:44321"
	r.Header["X-Trims-Edge-Secret"] = []string{edgeSecret}
	r.Header["X-Trims-Client-Ip"] = []string{realClient}

	if got := From(r); got != realClient {
		t.Fatalf("got %q, want %q", got, realClient)
	}
}
