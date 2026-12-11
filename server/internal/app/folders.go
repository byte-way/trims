package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
)

func foldersHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	workspaceID := r.URL.Query().Get("workspace")

	switch r.Method {
	case http.MethodGet:
		if workspaceID == "" {
			errorResponse(w, "workspace parameter required", 400)
			return
		}
		if !requireWorkspaceAccess(w, r, workspaceID, userID) {
			return
		}
		query := `SELECT id::text, name, parent_folder_id::text, color, created_at, updated_at
			FROM folders WHERE workspace_id = $1 AND deleted_at IS NULL ORDER BY created_at ASC`
		rows, err := db.Pool.Query(ctx, query, workspaceID)
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
		defer rows.Close()

		folders := []map[string]any{}
		for rows.Next() {
			var id, name, color string
			var parentID *string
			var createdAt, updatedAt time.Time
			if err := rows.Scan(&id, &name, &parentID, &color, &createdAt, &updatedAt); err == nil {
				folders = append(folders, map[string]any{
					"id":               id,
					"name":             name,
					"parent_folder_id": parentID,
					"color":            color,
					"created_at":       createdAt,
					"updated_at":       updatedAt,
				})
			}
		}
		jsonResponse(w, map[string]any{"folders": folders}, 200)

	case http.MethodPost:
		var req struct {
			WorkspaceID      string `json:"workspace_id"`
			WorkspaceIDCamel string `json:"workspaceId"`
			Name             string `json:"name"`
			ParentFolderID   string `json:"parent_folder_id"`
			Color            string `json:"color"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}

		// Accept workspace from query param or body (snake_case or camelCase).
		ws := workspaceID
		if ws == "" {
			ws = req.WorkspaceID
		}
		if ws == "" {
			ws = req.WorkspaceIDCamel
		}
		if ws == "" {
			errorResponse(w, "workspace is required", 400)
			return
		}
		if !requireWorkspaceRoleAtLeast(w, r, ws, userID, "editor") {
			return
		}

		req.Name = strings.TrimSpace(req.Name)
		if req.Name == "" {
			errorResponse(w, "name is required", 400)
			return
		}
		if req.Color == "" {
			req.Color = "#6366F1"
		}
		// The parent must be a folder of the same workspace. Any folder id was
		// accepted here (PATCH already checked), so a folder could be nested under
		// another tenant's folder, and the foreign-key error told the caller
		// whether that folder id existed.
		if p := strings.TrimSpace(req.ParentFolderID); p != "" {
			okParent, perr := folderInWorkspace(ctx, p, ws)
			if perr != nil {
				logger.Error("validate parent folder", zap.Error(perr))
				errorResponse(w, "Database error", 500)
				return
			}
			if !okParent {
				errorResponse(w, "Parent folder not found", 404)
				return
			}
			req.ParentFolderID = p
		}

		var folderID string
		err := db.Pool.QueryRow(ctx,
			`INSERT INTO folders (workspace_id, name, parent_folder_id, color, created_at, updated_at)
			 VALUES ($1, $2, NULLIF($3,'')::uuid, $4, NOW(), NOW())
			 RETURNING id::text`,
			ws, req.Name, req.ParentFolderID, req.Color).Scan(&folderID)
		if err != nil {
			errorResponse(w, "Failed to create folder", 500)
			return
		}

		jsonResponse(w, map[string]any{
			"folder": map[string]any{
				"id":               folderID,
				"name":             req.Name,
				"parent_folder_id": req.ParentFolderID,
				"color":            req.Color,
			},
		}, 201)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

func folderPatchHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPatch {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requireDB(w) {
		return
	}

	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	// Extract folder ID from URL
	folderID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/folders/"), "/")
	if folderID == "" || strings.Contains(folderID, "/") {
		errorResponse(w, "Not found", 404)
		return
	}

	var req struct {
		Name           *string `json:"name"`
		ParentFolderID *string `json:"parent_folder_id"`
		Color          *string `json:"color"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	// Build dynamic update query
	updates := []string{}
	args := []any{}
	argIdx := 1

	if req.Name != nil {
		updates = append(updates, fmt.Sprintf("name = $%d", argIdx))
		args = append(args, strings.TrimSpace(*req.Name))
		argIdx++
	}
	if req.ParentFolderID != nil {
		updates = append(updates, fmt.Sprintf("parent_folder_id = $%d", argIdx))
		args = append(args, *req.ParentFolderID)
		argIdx++
	}
	if req.Color != nil {
		updates = append(updates, fmt.Sprintf("color = $%d", argIdx))
		args = append(args, *req.Color)
		argIdx++
	}

	if len(updates) == 0 {
		errorResponse(w, "No fields to update", 400)
		return
	}

	updates = append(updates, "updated_at = NOW()")

	// Authorize through the standard choke point so the editor+ rule applies to
	// this write. The previous inline subquery checked membership only, letting
	// read-only roles rename and re-parent folders.
	if !requireResourceAccess(w, r, "folders", folderID, userID) {
		return
	}
	// A re-parent has to stay inside the caller's own workspaces, so a folder
	// cannot be nested under another tenant's folder.
	if req.ParentFolderID != nil && strings.TrimSpace(*req.ParentFolderID) != "" {
		parentID := strings.TrimSpace(*req.ParentFolderID)
		if parentID == folderID {
			errorResponse(w, "A folder cannot be its own parent", 400)
			return
		}
		okParent, perr := folderAccessibleToUser(ctx, parentID, userID)
		if perr != nil {
			logger.Error("validate parent folder", zap.Error(perr))
			errorResponse(w, "Database error", 500)
			return
		}
		if !okParent {
			errorResponse(w, "Parent folder not found", 404)
			return
		}
	}

	args = append(args, folderID)
	query := fmt.Sprintf(`UPDATE folders SET %s
		WHERE id::text = $%d AND deleted_at IS NULL
		RETURNING id`, strings.Join(updates, ", "), argIdx)
	var updatedID string
	err := db.Pool.QueryRow(ctx, query, args...).Scan(&updatedID)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Folder not found", 404)
		return
	}
	if err != nil {
		errorResponse(w, "Failed to update folder", 500)
		return
	}

	jsonResponse(w, map[string]any{"success": true}, 200)
}

func folderDeleteHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requireDB(w) {
		return
	}

	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	// Extract folder ID from URL
	folderID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/folders/"), "/")
	if folderID == "" || strings.Contains(folderID, "/") {
		errorResponse(w, "Not found", 404)
		return
	}

	// Authorize through the standard choke point. The previous inline join
	// checked workspace membership only, so read-only roles (viewer/client)
	// could delete folders.
	if !requireResourceAccess(w, r, "folders", folderID, userID) {
		return
	}

	// Check if folder has links
	var linkCount int
	err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM links WHERE folder_id = $1 AND deleted_at IS NULL`,
		folderID).Scan(&linkCount)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}

	if linkCount > 0 {
		errorResponse(w, fmt.Sprintf("Cannot delete folder with active links (link_count: %d)", linkCount), 409)
		return
	}

	// Soft delete the folder
	_, err = db.Pool.Exec(ctx,
		`UPDATE folders SET deleted_at = NOW(), updated_at = NOW() WHERE id = $1`,
		folderID)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}

	jsonResponse(w, map[string]any{"success": true}, 200)
}
