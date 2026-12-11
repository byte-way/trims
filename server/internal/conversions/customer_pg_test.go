package conversions

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/byte-way/trims/server/internal/db"
)

// These tests execute the customer lookup and sale writes against PostgreSQL.
// Each test uses its own schema; no existing application tables are touched.
func saleTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TRIMS_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TRIMS_TEST_DATABASE_URL is not set; PostgreSQL sale integration is unverified")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	schema := "trims_sale_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		admin.Close(ctx)
		t.Fatalf("create test schema: %v", err)
	}
	t.Cleanup(func() {
		_, err := admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		if err != nil {
			t.Errorf("drop test schema: %v", err)
		}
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
	// Minimal tables surrounding the lookup, with the production key and column
	// types. Ad delivery is unconfigured in this fixture.
	_, err = pool.Exec(ctx, `
		CREATE TABLE workspaces (id UUID PRIMARY KEY, conversion_enabled BOOLEAN DEFAULT TRUE);
		CREATE TABLE links (id UUID PRIMARY KEY, sales INT DEFAULT 0, sale_amount BIGINT DEFAULT 0);
		CREATE TABLE customers (
			id UUID PRIMARY KEY, workspace_id UUID NOT NULL, external_id TEXT,
			link_id UUID, stripe_customer_id TEXT, sales INT DEFAULT 0,
			sale_amount BIGINT DEFAULT 0, first_sale_at TIMESTAMPTZ,
			subscription_canceled_at TIMESTAMPTZ, updated_at TIMESTAMPTZ DEFAULT NOW(),
			UNIQUE (workspace_id, external_id)
		);
		CREATE TABLE identities (
			workspace_id UUID NOT NULL, customer_id UUID NOT NULL, type TEXT NOT NULL, value TEXT NOT NULL,
			UNIQUE (workspace_id, type, value)
		);
		CREATE TABLE conversion_dedupe (
			workspace_id UUID NOT NULL, event_id TEXT NOT NULL, event_type TEXT NOT NULL,
			result_id TEXT, PRIMARY KEY (workspace_id, event_id)
		);
		CREATE TABLE sale_events (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(), workspace_id UUID NOT NULL,
			customer_id UUID NOT NULL, link_id UUID, event_name TEXT, amount BIGINT,
			currency TEXT, payment_processor TEXT, invoice_id TEXT, recurring BOOLEAN,
			metadata JSONB, amount_minor BIGINT, occurred_at TIMESTAMPTZ, source TEXT, event_id TEXT
		);
	`)
	if err != nil {
		t.Fatalf("create sale fixture: %v", err)
	}
	return pool
}

func saleTestExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func TestPGSaleResolvesEmailFirstCustomerAndDeduplicatesRetry(t *testing.T) {
	pool := saleTestPool(t)
	ctx := context.Background()
	workspaceID, customerID, linkID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	saleTestExec(t, pool, `INSERT INTO workspaces (id) VALUES ($1)`, workspaceID)
	saleTestExec(t, pool, `INSERT INTO links (id) VALUES ($1)`, linkID)
	// An email-only identify creates a synthetic external_id. A later identify
	// with the site's user ID attaches that identity to the same customer.
	saleTestExec(t, pool, `INSERT INTO customers (id, workspace_id, external_id, link_id) VALUES ($1, $2, 'trims_generated', $3)`, customerID, workspaceID, linkID)
	saleTestExec(t, pool, `INSERT INTO identities VALUES ($1, $2, 'external_id', 'User_42')`, workspaceID, customerID)

	in := SaleInput{WorkspaceID: workspaceID, ExternalID: "User_42", Amount: 4900, Currency: "usd", EventID: "invoice_42"}
	first, err := RecordSale(ctx, in)
	if err != nil {
		t.Fatalf("sale after browser identify: %v", err)
	}
	if first.CustomerID != customerID || first.LinkID != linkID || first.SaleID == "" {
		t.Fatalf("sale lost customer/link attribution: %+v", first)
	}
	retry, err := RecordSale(ctx, in)
	if err != nil || !retry.Duplicate || retry.SaleID != first.SaleID {
		t.Fatalf("retry must return the existing sale: %+v, %v", retry, err)
	}
	var count, sales int
	var amount int64
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM sale_events WHERE customer_id = $1 AND link_id = $2`, customerID, linkID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("recorded %d sales, want 1", count)
	}
	for _, table := range []string{"customers", "links"} {
		id := customerID
		if table == "links" {
			id = linkID
		}
		if err := pool.QueryRow(ctx, "SELECT sales, sale_amount FROM "+table+" WHERE id = $1", id).Scan(&sales, &amount); err != nil {
			t.Fatal(err)
		}
		if sales != 1 || amount != 4900 {
			t.Errorf("%s counters = %d/%d, want 1/4900", table, sales, amount)
		}
	}
}

func TestPGExternalCustomerLookupFollowsMergesAndWorkspace(t *testing.T) {
	pool := saleTestPool(t)
	ctx := context.Background()
	workspaceID, otherWorkspace := uuid.NewString(), uuid.NewString()
	winner, loser, legacy, foreign := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	saleTestExec(t, pool, `INSERT INTO customers (id, workspace_id, external_id) VALUES ($1, $2, 'canonical'), ($3, $2, 'Merged_User'), ($4, $2, 'Legacy_User'), ($5, $6, 'Foreign_User')`, winner, workspaceID, loser, legacy, foreign, otherWorkspace)
	// A merge keeps the loser row but points the alias at the canonical winner.
	saleTestExec(t, pool, `INSERT INTO identities VALUES ($1, $2, 'external_id', 'Merged_User'), ($3, $4, 'external_id', 'Foreign_User'), ($1, $4, 'external_id', 'Invalid_Cross_Workspace')`, workspaceID, winner, otherWorkspace, foreign)
	for _, tc := range []struct {
		name, workspace, external, want string
	}{
		{"merged alias", workspaceID, "Merged_User", winner},
		{"trimmed identity", workspaceID, " Merged_User ", winner},
		{"legacy API customer", workspaceID, "Legacy_User", legacy},
		{"case remains significant", workspaceID, "merged_user", ""},
		{"foreign identity", workspaceID, "Foreign_User", ""},
		{"foreign customer", otherWorkspace, "Legacy_User", ""},
		{"inconsistent cross-workspace mapping", workspaceID, "Invalid_Cross_Workspace", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := findCustomerByExternalID(ctx, tc.workspace, tc.external)
			if tc.want == "" {
				if !errors.Is(err, pgx.ErrNoRows) {
					t.Fatalf("expected no customer, got %q (%v)", got, err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("customer = %q (%v), want %q", got, err, tc.want)
			}
		})
	}
}
