package apiquota

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/byte-way/trims/server/internal/db"
)

// quotaTestPool points db.Pool at a fresh schema holding api_usage_monthly
// (migration 048 column types).
func quotaTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TRIMS_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TRIMS_TEST_DATABASE_URL is not set; quota reseeding is unverified")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	schema := "trims_quota_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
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
		CREATE TABLE api_usage_monthly (
			workspace_id UUID NOT NULL, period_start DATE NOT NULL,
			requests BIGINT NOT NULL DEFAULT 0, updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY (workspace_id, period_start));
	`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	return pool
}

// A month counter that Redis loses mid-month continues from the persisted total
// instead of handing out a fresh allowance, including after a Redis restart
// that follows an earlier reseed.
func TestPGCheck_LostKeyContinuesFromPersistedTotal(t *testing.T) {
	pool := quotaTestPool(t)
	mr := withRedis(t)
	ctx := context.Background()
	ws := uuid.NewString()
	now := time.Now()
	if _, err := pool.Exec(ctx,
		`INSERT INTO api_usage_monthly (workspace_id, period_start, requests) VALUES ($1, $2::date, 50)`,
		ws, periodStart(now).Format("2006-01-02")); err != nil {
		t.Fatal(err)
	}
	lim := Limits{RequestsPerMonth: 52, RatePerMinute: 1000}

	if d := Check(ctx, ws, lim); d.Outcome != Allowed || d.QuotaUsed != 51 {
		t.Fatalf("first request of a cold key: %+v; want 51 used (50 persisted + 1)", d)
	}
	if d := Check(ctx, ws, lim); d.Outcome != Allowed || d.QuotaUsed != 52 {
		t.Fatalf("second request: %+v", d)
	}
	if d := Check(ctx, ws, lim); d.Outcome != QuotaExceeded {
		t.Fatalf("third request: %+v; want QuotaExceeded", d)
	}

	// Redis restarts in the middle of the month, in the same process.
	mr.Del(monthKey(ws, now))
	d := Check(ctx, ws, lim)
	if d.QuotaUsed < 50 {
		t.Fatalf("after Redis lost the key: %+v; the count restarted instead of continuing from 50", d)
	}

	// A total already over a (lowered) allowance refuses the request and leaves
	// the counter at the persisted total.
	mr.Del(monthKey(ws, now))
	d = Check(ctx, ws, Limits{RequestsPerMonth: 10, RatePerMinute: 1000})
	if d.Outcome != QuotaExceeded || d.QuotaUsed != 50 {
		t.Fatalf("over a lowered allowance: %+v; want QuotaExceeded with 50 used", d)
	}
	if got, _ := mr.Get(monthKey(ws, now)); got != "50" {
		t.Fatalf("counter = %s, want 50 (the refused request must not count)", got)
	}
}
