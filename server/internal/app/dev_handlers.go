package app

import (
	"encoding/json"
	"net/http"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
	"go.uber.org/zap"
)

// devGrantPlanHandler is a development-only convenience for granting a workspace
// a subscription plan without going through Stripe. It is registered only when
// APP_ENV=development and requires the caller to own the target workspace. It
// also invalidates the plan cache so the change takes effect immediately.
func devGrantPlanHandler(w http.ResponseWriter, r *http.Request) {
	// Explicit APP_ENV=development only: cfg.Env defaults to development when
	// APP_ENV is unset, which made this a free paid plan on such a host.
	if !devEndpointsEnabled() {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	var req struct {
		WorkspaceID string `json:"workspaceId"`
		Plan        string `json:"plan"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	switch req.Plan {
	case "free", "basic", "pro", "intermediate", "advanced":
	default:
		errorResponse(w, "Invalid plan", 400)
		return
	}
	// Only the workspace owner may change its plan.
	var ownerID string
	if err := db.Pool.QueryRow(ctx, `SELECT COALESCE(owner_id::text,'') FROM workspaces WHERE id = $1 AND deleted_at IS NULL`, req.WorkspaceID).Scan(&ownerID); err != nil {
		errorResponse(w, "Workspace not found", 404)
		return
	}
	if ownerID != userID {
		errorResponse(w, "Only the workspace owner can change the plan", 403)
		return
	}
	status := "active"
	if req.Plan == "free" {
		status = "canceled"
	}
	_, err := db.Pool.Exec(ctx, `
		INSERT INTO subscriptions (workspace_id, plan, status, current_period_end)
		VALUES ($1, $2, $3, NOW() + INTERVAL '30 days')
		ON CONFLICT (workspace_id)
		DO UPDATE SET plan = EXCLUDED.plan, status = EXCLUDED.status,
		              current_period_end = EXCLUDED.current_period_end, updated_at = NOW()
	`, req.WorkspaceID, req.Plan, status)
	if err != nil {
		logger.Error("dev grant plan", zap.Error(err))
		errorResponse(w, "Failed to set plan", 500)
		return
	}
	db.Pool.Exec(ctx, `UPDATE workspaces SET plan = $1 WHERE id = $2`, req.Plan, req.WorkspaceID)
	// Invalidate cached plan for the owner so gating reflects the change now.
	saas.InvalidatePlanCache(userID)
	saas.InvalidateWorkspacePlanCache(req.WorkspaceID)
	jsonResponse(w, map[string]any{"success": true, "plan": req.Plan}, 200)
}
