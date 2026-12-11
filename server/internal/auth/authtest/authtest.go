// Package authtest is test support for the login, session and admin code: a
// private Postgres schema loaded with the real migration chain, and helpers to
// seed users and workspaces in it.
//
// It is imported only by _test.go files, so it never reaches a production
// binary. Tests that use it skip when TRIMS_TEST_DATABASE_URL is unset, the same
// convention as the other Postgres tests in this repo, so a plain
// `go test ./...` still passes everywhere.
package authtest

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/migrations"
)

// setupLockID serialises extension creation across test binaries that share one
// database (go test runs packages in parallel).
const setupLockID int64 = 7348112011

// PG points db.Pool at a new schema holding the real migration chain and returns
// the pool. Everything is dropped when the test ends, and db.Pool is restored.
//
// Bio migrations are not loaded: bio pages are out of scope, and nothing else
// depends on their tables.
func PG(t testing.TB) *pgxpool.Pool {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TRIMS_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TRIMS_TEST_DATABASE_URL is not set; this database test did not run")
	}
	ctx := context.Background()

	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Skipf("cannot reach TRIMS_TEST_DATABASE_URL: %v", err)
	}
	defer admin.Close(ctx)

	schema := fmt.Sprintf("s1test_%d_%06d", time.Now().UnixNano(), rand.Intn(1000000))
	// Extensions are per database, so they live in public where every test
	// schema can see them. A migration's own create extension IF NOT EXISTS then
	// finds them and does nothing.
	for _, q := range []string{
		fmt.Sprintf("SELECT pg_advisory_lock(%d)", setupLockID),
		"CREATE EXTENSION IF NOT EXISTS pgcrypto WITH SCHEMA public",
		"CREATE EXTENSION IF NOT EXISTS citext WITH SCHEMA public",
		fmt.Sprintf("SELECT pg_advisory_unlock(%d)", setupLockID),
		"CREATE SCHEMA " + schema,
	} {
		if _, err := admin.Exec(ctx, q); err != nil {
			t.Fatalf("test database setup (%s): %v", q, err)
		}
	}

	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse TRIMS_TEST_DATABASE_URL: %v", err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	cfg.MaxConns = 8
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("open test pool: %v", err)
	}

	prev := db.Pool
	db.Pool = pool
	t.Cleanup(func() {
		db.Pool = prev
		pool.Close()
		c, err := pgx.Connect(context.Background(), dsn)
		if err != nil {
			return
		}
		defer c.Close(context.Background())
		_, _ = c.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	})

	if err := migrations.Run(ctx, migrationCopy(t)); err != nil {
		t.Fatalf("load migrations into %s: %v", schema, err)
	}
	return pool
}

// migrationCopy returns a directory holding the repo's up-migrations without the
// bio ones, for migrations.Run.
func migrationCopy(t testing.TB) string {
	t.Helper()
	src := filepath.Join(repoRoot(t), "migrations")
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	dst := t.TempDir()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".sql") || strings.HasSuffix(name, ".down.sql") ||
			strings.Contains(strings.ToLower(name), "bio") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(dst, name), b, 0o600); err != nil {
			t.Fatalf("copy %s: %v", name, err)
		}
	}
	return dst
}

func repoRoot(t testing.TB) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}

// User inserts a user and returns its id. verified sets email_verified.
func User(t testing.TB, email string, verified bool) string {
	t.Helper()
	var id string
	if err := db.Pool.QueryRow(context.Background(),
		`INSERT INTO users (email, name, email_verified) VALUES ($1, 'Test User', $2) RETURNING id::text`,
		email, verified).Scan(&id); err != nil {
		t.Fatalf("insert user %s: %v", email, err)
	}
	return id
}

// Workspace inserts a workspace owned by ownerID and returns its id.
func Workspace(t testing.TB, ownerID, slug string) string {
	t.Helper()
	var id string
	if err := db.Pool.QueryRow(context.Background(),
		`INSERT INTO workspaces (owner_id, name, slug) VALUES ($1, $2, $2) RETURNING id::text`,
		ownerID, slug).Scan(&id); err != nil {
		t.Fatalf("insert workspace %s: %v", slug, err)
	}
	if _, err := db.Pool.Exec(context.Background(),
		`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, id, ownerID); err != nil {
		t.Fatalf("insert owner membership: %v", err)
	}
	return id
}

// Member adds userID to workspaceID with role.
func Member(t testing.TB, workspaceID, userID, role string) {
	t.Helper()
	if _, err := db.Pool.Exec(context.Background(),
		`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3)`,
		workspaceID, userID, role); err != nil {
		t.Fatalf("insert member: %v", err)
	}
}

// Exec runs a statement and fails the test on error.
func Exec(t testing.TB, sql string, args ...any) {
	t.Helper()
	if _, err := db.Pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

// Scalar runs a single-value query and scans it into dest.
func Scalar(t testing.TB, dest any, sql string, args ...any) {
	t.Helper()
	if err := db.Pool.QueryRow(context.Background(), sql, args...).Scan(dest); err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
}
