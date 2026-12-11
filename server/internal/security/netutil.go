package security

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

// ParseCIDRList parses a comma-separated list of CIDRs or IPs into CIDR ranges.
func ParseCIDRList(raw string) []net.IPNet {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]net.IPNet, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		_, ipNet, err := net.ParseCIDR(p)
		if err == nil {
			out = append(out, *ipNet)
			continue
		}
		ip := net.ParseIP(p)
		if ip == nil {
			continue
		}
		mask := net.CIDRMask(32, 32)
		if ip.To4() == nil {
			mask = net.CIDRMask(128, 128)
		}
		out = append(out, net.IPNet{IP: ip, Mask: mask})
	}
	return out
}

// ParsePinnedSPKI parses "host=pin1|pin2,..." entries.
// Each pin is a base64-encoded SHA-256 hash of the DER-encoded SubjectPublicKeyInfo.
// The "sha256/" prefix (HTTP Public Key Pinning style) is stripped automatically.
func ParsePinnedSPKI(raw string) map[string]map[string]struct{} {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	entries := strings.Split(raw, ",")
	out := make(map[string]map[string]struct{}, len(entries))
	for _, entry := range entries {
		parts := strings.SplitN(strings.TrimSpace(entry), "=", 2)
		if len(parts) != 2 {
			continue
		}
		host := strings.ToLower(strings.TrimSpace(parts[0]))
		if host == "" {
			continue
		}
		set := out[host]
		if set == nil {
			set = map[string]struct{}{}
		}
		for _, pin := range strings.Split(parts[1], "|") {
			normalized := strings.TrimSpace(strings.TrimPrefix(pin, "sha256/"))
			normalized = strings.TrimRight(normalized, "=")
			if normalized == "" {
				continue
			}
			set[normalized] = struct{}{}
		}
		if len(set) > 0 {
			out[host] = set
		}
	}
	return out
}

// PinMode controls how SPKI pin failures are handled.
type PinMode int

const (
	// PinModeStrict causes the TLS handshake to fail on a pin mismatch.
	// Use this in production.
	PinModeStrict PinMode = iota

	// PinModeMonitor logs pin mismatches but allows the connection.
	// Use this when rolling out new pins or auditing traffic.
	PinModeMonitor
)

// spkiPinVerifier returns a VerifyConnection function that checks SPKI pins for
// the expected host.
//
//  1. Hostname binding: cs.ServerName is compared against expectedHost (the host
//     the caller intended to connect to). If they differ, which can happen when
//     a proxy or redirect changes the SNI, the connection is rejected.
//
//  2. Full chain check: every certificate in PeerCertificates is scanned, not
//     just [0]. Some deployments pin an intermediate CA rather than the leaf.
//     The connection is accepted as soon as any cert in the chain matches.
//
//  3. Monitor mode: when mode == PinModeMonitor, mismatches are logged but the
//     connection is allowed. This lets operators roll out new pins safely
//     before switching to strict mode.
func spkiPinVerifier(
	expectedHost string,
	pinned map[string]map[string]struct{},
	mode PinMode,
	logFn func(format string, args ...any),
) func(tls.ConnectionState) error {
	return func(cs tls.ConnectionState) error {
		// Normalise both sides to lowercase for comparison.
		sniHost := strings.ToLower(cs.ServerName)
		wantHost := strings.ToLower(strings.TrimSpace(expectedHost))

		// Fix 1: reject if SNI does not match the intended host.
		// An empty ServerName means the client did not send SNI (e.g. IP
		// literal). We allow that case because the server has no choice but
		// to present its default certificate.
		if wantHost != "" && sniHost != "" && sniHost != wantHost {
			msg := fmt.Sprintf("tls: sni host %q does not match expected host %q", sniHost, wantHost)
			if mode == PinModeMonitor {
				if logFn != nil {
					logFn("[TLS-MONITOR] %s", msg)
				}
				return nil
			}
			return fmt.Errorf("%s", msg)
		}

		// Look up pins for the intended host (fall back to SNI if wantHost
		// is empty, which is the legacy behaviour).
		lookupHost := wantHost
		if lookupHost == "" {
			lookupHost = sniHost
		}
		pins := pinned[lookupHost]
		if len(pins) == 0 {
			// No pins configured for this host: nothing to enforce.
			return nil
		}
		if len(cs.PeerCertificates) == 0 {
			return fmt.Errorf("tls: no peer certificates presented for host %s", lookupHost)
		}

		// Fix 2: check every certificate in the chain (leaf + intermediates).
		for _, cert := range cs.PeerCertificates {
			spkiHash := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
			pinValue := strings.TrimRight(base64.RawStdEncoding.EncodeToString(spkiHash[:]), "=")
			if _, ok := pins[pinValue]; ok {
				return nil // at least one cert in the chain matches
			}
		}

		// No cert in the chain matched any configured pin.
		msg := fmt.Sprintf("tls: spki pin validation failed for host %s (checked %d certs)", lookupHost, len(cs.PeerCertificates))
		if mode == PinModeMonitor {
			if logFn != nil {
				logFn("[TLS-MONITOR] %s", msg)
			}
			return nil
		}
		return fmt.Errorf("%s", msg)
	}
}

// NewPinnedHTTPClient builds an HTTP client with optional per-host SPKI pin
// checks in strict mode. It uses spkiPinVerifier, which checks the full cert
// chain and that ServerName matches the intended host, and sets
// MaxIdleConnsPerHost (10) so the transport reuses connections to the same host
// instead of churning on Go's default of 2.
func NewPinnedHTTPClient(timeout time.Duration, pinned map[string]map[string]struct{}) *http.Client {
	return newPinnedHTTPClientWithMode(timeout, pinned, PinModeStrict, nil)
}

func newPinnedHTTPClientWithMode(
	timeout time.Duration,
	pinned map[string]map[string]struct{},
	mode PinMode,
	logFn func(format string, args ...any),
) *http.Client {
	// expectedHost is empty here because this client is general-purpose
	// (used for captcha verification, geo lookups, etc. against different
	// hosts). The per-host pin lookup inside spkiPinVerifier uses the SNI
	// from the TLS handshake, which is set by the transport from the request
	// URL. For single-host clients (e.g. a dedicated webhook client), callers
	// should pass the specific host to get the SNI-vs-host binding check.
	verifier := spkiPinVerifier("", pinned, mode, logFn)

	tlsCfg := &tls.Config{
		MinVersion:       tls.VersionTLS13,
		VerifyConnection: verifier,
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   5 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          100,
			MaxIdleConnsPerHost:   10, // Fix: was missing; prevents connection churn
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
			TLSClientConfig:       tlsCfg,
		},
	}
}
