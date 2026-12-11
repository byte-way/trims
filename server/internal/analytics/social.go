package analytics

import (
	"regexp"
	"strings"
)

// SocialReferrerHosts is the single list of social-network hosts. The "Social"
// analytics filter (SQL) and the report channel classifier (Go) both read it.
//
// Matching is on the referrer's host: exactly the entry, or a subdomain of it
// (m.facebook.com, l.instagram.com). The previous ILIKE '%t.co%' matched every
// URL containing "t.co" anywhere: microsoft.com, reddit.com/r/t.co..., and
// '%x.com%' matched box.com and fedex.com.
var SocialReferrerHosts = []string{
	"t.co", "x.com", "twitter.com",
	"facebook.com", "fb.com",
	"instagram.com",
	"linkedin.com", "lnkd.in",
	"reddit.com",
	"pinterest.com",
	"tiktok.com",
	"youtube.com", "youtu.be",
	"threads.net",
}

var referrerSchemeRe = regexp.MustCompile(`^[a-z][a-z0-9+.-]*://`)

// ReferrerHost reduces a referer value to its lower-cased host (scheme, path,
// query, port and a leading "www." removed), mirroring ReferrerHostSQL. Empty
// input gives "".
func ReferrerHost(ref string) string {
	h := strings.ToLower(strings.TrimSpace(ref))
	if h == "" {
		return ""
	}
	h = referrerSchemeRe.ReplaceAllString(h, "")
	if i := strings.IndexAny(h, "/?#"); i >= 0 {
		h = h[:i]
	}
	if i := strings.LastIndexByte(h, ':'); i >= 0 {
		if port := h[i+1:]; port != "" && strings.Trim(port, "0123456789") == "" {
			h = h[:i]
		}
	}
	if at := strings.LastIndexByte(h, '@'); at >= 0 {
		h = h[at+1:]
	}
	h = strings.TrimPrefix(h, "www.")
	return strings.TrimSuffix(h, ".")
}

// IsSocialHost reports whether host (already reduced by ReferrerHost) is one of
// SocialReferrerHosts or a subdomain of one.
func IsSocialHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return false
	}
	for _, s := range SocialReferrerHosts {
		if host == s || strings.HasSuffix(host, "."+s) {
			return true
		}
	}
	return false
}

// IsSocialReferrer is IsSocialHost(ReferrerHost(ref)).
func IsSocialReferrer(ref string) bool { return IsSocialHost(ReferrerHost(ref)) }

// SocialReferrerSQL is the SQL predicate equivalent of IsSocialReferrer for a
// referer column. The host expression is ReferrerHostSQL's; entries are
// constants from SocialReferrerHosts (no user input).
func SocialReferrerSQL(col string) string {
	host := `regexp_replace(regexp_replace(regexp_replace(regexp_replace(lower(COALESCE(` + col +
		`, '')), '^[a-z][a-z0-9+.-]*://', ''), '[/?#].*$', ''), ':[0-9]+$', ''), '^www\.', '')`
	quoted := make([]string, 0, len(SocialReferrerHosts))
	escaped := make([]string, 0, len(SocialReferrerHosts))
	for _, s := range SocialReferrerHosts {
		quoted = append(quoted, "'"+s+"'")
		escaped = append(escaped, strings.ReplaceAll(s, ".", `\.`))
	}
	return "(" + host + " = ANY(ARRAY[" + strings.Join(quoted, ",") + "]) OR " +
		host + " ~ '\\.(" + strings.Join(escaped, "|") + ")$')"
}
