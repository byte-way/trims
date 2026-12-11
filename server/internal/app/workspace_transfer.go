package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auditlog"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
)

// workspaceTransferHandler serves POST /api/workspaces/{id}/transfer {user_id}.
//
// Owner only. The target must already be an admin member of the workspace. The
// target becomes owner (workspaces.owner_id + member role 'owner') and the old
// owner stays on as admin. Runs in one transaction with the workspace row
// locked so two concurrent transfers can't both succeed.
func workspaceTransferHandler(w http.ResponseWriter, r *http.Request, workspaceID string) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	if !requireSessionAuth(w, r) {
		return
	}
	workspaceID = strings.TrimSpace(workspaceID)
	if !looksLikeUUID(workspaceID) {
		errorResponse(w, "Workspace not found", 404)
		return
	}
	var req struct {
		UserID string `json:"user_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	target := strings.TrimSpace(req.UserID)
	if !looksLikeUUID(target) {
		errorResponse(w, "user_id is required", 400)
		return
	}
	if target == userID {
		errorResponse(w, "You already own this workspace", 400)
		return
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer tx.Rollback(ctx)

	var ownerID, wsName string
	err = tx.QueryRow(ctx,
		`SELECT owner_id::text, COALESCE(name,'') FROM workspaces
		  WHERE id = $1::uuid AND deleted_at IS NULL FOR UPDATE`, workspaceID).Scan(&ownerID, &wsName)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Workspace not found", 404)
		return
	}
	if err != nil {
		logger.Error("workspace transfer: load", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	if ownerID != userID {
		// Members learn nothing beyond "not allowed"; non-members get 404.
		if _, isMember, _ := effectiveWorkspaceRole(ctx, workspaceID, userID); !isMember {
			errorResponse(w, "Workspace not found", 404)
			return
		}
		errorResponse(w, "Only the workspace owner can transfer ownership", 403)
		return
	}

	var targetRole, targetEmail string
	err = tx.QueryRow(ctx,
		`SELECT wm.role, COALESCE(u.email,'')
		   FROM workspace_members wm JOIN users u ON u.id = wm.user_id
		  WHERE wm.workspace_id = $1::uuid AND wm.user_id = $2::uuid AND u.deleted_at IS NULL`,
		workspaceID, target).Scan(&targetRole, &targetEmail)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "The new owner must be a member of this workspace", 400)
		return
	}
	if err != nil {
		logger.Error("workspace transfer: load target", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	if targetRole != "admin" {
		errorResponse(w, "Ownership can only be transferred to an admin. Promote this member to admin first.", 400)
		return
	}

	if _, err := tx.Exec(ctx,
		`UPDATE workspaces SET owner_id = $2::uuid, updated_at = NOW() WHERE id = $1::uuid`,
		workspaceID, target); err != nil {
		logger.Error("workspace transfer: update owner", zap.Error(err))
		errorResponse(w, "Failed to transfer ownership", 500)
		return
	}
	if _, err := tx.Exec(ctx,
		`UPDATE workspace_members SET role = 'owner', updated_at = NOW()
		  WHERE workspace_id = $1::uuid AND user_id = $2::uuid`, workspaceID, target); err != nil {
		logger.Error("workspace transfer: promote", zap.Error(err))
		errorResponse(w, "Failed to transfer ownership", 500)
		return
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO workspace_members (workspace_id, user_id, role, invited_by, joined_at, updated_at)
		 VALUES ($1::uuid, $2::uuid, 'admin', $3::uuid, NOW(), NOW())
		 ON CONFLICT (workspace_id, user_id) DO UPDATE SET role = 'admin', updated_at = NOW()`,
		workspaceID, userID, target); err != nil {
		logger.Error("workspace transfer: demote", zap.Error(err))
		errorResponse(w, "Failed to transfer ownership", 500)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		logger.Error("workspace transfer: commit", zap.Error(err))
		errorResponse(w, "Failed to transfer ownership", 500)
		return
	}

	saas.InvalidateWorkspacePlanCache(workspaceID)
	saas.InvalidatePlanCache(userID)
	saas.InvalidatePlanCache(target)

	auditlog.Record(ctx, auditlog.RecordParams{
		WorkspaceID:  workspaceID,
		UserID:       userID,
		Action:       "workspace.ownership_transferred",
		ResourceType: "workspace",
		ResourceID:   workspaceID,
		Description:  fmt.Sprintf("Transferred ownership of %q to %s; previous owner is now admin", wsName, targetEmail),
		IPAddress:    getClientIP(r),
		UserAgent:    r.UserAgent(),
	})
	recordActivity(ctx, workspaceID, userID, "workspace.ownership_transferred",
		"Transferred workspace ownership", targetEmail)

	jsonResponse(w, map[string]any{
		"success":       true,
		"workspace_id":  workspaceID,
		"owner_id":      target,
		"previous_role": "admin",
	}, 200)
}

// workspaceLeaveHandler serves POST /api/workspaces/{id}/leave.
//
// Removes the caller's own membership of one workspace. The owner cannot leave
// (transfer ownership or delete the workspace first); once ownership has been
// transferred the former owner is an admin and can leave here.
func workspaceLeaveHandler(w http.ResponseWriter, r *http.Request, workspaceID string) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	if !requireSessionAuth(w, r) {
		return
	}
	workspaceID = strings.TrimSpace(workspaceID)
	if !looksLikeUUID(workspaceID) {
		errorResponse(w, "Workspace not found", 404)
		return
	}
	var ownerID string
	err := db.Pool.QueryRow(ctx,
		`SELECT owner_id::text FROM workspaces WHERE id = $1::uuid AND deleted_at IS NULL`,
		workspaceID).Scan(&ownerID)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Workspace not found", 404)
		return
	}
	if err != nil {
		logger.Error("workspace leave: load", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	if ownerID == userID {
		errorResponse(w, "The owner can't leave a workspace. Transfer ownership to an admin first, or delete the workspace.", 400)
		return
	}
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		errorResponse(w, "Failed to leave the workspace", 500)
		return
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx,
		`DELETE FROM workspace_members WHERE workspace_id = $1::uuid AND user_id = $2::uuid AND role <> 'owner'`,
		workspaceID, userID)
	if err != nil {
		logger.Error("workspace leave: delete", zap.Error(err))
		errorResponse(w, "Failed to leave the workspace", 500)
		return
	}
	if tag.RowsAffected() == 0 {
		errorResponse(w, "Workspace not found", 404)
		return
	}
	err = revokeMemberCredentials(ctx, tx, workspaceID, userID)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		logger.Error("workspace leave: revoke credentials", zap.Error(err))
		errorResponse(w, "Failed to leave the workspace", 500)
		return
	}
	saas.InvalidatePlanCache(userID)
	recordActivity(ctx, workspaceID, userID, "workspace.member_left", "Left the workspace", "")
	jsonResponse(w, map[string]any{"success": true}, 200)
}

// revokeMemberCredentials revokes the API keys and deletes the developer tokens
// userID made for a workspace they no longer belong to. Run it in the same
// transaction as the membership change. A key keeps the authority of its bound
// workspace, and the legacy key path in auth.RequireAuth does not re-check
// membership, so without this a removed or departed admin would keep full API
// access to the workspace (customers, revenue, refunds, deletes).
func revokeMemberCredentials(ctx context.Context, ex dbExecer, workspaceID, userID string) error {
	if _, err := ex.Exec(ctx,
		`UPDATE api_keys SET revoked_at = NOW()
		  WHERE user_id = $1::uuid AND workspace_id = $2::uuid AND revoked_at IS NULL`,
		userID, workspaceID); err != nil {
		return err
	}
	_, err := ex.Exec(ctx,
		`DELETE FROM api_tokens WHERE user_id = $1::uuid AND workspace_id = $2::uuid`,
		userID, workspaceID)
	return err
}

// requireSessionAuth refuses API keys and developer tokens. Ownership transfer,
// leaving workspaces and promo redemption are account actions. A key is bound
// to one workspace and these handlers never checked that binding, so a
// full-scope key for workspace A could transfer, leave or redeem on its
// creator's other workspaces.
func requireSessionAuth(w http.ResponseWriter, r *http.Request) bool {
	if auth.IsSessionAuth(r.Context()) {
		return true
	}
	errorResponse(w, "This can only be done from a signed-in session", http.StatusForbidden)
	return false
}

// softDeleteAccountLinks removes a deleted account's personal links and the
// links of the workspaces it owned (ownedIDs). Links it made in someone else's
// workspace belong to that workspace and stay, so a removed member, or a viewer
// who once was an editor, cannot take a team's live links down by deleting
// their own account.
func softDeleteAccountLinks(ctx context.Context, ex dbExecer, userID string, ownedIDs []string) error {
	if ownedIDs == nil {
		ownedIDs = []string{}
	}
	_, err := ex.Exec(ctx, `UPDATE links SET deleted_at = NOW(), updated_at = NOW()
		WHERE user_id = $1 AND deleted_at IS NULL
		  AND (workspace_id IS NULL OR workspace_id = ANY($2::uuid[]))`, userID, ownedIDs)
	return err
}
