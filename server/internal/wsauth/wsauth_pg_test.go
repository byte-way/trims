package wsauth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/auth/authtest"
)

func keyRequest(userID, workspaceID string) *http.Request {
	ctx := context.WithValue(context.Background(), auth.UserIDKey, userID)
	ctx = context.WithValue(ctx, auth.WorkspaceIDKey, workspaceID)
	ctx = context.WithValue(ctx, auth.AuthMethodKey, auth.AuthMethodAPIKey)
	return req(ctx)
}

// An API key acts with its creator's current role, and stops
// working when the creator leaves the workspace.
func TestAPIKeyActsWithCreatorsCurrentRole(t *testing.T) {
	authtest.PG(t)
	owner := authtest.User(t, "owner@example.test", true)
	member := authtest.User(t, "member@example.test", true)
	ws := authtest.Workspace(t, owner, "acme")
	authtest.Member(t, ws, member, "admin")

	if !Require(httptest.NewRecorder(), keyRequest(member, ws), ws, "admin") {
		t.Fatal("an admin's key must keep admin rights in its workspace")
	}
	if !Require(httptest.NewRecorder(), keyRequest(owner, ws), ws, "admin") {
		t.Fatal("the owner's key must work in its workspace")
	}

	// Demoted to viewer: reads still work, admin actions do not.
	authtest.Exec(t, `UPDATE workspace_members SET role = 'viewer' WHERE workspace_id = $1 AND user_id = $2`, ws, member)
	rec := httptest.NewRecorder()
	if Require(rec, keyRequest(member, ws), ws, "admin") {
		t.Fatal("a demoted creator's key kept admin rights")
	}
	if rec.Code != http.StatusForbidden {
		t.Fatalf("demoted key: want 403, got %d", rec.Code)
	}
	if !Require(httptest.NewRecorder(), keyRequest(member, ws), ws, "viewer") {
		t.Fatal("a viewer's key should still read")
	}

	// Removed from the workspace: nothing works, and the workspace stays hidden.
	authtest.Exec(t, `DELETE FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, ws, member)
	rec = httptest.NewRecorder()
	if Require(rec, keyRequest(member, ws), ws, "viewer") {
		t.Fatal("a removed member's key still works")
	}
	if rec.Code != http.StatusNotFound {
		t.Fatalf("removed member's key: want 404, got %d", rec.Code)
	}
}
