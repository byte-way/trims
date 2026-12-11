package app

// Platform operator ("super admin") console: a clean-room, Trims-native
// implementation for our Go +
// Postgres stack.
//
// Security model (defense in depth, mirroring Dub's guarantees):
//   1. Admin identity is separate from workspace RBAC: a `platform_role`
//      column on users, not a workspace role. Normal users have none.
//   2. Every admin route re-verifies the role on each request (not just a gate).
//   3. Role gradation: `support` gets read + safety actions; `superadmin` gets
//      destructive actions (impersonate, ban, plan override).
//   4. Non-admins receive 404 (the portal's existence is never revealed).
//   5. Impersonation never exposes passwords: it mints a short-lived,
//      single-use magic-link token and hands back a login URL.
//   6. Every privileged action is written to a dedicated admin_audit_logs trail.

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/ipintel"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/byte-way/trims/server/internal/security"
)

// subtleConstantEq reports whether a and b are equal in constant time.
func subtleConstantEq(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// htmlEscapeStr escapes values interpolated into security-alert email HTML.
func htmlEscapeStr(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")
	return r.Replace(s)
}

// randomHexToken returns a cryptographically-random hex string of n bytes.
func randomHexToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// platformRoleRank orders operator roles for "at least" checks.
var platformRoleRank = map[string]int{
	"support":    1,
	"superadmin": 2,
}

// requirePlatformAdmin authorizes an admin request. It returns the caller's
// userID and role. On any failure it writes a 404 (hiding the portal from
// non-admins, exactly like Dub's page middleware) and returns ok=false.
//
// Operators are additionally required to have two-factor auth enabled: a
// stolen password alone must never be enough to reach the console. That check
// returns a precise 403 (the caller is a known operator, so we tell them why).
func requirePlatformAdmin(w http.ResponseWriter, r *http.Request) (userID, role string, ok bool) {
	if !requireDB(w) {
		return "", "", false
	}
	userID, _ = r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		http.NotFound(w, r)
		return "", "", false
	}
	// An API key is not good enough for this console, even one belonging to an
	// operator with a valid role.
	//
	// ScopeAllowsRequest short-circuits to allow for any key holding the "admin"
	// scope, on any path, so before this check, an operator's API key was a full
	// read credential for the console: every user's email address, the revenue
	// screen, the audit log. API keys are long-lived strings that end up in CI
	// config, .env files and shell history, and none of the reads are step-up
	// gated. 404 rather than 403, for the same reason a non-operator gets 404:
	// the response must not confirm that an admin surface exists here.
	if !auth.IsSessionAuth(r.Context()) {
		logger.Warn("admin console reached with a non-session credential; refused",
			zap.String("user", userID), zap.String("path", r.URL.Path), zap.String("ip", getClientIP(r)))
		http.NotFound(w, r)
		return "", "", false
	}
	var rolePtr *string
	var totpEnabled bool
	if err := db.Pool.QueryRow(r.Context(),
		`SELECT platform_role, COALESCE(totp_enabled,false) FROM users WHERE id = $1`, userID).Scan(&rolePtr, &totpEnabled); err != nil {
		http.NotFound(w, r)
		return "", "", false
	}
	if rolePtr == nil || *rolePtr == "" {
		// Do not reveal that this endpoint exists to non-operators.
		http.NotFound(w, r)
		return "", "", false
	}
	role = strings.TrimSpace(*rolePtr)
	// Only roles the console knows. Any other value (a typo or legacy role, which
	// the column's CHECK should already prevent) must not reach a screen without a
	// rank check.
	if _, known := platformRoleRank[role]; !known {
		logger.Warn("admin console reached with an unknown platform_role; refused",
			zap.String("user", userID), zap.String("role", role))
		http.NotFound(w, r)
		return "", "", false
	}
	if !totpEnabled {
		errorResponse(w, "Two-factor authentication is required to access the operator console. Enable it in Settings → Security, then sign in again.", http.StatusForbidden)
		return "", "", false
	}
	return userID, role, true
}

// requirePlatformRoleAtLeast is the destructive-action gate. Callers below the
// required rank get a 403 (they're known admins, so revealing the action is
// fine: we just deny it).
func requirePlatformRoleAtLeast(w http.ResponseWriter, role, minRole string) bool {
	if platformRoleRank[role] < platformRoleRank[minRole] {
		errorResponse(w, "Insufficient operator privileges", http.StatusForbidden)
		return false
	}
	return true
}

// recordAdminAudit writes a privileged-action entry (fire-and-forget safe).
func recordAdminAudit(ctx context.Context, actorID, actorEmail, action, targetType, targetID, targetLabel string, metadata map[string]any, ip string) {
	var meta any
	if len(metadata) > 0 {
		if b, err := json.Marshal(metadata); err == nil {
			meta = b
		}
	}
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := db.Pool.Exec(bg,
			`INSERT INTO admin_audit_logs (actor_user_id, actor_email, action, target_type, target_id, target_label, metadata, ip_address)
			 VALUES (NULLIF($1,'')::uuid, $2, $3, $4, NULLIF($5,''), NULLIF($6,''), $7, NULLIF($8,''))`,
			actorID, actorEmail, action, targetType, targetID, targetLabel, meta, ip); err != nil {
			logger.Warn("admin audit write failed", zap.Error(err))
		}
	}()
}

// actorEmail looks up the operator's email for the audit trail.
func actorEmail(ctx context.Context, userID string) string {
	var email string
	_ = db.Pool.QueryRow(ctx, `SELECT COALESCE(email,'') FROM users WHERE id = $1`, userID).Scan(&email)
	return email
}

// Step-up ("sudo mode") re-authentication
//
// The most dangerous actions (impersonate, ban, plan override) require the
// operator to re-enter their TOTP within the last 10 minutes, even though they
// already have an active session. This blunts a hijacked-session attacker and
// forces a deliberate, fresh proof of identity for irreversible operations.

const stepUpTTL = 10 * time.Minute

// Step-up brute-force limits.
//
// Step-up is the only control standing between a hijacked operator session and
// impersonate / ban / plan-override, so the shared 30 req/s API limiter is not
// enough. A 6-digit code is weaker than it looks: VerifyTOTP accepts ±2 time
// steps, so five codes are valid at any instant (1-in-200,000 per guess), which
// is reachable by brute force in about two hours at 30 req/s.
//
// Failures are counted per operator and lock the step-up endpoint for that
// account, independently of the request-rate limiter.
const (
	stepUpMaxAttempts   = 5
	stepUpLockoutWindow = 15 * time.Minute
)

func stepUpKey(userID string) string { return "adminstepup:" + userID }

// stepUpSessionKey scopes the step-up window to one signed-in session.
//
// Per operator would hand an attacker holding a second session of the same
// operator (a stolen cookie) a 10-minute window every time the real operator
// stepped up in their own browser. The refresh-token family is the session's
// durable identity; the access token's JTI is the fallback when no refresh
// cookie reaches the API (it rotates every 15 minutes, which only makes the
// window shorter, never wider).
func stepUpSessionKey(r *http.Request, userID string) string {
	if fam := auth.SessionFamilyFor(r.Context(), r, userID); fam != "" {
		return stepUpKey(userID) + ":f:" + fam
	}
	jti, _ := r.Context().Value(auth.JTIKey).(string)
	return stepUpKey(userID) + ":j:" + jti
}

// stepUpFailKey holds the failed-attempt counter for an operator.
func stepUpFailKey(userID string) string { return "adminstepupfail:" + userID }

// devBootstrapTOTPSecret returns the base32 TOTP secret used by the dev
// bootstrap's force2fa option. It is generated per process, and only in
// development, so no publicly known authenticator secret ships in a production
// binary.
//
// A dev operator reads the value from the response so they can enroll it.
func devBootstrapTOTPSecret() (string, error) {
	if cfg.Env != "development" {
		return "", errors.New("dev bootstrap secret is unavailable outside development")
	}
	// 160 bits, base32 without padding: same shape security.GenerateTOTPSetup
	// produces, so authenticator apps accept it unchanged.
	raw := make([]byte, 20)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw), nil
}

// recordStepUpFailure increments the operator's failed step-up counter.
//
// ExpireNX on every call, not Expire only when the count is 1: a dropped Expire
// on that one call left the counter with no TTL, locking the operator out of
// step-up for good.
func recordStepUpFailure(ctx context.Context, userID string) {
	if cache.Client == nil {
		return
	}
	key := stepUpFailKey(userID)
	if err := cache.Client.Incr(ctx, key).Err(); err == nil {
		cache.Client.ExpireNX(ctx, key, stepUpLockoutWindow)
	}
}

// stepUpAttemptKey counts every step-up attempt, right or wrong, in the lockout
// window. It is what makes the cap hold under parallel requests.
func stepUpAttemptKey(userID string) string { return "adminstepupattempt:" + userID }

// reserveStepUpAttempt counts this attempt before the code is checked and reports
// whether it is within budget.
//
// stepUpLockedOut alone was check-then-count: N parallel requests all read a
// failure count under the limit and all got a guess. INCR hands each request its
// own number, so at most stepUpMaxAttempts codes are checked per window however
// the requests are timed. Fails closed when Redis cannot count.
func reserveStepUpAttempt(ctx context.Context, userID string) (bool, error) {
	if cache.Client == nil {
		return false, errors.New("step-up store unavailable")
	}
	key := stepUpAttemptKey(userID)
	n, err := cache.Client.Incr(ctx, key).Result()
	if err != nil {
		return false, err
	}
	cache.Client.ExpireNX(ctx, key, stepUpLockoutWindow)
	return n <= stepUpMaxAttempts, nil
}

// stepUpLockedOut reports whether the operator has exhausted their step-up
// attempts. Fails closed: if the counter cannot be read we refuse, because this
// gate protects irreversible actions.
func stepUpLockedOut(ctx context.Context, userID string) (bool, error) {
	if cache.Client == nil {
		return true, errors.New("step-up store unavailable")
	}
	n, err := cache.Client.Get(ctx, stepUpFailKey(userID)).Int64()
	if err != nil {
		if err == redis.Nil {
			return false, nil
		}
		return true, err
	}
	return n >= stepUpMaxAttempts, nil
}

// clearStepUpFailures resets the counters after a successful verification.
func clearStepUpFailures(ctx context.Context, userID string) {
	if cache.Client != nil {
		cache.Client.Del(ctx, stepUpFailKey(userID), stepUpAttemptKey(userID))
	}
}

// requireStepUp fails closed: without a fresh step-up (or if Redis is down) the
// action is refused with a precise, machine-readable code the UI can act on.
func requireStepUp(w http.ResponseWriter, r *http.Request, userID string) bool {
	if cache.Client == nil {
		errorResponse(w, "Step-up verification unavailable. Try again shortly.", http.StatusServiceUnavailable)
		return false
	}
	n, err := cache.Client.Exists(r.Context(), stepUpSessionKey(r, userID)).Result()
	if err != nil || n == 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": "Confirm your identity with 2FA to perform this action.",
			"code":  "step_up_required",
		})
		return false
	}
	return true
}

// adminStepUpHandler verifies the operator's TOTP and opens a 10-minute
// sensitive-action window. POST /api/admin/step-up {code}
func adminStepUpHandler(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	if strings.TrimSpace(req.Code) == "" {
		errorResponse(w, "Enter the 6-digit code from your authenticator app", 400)
		return
	}

	// Per-operator attempt lockout, independent of the request-rate limiter.
	// Without this the endpoint was brute-forceable (see stepUpMaxAttempts).
	locked, lockErr := stepUpLockedOut(ctx, userID)
	if lockErr != nil {
		logger.Warn("step-up lockout check failed", zap.String("actor", userID), zap.Error(lockErr))
		errorResponse(w, "Step-up verification unavailable. Try again shortly.", http.StatusServiceUnavailable)
		return
	}
	if locked {
		logger.Warn("step-up locked out", zap.String("actor", userID), zap.String("ip", getClientIP(r)))
		errorResponse(w, "Too many incorrect codes. Step-up is locked for 15 minutes.", http.StatusTooManyRequests)
		return
	}
	// Spend an attempt before the code is checked, so parallel requests cannot
	// all slip under the limit.
	withinBudget, budgetErr := reserveStepUpAttempt(ctx, userID)
	if budgetErr != nil {
		logger.Warn("step-up attempt count failed", zap.String("actor", userID), zap.Error(budgetErr))
		errorResponse(w, "Step-up verification unavailable. Try again shortly.", http.StatusServiceUnavailable)
		return
	}
	if !withinBudget {
		logger.Warn("step-up attempt budget spent", zap.String("actor", userID), zap.String("ip", getClientIP(r)))
		errorResponse(w, "Too many incorrect codes. Step-up is locked for 15 minutes.", http.StatusTooManyRequests)
		return
	}

	// Resolve the operator's email once and reuse it, so every audit row and alert
	// names the same actor, even when the DB is under stress.
	email := actorEmail(ctx, userID)

	var secret string
	if err := db.Pool.QueryRow(ctx, `SELECT COALESCE(totp_secret,'') FROM users WHERE id = $1`, userID).Scan(&secret); err != nil {
		errorResponse(w, "Server error", 500)
		return
	}
	if secret == "" {
		errorResponse(w, "No authenticator is enrolled on this account.", 400)
		return
	}
	// TOTP secrets are stored encrypted at rest: decrypt before verifying.
	plainSecret, err := decryptSecret(secret)
	if err != nil {
		errorResponse(w, "Server error", 500)
		return
	}
	if !security.VerifyTOTP(plainSecret, req.Code) {
		recordStepUpFailure(ctx, userID)
		recordAdminAudit(ctx, userID, email, "admin.step_up_failed", "operator", userID, email, nil, getClientIP(r))
		errorResponse(w, "That code is incorrect or expired. Try again.", 401)
		return
	}

	// Opening the sensitive-action window must succeed; a discarded
	// error here would leave the operator believing they had stepped up.
	if cache.Client == nil {
		errorResponse(w, "Step-up verification unavailable. Try again shortly.", http.StatusServiceUnavailable)
		return
	}
	if err := cache.Client.Set(ctx, stepUpSessionKey(r, userID), "1", stepUpTTL).Err(); err != nil {
		logger.Error("step-up window write failed", zap.String("actor", userID), zap.Error(err))
		errorResponse(w, "Step-up verification unavailable. Try again shortly.", http.StatusServiceUnavailable)
		return
	}
	clearStepUpFailures(ctx, userID)

	recordAdminAudit(ctx, userID, email, "admin.step_up", "operator", userID, email, nil, getClientIP(r))
	jsonResponse(w, map[string]any{"success": true, "expiresInSeconds": int(stepUpTTL.Seconds())}, 200)
}

// notifyUserOfImpersonation tells the account holder that support signed in as
// them. Best-effort and asynchronous: a mail failure must not block support.
func notifyUserOfImpersonation(ctx context.Context, to string) {
	to = strings.TrimSpace(to)
	if to == "" || auth.EmailSender == nil {
		return
	}
	go func() {
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if err := auth.EmailSender.SendSecurityAlert(bg, to,
			"TRIMS support accessed your account",
			"A TRIMS operator signed in to your account",
			"<p>A member of the TRIMS team signed in as you, usually to help with a support request. The session lasts at most 30 minutes and cannot change your password, 2FA, billing or API keys.</p><p>If you did not ask for help, reply to this email.</p>"); err != nil {
			logger.Warn("impersonation notice email failed", zap.Error(err))
		}
	}()
}

// likeContains builds an ILIKE "contains" pattern with %, _ and \ escaped, so a
// search for "%" or "_" matches those characters instead of everything (which
// also forced a full scan). PostgreSQL's default LIKE escape is backslash.
func likeContains(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		s = s[:200]
	}
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(s) + "%"
}

// isUUID reports whether s is a canonical UUID. Ids are checked before they
// reach a query so a malformed one is a 400, not a database error 500.
func isUUID(s string) bool {
	_, err := uuid.Parse(strings.TrimSpace(s))
	return err == nil
}

// sendAdminAlert emails the configured security address (SECURITY_ALERT_EMAIL)
// about a privileged event. No-op (logs only) when unconfigured.
func sendAdminAlert(ctx context.Context, subject, headline, bodyHTML string) {
	to := strings.TrimSpace(os.Getenv("SECURITY_ALERT_EMAIL"))
	if to == "" || auth.EmailSender == nil {
		logger.Info("admin security alert (no SECURITY_ALERT_EMAIL configured)", zap.String("subject", subject))
		return
	}
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := auth.EmailSender.SendSecurityAlert(bg, to, subject, headline, bodyHTML); err != nil {
			logger.Warn("failed to send admin security alert", zap.Error(err))
		}
	}()
}

// mintImpersonationLink creates a short-lived (2-minute), single-use magic-link
// token for targetID and returns a login URL. Never exposes a password.
func mintImpersonationLink(ctx context.Context, targetID, actorID string) (string, error) {
	// Resolve the frontend origin first, before a token exists, so a
	// misconfiguration cannot burn the single-use token on an unusable relative
	// URL. Fall back to BASE_URL, and fail loudly if neither is set.
	frontend := strings.TrimRight(strings.TrimSpace(os.Getenv("FRONTEND_URL")), "/")
	if frontend == "" {
		frontend = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	}
	if frontend == "" {
		return "", errors.New("neither FRONTEND_URL nor BASE_URL is configured; cannot build a login link")
	}

	rawToken, err := randomHexToken(32)
	if err != nil {
		return "", err
	}
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO magic_link_tokens (user_id, token_hash, expires_at, created_at, impersonated_by)
		 VALUES ($1, $2, NOW() + INTERVAL '2 minutes', NOW(), $3::uuid)`,
		targetID, tokenHashValue(rawToken), actorID); err != nil {
		return "", err
	}
	// "/magic-link", not "/auth/magic-link": the Next page is in the "(auth)"
	// route group, which contributes no URL segment.
	return frontend + "/magic-link?token=" + url.QueryEscape(rawToken), nil
}

// GET /api/admin/overview: platform-wide stats

func adminOverviewHandler(w http.ResponseWriter, r *http.Request) {
	_, _, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	stats := map[string]any{}

	// Surface count errors: a dashboard of confident zeros would look like a
	// empty platform, and is a bad basis for abuse decisions.
	var totalUsers, newUsers7d, totalWorkspaces, totalLinks, bannedCount int64
	var totalClicks int64
	overviewCounts := []struct {
		sql  string
		dest any
	}{
		{`SELECT COUNT(*) FROM users WHERE email NOT LIKE 'deleted+%@deleted.trims.local'`, &totalUsers},
		{`SELECT COUNT(*) FROM users WHERE created_at >= NOW() - INTERVAL '7 days'`, &newUsers7d},
		{`SELECT COUNT(*) FROM workspaces WHERE deleted_at IS NULL`, &totalWorkspaces},
		{`SELECT COUNT(*) FROM links WHERE deleted_at IS NULL`, &totalLinks},
		{`SELECT COALESCE(SUM(click_count),0) FROM links WHERE deleted_at IS NULL`, &totalClicks},
		{`SELECT COUNT(*) FROM banned_emails`, &bannedCount},
	}
	for _, c := range overviewCounts {
		if err := db.Pool.QueryRow(ctx, c.sql).Scan(c.dest); err != nil {
			logger.Error("admin overview count failed", zap.String("query", c.sql), zap.Error(err))
			errorResponse(w, "Failed to load platform overview", 500)
			return
		}
	}

	stats["totalUsers"] = totalUsers
	stats["newUsers7d"] = newUsers7d
	stats["totalWorkspaces"] = totalWorkspaces
	stats["totalLinks"] = totalLinks
	stats["totalClicks"] = totalClicks
	stats["bannedEmails"] = bannedCount

	// Plan breakdown across active workspaces.
	//
	// 'basic' is normalized to 'free' in SQL. It is a legacy alias: saas's own
	// planDisplayName maps "basic" to "Free", but grouping on the raw column
	// rendered it as a separate plan, so the console showed 49 workspaces on
	// "basic" while Revenue correctly showed nobody paying. Two operator screens
	// disagreeing about who pays is worse than either being slightly wrong.
	//
	// Grouped on the plan each workspace is entitled to now, not workspaces.plan:
	// that column kept saying "pro" after a promo or operator grant ran out.
	planBreakdown := map[string]int64{}
	planRows, err := db.Pool.Query(ctx, `
		SELECT `+saas.EffectivePlanSQL("s")+` AS p, COUNT(*)
		FROM workspaces w
		LEFT JOIN subscriptions s ON s.workspace_id = w.id
		WHERE w.deleted_at IS NULL GROUP BY p`)
	if err != nil {
		logger.Error("admin overview: plan breakdown", zap.Error(err))
		errorResponse(w, "Failed to load platform overview", 500)
		return
	}
	for planRows.Next() {
		var plan string
		var n int64
		if scanErr := planRows.Scan(&plan, &n); scanErr != nil {
			planRows.Close()
			logger.Error("admin overview: scan plan breakdown", zap.Error(scanErr))
			errorResponse(w, "Failed to load platform overview", 500)
			return
		}
		planBreakdown[plan] = n
	}
	planRows.Close()
	stats["planBreakdown"] = planBreakdown

	// Estimated MRR from active/trialing paid subscriptions, at list monthly
	// prices. The price map lives in admin_ops_handlers.go next to the revenue
	// endpoint, so the two screens cannot disagree.
	monthlyPrice := planMonthlyUSD
	var activeSubs int64
	var estimatedMrr int64
	mrrByPlan := map[string]int64{}
	subRows, err := db.Pool.Query(ctx, `SELECT s.plan, COUNT(*) FROM subscriptions s
		WHERE s.status IN ('active','trialing') AND `+saas.EntitledSubscriptionSQL("s")+`
		GROUP BY s.plan`)
	if err != nil {
		logger.Error("admin overview: subscription breakdown", zap.Error(err))
		errorResponse(w, "Failed to load platform overview", 500)
		return
	}
	for subRows.Next() {
		var plan string
		var n int64
		if scanErr := subRows.Scan(&plan, &n); scanErr != nil {
			subRows.Close()
			logger.Error("admin overview: scan subscriptions", zap.Error(scanErr))
			errorResponse(w, "Failed to load platform overview", 500)
			return
		}
		if price, paid := monthlyPrice[plan]; paid {
			activeSubs += n
			planMrr := price * n
			estimatedMrr += planMrr
			mrrByPlan[plan] = planMrr
		}
	}
	subRows.Close()
	stats["activeSubscriptions"] = activeSubs
	stats["estimatedMrr"] = estimatedMrr
	stats["estimatedArr"] = estimatedMrr * 12
	stats["mrrByPlan"] = mrrByPlan

	jsonResponse(w, stats, 200)
}

// GET /api/admin/users?search=&limit=: search users

func adminUsersHandler(w http.ResponseWriter, r *http.Request) {
	_, _, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	search := strings.TrimSpace(r.URL.Query().Get("search"))

	query := `
		SELECT u.id::text, COALESCE(u.email,''), COALESCE(u.name,''), u.platform_role,
		       u.created_at,
		       (SELECT COUNT(*) FROM workspace_members wm WHERE wm.user_id = u.id) AS ws_count,
		       (SELECT COUNT(*) FROM links l WHERE l.user_id = u.id AND l.deleted_at IS NULL) AS link_count,
		       EXISTS(SELECT 1 FROM banned_emails b WHERE b.email = u.email) AS banned
		FROM users u
		WHERE u.email NOT LIKE 'deleted+%@deleted.trims.local'`
	args := []any{}
	if search != "" {
		query += ` AND (u.email ILIKE $1 OR u.name ILIKE $1)`
		args = append(args, likeContains(search))
	}
	query += ` ORDER BY u.created_at DESC LIMIT 50`

	rows, err := db.Pool.Query(ctx, query, args...)
	if err != nil {
		errorResponse(w, "Query failed", 500)
		return
	}
	defer rows.Close()
	users := []map[string]any{}
	for rows.Next() {
		var id, email, name string
		var role *string
		var createdAt time.Time
		var wsCount, linkCount int64
		var banned bool
		// A dropped row removes a user from an abuse investigation, so
		// scan failures are surfaced rather than skipped.
		if err := rows.Scan(&id, &email, &name, &role, &createdAt, &wsCount, &linkCount, &banned); err != nil {
			logger.Error("admin users: scan row", zap.Error(err))
			errorResponse(w, "Query failed", 500)
			return
		}
		users = append(users, map[string]any{
			"id": id, "email": email, "name": name, "platformRole": role,
			"createdAt": createdAt, "workspaceCount": wsCount, "linkCount": linkCount, "banned": banned,
		})
	}
	if err := rows.Err(); err != nil {
		logger.Error("admin users: iterate rows", zap.Error(err))
		errorResponse(w, "Query failed", 500)
		return
	}
	jsonResponse(w, map[string]any{"users": users}, 200)
}

// GET /api/admin/workspaces?search=: search workspaces

func adminWorkspacesHandler(w http.ResponseWriter, r *http.Request) {
	_, _, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	search := strings.TrimSpace(r.URL.Query().Get("search"))

	// plan is the plan the workspace is entitled to now (see saas.EffectivePlanSQL).
	query := `
		SELECT w.id::text, COALESCE(w.name,''), COALESCE(w.slug,''), ` + saas.EffectivePlanSQL("s") + `,
		       w.created_at, COALESCE(o.email,'') AS owner_email,
		       (SELECT COUNT(*) FROM workspace_members wm WHERE wm.workspace_id = w.id) AS members,
		       (SELECT COUNT(*) FROM links l WHERE l.workspace_id = w.id AND l.deleted_at IS NULL) AS links
		FROM workspaces w
		LEFT JOIN users o ON o.id = w.owner_id
		LEFT JOIN subscriptions s ON s.workspace_id = w.id
		WHERE w.deleted_at IS NULL`
	args := []any{}
	if search != "" {
		query += ` AND (w.name ILIKE $1 OR w.slug ILIKE $1 OR o.email ILIKE $1)`
		args = append(args, likeContains(search))
	}
	query += ` ORDER BY w.created_at DESC LIMIT 50`

	rows, err := db.Pool.Query(ctx, query, args...)
	if err != nil {
		errorResponse(w, "Query failed", 500)
		return
	}
	defer rows.Close()
	workspaces := []map[string]any{}
	for rows.Next() {
		var id, name, slug, plan, ownerEmail string
		var createdAt time.Time
		var members, links int64
		if err := rows.Scan(&id, &name, &slug, &plan, &createdAt, &ownerEmail, &members, &links); err != nil {
			logger.Error("admin workspaces: scan row", zap.Error(err))
			errorResponse(w, "Query failed", 500)
			return
		}
		workspaces = append(workspaces, map[string]any{
			"id": id, "name": name, "slug": slug, "plan": plan,
			"createdAt": createdAt, "ownerEmail": ownerEmail, "memberCount": members, "linkCount": links,
		})
	}
	if err := rows.Err(); err != nil {
		logger.Error("admin workspaces: iterate rows", zap.Error(err))
		errorResponse(w, "Query failed", 500)
		return
	}
	jsonResponse(w, map[string]any{"workspaces": workspaces}, 200)
}

// POST /api/admin/impersonate: mint a login link for a user
//
// Never exposes a password. Mirrors Dub: generate a short-lived (2-minute),
// single-use magic-link token and return a login URL the operator can open to
// act as the target user. Reuses the existing, tested magic-link verify flow.

func adminImpersonateHandler(w http.ResponseWriter, r *http.Request) {
	actorID, role, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requirePlatformRoleAtLeast(w, role, "superadmin") {
		return
	}
	if !requireStepUp(w, r, actorID) {
		return
	}
	ctx := r.Context()
	var req struct {
		Email  string `json:"email"`
		UserID string `json:"userId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	var targetID, targetEmail string
	var targetRole *string
	var lookupErr error
	if id := strings.TrimSpace(req.UserID); id != "" {
		if !isUUID(id) {
			errorResponse(w, "Invalid userId", 400)
			return
		}
		lookupErr = db.Pool.QueryRow(ctx, `SELECT id::text, COALESCE(email,''), platform_role FROM users WHERE id = $1`, id).Scan(&targetID, &targetEmail, &targetRole)
	} else if strings.TrimSpace(req.Email) != "" {
		lookupErr = db.Pool.QueryRow(ctx, `SELECT id::text, COALESCE(email,''), platform_role FROM users WHERE lower(email) = lower($1)`, strings.TrimSpace(req.Email)).Scan(&targetID, &targetEmail, &targetRole)
	} else {
		errorResponse(w, "email or userId is required", 400)
		return
	}
	if errors.Is(lookupErr, pgx.ErrNoRows) {
		errorResponse(w, "User not found", 404)
		return
	}
	if lookupErr != nil {
		errorResponse(w, "Server error", 500)
		return
	}
	// Never sign in as another operator: that would launder one operator's
	// actions through another's account and sidestep their 2FA.
	if targetRole != nil && strings.TrimSpace(*targetRole) != "" {
		errorResponse(w, "Operator accounts can't be impersonated", http.StatusForbidden)
		return
	}

	rawURL, err := mintImpersonationLink(ctx, targetID, actorID)
	if err != nil {
		errorResponse(w, "Failed to create session token", 500)
		return
	}
	impersonateURL := rawURL

	// Resolved once, so the audit row and the alert email cannot disagree or both
	// come back empty under DB stress.
	actorMail := actorEmail(ctx, actorID)
	recordAdminAudit(ctx, actorID, actorMail, "user.impersonate", "user", targetID, targetEmail, nil, getClientIP(r))
	logger.Warn("admin impersonation issued", zap.String("actor", actorID), zap.String("target", targetEmail))
	sendAdminAlert(ctx,
		"TRIMS: account impersonated",
		"An operator impersonated a user account",
		fmt.Sprintf("Operator <strong>%s</strong> generated a login link for <strong>%s</strong> from IP %s.", htmlEscapeStr(actorMail), htmlEscapeStr(targetEmail), htmlEscapeStr(getClientIP(r))))
	notifyUserOfImpersonation(ctx, targetEmail)

	jsonResponse(w, map[string]any{
		"success":        true,
		"email":          targetEmail,
		"impersonateUrl": impersonateURL,
		"expiresIn":      "2 minutes",
		"sessionLength":  "30 minutes, read-mostly: credentials, billing and deletion are blocked",
	}, 200)
}

// POST /api/admin/ban: ban a user and blocklist their email

func adminBanUserHandler(w http.ResponseWriter, r *http.Request) {
	actorID, role, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requirePlatformRoleAtLeast(w, role, "superadmin") {
		return
	}
	if !requireStepUp(w, r, actorID) {
		return
	}
	ctx := r.Context()
	var req struct {
		Email  string `json:"email"`
		UserID string `json:"userId"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	var targetID, targetEmail string
	var targetRole *string
	var lookupErr error
	if strings.TrimSpace(req.UserID) != "" {
		lookupErr = db.Pool.QueryRow(ctx, `SELECT id::text, COALESCE(email,''), platform_role FROM users WHERE id = $1`, req.UserID).Scan(&targetID, &targetEmail, &targetRole)
	} else if strings.TrimSpace(req.Email) != "" {
		lookupErr = db.Pool.QueryRow(ctx, `SELECT id::text, COALESCE(email,''), platform_role FROM users WHERE lower(email) = lower($1)`, strings.TrimSpace(req.Email)).Scan(&targetID, &targetEmail, &targetRole)
	} else {
		errorResponse(w, "email or userId is required", 400)
		return
	}
	if errors.Is(lookupErr, pgx.ErrNoRows) {
		errorResponse(w, "User not found", 404)
		return
	}
	if lookupErr != nil {
		errorResponse(w, "Server error", 500)
		return
	}
	// Safety rails: never ban yourself or another operator.
	if targetID == actorID {
		errorResponse(w, "You cannot ban your own account", 400)
		return
	}
	if targetRole != nil && *targetRole != "" {
		errorResponse(w, "Cannot ban another platform operator. Remove their platform role first.", 400)
		return
	}

	// Collect the redirect cache keys to evict after the ban: the alias and
	// verified domain host of every link this ban removes. That covers links other
	// members created inside a workspace the target owns, which redirectHandler
	// would otherwise keep serving (it filters on links.deleted_at, not the
	// workspace's). The cache is keyed on the domain-namespaced alias, so bare
	// short codes would miss every custom-alias and custom-domain link.
	cacheKeys := []string{}
	if cr, e := db.Pool.Query(ctx, `
		SELECT l.alias, COALESCE(d.domain, '')
		FROM links l
		LEFT JOIN domains d ON d.id = l.domain_id AND d.deleted_at IS NULL
		WHERE l.deleted_at IS NULL
		  AND (l.user_id = $1 OR l.workspace_id IN (SELECT id FROM workspaces WHERE owner_id = $1 AND deleted_at IS NULL))`,
		targetID); e == nil {
		for cr.Next() {
			var a, dh string
			if cr.Scan(&a, &dh) == nil {
				cacheKeys = append(cacheKeys, redirectCacheKey(strings.ToLower(dh), a))
			}
		}
		cr.Close()
	} else {
		logger.Warn("ban: collect cache keys failed", zap.String("target", targetID), zap.Error(e))
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	// Roll back on a detached context: using the request context meant a client
	// disconnect left the rollback running on an already-cancelled context.
	defer func() { _ = tx.Rollback(context.Background()) }()
	// Revoke sessions, soft-delete links + owned workspaces, drop memberships,
	// and blocklist the email so it can't be used to re-register.
	if _, err := tx.Exec(ctx, `UPDATE users SET token_version = token_version + 1, updated_at = NOW() WHERE id = $1`, targetID); err != nil {
		errorResponse(w, "Failed to ban user", 500)
		return
	}
	// Remove the target's own links and every link inside a workspace they own, so
	// a banned owner's workspace stops serving their collaborators' links.
	if _, err := tx.Exec(ctx, `
		UPDATE links SET deleted_at = NOW(), updated_at = NOW()
		WHERE deleted_at IS NULL
		  AND (user_id = $1 OR workspace_id IN (SELECT id FROM workspaces WHERE owner_id = $1 AND deleted_at IS NULL))`,
		targetID); err != nil {
		errorResponse(w, "Failed to ban user", 500)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE workspaces SET deleted_at = NOW(), updated_at = NOW() WHERE owner_id = $1 AND deleted_at IS NULL`, targetID); err != nil {
		errorResponse(w, "Failed to ban user", 500)
		return
	}
	if _, err := tx.Exec(ctx, `DELETE FROM workspace_members WHERE user_id = $1`, targetID); err != nil {
		errorResponse(w, "Failed to ban user", 500)
		return
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO banned_emails (email, reason, banned_by) VALUES (lower($1), NULLIF($2,''), $3)
		 ON CONFLICT (email) DO UPDATE SET reason = EXCLUDED.reason, banned_by = EXCLUDED.banned_by`,
		targetEmail, strings.TrimSpace(req.Reason), actorID); err != nil {
		errorResponse(w, "Failed to ban user", 500)
		return
	}

	// Write the audit entry inside the same transaction as the ban. The
	// fire-and-forget helper only warns on failure, so a committed ban could lose
	// its trail entry: unacceptable for the record of an irreversible action.
	actorMail := actorEmail(ctx, actorID)
	banMeta, _ := json.Marshal(map[string]any{
		"reason":       strings.TrimSpace(req.Reason),
		"linksRemoved": len(cacheKeys),
	})
	if _, err := tx.Exec(ctx,
		`INSERT INTO admin_audit_logs (actor_user_id, actor_email, action, target_type, target_id, target_label, metadata, ip_address)
		 VALUES (NULLIF($1,'')::uuid, $2, 'user.ban', 'user', NULLIF($3,''), NULLIF($4,''), $5, NULLIF($6,''))`,
		actorID, actorMail, targetID, targetEmail, banMeta, getClientIP(r)); err != nil {
		logger.Error("ban: audit write failed, aborting", zap.Error(err))
		errorResponse(w, "Failed to ban user", 500)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		errorResponse(w, "Failed to ban user", 500)
		return
	}

	for _, key := range cacheKeys {
		evictRedirectCache(key)
	}
	auth.InvalidateTokenVersionCache(targetID)
	logger.Warn("admin banned user", zap.String("actor", actorID), zap.String("target", targetEmail))
	sendAdminAlert(ctx,
		"TRIMS: user account banned",
		"An operator banned a user account",
		fmt.Sprintf("Operator <strong>%s</strong> banned <strong>%s</strong> (reason: %s) from IP %s. %d links were removed.",
			htmlEscapeStr(actorMail), htmlEscapeStr(targetEmail), htmlEscapeStr(req.Reason), htmlEscapeStr(getClientIP(r)), len(cacheKeys)))

	jsonResponse(w, map[string]any{"success": true, "bannedEmail": targetEmail}, 200)
}

// POST /api/admin/grant-plan: audited plan override (any workspace)

func adminGrantPlanHandler(w http.ResponseWriter, r *http.Request) {
	actorID, role, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requirePlatformRoleAtLeast(w, role, "superadmin") {
		return
	}
	if !requireStepUp(w, r, actorID) {
		return
	}
	ctx := r.Context()
	var req struct {
		WorkspaceID string `json:"workspaceId"`
		Plan        string `json:"plan"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	switch req.Plan {
	case "free", "basic", "pro", "intermediate", "advanced":
	default:
		errorResponse(w, "Invalid plan", 400)
		return
	}
	if !isUUID(req.WorkspaceID) {
		errorResponse(w, "Invalid workspaceId", 400)
		return
	}
	var ownerID, slug string
	if err := db.Pool.QueryRow(ctx, `SELECT COALESCE(owner_id::text,''), COALESCE(slug,'') FROM workspaces WHERE id = $1 AND deleted_at IS NULL`, req.WorkspaceID).Scan(&ownerID, &slug); err != nil {
		errorResponse(w, "Workspace not found", 404)
		return
	}
	status := "active"
	if req.Plan == "free" {
		status = "canceled"
	}
	// Both writes in one transaction: subscriptions.plan and workspaces.plan are
	// both read by plan gating, so a half-applied grant gave confusing
	// entitlements.
	//
	// A grant over an ended Paddle subscription drops that subscription's ids. A
	// row with a provider id and status 'active' counts as paid with no end date,
	// so the 30-day grant never expired. A live subscription keeps its ids (and
	// its next Paddle event or the expiry worker puts the paid plan back).
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		errorResponse(w, "Failed to set plan", 500)
		return
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `
		INSERT INTO subscriptions (workspace_id, plan, status, current_period_end)
		VALUES ($1, $2, $3, NOW() + INTERVAL '30 days')
		ON CONFLICT (workspace_id)
		DO UPDATE SET plan = EXCLUDED.plan, status = EXCLUDED.status,
		              current_period_end = EXCLUDED.current_period_end,
		              stripe_subscription_id = CASE WHEN subscriptions.status IN ('active','trialing','past_due')
		                                            THEN subscriptions.stripe_subscription_id END,
		              stripe_price_id = CASE WHEN subscriptions.status IN ('active','trialing','past_due')
		                                     THEN subscriptions.stripe_price_id END,
		              cancel_at_period_end = CASE WHEN subscriptions.status IN ('active','trialing','past_due')
		                                          THEN subscriptions.cancel_at_period_end ELSE false END,
		              updated_at = NOW()`,
		req.WorkspaceID, req.Plan, status); err != nil {
		errorResponse(w, "Failed to set plan", 500)
		return
	}
	if _, err := tx.Exec(ctx,
		`UPDATE workspaces SET plan = $1, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL`,
		req.Plan, req.WorkspaceID); err != nil {
		logger.Error("grant plan: workspace update failed",
			zap.String("workspace", req.WorkspaceID), zap.Error(err))
		errorResponse(w, "Failed to set plan", 500)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		errorResponse(w, "Failed to set plan", 500)
		return
	}
	if ownerID != "" {
		saas.InvalidatePlanCache(ownerID)
	}
	saas.InvalidateWorkspacePlanCache(req.WorkspaceID)
	recordAdminAudit(ctx, actorID, actorEmail(ctx, actorID), "plan.override", "workspace", req.WorkspaceID, slug,
		map[string]any{"plan": req.Plan}, getClientIP(r))
	jsonResponse(w, map[string]any{"success": true, "plan": req.Plan}, 200)
}

// Link resolution for moderation.
//
// Accepts whatever an operator has in front of them: a pasted short URL
// ("https://trims.app/scam", "go.acme.com/promo"), a bare slug, or the internal
// short_code.
//
// The slug a visitor sees is the alias, and for a link created with a custom
// alias it differs from the short code. Resolving on short_code alone would
// answer "Link not found" for the real URL from an abuse report, on exactly the
// links most worth removing.
//
// Ambiguity is refused rather than guessed: the same alias can exist under
// several custom domains, and picking whichever row the planner returned first
// would sometimes take down the wrong tenant's link.

// parseLinkInput splits an operator's input into a host (may be empty) and slug.
func parseLinkInput(raw string) (host, slug string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	// Tolerate input without a scheme ("trims.app/abc") so a copy-paste from a
	// browser address bar or an email works either way.
	probe := s
	if !strings.Contains(probe, "://") && strings.Contains(probe, "/") {
		probe = "https://" + probe
	}
	if strings.Contains(probe, "://") {
		if u, err := url.Parse(probe); err == nil && u != nil {
			host = stripHostPort(u.Hostname())
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			for i := len(parts) - 1; i >= 0; i-- {
				if p := strings.TrimSpace(parts[i]); p != "" {
					slug = p
					break
				}
			}
			if slug != "" {
				return host, slug
			}
		}
	}
	// Bare slug.
	return "", strings.Trim(s, "/")
}

// moderationDBError marks a database failure inside resolveModerationTarget, so
// callers answer a generic 500 instead of echoing driver/SQL text to the client.
type moderationDBError struct{ err error }

func (e moderationDBError) Error() string { return "link lookup failed: " + e.err.Error() }
func (e moderationDBError) Unwrap() error { return e.err }

// moderationErrorResponse writes the right response for a resolve error.
func moderationErrorResponse(w http.ResponseWriter, err error) {
	var dbErr moderationDBError
	if errors.As(err, &dbErr) {
		logger.Error("admin moderation: link lookup", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	// Ambiguous or empty input is operator-fixable, so it is returned verbatim.
	errorResponse(w, err.Error(), 400)
}

// resolveModerationTarget finds exactly one link matching the operator's input.
// removed selects whether to look at live links (false) or removed ones (true).
func resolveModerationTarget(ctx context.Context, raw string, removed bool) (shortCode, alias, domainHost string, err error) {
	host, slug := parseLinkInput(raw)
	if slug == "" {
		return "", "", "", errors.New("paste a short link or its code")
	}

	// The platform host is represented as an empty domain on the row (platform
	// links have domain_id NULL), so it filters differently from a custom domain.
	domainFilter := "TRUE"
	args := []any{slug}
	switch {
	case host == "":
		// No host given: search every domain and refuse if ambiguous.
	case host == basePlatformHost:
		domainFilter = "COALESCE(d.domain,'') = ''"
	default:
		domainFilter = "lower(COALESCE(d.domain,'')) = lower($2)"
		args = append(args, host)
	}

	deletedFilter := "l.deleted_at IS NULL"
	if removed {
		deletedFilter = "l.deleted_at IS NOT NULL"
	}

	rows, qErr := db.Pool.Query(ctx, `
		SELECT l.short_code, COALESCE(l.alias,''), COALESCE(d.domain,'')
		FROM links l
		LEFT JOIN domains d ON d.id = l.domain_id AND d.deleted_at IS NULL
		WHERE `+deletedFilter+`
		  AND (l.short_code = $1 OR lower(COALESCE(l.alias,'')) = lower($1))
		  AND `+domainFilter+`
		LIMIT 10`, args...)
	if qErr != nil {
		return "", "", "", moderationDBError{qErr}
	}
	defer rows.Close()

	type match struct{ code, alias, domain string }
	found := []match{}
	for rows.Next() {
		var m match
		if scanErr := rows.Scan(&m.code, &m.alias, &m.domain); scanErr != nil {
			return "", "", "", moderationDBError{scanErr}
		}
		found = append(found, m)
	}
	if rows.Err() != nil {
		return "", "", "", moderationDBError{rows.Err()}
	}

	switch len(found) {
	case 0:
		return "", "", "", errLinkNotFound
	case 1:
		return found[0].code, found[0].alias, found[0].domain, nil
	default:
		hosts := make([]string, 0, len(found))
		for _, m := range found {
			h := m.domain
			if h == "" {
				h = basePlatformHost
			}
			hosts = append(hosts, h)
		}
		return "", "", "", fmt.Errorf("%q exists on %s: paste the full URL including the domain so the right one is removed",
			slug, strings.Join(hosts, ", "))
	}
}

var errLinkNotFound = errors.New("no matching link")

// POST /api/admin/links/takedown: disable an abusive link

func adminLinkTakedownHandler(w http.ResponseWriter, r *http.Request) {
	actorID, _, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	// Support operators keep takedown (it is the core abuse-response tool), but it
	// is destructive and cross-tenant, so it needs a fresh step-up like every
	// other mutating action in this console.
	if !requireStepUp(w, r, actorID) {
		return
	}
	ctx := r.Context()
	var req struct {
		ShortCode string `json:"shortCode"`
		// Link accepts a pasted short URL or a bare slug. ShortCode is kept for
		// callers that already have the internal code.
		Link   string `json:"link"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	input := strings.TrimSpace(req.Link)
	if input == "" {
		input = strings.TrimSpace(req.ShortCode)
	}
	if input == "" {
		errorResponse(w, "Paste the short link (or its code) to take down", 400)
		return
	}

	// Resolution happens before the soft-delete for two reasons. The redirect
	// cache is keyed on the domain-namespaced alias rather than the short_code:
	// evicting with a bare short_code left custom-alias and custom-domain links
	// serving from cache after the operator was told it worked, i.e. it failed on
	// exactly the links most likely to be abused. And the input may be an alias,
	// which is what a pasted URL contains.
	code, alias, domainHost, rErr := resolveModerationTarget(ctx, input, false)
	if rErr != nil {
		if errors.Is(rErr, errLinkNotFound) {
			errorResponse(w, "No live link matches that. It may already be removed: check the Removed tab.", 404)
			return
		}
		if errors.Is(rErr, context.Canceled) || errors.Is(rErr, context.DeadlineExceeded) {
			errorResponse(w, "Server error", 500)
			return
		}
		moderationErrorResponse(w, rErr)
		return
	}

	tag, err := db.Pool.Exec(ctx, `UPDATE links SET deleted_at = NOW(), updated_at = NOW() WHERE short_code = $1 AND deleted_at IS NULL`, code)
	if err != nil {
		errorResponse(w, "Server error", 500)
		return
	}
	if tag.RowsAffected() == 0 {
		errorResponse(w, "Link not found or already removed", 404)
		return
	}
	evictRedirectCache(redirectCacheKey(strings.ToLower(domainHost), alias))

	email := actorEmail(ctx, actorID)
	recordAdminAudit(ctx, actorID, email, "link.takedown", "link", code, code,
		map[string]any{"reason": req.Reason, "alias": alias, "domain": domainHost, "input": input}, getClientIP(r))
	logger.Warn("admin link takedown", zap.String("actor", actorID), zap.String("code", code))
	// The resolved identity is echoed back so the operator can see which link was
	// removed. With alias-based input the short_code is not something they knew,
	// and "success: true" alone gives them no way to confirm it was the right one.
	jsonResponse(w, map[string]any{
		"success":   true,
		"shortCode": code,
		"alias":     alias,
		"domain":    domainHost,
	}, 200)
}

// GET /api/admin/audit: recent privileged actions

// Development only: bootstrap the first platform operator
//
// In production the first superadmin is set directly in the database
// (UPDATE users SET platform_role = 'superadmin' WHERE email = ...). This
// endpoint is a development convenience.
//
// Hardened against APP_ENV misconfiguration: it requires both
// APP_ENV=development and a matching X-Dev-Secret header equal to the
// DEV_BOOTSTRAP_SECRET env var (which is unset in production). Two independent
// misconfigurations would be needed to expose self-grant, not one.
// devEndpointsEnabled gates the /api/dev/* bootstrap endpoints.
//
// APP_ENV must say "development" explicitly. cfg.Env falls back to
// "development" when APP_ENV is unset, so a production host whose .env forgot
// APP_ENV (the Azure path writes it by hand) exposed a free plan grant to every
// workspace owner and the operator bootstrap below.
func devEndpointsEnabled() bool {
	return cfg.Env == "development" && strings.EqualFold(strings.TrimSpace(os.Getenv("APP_ENV")), "development")
}

// minDevBootstrapSecretLen is the shortest DEV_BOOTSTRAP_SECRET accepted. The
// header is the only thing between any signed-in user and a superadmin role,
// so a short value would be guessable.
const minDevBootstrapSecretLen = 32

func devGrantPlatformRoleHandler(w http.ResponseWriter, r *http.Request) {
	if !devEndpointsEnabled() {
		http.NotFound(w, r)
		return
	}
	secret := strings.TrimSpace(os.Getenv("DEV_BOOTSTRAP_SECRET"))
	if len(secret) < minDevBootstrapSecretLen || !subtleConstantEq(r.Header.Get("X-Dev-Secret"), secret) {
		// Inert unless the operator explicitly configured a long dev secret and it matches.
		http.NotFound(w, r)
		return
	}
	// A person bootstraps an operator, not an API key: a key that leaked from CI
	// must not be able to promote its owner.
	if !auth.IsSessionAuth(r.Context()) {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	var req struct {
		Role     string `json:"role"`
		Force2FA bool   `json:"force2fa"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	// Returned to the caller only when force2fa minted a new secret, so a dev
	// operator can enroll it in their authenticator app.
	grantedTOTPSecret := ""

	switch req.Role {
	case "support", "superadmin":
		if _, err := db.Pool.Exec(ctx, `UPDATE users SET platform_role = $1 WHERE id = $2`, req.Role, userID); err != nil {
			errorResponse(w, "Failed to set role", 500)
			return
		}
		// Dev convenience: operators must have 2FA to use the console, so seed a
		// freshly generated TOTP secret (encrypted at rest, like real enrollment) and
		// hand it back so the dev operator can enroll it. It is generated per call
		// and only in development, so no publicly known secret ships in a production
		// binary.
		if req.Force2FA {
			devSecret, secErr := devBootstrapTOTPSecret()
			if secErr != nil {
				errorResponse(w, "Failed to generate a dev authenticator secret", 500)
				return
			}
			enc, encErr := encryptSecret(devSecret)
			if encErr != nil {
				errorResponse(w, "Failed to store the dev authenticator secret", 500)
				return
			}
			if _, err := db.Pool.Exec(ctx,
				`UPDATE users SET totp_enabled = true, totp_secret = $2, totp_verified_at = NOW() WHERE id = $1`,
				userID, enc); err != nil {
				errorResponse(w, "Failed to enable dev 2FA", 500)
				return
			}
			grantedTOTPSecret = devSecret
		}
		em := actorEmail(ctx, userID)
		recordAdminAudit(ctx, userID, em, "operator.granted", "user", userID, em, map[string]any{"role": req.Role}, getClientIP(r))
		sendAdminAlert(ctx,
			"TRIMS: new platform operator created",
			"A new platform operator was created",
			fmt.Sprintf("<strong>%s</strong> was granted the platform role <strong>%s</strong> from IP %s.", htmlEscapeStr(em), htmlEscapeStr(req.Role), htmlEscapeStr(getClientIP(r))))
	case "none", "":
		if _, err := db.Pool.Exec(ctx, `UPDATE users SET platform_role = NULL WHERE id = $1`, userID); err != nil {
			errorResponse(w, "Failed to clear role", 500)
			return
		}
	default:
		errorResponse(w, "Invalid role", 400)
		return
	}
	resp := map[string]any{"success": true, "role": req.Role}
	if grantedTOTPSecret != "" {
		resp["totpSecret"] = grantedTOTPSecret
		resp["note"] = "Enroll this secret in your authenticator app. It is shown once and only in development."
	}
	jsonResponse(w, resp, 200)
}

// POST /api/admin/impersonate-workspace: log in as a workspace owner

func adminImpersonateWorkspaceHandler(w http.ResponseWriter, r *http.Request) {
	actorID, role, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requirePlatformRoleAtLeast(w, role, "superadmin") {
		return
	}
	if !requireStepUp(w, r, actorID) {
		return
	}
	ctx := r.Context()
	var req struct {
		WorkspaceID string `json:"workspaceId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	if strings.TrimSpace(req.WorkspaceID) == "" {
		errorResponse(w, "workspaceId is required", 400)
		return
	}
	if !isUUID(req.WorkspaceID) {
		errorResponse(w, "Invalid workspaceId", 400)
		return
	}
	var ownerID, ownerEmail, slug string
	var ownerRole *string
	err := db.Pool.QueryRow(ctx,
		`SELECT COALESCE(w.owner_id::text,''), COALESCE(o.email,''), COALESCE(w.slug,''), o.platform_role
		 FROM workspaces w LEFT JOIN users o ON o.id = w.owner_id
		 WHERE w.id = $1 AND w.deleted_at IS NULL`, req.WorkspaceID).Scan(&ownerID, &ownerEmail, &slug, &ownerRole)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Workspace not found", 404)
		return
	}
	if err != nil || ownerID == "" {
		errorResponse(w, "Workspace has no owner to impersonate", 404)
		return
	}
	if ownerRole != nil && strings.TrimSpace(*ownerRole) != "" {
		errorResponse(w, "This workspace is owned by an operator and can't be impersonated", http.StatusForbidden)
		return
	}
	url, err := mintImpersonationLink(ctx, ownerID, actorID)
	if err != nil {
		errorResponse(w, "Failed to create session token", 500)
		return
	}
	actorMail := actorEmail(ctx, actorID)
	recordAdminAudit(ctx, actorID, actorMail, "workspace.impersonate", "workspace", req.WorkspaceID, slug,
		map[string]any{"ownerEmail": ownerEmail}, getClientIP(r))
	logger.Warn("admin workspace impersonation issued", zap.String("actor", actorID), zap.String("workspace", slug))
	sendAdminAlert(ctx,
		"TRIMS: workspace impersonated",
		"An operator impersonated a workspace owner",
		fmt.Sprintf("Operator <strong>%s</strong> generated a login link for the owner (<strong>%s</strong>) of workspace <strong>%s</strong> from IP %s.",
			htmlEscapeStr(actorMail), htmlEscapeStr(ownerEmail), htmlEscapeStr(slug), htmlEscapeStr(getClientIP(r))))
	notifyUserOfImpersonation(ctx, ownerEmail)
	jsonResponse(w, map[string]any{
		"success":        true,
		"ownerEmail":     ownerEmail,
		"workspaceSlug":  slug,
		"impersonateUrl": url,
		"expiresIn":      "2 minutes",
	}, 200)
}

// POST /api/admin/unban: lift a ban (remove email from blocklist)

func adminUnbanHandler(w http.ResponseWriter, r *http.Request) {
	actorID, role, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requirePlatformRoleAtLeast(w, role, "superadmin") {
		return
	}
	// Restoring a banned (often abusive) account's access is security-relevant, so
	// it needs step-up like ban does.
	if !requireStepUp(w, r, actorID) {
		return
	}
	ctx := r.Context()
	var req struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" {
		errorResponse(w, "email is required", 400)
		return
	}
	tag, err := db.Pool.Exec(ctx, `DELETE FROM banned_emails WHERE email = $1`, email)
	if err != nil {
		errorResponse(w, "Server error", 500)
		return
	}
	if tag.RowsAffected() == 0 {
		errorResponse(w, "That email is not banned", 404)
		return
	}
	recordAdminAudit(ctx, actorID, actorEmail(ctx, actorID), "user.unban", "user", "", email, nil, getClientIP(r))
	logger.Warn("admin lifted ban", zap.String("actor", actorID), zap.String("email", email))
	jsonResponse(w, map[string]any{"success": true, "email": email}, 200)
}

// POST /api/admin/reset-login-attempts: clear a brute-force lockout
//
// Support tool (parity with Dub's "Reset Login Attempts"): a customer who
// tripped the failed-login lockout (10 attempts -> 15-minute block) can be
// unblocked immediately. Non-destructive, so support operators may run it
// without step-up. Clears the Redis counter the login handler maintains.

func adminResetLoginAttemptsHandler(w http.ResponseWriter, r *http.Request) {
	actorID, role, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	// Clearing a lockout lets password guessing resume, so it needs a fresh 2FA
	// step-up like the other account actions. Before this, any operator
	// session could call it repeatedly, even one hijacked without the TOTP.
	if !requireStepUp(w, r, actorID) {
		return
	}
	ctx := r.Context()
	var req struct {
		Email string `json:"email"`
		IP    string `json:"ip"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || !strings.Contains(email, "@") {
		errorResponse(w, "A valid email is required", 400)
		return
	}
	// Confirm the account exists so operators get clear feedback.
	var uid string
	var targetRole *string
	if err := db.Pool.QueryRow(ctx, `SELECT id::text, platform_role FROM users WHERE lower(email) = $1`, email).Scan(&uid, &targetRole); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "No account with that email", 404)
			return
		}
		errorResponse(w, "Server error", 500)
		return
	}
	// Support unlocks customers. Unlocking an operator account, whose password
	// guards the console, or a whole source IP, which is where spraying is
	// counted, is a superadmin decision.
	if targetRole != nil && strings.TrimSpace(*targetRole) != "" && role != "superadmin" {
		errorResponse(w, "Only a superadmin can unlock an operator account", http.StatusForbidden)
		return
	}
	if strings.TrimSpace(req.IP) != "" && role != "superadmin" {
		errorResponse(w, "Only a superadmin can clear an IP lockout", http.StatusForbidden)
		return
	}
	// Delegate to the auth package rather than building the Redis key here. The
	// lockout uses per-subject keys and an in-process fallback, and a key built
	// here could stop matching them: the tool would then report success while the
	// customer stayed locked out.
	clearedEmail := auth.ResetLoginFailuresForEmail(ctx, email)

	// Optionally also clear a source IP, since password spraying trips the IP
	// subject and a customer behind a shared NAT can be blocked by it.
	clearedIP := false
	if ip := strings.TrimSpace(req.IP); ip != "" {
		if net.ParseIP(ip) == nil {
			errorResponse(w, "ip must be a valid IP address", 400)
			return
		}
		clearedIP = auth.ResetLoginFailuresForIP(ctx, ip)
	}

	recordAdminAudit(ctx, actorID, actorEmail(ctx, actorID), "user.reset_login_attempts", "user", uid, email,
		map[string]any{"clearedEmailLockout": clearedEmail, "clearedIPLockout": clearedIP, "ip": req.IP}, getClientIP(r))
	logger.Info("admin reset login attempts", zap.String("actor", actorID), zap.String("email", email))
	jsonResponse(w, map[string]any{
		"success":   true,
		"email":     email,
		"wasLocked": clearedEmail || clearedIP,
	}, 200)
}

// POST /api/admin/domains/verify: re-run DNS verification for a domain

func adminDomainVerifyHandler(w http.ResponseWriter, r *http.Request) {
	actorID, role, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	// Verifying a domain decides whose links resolve under that hostname, so it is
	// a tenancy-level action that needs a role gate and step-up, not a read-only
	// support one.
	if !requirePlatformRoleAtLeast(w, role, "superadmin") {
		return
	}
	if !requireStepUp(w, r, actorID) {
		return
	}
	ctx := r.Context()
	var req struct {
		Domain string `json:"domain"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	domainName := strings.ToLower(strings.TrimSpace(req.Domain))
	if domainName == "" {
		errorResponse(w, "domain is required", 400)
		return
	}
	var domainID, verificationToken string
	err := db.Pool.QueryRow(ctx,
		`SELECT id::text, COALESCE(verification_token,'') FROM domains WHERE lower(domain) = $1 AND deleted_at IS NULL`,
		domainName).Scan(&domainID, &verificationToken)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Domain not found", 404)
		return
	}
	if err != nil {
		errorResponse(w, "Server error", 500)
		return
	}
	// Same DNS TXT check the user-facing verify uses.
	records := []string{}
	if txt, e := net.LookupTXT(domainName); e == nil {
		records = append(records, txt...)
	}
	if txt, e := net.LookupTXT("_trims-verify." + domainName); e == nil {
		records = append(records, txt...)
	}
	tokenFound := false
	expected := "trims-verify=" + verificationToken
	for _, rec := range records {
		t := strings.TrimSpace(rec)
		if t == verificationToken || t == expected {
			tokenFound = true
			break
		}
	}
	if !tokenFound {
		jsonResponse(w, map[string]any{"verified": false, "ssl_status": "pending"}, 200)
		return
	}

	// Same single-claim guard the user-facing verify path enforces: never let a
	// second workspace verify a hostname another workspace already holds. Fails
	// closed on a DB error.
	var claimedElsewhere int
	if cErr := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM domains WHERE lower(domain) = $1 AND verified = true AND deleted_at IS NULL AND id <> $2`,
		domainName, domainID).Scan(&claimedElsewhere); cErr != nil {
		logger.Error("admin domain verify: claim check failed", zap.String("domain", domainName), zap.Error(cErr))
		errorResponse(w, "Could not verify domain right now", 500)
		return
	}
	if claimedElsewhere > 0 {
		errorResponse(w, "This domain is already verified on another workspace.", 409)
		return
	}

	if _, err := db.Pool.Exec(ctx,
		`UPDATE domains SET verified = true, ssl_status = 'active', updated_at = NOW() WHERE id = $1`, domainID); err != nil {
		errorResponse(w, "Failed to mark verified", 500)
		return
	}
	// Drop the cached host->domain resolution so the change takes effect now
	// instead of at cache expiry. The user-facing verify path does this too.
	invalidateDomainCache(domainName)

	recordAdminAudit(ctx, actorID, actorEmail(ctx, actorID), "domain.verify", "domain", domainID, domainName, nil, getClientIP(r))
	jsonResponse(w, map[string]any{"verified": true, "ssl_status": "active"}, 200)
}

// GET /api/admin/user?id=: full user detail drill-down

func adminUserDetailHandler(w http.ResponseWriter, r *http.Request) {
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
	var email, name string
	var platformRole *string
	var emailVerified bool
	var createdAt time.Time
	err := db.Pool.QueryRow(ctx,
		`SELECT COALESCE(email,''), COALESCE(name,''), platform_role, email_verified, created_at
		 FROM users WHERE id = $1`, id).Scan(&email, &name, &platformRole, &emailVerified, &createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "User not found", 404)
		return
	}
	if err != nil {
		errorResponse(w, "Server error", 500)
		return
	}
	var banned bool
	if err := db.Pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM banned_emails WHERE email = lower($1))`, email).Scan(&banned); err != nil {
		logger.Error("admin user detail: ban check", zap.String("user", id), zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	// Workspaces the user belongs to, with their role.
	//
	// This joined workspace_members only, so a workspace the user owns but has no
	// member row for was invisible in the drill-down: the same owner-blind
	// pattern found elsewhere. An operator investigating abuse would not see the
	// workspace the user controls. Union ownership with membership.
	workspaces := []map[string]any{}
	wsRows, wsErr := db.Pool.Query(ctx,
		`SELECT w.id::text, COALESCE(w.name,''), COALESCE(w.slug,''), `+saas.EffectivePlanSQL("s")+`,
		        CASE WHEN w.owner_id = $1 THEN 'owner' ELSE COALESCE(wm.role,'') END AS role,
		        (w.owner_id = $1) AS is_owner
		 FROM workspaces w
		 LEFT JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id = $1
		 LEFT JOIN subscriptions s ON s.workspace_id = w.id
		 WHERE w.deleted_at IS NULL AND (w.owner_id = $1 OR wm.user_id IS NOT NULL)
		 ORDER BY is_owner DESC, w.created_at DESC`, id)
	if wsErr != nil {
		logger.Error("admin user detail: workspaces", zap.String("user", id), zap.Error(wsErr))
		errorResponse(w, "Server error", 500)
		return
	}
	for wsRows.Next() {
		var wid, wname, wslug, wplan, wrole string
		var isOwner bool
		if err := wsRows.Scan(&wid, &wname, &wslug, &wplan, &wrole, &isOwner); err != nil {
			wsRows.Close()
			logger.Error("admin user detail: scan workspace", zap.Error(err))
			errorResponse(w, "Server error", 500)
			return
		}
		workspaces = append(workspaces, map[string]any{
			"id": wid, "name": wname, "slug": wslug, "plan": wplan, "role": wrole, "isOwner": isOwner,
		})
	}
	wsRows.Close()

	// Recent links.
	recentLinks := []map[string]any{}
	linkRows, linkErr := db.Pool.Query(ctx,
		// The user-facing slug, not short_code. This is rendered as "/<code>" next to an
		// external-link icon, and short_code does not resolve once a link has a custom
		// alias, so an operator would be shown a dead path.
		`SELECT COALESCE(NULLIF(alias,''), short_code), COALESCE(original_url,''), click_count, created_at
		 FROM links WHERE user_id = $1 AND deleted_at IS NULL
		 ORDER BY created_at DESC LIMIT 10`, id)
	if linkErr != nil {
		logger.Error("admin user detail: recent links", zap.String("user", id), zap.Error(linkErr))
		errorResponse(w, "Server error", 500)
		return
	}
	for linkRows.Next() {
		var code, linkURL string
		var clicks int64
		var created time.Time
		if err := linkRows.Scan(&code, &linkURL, &clicks, &created); err != nil {
			linkRows.Close()
			logger.Error("admin user detail: scan link", zap.Error(err))
			errorResponse(w, "Server error", 500)
			return
		}
		recentLinks = append(recentLinks, map[string]any{
			"shortCode": code, "url": linkURL, "clicks": clicks, "createdAt": created,
		})
	}
	linkRows.Close()

	var linkCount int64
	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM links WHERE user_id = $1 AND deleted_at IS NULL`, id).Scan(&linkCount); err != nil {
		logger.Error("admin user detail: link count", zap.String("user", id), zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	jsonResponse(w, map[string]any{
		"id":            id,
		"email":         email,
		"name":          name,
		"platformRole":  platformRole,
		"emailVerified": emailVerified,
		"createdAt":     createdAt,
		"banned":        banned,
		"workspaces":    workspaces,
		"linkCount":     linkCount,
		"recentLinks":   recentLinks,
	}, 200)
}

// GET /api/admin/ipintel: IP reputation pipeline diagnostics
//
// Read-only operational visibility for the click-classification pipeline. The
// numbers that matter when judging whether the advertised VPN detection is
// working:
//
//	local_asn_db / local_anon_db  are the memory-mapped sources loaded?
//	warm_dropped                  reputation lookups shed under load. Non-zero is
//	                              not an error: it is the pipeline protecting
//	                              itself. It means coverage, not redirects,
//	                              degraded.
//	provider_circuit_open         the external fallback is parked after failures.
//	misses vs local_hits          how much traffic the local data can answer.
//
// Admin-only: the counters describe traffic volume and would leak
// platform-wide activity to a tenant.
func adminIPIntelHandler(w http.ResponseWriter, r *http.Request) {
	_, role, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requirePlatformRoleAtLeast(w, role, "support") {
		return
	}

	resp := map[string]any{
		"ipintel": ipintel.Default().Stats(),
	}
	if clickQueue != nil {
		resp["click_queue"] = clickQueue.Stats()
	}

	// Classification coverage as stored, which is the end-to-end check:
	// healthy local data with a broken write path still shows 0% here.
	if db.Pool != nil {
		ctx, cancel := db.WithTimeout(r.Context())
		defer cancel()
		var classified, unknown int64
		if err := db.Pool.QueryRow(ctx,
			`SELECT COUNT(*) FILTER (WHERE vpn_status <> 'unknown'),
			        COUNT(*) FILTER (WHERE vpn_status = 'unknown')
			   FROM analytics_events
			  WHERE created_at >= NOW() - INTERVAL '24 hours'`).Scan(&classified, &unknown); err == nil {
			coverage := float64(0)
			if total := classified + unknown; total > 0 {
				coverage = float64(classified) * 100 / float64(total)
			}
			resp["coverage_24h"] = map[string]any{
				"classified": classified,
				"unknown":    unknown,
				"percent":    math.Round(coverage*10) / 10,
			}
		}
		var dimRows int64
		if err := db.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM ip_intelligence`).Scan(&dimRows); err == nil {
			resp["ip_intelligence_rows"] = dimRows
		}
	}

	jsonResponse(w, resp, 200)
}
