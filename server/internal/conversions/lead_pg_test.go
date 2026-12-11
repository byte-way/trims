package conversions

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func leadTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := saleTestPool(t)
	saleTestExec(t, pool, `
		ALTER TABLE customers ALTER COLUMN id SET DEFAULT gen_random_uuid();
		ALTER TABLE customers
			ADD COLUMN name TEXT, ADD COLUMN email TEXT, ADD COLUMN avatar TEXT,
			ADD COLUMN click_id TEXT, ADD COLUMN country TEXT,
			ADD COLUMN workspace_connect_id TEXT, ADD COLUMN leads INT DEFAULT 0;
		ALTER TABLE links ADD COLUMN leads INT DEFAULT 0, ADD COLUMN last_lead_at TIMESTAMPTZ;
		CREATE TABLE lead_events (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(), workspace_id UUID,
			customer_id UUID, link_id UUID, click_id TEXT, event_name TEXT,
			metadata JSONB, occurred_at TIMESTAMPTZ, source TEXT, event_id TEXT
		);
	`)
	return pool
}

func TestPGRecordLeadCounterFailureRollsBackAndCanRetry(t *testing.T) {
	pool := leadTestPool(t)
	ctx := context.Background()
	saleTestExec(t, pool, `ALTER TABLE links ADD CONSTRAINT reject_lead_counter CHECK (leads = 0)`)
	workspaceID, customerID, linkID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	saleTestExec(t, pool, `INSERT INTO workspaces (id) VALUES ($1)`, workspaceID)
	saleTestExec(t, pool, `INSERT INTO links (id) VALUES ($1)`, linkID)
	saleTestExec(t, pool, `INSERT INTO customers (id, workspace_id, external_id, link_id) VALUES ($1, $2, 'user-lead', $3)`, customerID, workspaceID, linkID)
	in := LeadInput{WorkspaceID: workspaceID, ExternalID: "user-lead", EventID: "signup-one"}
	if result, err := RecordLead(ctx, in); err == nil {
		t.Fatalf("counter failure must not acknowledge a partially recorded lead: %+v", result)
	}
	var leads, claims, customerLeads, linkLeads int
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT COUNT(*) FROM lead_events), (SELECT COUNT(*) FROM conversion_dedupe),
		(SELECT leads FROM customers WHERE id = $1), (SELECT leads FROM links WHERE id = $2)`,
		customerID, linkID).Scan(&leads, &claims, &customerLeads, &linkLeads); err != nil {
		t.Fatal(err)
	}
	if leads != 0 || claims != 0 || customerLeads != 0 || linkLeads != 0 {
		t.Fatalf("failed lead persisted partial state: leads=%d claims=%d customer=%d link=%d", leads, claims, customerLeads, linkLeads)
	}
	saleTestExec(t, pool, `ALTER TABLE links DROP CONSTRAINT reject_lead_counter`)
	result, err := RecordLead(ctx, in)
	if err != nil || result.LeadID == "" || result.CustomerID != customerID || result.LinkID != linkID {
		t.Fatalf("retry after counter repair failed: %+v, %v", result, err)
	}
	retry, err := RecordLead(ctx, in)
	if err != nil || !retry.Duplicate || retry.LeadID != result.LeadID {
		t.Fatalf("completed lead retry must be idempotent: %+v, %v", retry, err)
	}
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT COUNT(*) FROM lead_events), (SELECT leads FROM customers WHERE id = $1),
		(SELECT leads FROM links WHERE id = $2)`, customerID, linkID).
		Scan(&leads, &customerLeads, &linkLeads); err != nil {
		t.Fatal(err)
	}
	if leads != 1 || customerLeads != 1 || linkLeads != 1 {
		t.Fatalf("retried lead counters disagree: leads=%d customer=%d link=%d", leads, customerLeads, linkLeads)
	}
}
