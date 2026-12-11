package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// Per-link advanced analytics are gated on the link's own workspace.
// The caller's best plan (or a paid ?workspace=) opened them for a free
// workspace's link.
func TestPGPerLinkAnalyticsUseTheLinksWorkspacePlan(t *testing.T) {
	pool := testPG(t, `
		CREATE TABLE workspaces (id UUID PRIMARY KEY, owner_id UUID, deleted_at TIMESTAMPTZ);
		CREATE TABLE workspace_members (workspace_id UUID, user_id UUID, role TEXT);
		CREATE TABLE subscriptions (workspace_id UUID, plan TEXT, status TEXT,
			stripe_subscription_id TEXT, current_period_end TIMESTAMPTZ);
		CREATE TABLE links (id UUID PRIMARY KEY DEFAULT gen_random_uuid(), short_code TEXT,
			user_id UUID, workspace_id UUID, deleted_at TIMESTAMPTZ)`)

	// The caller owns a free workspace and is a viewer of a paid one.
	user, free, paid := uuid.NewString(), uuid.NewString(), uuid.NewString()
	testPGExec(t, pool, `INSERT INTO workspaces (id, owner_id) VALUES ($1::uuid, $2::uuid), ($3::uuid, $4::uuid)`,
		free, user, paid, uuid.NewString())
	testPGExec(t, pool, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1::uuid, $2::uuid, 'viewer')`, paid, user)
	testPGExec(t, pool, `INSERT INTO subscriptions (workspace_id, plan, status, stripe_subscription_id) VALUES ($1::uuid, 'pro', 'active', 'sub_test_1')`, paid)
	testPGExec(t, pool, `INSERT INTO links (short_code, user_id, workspace_id) VALUES ('freelink', $1::uuid, $2::uuid), ('paidlink', $1::uuid, $3::uuid)`,
		user, free, paid)

	get := func(path string) (int, string) {
		rec := httptest.NewRecorder()
		analyticsRouter(rec, httptest.NewRequest(http.MethodGet, path, nil).WithContext(testPGSession(user)))
		return rec.Code, rec.Body.String()
	}
	for _, p := range []string{"/api/analytics/devices/freelink", "/api/analytics/devices/freelink?workspace=" + paid} {
		if code, body := get(p); code != http.StatusForbidden || !strings.Contains(body, "upgrade_required") {
			t.Errorf("GET %s: status %d %s; want 403 upgrade_required", p, code, body)
		}
	}
	// The paid workspace's own link passes the gate (the handler then runs).
	if _, body := get("/api/analytics/devices/paidlink"); strings.Contains(body, "upgrade_required") {
		t.Errorf("paid workspace's link was refused: %s", body)
	}
}
