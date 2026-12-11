package app

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
)

// testPG creates a throwaway schema with ddl and points db.Pool at it for the
// test. It needs an explicitly configured test database and never reads a
// production DATABASE_URL.
func testPG(t *testing.T, ddl string) *pgxpool.Pool {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TRIMS_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TRIMS_TEST_DATABASE_URL is unset; this handler's SQL is unverified")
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
	schema := "trims_s5_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema+"; SET search_path TO "+schema+"; "+ddl); err != nil {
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
	// Handlers log on error paths; the global logger is nil in tests.
	previousLogger := logger
	logger = zap.NewNop()
	t.Cleanup(func() { logger = previousLogger })
	return pool
}

// testPGSession is a signed-in dashboard session for userID.
func testPGSession(userID string) context.Context {
	ctx := context.WithValue(context.Background(), auth.UserIDKey, userID)
	return context.WithValue(ctx, auth.AuthMethodKey, auth.AuthMethodSession)
}

func testPGExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}
