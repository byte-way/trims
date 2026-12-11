package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
)

// oauthTestPool points db.Pool at a fresh schema with the tables the provider
// reads, using the production key and column types (migrations 030 and 047).
func oauthTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TRIMS_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TRIMS_TEST_DATABASE_URL is not set; OAuth provider SQL is unverified")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	schema := "trims_oauth_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		admin.Close(ctx)
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		admin.Close(context.Background())
	})
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	previous := db.Pool
	db.Pool = pool
	t.Cleanup(func() {
		db.Pool = previous
		pool.Close()
	})
	if _, err := pool.Exec(ctx, `
		CREATE TABLE users (id UUID PRIMARY KEY, email TEXT NOT NULL);
		CREATE TABLE workspaces (id UUID PRIMARY KEY, owner_id UUID NOT NULL, name TEXT NOT NULL,
			deleted_at TIMESTAMPTZ, created_at TIMESTAMPTZ NOT NULL DEFAULT NOW());
		CREATE TABLE workspace_members (id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL, user_id UUID NOT NULL, role TEXT NOT NULL, UNIQUE (workspace_id, user_id));
		CREATE TABLE integrations (id UUID PRIMARY KEY, workspace_id UUID, name TEXT NOT NULL,
			verified BOOLEAN NOT NULL DEFAULT FALSE);
		CREATE TABLE oauth_apps (id TEXT PRIMARY KEY DEFAULT gen_random_uuid()::TEXT,
			integration_id TEXT NOT NULL UNIQUE, client_id TEXT NOT NULL UNIQUE,
			hashed_client_secret TEXT NOT NULL, partial_client_secret TEXT NOT NULL,
			redirect_uris JSONB NOT NULL DEFAULT '[]', pkce BOOLEAN NOT NULL DEFAULT FALSE);
		CREATE TABLE oauth_codes (id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			client_id TEXT NOT NULL REFERENCES oauth_apps(client_id) ON DELETE CASCADE,
			user_id UUID NOT NULL, workspace_id UUID NOT NULL, code TEXT NOT NULL UNIQUE, scopes TEXT,
			redirect_uri TEXT NOT NULL, code_challenge TEXT, code_challenge_method TEXT,
			expires_at TIMESTAMPTZ NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT NOW());
		CREATE TABLE api_tokens (id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL, user_id UUID NOT NULL, name TEXT NOT NULL,
			hashed_key TEXT NOT NULL UNIQUE, partial_key TEXT NOT NULL,
			scopes TEXT NOT NULL DEFAULT '*' CHECK (btrim(scopes) <> ''),
			expires_at TIMESTAMPTZ, last_used_at TIMESTAMPTZ, installation_id TEXT,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(), updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW());
	`); err != nil {
		t.Fatalf("create tables: %v", err)
	}
	return pool
}

func asSession(r *http.Request, userID string) *http.Request {
	ctx := context.WithValue(r.Context(), auth.UserIDKey, userID)
	ctx = context.WithValue(ctx, auth.AuthMethodKey, auth.AuthMethodSession)
	return r.WithContext(ctx)
}

var consentTokenRe = regexp.MustCompile(`name="consent_token" value="([^"]+)"`)

// The whole provider flow against PostgreSQL: consent page, approval, code
// stored only as a hash, body-only token request, one-time exchange.
func TestPGAuthorizeConsentAndExchange(t *testing.T) {
	pool := oauthTestPool(t)
	t.Setenv("JWT_SECRET", strings.Repeat("j", 40)) // signs the consent form
	ctx := context.Background()

	owner, ws, integration := uuid.NewString(), uuid.NewString(), uuid.NewString()
	secret := "client-secret-for-tests-only"
	sum := sha256.Sum256([]byte(secret))
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users (id, email) VALUES ($1, 'owner@example.com')`, []any{owner}},
		{`INSERT INTO workspaces (id, owner_id, name) VALUES ($1, $2, 'Acme')`, []any{ws, owner}},
		{`INSERT INTO integrations (id, name, verified) VALUES ($1, 'Zapier', TRUE)`, []any{integration}},
		{`INSERT INTO oauth_apps (integration_id, client_id, hashed_client_secret, partial_client_secret, redirect_uris)
		  VALUES ($1, 'client-1', $2, 'only', '["https://app.example/cb"]')`, []any{integration, hex.EncodeToString(sum[:])}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	params := url.Values{
		"response_type": {"code"}, "client_id": {"client-1"},
		"redirect_uri": {"https://app.example/cb"}, "scope": {"links.read"},
		"state": {"st&x=1"}, "workspace_id": {ws},
	}

	// GET shows the consent page and issues nothing.
	rec := httptest.NewRecorder()
	HandleAuthorize(rec, asSession(httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+params.Encode(), nil), owner))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Allow Zapier to access Acme?") {
		t.Fatalf("GET: status %d, body %.300s", rec.Code, rec.Body.String())
	}
	m := consentTokenRe.FindStringSubmatch(rec.Body.String())
	if m == nil {
		t.Fatal("consent page has no consent_token")
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM oauth_codes`).Scan(&n)
	if n != 0 {
		t.Fatalf("GET stored %d codes, want 0", n)
	}

	// POST "allow" with the page's token issues a code.
	form := url.Values{}
	for k, v := range params {
		form[k] = v
	}
	form.Set("code_challenge", "")
	form.Set("code_challenge_method", "")
	form.Set("consent_token", m[1])
	form.Set("decision", "allow")
	post := httptest.NewRequest(http.MethodPost, "/oauth/authorize", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	HandleAuthorize(rec, asSession(post, owner))
	if rec.Code != http.StatusFound {
		t.Fatalf("POST: status %d, body %s", rec.Code, rec.Body.String())
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || loc.Host != "app.example" {
		t.Fatalf("Location %q", rec.Header().Get("Location"))
	}
	code := loc.Query().Get("code")
	if code == "" || loc.Query().Get("state") != "st&x=1" {
		t.Fatalf("redirect query %q", loc.RawQuery)
	}

	// The table holds a hash, never the code.
	var stored string
	if err := pool.QueryRow(ctx, `SELECT code FROM oauth_codes`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == code || stored != codeHash(code) {
		t.Fatalf("stored code %q; want the SHA-256 of the issued code", stored)
	}

	exchange := func(query string, body url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/oauth/token"+query, strings.NewReader(body.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		HandleToken(rec, req)
		return rec
	}
	body := url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"client_id": {"client-1"}, "redirect_uri": {"https://app.example/cb"}}

	// A secret in the URL query is not read, and the code survives.
	if rec := exchange("?client_secret="+url.QueryEscape(secret), body); rec.Code != http.StatusUnauthorized {
		t.Fatalf("secret in query: status %d, want 401", rec.Code)
	}

	body.Set("client_secret", secret)
	rec = exchange("", body)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"scope":"links.read"`) {
		t.Fatalf("exchange: status %d, body %s", rec.Code, rec.Body.String())
	}
	var scopes, tokenWS string
	if err := pool.QueryRow(ctx, `SELECT scopes, workspace_id::text FROM api_tokens`).Scan(&scopes, &tokenWS); err != nil {
		t.Fatal(err)
	}
	if scopes != "links.read" || tokenWS != ws {
		t.Errorf("token row scopes=%q workspace=%q", scopes, tokenWS)
	}

	// One-time use.
	if rec := exchange("", body); rec.Code != http.StatusBadRequest {
		t.Errorf("second exchange: status %d, want 400", rec.Code)
	}
}
