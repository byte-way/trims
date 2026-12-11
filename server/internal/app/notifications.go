package app

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
)

// notificationHref maps hrefs stored by older builds onto routes that exist in
// the dashboard (/team, /billing, /webhooks are top-level pages, not under
// /settings). Unknown values pass through.
func notificationHref(href string) string {
	h := strings.TrimSpace(href)
	for _, legacy := range []struct{ from, to string }{
		{"/settings/team", "/team"}, {"/settings/members", "/team"},
		{"/settings/billing", "/billing"}, {"/settings/webhooks", "/webhooks"},
		{"/settings/api-tokens", "/api-tokens"}, {"/settings/audit-logs", "/audit-logs"},
	} {
		if h == legacy.from || strings.HasPrefix(h, legacy.from+"?") || strings.HasPrefix(h, legacy.from+"/") {
			return legacy.to + strings.TrimPrefix(h, legacy.from)
		}
	}
	return h
}

func notificationsHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	switch r.Method {
	case http.MethodGet:
		rows, err := db.Pool.Query(ctx,
			`SELECT id::text, COALESCE(notification_type,''), COALESCE(title,''), COALESCE(body,''),
			        COALESCE(href,''), read_at IS NOT NULL, created_at
			 FROM notifications WHERE user_id = $1 AND deleted_at IS NULL ORDER BY created_at DESC LIMIT 100`, userID)
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, typ, title, body, href string
			var read bool
			var createdAt time.Time
			if rows.Scan(&id, &typ, &title, &body, &href, &read, &createdAt) == nil {
				items = append(items, map[string]any{"id": id, "type": typ, "title": title, "desc": body, "href": notificationHref(href), "read": read, "time": createdAt})
			}
		}
		jsonResponse(w, map[string]any{"notifications": items}, 200)
	case http.MethodPatch:
		var req struct {
			ID      string `json:"id"`
			ReadAll bool   `json:"read_all"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		var err error
		if req.ReadAll {
			_, err = db.Pool.Exec(ctx, `UPDATE notifications SET read_at = COALESCE(read_at, NOW()) WHERE user_id = $1 AND deleted_at IS NULL`, userID)
		} else {
			_, err = db.Pool.Exec(ctx, `UPDATE notifications SET read_at = COALESCE(read_at, NOW()) WHERE id = $1 AND user_id = $2`, req.ID, userID)
		}
		if err != nil {
			errorResponse(w, "Failed to update notifications", 500)
			return
		}
		jsonResponse(w, map[string]any{"success": true}, 200)
	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

func notificationDeleteHandler(w http.ResponseWriter, r *http.Request) {
	// requireDB: a nil pool returns 503 instead of panicking.
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	// Strip trailing segments: TrimPrefix alone accepted /api/notifications/<id>/x
	// as the id "<id>/x".
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/notifications/"), "/")
	if id == "" || strings.Contains(id, "/") {
		errorResponse(w, "Notification ID required", 400)
		return
	}
	switch r.Method {
	case http.MethodPatch:
		// Mark a single notification as read (or unread when read:false).
		var req struct {
			Read *bool `json:"read"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		readVal := true
		if req.Read != nil {
			readVal = *req.Read
		}
		var err error
		if readVal {
			_, err = db.Pool.Exec(ctx,
				`UPDATE notifications SET read_at = COALESCE(read_at, NOW()) WHERE id = $1 AND user_id = $2`, id, userID)
		} else {
			_, err = db.Pool.Exec(ctx,
				`UPDATE notifications SET read_at = NULL WHERE id = $1 AND user_id = $2`, id, userID)
		}
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
		jsonResponse(w, map[string]any{"success": true}, 200)
		return
	case http.MethodDelete:
		_, err := db.Pool.Exec(ctx, `UPDATE notifications SET deleted_at = NOW() WHERE id = $1 AND user_id = $2`, id, userID)
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
		jsonResponse(w, map[string]any{"success": true}, 200)
		return
	default:
		errorResponse(w, "Method not allowed", 405)
		return
	}
}

func notificationsReadAllHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	_, err := db.Pool.Exec(ctx, `UPDATE notifications SET read_at = COALESCE(read_at, NOW()) WHERE user_id = $1 AND deleted_at IS NULL`, userID)
	if err != nil {
		errorResponse(w, "Failed to update notifications", 500)
		return
	}
	jsonResponse(w, map[string]any{"success": true}, 200)
}

func activityFeedHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	workspaceID := r.URL.Query().Get("workspace")
	if workspaceID == "" {
		errorResponse(w, "workspace parameter required", 400)
		return
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}
	rows, err := db.Pool.Query(ctx,
		`SELECT id::text, activity_type, label, detail, created_at FROM activity_events WHERE workspace_id = $1 ORDER BY created_at DESC LIMIT $2`, workspaceID, limit)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, typ, label, detail string
		var createdAt time.Time
		if rows.Scan(&id, &typ, &label, &detail, &createdAt) == nil {
			items = append(items, map[string]any{"id": id, "type": typ, "label": label, "detail": detail, "time": createdAt})
		}
	}
	jsonResponse(w, map[string]any{"activity": items}, 200)
}
