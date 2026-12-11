package clientip

import (
	"net"
	"net/http"
	"testing"
)

// cloudflareEdge / loopback mirror the production topology: Cloudflare fronts
// api.trims.app and Caddy proxies to the app over loopback, so both appear in
// TRUSTED_PROXY_CIDRS.
const (
	cloudflareEdge  = "172.69.94.81"
	cloudflareEdge2 = "162.159.122.222"
	realClient      = "223.228.50.173"
)

func cidrs(t *testing.T, list ...string) []net.IPNet {
	t.Helper()
	out := make([]net.IPNet, 0, len(list))
	for _, c := range list {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			t.Fatalf("bad CIDR %q: %v", c, err)
		}
		out = append(out, *n)
	}
	return out
}

// configure installs settings for the duration of one test and restores the
// previous provider afterwards.
func configure(t *testing.T, s Settings) {
	t.Helper()
	prev := provider.Load()
	t.Cleanup(func() { provider.Store(prev) })
	SetProvider(func() Settings { return s })
}

func prodSettings(t *testing.T) Settings {
	t.Helper()
	return Settings{
		TrustProxy:   true,
		TrustedCIDRs: cidrs(t, "127.0.0.0/8", "172.64.0.0/13", "162.158.0.0/15"),
	}
}

func req(remoteAddr string, headers map[string]string) *http.Request {
	r, _ := http.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = remoteAddr
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

// The production bug: Caddy has no trusted_proxies, so it discards
// Cloudflare's X-Forwarded-For and replaces it with the Cloudflare edge IP.
// Reading XFF then yields a Cloudflare datacenter address, which geo-resolves
// to whichever city that PoP sits in (Marseille, Mumbai, ...). CF-Connecting-IP
// still carries the visitor, so it must win.
func TestFrom_PrefersCFConnectingIPOverCloudflareOnlyXFF(t *testing.T) {
	configure(t, prodSettings(t))

	got := From(req("127.0.0.1:44321", map[string]string{
		"CF-Connecting-IP": realClient,
		"X-Forwarded-For":  cloudflareEdge,
	}))
	if got != realClient {
		t.Fatalf("got %q, want the visitor %q", got, realClient)
	}
}

// Without CF-Connecting-IP, a chain made up entirely of our own proxies must
// not leak a proxy address as the visitor.
func TestFrom_NeverReturnsATrustedProxyAddress(t *testing.T) {
	configure(t, prodSettings(t))

	got := From(req("127.0.0.1:44321", map[string]string{
		"X-Forwarded-For": cloudflareEdge + ", " + cloudflareEdge2,
	}))
	for _, bad := range []string{cloudflareEdge, cloudflareEdge2} {
		if got == bad {
			t.Fatalf("returned proxy hop %q as the client IP", got)
		}
	}
}

// A well-formed chain: the visitor, then the hops that carried the request.
func TestFrom_WalksChainRightToLeft(t *testing.T) {
	configure(t, prodSettings(t))

	got := From(req("127.0.0.1:44321", map[string]string{
		"X-Forwarded-For": realClient + ", " + cloudflareEdge,
	}))
	if got != realClient {
		t.Fatalf("got %q, want %q", got, realClient)
	}
}

// A caller-supplied X-Forwarded-For is prepended by Cloudflare, so the leftmost
// entry is attacker-controlled. Taking it would let anyone choose the location
// recorded against them and rotate their rate-limit bucket.
func TestFrom_IgnoresSpoofedLeftmostEntry(t *testing.T) {
	configure(t, prodSettings(t))

	spoof := "9.9.9.9"
	got := From(req("127.0.0.1:44321", map[string]string{
		"X-Forwarded-For": spoof + ", " + realClient + ", " + cloudflareEdge,
	}))
	if got == spoof {
		t.Fatalf("trusted the spoofed leftmost entry %q", spoof)
	}
	if got != realClient {
		t.Fatalf("got %q, want %q", got, realClient)
	}
}

// Requests that did not arrive through a trusted proxy must fall back to the
// transport address, which cannot be forged.
func TestFrom_IgnoresHeadersFromUntrustedSource(t *testing.T) {
	configure(t, prodSettings(t))

	direct := "203.0.113.7"
	got := From(req(direct+":51000", map[string]string{
		"CF-Connecting-IP": "9.9.9.9",
		"X-Forwarded-For":  "9.9.9.9",
		"X-Real-IP":        "9.9.9.9",
	}))
	if got != direct {
		t.Fatalf("got %q, want the transport address %q", got, direct)
	}
}

// With no provider registered (before config load) nothing may be trusted.
func TestFrom_UnconfiguredTrustsNothing(t *testing.T) {
	prev := provider.Load()
	t.Cleanup(func() { provider.Store(prev) })
	SetProvider(nil)

	direct := "203.0.113.9"
	got := From(req(direct+":1234", map[string]string{"X-Forwarded-For": "9.9.9.9"}))
	if got != direct {
		t.Fatalf("got %q, want %q", got, direct)
	}
}

func TestFrom_XRealIPUsedWhenChainUnusable(t *testing.T) {
	configure(t, prodSettings(t))

	got := From(req("127.0.0.1:44321", map[string]string{
		"X-Forwarded-For": "not-an-ip",
		"X-Real-IP":       realClient,
	}))
	if got != realClient {
		t.Fatalf("got %q, want %q", got, realClient)
	}
}

// Development runs without a proxy in front, so a loopback caller may supply
// forwarded headers to exercise geo and rate limiting locally.
func TestFrom_DevModeAllowsLoopbackHeaders(t *testing.T) {
	configure(t, Settings{DevMode: true})

	got := From(req("127.0.0.1:5000", map[string]string{"X-Forwarded-For": realClient}))
	if got != realClient {
		t.Fatalf("got %q, want %q", got, realClient)
	}
}

func TestFrom_StripsPortAndHandlesIPv6(t *testing.T) {
	configure(t, prodSettings(t))

	if got := From(req("[2401:4900:56f7:f4de::1]:9999", nil)); got != "2401:4900:56f7:f4de::1" {
		t.Fatalf("IPv6 host not extracted, got %q", got)
	}
	if got := From(nil); got != "" {
		t.Fatalf("nil request should yield empty, got %q", got)
	}
}
