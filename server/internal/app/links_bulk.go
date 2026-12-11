package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
)

// linksWritableByUser filters linkIDs down to the links the caller may modify,
// using the same rule as authorizeLinkWrite: a workspace link needs editor+ in
// its workspace; a personal (no-workspace) link needs to be the caller's own.
//
// $3 is the API-key workspace binding (boundWorkspace): a key made for one
// workspace may not bulk-edit links in its creator's other workspaces. It is empty
// for dashboard sessions, which are unaffected. Same predicate as
// linksAccessibleToUser.
func linksWritableByUser(ctx context.Context, linkIDs []string, userID string) ([]string, error) {
	if len(linkIDs) == 0 || strings.TrimSpace(userID) == "" {
		return nil, nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	rows, err := db.Pool.Query(dbCtx,
		`SELECT l.id::text FROM links l
		 WHERE l.id = ANY($1::uuid[])
		   AND l.deleted_at IS NULL
		   AND (
		     (l.workspace_id IS NULL AND l.user_id::text = $2)
		     OR l.workspace_id IN (
		       SELECT w.id FROM workspaces w
		       LEFT JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id::text = $2
		       WHERE w.deleted_at IS NULL
		         AND (w.owner_id::text = $2 OR wm.role IN ('editor', 'admin', 'owner'))
		     )
		   )
		   AND ($3 = '' OR l.workspace_id IS NULL OR l.workspace_id::text = $3)`, linkIDs, userID, boundWorkspace(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// bulkUnarchiveHandler serves POST /api/links/bulk-unarchive {ids:[...]} -> {updated:n}.
// Same limits and editor+ checks as the bulk archive action.
func bulkUnarchiveHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	ids := make([]string, 0, len(req.IDs))
	for _, id := range req.IDs {
		if id = strings.TrimSpace(id); looksLikeUUID(id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		errorResponse(w, "ids required", 400)
		return
	}
	if len(ids) > MaxBulkLinks {
		errorResponse(w, fmt.Sprintf("You can only act on up to %d links per request. Got %d.", MaxBulkLinks, len(ids)),
			http.StatusUnprocessableEntity)
		return
	}
	writable, err := linksWritableByUser(ctx, ids, userID)
	if err != nil {
		logger.Error("bulk unarchive: resolve writable links", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	if len(writable) == 0 {
		errorResponse(w, "No matching links found", 404)
		return
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	tag, err := db.Pool.Exec(dbCtx,
		`UPDATE links SET archived = FALSE, updated_at = NOW() WHERE id = ANY($1::uuid[]) AND deleted_at IS NULL AND archived = TRUE`,
		writable)
	if err != nil {
		errorResponse(w, "Failed to unarchive links", 500)
		return
	}
	jsonResponse(w, map[string]any{"updated": tag.RowsAffected()}, 200)
}
