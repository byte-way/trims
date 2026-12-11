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
)

func utmTemplatesHandler(w http.ResponseWriter, r *http.Request) {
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
	if workspaceID == "" {
		errorResponse(w, "workspace parameter required", 400)
		return
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}

	switch r.Method {
	case http.MethodGet:
		query := `SELECT id::text, name, source, medium, campaign, term, content, created_at, updated_at
			FROM utm_templates WHERE workspace_id = $1 ORDER BY name ASC`
		rows, err := db.Pool.Query(ctx, query, workspaceID)
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
		defer rows.Close()

		templates := []map[string]any{}
		for rows.Next() {
			var id, name, source, medium, campaign, term, content string
			var createdAt, updatedAt time.Time
			if err := rows.Scan(&id, &name, &source, &medium, &campaign, &term, &content, &createdAt, &updatedAt); err == nil {
				templates = append(templates, map[string]any{
					"id":         id,
					"name":       name,
					"source":     source,
					"medium":     medium,
					"campaign":   campaign,
					"term":       term,
					"content":    content,
					"created_at": createdAt,
					"updated_at": updatedAt,
				})
			}
		}
		jsonResponse(w, map[string]any{"utm_templates": templates}, 200)

	case http.MethodPost:
		var req struct {
			WorkspaceID string `json:"workspace_id"`
			Name        string `json:"name"`
			Source      string `json:"source"`
			Medium      string `json:"medium"`
			Campaign    string `json:"campaign"`
			Term        string `json:"term"`
			Content     string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}

		req.Name = strings.TrimSpace(req.Name)
		if req.Name == "" {
			errorResponse(w, "name is required", 400)
			return
		}

		var templateID string
		err := db.Pool.QueryRow(ctx,
			`INSERT INTO utm_templates (workspace_id, name, source, medium, campaign, term, content, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, NOW(), NOW())
			 RETURNING id::text`,
			workspaceID, req.Name, req.Source, req.Medium, req.Campaign, req.Term, req.Content).Scan(&templateID)
		if err != nil {
			if strings.Contains(err.Error(), "duplicate") {
				errorResponse(w, "Template name already exists in this workspace", 409)
				return
			}
			errorResponse(w, "Failed to create template", 500)
			return
		}

		jsonResponse(w, map[string]any{
			"utm_template": map[string]any{
				"id":       templateID,
				"name":     req.Name,
				"source":   req.Source,
				"medium":   req.Medium,
				"campaign": req.Campaign,
				"term":     req.Term,
				"content":  req.Content,
			},
		}, 201)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

func utmTemplatePatchHandler(w http.ResponseWriter, r *http.Request) {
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

	// Extract template ID from URL: /api/utm-templates/:id
	templateID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/utm-templates/"), "/")
	if templateID == "" || strings.Contains(templateID, "/") {
		errorResponse(w, "Not found", 404)
		return
	}

	var req struct {
		Name     *string `json:"name"`
		Source   *string `json:"source"`
		Medium   *string `json:"medium"`
		Campaign *string `json:"campaign"`
		Term     *string `json:"term"`
		Content  *string `json:"content"`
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
	if req.Source != nil {
		updates = append(updates, fmt.Sprintf("source = $%d", argIdx))
		args = append(args, *req.Source)
		argIdx++
	}
	if req.Medium != nil {
		updates = append(updates, fmt.Sprintf("medium = $%d", argIdx))
		args = append(args, *req.Medium)
		argIdx++
	}
	if req.Campaign != nil {
		updates = append(updates, fmt.Sprintf("campaign = $%d", argIdx))
		args = append(args, *req.Campaign)
		argIdx++
	}
	if req.Term != nil {
		updates = append(updates, fmt.Sprintf("term = $%d", argIdx))
		args = append(args, *req.Term)
		argIdx++
	}
	if req.Content != nil {
		updates = append(updates, fmt.Sprintf("content = $%d", argIdx))
		args = append(args, *req.Content)
		argIdx++
	}

	if len(updates) == 0 {
		errorResponse(w, "No fields to update", 400)
		return
	}

	updates = append(updates, "updated_at = NOW()")

	// Role-enforcing authorization; the previous inline subquery was
	// membership-only and let read-only roles edit templates.
	if !requireResourceAccess(w, r, "utm_templates", templateID, userID) {
		return
	}

	args = append(args, templateID)
	query := fmt.Sprintf(`UPDATE utm_templates SET %s WHERE id::text = $%d RETURNING id`,
		strings.Join(updates, ", "), argIdx)
	var updatedID string
	err := db.Pool.QueryRow(ctx, query, args...).Scan(&updatedID)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Template not found", 404)
		return
	}
	if err != nil {
		if strings.Contains(err.Error(), "duplicate") {
			errorResponse(w, "Template name already exists in this workspace", 409)
			return
		}
		errorResponse(w, "Failed to update template", 500)
		return
	}

	jsonResponse(w, map[string]any{"success": true}, 200)
}

func utmTemplateDeleteHandler(w http.ResponseWriter, r *http.Request) {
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

	// Extract template ID from URL: /api/utm-templates/:id
	templateID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/utm-templates/"), "/")
	if templateID == "" || strings.Contains(templateID, "/") {
		errorResponse(w, "Not found", 404)
		return
	}

	// Role-enforcing authorization (see utmTemplatePatchHandler).
	if !requireResourceAccess(w, r, "utm_templates", templateID, userID) {
		return
	}

	var deletedID string
	err := db.Pool.QueryRow(ctx,
		`DELETE FROM utm_templates WHERE id::text = $1 RETURNING id`, templateID).Scan(&deletedID)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Template not found", 404)
		return
	}
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}

	jsonResponse(w, map[string]any{"success": true}, 200)
}
