package publicapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/byte-way/trims/server/internal/apiquota"
	"github.com/byte-way/trims/server/internal/apitokens"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/wsauth"
)

func keyRequest(target string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, target, nil)
	info := &apitokens.TokenInfo{ID: "tok-1", WorkspaceID: keyWS, UserID: "user-1", Scopes: "*"}
	ctx := context.WithValue(r.Context(), TokenInfoKey, info)
	ctx = context.WithValue(ctx, WorkspaceKey, keyWS)
	ctx = context.WithValue(ctx, UserIDKey, "user-1")
	return r.WithContext(ctx)
}

// /api/v1 requests must carry the same auth context as an API key on
// the dashboard routes, so wsauth holds them to the key's workspace.
func TestBridgeAuthMarksAPIKeyRequests(t *testing.T) {
	r := BridgeAuth(keyRequest("/api/v1/links?workspace=" + otherWS))

	if got := wsauth.TrustedWorkspace(r); got != keyWS {
		t.Fatalf("TrustedWorkspace = %q, want the key's workspace %q", got, keyWS)
	}
	if auth.IsSessionAuth(r.Context()) {
		t.Error("a bridged API-key request must not count as a session")
	}
	if uid, _ := r.Context().Value(auth.UserIDKey).(string); uid != "user-1" {
		t.Errorf("auth.UserIDKey = %q", uid)
	}
	if q := r.URL.Query(); q.Get("workspace") != keyWS || q.Get("workspaceId") != keyWS {
		t.Errorf("query not pinned to the key's workspace: %s", r.URL.RawQuery)
	}

	// A workspace other than the key's is a 404 before any database lookup.
	rec := httptest.NewRecorder()
	if wsauth.Require(rec, r, otherWS, "viewer") || rec.Code != http.StatusNotFound {
		t.Errorf("Require(other workspace) = allowed or status %d, want 404", rec.Code)
	}
	// The key's own workspace is not trusted outright: wsauth confirms the
	// creator's current membership and role, so without a database the check fails
	// closed. The happy path (a current admin passes) is covered by wsauth's own
	// TestAPIKeyActsWithCreatorsCurrentRole, which runs against Postgres. No
	// production /api/v1 handler calls wsauth.Require; it guards the dashboard
	// routes, where a database is always present.
	if wsauth.Require(httptest.NewRecorder(), r, keyWS, "admin") {
		t.Error("Require(own workspace) was trusted without confirming the creator's role")
	}
}

func TestBridgeAuthLeavesOtherRequestsAlone(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/api/v1/links?workspace="+otherWS, nil)
	if got := BridgeAuth(r); got != r {
		t.Fatal("a request without a token must be returned unchanged")
	}
	if wsauth.TrustedWorkspace(r) != "" {
		t.Error("an unauthenticated request must not get a trusted workspace")
	}
}

// /api/v1 responses are one workspace's data and must never be stored by a
// shared cache. The header is set before authentication, so every response
// carries it.
func TestRequireAPIKeyMarksResponsesPrivate(t *testing.T) {
	h := RequireAPIKey("links.read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/links", nil))
	if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control = %q, want private, no-store", got)
	}
	if got := rec.Header().Values("Vary"); len(got) == 0 || got[len(got)-1] != "Authorization" {
		t.Errorf("Vary = %v, want Authorization", got)
	}
}

// Metering asks for the plan of the key's workspace, not the key
// creator's best plan anywhere.
func TestMeterRequestUsesKeyWorkspacePlan(t *testing.T) {
	prev := planLimits
	t.Cleanup(func() { planLimits = prev })
	var asked string
	SetPlanLimits(func(ctx context.Context, workspaceID string) apiquota.Limits {
		asked = workspaceID
		return apiquota.Limits{RequestsPerMonth: 50000, RatePerMinute: 30}
	})
	r := httptest.NewRequest(http.MethodGet, "/api/v1/links", nil)
	info := &apitokens.TokenInfo{ID: "tok-ws", WorkspaceID: "ws-billed", UserID: "user-elsewhere-paid"}
	if !meterRequest(httptest.NewRecorder(), r, info) {
		t.Fatal("request refused")
	}
	if asked != "ws-billed" {
		t.Errorf("plan looked up for %q, want the key's workspace ws-billed", asked)
	}
}
