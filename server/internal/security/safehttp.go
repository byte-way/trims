package security

import (
	"errors"
	"net"
	"net/http"
	"syscall"
	"time"
)

// ErrBlockedAddress is returned when an outbound request targets a private,
// loopback, link-local, or otherwise reserved address. It is the SSRF guard's
// way of refusing to connect to internal infrastructure or cloud metadata.
var ErrBlockedAddress = errors.New("blocked connection to private or reserved address (SSRF guard)")

// IsUnsafeDialIP reports whether an IP must never be reached by a server-side
// request to a user-supplied URL. It covers loopback, RFC1918 private ranges,
// link-local (incl. the 169.254.169.254 cloud metadata endpoint), multicast,
// unspecified, carrier-grade NAT, and other reserved ranges.
//
// It also covers the IPv6 transition ranges, which carry an IPv4 address inside
// an IPv6 one. A gateway or relay on the path forwards to that IPv4 address, so
// an AAAA record such as 64:ff9b::a9fe:a9fe (NAT64 for 169.254.169.254) or
// 2002:7f00:1:: (6to4 for 127.0.0.1) reached internal hosts that the checks
// above refuse in their plain IPv4 form.
func IsUnsafeDialIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		switch {
		case ip4[0] == 0: // 0.0.0.0/8 "this network"; Linux connects 0.x addresses to the local host
			return true
		case ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127: // 100.64.0.0/10 CGNAT
			return true
		case ip4[0] == 192 && ip4[1] == 0 && ip4[2] == 0: // 192.0.0.0/24 IETF protocol assignments
			return true
		case ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19): // 198.18.0.0/15 benchmarking
			return true
		case ip4[0] >= 240: // 240.0.0.0/4 reserved + 255.255.255.255 broadcast
			return true
		}
		return false
	}
	ip16 := ip.To16()
	if ip16 == nil {
		return true // not a valid IP length: fail closed
	}
	// NAT64 well-known prefix (RFC 6052): the last 32 bits are the IPv4 target.
	// Judge that address rather than refusing the whole prefix, because on an
	// IPv6-only host with DNS64 every IPv4-only public site resolves into it.
	if nat64WellKnown.Contains(ip16) {
		return IsUnsafeDialIP(net.IPv4(ip16[12], ip16[13], ip16[14], ip16[15]))
	}
	for _, n := range unsafeIPv6Nets {
		if n.Contains(ip16) {
			return true
		}
	}
	return false
}

var nat64WellKnown = mustCIDR("64:ff9b::/96")

// unsafeIPv6Nets are IPv6 ranges the net.IP helpers above do not cover. No
// public website is served from them.
var unsafeIPv6Nets = []*net.IPNet{
	mustCIDR("::/96"),           // IPv4-compatible addresses (deprecated), e.g. ::127.0.0.1
	mustCIDR("::ffff:0:0:0/96"), // IPv4-translated addresses (SIIT)
	mustCIDR("64:ff9b:1::/48"),  // local-use NAT64 (RFC 8215): operator-internal by definition
	mustCIDR("2001::/32"),       // Teredo, which embeds an IPv4 server and client address
	mustCIDR("2002::/16"),       // 6to4, which embeds an IPv4 address
	mustCIDR("fec0::/10"),       // site-local (deprecated), still routed inside some networks
}

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic("security: bad CIDR " + s)
	}
	return n
}

// safeDialControl runs after DNS resolution, immediately before the socket
// connects, and receives the concrete resolved address. Rejecting here (rather
// than pre-validating the hostname) defeats DNS rebinding and redirect-to-
// internal attacks, because the IP we check is the exact IP we connect to.
func safeDialControl(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	ip := net.ParseIP(host)
	if ip == nil || IsUnsafeDialIP(ip) {
		return ErrBlockedAddress
	}
	return nil
}

// NewSafeHTTPClient returns an *http.Client hardened against SSRF for use with
// user-supplied or user-configured URLs (OG scraping, link health checks,
// webhook / workflow / postback delivery).
//
// Protections:
//   - Every dial (including each hop of a redirect chain) is validated against
//     IsUnsafeDialIP at the resolved-IP level, so DNS rebinding and
//     redirect-to-169.254.169.254 tricks are blocked.
//   - Redirects are capped at 5.
//   - No proxy is used, so the guard always sees the true destination IP.
func NewSafeHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   safeDialControl,
	}
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			return nil
		},
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           dialer.DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          50,
			MaxIdleConnsPerHost:   5,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		},
	}
}
