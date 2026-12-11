package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/byte-way/trims/server/internal/auth/authtest"
)

// What an operator signed in as a user may not do. Reads stay open so support
// can see what the user sees; these writes outlive the 30-minute session or
// move the workspace's data out.
func TestImpersonationBlocksLastingWrites(t *testing.T) {
	ws := "/api/workspaces/3f1c2b8e-1d2a-4b9c-8e7f-0a1b2c3d4e5f"
	blocked := [][2]string{
		{"/api/team/invites/", "POST"},
		{"/api/team/members/abc", "PATCH"},
		{"/api/team/invitations/accept", "POST"},
		{"/api/domains", "POST"},
		{"/api/webhooks", "POST"},
		{"/api/webhooks/abc", "DELETE"},
		{"/api/integrations/install", "POST"},
		{"/api/integrations/slack/install", "POST"},
		{"/api/postbacks", "POST"},
		{"/api/workflows", "POST"},
		{"/api/embed-tokens", "POST"},
		{"/api/dashboards", "POST"},
		{"/api/ad-destinations", "POST"},
		{"/api/promo/redeem", "POST"},
		{ws + "/transfer", "POST"},
		{ws + "/invite", "POST"},
		{ws + "/leave", "POST"},
		{ws, "DELETE"},
		{"/oauth/authorize", "POST"},
		{"/oauth/authorize", "GET"},
		{"/api/dev/grant-plan", "POST"},
		{"/api/users/me/leave-workspaces", "POST"},
	}
	for _, c := range blocked {
		if !ImpersonationBlocked(c[0], c[1]) {
			t.Errorf("%s %s should be blocked while impersonating", c[1], c[0])
		}
	}
	allowed := [][2]string{
		{"/api/team", "GET"},
		{"/api/domains", "GET"},
		{"/api/webhooks", "GET"},
		{"/api/integrations", "GET"},
		{ws, "GET"},
		{ws, "PATCH"},
		{ws + "/settings", "PATCH"},
		{"/api/links", "POST"},
		{"/api/links/abc", "PATCH"},
	}
	for _, c := range allowed {
		if ImpersonationBlocked(c[0], c[1]) {
			t.Errorf("%s %s should stay allowed while impersonating", c[1], c[0])
		}
	}
}

func impersonationCookie(t *testing.T, targetID, operatorID string) *http.Cookie {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := issueImpersonationSession(context.Background(), rec, targetID, operatorID); err != nil {
		t.Fatalf("issue impersonation session: %v", err)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == "auth_token" && c.Value != "" {
			return c
		}
	}
	t.Fatal("no auth_token cookie issued")
	return nil
}

// An impersonation session ends as soon as its operator is demoted or banned,
// instead of running out its 30 minutes.
func TestImpersonationEndsWhenOperatorLosesRole(t *testing.T) {
	authtest.PG(t)
	withSecret(t)
	operator := authtest.User(t, "op@example.test", true)
	target := authtest.User(t, "customer@example.test", true)
	authtest.Exec(t, `UPDATE users SET platform_role = 'superadmin', totp_enabled = true WHERE id = $1`, operator)
	cookie := impersonationCookie(t, target, operator)

	do := func() int {
		r := httptest.NewRequest(http.MethodGet, "/api/links", nil)
		r.AddCookie(cookie)
		return serveAuth(r)
	}
	if code := do(); code != http.StatusOK {
		t.Fatalf("live impersonation: %d, want 200", code)
	}
	authtest.Exec(t, `UPDATE users SET platform_role = 'support' WHERE id = $1`, operator)
	if code := do(); code != http.StatusUnauthorized {
		t.Fatalf("after demotion to support: %d, want 401", code)
	}
	authtest.Exec(t, `UPDATE users SET platform_role = 'superadmin' WHERE id = $1`, operator)
	authtest.Exec(t, `INSERT INTO banned_emails (email) VALUES ('op@example.test')`)
	if code := do(); code != http.StatusUnauthorized {
		t.Fatalf("after the operator was banned: %d, want 401", code)
	}

	// PeekUserID (rate-limit bucket, logout) and OptionalAuth agree.
	r := httptest.NewRequest(http.MethodGet, "/api/shorten/quota", nil)
	r.AddCookie(cookie)
	if uid := PeekUserID(r); uid != "" {
		t.Fatalf("PeekUserID resolved a dead impersonation session to %q", uid)
	}
	var seen string
	OptionalAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen, _ = r.Context().Value(UserIDKey).(string)
	})).ServeHTTP(httptest.NewRecorder(), r)
	if seen != "" {
		t.Fatalf("OptionalAuth attached a dead impersonation session (%q)", seen)
	}
}

// S4 handoff: OptionalAuth must honour per-session revocation like RequireAuth.
func TestOptionalAuthIgnoresRevokedSession(t *testing.T) {
	authtest.PG(t)
	withSecret(t)
	uid := authtest.User(t, "qr@example.test", true)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	if err := issueSession(context.Background(), rec, req, uid, GoogleUser{}); err != nil {
		t.Fatalf("issue session: %v", err)
	}
	var access *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == "auth_token" && c.Value != "" {
			access = c
		}
	}
	claims, err := ParseAccessToken(access.Value)
	if err != nil || claims.SessionID == "" {
		t.Fatalf("session token: %v (sid %q)", err, claims.SessionID)
	}

	seenUser := func() string {
		r := httptest.NewRequest(http.MethodPost, "/api/qr/presets", nil)
		r.AddCookie(access)
		var seen string
		OptionalAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen, _ = r.Context().Value(UserIDKey).(string)
		})).ServeHTTP(httptest.NewRecorder(), r)
		return seen
	}
	if got := seenUser(); got != uid {
		t.Fatalf("live session: OptionalAuth saw %q, want %q", got, uid)
	}
	if err := RevokeSessionFamily(context.Background(), uid, claims.SessionID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if got := seenUser(); got != "" {
		t.Fatalf("OptionalAuth still attached a signed-out session (%q)", got)
	}
}
