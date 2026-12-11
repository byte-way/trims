package publicapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/byte-way/trims/server/internal/apiquota"
	"github.com/byte-way/trims/server/internal/apitokens"
)

// The quota counter belongs to the token's workspace, so its allowance must
// come from that workspace's plan, not the owner's best plan anywhere.
func TestMeterRequest_AsksForTheTokensWorkspace(t *testing.T) {
	prev := planLimits
	t.Cleanup(func() { planLimits = prev })
	var gotWorkspace string
	SetPlanLimits(func(ctx context.Context, workspaceID string) apiquota.Limits {
		gotWorkspace = workspaceID
		return apiquota.Limits{RequestsPerMonth: 1000, RatePerMinute: 10}
	})

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/v1/links", nil)
	meterRequest(rec, r, &apitokens.TokenInfo{ID: "tok-free", WorkspaceID: "ws-free", UserID: "u-1", Scopes: "*"})
	if gotWorkspace != "ws-free" {
		t.Fatalf("plan lookup got workspace %q; want ws-free", gotWorkspace)
	}
}
