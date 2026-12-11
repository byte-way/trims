package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// Branding values reach public dashboards, and the dashboard domain is
// registered with the Pages project and matched against request hosts.
func TestPGWorkspaceBrandingIsValidated(t *testing.T) {
	pool := testPG(t, `
		CREATE TABLE workspaces (id UUID PRIMARY KEY, owner_id UUID, name TEXT, slug TEXT, plan TEXT,
			description TEXT, logo_url TEXT, brand_color TEXT, favicon_url TEXT,
			custom_dashboard_domain TEXT, white_label BOOLEAN, deleted_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ DEFAULT NOW(), updated_at TIMESTAMPTZ DEFAULT NOW());
		CREATE TABLE workspace_members (workspace_id UUID, user_id UUID, role TEXT);
		CREATE TABLE subscriptions (workspace_id UUID, plan TEXT, status TEXT,
			stripe_subscription_id TEXT, current_period_end TIMESTAMPTZ);
		CREATE TABLE dashboards (id UUID, workspace_id UUID)`)
	t.Setenv("FRONTEND_URL", "https://trims.app")

	user, ws := uuid.NewString(), uuid.NewString()
	testPGExec(t, pool, `INSERT INTO workspaces (id, owner_id, name, slug, plan) VALUES ($1::uuid, $2::uuid, 'Acme', 'acme', 'pro')`, ws, user)
	testPGExec(t, pool, `INSERT INTO subscriptions (workspace_id, plan, status, stripe_subscription_id) VALUES ($1::uuid, 'pro', 'active', 'sub_test_1')`, ws)

	patch := func(body string) int {
		r := httptest.NewRequest(http.MethodPatch, "/api/workspaces/"+ws, strings.NewReader(body)).WithContext(testPGSession(user))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		workspaceItemHandler(rec, r, ws)
		return rec.Code
	}
	stored := func(col string) string {
		var v string
		if err := pool.QueryRow(context.Background(), `SELECT COALESCE(`+col+`, '') FROM workspaces WHERE id = $1::uuid`, ws).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}

	for _, c := range []struct {
		body string
		want int
	}{
		{`{"brand_color":"red;background:url(https://x.test)"}`, 400},
		{`{"brand_color":"#1a2b3c"}`, 200},
		{`{"logo_url":"javascript:alert(1)"}`, 400},
		{`{"logo_url":"data:image/svg+xml;base64,PHN2Zz4="}`, 400},
		{`{"logo_url":"https://cdn.acme.test/logo.png"}`, 200},
		{`{"custom_dashboard_domain":"dash.trims.app"}`, 400},
		{`{"custom_dashboard_domain":" Dash.Acme.com "}`, 200},
	} {
		if got := patch(c.body); got != c.want {
			t.Errorf("PATCH %s: status %d, want %d", c.body, got, c.want)
		}
	}
	if got := stored("brand_color"); got != "#1a2b3c" {
		t.Errorf("brand_color = %q", got)
	}
	if got := stored("logo_url"); got != "https://cdn.acme.test/logo.png" {
		t.Errorf("logo_url = %q", got)
	}
	if got := stored("custom_dashboard_domain"); got != "dash.acme.com" {
		t.Errorf("custom_dashboard_domain = %q, want it lower case", got)
	}
	// Clearing still works.
	if got := patch(`{"brand_color":"","logo_url":""}`); got != 200 || stored("logo_url") != "" {
		t.Errorf("clearing: status %d, logo %q", got, stored("logo_url"))
	}
}
