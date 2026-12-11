package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// A key is bound to one workspace, so API access must be that
// workspace's plan. It was the caller's best plan anywhere, so a viewer of any
// paid workspace could mint keys for their own free one.
func TestPGCreateAPIKeyUsesTheKeysWorkspacePlan(t *testing.T) {
	pool := testPG(t, `
		CREATE TABLE workspaces (id UUID PRIMARY KEY, owner_id UUID, deleted_at TIMESTAMPTZ);
		CREATE TABLE workspace_members (workspace_id UUID, user_id UUID, role TEXT);
		CREATE TABLE subscriptions (workspace_id UUID, plan TEXT, status TEXT,
			stripe_subscription_id TEXT, current_period_end TIMESTAMPTZ);
		CREATE TABLE api_keys (id UUID PRIMARY KEY DEFAULT gen_random_uuid(), user_id UUID,
			workspace_id UUID, name TEXT, key_hash TEXT, key_prefix TEXT, scopes TEXT[])`)

	// The caller owns a free workspace and a paid one, and is a viewer of a
	// third, paid workspace.
	user, free, paid, other := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	testPGExec(t, pool, `INSERT INTO workspaces (id, owner_id) VALUES ($1::uuid, $2::uuid), ($3::uuid, $2::uuid), ($4::uuid, $5::uuid)`,
		free, user, paid, other, uuid.NewString())
	testPGExec(t, pool, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1::uuid, $2::uuid, 'viewer')`, other, user)
	testPGExec(t, pool, `INSERT INTO subscriptions (workspace_id, plan, status, stripe_subscription_id) VALUES
		($1::uuid, 'pro', 'active', 'sub_test_1'), ($2::uuid, 'pro', 'active', 'sub_test_2')`, paid, other)

	create := func(workspaceID string) int {
		r := httptest.NewRequest(http.MethodPost, "/api/keys?workspace="+other,
			strings.NewReader(`{"name":"ci","scopes":["read:links"],"workspace_id":"`+workspaceID+`"}`)).WithContext(testPGSession(user))
		rec := httptest.NewRecorder()
		createAPIKeyHandler(rec, r)
		return rec.Code
	}
	keys := func(workspaceID string) int {
		var n int
		if err := pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM api_keys WHERE workspace_id = $1::uuid`, workspaceID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	if code := create(free); code != http.StatusForbidden || keys(free) != 0 {
		t.Errorf("free workspace: status %d, %d keys; want 403 and none", code, keys(free))
	}
	if code := create(paid); code != http.StatusCreated || keys(paid) != 1 {
		t.Errorf("paid workspace: status %d, %d keys; want 201 and one", code, keys(paid))
	}
}
