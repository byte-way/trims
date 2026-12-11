package dashboards

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
)

// The dashboard sends the workspace in the body, where the route gate
// used the caller's best plan anywhere. Creating a dashboard must need the
// plan of the workspace it publishes.
func TestPGCreateDashboardChecksTheWorkspacePlan(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TRIMS_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TRIMS_TEST_DATABASE_URL is unset; dashboard plan check is unverified")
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
	schema := "trims_dash_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema+"; SET search_path TO "+schema+`;
		CREATE TABLE workspaces (id UUID PRIMARY KEY, owner_id UUID, deleted_at TIMESTAMPTZ);
		CREATE TABLE workspace_members (workspace_id UUID, user_id UUID, role TEXT);
		CREATE TABLE subscriptions (workspace_id UUID, plan TEXT, status TEXT,
			stripe_subscription_id TEXT, current_period_end TIMESTAMPTZ)`); err != nil {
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

	// The caller owns a free workspace and is a viewer of a paid one.
	user, free, paid := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO workspaces (id, owner_id) VALUES ($1::uuid, $2::uuid), ($3::uuid, $4::uuid)`, []any{free, user, paid, uuid.NewString()}},
		{`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1::uuid, $2::uuid, 'viewer')`, []any{paid, user}},
		{`INSERT INTO subscriptions (workspace_id, plan, status, stripe_subscription_id) VALUES ($1::uuid, 'pro', 'active', 'sub_test_1')`, []any{paid}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	session := context.WithValue(context.WithValue(ctx, auth.UserIDKey, user), auth.AuthMethodKey, auth.AuthMethodSession)
	rec := httptest.NewRecorder()
	HandleDashboards(rec, httptest.NewRequest(http.MethodPost, "/api/dashboards",
		strings.NewReader(`{"workspaceId":"`+free+`","name":"Launch"}`)).WithContext(session))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "upgrade_required") {
		t.Fatalf("free workspace: %d %s; want 403 upgrade_required", rec.Code, rec.Body.String())
	}
}
