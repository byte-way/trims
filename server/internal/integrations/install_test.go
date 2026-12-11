package integrations

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/byte-way/trims/server/internal/auth"
)

// The generic install must not write routing keys (Slack team id, HubSpot
// hub_id, AppsFlyer app ids) for integrations that have their own connect flow.
func TestGenericInstallRefusesOwnFlowSlugs(t *testing.T) {
	ctx := context.WithValue(context.Background(), auth.UserIDKey, "user-1")
	ctx = context.WithValue(ctx, auth.WorkspaceIDKey, "11111111-1111-1111-1111-111111111111")
	ctx = context.WithValue(ctx, auth.AuthMethodKey, auth.AuthMethodAPIKey)
	for _, slug := range []string{"hubspot", "slack", "HubSpot", "appsflyer", "shopify"} {
		body := `{"slug":"` + slug + `","credentials":{"hub_id":42}}`
		r := httptest.NewRequest(http.MethodPost, "/api/integrations/install", strings.NewReader(body)).WithContext(ctx)
		w := httptest.NewRecorder()
		HandleInstall(w, r)
		if w.Code != http.StatusConflict {
			t.Errorf("slug %q: status %d, want 409", slug, w.Code)
		}
	}
}
