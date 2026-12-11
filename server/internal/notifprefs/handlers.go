package notifprefs

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/wsauth"
)

// eventPrefColumn maps an event key to its notification_preferences column and
// the default used when a member has no saved preference row.
var eventPrefColumn = map[string]struct {
	col string
	def bool
}{
	"linkCreated":    {"link_created", true},
	"linkClicked":    {"link_clicked", false},
	"leadCreated":    {"lead_created", true},
	"saleCreated":    {"sale_created", true},
	"domainVerified": {"domain_verified", true},
	"memberInvited":  {"member_invited", true},
	"weeklySummary":  {"weekly_summary", true},
}

// NotifyWorkspace inserts an in-app notification for each member of workspaceID
// whose Event Notification preference for `event` is enabled (falling back to
// the event's default when the member has no saved row). This is the single
// place that both honors the toggles and writes correct per-user rows: the
// notification bell filters by user_id, so workspace-only rows never surface.
func NotifyWorkspace(ctx context.Context, workspaceID, event, notifType, title, body, href string) {
	pc, ok := eventPrefColumn[event]
	if !ok || db.Pool == nil || workspaceID == "" {
		return
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	// Members = workspace owner + invited members whose preference is on. The
	// column name comes from a fixed allowlist above (never user input).
	rows, err := db.Pool.Query(dbCtx, `
		SELECT m.uid::text FROM (
			SELECT user_id AS uid FROM workspace_members WHERE workspace_id = $1::uuid
			UNION
			SELECT owner_id AS uid FROM workspaces WHERE id = $1::uuid
		) m
		LEFT JOIN notification_preferences np
		  ON np.user_id = m.uid AND np.workspace_id = $1::uuid
		WHERE COALESCE(np.`+pc.col+`, $2) = TRUE`, workspaceID, pc.def)
	if err != nil {
		zap.L().Warn("notifprefs: member query failed", zap.Error(err))
		return
	}
	var userIDs []string
	for rows.Next() {
		var uid string
		if rows.Scan(&uid) == nil {
			userIDs = append(userIDs, uid)
		}
	}
	rows.Close()

	for _, uid := range userIDs {
		if _, err := db.Pool.Exec(dbCtx, `
			INSERT INTO notifications (id, user_id, workspace_id, notification_type, title, body, href, created_at)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, $6, NOW())`,
			uid, workspaceID, notifType, title, body, href); err != nil {
			zap.L().Warn("notifprefs: notification insert failed", zap.Error(err))
		}
	}
}

// Preferences mirrors the notification_preferences table columns.
type Preferences struct {
	LinkCreated    bool `json:"linkCreated"`
	LinkClicked    bool `json:"linkClicked"`
	LeadCreated    bool `json:"leadCreated"`
	SaleCreated    bool `json:"saleCreated"`
	DomainVerified bool `json:"domainVerified"`
	MemberInvited  bool `json:"memberInvited"`
	WeeklySummary  bool `json:"weeklySummary"`
}

// prefsResponse flattens the typed columns and appends the free-form `extra`
// map (Usage / Security / Team / In-App toggle groups).
type prefsResponse struct {
	Preferences
	Extra json.RawMessage `json:"extra"`
}

// HandlePreferences routes GET and PATCH for notification preferences.
func HandlePreferences(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		handleGet(w, r)
	case http.MethodPatch:
		handlePatch(w, r)
	default:
		httpjson.Error(w, "method not allowed", 405)
	}
}

func handleGet(w http.ResponseWriter, r *http.Request) {
	userID, ok := r.Context().Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		httpjson.Error(w, "unauthorized", 401)
		return
	}
	wsID := r.URL.Query().Get("workspaceId")
	if trusted := wsauth.TrustedWorkspace(r); trusted != "" {
		wsID = trusted
	}
	if wsID == "" {
		httpjson.Error(w, "workspaceId required", 400)
		return
	}
	// Prefs are per-user, but only members of the workspace may hold them.
	if !wsauth.Require(w, r, wsID, "viewer") {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	var p Preferences
	var extra []byte
	err := db.Pool.QueryRow(ctx,
		`SELECT link_created, link_clicked, lead_created, sale_created, domain_verified, member_invited, weekly_summary, COALESCE(extra, '{}'::jsonb)
		 FROM notification_preferences WHERE user_id = $1 AND workspace_id = $2`,
		userID, wsID).Scan(&p.LinkCreated, &p.LinkClicked, &p.LeadCreated, &p.SaleCreated, &p.DomainVerified, &p.MemberInvited, &p.WeeklySummary, &extra)
	if err != nil {
		// Return defaults if no row exists
		p = Preferences{
			LinkCreated:    true,
			LinkClicked:    false,
			LeadCreated:    true,
			SaleCreated:    true,
			DomainVerified: true,
			MemberInvited:  true,
			WeeklySummary:  true,
		}
	}
	if len(extra) == 0 {
		extra = []byte("{}")
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(prefsResponse{Preferences: p, Extra: json.RawMessage(extra)})
}

func handlePatch(w http.ResponseWriter, r *http.Request) {
	userID, ok := r.Context().Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		httpjson.Error(w, "unauthorized", 401)
		return
	}

	var req struct {
		WorkspaceID    string          `json:"workspaceId"`
		LinkCreated    *bool           `json:"linkCreated"`
		LinkClicked    *bool           `json:"linkClicked"`
		LeadCreated    *bool           `json:"leadCreated"`
		SaleCreated    *bool           `json:"saleCreated"`
		DomainVerified *bool           `json:"domainVerified"`
		MemberInvited  *bool           `json:"memberInvited"`
		WeeklySummary  *bool           `json:"weeklySummary"`
		Extra          map[string]bool `json:"extra"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Error(w, "invalid request body", 400)
		return
	}
	if trusted := wsauth.TrustedWorkspace(r); trusted != "" {
		req.WorkspaceID = trusted
	}
	if req.WorkspaceID == "" {
		httpjson.Error(w, "workspaceId required", 400)
		return
	}
	// Own prefs only, but no rows for workspaces the caller is not a member of.
	if !wsauth.Require(w, r, req.WorkspaceID, "viewer") {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	// Upsert: INSERT default row if not exists, then update
	_, err := db.Pool.Exec(ctx,
		`INSERT INTO notification_preferences (user_id, workspace_id)
		 VALUES ($1, $2) ON CONFLICT (user_id, workspace_id) DO NOTHING`,
		userID, req.WorkspaceID)
	if err != nil {
		zap.L().Error("upsert notification prefs", zap.Error(err))
		httpjson.Error(w, "failed to save preferences", 500)
		return
	}

	// Build dynamic update
	updates := ""
	args := []any{userID, req.WorkspaceID}
	idx := 3
	addBool := func(field string, ptr *bool) {
		if ptr == nil {
			return
		}
		if updates != "" {
			updates += ", "
		}
		updates += field + " = $" + strconv.Itoa(idx)
		args = append(args, *ptr)
		idx++
	}
	addBool("link_created", req.LinkCreated)
	addBool("link_clicked", req.LinkClicked)
	addBool("lead_created", req.LeadCreated)
	addBool("sale_created", req.SaleCreated)
	addBool("domain_verified", req.DomainVerified)
	addBool("member_invited", req.MemberInvited)
	addBool("weekly_summary", req.WeeklySummary)

	if updates == "" && len(req.Extra) == 0 {
		httpjson.Error(w, "no fields to update", 400)
		return
	}

	if updates != "" {
		query := "UPDATE notification_preferences SET " + updates + ", updated_at = NOW() WHERE user_id = $1 AND workspace_id = $2"
		if _, err = db.Pool.Exec(ctx, query, args...); err != nil {
			zap.L().Error("update notification prefs", zap.Error(err))
			httpjson.Error(w, "failed to save preferences", 500)
			return
		}
	}

	// Merge the free-form toggle groups into the JSONB `extra` column so they
	// persist across reloads (jsonb || jsonb keeps prior keys not in this patch).
	if len(req.Extra) > 0 {
		blob, mErr := json.Marshal(req.Extra)
		if mErr != nil {
			httpjson.Error(w, "invalid extra preferences", 400)
			return
		}
		if _, err = db.Pool.Exec(ctx,
			`UPDATE notification_preferences SET extra = COALESCE(extra, '{}'::jsonb) || $3::jsonb, updated_at = NOW()
			 WHERE user_id = $1 AND workspace_id = $2`,
			userID, req.WorkspaceID, string(blob)); err != nil {
			zap.L().Error("update notification extra prefs", zap.Error(err))
			httpjson.Error(w, "failed to save preferences", 500)
			return
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"success": true})
}
