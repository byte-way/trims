package app

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/security"
	"go.uber.org/zap"
)

// sessionsHandler lists active sessions for the user.
func sessionsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	// Mark the caller's own device as current. sessions.token_hash stores the
	// refresh-token family_id (the durable session identity), so we resolve the
	// current family from the refresh_token cookie.
	currentFamily := auth.CurrentSessionFamily(ctx, r)

	sessions, err := security.GetUserSessions(ctx, userID, currentFamily)
	if err != nil {
		logger.Error("get user sessions", zap.Error(err))
		errorResponse(w, "Failed to get sessions", 500)
		return
	}
	if sessions == nil {
		sessions = []security.SessionInfo{}
	}

	// Include 2FA status for the security settings page. The error is checked: on
	// a security page, reporting two_factor_enabled:false for an account that has
	// 2FA on would prompt the user to "re-enable" it.
	var totpEnabled bool
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	if err := db.Pool.QueryRow(dbCtx,
		`SELECT COALESCE(totp_enabled, false) FROM users WHERE id = $1`, userID).Scan(&totpEnabled); err != nil {
		logger.Error("security page: read 2FA status", zap.Error(err))
		errorResponse(w, "Failed to load security settings", 500)
		return
	}

	jsonResponse(w, map[string]any{
		"sessions":           sessions,
		"two_factor_enabled": totpEnabled,
	}, 200)
}

// changePasswordHandler allows authenticated users to change their password.
func changePasswordHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	var req struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
		ConfirmPassword string `json:"confirmPassword"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid request body", 400)
		return
	}
	if req.CurrentPassword == "" || req.NewPassword == "" {
		errorResponse(w, "Current and new passwords are required", 400)
		return
	}
	// Same rule as sign-up and reset (auth.ValidatePassword).
	if msg := auth.ValidatePassword(req.NewPassword); msg != "" {
		errorResponse(w, msg, 400)
		return
	}
	if req.NewPassword != req.ConfirmPassword {
		errorResponse(w, "Passwords do not match", 400)
		return
	}

	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	var storedHash string
	err := db.Pool.QueryRow(dbCtx, `SELECT COALESCE(password_hash, '') FROM users WHERE id = $1`, userID).Scan(&storedHash)
	if err != nil {
		logger.Error("change password: fetch hash", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	if storedHash == "" {
		// Google sign-in accounts have no password, and cannot add one.
		errorResponse(w, "This account signs in with Google, so it has no password to change.", 400)
		return
	}

	// Bounded per account: without it a stolen session could guess the
	// password here without limit, and the password outlives the session.
	if !auth.ReserveCredentialAttempt(ctx, userID, auth.AttemptPasswordChange) {
		errorResponse(w, auth.PasswordCheckLockedMessage, http.StatusTooManyRequests)
		return
	}
	if err := auth.ComparePasswordPublic(storedHash, req.CurrentPassword); err != nil {
		errorResponse(w, "Current password is incorrect", 401)
		return
	}
	auth.ClearCredentialAttempts(ctx, userID, auth.AttemptPasswordChange)

	newHash, err := auth.HashPasswordPublic(req.NewPassword)
	if err != nil {
		logger.Error("change password: hash", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	if _, err = db.Pool.Exec(dbCtx,
		`UPDATE users SET password_hash = $2, updated_at = NOW() WHERE id = $1`,
		userID, newHash); err != nil {
		logger.Error("change password: update", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	// Sign out every other device and keep this one. RevokeOtherSessionsCount
	// bumps token_version (killing every outstanding access token), revokes all
	// refresh families except the caller's, marks the other sessions rows revoked,
	// and re-issues the caller's access token, so the device the password was
	// changed on stays signed in.
	revoked, rerr := auth.RevokeOtherSessionsCount(ctx, w, r, userID)
	if rerr != nil {
		// Fail safe: if the selective revoke failed, sign out everywhere so a
		// suspected compromise is still cut off.
		logger.Warn("change password: revoke other sessions failed; revoking all", zap.Error(rerr))
		if err := auth.RevokeUserSessions(ctx, userID); err != nil {
			logger.Error("change password: revoke all sessions", zap.Error(err))
		}
		jsonResponse(w, map[string]any{
			"success":         true,
			"revoked":         0,
			"signed_out_self": true,
			"message":         "Password changed. You have been signed out of all devices; please sign in again.",
		}, 200)
		return
	}

	jsonResponse(w, map[string]any{
		"success":         true,
		"revoked":         revoked,
		"signed_out_self": false,
		"message":         "Password changed. You have been signed out of other devices; this device stays signed in.",
	}, 200)
}

// revokeSessionHandler revokes a specific session.
func revokeSessionHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	var req struct {
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid request body", 400)
		return
	}
	if req.SessionID == "" {
		errorResponse(w, "Session ID is required", 400)
		return
	}

	// Resolve the session's family_id (stored in token_hash) before revoking, so
	// we can also revoke its refresh tokens and log that device out.
	var famID string
	_ = db.Pool.QueryRow(ctx, `SELECT token_hash FROM sessions WHERE id = $1 AND user_id = $2`, req.SessionID, userID).Scan(&famID)

	if err := security.RevokeSession(ctx, userID, req.SessionID); err != nil {
		if errors.Is(err, security.ErrSessionNotFound) {
			errorResponse(w, "Session not found", 404)
			return
		}
		logger.Error("revoke session", zap.Error(err))
		errorResponse(w, "Failed to revoke session", 500)
		return
	}

	// Revoke the refresh-token family so the device is signed out, not just hidden.
	if famID != "" {
		auth.RevokeFamily(ctx, userID, famID)
	}

	jsonResponse(w, map[string]any{"success": true}, 200)
}

// revokeOtherSessionsHandler signs the user out of every device except the
// caller's current one.
//
//	POST /api/auth/sessions/revoke-others          → {"success":true,"revoked":n}
//	POST /api/security/sessions/revoke-all (legacy) → same handler
//
// Both routes use auth.RevokeOtherSessionsCount, which keys on the refresh
// family: sessions.token_hash stores the refresh-token family id, not a hash of
// the auth_token cookie.
func revokeOtherSessionsHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	count, err := auth.RevokeOtherSessionsCount(ctx, w, r, userID)
	if err != nil {
		logger.Error("revoke other sessions", zap.Error(err))
		errorResponse(w, "Failed to sign out other devices", 500)
		return
	}

	jsonResponse(w, map[string]any{"success": true, "revoked": count}, 200)
}

// revokeAllSessionsHandler is the legacy route name; it revokes all sessions
// except the current one via the same logic as revoke-others.
func revokeAllSessionsHandler(w http.ResponseWriter, r *http.Request) {
	revokeOtherSessionsHandler(w, r)
}

// securityAlertsHandler returns security alerts for the user.
func securityAlertsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	alerts, err := security.GetSecurityAlerts(ctx, userID, 50)
	if err != nil {
		logger.Error("get security alerts", zap.Error(err))
		errorResponse(w, "Failed to get security alerts", 500)
		return
	}
	if alerts == nil {
		alerts = []map[string]any{}
	}

	jsonResponse(w, map[string]any{"alerts": alerts}, 200)
}
