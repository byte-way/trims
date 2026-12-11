package apitokens

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/byte-way/trims/server/internal/auth"
)

// internal/app gates POST /api/tokens on the API-access plan feature but registers
// /api/tokens/ without the gate. Create must only answer on the gated path, or
// a free account mints tokens with POST /api/tokens/.
func TestCreateOnlyOnGatedPath(t *testing.T) {
	for _, p := range []string{"/api/tokens/", "/api/tokens/abc", "/api/tokens/abc/def"} {
		rec := httptest.NewRecorder()
		HandleTokens(rec, httptest.NewRequest(http.MethodPost, p, strings.NewReader(`{"name":"ci"}`)))
		if rec.Code != http.StatusNotFound {
			t.Errorf("POST %s: status %d, want 404", p, rec.Code)
		}
	}
}

// A key must not mint or rotate keys: revoking a leaked key would not lock out
// a holder who had already made another one.
func TestMintingAndRotatingNeedSession(t *testing.T) {
	ctx := context.WithValue(context.Background(), auth.UserIDKey, "user-1")
	ctx = context.WithValue(ctx, auth.AuthMethodKey, auth.AuthMethodAPIKey)
	for _, p := range []string{"/api/tokens?workspaceId=ws-1", "/api/tokens/tok-1/rotate?workspaceId=ws-1"} {
		r := httptest.NewRequest(http.MethodPost, p, strings.NewReader(`{"name":"ci","scopes":"links.read"}`)).WithContext(ctx)
		rec := httptest.NewRecorder()
		HandleTokens(rec, r)
		if rec.Code != http.StatusForbidden {
			t.Errorf("POST %s with an API key: status %d, want 403", p, rec.Code)
		}
	}
}
