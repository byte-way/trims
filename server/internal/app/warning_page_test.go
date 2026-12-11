package app

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Reflected XSS on /warning

func TestWarningPageEscapesReflectedValues(t *testing.T) {
	original := cfg
	t.Cleanup(func() { cfg = original })
	cfg.BaseURL = "https://trims.test"

	setWarningTestSecret(t)

	payload := `"><script>alert(1)</script>`
	// Built the way the server builds it, so the values are signed and shown.
	target := warningPageURL("abc123", "https://evil.test/"+payload, []string{payload})

	req := httptest.NewRequest(http.MethodGet, target, nil)
	rr := httptest.NewRecorder()
	maliciousWarningPageHandler(rr, req)

	body := rr.Body.String()
	if strings.Contains(body, "<script>") {
		t.Fatalf("reflected value was not escaped; body contained a raw <script> tag")
	}
	if !strings.Contains(body, "&lt;script&gt;") {
		t.Fatalf("expected the payload to appear HTML-escaped, got: %s", body)
	}
}

// setWarningTestSecret gives warningPageSig a key. JWTSecret loads once per
// process, so any value of the minimum length works for every test.
func setWarningTestSecret(t *testing.T) {
	t.Helper()
	t.Setenv("JWT_SECRET", strings.Repeat("unit-test-secret-", 4))
}

// A hand-made /warning link must not become a branded page for someone else's
// site and text: unsigned values are dropped, and there is no way through.
func TestWarningPageIgnoresUnsignedValues(t *testing.T) {
	original := cfg
	t.Cleanup(func() { cfg = original })
	setWarningTestSecret(t)

	q := url.Values{}
	q.Set("code", "abc123")
	q.Set("url", "https://phish.test/login")
	q.Set("reason", "Your account is locked. Call 555-0100")

	for name, extra := range map[string]string{
		"no signature":     "",
		"forged signature": "&" + warningSigParam + "=AAAA",
		// A real signature for different values must not carry over.
		"signature from other values": "&" + warningSigParam + "=" + warningPageSig("abc123", "https://ok.test/", ""),
	} {
		req := httptest.NewRequest(http.MethodGet, "/warning?"+q.Encode()+extra, nil)
		rr := httptest.NewRecorder()
		maliciousWarningPageHandler(rr, req)

		body := rr.Body.String()
		if strings.Contains(body, "phish.test") {
			t.Errorf("%s: unsigned destination was shown", name)
		}
		if strings.Contains(body, "555-0100") {
			t.Errorf("%s: unsigned reason text was shown", name)
		}
		if strings.Contains(body, "Proceed Anyway") {
			t.Errorf("%s: unsigned destination got a bypass link", name)
		}
	}
}

func TestWarningPageRejectsMalformedCode(t *testing.T) {
	// A code that isn't a plain alias must not render the page at all, so the
	// endpoint can't be used as a general HTML-injection reflector.
	req := httptest.NewRequest(http.MethodGet, "/warning?code="+url.QueryEscape(`<img src=x onerror=alert(1)>`), nil)
	rr := httptest.NewRecorder()
	maliciousWarningPageHandler(rr, req)

	if rr.Code != http.StatusFound {
		t.Fatalf("expected redirect away from malformed code, got %d", rr.Code)
	}
}

func TestWarningPageDropsUnvalidatableProceedLink(t *testing.T) {
	original := cfg
	t.Cleanup(func() { cfg = original })
	setWarningTestSecret(t)

	req := httptest.NewRequest(http.MethodGet, warningPageURL("abc123", "javascript:alert(1)", nil), nil)
	rr := httptest.NewRecorder()
	maliciousWarningPageHandler(rr, req)

	body := rr.Body.String()
	if strings.Contains(body, "javascript:") {
		t.Fatalf("javascript: URI leaked into the page: %s", body)
	}
	if strings.Contains(body, "Proceed Anyway") {
		t.Fatalf("expected no bypass link for an unvalidatable destination")
	}
}

func TestWarningPageShowsButDoesNotLinkBlockedHTTPDestination(t *testing.T) {
	original := cfg
	t.Cleanup(func() { cfg = original })
	// Force the destination to fail validateRedirectURL while remaining a
	// perfectly well-formed http URL.
	cfg.RedirectDomainBlacklist = []string{"blocked.test"}
	setWarningTestSecret(t)

	req := httptest.NewRequest(http.MethodGet, warningPageURL("abc123", "https://blocked.test/malware", nil), nil)
	rr := httptest.NewRecorder()
	maliciousWarningPageHandler(rr, req)

	body := rr.Body.String()
	// The user should still be told what was blocked...
	if !strings.Contains(body, "https://blocked.test/malware") {
		t.Fatalf("expected the blocked destination to be displayed, got: %s", body)
	}
	// ...but must not be handed a clickable bypass to it.
	if strings.Contains(body, "Proceed Anyway") {
		t.Fatalf("expected no bypass link for a blocklisted destination")
	}
}

func TestWarningPageURLEncodesParameters(t *testing.T) {
	// A destination carrying its own query string must not bleed into the
	// warning page's parameters.
	got := warningPageURL("abc123", "https://evil.test/a?b=c&reason=injected", []string{"MALWARE"})
	parsed, err := url.Parse(got)
	if err != nil {
		t.Fatalf("parse warning URL: %v", err)
	}
	q := parsed.Query()
	if q.Get("url") != "https://evil.test/a?b=c&reason=injected" {
		t.Fatalf("destination was mangled: %q", q.Get("url"))
	}
	if q.Get("reason") != "MALWARE" {
		t.Fatalf("reason was overridden by the destination: %q", q.Get("reason"))
	}
}
