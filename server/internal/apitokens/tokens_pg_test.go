package apitokens

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/byte-way/trims/server/internal/apiquota"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
)

// tokensTestPool points db.Pool at a fresh schema with the tables token auth
// reads, using the production key and column types (migrations 012, 027, 030,
// 047).
func tokensTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TRIMS_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TRIMS_TEST_DATABASE_URL is not set; API token SQL is unverified")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	schema := "trims_tokens_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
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
		CREATE TABLE banned_emails (email TEXT PRIMARY KEY);
		CREATE TABLE workspaces (id UUID PRIMARY KEY, owner_id UUID NOT NULL, deleted_at TIMESTAMPTZ);
		CREATE TABLE workspace_members (id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL, user_id UUID NOT NULL, role TEXT NOT NULL, UNIQUE (workspace_id, user_id));
		CREATE TABLE api_tokens (id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL, user_id UUID NOT NULL, name TEXT NOT NULL,
			hashed_key TEXT NOT NULL UNIQUE, partial_key TEXT NOT NULL,
			scopes TEXT NOT NULL DEFAULT '*' CHECK (btrim(scopes) <> ''),
			expires_at TIMESTAMPTZ, last_used_at TIMESTAMPTZ, installation_id TEXT,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(), updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW());
		CREATE TABLE api_keys (id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			user_id UUID NOT NULL, workspace_id UUID NOT NULL, name TEXT NOT NULL,
			key_hash TEXT NOT NULL UNIQUE, key_prefix TEXT NOT NULL, scopes TEXT[] NOT NULL DEFAULT '{}',
			last_used_at TIMESTAMPTZ, expires_at TIMESTAMPTZ, revoked_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW());
		CREATE TABLE audit_logs (id BIGSERIAL PRIMARY KEY, workspace_id UUID, user_id UUID, action TEXT,
			resource_type TEXT, resource_id TEXT, description TEXT, ip_address TEXT, user_agent TEXT,
			change_set JSONB, created_at TIMESTAMPTZ NOT NULL DEFAULT NOW());
	`); err != nil {
		t.Fatalf("create tables: %v", err)
	}
	return pool
}

func pgExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func hashKey(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// waitFor polls a count query until it reaches want. Resolve and auditlog write
// from goroutines; the test must not close the pool under them.
func waitFor(t *testing.T, pool *pgxpool.Pool, want int, sql string, args ...any) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var n int
		if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err == nil && n == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d rows: %s", want, sql)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Against PostgreSQL: a token or a Settings -> API key works on the public API
// only while its creator owns or belongs to a live workspace.
func TestPGResolveFollowsMembership(t *testing.T) {
	pool := tokensTestPool(t)
	ctx := context.Background()
	owner, member, ws := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgExec(t, pool, `INSERT INTO users (id, email) VALUES ($1, 'owner@example.com'), ($2, 'member@example.com')`, owner, member)
	pgExec(t, pool, `INSERT INTO workspaces (id, owner_id) VALUES ($1, $2)`, ws, owner)
	pgExec(t, pool, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'editor')`, ws, member)

	ownerTok, memberTok, memberKey := "trims_owner_token", "trims_member_token", "trims_member_dashboard_key"
	pgExec(t, pool, `INSERT INTO api_tokens (workspace_id, user_id, name, hashed_key, partial_key, scopes)
		VALUES ($1, $2, 'o', $3, 'x', 'links.read'), ($1, $4, 'm', $5, 'y', 'links.read')`,
		ws, owner, hashKey(ownerTok), member, hashKey(memberTok))
	pgExec(t, pool, `INSERT INTO api_keys (user_id, workspace_id, name, key_hash, key_prefix, scopes)
		VALUES ($1, $2, 'k', $3, 'trims_m', '{read:links}')`, member, ws, hashKey(memberKey))

	for _, raw := range []string{ownerTok, memberTok, memberKey} {
		info, err := Resolve(ctx, raw)
		if err != nil || info.WorkspaceID != ws {
			t.Fatalf("Resolve(%s) = %+v, %v; want the workspace", raw, info, err)
		}
	}
	waitFor(t, pool, 2, `SELECT COUNT(*) FROM api_tokens WHERE last_used_at IS NOT NULL`)
	waitFor(t, pool, 1, `SELECT COUNT(*) FROM api_keys WHERE last_used_at IS NOT NULL`)

	// A Settings -> API key's last_used_at is written at most once a minute.
	var first, second time.Time
	_ = pool.QueryRow(ctx, `SELECT last_used_at FROM api_keys`).Scan(&first)
	if _, err := Resolve(ctx, memberKey); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	_ = pool.QueryRow(ctx, `SELECT last_used_at FROM api_keys`).Scan(&second)
	if !second.Equal(first) {
		t.Errorf("last_used_at rewritten within a minute: %v then %v", first, second)
	}

	// The member leaves: both of their credentials stop; the owner's does not.
	pgExec(t, pool, `DELETE FROM workspace_members WHERE user_id = $1`, member)
	for _, raw := range []string{memberTok, memberKey} {
		if info, err := Resolve(ctx, raw); err == nil {
			t.Errorf("Resolve(%s) after removal = %+v, want an error", raw, info)
		}
	}
	if _, err := Resolve(ctx, ownerTok); err != nil {
		t.Errorf("owner token stopped working: %v", err)
	}

	// A banned owner and a deleted workspace end the owner's token too.
	pgExec(t, pool, `INSERT INTO banned_emails (email) VALUES ('owner@example.com')`)
	if _, err := Resolve(ctx, ownerTok); err == nil {
		t.Error("banned owner's token still resolves")
	}
	pgExec(t, pool, `DELETE FROM banned_emails`)
	pgExec(t, pool, `UPDATE workspaces SET deleted_at = NOW()`)
	if _, err := Resolve(ctx, ownerTok); err == nil {
		t.Error("token for a deleted workspace still resolves")
	}
	// Let the last last_used_at writes land before the pool closes.
	time.Sleep(100 * time.Millisecond)
}

func sessionPost(path, body, userID string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	ctx := context.WithValue(r.Context(), auth.UserIDKey, userID)
	ctx = context.WithValue(ctx, auth.AuthMethodKey, auth.AuthMethodSession)
	return r.WithContext(ctx)
}

// Creating a token needs API access on the token's own workspace plan.
// Also covers the name, expiresIn and scope checks on the same path.
func TestPGCreateTokenChecksWorkspacePlanAndInput(t *testing.T) {
	pool := tokensTestPool(t)
	owner, free, paid := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgExec(t, pool, `INSERT INTO users (id, email) VALUES ($1, 'owner@example.com')`, owner)
	pgExec(t, pool, `INSERT INTO workspaces (id, owner_id) VALUES ($1, $3), ($2, $3)`, free, paid, owner)

	prev := workspacePlanHasAPIAccess
	t.Cleanup(func() { workspacePlanHasAPIAccess = prev })
	workspacePlanHasAPIAccess = func(ctx context.Context, wsID string) (bool, error) { return wsID == paid, nil }

	create := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		HandleTokens(rec, sessionPost("/api/tokens", body, owner))
		return rec
	}

	rec := create(`{"name":"ci","workspaceId":"` + free + `"}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "upgrade_required") {
		t.Fatalf("free workspace: status %d, body %s; want 403 upgrade_required", rec.Code, rec.Body.String())
	}

	for _, bad := range []string{
		`{"name":"` + strings.Repeat("n", maxTokenNameLen+1) + `","workspaceId":"` + paid + `"}`,
		`{"name":"ci","workspaceId":"` + paid + `","expiresIn":315360001}`,
		`{"name":"ci","workspaceId":"` + paid + `","scopes":"links.read admin"}`,
		`{"name":"   ","workspaceId":"` + paid + `"}`,
	} {
		if rec := create(bad); rec.Code != http.StatusBadRequest {
			t.Errorf("body %.80s: status %d, want 400", bad, rec.Code)
		}
	}

	rec = create(`{"name":"  ci  ","workspaceId":"` + paid + `","scopes":"links.read links.read tags.read","expiresIn":3600}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("paid workspace: status %d, body %s", rec.Code, rec.Body.String())
	}
	var out struct{ Key, Name, Scopes string }
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if !strings.HasPrefix(out.Key, "trims_") || out.Name != "ci" || out.Scopes != "links.read tags.read" {
		t.Errorf("created %+v", out)
	}
	var n int
	_ = pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM api_tokens WHERE workspace_id = $1`, free).Scan(&n)
	if n != 0 {
		t.Errorf("%d tokens were created for the free workspace", n)
	}
	waitFor(t, pool, 1, `SELECT COUNT(*) FROM audit_logs WHERE action = 'token.created'`)
}

// The token screen reports the workspace's own allowance.
func TestPGListReportsWorkspaceAllowance(t *testing.T) {
	pool := tokensTestPool(t)
	owner, ws := uuid.NewString(), uuid.NewString()
	pgExec(t, pool, `INSERT INTO users (id, email) VALUES ($1, 'owner@example.com')`, owner)
	pgExec(t, pool, `INSERT INTO workspaces (id, owner_id) VALUES ($1, $2)`, ws, owner)

	prev := planLimits
	t.Cleanup(func() { planLimits = prev })
	var asked string
	SetPlanLimits(func(ctx context.Context, workspaceID string) apiquota.Limits {
		asked = workspaceID
		return apiquota.Limits{RequestsPerMonth: 1000, RatePerMinute: 10}
	})
	r := httptest.NewRequest(http.MethodGet, "/api/tokens?workspaceId="+ws, nil)
	ctx := context.WithValue(r.Context(), auth.UserIDKey, owner)
	ctx = context.WithValue(ctx, auth.AuthMethodKey, auth.AuthMethodSession)
	rec := httptest.NewRecorder()
	HandleTokens(rec, r.WithContext(ctx))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"quota":1000`) {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	if asked != ws {
		t.Errorf("allowance looked up for %q, want the workspace %q", asked, ws)
	}
}
