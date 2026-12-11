package urlintel

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"strings"
)

// Local domain blocklists
//
// Loads plain-text domain lists into a hash set that answers membership in
// nanoseconds with no allocation and no network call. The same shape
// as ipintel's cidrSet: read a third-party list from disk, skip junk lines rather
// than failing the whole load, and expose a cheap membership probe.
//
// The reference datasets are the malware-filter project's domain lists, both
// rebuilt twice a day:
//
//	urlhaus-filter-domains-online.txt   malware distribution (CC0, from abuse.ch)
//	phishing-filter-domains.txt         phishing (cc by-sa 4.0, from OpenPhish,
//	                                    IPThreat and PhishTank)
//
// Any equivalent list works; nothing here is provider-specific.
//
// # Why local lists rather than an API
//
// Google's free Safe Browsing API is licensed for NON-COMMERCIAL use only. TRIMS
// sells subscriptions, so it does not qualify: the commercial equivalent is the
// paid Web Risk API. Beyond licensing, a per-URL metered call is the wrong shape
// for a product whose core operation is resolving URLs, and it would put a network
// round trip on the redirect path.
//
// The trade-off: these lists are reactive. They contain URLs somebody has
// already reported, so a phishing page registered an hour ago will not be in them.
// This is a strong always-on baseline, not an equivalent to Safe Browsing's
// Chrome-fed coverage of brand-new threats.
type domainSet struct {
	hosts  map[string]struct{}
	source string // file path, for diagnostics
}

func (s *domainSet) loaded() bool { return s != nil && len(s.hosts) > 0 }

func (s *domainSet) Len() int {
	if s == nil {
		return 0
	}
	return len(s.hosts)
}

// contains reports whether host, or any of its parent domains, is listed.
//
// The parent walk is the point: blocklists list `evil.com`, and abuse arrives as
// `login-verify.evil.com`. Matching only the exact host would miss every
// subdomain an attacker can mint for free.
//
// It stops before the final label, so a malformed list entry of `com` cannot
// blackhole the internet. An IP literal is matched exactly: walking "parents" of
// an address is meaningless.
func (s *domainSet) contains(host string) (string, bool) {
	if !s.loaded() || host == "" {
		return "", false
	}
	if net.ParseIP(host) != nil {
		if _, ok := s.hosts[host]; ok {
			return host, true
		}
		return "", false
	}
	// Walk right to left: a.b.c -> a.b.c, b.c
	candidate := host
	for {
		if _, ok := s.hosts[candidate]; ok {
			return candidate, true
		}
		i := strings.IndexByte(candidate, '.')
		if i < 0 {
			return "", false
		}
		rest := candidate[i+1:]
		// Require at least two labels remaining, so we never test a bare TLD.
		if strings.IndexByte(rest, '.') < 0 {
			return "", false
		}
		candidate = rest
	}
}

// loadDomainSet reads a domain list from disk.
//
// Accepts both bare-domain lists ("evil.com") and hosts-file format
// ("0.0.0.0 evil.com"), because the upstream projects publish both and picking the
// wrong file otherwise yields an empty set. Comments and blank lines are
// skipped; so is anything that cannot be a hostname.
func loadDomainSet(path string) (*domainSet, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	set := &domainSet{hosts: make(map[string]struct{}, 1024), source: path}

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == '!' || line[0] == ';' {
			continue
		}
		// Strip trailing inline comments.
		if i := strings.IndexAny(line, "#!"); i > 0 {
			line = strings.TrimSpace(line[:i])
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		// Hosts format: "0.0.0.0 evil.com" / "127.0.0.1 evil.com".
		token := fields[0]
		if len(fields) >= 2 && net.ParseIP(fields[0]) != nil {
			token = fields[1]
		}
		host := normalizeHost(token)
		if host == "" {
			continue
		}
		set.hosts[host] = struct{}{}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if !set.loaded() {
		return nil, fmt.Errorf("%s contained no usable domains", path)
	}
	return set, nil
}

// normalizeHost reduces a hostname to the form used as a map key, and rejects
// anything that is not plausibly a host.
//
// Rejection matters as much as normalisation: without it, a list that changes
// format (a header line, a URL instead of a domain) quietly loads garbage keys
// that never match, and the blocklist appears to work while blocking nothing.
func normalizeHost(raw string) string {
	h := strings.ToLower(strings.TrimSpace(raw))
	h = strings.TrimPrefix(h, "*.")
	h = strings.TrimSuffix(h, ".") // fully-qualified trailing dot
	if h == "" || len(h) > 253 {
		return ""
	}
	// A bare IP is a legitimate entry; these lists include them.
	if net.ParseIP(h) != nil {
		return h
	}
	// Strip a port if present.
	if i := strings.LastIndexByte(h, ':'); i > 0 {
		if _, err := net.LookupPort("tcp", h[i+1:]); err == nil {
			h = h[:i]
		}
	}
	// Must look like a domain: at least one dot, and only host characters.
	if strings.IndexByte(h, '.') < 0 {
		return ""
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '.', c == '-', c == '_':
		default:
			return ""
		}
	}
	// Reject empty labels ("a..b", ".a", "a.").
	for _, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 {
			return ""
		}
	}
	return h
}
