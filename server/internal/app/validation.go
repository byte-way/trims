package app

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/security"
)

func hostMatchesDomainList(host string, candidates []string) bool {
	lowerHost := strings.ToLower(strings.TrimSpace(host))
	for _, raw := range candidates {
		candidate := strings.ToLower(strings.TrimSpace(raw))
		if candidate == "" {
			continue
		}
		if lowerHost == candidate || strings.HasSuffix(lowerHost, "."+candidate) {
			return true
		}
	}
	return false
}

// isUnsafeRedirectIP reports whether a destination IP is one no link may point
// at. nil means "not an IP literal" and is not unsafe by itself.
//
// It uses the same list as the server-side dial guard. The local list missed
// CGNAT, 0.0.0.0/8, the reserved IPv4 ranges and the IPv6 transition ranges, so
// A/B, rotation, device, geo and expired URLs (which do not also go through
// links.ValidateURL) accepted destinations the main URL field refused.
func isUnsafeRedirectIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	return security.IsUnsafeDialIP(ip)
}

// hostEndsInNumber reports whether a host's last label is all decimal digits or a
// 0x-prefixed hex number, which the URL standard browsers follow treats as an IPv4
// address rather than a domain name.
func hostEndsInNumber(host string) bool {
	labels := strings.Split(strings.TrimRight(host, "."), ".")
	last := strings.ToLower(labels[len(labels)-1])
	if last == "" {
		return false
	}
	if strings.HasPrefix(last, "0x") {
		last = last[2:]
		for _, c := range last {
			if !strings.ContainsRune("0123456789abcdef", c) {
				return false
			}
		}
		return true
	}
	for _, c := range last {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func validateRedirectURL(rawURL string) (string, error) {
	return validateRedirectURLWithOptions(context.Background(), rawURL, false)
}

func validateRedirectURLForCreate(ctx context.Context, rawURL string) (string, error) {
	return validateRedirectURLWithOptions(ctx, rawURL, true)
}

func validateRedirectURLWithOptions(ctx context.Context, rawURL string, resolveDNS bool) (string, error) {
	if rawURL == "" {
		return "", fmt.Errorf("empty URL")
	}

	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid URL: %w", err)
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("invalid URL scheme: %s", parsed.Scheme)
	}
	if parsed.Host == "" {
		return "", fmt.Errorf("URL must have a host")
	}

	host := parsed.Hostname()
	// A trailing dot names the same host ("localhost." is localhost), so it is
	// stripped before the suffix checks below and the domain blocklist.
	lowerHost := strings.TrimRight(strings.ToLower(strings.TrimSpace(host)), ".")
	if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost") || strings.HasSuffix(lowerHost, ".local") || strings.HasSuffix(lowerHost, ".internal") {
		return "", fmt.Errorf("redirects to local or internal hosts are not allowed")
	}
	// Browsers read a host whose last label is a number as an IPv4 address, in any
	// of several spellings (127.1, 2130706433, 0x7f000001, 0177.0.0.1). net.ParseIP
	// knows only the dotted-quad form, so those skipped the private-address check
	// below. No public domain ends in a numeric label, so refuse any such host that
	// is not a plain dotted quad.
	if net.ParseIP(host) == nil && hostEndsInNumber(lowerHost) {
		return "", fmt.Errorf("redirects to non-standard IP address forms are not allowed")
	}
	if hostMatchesDomainList(lowerHost, cfg.RedirectDomainBlacklist) {
		return "", fmt.Errorf("redirect destination is blocked")
	}
	if cfg.RedirectWhitelistOnly && !hostMatchesDomainList(lowerHost, cfg.RedirectDomainAllowlist) {
		return "", fmt.Errorf("redirect destination is not on the safe allowlist")
	}

	if ip := net.ParseIP(host); isUnsafeRedirectIP(ip) {
		return "", fmt.Errorf("redirects to private IPs are not allowed")
	}

	if resolveDNS {
		lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		ips, err := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
		if err != nil {
			return "", fmt.Errorf("failed to verify redirect host")
		}
		for _, ip := range ips {
			if isUnsafeRedirectIP(ip.IP) {
				return "", fmt.Errorf("redirect resolves to a private or unsafe IP")
			}
		}
	}

	return parsed.String(), nil
}

var aliasRegex = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// brandColorRe is the only brand color form stored: #RRGGBB, the value the
// settings page's color picker sends and the public dashboard accepts.
var brandColorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// reservedAliasSegments are the single-path segments the platform itself owns, so a
// short link can never be created on one.
//
// The edge decides routing from a separate list: RESERVED_SEGMENTS in
// web/src/lib/shortlink-routes.ts. Anything in that list is served as an app page and
// never looked up as a short code, so an alias on it could be created but never resolve
// (/blog serves the blog page forever).
//
// The two lists must therefore agree, and TestReservedAliasesCoverFrontendRoutes reads
// the TypeScript file and fails if the frontend gains a route this does not reserve.
//
// Entries below that are not frontend routes: infrastructure and well-known paths the
// origin answers itself. Some can never match aliasRegex anyway (it rejects dots), and
// the 3-character minimum already excludes "d" and "s"; both are kept so the list reads
// as the complete set of things that are not available.
var reservedAliasSegments = []string{
	// Marketing and static pages
	"about", "admin", "api-reference", "blog", "careers", "contact", "docs",
	"features", "gdpr", "invite", "onboarding", "pricing", "privacy",
	// "products" is the prefix the marketing site serves product pages from, starting with
	// /products/link-in-bio, which the middleware rewrites /bio to for unauthenticated
	// visitors. Reserved here because a link aliased "products" would be created happily and
	// then never resolve, the frontend owning that path.
	"products",
	"refunds", "security", "terms",
	// Auth
	"2fa-recover", "forgot-password", "login", "magic-link", "register",
	"reset-password", "signup", "verify-2fa", "verify-email",
	// Dashboard
	"analytics", "api-tokens", "attribution", "audit-logs", "billing", "bio", "campaigns",
	"connect", "conversions", "customers", "dashboard", "dashboards", "embed", "help",
	"integrations", "links", "notifications", "pixels", "qr", "reports", "settings",
	"team", "webhooks", "workflows",
	// Share, interstitials and infrastructure
	"api", "assets", "auth", "cdn-cgi", "d", "health", "link", "metrics",
	"password", "s", "warning", "_next", "_vercel",
	"favicon.ico", "manifest.json", "robots.txt", "sw.js",
}

var reservedAliases = func() map[string]struct{} {
	m := make(map[string]struct{}, len(reservedAliasSegments))
	for _, s := range reservedAliasSegments {
		m[strings.ToLower(s)] = struct{}{}
	}
	return m
}()

// validateAlias checks a user-supplied slug.
//
// onPlatformDomain narrows the reserved-word check to where it applies. The
// platform host serves marketing and dashboard pages, so those segments are taken.
// A customer's own domain serves nothing but their short links, so "blog" is a
// perfectly good alias there and refusing it would be an arbitrary restriction on
// something they pay for.
func validateAlias(alias string, onPlatformDomain bool) error {
	if len(alias) < 3 || len(alias) > 50 {
		return fmt.Errorf("custom code must be 3-50 characters")
	}
	if !aliasRegex.MatchString(alias) {
		return fmt.Errorf("custom code can only contain letters, numbers, hyphens, and underscores")
	}
	if onPlatformDomain {
		if _, taken := reservedAliases[strings.ToLower(alias)]; taken {
			return fmt.Errorf("'%s' is reserved for a Trims page and cannot be used as a link", alias)
		}
	}
	return nil
}
