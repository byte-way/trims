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

// Proves migration 067 blocks slug/alias collisions, in both directions.
//
// The whole value of moving this into the database is that it holds for every writer.
// So these tests write directly with SQL, no Go service layer involved, because
// that is the case an application-level check would miss.
//
// Each assertion has a matching control: a write that must succeed. A guard that
// rejects everything would pass a rejection-only test while breaking the product.

func setupNamespaceSchema(t *testing.T) (*pgx.Conn, string) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TRIMS_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TRIMS_TEST_DATABASE_URL unset — slug namespace guards are UNVERIFIED")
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

	schema := fmt.Sprintf("bio_ns_test_%d", time.Now().UnixNano())
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		conn.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
		conn.Close(context.Background())
	})
	if _, err := conn.Exec(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatalf("search_path: %v", err)
	}
	conn.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pgcrypto")

	// links carries the columns the trigger reads. domain_id distinguishes the
	// platform namespace from a customer's own domain.
	stubs := `
		CREATE TABLE workspaces (id UUID PRIMARY KEY, deleted_at TIMESTAMPTZ);
		CREATE TABLE users (id UUID PRIMARY KEY);
		CREATE TABLE links (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			alias TEXT,
			domain_id UUID,
			deleted_at TIMESTAMPTZ
		);
	`
	if _, err := conn.Exec(ctx, stubs); err != nil {
		t.Fatalf("stubs: %v", err)
	}
	for _, f := range []string{"066_bio_pages.sql", "067_bio_slug_namespace.sql"} {
		b, err := os.ReadFile("../../migrations/" + f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		if _, err := conn.Exec(ctx, string(b)); err != nil {
			t.Fatalf("apply %s: %v", f, err)
		}
	}
	ws := "11111111-1111-1111-1111-111111111111"
	conn.Exec(ctx, "INSERT INTO workspaces (id) VALUES ($1::uuid)", ws)
	conn.Exec(ctx, "INSERT INTO users (id) VALUES ($1::uuid)", ws)
	return conn, ws
}

func insertBioPage(conn *pgx.Conn, ws, slug string) error {
	_, err := conn.Exec(context.Background(),
		"INSERT INTO bio_pages (workspace_id, created_by, slug) VALUES ($1::uuid,$1::uuid,$2)", ws, slug)
	return err
}

func insertPlatformLink(conn *pgx.Conn, alias string) error {
	_, err := conn.Exec(context.Background(),
		"INSERT INTO links (alias, domain_id) VALUES ($1, NULL)", alias)
	return err
}

// A bio page must not be able to claim a path a live platform link already owns.
func TestBioPageCannotTakeExistingLinkAlias(t *testing.T) {
	conn, ws := setupNamespaceSchema(t)

	if err := insertPlatformLink(conn, "taken"); err != nil {
		t.Fatalf("seed link: %v", err)
	}
	err := insertBioPage(conn, ws, "taken")
	if err == nil {
		t.Fatal("bio page was allowed to claim an existing link's path — one of them would silently stop resolving")
	}
	if !strings.Contains(err.Error(), "short link") {
		t.Errorf("error should explain the conflict, got: %v", err)
	}

	// Case-insensitive: paths resolve case-insensitively, so the guard must too.
	if err := insertBioPage(conn, ws, "TAKEN"); err == nil {
		t.Error("case-different slug was allowed; trims.app/TAKEN and /taken are the same path")
	}

	// A free slug must still work, or the guard is just blocking everything.
	if err := insertBioPage(conn, ws, "totally-free"); err != nil {
		t.Errorf("a non-colliding slug must be allowed, got: %v", err)
	}
}

// And the reverse: a platform link must not be able to claim a live bio page's path.
// Covering only one direction leaves the hole open from the other side.
func TestPlatformLinkCannotTakeExistingBioSlug(t *testing.T) {
	conn, ws := setupNamespaceSchema(t)

	if err := insertBioPage(conn, ws, "mypage"); err != nil {
		t.Fatalf("seed bio page: %v", err)
	}
	err := insertPlatformLink(conn, "mypage")
	if err == nil {
		t.Fatal("link was allowed to claim an existing bio page's path")
	}
	if !strings.Contains(err.Error(), "bio page") {
		t.Errorf("error should explain the conflict, got: %v", err)
	}
	if err := insertPlatformLink(conn, "MyPage"); err == nil {
		t.Error("case-different alias was allowed")
	}

	// An unrelated alias must still be creatable.
	if err := insertPlatformLink(conn, "some-other-link"); err != nil {
		t.Errorf("a non-colliding alias must be allowed, got: %v", err)
	}
}

// Custom-domain links share no path with trims.app/<slug>, so they must not be
// blocked. Refusing them would be an arbitrary restriction on a paid feature.
func TestCustomDomainLinkIsNotBlocked(t *testing.T) {
	conn, ws := setupNamespaceSchema(t)

	if err := insertBioPage(conn, ws, "shared-name"); err != nil {
		t.Fatalf("seed bio page: %v", err)
	}
	domain := "33333333-3333-3333-3333-333333333333"
	_, err := conn.Exec(context.Background(),
		"INSERT INTO links (alias, domain_id) VALUES ($1, $2::uuid)", "shared-name", domain)
	if err != nil {
		t.Errorf("a custom-domain link must be allowed to reuse the name, got: %v", err)
	}
}

// A soft-deleted link frees its path. Otherwise deleting a link would leave its name
// permanently unusable, which users would experience as a bug.
func TestSoftDeletedLinkFreesThePath(t *testing.T) {
	conn, ws := setupNamespaceSchema(t)
	ctx := context.Background()

	if err := insertPlatformLink(conn, "recycled"); err != nil {
		t.Fatalf("seed link: %v", err)
	}
	// Blocked while live.
	if err := insertBioPage(conn, ws, "recycled"); err == nil {
		t.Fatal("expected the live link to block the slug")
	}
	// Soft-delete it.
	if _, err := conn.Exec(ctx,
		"UPDATE links SET deleted_at = NOW() WHERE lower(alias) = 'recycled'"); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	// Now the slug must be available.
	if err := insertBioPage(conn, ws, "recycled"); err != nil {
		t.Errorf("a soft-deleted link must free its path, got: %v", err)
	}
}

// Renaming into a collision must be blocked too, not just inserting. The trigger
// fires on update of slug for exactly this reason.
func TestRenameIntoCollisionIsBlocked(t *testing.T) {
	conn, ws := setupNamespaceSchema(t)
	ctx := context.Background()

	if err := insertPlatformLink(conn, "occupied"); err != nil {
		t.Fatalf("seed link: %v", err)
	}
	if err := insertBioPage(conn, ws, "safe-slug"); err != nil {
		t.Fatalf("seed bio page: %v", err)
	}
	_, err := conn.Exec(ctx, "UPDATE bio_pages SET slug = 'occupied' WHERE slug = 'safe-slug'")
	if err == nil {
		t.Fatal("renaming a bio page into an existing link's path was allowed")
	}

	// Renaming to a free slug must still work.
	if _, err := conn.Exec(ctx,
		"UPDATE bio_pages SET slug = 'still-free' WHERE slug = 'safe-slug'"); err != nil {
		t.Errorf("renaming to a free slug must be allowed, got: %v", err)
	}
}

// Two bio pages still cannot share a slug: the table's own UNIQUE must survive.
func TestBioSlugStillUniqueAmongstBioPages(t *testing.T) {
	conn, ws := setupNamespaceSchema(t)
	if err := insertBioPage(conn, ws, "duplicate-me"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := insertBioPage(conn, ws, "duplicate-me"); err == nil {
		t.Fatal("two bio pages were allowed the same slug")
	}
}

// Migration 068: the namespace guard is a configuration, so moving bio pages to their
// own domain is a config flip rather than a schema change.
//
// This is the test that makes the trims.ee plan credible. Without it, "the domain move
// is just config" is an assertion; with it, it is a verified property.

func setupWithMode(t *testing.T) (*pgx.Conn, string) {
	t.Helper()
	conn, ws := setupNamespaceSchema(t)
	b, err := os.ReadFile("../../migrations/068_bio_namespace_mode.sql")
	if err != nil {
		t.Fatalf("read 068: %v", err)
	}
	if _, err := conn.Exec(context.Background(), string(b)); err != nil {
		t.Fatalf("apply 068: %v", err)
	}
	return conn, ws
}

func setSharedNamespace(t *testing.T, conn *pgx.Conn, shared bool) {
	t.Helper()
	if _, err := conn.Exec(context.Background(),
		"UPDATE bio_config SET shared_namespace = $1, updated_at = NOW() WHERE id = TRUE", shared); err != nil {
		t.Fatalf("set mode: %v", err)
	}
}

// Default must be shared=true, matching how the system ships (bio on trims.app).
func TestNamespaceModeDefaultsToShared(t *testing.T) {
	conn, ws := setupWithMode(t)

	var shared bool
	if err := conn.QueryRow(context.Background(),
		"SELECT shared_namespace FROM bio_config WHERE id = TRUE").Scan(&shared); err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !shared {
		t.Fatal("default must be shared=true; failing open would let a page and a link claim the same path")
	}

	// And the guard still fires in that mode.
	if err := insertPlatformLink(conn, "guarded"); err != nil {
		t.Fatalf("seed link: %v", err)
	}
	if err := insertBioPage(conn, ws, "guarded"); err == nil {
		t.Error("guard should fire while the namespace is shared")
	}
}

// Flipping the flag must disable both guards, in both directions. That is what the
// domain move relies on.
func TestNamespaceModeFlipDisablesBothGuards(t *testing.T) {
	conn, ws := setupWithMode(t)
	ctx := context.Background()

	// Prove the guards are active first, so the flip below demonstrates a real change
	// rather than a test that never exercised them.
	if err := insertPlatformLink(conn, "shared-a"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := insertBioPage(conn, ws, "shared-a"); err == nil {
		t.Fatal("premise broken: guard was not active before the flip")
	}

	// Move bio pages to their own domain.
	setSharedNamespace(t, conn, false)

	// Direction 1: a bio page may now take a name a short link uses.
	if err := insertBioPage(conn, ws, "shared-a"); err != nil {
		t.Errorf("after the flip a bio page must be allowed to reuse a link name, got: %v", err)
	}

	// Direction 2: a short link may now take a name a bio page uses.
	if err := insertBioPage(conn, ws, "biopage-b"); err != nil {
		t.Fatalf("seed bio page: %v", err)
	}
	if err := insertPlatformLink(conn, "biopage-b"); err != nil {
		t.Errorf("after the flip a short link must be allowed to reuse a bio slug, got: %v", err)
	}

	// Flipping back must restore enforcement, so the mode is reversible.
	setSharedNamespace(t, conn, true)
	if err := insertPlatformLink(conn, "shared-a"); err == nil {
		t.Error("flipping back must restore the guard")
	}

	// Two bio pages still cannot share a slug regardless of mode: that is the table's
	// own UNIQUE, not the cross-namespace guard, and it must survive the flip.
	setSharedNamespace(t, conn, false)
	if err := insertBioPage(ctxConn(conn), ws, "biopage-b"); err == nil {
		t.Error("bio slug uniqueness must hold in every mode")
	}
	_ = ctx
}

// A truncated config table must fail closed (enforce), not open. Under-enforcing
// breaks a page; over-enforcing produces a visible error someone can act on.
func TestNamespaceModeFailsClosedWithoutConfig(t *testing.T) {
	conn, ws := setupWithMode(t)

	if _, err := conn.Exec(context.Background(), "DELETE FROM bio_config"); err != nil {
		t.Fatalf("clear config: %v", err)
	}
	if err := insertPlatformLink(conn, "noconfig"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := insertBioPage(conn, ws, "noconfig"); err == nil {
		t.Error("with no config row the guard must still fire (fail closed)")
	}
}

// ctxConn exists only so the call above reads naturally; the helpers take a *pgx.Conn.
func ctxConn(c *pgx.Conn) *pgx.Conn { return c }
