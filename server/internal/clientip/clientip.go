// Package clientip resolves the real client IP address of an HTTP request.
//
// It exists because several packages had grown their own copy of the
// "read X-Forwarded-For" logic, and every copy took the leftmost entry of the
// chain without checking whether the request even came from a trusted proxy.
// That is wrong in both directions:
//
//   - Proxies APPEND to X-Forwarded-For rather than replace it. Cloudflare
//     forwards a caller-supplied "X-Forwarded-For: 9.9.9.9" as
//     "9.9.9.9, <real client>", and the local reverse proxy appends its own
//     hop after that. So the leftmost value is whatever the caller chose to
//     put there, not the visitor.
//   - With no trusted-proxy check, any direct caller can set the header and
//     have it believed verbatim.
//
// The practical symptom is mislocated users: a session, audit entry or
// postback records geo for an address the visitor never had. Anything that
// injects the header (corporate proxy, some mobile carriers, privacy
// extensions, a CDN in front of the CDN) relocates real traffic even
// when no VPN is involved.
//
// Resolution order, and only when the connection came from a trusted proxy:
//
//  1. X-Trims-Client-IP, but only when X-Trims-Edge-Secret matches the
//     configured shared secret. This exists for the single-redirect edge path:
//     the frontend Worker rewrites a short link to the backend instead of
//     bouncing the browser there, and Cloudflare replaces CF-Connecting-IP on
//     a Worker subrequest with the Worker's own address. Without this the
//     visitor would be recorded as a Cloudflare datacenter IP, which also
//     trips VPN/proxy classification, since Cloudflare's ASN is in the
//     datacenter list. The secret is required because this header,
//     unlike CF-Connecting-IP, is not scrubbed by the edge.
//  2. CF-Connecting-IP: Cloudflare sets this to the address that opened the
//     connection and strips any copy supplied by the caller, so unlike XFF it
//     cannot be forged from outside.
//  3. X-Forwarded-For: walked RIGHT-TO-LEFT, skipping hops we recognise as
//     our own edge, which yields the address that connected to the
//     outermost proxy we trust.
//  4. X-Real-IP: single-value header set by nginx/Caddy.
//
// Otherwise the transport-level RemoteAddr is used, which cannot be spoofed.
package clientip

import (
	"crypto/subtle"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
)

// Headers used by the trusted edge forwarder. Exported so the deployment docs
// and tests reference the same strings the resolver does.
const (
	HeaderClientIP   = "X-Trims-Client-IP"
	HeaderEdgeSecret = "X-Trims-Edge-Secret"
)

// Settings is the trusted-proxy configuration used to resolve an IP.
type Settings struct {
	// TrustProxy reports whether forwarded headers may be honoured at all.
	TrustProxy bool
	// TrustedCIDRs lists our own proxy hops: loopback, the load balancer, the
	// Cloudflare ranges.
	TrustedCIDRs []net.IPNet
	// DevMode relaxes the source check so a loopback request may still supply
	// forwarded headers, which is how local development simulates real traffic.
	DevMode bool
	// EdgeSecret is the shared secret the frontend edge presents when it
	// forwards a visitor's address in HeaderClientIP. Empty disables the
	// header entirely, which is the safe default: an unconfigured backend
	// ignores it rather than trusting an unauthenticated claim.
	EdgeSecret string
}

// provider is read on every resolution so callers can keep configuration in
// their own struct and mutate it (config reload, tests) without re-registering.
var provider atomic.Pointer[func() Settings]

// SetProvider registers the source of trusted-proxy configuration. It should be
// called once during startup, after config is loaded. Until it is called, no
// forwarded header is trusted and RemoteAddr is always used.
func SetProvider(fn func() Settings) {
	if fn == nil {
		provider.Store(nil)
		return
	}
	provider.Store(&fn)
}

func current() Settings {
	if fn := provider.Load(); fn != nil {
		return (*fn)()
	}
	return Settings{}
}

func isTrustedIP(ip net.IP, s Settings) bool {
	if ip == nil || len(s.TrustedCIDRs) == 0 {
		return false
	}
	for i := range s.TrustedCIDRs {
		if s.TrustedCIDRs[i].Contains(ip) {
			return true
		}
	}
	return false
}

// IsTrustedSource reports whether remoteAddr ("host:port" or bare host) belongs
// to a trusted proxy.
func IsTrustedSource(remoteAddr string) bool {
	return isTrustedSource(remoteAddr, current())
}

func isTrustedSource(remoteAddr string, s Settings) bool {
	return isTrustedIP(net.ParseIP(hostOnly(remoteAddr)), s)
}

func parseForwarded(xff string, s Settings) string {
	parts := strings.Split(xff, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		candidate := strings.TrimSpace(parts[i])
		if candidate == "" {
			continue
		}
		// Some proxies append "ip:port" (or "[v6]:port"); read the address part.
		candidate = hostOnly(candidate)
		parsed := net.ParseIP(candidate)
		if parsed == nil {
			// An entry we cannot read ends the part of the chain we can vouch for.
			// Skipping it and walking on would let the decision fall to entries
			// further left, which is the part of the header the client wrote.
			return ""
		}
		// A hop we recognise as our own edge: keep walking left to find who
		// talked to it.
		if isTrustedIP(parsed, s) {
			continue
		}
		return candidate
	}
	return ""
}

// From resolves the client IP of r. It never returns a port, and returns "" for
// a nil request.
func From(r *http.Request) string {
	if r == nil {
		return ""
	}
	s := current()
	host := hostOnly(r.RemoteAddr)

	if s.TrustProxy && isTrustedSource(r.RemoteAddr, s) {
		if ip := fromHeaders(r, s); ip != "" {
			return ip
		}
	}

	// Development: a loopback caller may supply forwarded headers so local
	// testing can exercise geo and rate limiting with realistic addresses.
	if s.DevMode && isLoopbackHost(host) {
		if ip := fromHeaders(r, s); ip != "" {
			return ip
		}
	}

	return host
}

func fromHeaders(r *http.Request, s Settings) string {
	if ip := fromTrustedEdge(r, s); ip != "" {
		return ip
	}
	if cfip := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cfip != "" {
		if net.ParseIP(cfip) != nil {
			return cfip
		}
	}
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if ip := parseForwarded(xff, s); ip != "" {
			return ip
		}
	}
	if xrip := strings.TrimSpace(r.Header.Get("X-Real-IP")); xrip != "" {
		if net.ParseIP(xrip) != nil {
			return xrip
		}
	}
	return ""
}

// fromTrustedEdge returns the visitor address our own edge forwarded, or "" when
// no secret is configured, the presented secret does not match, or the value is
// not a usable address.
//
// The caller has already established that the connection came from a trusted
// proxy, so this is the second of two independent gates.
func fromTrustedEdge(r *http.Request, s Settings) string {
	if s.EdgeSecret == "" {
		return ""
	}
	presented := strings.TrimSpace(r.Header.Get(HeaderEdgeSecret))
	if presented == "" {
		return ""
	}
	// Constant time so a wrong secret cannot be recovered by timing the
	// redirect, which is a public, unauthenticated, high-volume endpoint.
	if subtle.ConstantTimeCompare([]byte(presented), []byte(s.EdgeSecret)) != 1 {
		return ""
	}
	claimed := strings.TrimSpace(r.Header.Get(HeaderClientIP))
	if claimed == "" || net.ParseIP(claimed) == nil {
		return ""
	}
	// A forwarded value that is one of our own hops tells us nothing about the
	// visitor; fall through to the normal chain rather than recording the edge.
	if isTrustedIP(net.ParseIP(claimed), s) {
		return ""
	}
	return claimed
}

func hostOnly(remoteAddr string) string {
	remoteAddr = strings.TrimSpace(remoteAddr)
	if remoteAddr == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return strings.TrimSpace(host)
	}
	return remoteAddr
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
