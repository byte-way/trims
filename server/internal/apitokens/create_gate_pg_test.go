package apitokens

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
)

// tokensPG points db.Pool at a throwaway schema with the tables token creation
// touches. It needs an explicitly configured test database.
func tokensPG(t *testing.T) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TRIMS_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TRIMS_TEST_DATABASE_URL is unset; token creation SQL is unverified")
	}
	ctx := context.Background()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	schema := "trims_tokens_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema+"; SET search_path TO "+schema+`;
		CREATE TABLE workspaces (id UUID PRIMARY KEY, owner_id UUID, deleted_at TIMESTAMPTZ);
		CREATE TABLE workspace_members (workspace_id UUID, user_id UUID, role TEXT);
		CREATE TABLE api_tokens (id UUID PRIMARY KEY DEFAULT gen_random_uuid(), workspace_id UUID,
			user_id UUID, name TEXT, hashed_key TEXT, partial_key TEXT, scopes TEXT,
			expires_at TIMESTAMPTZ, last_used_at TIMESTAMPTZ, created_at TIMESTAMPTZ DEFAULT NOW());
		CREATE TABLE audit_logs (workspace_id UUID, user_id UUID, action TEXT, resource_type TEXT,
			resource_id TEXT, description TEXT, ip_address TEXT, user_agent TEXT, change_set JSONB)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
		_ = conn.Close(ctx)
	})
	poolCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	poolCfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		t.Fatal(err)
	}
	previous := db.Pool
	db.Pool = pool
	t.Cleanup(func() { db.Pool = previous; pool.Close() })
}

// The dashboard names the workspace only in the body, where the route
// gate fell back to the caller's best plan. Creation must ask the plan of the
// workspace the token is for.
func TestPGCreateChecksTheTokensWorkspacePlan(t *testing.T) {
	tokensPG(t)
	ctx := context.Background()
	user, free := uuid.NewString(), uuid.NewString()
	if _, err := db.Pool.Exec(ctx, `INSERT INTO workspaces (id, owner_id) VALUES ($1::uuid, $2::uuid)`, free, user); err != nil {
		t.Fatal(err)
	}
	prev := workspacePlanHasAPIAccess
	t.Cleanup(func() { workspacePlanHasAPIAccess = prev })
	allow := false
	var asked []string
	workspacePlanHasAPIAccess = func(ctx context.Context, workspaceID string) (bool, error) {
		asked = append(asked, workspaceID)
		return allow, nil
	}

	session := context.WithValue(context.WithValue(ctx, auth.UserIDKey, user), auth.AuthMethodKey, auth.AuthMethodSession)
	create := func() int {
		r := httptest.NewRequest(http.MethodPost, "/api/tokens",
			strings.NewReader(`{"name":"ci","scopes":"links.read","workspaceId":"`+free+`"}`)).WithContext(session)
		rec := httptest.NewRecorder()
		HandleTokens(rec, r)
		return rec.Code
	}
	tokens := func() int {
		var n int
		if err := db.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM api_tokens WHERE workspace_id = $1::uuid`, free).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	if code := create(); code != http.StatusForbidden || tokens() != 0 {
		t.Fatalf("refused plan: status %d, %d tokens; want 403 and none", code, tokens())
	}
	if len(asked) != 1 || asked[0] != free {
		t.Fatalf("gate asked about %v, want [%s]", asked, free)
	}
	allow = true
	if code := create(); code != http.StatusCreated || tokens() != 1 {
		t.Fatalf("allowed plan: status %d, %d tokens; want 201 and one", code, tokens())
	}
	// Let the asynchronous audit write finish before the schema is dropped.
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var n int
		if err := db.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM audit_logs`).Scan(&n); err == nil && n > 0 {
			break
		}
	}
}
