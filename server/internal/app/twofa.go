package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/security"
	"go.uber.org/zap"
)

// totpSetupHandler generates a TOTP secret and returns the QR code URI.
func totpSetupHandler(w http.ResponseWriter, r *http.Request) {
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

	// Check if 2FA is already enabled
	_, enabled, err := security.GetTOTPSecret(ctx, userID)
	if err != nil {
		logger.Error("get TOTP secret", zap.Error(err))
		errorResponse(w, "Failed to check 2FA status", 500)
		return
	}
	if enabled {
		errorResponse(w, "Two-factor authentication is already enabled", 400)
		return
	}

	// Get user email
	var email string
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	_ = db.Pool.QueryRow(dbCtx, `SELECT email FROM users WHERE id = $1`, userID).Scan(&email)

	issuer := getEnv("TOTP_ISSUER", "Trims")
	setup, err := security.GenerateTOTPSetup(email, issuer)
	if err != nil {
		logger.Error("generate TOTP setup", zap.Error(err))
		errorResponse(w, "Failed to generate 2FA setup", 500)
		return
	}

	// Remember the codes this server generated, so enabling stores these and not
	// whatever the client sends back.
	if cache.Client != nil {
		if b, err := json.Marshal(setup.RecoveryCodes); err == nil {
			_ = cache.Client.Set(ctx, totpSetupKey(userID, setup.Secret), string(b), 30*time.Minute).Err()
		}
	}

	jsonResponse(w, map[string]any{
		"secret":         setup.Secret,
		"qr_code_uri":    setup.QRCodeURI,
		"recovery_codes": setup.RecoveryCodes,
	}, 200)
}

func totpSetupKey(userID, secret string) string {
	sum := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(secret))))
	return "totpsetup:" + userID + ":" + hex.EncodeToString(sum[:8])
}

const totpAlreadyEnabledMessage = "Two-factor authentication is already enabled. To switch authenticator apps, turn it off first with a current code."

// totpEnableHandler verifies a TOTP code and enables 2FA.
func totpEnableHandler(w http.ResponseWriter, r *http.Request) {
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
		Secret        string   `json:"secret"`
		Code          string   `json:"code"`
		RecoveryCodes []string `json:"recovery_codes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid request body", 400)
		return
	}

	if strings.TrimSpace(req.Secret) == "" || strings.TrimSpace(req.Code) == "" {
		errorResponse(w, "Secret and verification code are required", 400)
		return
	}

	// Enabling must never replace a live authenticator. The code checked below
	// proves possession of the new secret only, so on an account that already
	// had 2FA this let a stolen session swap in its own authenticator and new
	// recovery codes without ever knowing a current code: locking the owner
	// out and, for an operator, passing every later step-up. Switching apps goes
	// through Disable, which asks for a current code. EnableTOTP repeats this
	// check atomically for two racing requests.
	if _, enabled, err := security.GetTOTPSecret(ctx, userID); err != nil {
		logger.Error("get TOTP secret", zap.Error(err))
		errorResponse(w, "Failed to check 2FA status", 500)
		return
	} else if enabled {
		errorResponse(w, totpAlreadyEnabledMessage, 400)
		return
	}

	// Verify the code
	if !security.VerifyTOTP(req.Secret, req.Code) {
		errorResponse(w, "Invalid verification code", 400)
		return
	}

	// Encrypt the secret for storage
	encryptedSecret, err := encryptSecret(req.Secret)
	if err != nil {
		logger.Error("encrypt TOTP secret", zap.Error(err))
		errorResponse(w, "Failed to encrypt secret", 500)
		return
	}

	// Recovery codes must be the ones this server generated at setup. If the
	// client could supply the list, a caller could store ["a"] and make the
	// account's recovery path trivially guessable.
	var codes []string
	if cache.Client != nil {
		if raw, err := cache.Client.Get(ctx, totpSetupKey(userID, req.Secret)).Result(); err == nil {
			_ = json.Unmarshal([]byte(raw), &codes)
		}
	}
	if len(codes) == 0 {
		// Setup cache unavailable (Redis restart): accept the client's list only if
		// it is indistinguishable from a generated set.
		if !security.ValidRecoveryCodeSet(req.RecoveryCodes) {
			errorResponse(w, "This 2FA setup has expired. Start setup again.", 400)
			return
		}
		codes = req.RecoveryCodes
	}

	// Enable TOTP with recovery codes
	if err := security.EnableTOTP(ctx, userID, encryptedSecret, codes); err != nil {
		if errors.Is(err, security.ErrTOTPAlreadyEnabled) {
			errorResponse(w, totpAlreadyEnabledMessage, 400)
			return
		}
		logger.Error("enable TOTP", zap.Error(err))
		errorResponse(w, "Failed to enable 2FA", 500)
		return
	}
	if cache.Client != nil {
		cache.Client.Del(ctx, totpSetupKey(userID, req.Secret))
	}

	// Sessions opened before 2FA existed never proved a second factor. Sign them
	// out (this browser stays signed in), so "2FA is on" really means every live
	// session passed it, which is what the operator console's check assumes.
	if err := auth.RevokeOtherSessions(ctx, w, r, userID); err != nil {
		logger.Warn("revoke other sessions after enabling 2FA", zap.String("user", userID), zap.Error(err))
	}
	if isPlatformOperator(ctx, userID) {
		sendAdminAlert(ctx, "Operator 2FA enabled", "An operator enabled two-factor authentication",
			"<p>User <code>"+htmlEscapeStr(userID)+"</code> enabled 2FA from "+htmlEscapeStr(getClientIP(r))+". If this was not expected, revoke their sessions and role now.</p>")
	}

	jsonResponse(w, map[string]any{"success": true, "message": "Two-factor authentication enabled"}, 200)
}

// totpVerifyHandler verifies a TOTP code during login.
func totpVerifyHandler(w http.ResponseWriter, r *http.Request) {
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
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid request body", 400)
		return
	}

	encryptedSecret, enabled, err := security.GetTOTPSecret(ctx, userID)
	if err != nil || !enabled || encryptedSecret == "" {
		errorResponse(w, "2FA is not enabled", 400)
		return
	}

	secret, err := decryptSecret(encryptedSecret)
	if err != nil {
		logger.Error("decrypt TOTP secret", zap.Error(err))
		errorResponse(w, "Failed to verify code", 500)
		return
	}

	if !reserveSettingsCodeAttempt(w, r, userID) {
		return
	}
	if !security.VerifyTOTP(secret, req.Code) {
		// Try recovery code
		valid, recErr := security.VerifyRecoveryCode(ctx, userID, req.Code)
		if recErr != nil || !valid {
			errorResponse(w, "Invalid verification code", 401)
			return
		}
	}
	auth.ClearCredentialAttempts(ctx, userID, auth.AttemptSettings2FA)

	jsonResponse(w, map[string]any{"success": true, "verified": true}, 200)
}

// reserveSettingsCodeAttempt spends one of the account's signed-in 2FA attempts
// before a code is checked, and answers 429 once they are used up.
// Without it a stolen session could guess codes until 2FA turned off.
func reserveSettingsCodeAttempt(w http.ResponseWriter, r *http.Request, userID string) bool {
	if auth.ReserveCredentialAttempt(r.Context(), userID, auth.AttemptSettings2FA) {
		return true
	}
	errorResponse(w, auth.SecondFactorLockedMessage, http.StatusTooManyRequests)
	return false
}

// totpVerifyLoginHandler verifies a TOTP code during the login flow.
// Unlike totpVerifyHandler, this does not require auth: it authenticates the
// caller from the signed temp_token minted by the password/OAuth login step and
// then issues session tokens.
func totpVerifyLoginHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()

	var req struct {
		TempToken string `json:"temp_token"`
		Code      string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid request body", 400)
		return
	}
	req.Code = strings.TrimSpace(req.Code)

	// The challenge now arrives in an HttpOnly cookie, with the request body kept
	// only as a fallback for a cached client that still posts it. The binding
	// secret comes from a second cookie and is mandatory either way, which is
	// what stops a copied /verify-2fa URL from working on another device.
	tempToken, bindSecret := auth.TwoFactorChallengeFromRequest(r, req.TempToken)
	if tempToken == "" || req.Code == "" {
		errorResponse(w, "Verification session and code are required", 400)
		return
	}

	// Validate the signed challenge. Authenticated by HMAC and bounded by its own
	// expiry, so it does not require Redis; when Redis is available the nonce is
	// also burned so it is single-use.
	//
	// Validate, do not spend: the challenge is burned only once a code has verified,
	// further down. Burning it before the TOTP check would let one mistyped digit
	// end the sign-in, with errors that point at the wrong cause.
	userID, err := auth.ValidateTwoFactorChallenge(ctx, tempToken, bindSecret)
	if err != nil {
		// Cleared on failure too: a challenge that has been rejected should not sit
		// in the browser waiting to be retried against a guessed code.
		auth.ClearTwoFactorChallengeCookies(w)
		errorResponse(w, "Invalid or expired verification session", 401)
		return
	}

	// Brute force is bounded by counting attempts against this challenge rather than
	// by allowing only one. Five tries inside the five-minute window tolerates a
	// typo while leaving an attacker no useful odds against a 6-digit code.
	if auth.RegisterTwoFactorAttempt(ctx, tempToken) {
		auth.ClearTwoFactorChallengeCookies(w)
		errorResponse(w, "Too many incorrect codes. Please sign in again.", 429)
		return
	}
	// And per account: a fresh password login hands out a fresh
	// challenge, so the per-challenge cap alone did not bound guessing.
	if !auth.ReserveCredentialAttempt(ctx, userID, auth.AttemptSignIn2FA) {
		auth.ClearTwoFactorChallengeCookies(w)
		errorResponse(w, auth.SecondFactorLockedMessage, 429)
		return
	}

	// Get TOTP secret
	encryptedSecret, enabled, err := security.GetTOTPSecret(ctx, userID)
	if err != nil || !enabled || encryptedSecret == "" {
		errorResponse(w, "2FA is not enabled", 400)
		return
	}

	secret, err := decryptSecret(encryptedSecret)
	if err != nil {
		logger.Error("decrypt TOTP secret for login", zap.Error(err))
		errorResponse(w, "Failed to verify code", 500)
		return
	}

	if !security.VerifyTOTP(secret, req.Code) {
		// Try recovery code
		valid, recErr := security.VerifyRecoveryCode(ctx, userID, req.Code)
		if recErr != nil || !valid {
			errorResponse(w, "Invalid verification code", 401)
			return
		}
	}

	// Burn the nonce here, now that a code has verified, and drop the cookies so
	// nothing about this challenge outlives it. The challenge stays single-use for a
	// successful verification, so a captured token cannot be replayed to mint a
	// second session, while a failed attempt does not spend it.
	auth.BurnTwoFactorChallenge(ctx, tempToken)
	auth.ClearTwoFactorChallengeCookies(w)
	auth.ClearCredentialAttempts(ctx, userID, auth.AttemptSignIn2FA)

	// Fetch user profile for token
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var email, name, avatarURL string
	if err := db.Pool.QueryRow(dbCtx, `SELECT email, COALESCE(name,''), COALESCE(avatar_url,'') FROM users WHERE id = $1`, userID).Scan(&email, &name, &avatarURL); err != nil {
		logger.Error("fetch user for 2FA login", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	// Issue session tokens. One call, so the access token carries the new
	// session's id and dies with it on logout or device revocation;
	// minted separately it had no id and lived on for up to 15 minutes.
	profile := auth.GoogleUser{Email: email, Name: name, Picture: avatarURL}
	if err := auth.IssueSessionPublic(r.Context(), w, r, userID, profile); err != nil {
		logger.Error("issue session after 2FA", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	jsonResponse(w, map[string]any{
		"user": map[string]any{
			"id":         userID,
			"email":      email,
			"name":       name,
			"avatar_url": avatarURL,
		},
	}, 200)
}

// totpDisableHandler disables 2FA for the user.
func totpDisableHandler(w http.ResponseWriter, r *http.Request) {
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
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid request body", 400)
		return
	}

	// Verify the code before disabling
	encryptedSecret, enabled, err := security.GetTOTPSecret(ctx, userID)
	if err != nil || !enabled {
		errorResponse(w, "2FA is not enabled", 400)
		return
	}

	secret, err := decryptSecret(encryptedSecret)
	if err != nil {
		logger.Error("decrypt TOTP secret", zap.Error(err))
		errorResponse(w, "Failed to verify code", 500)
		return
	}

	if !reserveSettingsCodeAttempt(w, r, userID) {
		return
	}
	if !security.VerifyTOTP(secret, req.Code) {
		valid, _ := security.VerifyRecoveryCode(ctx, userID, req.Code)
		if !valid {
			errorResponse(w, "Invalid verification code", 401)
			return
		}
	}
	auth.ClearCredentialAttempts(ctx, userID, auth.AttemptSettings2FA)

	if err := security.DisableTOTP(ctx, userID); err != nil {
		logger.Error("disable TOTP", zap.Error(err))
		errorResponse(w, "Failed to disable 2FA", 500)
		return
	}

	jsonResponse(w, map[string]any{"success": true, "message": "Two-factor authentication disabled"}, 200)
}

// totpRecoveryCodesHandler returns the count of remaining recovery codes.
func totpRecoveryCodesHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	if r.Method == http.MethodPost {
		var req struct {
			Code string `json:"code"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid request body", 400)
			return
		}
		encryptedSecret, enabled, err := security.GetTOTPSecret(ctx, userID)
		if err != nil || !enabled {
			errorResponse(w, "2FA is not enabled", 400)
			return
		}
		secret, err := decryptSecret(encryptedSecret)
		if err != nil {
			logger.Error("decrypt TOTP secret", zap.Error(err))
			errorResponse(w, "Failed to verify code", 500)
			return
		}
		// Authenticator code only: a recovery code proves possession of the
		// old set, which is the thing being replaced.
		if !reserveSettingsCodeAttempt(w, r, userID) {
			return
		}
		if !security.VerifyTOTP(secret, req.Code) {
			errorResponse(w, "Invalid verification code", 401)
			return
		}
		auth.ClearCredentialAttempts(ctx, userID, auth.AttemptSettings2FA)
		codes, err := security.RegenerateRecoveryCodes(ctx, userID)
		if errors.Is(err, security.ErrTOTPNotEnabled) {
			errorResponse(w, "2FA is not enabled", 400)
			return
		}
		if err != nil {
			logger.Error("regenerate recovery codes", zap.Error(err))
			errorResponse(w, "Failed to regenerate recovery codes", 500)
			return
		}
		jsonResponse(w, map[string]any{"recovery_codes": codes, "remaining": len(codes), "total": len(codes)}, 200)
		return
	}

	count, err := security.RemainingRecoveryCodes(ctx, userID)
	if err != nil {
		logger.Error("get recovery codes count", zap.Error(err))
		errorResponse(w, "Failed to get recovery codes", 500)
		return
	}

	_, enabled, _ := security.GetTOTPSecret(ctx, userID)

	jsonResponse(w, map[string]any{
		"remaining": count,
		"total":     10,
		"enabled":   enabled,
	}, 200)
}

// twoFARecoveryRequestHandler starts the "lost my authenticator" flow: given
// an email, if there is a user with 2FA enabled we mint a one-time token,
// store its SHA-256 hash (30-minute expiry), and email the disable link. To
// prevent enumeration we always respond 200 regardless of whether the account
// exists or has 2FA on, matching the forgot-password endpoint's behaviour.
// POST /api/auth/2fa/recover-request  body: { "email": "..." }
func twoFARecoveryRequestHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	var req struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" {
		errorResponse(w, "Email is required", 400)
		return
	}

	// Uniform 200 response so callers can't distinguish "unknown email" from
	// "known email, no 2FA" from "sent". The heavy lifting runs in the
	// background: the request returns immediately.
	respond := func() {
		jsonResponse(w, map[string]any{"message": "If that account has 2FA enabled, a disable link was sent."}, 200)
	}

	// Per-email cap, shared with password reset and magic link (see
	// internal/auth/emailratelimit.go). It applies without Redis too, and an
	// over-limit request gets an error rather than a success shape, so nobody is
	// told a recovery email is on its way when none was sent.
	if ok, retryAfter := auth.AllowEmailAction(r.Context(), auth.Limit2FARecovery, email); !ok {
		auth.WriteEmailRateLimited(w, retryAfter)
		return
	}

	go func() {
		ctx, cancel := db.WithTimeout(context.Background())
		defer cancel()
		var userID string
		var totpEnabled bool
		if err := db.Pool.QueryRow(ctx,
			`SELECT id, totp_enabled FROM users WHERE LOWER(email) = $1`, email,
		).Scan(&userID, &totpEnabled); err != nil || !totpEnabled {
			return
		}
		// No email recovery link for operators (see twoFARecoveryConfirmHandler).
		// The response stays uniform so this does not reveal who is an operator.
		if isPlatformOperator(ctx, userID) {
			sendAdminAlert(ctx, "Operator 2FA recovery requested", "A 2FA recovery link was requested for an operator account",
				"<p>Operator <code>"+htmlEscapeStr(userID)+"</code>. No link was sent.</p>")
			return
		}
		token, err := randomOpaqueToken(32)
		if err != nil {
			logger.Error("[AUTH] 2fa recover token gen failed", zap.Error(err))
			return
		}
		if _, err := db.Pool.Exec(ctx,
			`INSERT INTO totp_recovery_tokens (user_id, token_hash, expires_at) VALUES ($1, $2, NOW() + INTERVAL '30 minutes')`,
			userID, tokenHashValue(token),
		); err != nil {
			logger.Error("[AUTH] 2fa recover token store failed", zap.Error(err))
			return
		}
		frontendURL := strings.TrimRight(strings.TrimSpace(os.Getenv("FRONTEND_URL")), "/")
		if frontendURL == "" {
			frontendURL = cfg.BaseURL
		}
		disableURL := frontendURL + "/2fa-recover/" + token
		if auth.EmailSender != nil {
			if err := auth.EmailSender.Send2FADisable(ctx, email, disableURL); err != nil {
				logger.Warn("[AUTH] 2fa recover email failed", zap.Error(err), zap.String("to", email))
			}
		}
	}()
	respond()
}

// twoFARecoveryConfirmHandler consumes the one-time token from the recovery
// email and disables TOTP on the associated account. Single-use: the token is
// marked used before any state change to prevent replay races.
// POST /api/auth/2fa/recover-confirm  body: { "token": "..." }
func twoFARecoveryConfirmHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Token) == "" {
		errorResponse(w, "Token is required", 400)
		return
	}

	ctx := r.Context()
	// Consume the token atomically: only rows that are unused and unexpired
	// are marked used, and RETURNING gives us the user_id in the same shot.
	// A replayed link finds no row and gets a clean 400.
	var userID string
	err := db.Pool.QueryRow(ctx,
		`UPDATE totp_recovery_tokens
		    SET used_at = NOW()
		  WHERE token_hash = $1 AND used_at IS NULL AND expires_at > NOW()
		  RETURNING user_id::text`,
		tokenHashValue(strings.TrimSpace(req.Token)),
	).Scan(&userID)
	if err != nil {
		errorResponse(w, "This recovery link is invalid or has expired.", 400)
		return
	}

	// Operators never lose 2FA by email. Their 2FA is what guards the operator
	// console, so "control of the mailbox" must not be enough to strip it and
	// enrol an attacker's authenticator. Recovery for operators is a manual,
	// out-of-band procedure.
	if isPlatformOperator(ctx, userID) {
		logger.Warn("[AUTH] 2fa email recovery refused for operator", zap.String("user", userID), zap.String("ip", getClientIP(r)))
		sendAdminAlert(ctx, "Operator 2FA recovery attempt", "Someone used a 2FA recovery link for an operator account",
			"<p>Operator <code>"+htmlEscapeStr(userID)+"</code>, from "+htmlEscapeStr(getClientIP(r))+". The request was refused. If the operator did not do this, their mailbox may be compromised.</p>")
		errorResponse(w, "Two-factor authentication can't be removed by email on this account. Contact the security team.", http.StatusForbidden)
		return
	}

	if err := security.DisableTOTP(ctx, userID); err != nil {
		logger.Error("[AUTH] 2fa recover disable failed", zap.Error(err))
		errorResponse(w, "Failed to disable 2FA", 500)
		return
	}
	// Sign out everywhere, access tokens included. Revoking only refresh tokens
	// left existing access tokens working for up to 15 minutes.
	if err := auth.RevokeUserSessions(ctx, userID); err != nil {
		logger.Warn("[AUTH] revoke sessions after 2fa recovery", zap.Error(err))
	}
	jsonResponse(w, map[string]any{"success": true}, 200)
}
