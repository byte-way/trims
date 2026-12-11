package bitlyimport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/auth/authtest"
	"github.com/byte-way/trims/server/internal/integrations/oauthstate"
)

const (
	ownWS   = "11111111-1111-1111-1111-111111111111"
	otherWS = "22222222-2222-2222-2222-222222222222"
)

func TestRequireWorkspaceAPIKeyKeepsItsOwnWorkspace(t *testing.T) {
	// The key's workspace wins over a ?workspaceId= naming someone else's.
	//
	// wsauth checks the key creator's current role in that workspace, so the
	// creator has to exist as a member: this needs Postgres and skips without it.
	authtest.PG(t)
	uid := authtest.User(t, "bitly-key@example.test", true)
	own := authtest.Workspace(t, uid, "bitly-own")
	ctx := context.WithValue(context.Background(), auth.UserIDKey, uid)
	ctx = context.WithValue(ctx, auth.WorkspaceIDKey, own)
	ctx = context.WithValue(ctx, auth.AuthMethodKey, auth.AuthMethodAPIKey)
	r := httptest.NewRequest(http.MethodGet, "/api/integrations/bitly/install?workspaceId="+otherWS, nil).WithContext(ctx)
	ws, ok := requireWorkspace(httptest.NewRecorder(), r, "admin")
	if !ok || ws != own {
		t.Fatalf("requireWorkspace = %q %v, want %q true", ws, ok, own)
	}
}

func TestRequireWorkspaceSessionNeedsMembership(t *testing.T) {
	// A cookie session: no workspace in context, so the query claim is checked.
	// db.Pool is nil in unit tests, so the caller is not a member: 404.
	ctx := context.WithValue(context.Background(), auth.UserIDKey, "user-1")
	ctx = context.WithValue(ctx, auth.AuthMethodKey, auth.AuthMethodSession)
	r := httptest.NewRequest(http.MethodGet, "/api/integrations/bitly/install?workspaceId="+otherWS, nil).WithContext(ctx)
	w := httptest.NewRecorder()
	if _, ok := requireWorkspace(w, r, "admin"); ok {
		t.Fatal("a session must not act on a workspace it is not a member of")
	}
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", w.Code)
	}

	w = httptest.NewRecorder()
	if _, ok := requireWorkspace(w, httptest.NewRequest(http.MethodGet, "/api/integrations/bitly/install", nil).WithContext(ctx), "admin"); ok || w.Code != http.StatusBadRequest {
		t.Fatalf("missing workspace: ok=%v status=%d", ok, w.Code)
	}
}

func TestHandleInstallRefusesNonMember(t *testing.T) {
	t.Setenv("BITLY_CLIENT_ID", "client")
	t.Setenv("INTEGRATIONS_STATE_SECRET", "state-secret")
	ctx := context.WithValue(context.Background(), auth.UserIDKey, "user-1")
	r := httptest.NewRequest(http.MethodGet, "/api/integrations/bitly/install?workspaceId="+otherWS, nil).WithContext(ctx)
	w := httptest.NewRecorder()
	HandleInstall(w, r)
	if w.Code == http.StatusFound {
		t.Fatal("install must not redirect to Bitly for a workspace the caller cannot administer")
	}
}

// Imported destinations get the link-creation checks. db.Pool is nil here, so
// a link reaching the insert would panic: refused links never get that far.
func TestPersistBitlyLinksSkipsUnsafeDestinations(t *testing.T) {
	links := []bitlyLink{
		{ID: "bit.ly/a1", LongURL: "javascript:alert(document.cookie)"},
		{ID: "bit.ly/a2", LongURL: "http://169.254.169.254/latest/meta-data"},
		{ID: "bit.ly/a3", LongURL: "http://127.1/"},
		{ID: "bit.ly/a4", LongURL: "data:text/html,<script>alert(1)</script>"},
	}
	created, err := persistBitlyLinks(context.Background(), ownWS, "user-1", nil, []string{"bit.ly"}, links)
	if err != nil || created != 0 {
		t.Fatalf("created = %d, err = %v; want 0, nil", created, err)
	}
}

func TestHandleCallbackRejectsOtherBrowser(t *testing.T) {
	t.Setenv("BITLY_CLIENT_ID", "client")
	t.Setenv("BITLY_CLIENT_SECRET", "secret")
	t.Setenv("INTEGRATIONS_STATE_SECRET", "state-secret")
	cfg := loadConfig()
	// A state issued to the attacker, arriving in a browser with no session.
	state, err := oauthstate.Issue(cfg.stateSecret, ownWS, "attacker")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/integrations/bitly/callback?code=abc&state="+state, nil)
	w := httptest.NewRecorder()
	HandleCallback(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403", w.Code)
	}
}
