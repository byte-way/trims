package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The reported bug: the /verify-2fa URL carried a challenge token bound to
// nothing, so for five minutes it could be copied to any other device where the
// only remaining obstacle was the 6-digit code. These tests pin the binding that
// closes it.

func withSecret(t *testing.T) {
	t.Helper()
	// 64 chars: JWTSecret() enforces a minimum length.
	t.Setenv("JWT_SECRET", strings.Repeat("t3st-secret-", 6))
}

// A token without its binding cookie must be refused, which is the "I pasted the
// URL into another browser" case.
func TestChallengeRejectedWithoutBindingCookie(t *testing.T) {
	withSecret(t)
	token, _, err := IssueTwoFactorChallenge("user-1")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if _, err := ConsumeTwoFactorChallenge(context.Background(), token, ""); err == nil {
		t.Fatal("token was accepted with NO binding secret; a copied URL would still work")
	}
}

func TestChallengeRejectedWithWrongBindingSecret(t *testing.T) {
	withSecret(t)
	token, _, err := IssueTwoFactorChallenge("user-1")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	// Another browser's challenge produces a different secret.
	_, otherSecret, err := IssueTwoFactorChallenge("user-1")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if _, err := ConsumeTwoFactorChallenge(context.Background(), token, otherSecret); err == nil {
		t.Fatal("token accepted with a binding secret from a different challenge")
	}
}

func TestChallengeAcceptedWithMatchingBinding(t *testing.T) {
	withSecret(t)
	token, secret, err := IssueTwoFactorChallenge("user-42")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	got, err := ConsumeTwoFactorChallenge(context.Background(), token, secret)
	if err != nil {
		t.Fatalf("valid challenge was refused: %v", err)
	}
	if got != "user-42" {
		t.Fatalf("userID = %q, want %q", got, "user-42")
	}
}

// A v1 token (no binding component) must not be honoured. Accepting it would keep
// the original hole open as a downgrade path.
func TestLegacyUnboundTokenRejected(t *testing.T) {
	withSecret(t)
	// v1 shape: version.user.exp.nonce.mac: five parts, no binding MAC.
	body := "v1.dXNlci0x.99999999999.bm9uY2U"
	legacy := body + "." + signChallenge(body)
	if _, err := ConsumeTwoFactorChallenge(context.Background(), legacy, "anything"); err == nil {
		t.Fatal("a v1 unbound token was accepted; the downgrade path is still open")
	}
}

// The binding secret must never appear in the token itself, or leaking the URL
// would leak the cookie value too and the binding would be decorative.
func TestTokenDoesNotContainBindingSecret(t *testing.T) {
	withSecret(t)
	token, secret, err := IssueTwoFactorChallenge("user-1")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if strings.Contains(token, secret) {
		t.Fatal("the token embeds the binding secret verbatim")
	}
}

// Two challenges must not share a binding secret, or one leaked URL would unlock
// another browser's pending sign-in.
func TestBindingSecretsAreUnique(t *testing.T) {
	withSecret(t)
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		_, secret, err := IssueTwoFactorChallenge("user-1")
		if err != nil {
			t.Fatalf("issue: %v", err)
		}
		if seen[secret] {
			t.Fatal("binding secret repeated")
		}
		seen[secret] = true
	}
}

// Cookies must be HttpOnly so page scripts (and anything injected into one)
// cannot read the pending challenge, and must expire with it.
func TestChallengeCookiesAreHttpOnlyAndShortLived(t *testing.T) {
	withSecret(t)
	rr := httptest.NewRecorder()
	setTwoFactorChallengeCookies(rr, "tok", "secret")

	found := map[string]*http.Cookie{}
	for _, c := range rr.Result().Cookies() {
		found[c.Name] = c
	}
	for _, name := range []string{TwoFactorChallengeCookie, TwoFactorBindCookie} {
		c, ok := found[name]
		if !ok {
			t.Fatalf("cookie %q was not set", name)
		}
		if !c.HttpOnly {
			t.Errorf("%s is not HttpOnly", name)
		}
		if c.MaxAge <= 0 || c.MaxAge > 600 {
			t.Errorf("%s MaxAge = %d, want a short positive TTL", name, c.MaxAge)
		}
	}
}

// Clearing must expire both cookies, so a rejected challenge cannot be
// retried later from the same browser.
func TestClearChallengeCookiesExpiresBoth(t *testing.T) {
	rr := httptest.NewRecorder()
	ClearTwoFactorChallengeCookies(rr)
	n := 0
	for _, c := range rr.Result().Cookies() {
		if c.Name == TwoFactorChallengeCookie || c.Name == TwoFactorBindCookie {
			n++
			if c.MaxAge >= 0 {
				t.Errorf("%s MaxAge = %d, want negative", c.Name, c.MaxAge)
			}
		}
	}
	if n != 2 {
		t.Fatalf("cleared %d cookies, want 2", n)
	}
}

// The cookie is the source of truth; a body token is only a fallback. A request
// carrying both must use the cookie, so a crafted body cannot substitute a
// different challenge into a browser that legitimately holds one.
func TestChallengeFromRequestPrefersCookie(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/auth/verify-2fa", nil)
	r.AddCookie(&http.Cookie{Name: TwoFactorChallengeCookie, Value: "cookie-token"})
	r.AddCookie(&http.Cookie{Name: TwoFactorBindCookie, Value: "cookie-bind"})

	token, bind := TwoFactorChallengeFromRequest(r, "body-token")
	if token != "cookie-token" {
		t.Errorf("token = %q, want the cookie value", token)
	}
	if bind != "cookie-bind" {
		t.Errorf("bind = %q, want the cookie value", bind)
	}
}

// With no cookie at all, the body token is read but the binding is empty, which
// ConsumeTwoFactorChallenge refuses. That combination is the copied-URL case.
func TestChallengeFromRequestFallsBackButHasNoBinding(t *testing.T) {
	withSecret(t)
	r := httptest.NewRequest(http.MethodPost, "/api/auth/verify-2fa", nil)
	token, _, err := IssueTwoFactorChallenge("user-1")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}

	gotToken, gotBind := TwoFactorChallengeFromRequest(r, token)
	if gotToken != token {
		t.Fatal("body fallback did not return the token")
	}
	if gotBind != "" {
		t.Fatal("binding secret appeared without a cookie")
	}
	if _, err := ConsumeTwoFactorChallenge(context.Background(), gotToken, gotBind); err == nil {
		t.Fatal("body-only challenge was accepted; the reported bug is still present")
	}
}
