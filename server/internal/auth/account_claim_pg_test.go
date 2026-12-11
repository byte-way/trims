package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/byte-way/trims/server/internal/auth/authtest"
	"github.com/byte-way/trims/server/internal/db"
)

// seedAttackerState gives an unverified account everything someone who
// registered it with another person's address could have set up.
func seedAttackerState(t *testing.T, userID, workspaceID string) {
	t.Helper()
	hash, err := hashPassword("Attacker-Pass-1!")
	if err != nil {
		t.Fatal(err)
	}
	authtest.Exec(t, `UPDATE users SET password_hash = $2, totp_enabled = true, totp_secret = 'enc' WHERE id = $1`, userID, hash)
	authtest.Exec(t, `INSERT INTO totp_recovery_codes (user_id, code_hash) VALUES ($1, 'x')`, userID)
	authtest.Exec(t, `INSERT INTO auth_refresh_tokens (user_id, jti, token_hash, family_id, expires_at)
		VALUES ($1, 'jti-a', 'hash-a', 'family-a', NOW() + INTERVAL '30 days')`, userID)
	authtest.Exec(t, `INSERT INTO api_keys (user_id, workspace_id, name, key_hash, key_prefix, scopes)
		VALUES ($1, $2, 'k', 'keyhash-a', 'trims_aa', '{admin}')`, userID, workspaceID)
	authtest.Exec(t, `INSERT INTO api_tokens (workspace_id, user_id, name, hashed_key, partial_key)
		VALUES ($2, $1, 't', 'tokhash-a', 'aaaaaaaa')`, userID, workspaceID)
}

type accountState struct {
	verified, totpOn, hasPassword bool
	liveRefresh, liveKeys, tokens int
	recoveryCodes                 int
	tokenVersion                  int64
}

func readAccountState(t *testing.T, userID string) accountState {
	t.Helper()
	var s accountState
	authtest.Scalar(t, &s.verified, `SELECT email_verified FROM users WHERE id = $1`, userID)
	authtest.Scalar(t, &s.totpOn, `SELECT totp_enabled FROM users WHERE id = $1`, userID)
	authtest.Scalar(t, &s.hasPassword, `SELECT COALESCE(password_hash,'') <> '' FROM users WHERE id = $1`, userID)
	authtest.Scalar(t, &s.tokenVersion, `SELECT token_version FROM users WHERE id = $1`, userID)
	authtest.Scalar(t, &s.liveRefresh, `SELECT count(*) FROM auth_refresh_tokens WHERE user_id = $1 AND revoked_at IS NULL`, userID)
	authtest.Scalar(t, &s.liveKeys, `SELECT count(*) FROM api_keys WHERE user_id = $1 AND revoked_at IS NULL`, userID)
	authtest.Scalar(t, &s.tokens, `SELECT count(*) FROM api_tokens WHERE user_id = $1`, userID)
	authtest.Scalar(t, &s.recoveryCodes, `SELECT count(*) FROM totp_recovery_codes WHERE user_id = $1`, userID)
	return s
}

func assertClaimed(t *testing.T, s accountState, wantPassword bool) {
	t.Helper()
	if !s.verified {
		t.Error("the account should be verified after proof of email ownership")
	}
	if s.totpOn || s.recoveryCodes != 0 {
		t.Errorf("a 2FA device set up before the address was proven survived (totp=%v codes=%d)", s.totpOn, s.recoveryCodes)
	}
	if s.liveRefresh != 0 || s.liveKeys != 0 || s.tokens != 0 {
		t.Errorf("earlier credentials survived: refresh=%d keys=%d tokens=%d", s.liveRefresh, s.liveKeys, s.tokens)
	}
	if s.hasPassword != wantPassword {
		t.Errorf("password present = %v, want %v", s.hasPassword, wantPassword)
	}
}

// Someone registers the victim's address with their own password; the
// victim later signs in with Google. Linking must revoke everything the
// registrant set up, starting with the password.
func TestGoogleLinkClaimsUnverifiedAccount(t *testing.T) {
	authtest.PG(t)
	withSecret(t)
	uid := authtest.User(t, "victim@example.test", false)
	ws := authtest.Workspace(t, uid, "pre-made")
	seedAttackerState(t, uid, ws)
	before := readAccountState(t, uid)

	got, err := upsertUser(GoogleUser{ID: "google-123", Email: "victim@example.test", Name: "Victim"})
	if err != nil {
		t.Fatalf("upsertUser: %v", err)
	}
	if got != uid {
		t.Fatalf("linked to %s, want the existing account %s", got, uid)
	}
	after := readAccountState(t, uid)
	assertClaimed(t, after, false)
	if after.tokenVersion <= before.tokenVersion {
		t.Error("token_version was not bumped, so earlier access tokens stay valid")
	}
	var googleID string
	authtest.Scalar(t, &googleID, `SELECT COALESCE(google_id,'') FROM users WHERE id = $1`, uid)
	if googleID != "google-123" {
		t.Errorf("google_id = %q, want it linked", googleID)
	}
}

// A verified account keeps its password and credentials when Google is linked.
func TestGoogleLinkLeavesVerifiedAccountAlone(t *testing.T) {
	authtest.PG(t)
	withSecret(t)
	uid := authtest.User(t, "owner@example.test", true)
	ws := authtest.Workspace(t, uid, "mine")
	seedAttackerState(t, uid, ws)

	if _, err := upsertUser(GoogleUser{ID: "google-456", Email: "owner@example.test"}); err != nil {
		t.Fatalf("upsertUser: %v", err)
	}
	s := readAccountState(t, uid)
	if !s.hasPassword || !s.totpOn || s.liveKeys != 1 || s.tokens != 1 || s.liveRefresh != 1 {
		t.Fatalf("a verified account lost credentials on Google link: %+v", s)
	}
}

// A magic link proves the mailbox too.
func TestMagicLinkClaimsUnverifiedAccount(t *testing.T) {
	authtest.PG(t)
	withSecret(t)
	t.Setenv("FRONTEND_URL", "https://trims.test")
	uid := authtest.User(t, "victim2@example.test", false)
	ws := authtest.Workspace(t, uid, "pre-made-2")
	seedAttackerState(t, uid, ws)

	raw := "magic-token-for-test"
	authtest.Exec(t, `INSERT INTO magic_link_tokens (user_id, token_hash, expires_at) VALUES ($1, $2, NOW() + INTERVAL '15 minutes')`,
		uid, tokenHash(raw))
	req := httptest.NewRequest(http.MethodGet, "/auth/magic-link/verify?token="+raw, nil)
	rec := httptest.NewRecorder()
	HandleMagicLinkVerify(rec, req)
	if rec.Code != http.StatusTemporaryRedirect {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	s := readAccountState(t, uid)
	// The owner is signed in, so exactly one live refresh family exists, and it is
	// not the registrant's.
	var oldLive, fresh int
	authtest.Scalar(t, &oldLive, `SELECT count(*) FROM auth_refresh_tokens WHERE user_id = $1 AND revoked_at IS NULL AND family_id = 'family-a'`, uid)
	authtest.Scalar(t, &fresh, `SELECT count(*) FROM auth_refresh_tokens WHERE user_id = $1 AND revoked_at IS NULL AND family_id <> 'family-a'`, uid)
	if oldLive != 0 || fresh != 1 {
		t.Fatalf("registrant's session live=%d, owner's fresh sessions=%d; want 0 and 1", oldLive, fresh)
	}
	s.liveRefresh = 0 // checked above
	assertClaimed(t, s, false)
}

// A password-reset link proves the mailbox: the new password stays, everything
// else the registrant set up goes.
func TestPasswordResetClaimsUnverifiedAccount(t *testing.T) {
	authtest.PG(t)
	withSecret(t)
	uid := authtest.User(t, "victim3@example.test", false)
	ws := authtest.Workspace(t, uid, "pre-made-3")
	seedAttackerState(t, uid, ws)

	raw := "reset-token-for-test"
	authtest.Exec(t, `INSERT INTO password_reset_tokens (user_id, token_hash, expires_at) VALUES ($1, $2, NOW() + INTERVAL '1 hour')`,
		uid, tokenHash(raw))
	body := `{"token":"` + raw + `","new_password":"Owner-Pass-2!"}`
	rec := httptest.NewRecorder()
	HandleResetPassword(rec, httptest.NewRequest(http.MethodPost, "/api/auth/reset-password", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	assertClaimed(t, readAccountState(t, uid), true)
	var stored string
	authtest.Scalar(t, &stored, `SELECT password_hash FROM users WHERE id = $1`, uid)
	if comparePassword(stored, "Owner-Pass-2!") != nil {
		t.Fatal("the new password must be the one that works")
	}
}

// Claiming an unverified account also removes co-members and pending
// invitations its owner added, so a victim who adopts a pre-registered account
// does not inherit an outside admin.
func TestClaimDropsUntrustedWorkspaceAccess(t *testing.T) {
	authtest.PG(t)
	withSecret(t)
	victim := authtest.User(t, "victim-ws@example.test", false)
	outsider := authtest.User(t, "outsider@example.test", true)
	ws := authtest.Workspace(t, victim, "pre-made-ws")
	authtest.Member(t, ws, outsider, "admin")
	authtest.Exec(t, `INSERT INTO invitations (workspace_id, email, role, token, expires_at)
		VALUES ($1, 'friend@evil.test', 'admin', 'inv-token', NOW() + INTERVAL '7 days')`, ws)

	if _, err := upsertUser(GoogleUser{ID: "google-ws", Email: "victim-ws@example.test"}); err != nil {
		t.Fatalf("upsertUser: %v", err)
	}

	var members, invites, ownerStill int
	authtest.Scalar(t, &members, `SELECT count(*) FROM workspace_members WHERE workspace_id = $1 AND user_id <> $2`, ws, victim)
	authtest.Scalar(t, &invites, `SELECT count(*) FROM invitations WHERE workspace_id = $1`, ws)
	authtest.Scalar(t, &ownerStill, `SELECT count(*) FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, ws, victim)
	if members != 0 {
		t.Errorf("an outside co-member survived the claim (%d left)", members)
	}
	if invites != 0 {
		t.Errorf("a pending invitation survived the claim (%d left)", invites)
	}
	if ownerStill != 1 {
		t.Errorf("the owner's own membership was removed (%d)", ownerStill)
	}
	var wsLives bool
	authtest.Scalar(t, &wsLives, `SELECT EXISTS(SELECT 1 FROM workspaces WHERE id = $1 AND deleted_at IS NULL)`, ws)
	if !wsLives {
		t.Error("the workspace itself should survive; only untrusted access is dropped")
	}
}

func apiKeyRequest(raw string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/api/links", nil)
	r.Header.Set("Authorization", "Bearer "+raw)
	return r
}

func insertAPIKey(t *testing.T, userID, workspaceID, raw string) {
	t.Helper()
	sum := sha256.Sum256([]byte(raw))
	authtest.Exec(t, `INSERT INTO api_keys (user_id, workspace_id, name, key_hash, key_prefix, scopes)
		VALUES ($1, $2, 'k', $3, 'trims_x', '{read:links}')`, userID, workspaceID, hex.EncodeToString(sum[:]))
}

func serveAuth(r *http.Request) int {
	rec := httptest.NewRecorder()
	RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })).ServeHTTP(rec, r)
	return rec.Code
}

// A legacy API key stops working when its creator leaves the
// workspace, when the workspace is deleted, and when the account is deleted.
func TestAPIKeyFollowsCreatorMembership(t *testing.T) {
	authtest.PG(t)
	owner := authtest.User(t, "own@example.test", true)
	member := authtest.User(t, "mem@example.test", true)
	ws := authtest.Workspace(t, owner, "team")
	authtest.Member(t, ws, member, "editor")
	insertAPIKey(t, member, ws, "trims_member_key")
	insertAPIKey(t, owner, ws, "trims_owner_key")

	if code := serveAuth(apiKeyRequest("trims_member_key")); code != http.StatusOK {
		t.Fatalf("member key: %d, want 200", code)
	}
	authtest.Exec(t, `DELETE FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, ws, member)
	if code := serveAuth(apiKeyRequest("trims_member_key")); code != http.StatusUnauthorized {
		t.Fatalf("removed member's key: %d, want 401", code)
	}

	if code := serveAuth(apiKeyRequest("trims_owner_key")); code != http.StatusOK {
		t.Fatalf("owner key: %d, want 200", code)
	}
	authtest.Exec(t, `UPDATE users SET email = 'deleted+' || id::text || '@deleted.trims.local' WHERE id = $1`, owner)
	if code := serveAuth(apiKeyRequest("trims_owner_key")); code != http.StatusUnauthorized {
		t.Fatalf("deleted account's key: %d, want 401", code)
	}

	other := authtest.User(t, "third@example.test", true)
	ws2 := authtest.Workspace(t, other, "gone")
	insertAPIKey(t, other, ws2, "trims_gone_key")
	authtest.Exec(t, `UPDATE workspaces SET deleted_at = NOW() WHERE id = $1`, ws2)
	if code := serveAuth(apiKeyRequest("trims_gone_key")); code != http.StatusUnauthorized {
		t.Fatalf("deleted workspace's key: %d, want 401", code)
	}
}

// With no email provider, reset links must not be written to the log
// outside development.
func TestForgotPasswordDoesNotLogTokenOutsideDevelopment(t *testing.T) {
	authtest.PG(t)
	withSecret(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("FRONTEND_URL", "https://trims.test")
	prevSender := EmailSender
	EmailSender = nil
	t.Cleanup(func() { EmailSender = prevSender })
	core, logs := observer.New(zap.DebugLevel)
	restore := zap.ReplaceGlobals(zap.New(core))
	t.Cleanup(restore)

	uid := authtest.User(t, "forgot@example.test", true)
	rec := httptest.NewRecorder()
	HandleForgotPassword(rec, httptest.NewRequest(http.MethodPost, "/api/auth/forgot-password",
		strings.NewReader(`{"email":"forgot@example.test"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	// The work runs in a goroutine; wait for its outcome log line.
	deadline := time.Now().Add(5 * time.Second)
	for logs.FilterMessageSnippet("password reset").Len() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	var n int
	if err := db.Pool.QueryRow(context.Background(), `SELECT count(*) FROM password_reset_tokens WHERE user_id = $1`, uid).Scan(&n); err != nil || n != 1 {
		t.Fatalf("reset token rows = %d (%v), want 1", n, err)
	}
	for _, e := range logs.All() {
		for _, f := range e.Context {
			if f.Key == "token" {
				t.Fatalf("a reset token was logged outside development: %q", e.Message)
			}
		}
	}
	if logs.FilterMessageSnippet("NOT sent").Len() == 0 {
		t.Fatal("expected an error saying the email was not sent")
	}
}

func TestDevTokenLoggingOnlyInDevelopment(t *testing.T) {
	for env, want := range map[string]bool{"": false, "production": false, "staging": false, "development": true, " Development ": true} {
		t.Setenv("APP_ENV", env)
		if got := DevTokenLoggingAllowed(); got != want {
			t.Errorf("APP_ENV=%q: DevTokenLoggingAllowed() = %v, want %v", env, got, want)
		}
	}
}
