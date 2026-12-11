package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/auth/authtest"
	"github.com/byte-way/trims/server/internal/db"
)

// Production refuses template placeholders. The values below are the shapes
// the repo's own templates use, not real secrets.
func TestPlaceholderSecretsAreRefused(t *testing.T) {
	placeholders := []string{
		"dev-only-change-me-please-use-openssl-rand",
		"__CHANGE_ME__generate_with_openssl_rand_base64_48",
		"changeme",
		"replace-with-a-long-random-value",
		strings.Repeat("0", 64),
		"trims_dev_password",
	}
	for _, v := range placeholders {
		if !placeholderSecret(v) {
			t.Errorf("%q was accepted as a real secret", v)
		}
	}
	for _, v := range []string{"", "q9VbX2m7Lr0pT4wK8zN1cY6hS3jF5dGa", "8f4c2a6e9b1d7f3c5a0e2b4d6f8a1c3e5b7d9f0a2c4e6b8d0f1a3c5e7b9d2f4a"} {
		if placeholderSecret(v) {
			t.Errorf("%q was reported as a placeholder", v)
		}
	}
	env := map[string]string{
		"JWT_SECRET":     "dev-only-change-me-please-use-openssl-rand",
		"ENCRYPTION_KEY": strings.Repeat("0", 64),
		"IP_SALT":        "q9VbX2m7Lr0pT4wK8zN1cY6hS3jF5dGa",
		"DATABASE_URL":   "postgres://trims:trims_dev_password@postgres:5432/trims?sslmode=disable",
	}
	got := productionSecretPlaceholders(func(k string) string { return env[k] })
	if strings.Join(got, ",") != "JWT_SECRET,ENCRYPTION_KEY,DATABASE_URL" {
		t.Fatalf("placeholders found = %v, want JWT_SECRET, ENCRYPTION_KEY and DATABASE_URL", got)
	}
}

func TestListenAddrHonoursBindAddr(t *testing.T) {
	t.Setenv("BIND_ADDR", "")
	if got := listenAddr("8080"); got != ":8080" {
		t.Errorf("unset BIND_ADDR: %q, want :8080", got)
	}
	t.Setenv("BIND_ADDR", "127.0.0.1")
	if got := listenAddr("8080"); got != "127.0.0.1:8080" {
		t.Errorf("BIND_ADDR=127.0.0.1: %q", got)
	}
}

// /ready is public, so a database error must not reach the response.
func TestReadinessHidesDatabaseError(t *testing.T) {
	quietLogger(t)
	pool, err := pgxpool.New(context.Background(), "postgres://nobody:secret-pw@127.0.0.1:1/missing?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	prev := db.Pool
	db.Pool = pool
	t.Cleanup(func() { db.Pool = prev; pool.Close() })
	rec := httptest.NewRecorder()
	readinessHandler(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "127.0.0.1") || strings.Contains(body, "nobody") || strings.Contains(body, `"error"`) {
		t.Fatalf("readiness leaked the database error: %s", body)
	}
}

func devEnv(t *testing.T, appEnv string) {
	t.Helper()
	prev := cfg.Env
	cfg.Env = "development"
	t.Cleanup(func() { cfg.Env = prev })
	t.Setenv("APP_ENV", appEnv)
}

// Cfg.Env falls back to development when APP_ENV is unset; the dev
// endpoints need it set explicitly.
func TestDevEndpointsNeedExplicitDevelopment(t *testing.T) {
	devEnv(t, "")
	if devEndpointsEnabled() {
		t.Fatal("dev endpoints are on with APP_ENV unset")
	}
	rec := httptest.NewRecorder()
	devGrantPlanHandler(rec, httptest.NewRequest(http.MethodPost, "/api/dev/grant-plan", strings.NewReader(`{}`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("grant-plan with APP_ENV unset: %d, want 404", rec.Code)
	}
	t.Setenv("APP_ENV", "development")
	if !devEndpointsEnabled() {
		t.Fatal("dev endpoints are off with APP_ENV=development")
	}
}

func bootstrapRequest(userID, method, secret string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/api/dev/grant-platform-role", strings.NewReader(`{"role":"support"}`))
	r.Header.Set("X-Dev-Secret", secret)
	ctx := context.WithValue(r.Context(), auth.UserIDKey, userID)
	ctx = context.WithValue(ctx, auth.AuthMethodKey, method)
	return r.WithContext(ctx)
}

// The operator bootstrap needs a long secret and a signed-in session.
func TestDevBootstrapNeedsLongSecretAndSession(t *testing.T) {
	authtest.PG(t)
	quietLogger(t)
	devEnv(t, "development")
	uid := authtest.User(t, "dev-op@example.test", true)
	role := func() string {
		var r *string
		authtest.Scalar(t, &r, `SELECT platform_role FROM users WHERE id = $1`, uid)
		if r == nil {
			return ""
		}
		return *r
	}

	t.Setenv("DEV_BOOTSTRAP_SECRET", "short-secret")
	rec := httptest.NewRecorder()
	devGrantPlatformRoleHandler(rec, bootstrapRequest(uid, auth.AuthMethodSession, "short-secret"))
	if rec.Code != http.StatusNotFound || role() != "" {
		t.Fatalf("short secret: %d, role %q; want 404 and no role", rec.Code, role())
	}

	long := strings.Repeat("d3v-b00tstrap-", 3)
	t.Setenv("DEV_BOOTSTRAP_SECRET", long)
	rec = httptest.NewRecorder()
	devGrantPlatformRoleHandler(rec, bootstrapRequest(uid, auth.AuthMethodAPIKey, long))
	if rec.Code != http.StatusNotFound || role() != "" {
		t.Fatalf("API key: %d, role %q; want 404 and no role", rec.Code, role())
	}
	rec = httptest.NewRecorder()
	devGrantPlatformRoleHandler(rec, bootstrapRequest(uid, auth.AuthMethodSession, long))
	if rec.Code != http.StatusOK || role() != "support" {
		t.Fatalf("session with the long secret: %d %s, role %q; want 200 and support", rec.Code, rec.Body.String(), role())
	}
}

// The console accepts only the roles it knows. The column's CHECK
// normally prevents others; the test drops it to model an older database.
func TestConsoleRefusesUnknownPlatformRole(t *testing.T) {
	authtest.PG(t)
	quietLogger(t)
	authtest.Exec(t, `ALTER TABLE users DROP CONSTRAINT IF EXISTS users_platform_role_check`)
	odd := operator(t, "odd@example.test", "admin")
	rec := httptest.NewRecorder()
	adminOverviewHandler(rec, signedIn(httptest.NewRequest(http.MethodGet, "/api/admin/overview", nil), odd))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown role reached the console: %d", rec.Code)
	}
	ok := operator(t, "ok-support@example.test", "support")
	rec = httptest.NewRecorder()
	adminOverviewHandler(rec, signedIn(httptest.NewRequest(http.MethodGet, "/api/admin/overview", nil), ok))
	if rec.Code != http.StatusOK {
		t.Fatalf("support: %d %s, want 200", rec.Code, rec.Body.String())
	}
}

// A role change must name the role; leaving it out does not demote.
func TestOperatorRoleChangeNeedsExplicitRole(t *testing.T) {
	authtest.PG(t)
	quietLogger(t)
	t.Setenv("JWT_SECRET", strings.Repeat("t3st-secret-", 6))
	mr := withMiniredis(t)
	super := operator(t, "super2@example.test", "superadmin")
	target := operator(t, "target-op@example.test", "support")
	if err := mr.Set(stepUpKey(super)+":j:", "1"); err != nil {
		t.Fatal(err)
	}
	mr.SetTTL(stepUpKey(super)+":j:", time.Minute)
	post := func(body string) int {
		rec := httptest.NewRecorder()
		adminOperatorsHandler(rec, signedIn(httptest.NewRequest(http.MethodPost, "/api/admin/operators", strings.NewReader(body)), super))
		return rec.Code
	}
	if code := post(`{"email":"target-op@example.test"}`); code != http.StatusBadRequest {
		t.Fatalf("missing role: %d, want 400", code)
	}
	var role string
	authtest.Scalar(t, &role, `SELECT COALESCE(platform_role,'') FROM users WHERE id = $1`, target)
	if role != "support" {
		t.Fatalf("target role = %q after a request without a role, want support", role)
	}
	if code := post(`{"email":"target-op@example.test","role":"none"}`); code != http.StatusOK {
		t.Fatalf("explicit none: %d, want 200", code)
	}
}

// /metrics honours per-session revocation like RequireAuth.
func TestMetricsRefusesRevokedSession(t *testing.T) {
	authtest.PG(t)
	quietLogger(t)
	t.Setenv("JWT_SECRET", strings.Repeat("t3st-secret-", 6))
	t.Setenv("METRICS_TOKEN", "")
	uid := operator(t, "metrics-op@example.test", "superadmin")
	rec := httptest.NewRecorder()
	if err := auth.IssueSessionPublic(context.Background(), rec, httptest.NewRequest(http.MethodPost, "/api/auth/login", nil), uid, auth.GoogleUser{}); err != nil {
		t.Fatal(err)
	}
	var access *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == "auth_token" && c.Value != "" {
			access = c
		}
	}
	scrape := func() int {
		r := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		r.AddCookie(access)
		out := httptest.NewRecorder()
		metricsAuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })).ServeHTTP(out, r)
		return out.Code
	}
	if code := scrape(); code != http.StatusOK {
		t.Fatalf("live operator session: %d, want 200", code)
	}
	claims, err := auth.ParseAccessToken(access.Value)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.RevokeSessionFamily(context.Background(), uid, claims.SessionID); err != nil {
		t.Fatal(err)
	}
	if code := scrape(); code != http.StatusUnauthorized {
		t.Fatalf("signed-out session: %d, want 401", code)
	}
}
