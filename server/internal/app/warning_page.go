package app

import (
	"net/http"
	"net/url"
	"strings"

	"go.uber.org/zap"
)

// warningPageURL builds the /warning interstitial URL with an encoded query
// string, so a destination's own '?', '&' and '=' cannot bleed into the page's
// parameters. The values are signed (warning_page_sig.go), so the page only
// shows a destination and reason this server put there.
func warningPageURL(code, destURL string, threats []string) string {
	code = strings.TrimSpace(code)
	destURL = strings.TrimSpace(destURL)
	reason := strings.TrimSpace(strings.Join(threats, ","))
	q := url.Values{}
	q.Set("code", code)
	q.Set("url", destURL)
	if reason != "" {
		q.Set("reason", reason)
	}
	if sig := warningPageSig(code, destURL, reason); sig != "" {
		q.Set(warningSigParam, sig)
	}
	return "/warning?" + q.Encode()
}

// maliciousWarningPageHandler shows an interstitial for a flagged destination.
// Every value arrives in the query string, so none is trusted:
//
//   - "code" must be a well-formed alias (aliasRegex), or the visitor goes home.
//   - "reason" is length-clamped and rendered as escaped text.
//   - "url" is escaped text, and becomes a "Proceed anyway" link only after
//     passing validateRedirectURL, so the page is never an open redirect.
//
// Rendering goes through html/template (htmlpages.go).
func maliciousWarningPageHandler(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" || !aliasRegex.MatchString(code) || len(code) > maxAliasLength {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}

	originalURL := strings.TrimSpace(r.URL.Query().Get("url"))
	reason := strings.TrimSpace(r.URL.Query().Get("reason"))
	// Only values this server signed are shown. Anything else, a hand-made link
	// pointing at someone's own site with their own text, gets the generic
	// warning with no destination, no reason and no way through.
	if !validWarningPageSig(code, originalURL, reason, r.URL.Query().Get(warningSigParam)) {
		originalURL, reason = "", ""
	}
	if len(reason) > maxWarningReasonLength {
		reason = reason[:maxWarningReasonLength]
	}

	// Two decisions about the destination:
	//
	//  1. Display: it is echoed only when it is a valid http(s) URL. This check is
	//     looser than validateRedirectURL on purpose, because a blocklisted or
	//     private-IP destination is what the visitor needs to see.
	//  2. Clickability: the bypass link appears only for a destination that passes
	//     validateRedirectURL.
	displayURL := ""
	if originalURL != "" && isDisplayableHTTPURL(originalURL) {
		displayURL = originalURL
	}
	proceedURL := ""
	if originalURL != "" {
		if validated, err := validateRedirectURL(originalURL); err == nil {
			proceedURL = validated
		} else {
			// zap.L() rather than the package logger: this handler is reachable
			// unauthenticated and must not nil-deref if it runs before
			// initLogger() has wired up the global.
			zap.L().Warn("warning page received an unvalidatable destination",
				zap.String("code", code), zap.Error(err))
		}
	}

	renderWarningPage(w, displayURL, proceedURL, reason)
}

// isDisplayableHTTPURL reports whether raw is a syntactically valid http(s) URL
// with a host. Used to decide whether a destination is worth echoing back to the
// user on the interstitial.
func isDisplayableHTTPURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	return (scheme == "http" || scheme == "https") && parsed.Host != ""
}
