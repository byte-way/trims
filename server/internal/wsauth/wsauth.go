// Package wsauth answers "may this user act on this workspace?" for packages
// that cannot import internal/app.
//
// It exists because several internal handlers (API tokens, webhooks, audit
// logs, billing) read a workspace id from the query string or body and then
// queried it directly. For API-key requests the id comes from the key and is
// trusted; for cookie sessions it was whatever the caller typed, so any
// signed-in user could act on any workspace whose id they knew.
//
// Same rules as main.effectiveWorkspaceRole / requireWorkspaceAccess.
package wsauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
)

// Rank orders roles; viewer and client are read-only.
var Rank = map[string]int{"viewer": 1, "client": 1, "editor": 2, "admin": 3, "owner": 4}

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Role returns the user's role in the workspace and whether they are a member.
func Role(ctx context.Context, workspaceID, userID string) (string, bool, error) {
	workspaceID, userID = strings.TrimSpace(workspaceID), strings.TrimSpace(userID)
	if workspaceID == "" || userID == "" || !uuidRe.MatchString(workspaceID) || db.Pool == nil {
		return "", false, nil
	}
	var role string
	err := db.Pool.QueryRow(ctx,
		`SELECT CASE WHEN w.owner_id::text = $2 THEN 'owner' ELSE COALESCE(wm.role, '') END
		   FROM workspaces w
		   LEFT JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id::text = $2
		  WHERE w.id::text = $1 AND w.deleted_at IS NULL
		    AND (w.owner_id::text = $2 OR wm.user_id IS NOT NULL)`,
		workspaceID, userID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return role, true, nil
}

// TrustedWorkspace returns the workspace bound to an API key, if the request was
// authenticated with one. That id is authoritative and needs no membership check.
func TrustedWorkspace(r *http.Request) string {
	if m, _ := r.Context().Value(auth.AuthMethodKey).(string); m != auth.AuthMethodAPIKey {
		return ""
	}
	ws, _ := r.Context().Value(auth.WorkspaceIDKey).(string)
	return strings.TrimSpace(ws)
}

// Require checks that the caller holds at least minRole in workspaceID and writes
// the error response if not. Non-members get 404 so workspace ids cannot be
// probed. API-key requests may only name their own workspace.
//
// An API key acts with its creator's current role, so a key loses admin power
// when its creator is demoted to viewer and stops working when they are removed.
func Require(w http.ResponseWriter, r *http.Request, workspaceID, minRole string) bool {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		writeErr(w, "workspace required", http.StatusBadRequest)
		return false
	}
	if trusted := TrustedWorkspace(r); trusted != "" && trusted != workspaceID {
		writeErr(w, "workspace not found", http.StatusNotFound)
		return false
	}
	// RequireAuth sets UserIDKey to the key's creator for key requests, so keys
	// and sessions share the membership and role check below.
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		writeErr(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	role, ok, err := Role(r.Context(), workspaceID, userID)
	if err != nil {
		writeErr(w, "database error", http.StatusInternalServerError)
		return false
	}
	if !ok {
		writeErr(w, "workspace not found", http.StatusNotFound)
		return false
	}
	if Rank[role] < Rank[minRole] {
		writeErr(w, "your role does not allow this", http.StatusForbidden)
		return false
	}
	return true
}

func writeErr(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
