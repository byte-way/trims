package auth

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// A browser can send a different User-Agent on the callback than on the start,
// and Google sign-in must still pass the state check. A callback that passes
// the state check and has no code ends in error=oauth_failed, so that outcome
// proves the state check passed without calling Google.

func googleTestEnv(t *testing.T) {
	t.Helper()
	withSecret(t)
	t.Setenv("FRONTEND_URL", "https://trims.app")
}

// startGoogleLogin runs the start handler and returns the fresh state cookies
// and the state Google would echo back.
func startGoogleLogin(t *testing.T, userAgent string) (state string, cookies []*http.Cookie, rec *httptest.ResponseRecorder) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/auth/google", nil)
	req.Header.Set("User-Agent", userAgent)
	rec = httptest.NewRecorder()
	HandleGoogleLogin(rec, req)

	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("bad redirect: %v", err)
	}
	state = loc.Query().Get("state")
	if state == "" {
		t.Fatal("start redirect carries no state")
	}
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge > 0 && c.Value != "" && (c.Name == "oauth_state" || c.Name == "oauth_state_bind") {
			cookies = append(cookies, c)
		}
	}
	if len(cookies) != 2 {
		t.Fatalf("want 2 fresh state cookies, got %d", len(cookies))
	}
	return state, cookies, rec
}

func runGoogleCallback(t *testing.T, state, userAgent, cookieHeader string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/auth/google/callback?state="+url.QueryEscape(state), nil)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Cookie", cookieHeader)
	rec := httptest.NewRecorder()
	handleGoogleCallback(rec, req)
	return rec.Header().Get("Location")
}

func cookieHeader(cookies []*http.Cookie) string {
	parts := make([]string, 0, len(cookies))
	for _, c := range cookies {
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}

func TestGoogleLoginRedirectIsNotCacheable(t *testing.T) {
	googleTestEnv(t)
	_, _, rec := startGoogleLogin(t, "Mozilla/5.0 (Linux; Android 14) Mobile")
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("start redirect must not be cacheable, Cache-Control=%q", cc)
	}
}

// The reported case: the callback arrives with a different User-Agent than the
// start (Chrome's per-site desktop mode does this).
func TestGoogleCallbackAcceptsChangedUserAgent(t *testing.T) {
	googleTestEnv(t)
	state, cookies, _ := startGoogleLogin(t, "Mozilla/5.0 (X11; Linux x86_64) Desktop")
	loc := runGoogleCallback(t, state, "Mozilla/5.0 (Linux; Android 14) Mobile", cookieHeader(cookies))
	if !strings.Contains(loc, "error=oauth_failed") {
		t.Fatalf("state check should pass when only the User-Agent changed; redirect=%q", loc)
	}
}

// A stale copy of a cookie sent first must not shadow the fresh one.
func TestGoogleCallbackIgnoresStaleDuplicateCookies(t *testing.T) {
	googleTestEnv(t)
	ua := "Mozilla/5.0 (Linux; Android 14) Mobile"
	state, cookies, _ := startGoogleLogin(t, ua)
	header := "oauth_state=stale-value; oauth_state_bind=stale-bind; " + cookieHeader(cookies)
	loc := runGoogleCallback(t, state, ua, header)
	if !strings.Contains(loc, "error=oauth_failed") {
		t.Fatalf("a stale duplicate cookie broke the sign-in; redirect=%q", loc)
	}
}

// A sign-in started before this release carries the older User-Agent binding.
func TestGoogleCallbackAcceptsLegacyBinding(t *testing.T) {
	googleTestEnv(t)
	ua := "Mozilla/5.0 (Linux; Android 14) Mobile"
	nonce := "legacy-nonce-value"
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("User-Agent", ua)
	header := "oauth_state=" + nonce + "; oauth_state_bind=" + oauthBindingHash(req, nonce)
	loc := runGoogleCallback(t, nonce, ua, header)
	if !strings.Contains(loc, "error=oauth_failed") {
		t.Fatalf("legacy binding should still be accepted; redirect=%q", loc)
	}
}

func TestGoogleCallbackRejectsWrongState(t *testing.T) {
	googleTestEnv(t)
	ua := "Mozilla/5.0 (Linux; Android 14) Mobile"
	_, cookies, _ := startGoogleLogin(t, ua)
	loc := runGoogleCallback(t, "attacker-state", ua, cookieHeader(cookies))
	if !strings.Contains(loc, "error=oauth_state") {
		t.Fatalf("a state that matches no cookie must be refused; redirect=%q", loc)
	}
}

func TestGoogleCallbackRejectsForgedBinding(t *testing.T) {
	googleTestEnv(t)
	ua := "Mozilla/5.0 (Linux; Android 14) Mobile"
	header := "oauth_state=some-nonce; oauth_state_bind=not-a-real-mac"
	loc := runGoogleCallback(t, "some-nonce", ua, header)
	if !strings.Contains(loc, "error=oauth_state") {
		t.Fatalf("a binding the server did not issue must be refused; redirect=%q", loc)
	}
}

func TestClearOAuthCookiesExpiresBothForms(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("COOKIE_DOMAIN", ".trims.app")
	rec := httptest.NewRecorder()
	clearOAuthCookies(rec, "oauth_state")
	var shared, hostOnly bool
	for _, line := range rec.Header().Values("Set-Cookie") {
		if !strings.HasPrefix(line, "oauth_state=") || !strings.Contains(line, "Max-Age=0") {
			continue
		}
		if strings.Contains(strings.ToLower(line), "domain=") {
			shared = true
		} else {
			hostOnly = true
		}
	}
	if !shared || !hostOnly {
		t.Fatalf("want both the shared-domain and host-only copies expired (shared=%v hostOnly=%v)", shared, hostOnly)
	}
}
