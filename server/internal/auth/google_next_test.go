package auth

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestSafeNextPath(t *testing.T) {
	for _, ok := range []string{"/invite/abc123", "/dashboard", "/links?tab=all", "/invite/abc#x"} {
		if got := safeNextPath(ok); got != ok {
			t.Errorf("safeNextPath(%q) = %q, want it kept", ok, got)
		}
	}
	for _, bad := range []string{"", "invite/abc", "//evil.example", `/\evil.example`, "https://evil.example/x",
		"/\t/evil.example", "/x\ny", "javascript:alert(1)", "/" + strings.Repeat("a", 600)} {
		if got := safeNextPath(bad); got != "" {
			t.Errorf("safeNextPath(%q) = %q, want it refused", bad, got)
		}
	}
}

// An invited user who signs up with Google lands on the invitation, even
// before they have a workspace; other paths still wait for onboarding.
func TestGoogleDestinationHonoursNext(t *testing.T) {
	const o = "https://trims.app"
	cases := []struct {
		next         string
		hasWorkspace bool
		want         string
	}{
		{"/invite/tok", false, o + "/invite/tok"},
		{"/invite/tok", true, o + "/invite/tok"},
		{"/links", false, o + "/onboarding"},
		{"/links", true, o + "/links"},
		{"", true, o + "/?login=success"},
		{"//evil.example", true, o + "/?login=success"},
		{"https://evil.example", false, o + "/onboarding"},
	}
	for _, c := range cases {
		if got := googleLoginDestinationNext(o, c.next, c.hasWorkspace); got != c.want {
			t.Errorf("next=%q workspace=%v: %q, want %q", c.next, c.hasWorkspace, got, c.want)
		}
	}
}

func TestGoogleLoginStoresOnlySafeNext(t *testing.T) {
	googleTestEnv(t)
	start := func(next string) string {
		req := httptest.NewRequest(http.MethodGet, "/auth/google?next="+url.QueryEscape(next), nil)
		rec := httptest.NewRecorder()
		HandleGoogleLogin(rec, req)
		for _, c := range rec.Result().Cookies() {
			if c.Name == oauthNextCookie && c.MaxAge > 0 {
				if !c.HttpOnly {
					t.Error("oauth_next must be HttpOnly")
				}
				v, _ := url.QueryUnescape(c.Value)
				return v
			}
		}
		return ""
	}
	if got := start("/invite/tok?x=1"); got != "/invite/tok?x=1" {
		t.Fatalf("safe next stored as %q", got)
	}
	if got := start("//evil.example/x"); got != "" {
		t.Fatalf("unsafe next was stored: %q", got)
	}

	// The callback reads it back through the same validation.
	r := httptest.NewRequest(http.MethodGet, "/auth/google/callback", nil)
	r.AddCookie(&http.Cookie{Name: oauthNextCookie, Value: url.QueryEscape("/invite/tok")})
	if got := oauthNextFromCookie(r); got != "/invite/tok" {
		t.Fatalf("oauthNextFromCookie = %q", got)
	}
	r = httptest.NewRequest(http.MethodGet, "/auth/google/callback", nil)
	r.AddCookie(&http.Cookie{Name: oauthNextCookie, Value: url.QueryEscape("https://evil.example")})
	if got := oauthNextFromCookie(r); got != "" {
		t.Fatalf("a tampered cookie was honoured: %q", got)
	}
}

// A failed callback expires the next cookie with the others.
func TestOAuthFailureClearsNext(t *testing.T) {
	googleTestEnv(t)
	rec := httptest.NewRecorder()
	oauthFailureRedirect(rec, httptest.NewRequest(http.MethodGet, "/auth/google/callback", nil), OAuthErrState)
	for _, line := range rec.Header().Values("Set-Cookie") {
		if strings.HasPrefix(line, oauthNextCookie+"=") && strings.Contains(line, "Max-Age=0") {
			return
		}
	}
	t.Fatal("oauth_next was not expired on failure")
}
