package embed

// access.go supplies the workspace membership check for the embed endpoints.
// Every handler checks that the caller belongs to the workspace a request names
// (or a token belongs to), so no account can mint, list or delete another
// workspace's embed tokens or read its click totals through them.
//
// The membership query mirrors workspaceAuthorized in internal/app; it is
// repeated here because internal/app cannot be imported.

import (
	"context"

	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
)

// workspacePlanAllows reports whether the workspace's own plan includes
// embeddable widgets (advanced analytics). A variable so tests can replace the
// plan lookup.
var workspacePlanAllows = func(ctx context.Context, workspaceID string) bool {
	plan, err := saas.GetWorkspacePlan(ctx, workspaceID)
	return err == nil && saas.HasFeature(plan, saas.FeatureAdvancedAnalytics)
}

// tokenWorkspace returns the workspace an embed token belongs to.
func tokenWorkspace(ctx context.Context, tokenID string) (string, error) {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var wsID string
	err := db.Pool.QueryRow(dbCtx, `SELECT workspace_id::text FROM embed_tokens WHERE id::text = $1`, tokenID).Scan(&wsID)
	return wsID, err
}
