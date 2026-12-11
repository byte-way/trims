package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/notifprefs"
	"github.com/byte-way/trims/server/internal/saas"
	"go.uber.org/zap"
)

// teamEmailRegex is a lightweight sanity check for invite email addresses.
// It rejects obviously malformed input (missing @, no domain, whitespace, etc.)
// without pretending to be a full RFC-5322 validator.
var teamEmailRegex = regexp.MustCompile(`^[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}$`)

func teamHandler(w http.ResponseWriter, r *http.Request) {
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
	switch r.Method {
	case http.MethodGet:
		// last_active_at is the member's real last activity: the newest
		// sessions.last_active_at (bumped by security.TouchSession on use).
		// workspace_members.updated_at only changes when the membership row does (a
		// role edit, say), so it cannot stand in. NULL (JSON null) when the member
		// has no recorded session.
		rows, err := db.Pool.Query(ctx,
			`SELECT wm.id::text, wm.user_id::text, COALESCE(u.name,''), u.email, wm.role, COALESCE(u.avatar_url,''), wm.joined_at,
			        (SELECT MAX(s.last_active_at) FROM sessions s WHERE s.user_id = wm.user_id)
			 FROM workspace_members wm JOIN users u ON u.id = wm.user_id
			 WHERE wm.workspace_id = $1 ORDER BY wm.joined_at ASC`, workspaceID)
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
		defer rows.Close()
		members := []map[string]any{}
		for rows.Next() {
			var id, memberUserID, name, email, role, avatar string
			var joinedAt time.Time
			var lastActive *time.Time
			if rows.Scan(&id, &memberUserID, &name, &email, &role, &avatar, &joinedAt, &lastActive) == nil {
				// id is the membership; user_id is what other resources (campaign
				// owners) reference.
				m := map[string]any{"id": id, "user_id": memberUserID, "name": name, "email": email, "role": role, "avatar": avatar, "joined_at": joinedAt, "last_active_at": nil}
				if lastActive != nil {
					m["last_active_at"] = *lastActive
				}
				members = append(members, m)
			}
		}
		// A query failure is an error, not an empty list of pending invitations.
		invites, invErr := listTeamInvitations(ctx, workspaceID)
		if invErr != nil {
			logger.Error("team: list invitations", zap.String("workspace", workspaceID), zap.Error(invErr))
			errorResponse(w, "Failed to load team", 500)
			return
		}
		jsonResponse(w, map[string]any{"members": members, "invitations": invites}, 200)
	case http.MethodPost:
		// Inviting members requires admin or owner.
		if !requireWorkspaceRoleAtLeast(w, r, workspaceID, userID, "admin") {
			return
		}
		// Team invites are gated on this workspace's plan, not the caller's best plan
		// anywhere: Pro in workspace A does not let a user invite people into free
		// workspace B.
		wsPlan, planErr := saas.GetWorkspacePlan(ctx, workspaceID)
		if planErr != nil {
			logger.Error("team invite: resolve workspace plan", zap.Error(planErr))
			errorResponse(w, "Could not check this workspace's plan. Please try again.", 500)
			return
		}
		if !saas.HasFeature(wsPlan, saas.FeatureTeamMembers) {
			saas.WriteUpgradeRequired(w, saas.FeatureTeamMembers, saas.UpgradeMessage(saas.FeatureTeamMembers, "Inviting team members"))
			return
		}
		var req struct {
			Email string `json:"email"`
			Role  string `json:"role"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		req.Email = strings.ToLower(strings.TrimSpace(req.Email))
		req.Role = strings.ToLower(strings.TrimSpace(req.Role))
		if req.Email == "" || req.Role == "" {
			errorResponse(w, "email and role are required", 400)
			return
		}
		// Basic RFC-5322-ish email shape check: catches typos ("foo@", "@bar",
		// "no-at-sign") without pulling in a full parser. Real deliverability
		// is verified when the invite email is sent.
		if !teamEmailRegex.MatchString(req.Email) {
			errorResponse(w, "Please enter a valid email address.", 400)
			return
		}
		// Reject self-invites: you're already in the workspace.
		var callerEmail string
		_ = db.Pool.QueryRow(ctx, `SELECT LOWER(email) FROM users WHERE id = $1`, userID).Scan(&callerEmail)
		if callerEmail != "" && callerEmail == req.Email {
			errorResponse(w, "You can't invite yourself.", 400)
			return
		}
		if req.Role != "admin" && req.Role != "editor" && req.Role != "viewer" && req.Role != "client" {
			errorResponse(w, "Invalid role", 400)
			return
		}
		// Reject if someone with this email is already a member: no point
		// emailing an invite to an existing teammate.
		var alreadyMember bool
		_ = db.Pool.QueryRow(ctx,
			`SELECT EXISTS(
				SELECT 1 FROM workspace_members wm
				JOIN users u ON u.id = wm.user_id
				WHERE wm.workspace_id = $1 AND LOWER(u.email) = $2
			)`, workspaceID, req.Email).Scan(&alreadyMember)
		if alreadyMember {
			errorResponse(w, "This person is already a member of this workspace", 409)
			return
		}
		token, err := randomOpaqueToken(32)
		if err != nil {
			errorResponse(w, "Server error", 500)
			return
		}
		inviteTx, err := db.Pool.Begin(ctx)
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
		defer inviteTx.Rollback(ctx)
		// Serialise invites per workspace so two parallel invites can't both
		// pass the seat check below.
		if _, err := inviteTx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('ws-invite:' || $1))`, workspaceID); err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
		// Seat limit for this workspace's plan: owner + members + pending,
		// unexpired invitations (re-inviting the same email doesn't take a
		// second seat). Pro 5, Business 20, Premium unlimited (MaxMembers 0).
		if wsPlan.MaxMembers > 0 {
			var seats int
			if err := inviteTx.QueryRow(ctx, `
				SELECT
				  (SELECT COUNT(*) FROM workspace_members WHERE workspace_id = $1)
				+ (SELECT CASE WHEN EXISTS (
				       SELECT 1 FROM workspaces w
				        WHERE w.id = $1 AND w.owner_id IS NOT NULL
				          AND NOT EXISTS (SELECT 1 FROM workspace_members m WHERE m.workspace_id = w.id AND m.user_id = w.owner_id))
				   THEN 1 ELSE 0 END)
				+ (SELECT COUNT(*) FROM team_invitations
				    WHERE workspace_id = $1 AND status = 'pending' AND expires_at > NOW() AND LOWER(email) <> $2)`,
				workspaceID, req.Email).Scan(&seats); err != nil {
				logger.Error("team invite: count seats", zap.Error(err))
				errorResponse(w, "Database error", 500)
				return
			}
			if seats >= wsPlan.MaxMembers {
				next := saas.NextPlanUp(wsPlan.Name)
				saas.WriteLimitReached(w, "members", next, fmt.Sprintf(
					"This workspace's %s plan includes %d team members (pending invitations count toward the limit). Upgrade to %s for more seats, or cancel a pending invitation.",
					saas.PlanDisplayName(wsPlan.Name), wsPlan.MaxMembers, saas.PlanDisplayName(next)))
				return
			}
		}
		// Re-inviting / "Resend": drop any expired invitation for this email
		// (status 'expired', or 'pending' past expires_at) so it is replaced by a
		// fresh one instead of lingering or colliding with UNIQUE
		// (workspace_id, email, status) when the expiry worker flips it.
		if _, err := inviteTx.Exec(ctx,
			`DELETE FROM team_invitations
			  WHERE workspace_id = $1 AND LOWER(email) = $2
			    AND (status = 'expired' OR (status = 'pending' AND expires_at <= NOW()))`,
			workspaceID, req.Email); err != nil {
			logger.Error("team invite: clear expired invitation", zap.Error(err))
			errorResponse(w, "Failed to create invitation", 500)
			return
		}
		var id string
		var expiresAt time.Time
		err = inviteTx.QueryRow(ctx,
			`INSERT INTO team_invitations (workspace_id, email, role, token_hash, invited_by, expires_at, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, NOW() + INTERVAL '48 hours', NOW(), NOW())
			 ON CONFLICT (workspace_id, email, status) DO UPDATE SET role = $3, token_hash = $4, invited_by = $5, expires_at = NOW() + INTERVAL '48 hours', created_at = NOW(), updated_at = NOW()
			 RETURNING id::text, expires_at`,
			workspaceID, req.Email, req.Role, tokenHashValue(token), userID).Scan(&id, &expiresAt)
		if err != nil {
			logger.Error("team invite: insert", zap.Error(err))
			errorResponse(w, "Failed to create invitation", 500)
			return
		}
		if err := inviteTx.Commit(ctx); err != nil {
			errorResponse(w, "Failed to create invitation", 500)
			return
		}

		// Build the invite URL pointing at the Next.js frontend (where the
		// /invite/[token] page handles login + acceptance). Falls back to
		// BASE_URL only if FRONTEND_URL isn't set.
		frontendURL := strings.TrimRight(strings.TrimSpace(os.Getenv("FRONTEND_URL")), "/")
		if frontendURL == "" {
			frontendURL = cfg.BaseURL
		}
		inviteURL := frontendURL + "/invite/" + token

		// Resolve inviter name + workspace name for the email body.
		var inviterName, workspaceName string
		_ = db.Pool.QueryRow(ctx, `SELECT COALESCE(NULLIF(name,''), email) FROM users WHERE id = $1`, userID).Scan(&inviterName)
		_ = db.Pool.QueryRow(ctx, `SELECT name FROM workspaces WHERE id::text = $1`, workspaceID).Scan(&workspaceName)
		if inviterName == "" {
			inviterName = "A teammate"
		}
		if workspaceName == "" {
			workspaceName = "your workspace"
		}

		// Send the invitation email via Resend. Best-effort: log failures but
		// don't fail the API call: the inviter can still share the invite URL.
		emailSent := false
		emailError := ""
		if auth.EmailSender != nil {
			if err := auth.EmailSender.SendTeamInvite(ctx, req.Email, inviterName, workspaceName, inviteURL, req.Role); err != nil {
				logger.Error("send team invite email", zap.Error(err), zap.String("to", req.Email))
				emailError = err.Error()
			} else {
				emailSent = true
			}
		} else {
			emailError = "email sender not configured (set BREVO_API_KEY)"
		}

		// In-app notification for members who have the Member Invited toggle on.
		go notifprefs.NotifyWorkspace(context.Background(), workspaceID, "memberInvited", "member_invited",
			"Team member invited", fmt.Sprintf("%s invited %s as %s", inviterName, req.Email, workspaceRoleLabel(req.Role)), "/team")

		jsonResponse(w, map[string]any{"invitation": map[string]any{
			"id":          id,
			"email":       req.Email,
			"role":        req.Role,
			"status":      "pending",
			"expires_at":  expiresAt,
			"expired":     false,
			"invite_url":  inviteURL,
			"email_sent":  emailSent,
			"email_error": emailError,
		}}, 201)
	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

func listTeamInvitations(ctx context.Context, workspaceID string) ([]map[string]any, error) {
	rows, err := db.Pool.Query(ctx,
		`SELECT id::text, email, role, status, created_at, expires_at FROM team_invitations WHERE workspace_id = $1 AND status IN ('pending','expired') ORDER BY created_at DESC`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	invites := []map[string]any{}
	now := time.Now()
	for rows.Next() {
		var id, email, role, status string
		var createdAt, expiresAt time.Time
		if rows.Scan(&id, &email, &role, &status, &createdAt, &expiresAt) == nil {
			// A pending row past expires_at is expired even if the expiry
			// worker hasn't flipped its status yet.
			expired := status == "expired" || !expiresAt.After(now)
			if expired {
				status = "expired"
			}
			invites = append(invites, map[string]any{"id": id, "email": email, "role": role, "status": status, "sent_at": createdAt, "expires_at": expiresAt, "expired": expired})
		}
	}
	return invites, nil
}

// workspaceRoleLabel returns the human label for a workspace role id
// ("editor" -> "Editor") for notification and email copy.
func workspaceRoleLabel(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "owner":
		return "Owner"
	case "admin":
		return "Admin"
	case "editor":
		return "Editor"
	case "viewer":
		return "Viewer"
	case "client":
		return "Client"
	}
	return role
}

func teamMemberHandler(w http.ResponseWriter, r *http.Request) {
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
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/team/members/"), "/")
	parts := strings.Split(rest, "/")
	memberID := parts[0]
	sub := ""
	if len(parts) > 1 {
		sub = parts[1]
	}
	if memberID == "" {
		errorResponse(w, "Member ID required", 400)
		return
	}
	var workspaceID, memberUserID string
	if err := db.Pool.QueryRow(ctx, `SELECT workspace_id::text, user_id::text FROM workspace_members WHERE id = $1`, memberID).Scan(&workspaceID, &memberUserID); err != nil {
		errorResponse(w, "Member not found", 404)
		return
	}

	// Reading member detail / links / activity requires any workspace access.
	if r.Method == http.MethodGet {
		if !requireWorkspaceAccess(w, r, workspaceID, userID) {
			return
		}
		switch sub {
		case "":
			teamMemberDetail(w, r, workspaceID, memberID, memberUserID)
		case "links":
			teamMemberLinks(w, r, workspaceID, memberUserID)
		case "activity":
			// These are audit-log rows. /api/audit-logs is admin-only, but this
			// per-member view served them to any member, viewers and clients
			// included. Admins see anyone's; a member may see their own.
			if memberUserID != userID && !requireWorkspaceRoleAtLeast(w, r, workspaceID, userID, "admin") {
				return
			}
			teamMemberActivity(w, r, workspaceID, memberUserID)
		default:
			errorResponse(w, "Not found", 404)
		}
		return
	}

	// Managing members (change role / remove) requires admin or owner.
	if !requireWorkspaceRoleAtLeast(w, r, workspaceID, userID, "admin") {
		return
	}
	// Guardrails that apply to both PATCH and DELETE:
	//   1. You can't modify your own membership (self-lockout foot-gun; use
	//      "Leave workspace" if you want out).
	//   2. You can't touch the workspace owner: the owner row is sacred and
	//      only transferable via a separate ownership-transfer flow.
	if memberUserID == userID {
		errorResponse(w, "You can't modify your own membership here. Use \"Leave workspace\" instead.", 403)
		return
	}
	var targetRole string
	if err := db.Pool.QueryRow(ctx, `SELECT role FROM workspace_members WHERE id = $1`, memberID).Scan(&targetRole); err != nil {
		errorResponse(w, "Member not found", 404)
		return
	}
	if targetRole == "owner" {
		errorResponse(w, "The workspace owner can't be modified. Transfer ownership first.", 403)
		return
	}
	switch r.Method {
	case http.MethodPatch:
		var req struct {
			Role string `json:"role"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		req.Role = strings.ToLower(strings.TrimSpace(req.Role))
		// Whitelist of assignable roles (owner is excluded: see transfer flow).
		if req.Role != "admin" && req.Role != "editor" && req.Role != "viewer" && req.Role != "client" {
			errorResponse(w, "Invalid role", 400)
			return
		}
		res, err := db.Pool.Exec(ctx,
			`UPDATE workspace_members SET role = $1, updated_at = NOW() WHERE id = $2 AND role != 'owner'`,
			req.Role, memberID)
		if err != nil {
			errorResponse(w, "Failed to update member", 500)
			return
		}
		if res.RowsAffected() == 0 {
			errorResponse(w, "Member not found or cannot be modified", 404)
			return
		}
		jsonResponse(w, map[string]any{"success": true, "role": req.Role}, 200)
	case http.MethodDelete:
		// The member's keys and tokens for this workspace go with the membership
		// (revokeMemberCredentials), in one transaction.
		tx, err := db.Pool.Begin(ctx)
		if err != nil {
			errorResponse(w, "Failed to remove member", 500)
			return
		}
		defer tx.Rollback(ctx)
		res, err := tx.Exec(ctx,
			`DELETE FROM workspace_members WHERE id = $1 AND role != 'owner'`, memberID)
		if err != nil {
			errorResponse(w, "Failed to remove member", 500)
			return
		}
		if res.RowsAffected() == 0 {
			errorResponse(w, "Member not found or cannot be removed", 404)
			return
		}
		err = revokeMemberCredentials(ctx, tx, workspaceID, memberUserID)
		if err == nil {
			err = tx.Commit(ctx)
		}
		if err != nil {
			logger.Error("remove member: revoke credentials", zap.Error(err))
			errorResponse(w, "Failed to remove member", 500)
			return
		}
		jsonResponse(w, map[string]any{"success": true}, 200)
	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

// teamMemberDetail returns a single workspace member's profile plus real
// link/click aggregates for the member-detail page.
func teamMemberDetail(w http.ResponseWriter, r *http.Request, workspaceID, memberID, memberUserID string) {
	ctx := r.Context()
	var name, email, avatar, role string
	var joinedAt, updatedAt time.Time
	err := db.Pool.QueryRow(ctx,
		`SELECT COALESCE(NULLIF(u.name,''), u.email), u.email, COALESCE(u.avatar_url,''), wm.role, wm.joined_at, wm.updated_at
		 FROM workspace_members wm JOIN users u ON u.id = wm.user_id WHERE wm.id = $1`, memberID).
		Scan(&name, &email, &avatar, &role, &joinedAt, &updatedAt)
	if err != nil {
		errorResponse(w, "Member not found", 404)
		return
	}
	// A query failure is an error, not a member with 0 links and 0 clicks.
	var linksCreated, totalClicks int64
	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*), COALESCE(SUM(click_count),0) FROM links
		 WHERE workspace_id = $1 AND user_id = $2 AND deleted_at IS NULL`, workspaceID, memberUserID).
		Scan(&linksCreated, &totalClicks); err != nil {
		logger.Error("team member detail: counts", zap.String("member", memberUserID), zap.Error(err))
		errorResponse(w, "Failed to load member", 500)
		return
	}
	jsonResponse(w, map[string]any{
		"id":           memberID,
		"name":         name,
		"email":        email,
		"picture":      avatar,
		"role":         role,
		"joinedAt":     joinedAt.UTC().Format(time.RFC3339),
		"lastActiveAt": updatedAt.UTC().Format(time.RFC3339),
		"linksCreated": linksCreated,
		"totalClicks":  totalClicks,
	}, 200)
}

// teamMemberLinks returns the links created by a member within the workspace.
func teamMemberLinks(w http.ResponseWriter, r *http.Request, workspaceID, memberUserID string) {
	ctx := r.Context()
	rows, err := db.Pool.Query(ctx,
		`SELECT id::text, short_code, COALESCE(original_url,''), COALESCE(title,''), click_count,
		        COALESCE(archived,false), created_at, (password_hash IS NOT NULL AND password_hash <> '')
		 FROM links
		 WHERE workspace_id = $1 AND user_id = $2 AND deleted_at IS NULL
		 ORDER BY created_at DESC LIMIT 200`, workspaceID, memberUserID)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var id, sc, url, title string
		var clicks int64
		var archived, hasPw bool
		var ca time.Time
		if rows.Scan(&id, &sc, &url, &title, &clicks, &archived, &ca, &hasPw) == nil {
			result = append(result, map[string]any{
				"id":          id,
				"shortCode":   sc,
				"shortUrl":    fmt.Sprintf("%s/%s", cfg.BaseURL, sc),
				"originalUrl": url,
				"destination": url,
				"title":       title,
				"clickCount":  clicks,
				"archived":    archived,
				"hasPassword": hasPw,
				"createdAt":   ca.UTC().Format(time.RFC3339),
			})
		}
	}
	jsonResponse(w, result, 200)
}

// teamMemberActivity returns recent audit-log activity for a member.
func teamMemberActivity(w http.ResponseWriter, r *http.Request, workspaceID, memberUserID string) {
	ctx := r.Context()
	rows, err := db.Pool.Query(ctx,
		`SELECT id::text, action, COALESCE(resource_type,''), COALESCE(resource_id,''), COALESCE(description,''), created_at
		 FROM audit_logs
		 WHERE workspace_id = $1 AND user_id = $2
		 ORDER BY created_at DESC LIMIT 50`, workspaceID, memberUserID)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, action, rtype, rid, desc string
		var ca time.Time
		if rows.Scan(&id, &action, &rtype, &rid, &desc, &ca) == nil {
			items = append(items, map[string]any{
				"id":           id,
				"action":       action,
				"resourceType": rtype,
				"resourceId":   rid,
				"description":  desc,
				"timestamp":    ca.UTC().Format(time.RFC3339),
			})
		}
	}
	jsonResponse(w, items, 200)
}

// teamInviteHandler cancels (deletes) a pending team invitation.
// Route: DELETE /api/team/invites/:id
func teamInviteHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	inviteID := strings.TrimPrefix(r.URL.Path, "/api/team/invites/")
	if inviteID == "" {
		errorResponse(w, "invite ID required", 400)
		return
	}

	var workspaceID string
	if err := db.Pool.QueryRow(ctx, `SELECT workspace_id::text FROM team_invitations WHERE id = $1`, inviteID).Scan(&workspaceID); err != nil {
		errorResponse(w, "Invitation not found", 404)
		return
	}
	if !requireWorkspaceRoleAtLeast(w, r, workspaceID, userID, "admin") {
		return
	}

	if r.Method != http.MethodDelete {
		errorResponse(w, "Method not allowed", 405)
		return
	}

	if _, err := db.Pool.Exec(ctx, `DELETE FROM team_invitations WHERE id = $1`, inviteID); err != nil {
		errorResponse(w, "Failed to cancel invitation", 500)
		return
	}
	jsonResponse(w, map[string]any{"success": true}, 200)
}

// teamInviteAcceptHandler lets an authenticated user accept a team invitation
// using the opaque token they received via email.
// Route: POST /api/team/invitations/accept   body: { "token": "..." }
func teamInviteAcceptHandler(w http.ResponseWriter, r *http.Request) {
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
		errorResponse(w, "unauthorized", 401)
		return
	}

	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Token) == "" {
		errorResponse(w, "token required", 400)
		return
	}

	// Look up the invitation by token hash and validate status/expiry.
	var inviteID, workspaceID, inviteEmail, role, status string
	var expiresAt time.Time
	err := db.Pool.QueryRow(ctx,
		`SELECT id::text, workspace_id::text, email, role, status, expires_at
		 FROM team_invitations WHERE token_hash = $1`,
		tokenHashValue(strings.TrimSpace(req.Token)),
	).Scan(&inviteID, &workspaceID, &inviteEmail, &role, &status, &expiresAt)
	if err != nil {
		errorResponse(w, "Invitation not found", 404)
		return
	}
	if status == "revoked" {
		errorResponse(w, "Invitation has been revoked", 410)
		return
	}
	if status == "accepted" {
		jsonResponse(w, map[string]any{"success": true, "alreadyAccepted": true, "workspaceId": workspaceID}, 200)
		return
	}
	if time.Now().After(expiresAt) {
		// Clear an older 'expired' row for the same email first; UNIQUE
		// (workspace_id, email, status) otherwise makes this UPDATE fail.
		_, _ = db.Pool.Exec(ctx,
			`DELETE FROM team_invitations WHERE workspace_id = $1::uuid AND email = $2 AND status = 'expired' AND id <> $3::uuid`,
			workspaceID, inviteEmail, inviteID)
		_, _ = db.Pool.Exec(ctx, `UPDATE team_invitations SET status = 'expired', updated_at = NOW() WHERE id = $1`, inviteID)
		errorResponse(w, "This invitation has expired. Ask a workspace admin to resend it.", 410)
		return
	}

	// Verify the caller's email matches the invited email (case-insensitive).
	var userEmail string
	_ = db.Pool.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, userID).Scan(&userEmail)
	if !strings.EqualFold(strings.TrimSpace(userEmail), strings.TrimSpace(inviteEmail)) {
		errorResponse(w, "This invitation was sent to a different email address. Sign in as "+inviteEmail+" to accept.", 403)
		return
	}

	// Add the member (idempotent, if already a member, just bump the role).
	_, err = db.Pool.Exec(ctx, `
		INSERT INTO workspace_members (workspace_id, user_id, role, invited_by, joined_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3, (SELECT invited_by FROM team_invitations WHERE id = $4), NOW(), NOW())
		ON CONFLICT (workspace_id, user_id) DO UPDATE
		SET role = EXCLUDED.role, updated_at = NOW()`,
		workspaceID, userID, role, inviteID,
	)
	if err != nil {
		errorResponse(w, "Failed to join workspace", 500)
		return
	}

	// Mark the invitation accepted. We keep the original
	// token_hash so a second accept call resolves the same invitation and the
	// status check below makes the operation idempotent. Uniqueness on token
	// is still preserved (one row per token).
	//
	// A previous 'accepted' row for the same email (someone removed and later
	// re-invited) would make this UPDATE violate UNIQUE (workspace_id, email,
	// status); the error was discarded and the invite stayed 'pending' forever,
	// still holding a seat. Drop the stale accepted row first.
	_, _ = db.Pool.Exec(ctx,
		`DELETE FROM team_invitations WHERE workspace_id = $1::uuid AND email = $2 AND status = 'accepted' AND id <> $3::uuid`,
		workspaceID, inviteEmail, inviteID)
	if _, mErr := db.Pool.Exec(ctx,
		`UPDATE team_invitations SET status = 'accepted', updated_at = NOW() WHERE id = $1`, inviteID); mErr != nil {
		logger.Warn("team invite accept: mark accepted", zap.String("invite", inviteID), zap.Error(mErr))
	}

	jsonResponse(w, map[string]any{"success": true, "workspaceId": workspaceID, "role": role}, 200)
}
