package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/jackc/pgx/v5"
)

func tagsHandler(w http.ResponseWriter, r *http.Request) {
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
		query := `SELECT id::text, name, color FROM tags WHERE workspace_id = $1 ORDER BY name ASC`
		rows, err := db.Pool.Query(ctx, query, workspaceID)
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
		defer rows.Close()

		tags := []map[string]any{}
		for rows.Next() {
			var id, name, color string
			if err := rows.Scan(&id, &name, &color); err == nil {
				tags = append(tags, map[string]any{
					"id":    id,
					"name":  name,
					"color": color,
				})
			}
		}
		jsonResponse(w, map[string]any{"tags": tags}, 200)

	case http.MethodPost:
		var req struct {
			WorkspaceID      string `json:"workspace_id"`
			WorkspaceIDCamel string `json:"workspaceId"`
			Name             string `json:"name"`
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
			req.Color = "#888888"
		}

		var tagID string
		err := db.Pool.QueryRow(ctx,
			`INSERT INTO tags (workspace_id, name, color) VALUES ($1, $2, $3) RETURNING id::text`,
			ws, req.Name, req.Color).Scan(&tagID)
		if err != nil {
			if strings.Contains(err.Error(), "duplicate") {
				errorResponse(w, "Tag name already exists in this workspace", 409)
				return
			}
			errorResponse(w, "Failed to create tag", 500)
			return
		}

		jsonResponse(w, map[string]any{
			"tag": map[string]any{
				"id":    tagID,
				"name":  req.Name,
				"color": req.Color,
			},
		}, 201)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

func tagPatchHandler(w http.ResponseWriter, r *http.Request) {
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

	// Extract tag ID from URL
	tagID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/tags/"), "/")
	if tagID == "" || strings.Contains(tagID, "/") {
		errorResponse(w, "Not found", 404)
		return
	}

	var req struct {
		Name  *string `json:"name"`
		Color *string `json:"color"`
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
	if req.Color != nil {
		updates = append(updates, fmt.Sprintf("color = $%d", argIdx))
		args = append(args, *req.Color)
		argIdx++
	}

	if len(updates) == 0 {
		errorResponse(w, "No fields to update", 400)
		return
	}

	// Authorize through the standard choke point. The previous inline subquery
	// checked workspace *membership* only, which skipped the editor+ rule that
	// requireWorkspaceAccess enforces on writes, so viewers and clients could
	// rename and recolour tags despite being read-only roles.
	if !requireResourceAccess(w, r, "tags", tagID, userID) {
		return
	}

	args = append(args, tagID)
	query := fmt.Sprintf(`UPDATE tags SET %s WHERE id::text = $%d RETURNING id`,
		strings.Join(updates, ", "), argIdx)
	var updatedID string
	err := db.Pool.QueryRow(ctx, query, args...).Scan(&updatedID)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Tag not found", 404)
		return
	}
	if err != nil {
		if strings.Contains(err.Error(), "duplicate") {
			errorResponse(w, "Tag name already exists in this workspace", 409)
			return
		}
		errorResponse(w, "Failed to update tag", 500)
		return
	}

	jsonResponse(w, map[string]any{"success": true}, 200)
}

func tagDeleteHandler(w http.ResponseWriter, r *http.Request) {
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

	// Extract tag ID from URL
	tagID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/tags/"), "/")
	if tagID == "" || strings.Contains(tagID, "/") {
		errorResponse(w, "Not found", 404)
		return
	}

	// Role-enforcing authorization (see tagPatchHandler): the previous inline
	// subquery let read-only roles delete tags.
	if !requireResourceAccess(w, r, "tags", tagID, userID) {
		return
	}

	var deletedID string
	err := db.Pool.QueryRow(ctx,
		`DELETE FROM tags WHERE id::text = $1 RETURNING id`, tagID).Scan(&deletedID)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Tag not found", 404)
		return
	}
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}

	jsonResponse(w, map[string]any{"success": true}, 200)
}
