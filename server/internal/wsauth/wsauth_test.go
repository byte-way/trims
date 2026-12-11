package wsauth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/byte-way/trims/server/internal/auth"
)

func req(ctx context.Context) *http.Request {
	return httptest.NewRequest(http.MethodGet, "/x", nil).WithContext(ctx)
}

func TestTrustedWorkspaceOnlyForAPIKeys(t *testing.T) {
	ws := "11111111-1111-1111-1111-111111111111"
	session := context.WithValue(context.Background(), auth.WorkspaceIDKey, ws)
	session = context.WithValue(session, auth.AuthMethodKey, auth.AuthMethodSession)
	if got := TrustedWorkspace(req(session)); got != "" {
		t.Fatalf("session-supplied workspace must not be trusted, got %q", got)
	}
	key := context.WithValue(context.Background(), auth.WorkspaceIDKey, ws)
	key = context.WithValue(key, auth.AuthMethodKey, auth.AuthMethodAPIKey)
	if got := TrustedWorkspace(req(key)); got != ws {
		t.Fatalf("API key workspace should be trusted, got %q", got)
	}
}

func TestRequireAPIKeyCannotNameAnotherWorkspace(t *testing.T) {
	own := "11111111-1111-1111-1111-111111111111"
	other := "22222222-2222-2222-2222-222222222222"
	ctx := context.WithValue(context.Background(), auth.WorkspaceIDKey, own)
	ctx = context.WithValue(ctx, auth.AuthMethodKey, auth.AuthMethodAPIKey)
	w := httptest.NewRecorder()
	if Require(w, req(ctx), other, "viewer") {
		t.Fatal("an API key must not reach another workspace")
	}
	if w.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d", w.Code)
	}
	// Without a database the creator's role cannot be confirmed, so even the
	// key's own workspace is refused (fails closed). The positive case is
	// TestAPIKeyActsWithCreatorsCurrentRole, which needs Postgres.
	w = httptest.NewRecorder()
	if Require(w, req(ctx), own, "admin") {
		t.Fatal("a key was trusted without checking its creator's role")
	}
}

func TestRequireRejectsAnonymousAndBlank(t *testing.T) {
	w := httptest.NewRecorder()
	if Require(w, req(context.Background()), "", "viewer") || w.Code != http.StatusBadRequest {
		t.Fatalf("blank workspace: %d", w.Code)
	}
	w = httptest.NewRecorder()
	if Require(w, req(context.Background()), "11111111-1111-1111-1111-111111111111", "viewer") || w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", w.Code)
	}
}

func TestRoleRejectsMalformedIDsWithoutQuerying(t *testing.T) {
	// db.Pool is nil in unit tests; a malformed id must short-circuit before it.
	if _, ok, err := Role(context.Background(), "not-a-uuid", "u"); ok || err != nil {
		t.Fatalf("malformed id: ok=%v err=%v", ok, err)
	}
}
