package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
)

const membershipTestDDL = `
	CREATE TABLE workspaces (id UUID PRIMARY KEY, owner_id UUID, deleted_at TIMESTAMPTZ);
	CREATE TABLE workspace_members (id UUID PRIMARY KEY DEFAULT gen_random_uuid(), workspace_id UUID,
		user_id UUID, role TEXT, updated_at TIMESTAMPTZ);
	CREATE TABLE api_keys (id UUID PRIMARY KEY DEFAULT gen_random_uuid(), user_id UUID,
		workspace_id UUID, revoked_at TIMESTAMPTZ);
	CREATE TABLE api_tokens (id UUID PRIMARY KEY DEFAULT gen_random_uuid(), user_id UUID, workspace_id UUID);
	CREATE TABLE subscriptions (workspace_id UUID, plan TEXT, status TEXT,
		stripe_subscription_id TEXT, current_period_end TIMESTAMPTZ);
	CREATE TABLE links (id UUID PRIMARY KEY DEFAULT gen_random_uuid(), short_code TEXT, alias TEXT,
		user_id UUID, workspace_id UUID, deleted_at TIMESTAMPTZ, updated_at TIMESTAMPTZ, created_at TIMESTAMPTZ DEFAULT NOW())`

func apiKeyTestState(t *testing.T, ctx context.Context, userID, workspaceID string) (activeKeys, tokens int) {
	t.Helper()
	if err := db.Pool.QueryRow(ctx, `SELECT
		(SELECT COUNT(*) FROM api_keys WHERE user_id = $1::uuid AND workspace_id = $2::uuid AND revoked_at IS NULL),
		(SELECT COUNT(*) FROM api_tokens WHERE user_id = $1::uuid AND workspace_id = $2::uuid)`,
		userID, workspaceID).Scan(&activeKeys, &tokens); err != nil {
		t.Fatal(err)
	}
	return
}

// A removed or departed admin kept their API keys and tokens for the workspace,
// and the legacy key path does not re-check membership.
func TestPGRemovalAndLeaveRevokeTheMembersCredentials(t *testing.T) {
	pool := testPG(t, membershipTestDDL)
	ctx := context.Background()
	owner, member, ws, other := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	memberRow := uuid.NewString()
	testPGExec(t, pool, `INSERT INTO workspaces (id, owner_id) VALUES ($1::uuid, $2::uuid), ($3::uuid, $4::uuid)`, ws, owner, other, uuid.NewString())
	testPGExec(t, pool, `INSERT INTO workspace_members (id, workspace_id, user_id, role) VALUES ($1::uuid, $2::uuid, $3::uuid, 'admin'), (gen_random_uuid(), $4::uuid, $3::uuid, 'admin')`,
		memberRow, ws, member, other)
	for _, w := range []string{ws, other} {
		testPGExec(t, pool, `INSERT INTO api_keys (user_id, workspace_id) VALUES ($1::uuid, $2::uuid)`, member, w)
		testPGExec(t, pool, `INSERT INTO api_tokens (user_id, workspace_id) VALUES ($1::uuid, $2::uuid)`, member, w)
	}

	rec := httptest.NewRecorder()
	teamMemberHandler(rec, httptest.NewRequest(http.MethodDelete, "/api/team/members/"+memberRow, nil).WithContext(testPGSession(owner)))
	if rec.Code != http.StatusOK {
		t.Fatalf("remove member: %d %s", rec.Code, rec.Body.String())
	}
	if k, tk := apiKeyTestState(t, ctx, member, ws); k != 0 || tk != 0 {
		t.Errorf("removed member keeps %d keys and %d tokens for the workspace", k, tk)
	}
	if k, tk := apiKeyTestState(t, ctx, member, other); k != 1 || tk != 1 {
		t.Errorf("credentials for another workspace were touched: %d keys, %d tokens", k, tk)
	}

	rec = httptest.NewRecorder()
	workspaceLeaveHandler(rec, httptest.NewRequest(http.MethodPost, "/api/workspaces/"+other+"/leave", nil).WithContext(testPGSession(member)), other)
	if rec.Code != http.StatusOK {
		t.Fatalf("leave: %d %s", rec.Code, rec.Body.String())
	}
	if k, tk := apiKeyTestState(t, ctx, member, other); k != 0 || tk != 0 {
		t.Errorf("departed member keeps %d keys and %d tokens", k, tk)
	}
}

// Ownership transfer, leaving and promo redemption are account actions, and a
// key bound to one workspace reached the creator's other workspaces.
func TestPGAccountActionsRefuseAPIKeys(t *testing.T) {
	testPG(t, membershipTestDDL)
	user, ws := uuid.NewString(), uuid.NewString()
	keyCtx := context.WithValue(context.WithValue(context.Background(), auth.UserIDKey, user), auth.AuthMethodKey, auth.AuthMethodAPIKey)
	keyCtx = context.WithValue(keyCtx, auth.WorkspaceIDKey, uuid.NewString())
	for name, call := range map[string]func(http.ResponseWriter, *http.Request){
		"transfer": func(w http.ResponseWriter, r *http.Request) { workspaceTransferHandler(w, r, ws) },
		"leave":    func(w http.ResponseWriter, r *http.Request) { workspaceLeaveHandler(w, r, ws) },
		"leaveAll": leaveWorkspacesHandler,
		"promo":    promoRedeemHandler,
	} {
		rec := httptest.NewRecorder()
		call(rec, httptest.NewRequest(http.MethodPost, "/api/x", strings.NewReader(`{"user_id":"`+uuid.NewString()+`","code":"X","workspaceId":"`+ws+`"}`)).WithContext(keyCtx))
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s with an API key: status %d, want 403", name, rec.Code)
		}
	}
}

// Deleting an account removed every link the user ever made, including links
// in other people's workspaces.
func TestPGAccountDeletionKeepsTeamLinks(t *testing.T) {
	pool := testPG(t, membershipTestDDL)
	ctx := context.Background()
	user, teammate, owned, team := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	testPGExec(t, pool, `INSERT INTO links (short_code, user_id, workspace_id) VALUES
		('personal', $1::uuid, NULL), ('owned', $1::uuid, $2::uuid), ('team', $1::uuid, $3::uuid), ('mate', $4::uuid, $3::uuid)`,
		user, owned, team, teammate)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := softDeleteAccountLinks(ctx, tx, user, []string{owned}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(ctx, `SELECT short_code FROM links WHERE deleted_at IS NULL ORDER BY short_code`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var live []string
	for rows.Next() {
		var c string
		_ = rows.Scan(&c)
		live = append(live, c)
	}
	if strings.Join(live, ",") != "mate,team" {
		t.Errorf("live links after deletion = %v, want [mate team]", live)
	}
}

// One link's workspace decides the plan and the history of a request about it,
// whatever ?workspace= or ?workspace_id= say.
func TestPGAnalyticsScopeFollowsTheLink(t *testing.T) {
	pool := testPG(t, membershipTestDDL)
	ctx := context.Background()
	user, free, paid := uuid.NewString(), uuid.NewString(), uuid.NewString()
	testPGExec(t, pool, `INSERT INTO workspaces (id, owner_id) VALUES ($1::uuid, $2::uuid), ($3::uuid, $4::uuid)`, free, user, paid, uuid.NewString())
	testPGExec(t, pool, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1::uuid, $2::uuid, 'viewer')`, paid, user)
	testPGExec(t, pool, `INSERT INTO subscriptions (workspace_id, plan, status, stripe_subscription_id) VALUES ($1::uuid, 'pro', 'active', 'sub_test_1')`, paid)
	testPGExec(t, pool, `INSERT INTO links (short_code, user_id, workspace_id) VALUES ('freelink', $1::uuid, $2::uuid), ('paidlink', $1::uuid, $3::uuid)`, user, free, paid)

	session := testPGSession(user)
	req := func(query string, c context.Context) *http.Request {
		return httptest.NewRequest(http.MethodGet, "/api/analytics/summary?"+query, nil).WithContext(c)
	}
	for _, c := range []struct {
		query    string
		ctx      context.Context
		advanced bool
		days     int
	}{
		{"alias=freelink&workspace=" + paid + "&days=365", session, false, 30},
		{"shortCode=freelink&workspace_id=" + paid + "&days=365", session, false, 30},
		{"workspace=" + paid + "&days=365", session, true, 365},
		{"alias=paidlink&days=365", session, true, 365},
	} {
		r := req(c.query, c.ctx)
		plan, err := analyticsRequestPlan(ctx, r, user, "")
		if err != nil {
			t.Fatal(err)
		}
		if got := plan.AnalyticsLevel == "advanced"; got != c.advanced {
			t.Errorf("%s: advanced = %v, want %v", c.query, got, c.advanced)
		}
		if hw := analyticsWindowFromRequest(ctx, r, user); hw.Days != c.days {
			t.Errorf("%s: history %d days, want %d", c.query, hw.Days, c.days)
		}
	}
	// A key bound to the free workspace does not borrow its creator's best plan.
	keyCtx := context.WithValue(context.WithValue(ctx, auth.UserIDKey, user), auth.WorkspaceIDKey, free)
	if plan, _ := analyticsRequestPlan(ctx, req("days=365", keyCtx), user, ""); plan.AnalyticsLevel == "advanced" {
		t.Error("key bound to a free workspace got the paid plan")
	}
	// ?workspace_id= now scopes the codes too, not only the plan.
	codes, err := resolveUserCodes(ctx, user, req("workspace_id="+paid, session))
	if err != nil || strings.Join(codes, ",") != "paidlink" {
		t.Errorf("codes for ?workspace_id= = %v (%v), want [paidlink]", codes, err)
	}
	// The standalone export refuses a free workspace's link on a paid ?workspace=.
	rec := httptest.NewRecorder()
	analyticsExportHandler(rec, httptest.NewRequest(http.MethodGet, "/api/analytics-export?format=csv&shortCode=freelink&workspace="+paid, nil).WithContext(session))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "upgrade_required") {
		t.Errorf("export of a free link: %d %s", rec.Code, rec.Body.String())
	}
}
