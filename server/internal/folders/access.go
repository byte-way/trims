package folders

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/wsauth"
)

// Folder Users CRUD: GET/POST /api/folders/:id/users

func HandleFolderUsers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		listFolderUsers(w, r)
	case http.MethodPost:
		addFolderUser(w, r)
	default:
		httpjson.Error(w, "method not allowed", 405)
	}
}

// HandleFolderUserItem routes PATCH/DELETE for /api/folders/:id/users/:userId
func HandleFolderUserItem(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPatch:
		updateFolderUser(w, r)
	case http.MethodDelete:
		removeFolderUser(w, r)
	default:
		httpjson.Error(w, "method not allowed", 405)
	}
}

// HandleAccessRequests routes GET/POST for /api/folders/:id/access-requests
func HandleAccessRequests(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		listAccessRequests(w, r)
	case http.MethodPost:
		createAccessRequest(w, r)
	default:
		httpjson.Error(w, "method not allowed", 405)
	}
}

// HandleAccessRequestAction routes POST for /api/folders/access-requests/:id/approve or /reject
func HandleAccessRequestAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpjson.Error(w, "method not allowed", 405)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/approve") {
		resolveAccessRequest(w, r, "approved")
	} else if strings.HasSuffix(r.URL.Path, "/reject") {
		resolveAccessRequest(w, r, "rejected")
	} else {
		httpjson.Error(w, "use /approve or /reject", 400)
	}
}

// List folder users

func listFolderUsers(w http.ResponseWriter, r *http.Request) {
	folderID := extractFolderID(r)
	if folderID == "" {
		httpjson.Error(w, "folder ID required", 400)
		return
	}
	// Folder membership lists are workspace data: members of the folder's workspace only.
	if _, ok := authorizeFolder(w, r, folderID, "viewer"); !ok {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	rows, err := db.Pool.Query(ctx,
		`SELECT fu.id, fu.user_id, u.email, COALESCE(u.name,''), fu.role, fu.created_at
		 FROM folder_users fu JOIN users u ON u.id = fu.user_id
		 WHERE fu.folder_id = $1 ORDER BY fu.created_at`, folderID)
	if err != nil {
		httpjson.Error(w, "query failed", 500)
		return
	}
	defer rows.Close()

	type folderUser struct {
		ID        string `json:"id"`
		UserID    string `json:"userId"`
		Email     string `json:"email"`
		Name      string `json:"name"`
		Role      string `json:"role"`
		CreatedAt string `json:"createdAt"`
	}
	users := []folderUser{}
	for rows.Next() {
		var fu folderUser
		var ca time.Time
		if rows.Scan(&fu.ID, &fu.UserID, &fu.Email, &fu.Name, &fu.Role, &ca) == nil {
			fu.CreatedAt = ca.UTC().Format(time.RFC3339)
			users = append(users, fu)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"users": users})
}

// Add user to folder

func addFolderUser(w http.ResponseWriter, r *http.Request) {
	callerID, ok := r.Context().Value(auth.UserIDKey).(string)
	if !ok || callerID == "" {
		httpjson.Error(w, "unauthorized", 401)
		return
	}
	folderID := extractFolderID(r)
	if folderID == "" {
		httpjson.Error(w, "folder ID required", 400)
		return
	}
	// Granting folder access is permission management: admin of the folder's workspace.
	wsID, authorized := authorizeFolder(w, r, folderID, "admin")
	if !authorized {
		return
	}

	var req struct {
		UserID string `json:"userId"`
		Email  string `json:"email"`
		Role   string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Error(w, "invalid request body", 400)
		return
	}
	if req.Role == "" {
		req.Role = "viewer"
	}
	if req.Role != "owner" && req.Role != "editor" && req.Role != "viewer" {
		httpjson.Error(w, "role must be owner, editor, or viewer", 400)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	// Resolve user by email if no userId provided
	targetUser := req.UserID
	if targetUser == "" && req.Email != "" {
		_ = db.Pool.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, req.Email).Scan(&targetUser)
	}
	if targetUser == "" {
		httpjson.Error(w, "user not found", 404)
		return
	}
	// Only members of the folder's workspace can be granted folder access.
	if _, member, _ := wsauth.Role(ctx, wsID, targetUser); !member {
		httpjson.Error(w, "user not found", 404)
		return
	}

	var id string
	err := db.Pool.QueryRow(ctx,
		`INSERT INTO folder_users (folder_id, user_id, role)
		 VALUES ($1, $2, $3) ON CONFLICT (folder_id, user_id) DO UPDATE SET role = $3
		 RETURNING id`, folderID, targetUser, req.Role).Scan(&id)
	if err != nil {
		zap.L().Error("add folder user", zap.Error(err))
		httpjson.Error(w, "failed to add user", 500)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(201)
	json.NewEncoder(w).Encode(map[string]string{"id": id})
}

// Update folder user role

func updateFolderUser(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(r.URL.Path, "/")
	if len(parts) < 2 {
		httpjson.Error(w, "user ID required", 400)
		return
	}
	targetUserID := parts[len(parts)-1]

	var req struct {
		Role string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Role == "" {
		httpjson.Error(w, "role required", 400)
		return
	}
	if req.Role != "owner" && req.Role != "editor" && req.Role != "viewer" {
		httpjson.Error(w, "role must be owner, editor, or viewer", 400)
		return
	}

	folderID := extractFolderIDFromUserPath(r)
	// Changing folder roles is permission management: admin of the folder's workspace.
	if _, ok := authorizeFolder(w, r, folderID, "admin"); !ok {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	_, err := db.Pool.Exec(ctx,
		`UPDATE folder_users SET role = $1, updated_at = NOW() WHERE folder_id = $2 AND user_id = $3`,
		req.Role, folderID, targetUserID)
	if err != nil {
		httpjson.Error(w, "failed to update role", 500)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"success": true})
}

// Remove user from folder

func removeFolderUser(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(r.URL.Path, "/")
	if len(parts) < 2 {
		httpjson.Error(w, "user ID required", 400)
		return
	}
	targetUserID := parts[len(parts)-1]
	folderID := extractFolderIDFromUserPath(r)
	// Revoking folder access is permission management: admin of the folder's workspace.
	if _, ok := authorizeFolder(w, r, folderID, "admin"); !ok {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	_, err := db.Pool.Exec(ctx,
		`DELETE FROM folder_users WHERE folder_id = $1 AND user_id = $2`, folderID, targetUserID)
	if err != nil {
		httpjson.Error(w, "failed to remove user", 500)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"success": true})
}

// Access requests

func listAccessRequests(w http.ResponseWriter, r *http.Request) {
	folderID := extractFolderID(r)
	if folderID == "" {
		httpjson.Error(w, "folder ID required", 400)
		return
	}
	// The request queue is for approvers: admin of the folder's workspace.
	if _, ok := authorizeFolder(w, r, folderID, "admin"); !ok {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	rows, err := db.Pool.Query(ctx,
		`SELECT ar.id, ar.user_id, u.email, COALESCE(u.name,''), ar.status, ar.created_at
		 FROM folder_access_requests ar JOIN users u ON u.id = ar.user_id
		 WHERE ar.folder_id = $1 ORDER BY ar.created_at DESC`, folderID)
	if err != nil {
		httpjson.Error(w, "query failed", 500)
		return
	}
	defer rows.Close()

	type accessReq struct {
		ID        string `json:"id"`
		UserID    string `json:"userId"`
		Email     string `json:"email"`
		Name      string `json:"name"`
		Status    string `json:"status"`
		CreatedAt string `json:"createdAt"`
	}
	reqs := []accessReq{}
	for rows.Next() {
		var ar accessReq
		var ca time.Time
		if rows.Scan(&ar.ID, &ar.UserID, &ar.Email, &ar.Name, &ar.Status, &ca) == nil {
			ar.CreatedAt = ca.UTC().Format(time.RFC3339)
			reqs = append(reqs, ar)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"requests": reqs})
}

func createAccessRequest(w http.ResponseWriter, r *http.Request) {
	userID, ok := r.Context().Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		httpjson.Error(w, "unauthorized", 401)
		return
	}
	folderID := extractFolderID(r)
	if folderID == "" {
		httpjson.Error(w, "folder ID required", 400)
		return
	}
	// Only members of the folder's workspace may ask for access to it.
	if _, ok := authorizeFolder(w, r, folderID, "viewer"); !ok {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	var id string
	err := db.Pool.QueryRow(ctx,
		`INSERT INTO folder_access_requests (folder_id, user_id)
		 VALUES ($1, $2) RETURNING id`, folderID, userID).Scan(&id)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate") {
			httpjson.Error(w, "access request already exists", 409)
			return
		}
		httpjson.Error(w, "failed to create request", 500)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(201)
	json.NewEncoder(w).Encode(map[string]string{"id": id})
}

func resolveAccessRequest(w http.ResponseWriter, r *http.Request, status string) {
	parts := strings.Split(r.URL.Path, "/")
	// Path: /api/folders/access-requests/{id}/approve
	var reqID string
	for i, p := range parts {
		if p == "access-requests" && i+1 < len(parts) {
			reqID = parts[i+1]
			break
		}
	}
	if reqID == "" {
		httpjson.Error(w, "request ID required", 400)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	// Load the request's folder and require admin in that folder's workspace, so a
	// member cannot approve any request, their own included.
	var userID, folderID string
	if err := db.Pool.QueryRow(ctx,
		`SELECT user_id::text, folder_id::text FROM folder_access_requests WHERE id::text = $1`, reqID).
		Scan(&userID, &folderID); err != nil {
		httpjson.Error(w, "request not found", 404)
		return
	}
	wsID, ok := authorizeFolder(w, r, folderID, "admin")
	if !ok {
		return
	}
	// Same rule as addFolderUser: only a current member of the folder's
	// workspace can be given access. A request made before the requester was
	// removed from the workspace could otherwise still be approved.
	if status == "approved" {
		if _, member, _ := wsauth.Role(ctx, wsID, userID); !member {
			httpjson.Error(w, "the requester is no longer a member of this workspace", http.StatusConflict)
			return
		}
	}

	_, err := db.Pool.Exec(ctx,
		`UPDATE folder_access_requests SET status = $1, updated_at = NOW() WHERE id::text = $2 AND folder_id::text = $3`,
		status, reqID, folderID)
	if err != nil {
		httpjson.Error(w, "failed to update request", 500)
		return
	}

	// If approved, add user to folder as viewer
	if status == "approved" {
		if userID != "" && folderID != "" {
			_, _ = db.Pool.Exec(ctx,
				`INSERT INTO folder_users (folder_id, user_id, role)
				 VALUES ($1, $2, 'viewer') ON CONFLICT DO NOTHING`, folderID, userID)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"success": true, "status": status})
}

// extractFolderID from /api/folders/{id}/users or /api/folders/{id}/access-requests
func extractFolderID(r *http.Request) string {
	parts := strings.Split(r.URL.Path, "/")
	for i, p := range parts {
		if p == "folders" && i+1 < len(parts) {
			return parts[i+1]
		}
	}
	return ""
}

// extractFolderIDFromUserPath from /api/folders/{folderId}/users/{userId}
func extractFolderIDFromUserPath(r *http.Request) string {
	parts := strings.Split(r.URL.Path, "/")
	for i, p := range parts {
		if p == "folders" && i+1 < len(parts) && i+2 < len(parts) && parts[i+2] == "users" {
			return parts[i+1]
		}
	}
	return ""
}

// authorizeFolder loads the folder's workspace and checks the caller's role in
// it. Unknown folders and other tenants' folders both return 404.
func authorizeFolder(w http.ResponseWriter, r *http.Request, folderID, minRole string) (string, bool) {
	if strings.TrimSpace(folderID) == "" {
		httpjson.Error(w, "folder ID required", 400)
		return "", false
	}
	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	var wsID string
	if err := db.Pool.QueryRow(ctx,
		`SELECT workspace_id::text FROM folders WHERE id::text = $1`, folderID).Scan(&wsID); err != nil {
		httpjson.Error(w, "folder not found", 404)
		return "", false
	}
	if !wsauth.Require(w, r, wsID, minRole) {
		return "", false
	}
	return wsID, true
}
