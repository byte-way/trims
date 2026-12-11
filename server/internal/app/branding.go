package app

import (
	"context"
	"encoding/json"
	htmlpkg "html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/security"
)

//  Hostname validation

// hostnameRegex accepts standard DNS labels: letters/digits/hyphens, at least
// two label segments, no leading/trailing dashes, max 253 chars total.
// Rejects: protocols, paths, IPs, single-label ("localhost"), trailing dots.
var hostnameRegex = regexp.MustCompile(`^(?i)([a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// isValidHostname returns true if s looks like a plausibly real DNS hostname:
// at least two labels, only DNS-legal characters, and no protocol prefix.
// This is strict: the goal is to catch typos in the settings UI
// before they reach the DB, not to fully validate DNS resolvability.
func isValidHostname(s string) bool {
	h := strings.TrimSpace(strings.ToLower(s))
	if h == "" || len(h) > 253 {
		return false
	}
	// Common paste artifacts.
	if strings.Contains(h, "://") || strings.ContainsAny(h, "/ \t\r\n") {
		return false
	}
	return hostnameRegex.MatchString(h)
}

//  SSRF-safe HTTP client for outbound favicon fetches

// safeOutboundClient is used for server-initiated fetches to user-provided
// hosts (favicon detection). It refuses to connect to anything that resolves
// to a private, loopback, link-local, or otherwise non-public IP, preventing
// SSRF against internal metadata endpoints, databases, etc.
var safeOutboundClient = &http.Client{
	Timeout: 4 * time.Second,
	Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(ips) == 0 {
				return nil, err
			}
			for _, ip := range ips {
				if isBlockedIP(ip.IP) {
					return nil, &net.OpError{Op: "dial", Err: &net.AddrError{Err: "blocked IP for SSRF safety", Addr: ip.IP.String()}}
				}
			}
			// Dial the first public IP directly (short timeout).
			d := net.Dialer{Timeout: 2 * time.Second}
			return d.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
		},
		DisableKeepAlives:     true,
		ResponseHeaderTimeout: 3 * time.Second,
		MaxIdleConns:          1,
	},
	// Cap redirects and re-validate the destination on every hop. The
	// DialContext handles IP blocking, but rejecting non-http(s) schemes here
	// stops nastier tricks like a 302 to file:// or gopher://.
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return http.ErrUseLastResponse
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return http.ErrUseLastResponse
		}
		return nil
	},
}

// isBlockedIP returns true if ip is in a range we consider non-public and
// therefore unsafe to fetch from server-side (SSRF hardening).
//
// It defers to security.IsUnsafeDialIP so this client refuses exactly what the
// shared SSRF-safe client refuses. The local list it replaced missed CGNAT
// (100.64.0.0/10, where some clouds put their metadata service), 0.0.0.0/8,
// the benchmarking and reserved IPv4 ranges, and the IPv6 transition ranges.
func isBlockedIP(ip net.IP) bool {
	return security.IsUnsafeDialIP(ip)
}

// faviconDetectPerMinute caps favicon lookups per signed-in user. Each call
// makes up to three outbound requests to a host the caller chooses, so without
// a cap the endpoint lends the server's bandwidth to anyone with an account.
const faviconDetectPerMinute = 20

//  Favicon detection endpoint

// faviconDetectHandler resolves the best-guess favicon URL for a user's
// domain. Route: POST /api/branding/favicon-detect
// Body: { "domain": "acme.com" }  OR  { "url": "https://acme.com/anything" }
//
// Strategy (in order):
//  1. GET https://<host>/favicon.ico, if 200 with an image content-type, use it.
//  2. GET https://<host>/, parse <link rel="icon" href="…"> from HTML, resolve
//     to absolute URL, verify it's an image.
//  3. Fallback: return Google's public favicon service URL. It always returns
//     *something* (even a generic globe), so the frontend can show a preview.
//
// All fetches go through safeOutboundClient so an attacker can't ask the
// server to hit internal endpoints.
func faviconDetectHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	uid, _ := r.Context().Value(auth.UserIDKey).(string)
	if uid == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	if !redisRateLimit(r.Context(), "favicon-detect:"+uid, faviconDetectPerMinute, time.Minute) {
		w.Header().Set("Retry-After", "60")
		errorResponse(w, "Too many favicon lookups, try again in a minute", http.StatusTooManyRequests)
		return
	}

	var req struct {
		Domain string `json:"domain"`
		URL    string `json:"url"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 2048)).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	host := extractHost(req.Domain, req.URL)
	if host == "" {
		errorResponse(w, "A valid domain is required (e.g. acme.com).", 400)
		return
	}
	if !isValidHostname(host) {
		errorResponse(w, "That domain doesn't look valid: try something like acme.com.", 400)
		return
	}

	base := "https://" + host

	// 1. Direct /favicon.ico.
	if u := fetchFaviconAt(base + "/favicon.ico"); u != "" {
		jsonResponse(w, map[string]any{
			"favicon_url": u,
			"source":      "direct",
		}, 200)
		return
	}

	// 2. Scrape <link rel="icon"> from the homepage HTML.
	if u := scrapeFavicon(base); u != "" {
		if verifyIsImage(u) {
			jsonResponse(w, map[string]any{
				"favicon_url": u,
				"source":      "scrape",
			}, 200)
			return
		}
	}

	// 3. Google favicon service fallback. Always returns something.
	jsonResponse(w, map[string]any{
		"favicon_url": "https://www.google.com/s2/favicons?domain=" + url.QueryEscape(host) + "&sz=64",
		"source":      "google",
	}, 200)
}

// extractHost accepts either a bare "acme.com", a URL "https://acme.com/x",
// or an over-eager paste "https://acme.com/" and returns the bare host.
func extractHost(domain, urlStr string) string {
	s := strings.TrimSpace(domain)
	if s == "" {
		s = strings.TrimSpace(urlStr)
	}
	if s == "" {
		return ""
	}
	// If it looks like a URL, parse it; otherwise treat as raw host.
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		s = u.Hostname()
	}
	s = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
	// Strip any accidental path/port that snuck through.
	if i := strings.IndexAny(s, "/:"); i >= 0 {
		s = s[:i]
	}
	return s
}

// fetchFaviconAt does a GET on the URL and returns the URL if it responds with
// 200 + an image content type. Uses the SSRF-safe client. Returns "" on any
// failure (network, non-200, non-image, oversize).
func fetchFaviconAt(rawURL string) string {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "TrimsFaviconDetect/1.0 (+https://trims.app)")
	req.Header.Set("Accept", "image/*")
	resp, err := safeOutboundClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return ""
	}
	ct := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(strings.ToLower(ct), "image/") {
		return ""
	}
	// Read a few KB to detect content type from bytes, in case the server
	// mislabels it: this catches HTML error pages served with image/* mime.
	head, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if len(head) == 0 {
		return ""
	}
	sniff := http.DetectContentType(head)
	if !strings.HasPrefix(sniff, "image/") && sniff != "application/octet-stream" {
		return ""
	}
	return rawURL
}

// verifyIsImage does a lightweight HEAD-like fetch on the URL to confirm it
// really responds with image bytes. Used for URLs extracted from HTML.
func verifyIsImage(rawURL string) bool {
	return fetchFaviconAt(rawURL) != ""
}

// linkIconRegex extracts the href from <link rel="…icon…" href="…"> tags.
// It's tolerant of attribute order and quoting. We use a regex
// (not a full HTML parser): this runs on every settings save and doesn't need
// perfect fidelity to a spec-compliant parser.
var linkIconRegex = regexp.MustCompile(`(?is)<link[^>]+rel\s*=\s*['"]([^'"]*icon[^'"]*)['"][^>]*>`)
var hrefRegex = regexp.MustCompile(`(?is)href\s*=\s*['"]([^'"]+)['"]`)

// scrapeFavicon fetches base (e.g. "https://acme.com") and returns the URL of
// the first <link rel="icon"> tag it finds, resolved to an absolute URL.
// Returns "" if the site is unreachable, doesn't return HTML, or has no link.
func scrapeFavicon(base string) string {
	req, err := http.NewRequest(http.MethodGet, base+"/", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "TrimsFaviconDetect/1.0 (+https://trims.app)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	resp, err := safeOutboundClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return ""
	}
	if ct := strings.ToLower(resp.Header.Get("Content-Type")); !strings.Contains(ct, "html") {
		return ""
	}
	// Read at most 256 KB of HTML: favicon links appear early in <head>.
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return ""
	}

	// Score matches so we prefer larger icons (apple-touch-icon > icon).
	type candidate struct {
		href string
		rank int
	}
	best := candidate{}
	for _, m := range linkIconRegex.FindAllSubmatch(body, -1) {
		relAttr := strings.ToLower(string(m[1]))
		hrefMatch := hrefRegex.FindSubmatch(m[0])
		if len(hrefMatch) < 2 {
			continue
		}
		href := htmlpkg.UnescapeString(strings.TrimSpace(string(hrefMatch[1])))
		if href == "" {
			continue
		}
		rank := 1
		switch {
		case strings.Contains(relAttr, "apple-touch"):
			rank = 4
		case strings.Contains(relAttr, "mask-icon"):
			rank = 2
		case strings.Contains(relAttr, "shortcut"):
			rank = 2
		}
		if rank > best.rank {
			best = candidate{href: href, rank: rank}
		}
	}
	if best.href == "" {
		return ""
	}

	// Resolve relative URLs against the base.
	baseURL, _ := url.Parse(base + "/")
	ref, err := url.Parse(best.href)
	if err != nil {
		return ""
	}
	abs := baseURL.ResolveReference(ref).String()
	// Only http(s) are acceptable: reject data:, javascript:, etc.
	if !strings.HasPrefix(abs, "http://") && !strings.HasPrefix(abs, "https://") {
		return ""
	}
	return abs
}
