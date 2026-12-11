package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Stored fallback URLs (expired / not-found) are re-validated before use.
func TestRedirectToStoredFallback(t *testing.T) {
	resetRedirectPolicy(t)
	str := func(s string) *string { return &s }

	rec := httptest.NewRecorder()
	if !redirectToStoredFallback(rec, httptest.NewRequest(http.MethodGet, "/abc", nil), str(" https://example.com/landing "), true) {
		t.Fatal("a valid fallback URL should redirect")
	}
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "https://example.com/landing" {
		t.Fatalf("got %d Location=%q", rec.Code, rec.Header().Get("Location"))
	}

	for _, bad := range []*string{
		nil, str(""), str("   "),
		str("javascript:alert(document.domain)"),
		str("data:text/html,<script>alert(1)</script>"),
		str("/relative/path"),
		str("//evil.example/"),
		str("http://169.254.169.254/latest/meta-data/"),
		str("http://2130706433/"),
		str("http://localhost./admin"),
	} {
		rec := httptest.NewRecorder()
		if redirectToStoredFallback(rec, httptest.NewRequest(http.MethodGet, "/abc", nil), bad, false) {
			v := "<nil>"
			if bad != nil {
				v = *bad
			}
			t.Errorf("fallback %q must not be followed (got %d, Location=%q)", v, rec.Code, rec.Header().Get("Location"))
		}
	}
}

// A/B, rotation and PATCH destinations are scanned on save, honouring the
// link's own scan setting and the deployment switch.
func TestDestinationFlagged(t *testing.T) {
	stubDeviceChecks(t, map[string]bool{"https://phish.example/": true})
	if !destinationFlagged(t.Context(), "https://phish.example/", true) {
		t.Error("a flagged URL on a scanned link must be refused")
	}
	if destinationFlagged(t.Context(), "https://ok.example/", true) {
		t.Error("a clean URL must pass")
	}
	if destinationFlagged(t.Context(), "https://phish.example/", false) {
		t.Error("a link with scanning switched off is not scanned")
	}
	t.Setenv("SAFE_BROWSING_ENABLED", "false")
	if destinationFlagged(t.Context(), "https://phish.example/", true) {
		t.Error("the deployment switch turns scanning off")
	}
}

// A dead short link answers 404 in place, not a 302 to the frontend's
// /link/not-found. A client that does not follow redirects (how "does this path
// 404?" is probed, and how agent crawlers read a response) sees only the first
// response, so its status is the contract pinned here.
func TestLinkNotFound_PlatformAnswers404InPlace(t *testing.T) {
	rec := httptest.NewRecorder()
	serveLinkNotFound(rec, httptest.NewRequest(http.MethodGet, "/nope", nil), "", "nope")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Fatalf("must not redirect, got Location %q", loc)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type = %q, want text/html", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "doesn&#39;t exist") {
		t.Errorf("body does not explain the miss: %q", body)
	}
	// The attempted alias is what makes the page useful rather than generic.
	if !strings.Contains(body, "nope") {
		t.Errorf("body does not name the attempted alias: %q", body)
	}
}

// The body has to give a machine somewhere to go next, which is the difference
// between a bare 404 and a recoverable one.
func TestLinkNotFound_PlatformBodyOffersRecoveryRoutes(t *testing.T) {
	rec := httptest.NewRecorder()
	serveLinkNotFound(rec, httptest.NewRequest(http.MethodGet, "/nope", nil), "", "nope")

	body := rec.Body.String()
	for _, want := range []string{"/docs", "/sitemap.xml", "/llms.txt"} {
		if !strings.Contains(body, want) {
			t.Errorf("body is missing recovery route %q", want)
		}
	}
}

// Same URL, markdown representation, for a caller that asked for one.
func TestLinkNotFound_NegotiatesMarkdown(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/nope", nil)
	req.Header.Set("Accept", "text/markdown")
	rec := httptest.NewRecorder()
	serveLinkNotFound(rec, req, "", "nope")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/markdown") {
		t.Fatalf("Content-Type = %q, want text/markdown", ct)
	}
	body := rec.Body.String()
	if !strings.HasPrefix(body, "# ") {
		t.Errorf("markdown body should open with a heading: %q", body)
	}
	if !strings.Contains(body, "`/nope`") {
		t.Errorf("markdown body should name the alias in a code span: %q", body)
	}
	for _, want := range []string{"openapi.json", "sitemap.xml", "llms.txt"} {
		if !strings.Contains(body, want) {
			t.Errorf("markdown body is missing recovery route %q", want)
		}
	}
	// Without Vary, a shared cache can serve this markdown to a browser.
	if v := rec.Header().Get("Vary"); !strings.Contains(strings.ToLower(v), "accept") {
		t.Errorf("Vary = %q, must include Accept", v)
	}
}

// Control for the test above: a browser's Accept must still get HTML. This is the
// half that a strings.Contains check on the header would get wrong.
func TestLinkNotFound_BrowserAcceptStillGetsHTML(t *testing.T) {
	for _, accept := range []string{
		"text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"*/*",
		"",
		"text/markdown;q=0.1, text/html",
	} {
		req := httptest.NewRequest(http.MethodGet, "/nope", nil)
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		rec := httptest.NewRecorder()
		serveLinkNotFound(rec, req, "", "nope")
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("Accept %q got Content-Type %q, want text/html", accept, ct)
		}
	}
}

// Sending a customer's visitor a TRIMS-branded page would leak our branding into
// their namespace. Their own not_found_url is honoured earlier.
func TestLinkNotFound_CustomDomainGetsANeutral404(t *testing.T) {
	rec := httptest.NewRecorder()
	serveLinkNotFound(rec, httptest.NewRequest(http.MethodGet, "/nope", nil), "some-domain-id", "nope")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Fatalf("custom domain must not be redirected to the platform, got %q", loc)
	}
	body := rec.Body.String()
	if strings.Contains(body, "Trims API") {
		t.Fatalf("body still advertises the API stub: %q", body)
	}
	for _, leak := range []string{"TRIMS", "/signup", "/docs", "llms.txt"} {
		if strings.Contains(body, leak) {
			t.Errorf("custom-domain 404 leaks %q into the customer's namespace", leak)
		}
	}
	// It must still be a usable page, not an empty document.
	if !strings.Contains(body, "doesn&#39;t exist") {
		t.Errorf("neutral 404 should still explain itself: %q", body)
	}
}

// Same rule for the markdown representation on a custom domain.
func TestLinkNotFound_CustomDomainMarkdownStaysNeutral(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/nope", nil)
	req.Header.Set("Accept", "text/markdown")
	rec := httptest.NewRecorder()
	serveLinkNotFound(rec, req, "some-domain-id", "nope")

	body := rec.Body.String()
	if strings.Contains(body, "trims.app") {
		t.Errorf("custom-domain markdown 404 must not link to our own site: %q", body)
	}
}

// The alias is attacker-supplied and lands in an HTML document and a markdown code
// span, so anything that is not alias-shaped is dropped rather than reflected.
func TestLinkNotFound_DropsHostileAndOverlongAliases(t *testing.T) {
	hostile := []string{
		`"><script>alert(1)</script>`,
		"../../etc/passwd",
		"a b&c=d#e",
		strings.Repeat("a", 65),
	}
	for _, alias := range hostile {
		rec := httptest.NewRecorder()
		serveLinkNotFound(rec, httptest.NewRequest(http.MethodGet, "/x", nil), "", alias)

		body := rec.Body.String()
		if strings.Contains(body, "<script>") {
			t.Fatalf("alias %q produced unescaped markup", alias)
		}
		// Nothing hostile is echoed at all: the "No link was found for" clause is
		// omitted entirely when the alias is not alias-shaped.
		if strings.Contains(body, "No link was found for") {
			t.Errorf("alias %q should not have been echoed", alias)
		}
	}

	// A legitimate alias is still echoed, otherwise the test above would pass by
	// echoing nothing, ever.
	rec := httptest.NewRecorder()
	serveLinkNotFound(rec, httptest.NewRequest(http.MethodGet, "/x", nil), "", "spring-sale_2")
	if !strings.Contains(rec.Body.String(), "spring-sale_2") {
		t.Error("a well-formed alias should be shown to the visitor")
	}
}

// A dead link must never be cached as content, and must never be indexed.
func TestLinkNotFound_IsNotCacheableOrIndexable(t *testing.T) {
	rec := httptest.NewRecorder()
	serveLinkNotFound(rec, httptest.NewRequest(http.MethodGet, "/nope", nil), "", "nope")

	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	if rt := rec.Header().Get("X-Robots-Tag"); !strings.Contains(rt, "noindex") {
		t.Errorf("X-Robots-Tag = %q, want noindex", rt)
	}
}
