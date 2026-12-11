package app

// Operator console, part three: the surfaces a SaaS operator console is
// normally expected to have and this one did not.
//
//	GET/POST /api/admin/controls        kill switches + status banner
//	GET      /api/platform/notice       public read of the banner
//	GET/POST /api/admin/operators       grant / revoke platform roles
//	GET      /api/admin/user/sessions   a customer's active devices
//	POST     /api/admin/users/revoke-sessions   sign them out everywhere
//	GET      /api/admin/growth          signups, activation, conversion
//	GET      /api/admin/audit           (extended below: filters + CSV)
//
// The role-management endpoint is the one to read carefully. It is a privilege
// escalation surface by definition, so it carries more guardrails than anything
// else in the console.

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/platformflags"
	"github.com/byte-way/trims/server/internal/saas"
)

// GET/POST /api/admin/controls
//
// Kill switches. The point is that an abuse wave can be stopped by a person in
// seconds without a deploy, and that the pause survives a restart.

func adminControlsHandler(w http.ResponseWriter, r *http.Request) {
	actorID, role, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		// Who last touched each switch, so a pause nobody remembers enabling can
		// be traced without opening the audit log.
		meta := map[string]map[string]any{}
		rows, err := db.Pool.Query(ctx, `
			SELECT ps.key, COALESCE(u.email,''), ps.updated_at
			FROM platform_settings ps
			LEFT JOIN users u ON u.id = ps.updated_by`)
		if err != nil {
			logger.Warn("admin controls: metadata", zap.Error(err))
		} else {
			defer rows.Close()
			for rows.Next() {
				var key, email string
				var updatedAt time.Time
				if err := rows.Scan(&key, &email, &updatedAt); err != nil {
					logger.Warn("admin controls: scan metadata", zap.Error(err))
					break
				}
				meta[key] = map[string]any{
					"updatedBy": email,
					"updatedAt": updatedAt.UTC().Format(time.RFC3339),
				}
			}
		}
		jsonResponse(w, map[string]any{
			"settings": platformflags.All(ctx),
			"meta":     meta,
			// Stated rather than implied: nothing here coordinates instances.
			"propagationSeconds": 10,
		}, 200)

	case http.MethodPost:
		// Flipping a switch affects every visitor, so it is superadmin + step-up.
		if !requirePlatformRoleAtLeast(w, role, "superadmin") {
			return
		}
		if !requireStepUp(w, r, actorID) {
			return
		}
		var req struct {
			Key     string `json:"key"`
			Enabled bool   `json:"enabled"`
			Reason  string `json:"reason"`
			Message string `json:"message"`
			Level   string `json:"level"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		key := strings.TrimSpace(req.Key)
		if !platformflags.IsKnownKey(key) {
			// Rejected rather than stored: an unknown key would sit in the table
			// looking active while no code path consults it.
			errorResponse(w, "Unknown control key", 400)
			return
		}
		setting := platformflags.Setting{
			Enabled: req.Enabled,
			Reason:  strings.TrimSpace(req.Reason),
			Message: strings.TrimSpace(req.Message),
			Level:   strings.TrimSpace(req.Level),
		}
		if setting.Level == "" {
			setting.Level = "info"
		}
		applied, err := platformflags.Set(ctx, key, setting, actorID)
		if err != nil {
			logger.Error("admin controls: write", zap.String("key", key), zap.Error(err))
			errorResponse(w, "Failed to save control", 500)
			return
		}
		if !applied {
			errorResponse(w, "Unknown control key", 400)
			return
		}

		email := actorEmail(ctx, actorID)
		action := "platform.control_off"
		if req.Enabled {
			action = "platform.control_on"
		}
		recordAdminAudit(ctx, actorID, email, action, "control", key, key,
			map[string]any{"reason": setting.Reason, "message": setting.Message}, getClientIP(r))
		// Emailed as well as audited: a kill switch left on is a silent outage,
		// and the person who finds it at 3am may not be the one who set it.
		sendAdminAlert(ctx, "Platform control changed",
			fmt.Sprintf("%s was turned %s", key, map[bool]string{true: "ON", false: "OFF"}[req.Enabled]),
			"<p><strong>"+htmlEscapeStr(key)+"</strong> was turned <strong>"+
				map[bool]string{true: "ON", false: "OFF"}[req.Enabled]+
				"</strong> by <strong>"+htmlEscapeStr(email)+"</strong>.</p><p>Reason: "+
				htmlEscapeStr(setting.Reason)+"</p>")
		logger.Warn("platform control changed", zap.String("key", key),
			zap.Bool("enabled", req.Enabled), zap.String("actor", actorID))

		jsonResponse(w, map[string]any{"success": true, "settings": platformflags.All(ctx)}, 200)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

// GET /api/platform/notice: public
//
// The status banner, readable without a session so it can render on the login
// page too, which is exactly where it is needed during an incident.
//
// Returns nothing but the banner. Reusing the admin endpoint would
// have leaked the kill-switch state to anyone who asked, telling an attacker
// whether their flood had triggered a pause.

func platformNoticeHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	s := platformflags.Get(r.Context(), platformflags.KeyStatusBanner)
	if !s.Enabled || strings.TrimSpace(s.Message) == "" {
		// Short cache: long enough to absorb a page-load storm, short enough that
		// clearing a banner is visible quickly.
		w.Header().Set("Cache-Control", "public, max-age=30")
		jsonResponse(w, map[string]any{"active": false}, 200)
		return
	}
	level := strings.ToLower(strings.TrimSpace(s.Level))
	switch level {
	case "info", "warn", "critical":
	default:
		level = "info"
	}
	w.Header().Set("Cache-Control", "public, max-age=30")
	jsonResponse(w, map[string]any{
		"active":  true,
		"message": s.Message,
		"level":   level,
	}, 200)
}

// GET/POST /api/admin/operators
//
// Operator roles are granted and revoked here rather than in a database session,
// because revoking access from someone who has just left is when speed matters.
//
// Guardrails, each for a specific failure:
//
//   - superadmin + step-up, because this hands out the console.
//   - You cannot change your own role. Self-demotion locks you out of the screen
//     you would need to undo it, and there is no self-service path back.
//   - You cannot remove the last superadmin. Otherwise two operators can
//     demote each other into a platform nobody can administer.
//   - A target without 2FA is reported, not blocked: the console gate already
//     refuses them, and blocking here would hide why.

func adminOperatorsHandler(w http.ResponseWriter, r *http.Request) {
	actorID, role, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		rows, err := db.Pool.Query(ctx, `
			SELECT id::text, COALESCE(email,''), COALESCE(name,''),
			       COALESCE(platform_role,''), COALESCE(totp_enabled,false), created_at
			FROM users
			WHERE COALESCE(platform_role,'') <> ''
			ORDER BY platform_role DESC, email`)
		if err != nil {
			logger.Error("admin operators: query", zap.Error(err))
			errorResponse(w, "Failed to load operators", 500)
			return
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var id, email, name, prole string
			var totp bool
			var createdAt time.Time
			if err := rows.Scan(&id, &email, &name, &prole, &totp, &createdAt); err != nil {
				logger.Error("admin operators: scan", zap.Error(err))
				errorResponse(w, "Failed to load operators", 500)
				return
			}
			out = append(out, map[string]any{
				"id": id, "email": email, "name": name, "platformRole": prole,
				"totpEnabled": totp, "createdAt": createdAt,
				"isSelf": id == actorID,
				// Without 2FA the role is inert: requirePlatformAdmin answers 403.
				"consoleReachable": totp,
			})
		}
		if err := rows.Err(); err != nil {
			logger.Error("admin operators: iterate", zap.Error(err))
			errorResponse(w, "Failed to load operators", 500)
			return
		}
		jsonResponse(w, map[string]any{"operators": out}, 200)

	case http.MethodPost:
		if !requirePlatformRoleAtLeast(w, role, "superadmin") {
			return
		}
		if !requireStepUp(w, r, actorID) {
			return
		}
		var req struct {
			UserID string `json:"userId"`
			Email  string `json:"email"`
			Role   string `json:"role"` // support | superadmin | none
			Reason string `json:"reason"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		newRole := strings.ToLower(strings.TrimSpace(req.Role))
		// "none" must be said explicitly: a request that leaves the field out must
		// not demote the target and sign them out.
		switch newRole {
		case "support", "superadmin", "none":
		default:
			errorResponse(w, "role must be support, superadmin, or none", 400)
			return
		}

		targetID, targetEmail, currentRole, err := resolveAdminTargetUser(ctx, req.UserID, req.Email)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				errorResponse(w, "User not found. They must have signed in at least once.", 404)
				return
			}
			if errors.Is(err, errAdminTargetMissing) {
				errorResponse(w, "email or userId is required", 400)
				return
			}
			logger.Error("admin operators: resolve target", zap.Error(err))
			errorResponse(w, "Server error", 500)
			return
		}

		if targetID == actorID {
			errorResponse(w, "You cannot change your own operator role. Ask another superadmin.", http.StatusForbidden)
			return
		}

		// Count and write in one transaction, with the superadmin rows locked, so two
		// superadmins demoting each other at the same moment cannot both pass the
		// check. Only superadmins WITH 2FA count: one without it cannot reach the
		// console, so leaving them as the "last" one would lock everybody out.
		tx, txErr := db.Pool.Begin(ctx)
		if txErr != nil {
			errorResponse(w, "Server error", 500)
			return
		}
		defer tx.Rollback(ctx)
		if currentRole == "superadmin" && newRole != "superadmin" {
			lockRows, err := tx.Query(ctx,
				`SELECT id FROM users WHERE platform_role = 'superadmin' AND COALESCE(totp_enabled,false) FOR UPDATE`)
			if err != nil {
				logger.Error("admin operators: lock superadmins", zap.Error(err))
				errorResponse(w, "Server error", 500)
				return
			}
			var usable int
			targetCounted := false
			for lockRows.Next() {
				var id string
				if lockRows.Scan(&id) == nil {
					usable++
					if id == targetID {
						targetCounted = true
					}
				}
			}
			lockRows.Close()
			remaining := usable
			if targetCounted {
				remaining--
			}
			if remaining < 1 {
				errorResponse(w, "This is the only superadmin who can reach the console. Promote someone else (with 2FA) first.", http.StatusConflict)
				return
			}
		}

		var execErr error
		if newRole == "none" || newRole == "" {
			_, execErr = tx.Exec(ctx, `UPDATE users SET platform_role = NULL, updated_at = NOW() WHERE id = $1`, targetID)
		} else {
			_, execErr = tx.Exec(ctx, `UPDATE users SET platform_role = $2, updated_at = NOW() WHERE id = $1`, targetID, newRole)
		}
		if execErr == nil {
			execErr = tx.Commit(ctx)
		}
		if execErr != nil {
			logger.Error("admin operators: update role", zap.Error(execErr))
			errorResponse(w, "Failed to update role", 500)
			return
		}

		// Any role change ends the target's existing sessions. On demotion that is
		// what makes removal real; on promotion it means every session that can
		// reach the console was started after the grant, so none predates it.
		if newRole != currentRole && !(newRole == "" && currentRole == "") {
			if err := auth.RevokeUserSessions(ctx, targetID); err != nil {
				logger.Warn("admin operators: revoke sessions after role change",
					zap.String("target", targetID), zap.Error(err))
			}
		}

		var targetTotp bool
		_ = db.Pool.QueryRow(ctx, `SELECT COALESCE(totp_enabled,false) FROM users WHERE id = $1`, targetID).Scan(&targetTotp)

		email := actorEmail(ctx, actorID)
		recordAdminAudit(ctx, actorID, email, "operator.role_change", "user", targetID, targetEmail,
			map[string]any{"from": currentRole, "to": newRole, "reason": req.Reason}, getClientIP(r))
		sendAdminAlert(ctx, "Operator role changed",
			"A platform operator role was changed",
			"<p><strong>"+htmlEscapeStr(targetEmail)+"</strong> went from <strong>"+
				htmlEscapeStr(orDash(currentRole))+"</strong> to <strong>"+htmlEscapeStr(orDash(newRole))+
				"</strong>, changed by <strong>"+htmlEscapeStr(email)+"</strong> from IP "+
				htmlEscapeStr(getClientIP(r))+".</p>")
		logger.Warn("operator role changed", zap.String("actor", actorID),
			zap.String("target", targetID), zap.String("from", currentRole), zap.String("to", newRole))

		resp := map[string]any{"success": true, "email": targetEmail, "role": newRole}
		if newRole != "none" && newRole != "" && !targetTotp {
			resp["warning"] = "This account has no 2FA, so the console will answer 403 until they enable it in Settings → Security."
		}
		jsonResponse(w, resp, 200)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "none"
	}
	return s
}

// GET /api/admin/user/sessions?id=
//
// Which devices are signed in. Standard incident-response tooling: a customer
// reporting "someone else is in my account" is answerable from here.

func adminUserSessionsHandler(w http.ResponseWriter, r *http.Request) {
	_, _, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		errorResponse(w, "id is required", 400)
		return
	}
	if !isUUID(id) {
		errorResponse(w, "Invalid id", 400)
		return
	}

	rows, err := db.Pool.Query(ctx, `
		SELECT id::text, COALESCE(device_name,''), COALESCE(device_type,''),
		       COALESCE(browser,''), COALESCE(os,''), COALESCE(ip_address::text,''),
		       COALESCE(country,''), COALESCE(city,''),
		       last_active_at, created_at, expires_at, revoked_at
		FROM sessions
		WHERE user_id = $1
		ORDER BY COALESCE(last_active_at, created_at) DESC
		LIMIT 50`, id)
	if err != nil {
		logger.Error("admin sessions: query", zap.Error(err))
		errorResponse(w, "Failed to load sessions", 500)
		return
	}
	defer rows.Close()

	out := []map[string]any{}
	var activeCount int
	for rows.Next() {
		var sid, deviceName, deviceType, browser, os, ip, country, city string
		var lastActive, createdAt *time.Time
		var expiresAt, revokedAt *time.Time
		if err := rows.Scan(&sid, &deviceName, &deviceType, &browser, &os, &ip,
			&country, &city, &lastActive, &createdAt, &expiresAt, &revokedAt); err != nil {
			logger.Error("admin sessions: scan", zap.Error(err))
			errorResponse(w, "Failed to load sessions", 500)
			return
		}
		active := revokedAt == nil && (expiresAt == nil || expiresAt.After(time.Now()))
		if active {
			activeCount++
		}
		entry := map[string]any{
			"id": sid, "deviceName": deviceName, "deviceType": deviceType,
			"browser": browser, "os": os, "ip": ip,
			"country": country, "city": city, "active": active,
		}
		if lastActive != nil {
			entry["lastActiveAt"] = lastActive.UTC().Format(time.RFC3339)
		}
		if createdAt != nil {
			entry["createdAt"] = createdAt.UTC().Format(time.RFC3339)
		}
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		logger.Error("admin sessions: iterate", zap.Error(err))
		errorResponse(w, "Failed to load sessions", 500)
		return
	}
	jsonResponse(w, map[string]any{"sessions": out, "activeCount": activeCount}, 200)
}

// POST /api/admin/users/revoke-sessions

func adminRevokeUserSessionsHandler(w http.ResponseWriter, r *http.Request) {
	actorID, role, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	// Support keeps this for customers (a containment action); operator targets
	// need a superadmin, checked once the target is resolved.
	if !requireStepUp(w, r, actorID) {
		return
	}
	ctx := r.Context()
	var req struct {
		UserID string `json:"userId"`
		Email  string `json:"email"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	targetID, targetEmail, targetRole, err := resolveAdminTargetUser(ctx, req.UserID, req.Email)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "User not found", 404)
			return
		}
		if errors.Is(err, errAdminTargetMissing) {
			errorResponse(w, "email or userId is required", 400)
			return
		}
		if errors.Is(err, errAdminTargetInvalid) {
			errorResponse(w, "Invalid userId", 400)
			return
		}
		logger.Error("revoke sessions: resolve user", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	// Support may sign out customers, not other operators: signing a superadmin
	// out mid-incident is a disruption tool, not a containment one.
	if targetRole != "" && role != "superadmin" {
		errorResponse(w, "Only a superadmin can sign out another operator", http.StatusForbidden)
		return
	}

	// Bumps token_version and revokes refresh-token families. The version bump
	// alone would not be enough: HandleRefresh does not consult token_version, so
	// a stolen refresh token would keep minting access tokens.
	if err := auth.RevokeUserSessions(ctx, targetID); err != nil {
		logger.Error("revoke sessions: revoke", zap.String("target", targetID), zap.Error(err))
		errorResponse(w, "Failed to sign the user out", 500)
		return
	}
	// Mark the session rows too, so the customer's own security page agrees with
	// what just happened rather than still listing live devices.
	if _, err := db.Pool.Exec(ctx,
		`UPDATE sessions SET revoked_at = NOW() WHERE user_id = $1 AND revoked_at IS NULL`, targetID); err != nil {
		logger.Warn("revoke sessions: mark session rows", zap.String("target", targetID), zap.Error(err))
	}

	email := actorEmail(ctx, actorID)
	recordAdminAudit(ctx, actorID, email, "user.revoke_sessions", "user", targetID, targetEmail,
		map[string]any{"reason": req.Reason}, getClientIP(r))
	jsonResponse(w, map[string]any{
		"success": true,
		"email":   targetEmail,
		"message": "Signed out of every device. Access tokens are dead and refresh families are revoked.",
	}, 200)
}

// GET /api/admin/growth
//
// Signups, activation and conversion. The three numbers that say whether the
// product is growing, as opposed to the totals on the overview which only say
// how much has accumulated.
//
// "Activated" means created at least one link. For a link shortener that is the
// only useful definition of a user who got value: an account with no links has
// signed up and left.

func adminGrowthHandler(w http.ResponseWriter, r *http.Request) {
	_, _, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	days := 30
	if v, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("days"))); err == nil && v >= 7 && v <= 180 {
		days = v
	}

	// Test/deleted accounts are excluded everywhere here. Leaving them in
	// inflated activation and made the signup series meaningless during the
	// period the load scripts were running.
	const realUsers = `email NOT LIKE '%@trims.test' AND email NOT LIKE 'deleted+%'`

	// Daily signups, gap-filled. Without generate_series a day with no signups is
	// a missing row, and a chart drawn from that compresses the gap and
	// reads as steady growth.
	type point struct {
		Date  string `json:"date"`
		Count int64  `json:"count"`
	}
	series := []point{}
	rows, err := db.Pool.Query(ctx, `
		SELECT to_char(d.day, 'YYYY-MM-DD'), COALESCE(c.n, 0)
		FROM generate_series(
		       (CURRENT_DATE - ($1::int - 1) * INTERVAL '1 day')::date,
		       CURRENT_DATE,
		       INTERVAL '1 day') AS d(day)
		LEFT JOIN (
		  SELECT created_at::date AS day, COUNT(*) AS n
		  FROM users
		  WHERE created_at >= CURRENT_DATE - ($1::int - 1) * INTERVAL '1 day'
		    AND `+realUsers+`
		  GROUP BY 1
		) c ON c.day = d.day
		ORDER BY 1`, days)
	if err != nil {
		logger.Error("admin growth: signup series", zap.Error(err))
		errorResponse(w, "Failed to load growth", 500)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var p point
		if err := rows.Scan(&p.Date, &p.Count); err != nil {
			logger.Error("admin growth: scan series", zap.Error(err))
			errorResponse(w, "Failed to load growth", 500)
			return
		}
		series = append(series, p)
	}
	if err := rows.Err(); err != nil {
		logger.Error("admin growth: iterate series", zap.Error(err))
		errorResponse(w, "Failed to load growth", 500)
		return
	}

	var totalUsers, activatedUsers, signups7d, signupsPrev7d int64
	var workspacesWithLinks, totalWorkspaces, paidWorkspaces int64
	counts := []struct {
		sql  string
		dest *int64
	}{
		{`SELECT COUNT(*) FROM users WHERE ` + realUsers, &totalUsers},
		{`SELECT COUNT(DISTINCT l.user_id) FROM links l
		    JOIN users u ON u.id = l.user_id
		   WHERE l.deleted_at IS NULL AND ` + strings.ReplaceAll(realUsers, "email", "u.email"), &activatedUsers},
		{`SELECT COUNT(*) FROM users
		   WHERE created_at >= NOW() - INTERVAL '7 days' AND ` + realUsers, &signups7d},
		{`SELECT COUNT(*) FROM users
		   WHERE created_at >= NOW() - INTERVAL '14 days'
		     AND created_at <  NOW() - INTERVAL '7 days' AND ` + realUsers, &signupsPrev7d},
		{`SELECT COUNT(*) FROM workspaces WHERE deleted_at IS NULL`, &totalWorkspaces},
		{`SELECT COUNT(DISTINCT workspace_id) FROM links
		   WHERE deleted_at IS NULL AND workspace_id IS NOT NULL`, &workspacesWithLinks},
		{`SELECT COUNT(*) FROM subscriptions s
		   WHERE COALESCE(s.plan,'free') NOT IN ('free','basic') AND ` + saas.EntitledSubscriptionSQL("s"), &paidWorkspaces},
	}
	for _, c := range counts {
		if err := db.Pool.QueryRow(ctx, c.sql).Scan(c.dest); err != nil {
			logger.Error("admin growth: count", zap.String("sql", c.sql), zap.Error(err))
			errorResponse(w, "Failed to load growth", 500)
			return
		}
	}

	// Busiest workspaces. Useful for two opposite reasons: these are the accounts
	// worth talking to, and an outlier here is often abuse rather than success.
	type wsRow struct {
		Name       string `json:"name"`
		Slug       string `json:"slug"`
		OwnerEmail string `json:"ownerEmail"`
		Plan       string `json:"plan"`
		Links      int64  `json:"links"`
		Clicks     int64  `json:"clicks"`
	}
	top := []wsRow{}
	topRows, err := db.Pool.Query(ctx, `
		SELECT COALESCE(w.name,''), COALESCE(w.slug,''), COALESCE(u.email,''),
		       `+saas.EffectivePlanSQL("s")+`,
		       COUNT(l.id), COALESCE(SUM(l.click_count),0)
		FROM workspaces w
		LEFT JOIN users u ON u.id = w.owner_id
		LEFT JOIN subscriptions s ON s.workspace_id = w.id
		LEFT JOIN links l ON l.workspace_id = w.id AND l.deleted_at IS NULL
		WHERE w.deleted_at IS NULL
		GROUP BY w.id, w.name, w.slug, u.email, s.id
		HAVING COUNT(l.id) > 0
		ORDER BY COALESCE(SUM(l.click_count),0) DESC, COUNT(l.id) DESC
		LIMIT 10`)
	if err != nil {
		logger.Warn("admin growth: top workspaces", zap.Error(err))
	} else {
		defer topRows.Close()
		for topRows.Next() {
			var row wsRow
			if err := topRows.Scan(&row.Name, &row.Slug, &row.OwnerEmail, &row.Plan, &row.Links, &row.Clicks); err != nil {
				logger.Warn("admin growth: scan top workspace", zap.Error(err))
				break
			}
			top = append(top, row)
		}
	}

	pct := func(part, whole int64) float64 {
		if whole == 0 {
			return 0
		}
		return float64(part) / float64(whole) * 100
	}

	jsonResponse(w, map[string]any{
		"days":                 days,
		"signupSeries":         series,
		"totalUsers":           totalUsers,
		"activatedUsers":       activatedUsers,
		"activationRate":       pct(activatedUsers, totalUsers),
		"signups7d":            signups7d,
		"signupsPrev7d":        signupsPrev7d,
		"totalWorkspaces":      totalWorkspaces,
		"workspacesWithLinks":  workspacesWithLinks,
		"paidWorkspaces":       paidWorkspaces,
		"paidConversionRate":   pct(paidWorkspaces, totalWorkspaces),
		"topWorkspaces":        top,
		"activationDefinition": "A user is activated once they have created at least one link that still exists.",
		"excludes":             "Excludes @trims.test and deleted accounts.",
	}, 200)
}

// adminAuditLogHandler serves GET /api/admin/audit: the audit trail with actor,
// action, target and date filters, paging and CSV export.
func adminAuditLogHandler(w http.ResponseWriter, r *http.Request) {
	_, _, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	q := r.URL.Query()

	where := []string{"1=1"}
	args := []any{}
	idx := 1
	if v := strings.TrimSpace(q.Get("actor")); v != "" {
		where = append(where, "COALESCE(actor_email,'') ILIKE $"+strconv.Itoa(idx))
		args = append(args, likeContains(v))
		idx++
	}
	if v := strings.TrimSpace(q.Get("action")); v != "" {
		where = append(where, "action ILIKE $"+strconv.Itoa(idx))
		args = append(args, likeContains(v))
		idx++
	}
	if v := strings.TrimSpace(q.Get("target")); v != "" {
		where = append(where, "(COALESCE(target_label,'') ILIKE $"+strconv.Itoa(idx)+
			" OR COALESCE(target_id,'') ILIKE $"+strconv.Itoa(idx)+")")
		args = append(args, likeContains(v))
	}
	if v := strings.TrimSpace(q.Get("days")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 365 {
			where = append(where, fmt.Sprintf("created_at >= NOW() - INTERVAL '%d days'", n))
		}
	}
	clause := strings.Join(where, " AND ")

	// CSV export runs before paging: an export limited to the current page is a
	// trap, because it looks complete.
	if strings.EqualFold(strings.TrimSpace(q.Get("format")), "csv") {
		rows, err := db.Pool.Query(ctx, `
			SELECT created_at, COALESCE(actor_email,''), action, target_type,
			       COALESCE(target_id,''), COALESCE(target_label,''), COALESCE(ip_address::text,'')
			FROM admin_audit_logs WHERE `+clause+`
			ORDER BY created_at DESC LIMIT 10000`, args...)
		if err != nil {
			logger.Error("admin audit csv: query", zap.Error(err))
			errorResponse(w, "Export failed", 500)
			return
		}
		defer rows.Close()
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition",
			`attachment; filename="trims-audit-`+time.Now().UTC().Format("2006-01-02")+`.csv"`)
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"timestamp", "actor", "action", "target_type", "target_id", "target_label", "ip"})
		for rows.Next() {
			var createdAt time.Time
			var actor, action, ttype, tid, tlabel, ip string
			if err := rows.Scan(&createdAt, &actor, &action, &ttype, &tid, &tlabel, &ip); err != nil {
				logger.Error("admin audit csv: scan", zap.Error(err))
				break
			}
			// target_label holds tenant-controlled text (emails, slugs); a value such
			// as "=HYPERLINK(...)" would run as a formula in the operator's spreadsheet.
			_ = cw.Write([]string{createdAt.UTC().Format(time.RFC3339), sanitizeCSVField(actor), sanitizeCSVField(action),
				sanitizeCSVField(ttype), sanitizeCSVField(tid), sanitizeCSVField(tlabel), sanitizeCSVField(ip)})
		}
		cw.Flush()
		return
	}

	limit := 100
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("limit"))); err == nil && v > 0 && v <= 500 {
		limit = v
	}
	offset := 0
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("offset"))); err == nil && v >= 0 {
		offset = v
	}

	var total int64
	if err := db.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM admin_audit_logs WHERE `+clause, args...).Scan(&total); err != nil {
		logger.Error("admin audit: count", zap.Error(err))
		errorResponse(w, "Query failed", 500)
		return
	}

	rows, err := db.Pool.Query(ctx, `
		SELECT id::text, COALESCE(actor_email,''), action, target_type, COALESCE(target_id,''),
		       COALESCE(target_label,''), metadata, COALESCE(ip_address::text,''), created_at
		FROM admin_audit_logs WHERE `+clause+`
		ORDER BY created_at DESC
		LIMIT `+strconv.Itoa(limit)+` OFFSET `+strconv.Itoa(offset), args...)
	if err != nil {
		logger.Error("admin audit: query", zap.Error(err))
		errorResponse(w, "Query failed", 500)
		return
	}
	defer rows.Close()

	logs := []map[string]any{}
	for rows.Next() {
		var id, entryActor, action, targetType, targetID, targetLabel, ip string
		var meta json.RawMessage
		var createdAt time.Time
		// The audit trail is the one surface that must never quietly lose rows: a
		// truncated log reads as "this did not happen".
		if err := rows.Scan(&id, &entryActor, &action, &targetType, &targetID, &targetLabel, &meta, &ip, &createdAt); err != nil {
			logger.Error("admin audit: scan row", zap.Error(err))
			errorResponse(w, "Query failed", 500)
			return
		}
		logs = append(logs, map[string]any{
			"id": id, "actorEmail": entryActor, "action": action, "targetType": targetType,
			"targetId": targetID, "targetLabel": targetLabel, "metadata": meta, "ip": ip, "createdAt": createdAt,
		})
	}
	if err := rows.Err(); err != nil {
		logger.Error("admin audit: iterate rows", zap.Error(err))
		errorResponse(w, "Query failed", 500)
		return
	}

	// Distinct actions present, so the UI can offer a real filter list instead of
	// a hardcoded one that drifts from what the code records.
	actions := []string{}
	if aRows, err := db.Pool.Query(ctx, `SELECT DISTINCT action FROM admin_audit_logs ORDER BY action`); err == nil {
		defer aRows.Close()
		for aRows.Next() {
			var a string
			if err := aRows.Scan(&a); err == nil {
				actions = append(actions, a)
			}
		}
	}

	jsonResponse(w, map[string]any{
		"logs": logs, "total": total, "limit": limit, "offset": offset, "actions": actions,
	}, 200)
}
