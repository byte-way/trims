package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/auth/authtest"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/security"
)

// twoFactorUser creates a user with 2FA on and returns its id and plain secret.
func twoFactorUser(t *testing.T, email string) (string, string) {
	t.Helper()
	uid := authtest.User(t, email, true)
	setup, err := security.GenerateTOTPSetup(email, "Trims")
	if err != nil {
		t.Fatal(err)
	}
	enc, err := encryptSecret(setup.Secret)
	if err != nil {
		t.Fatal(err)
	}
	authtest.Exec(t, `UPDATE users SET totp_enabled = true, totp_secret = $2 WHERE id = $1`, uid, enc)
	return uid, setup.Secret
}

func credentialTestEnv(t *testing.T) {
	t.Helper()
	authtest.PG(t)
	quietLogger(t)
	testEncryptionKey(t)
	t.Setenv("JWT_SECRET", strings.Repeat("t3st-secret-", 6))
	prev := cache.Client
	cache.Client = nil
	t.Cleanup(func() { cache.Client = prev })
}

// wrongCode returns a 6-digit code that is not currently valid.
func wrongCode(t *testing.T, secret string) string {
	t.Helper()
	if totpNow(t, secret) == "000000" {
		return "111111"
	}
	return "000000"
}

func verifyLogin(t *testing.T, token, bind, code string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/auth/verify-2fa", strings.NewReader(fmt.Sprintf(`{"code":%q}`, code)))
	r.AddCookie(&http.Cookie{Name: auth.TwoFactorChallengeCookie, Value: token})
	r.AddCookie(&http.Cookie{Name: auth.TwoFactorBindCookie, Value: bind})
	rec := httptest.NewRecorder()
	totpVerifyLoginHandler(rec, r)
	return rec
}

// A fresh password login hands out a fresh challenge, so guessing is
// capped per account, not only per challenge. The session issued after
// 2FA carries its session id.
func TestVerify2FALoginIsCappedPerAccount(t *testing.T) {
	credentialTestEnv(t)
	uid, secret := twoFactorUser(t, "cap-login@example.test")

	for i := 0; i < auth.CredentialAttemptLimit; i++ {
		// A new challenge every few tries, as a fresh password login would mint.
		token, bind, err := auth.IssueTwoFactorChallenge(uid)
		if err != nil {
			t.Fatal(err)
		}
		if rec := verifyLogin(t, token, bind, wrongCode(t, secret)); rec.Code != http.StatusUnauthorized {
			t.Fatalf("wrong code %d: status %d, want 401", i+1, rec.Code)
		}
	}
	token, bind, _ := auth.IssueTwoFactorChallenge(uid)
	if rec := verifyLogin(t, token, bind, totpNow(t, secret)); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("after the budget, even a correct code must wait: status %d, want 429", rec.Code)
	}
}

// The access token issued after 2FA carries its session id, so signing
// that device out ends it at once.
func TestSessionAfter2FAIsBoundToItsFamily(t *testing.T) {
	credentialTestEnv(t)
	other, otherSecret := twoFactorUser(t, "cap-login-ok@example.test")
	token, bind, _ := auth.IssueTwoFactorChallenge(other)
	rec := verifyLogin(t, token, bind, totpNow(t, otherSecret))
	if rec.Code != http.StatusOK {
		t.Fatalf("correct code: status %d %s", rec.Code, rec.Body.String())
	}
	var access string
	for _, c := range rec.Result().Cookies() {
		if c.Name == "auth_token" && c.Value != "" {
			access = c.Value
		}
	}
	claims, err := auth.ParseAccessToken(access)
	if err != nil {
		t.Fatalf("access token: %v", err)
	}
	if claims.SessionID == "" {
		t.Fatal("the access token after 2FA has no session id, so revoking the device leaves it alive")
	}
	var family int
	authtest.Scalar(t, &family, `SELECT count(*) FROM auth_refresh_tokens WHERE user_id = $1 AND family_id = $2 AND revoked_at IS NULL`, other, claims.SessionID)
	if family != 1 {
		t.Fatalf("session id %q matches %d live refresh families, want 1", claims.SessionID, family)
	}
}

func signedIn(r *http.Request, userID string) *http.Request {
	ctx := context.WithValue(r.Context(), auth.UserIDKey, userID)
	ctx = context.WithValue(ctx, auth.AuthMethodKey, auth.AuthMethodSession)
	return r.WithContext(ctx)
}

// A stolen session cannot guess its way to turning 2FA off.
func TestDisable2FAIsCappedPerAccount(t *testing.T) {
	credentialTestEnv(t)
	uid, secret := twoFactorUser(t, "cap-disable@example.test")
	disable := func(code string) int {
		r := signedIn(httptest.NewRequest(http.MethodPost, "/api/security/2fa/disable", strings.NewReader(fmt.Sprintf(`{"code":%q}`, code))), uid)
		rec := httptest.NewRecorder()
		totpDisableHandler(rec, r)
		return rec.Code
	}
	for i := 0; i < auth.CredentialAttemptLimit; i++ {
		if code := disable(wrongCode(t, secret)); code != http.StatusUnauthorized {
			t.Fatalf("wrong code %d: status %d, want 401", i+1, code)
		}
	}
	if code := disable(totpNow(t, secret)); code != http.StatusTooManyRequests {
		t.Fatalf("after the budget: status %d, want 429", code)
	}
	var on bool
	authtest.Scalar(t, &on, `SELECT totp_enabled FROM users WHERE id = $1`, uid)
	if !on {
		t.Fatal("2FA was turned off after the budget was spent")
	}
}

// Change-password is not an unthrottled password oracle.
func TestChangePasswordIsCappedPerAccount(t *testing.T) {
	credentialTestEnv(t)
	uid := authtest.User(t, "cap-password@example.test", true)
	hash, err := auth.HashPasswordPublic("Current-Pass-1!")
	if err != nil {
		t.Fatal(err)
	}
	authtest.Exec(t, `UPDATE users SET password_hash = $2 WHERE id = $1`, uid, hash)
	change := func(current string) (int, string) {
		body, _ := json.Marshal(map[string]string{
			"currentPassword": current, "newPassword": "Brand-New-Pass-2!", "confirmPassword": "Brand-New-Pass-2!",
		})
		r := signedIn(httptest.NewRequest(http.MethodPost, "/api/security/password", strings.NewReader(string(body))), uid)
		rec := httptest.NewRecorder()
		changePasswordHandler(rec, r)
		return rec.Code, rec.Body.String()
	}
	for i := 0; i < auth.CredentialAttemptLimit; i++ {
		if code, body := change(fmt.Sprintf("Guess-%d-pass!", i)); code != http.StatusUnauthorized {
			t.Fatalf("wrong password %d: status %d %s, want 401", i+1, code, body)
		}
	}
	if code, _ := change("Current-Pass-1!"); code != http.StatusTooManyRequests {
		t.Fatalf("after the budget, even the right password must wait: status %d, want 429", code)
	}
	var stored string
	authtest.Scalar(t, &stored, `SELECT password_hash FROM users WHERE id = $1`, uid)
	if auth.ComparePasswordPublic(stored, "Current-Pass-1!") != nil {
		t.Fatal("the password changed after the budget was spent")
	}
}
