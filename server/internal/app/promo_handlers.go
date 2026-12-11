package app

// Promo code redemption.
//
//	POST /api/promo/redeem        customer redeems a code
//	GET  /api/promo/status        is a code still open (public, for the landing copy)
//	GET/POST /api/admin/promos    operator: list / create / deactivate
//
// The grant is a subscription row with no provider subscription id, so
// saas.GetUserPlan expires it on current_period_end with no cron involved.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
)

// promoCodeShape bounds what we will even look up, so a junk request never
// reaches the database and the error is immediate.
func normalizePromoCode(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	// Strip the decorations people paste along with a code.
	s = strings.Trim(s, `"'.,;:!`)
	s = strings.ReplaceAll(s, " ", "")
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

// POST /api/promo/redeem

func promoRedeemHandler(w http.ResponseWriter, r *http.Request) {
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
		errorResponse(w, "Sign in to redeem a code", 401)
		return
	}
	if !requireSessionAuth(w, r) {
		return
	}

	var req struct {
		Code        string `json:"code"`
		WorkspaceID string `json:"workspaceId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	code := normalizePromoCode(req.Code)
	if code == "" {
		errorResponse(w, "Enter a code", 400)
		return
	}

	// Verified email required. Without it one person with a catch-all domain can
	// take the whole cohort, and the promo exists to reach 50 different people.
	var emailVerified bool
	var email string
	if err := db.Pool.QueryRow(ctx,
		`SELECT COALESCE(email_verified,false), COALESCE(email,'') FROM users WHERE id = $1`,
		userID).Scan(&emailVerified, &email); err != nil {
		logger.Error("promo: load user", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	if !emailVerified {
		errorResponse(w, "Confirm your email address first, then redeem the code.", http.StatusForbidden)
		return
	}

	// Target workspace: the one named, else the user's default. Membership is
	// verified below; a caller cannot upgrade a workspace they do not own.
	workspaceID := strings.TrimSpace(req.WorkspaceID)
	if workspaceID == "" {
		workspaceID = defaultWorkspaceForUser(ctx, userID)
	}
	if workspaceID == "" {
		errorResponse(w, "Create a workspace first, then redeem the code.", 400)
		return
	}
	// Owner only, not merely a member: the grant changes billing for everyone in
	// the workspace, and a member should not be able to do that.
	var isOwner bool
	if err := db.Pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM workspaces WHERE id = $1 AND owner_id = $2 AND deleted_at IS NULL)`,
		workspaceID, userID).Scan(&isOwner); err != nil {
		logger.Error("promo: verify ownership", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	if !isOwner {
		errorResponse(w, "Only the workspace owner can redeem a code.", http.StatusForbidden)
		return
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		logger.Error("promo: begin tx", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	defer tx.Rollback(ctx)

	// Serialise redemptions by this user. The one-active-promo rule below is a
	// COUNT followed by an INSERT, so two parallel redeems of two different codes
	// both counted zero and both succeeded.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('promo-redeem:' || $1))`, userID); err != nil {
		logger.Error("promo: lock user", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	// Refuse if this workspace has, or had, a provider-backed subscription.
	// Overwriting a live row would sever the Paddle link while the customer is
	// still billed. A canceled row is refused too: the grant below keeps
	// stripe_subscription_id, and saas treats a row with a provider id and status
	// 'active' as paid with no end date, so a canceled Paddle customer who
	// redeemed a code kept the paid plan forever.
	var existingProviderSub string
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(stripe_subscription_id,'')
		FROM subscriptions
		WHERE workspace_id = $1 AND COALESCE(stripe_subscription_id,'') <> ''`, workspaceID).Scan(&existingProviderSub)
	if err == nil && existingProviderSub != "" {
		errorResponse(w, "This workspace has, or had, a paid subscription. Codes are for new accounts.", http.StatusConflict)
		return
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		logger.Error("promo: check existing subscription", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	// No stacking: one unexpired promo per account, across every campaign. The
	// per-code uniqueness is a database constraint; this is the cross-code rule.
	var activePromo int64
	if err := tx.QueryRow(ctx,
		`SELECT COUNT(*) FROM promo_redemptions WHERE user_id = $1 AND expires_at > NOW()`,
		userID).Scan(&activePromo); err != nil {
		logger.Error("promo: check active redemption", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	if activePromo > 0 {
		errorResponse(w, "You already have an active code on this account.", http.StatusConflict)
		return
	}

	// Claim a seat. The conditional UPDATE is the whole concurrency story: the row
	// is locked for the duration, and redemptions_used < max_redemptions is
	// evaluated under that lock, so 50 seats means 50 even if 200 people paste the
	// code simultaneously. Doing this as SELECT-then-UPDATE would over-issue.
	var plan string
	var durationDays, maxRedemptions, used int
	err = tx.QueryRow(ctx, `
		UPDATE promo_codes
		SET redemptions_used = redemptions_used + 1, updated_at = NOW()
		WHERE code = $1
		  AND active = TRUE
		  AND (expires_at IS NULL OR expires_at > NOW())
		  AND redemptions_used < max_redemptions
		RETURNING plan, duration_days, max_redemptions, redemptions_used`,
		code).Scan(&plan, &durationDays, &maxRedemptions, &used)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// One message for "no such code", "withdrawn", "expired"
			// and "full". Distinguishing them would turn this endpoint into an
			// oracle for guessing valid codes. (It did distinguish them: 410 for
			// any code that existed, 404 otherwise.)
			errorResponse(w, "That code isn't valid or is no longer available.", 404)
			return
		}
		logger.Error("promo: claim seat", zap.String("code", code), zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	expiresAt := time.Now().UTC().Add(time.Duration(durationDays) * 24 * time.Hour)

	// The redemption row. Its UNIQUE(code, user_id) is what stops a double-claim;
	// hitting it rolls the whole transaction back including the counter, so a
	// blocked retry never burns a seat.
	if _, err := tx.Exec(ctx, `
		INSERT INTO promo_redemptions (code, user_id, workspace_id, plan, expires_at, ip_address)
		VALUES ($1, $2, $3, $4, $5, NULLIF($6,''))`,
		code, userID, workspaceID, plan, expiresAt, getClientIP(r)); err != nil {
		if isUniqueViolation(err) {
			errorResponse(w, "You've already redeemed that code.", http.StatusConflict)
			return
		}
		logger.Error("promo: insert redemption", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	// The grant itself. stripe_subscription_id stays NULL on purpose: that is what
	// marks this as a grant rather than revenue, and what makes GetUserPlan honour
	// current_period_end so it expires by itself.
	if _, err := tx.Exec(ctx, `
		INSERT INTO subscriptions (workspace_id, plan, status, current_period_end, created_at, updated_at)
		VALUES ($1, $2, 'active', $3, NOW(), NOW())
		ON CONFLICT (workspace_id) DO UPDATE
		  SET plan = EXCLUDED.plan, status = 'active',
		      current_period_end = EXCLUDED.current_period_end, updated_at = NOW()`,
		workspaceID, plan, expiresAt); err != nil {
		logger.Error("promo: upsert subscription", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	if _, err := tx.Exec(ctx,
		`UPDATE workspaces SET plan = $2, updated_at = NOW() WHERE id = $1`, workspaceID, plan); err != nil {
		logger.Error("promo: update workspace plan", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		logger.Error("promo: commit", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	// Without this the customer keeps the free plan for up to PlanCacheTTL (5
	// minutes) and concludes the code did nothing.
	saas.InvalidatePlanCache(userID)
	saas.InvalidateWorkspacePlanCache(workspaceID)

	logger.Info("promo redeemed",
		zap.String("code", code), zap.String("user", userID),
		zap.String("workspace", workspaceID), zap.Int("seat", used), zap.Int("cap", maxRedemptions))

	jsonResponse(w, map[string]any{
		"success":      true,
		"plan":         plan,
		"planLabel":    saas.PlanDisplayName(plan),
		"expiresAt":    expiresAt.Format(time.RFC3339),
		"durationDays": durationDays,
		"seat":         used,
		"seatsTotal":   maxRedemptions,
		"seatsLeft":    maxRedemptions - used,
		"message":      fmt.Sprintf("%s unlocked for %d days. No card needed. It simply ends on %s unless you subscribe.", saas.PlanDisplayName(plan), durationDays, expiresAt.Format("2 Jan 2006")),
	}, 200)
}

// GET /api/promo/status?code=: public
//
// Lets the landing/launch copy say "31 of 50 left" accurately. Returns only
// aggregate availability, never who redeemed. Unknown codes report unavailable
// rather than "not found", so this cannot be used to enumerate codes.

func promoStatusHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	code := normalizePromoCode(r.URL.Query().Get("code"))
	if code == "" {
		errorResponse(w, "code is required", 400)
		return
	}
	var plan string
	var durationDays, maxRedemptions, used int
	var active bool
	var expiresAt *time.Time
	err := db.Pool.QueryRow(r.Context(), `
		SELECT plan, duration_days, max_redemptions, redemptions_used, active, expires_at
		FROM promo_codes WHERE code = $1`, code).
		Scan(&plan, &durationDays, &maxRedemptions, &used, &active, &expiresAt)
	open := err == nil && active && used < maxRedemptions && (expiresAt == nil || expiresAt.After(time.Now()))
	w.Header().Set("Cache-Control", "public, max-age=30")
	if !open {
		// Unknown, withdrawn, expired and full codes all answer the same, so a
		// guessed (or withdrawn) code cannot be confirmed as real.
		jsonResponse(w, map[string]any{"available": false}, 200)
		return
	}
	jsonResponse(w, map[string]any{
		"available":    open,
		"plan":         plan,
		"planLabel":    saas.PlanDisplayName(plan),
		"durationDays": durationDays,
		"seatsTotal":   maxRedemptions,
		"seatsLeft":    maxRedemptions - used,
	}, 200)
}

// GET/POST /api/admin/promos

func adminPromosHandler(w http.ResponseWriter, r *http.Request) {
	actorID, role, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		rows, err := db.Pool.Query(ctx, `
			SELECT p.code, p.plan, p.duration_days, p.max_redemptions, p.redemptions_used,
			       p.active, p.expires_at, COALESCE(p.note,''), p.created_at,
			       (SELECT COUNT(*) FROM promo_redemptions pr
			         WHERE pr.code = p.code AND pr.expires_at > NOW())
			FROM promo_codes p
			ORDER BY p.created_at DESC
			LIMIT 500`)
		if err != nil {
			logger.Error("admin promos: query", zap.Error(err))
			errorResponse(w, "Failed to load promo codes", 500)
			return
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var code, plan, note string
			var durationDays, maxRedemptions, used int
			var active bool
			var expiresAt *time.Time
			var createdAt time.Time
			var stillActive int64
			if err := rows.Scan(&code, &plan, &durationDays, &maxRedemptions, &used,
				&active, &expiresAt, &note, &createdAt, &stillActive); err != nil {
				logger.Error("admin promos: scan", zap.Error(err))
				errorResponse(w, "Failed to load promo codes", 500)
				return
			}
			// A live code is a short secret that grants a paid plan; support sees
			// that it exists, not the code itself.
			shown := code
			if role != "superadmin" {
				shown = maskPromoCode(code)
			}
			entry := map[string]any{
				"code": shown, "codeMasked": role != "superadmin", "plan": plan, "durationDays": durationDays,
				"maxRedemptions": maxRedemptions, "redemptionsUsed": used,
				"seatsLeft": maxRedemptions - used, "active": active,
				"note": note, "createdAt": createdAt,
				// Redeemed vs still-entitled: the gap is the cohort that has already
				// lapsed, which is the number worth watching after a launch.
				"stillEntitled": stillActive,
			}
			if expiresAt != nil {
				entry["expiresAt"] = expiresAt.UTC().Format(time.RFC3339)
			}
			out = append(out, entry)
		}
		if err := rows.Err(); err != nil {
			logger.Error("admin promos: iterate", zap.Error(err))
			errorResponse(w, "Failed to load promo codes", 500)
			return
		}
		jsonResponse(w, map[string]any{"promos": out}, 200)

	case http.MethodPost:
		// Creating a code gives away paid plans, so superadmin + step-up.
		if !requirePlatformRoleAtLeast(w, role, "superadmin") {
			return
		}
		if !requireStepUp(w, r, actorID) {
			return
		}
		var req struct {
			Code           string `json:"code"`
			Plan           string `json:"plan"`
			DurationDays   int    `json:"durationDays"`
			MaxRedemptions int    `json:"maxRedemptions"`
			Note           string `json:"note"`
			Active         *bool  `json:"active"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		code := normalizePromoCode(req.Code)
		if code == "" {
			errorResponse(w, "code is required", 400)
			return
		}

		// Toggle-only request: flip active without touching the cap, so an
		// operator can withdraw a live campaign in one click.
		if req.Active != nil && req.Plan == "" && req.DurationDays == 0 && req.MaxRedemptions == 0 {
			tag, err := db.Pool.Exec(ctx,
				`UPDATE promo_codes SET active = $2, updated_at = NOW() WHERE code = $1`, code, *req.Active)
			if err != nil {
				logger.Error("admin promos: toggle", zap.Error(err))
				errorResponse(w, "Failed to update code", 500)
				return
			}
			if tag.RowsAffected() == 0 {
				errorResponse(w, "No such code", 404)
				return
			}
			email := actorEmail(ctx, actorID)
			action := "promo.deactivate"
			if *req.Active {
				action = "promo.activate"
			}
			recordAdminAudit(ctx, actorID, email, action, "promo", code, code, nil, getClientIP(r))
			jsonResponse(w, map[string]any{"success": true, "code": code, "active": *req.Active}, 200)
			return
		}

		plan := strings.ToLower(strings.TrimSpace(req.Plan))
		switch plan {
		case "pro", "intermediate", "advanced":
		default:
			errorResponse(w, "plan must be pro, intermediate, or advanced", 400)
			return
		}
		if req.DurationDays <= 0 || req.DurationDays > 366 {
			errorResponse(w, "durationDays must be between 1 and 366", 400)
			return
		}
		// Capped: a typo of 5000 instead of 50 would give away the
		// product, and there is no legitimate self-serve campaign that large yet.
		if req.MaxRedemptions <= 0 || req.MaxRedemptions > 1000 {
			errorResponse(w, "maxRedemptions must be between 1 and 1000", 400)
			return
		}

		active := true
		if req.Active != nil {
			active = *req.Active
		}
		// The cap may be raised but never lowered below what has already been
		// issued, or the CHECK constraint would reject it and the error would be a
		// confusing constraint violation rather than a clear refusal.
		var currentUsed int
		_ = db.Pool.QueryRow(ctx, `SELECT redemptions_used FROM promo_codes WHERE code = $1`, code).Scan(&currentUsed)
		if currentUsed > req.MaxRedemptions {
			errorResponse(w, fmt.Sprintf("%d seats are already claimed; the cap cannot be set below that.", currentUsed), http.StatusConflict)
			return
		}

		if _, err := db.Pool.Exec(ctx, `
			INSERT INTO promo_codes (code, plan, duration_days, max_redemptions, note, active, created_by, created_at, updated_at)
			VALUES ($1, $2, $3, $4, NULLIF($5,''), $6, NULLIF($7,'')::uuid, NOW(), NOW())
			ON CONFLICT (code) DO UPDATE
			  SET plan = EXCLUDED.plan, duration_days = EXCLUDED.duration_days,
			      max_redemptions = EXCLUDED.max_redemptions, note = EXCLUDED.note,
			      active = EXCLUDED.active, updated_at = NOW()`,
			code, plan, req.DurationDays, req.MaxRedemptions, strings.TrimSpace(req.Note), active, actorID); err != nil {
			logger.Error("admin promos: upsert", zap.Error(err))
			errorResponse(w, "Failed to save code", 500)
			return
		}

		email := actorEmail(ctx, actorID)
		recordAdminAudit(ctx, actorID, email, "promo.upsert", "promo", code, code,
			map[string]any{"plan": plan, "durationDays": req.DurationDays, "maxRedemptions": req.MaxRedemptions}, getClientIP(r))
		jsonResponse(w, map[string]any{"success": true, "code": code}, 200)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

// maskPromoCode keeps the first two characters, enough to tell codes apart.
func maskPromoCode(code string) string {
	r := []rune(code)
	if len(r) <= 2 {
		return strings.Repeat("•", len(r))
	}
	return string(r[:2]) + strings.Repeat("•", len(r)-2)
}
