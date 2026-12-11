package biomig

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Applies migration 066 in a throwaway schema and asserts the result.
func TestBioMigrationApplies(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TRIMS_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TRIMS_TEST_DATABASE_URL unset")
	}
	ctx := context.Background()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Skipf("cannot connect: %v", err)
	}
	defer conn.Close(ctx)

	schema := fmt.Sprintf("bio_mig_test_%d", time.Now().UnixNano())
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	defer conn.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
	if _, err := conn.Exec(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatalf("search_path: %v", err)
	}
	conn.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pgcrypto")

	// Minimal parents the migration references.
	stubs := `
		CREATE TABLE workspaces (id UUID PRIMARY KEY, deleted_at TIMESTAMPTZ);
		CREATE TABLE users (id UUID PRIMARY KEY);
		CREATE TABLE links (id UUID PRIMARY KEY, alias TEXT, deleted_at TIMESTAMPTZ);
	`
	if _, err := conn.Exec(ctx, stubs); err != nil {
		t.Fatalf("stubs: %v", err)
	}

	up, err := os.ReadFile("../../migrations/066_bio_pages.sql")
	if err != nil {
		t.Fatalf("read up: %v", err)
	}
	if _, err := conn.Exec(ctx, string(up)); err != nil {
		t.Fatalf("APPLY FAILED: %v", err)
	}

	// Every table must exist.
	want := []string{
		"bio_pages", "bio_page_versions", "bio_assets", "bio_products", "bio_customers",
		"bio_orders", "bio_blocks", "bio_bookings", "bio_email_flows",
		"bio_email_broadcasts", "bio_autdm_connections", "bio_autdm_rules",
		"bio_autdm_events", "bio_page_events", "bio_templates", "bio_ai_generations",
		"bio_webhook_events",
	}
	for _, tbl := range want {
		var n int
		if err := conn.QueryRow(ctx,
			"SELECT COUNT(*) FROM pg_tables WHERE schemaname=$1 AND tablename=$2",
			schema, tbl).Scan(&n); err != nil || n != 1 {
			t.Errorf("table %s missing (n=%d err=%v)", tbl, n, err)
		}
	}

	// The deferred circular FK must be present on this schema's table.
	//
	// Scoped by conrelid rather than by name alone: an unscoped check would pass as
	// soon as any other schema had a constraint with that name.
	var fk int
	conn.QueryRow(ctx, `
		SELECT COUNT(*) FROM pg_constraint
		 WHERE conname = 'fk_bio_pages_current_version'
		   AND conrelid = 'bio_pages'::regclass
	`).Scan(&fk)
	if fk != 1 {
		t.Errorf("fk_bio_pages_current_version not created on this schema (got %d)", fk)
	}

	// Partitioning must be in place.
	var parts int
	conn.QueryRow(ctx, `SELECT COUNT(*) FROM pg_class c
		 JOIN pg_inherits i ON i.inhparent = c.oid
		WHERE c.relname = 'bio_page_events'`).Scan(&parts)
	if parts < 6 {
		t.Errorf("expected >=6 partitions on bio_page_events, got %d", parts)
	}

	// Idempotency: re-applying must be a no-op, because the runner re-runs a file
	// that failed part-way through.
	if _, err := conn.Exec(ctx, string(up)); err != nil {
		t.Fatalf("RE-APPLY FAILED (migration is not idempotent, so a partial failure is unrecoverable): %v", err)
	}

	// A row must insert, proving the CHECKs and defaults are usable.
	wsID := "11111111-1111-1111-1111-111111111111"
	uID := "22222222-2222-2222-2222-222222222222"
	conn.Exec(ctx, "INSERT INTO workspaces (id) VALUES ($1::uuid)", wsID)
	conn.Exec(ctx, "INSERT INTO users (id) VALUES ($1::uuid)", uID)
	if _, err := conn.Exec(ctx,
		"INSERT INTO bio_pages (workspace_id, created_by, slug) VALUES ($1::uuid,$2::uuid,'testslug')",
		wsID, uID); err != nil {
		t.Errorf("insert bio_page failed: %v", err)
	}
	// Event insert must route into a partition.
	if _, err := conn.Exec(ctx, `INSERT INTO bio_page_events (page_id, workspace_id, event_type, created_at)
		VALUES ($1::uuid, $1::uuid, 'page_view', NOW())`, wsID); err != nil {
		t.Errorf("insert bio_page_event failed: %v", err)
	}

	// Down must remove everything.
	down, err := os.ReadFile("../../migrations/066_bio_pages.down.sql")
	if err != nil {
		t.Fatalf("read down: %v", err)
	}
	if _, err := conn.Exec(ctx, string(down)); err != nil {
		t.Fatalf("DOWN FAILED: %v", err)
	}
	for _, tbl := range want {
		var n int
		conn.QueryRow(ctx,
			"SELECT COUNT(*) FROM pg_tables WHERE schemaname=$1 AND tablename=$2", schema, tbl).Scan(&n)
		if n != 0 {
			t.Errorf("table %s survived the down migration", tbl)
		}
	}
}
