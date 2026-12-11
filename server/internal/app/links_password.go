package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/security"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
)

func verifyPasswordHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	var req struct {
		Code         string `json:"code"`
		Password     string `json:"password"`
		CaptchaToken string `json:"captchaToken"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	req.Code = strings.TrimSpace(req.Code)
	req.CaptchaToken = strings.TrimSpace(req.CaptchaToken)
	if req.Code == "" || req.Password == "" {
		errorResponse(w, "Code and password are required", 400)
		return
	}
	// Accept the user-facing alias (what /password/<alias> carries) as well as the
	// legacy short_code.
	verdict := checkLinkPassword(r.Context(), r, resolvePasswordLinkCode(r.Context(), r, req.Code), req.Password, req.CaptchaToken)
	if !verdict.OK {
		errorResponse(w, verdict.Message, verdict.Status)
		return
	}
	dest := verdict.Destination
	// A flagged destination comes back as the /warning interstitial, which is a path on
	// this server. JSON clients cannot resolve that against their own host.
	if strings.HasPrefix(dest, "/") {
		dest = strings.TrimRight(cfg.BaseURL, "/") + dest
	}
	jsonResponse(w, map[string]any{"originalUrl": dest}, 200)
}

// linkPasswordVerdict is the outcome of a guarded link-password check.
type linkPasswordVerdict struct {
	// Destination is the validated redirect target; only set when OK is true.
	Destination string
	OK          bool
	// Status and Message describe the failure to surface to the caller.
	Status  int
	Message string
}

// linkPasswordFailureSQL records one failed attempt against a link and locks it
// once the attempt count reaches the limit (maxPasswordAttempts), not on the first
// mistake.
//
// Every placeholder is explicitly cast and every one is referenced. Postgres
// cannot infer a type for an unreferenced parameter, so the statement would fail
// with "could not determine data type of parameter" (SQLSTATE 42P18) and the
// lockout columns would never be written. TestLinkPasswordFailureSQLPlaceholders
// pins the count.
//
// Parameters: $1 short_code, $2 attempt limit, $3 lock-until instant, $4 subject
// hash, $5 captcha-required flag.
const linkPasswordFailureSQL = `
WITH next_state AS (
	SELECT CASE
		WHEN password_locked_until IS NOT NULL AND password_locked_until <= NOW() THEN 1
		ELSE password_attempts + 1
	END AS next_attempts
	FROM links
	WHERE short_code = $1 AND deleted_at IS NULL
)
UPDATE links
SET password_attempts = next_state.next_attempts,
	password_locked_until = CASE
		WHEN next_state.next_attempts >= $2::int
		THEN GREATEST(COALESCE(links.password_locked_until, NOW()), $3::timestamptz)
		ELSE links.password_locked_until
	END,
	password_attempt_subject_hash = $4::text,
	password_captcha_required = $5::boolean,
	updated_at = NOW()
FROM next_state
WHERE links.short_code = $1 AND links.deleted_at IS NULL`

// checkLinkPassword is the single brute-force-resistant password check for a
// password-protected link.
//
// Both entry points funnel through here: the JSON API (/api/verify-password)
// and the server-rendered form (POST /password/{code}). A separate check in
// either would let an attacker sidestep every control below by posting to the
// weaker one.
//
// Controls applied uniformly: per-device attempt state and lockout, CAPTCHA
// escalation, a fixed delay on failure, and validateRedirectURL on the
// destination before it is ever handed back to a caller. Link-wide attempt
// counters are recorded but never lock the link for everyone (see below).
//
// captchaToken may be empty for callers that cannot present one (the HTML
// form). Once CAPTCHA has been escalated for a device, such a caller fails
// closed rather than skipping the check.
func checkLinkPassword(ctx context.Context, r *http.Request, code, password, captchaToken string) linkPasswordVerdict {
	fail := func(status int, msg string) linkPasswordVerdict {
		return linkPasswordVerdict{Status: status, Message: msg}
	}

	subjectHash := subjectHashForRequest(r)
	var redirectURL string
	var expiresAt *time.Time
	var passwordHash *string
	var passwordAttempts int
	var passwordLockedUntil *time.Time
	var malwareScanEnabled bool
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	err := db.Pool.QueryRow(dbCtx,
		`SELECT COALESCE(destination_url, original_url) AS redirect_url, expires_at, password_hash, password_attempts, password_locked_until,
		        COALESCE(malware_scan_enabled, true)
		 FROM links
		 WHERE short_code = $1 AND deleted_at IS NULL`, code).
		Scan(&redirectURL, &expiresAt, &passwordHash, &passwordAttempts, &passwordLockedUntil, &malwareScanEnabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return fail(404, "Link not found")
	}
	if err != nil {
		logger.Error("verify link password", zap.Error(err))
		return fail(500, "Database error")
	}
	if expiresAt != nil && time.Now().After(*expiresAt) {
		return fail(410, "This link has expired")
	}
	if passwordHash == nil || *passwordHash == "" {
		return fail(400, "This link is not password protected")
	}
	attemptState, err := security.GetPasswordAttemptState(ctx, code, subjectHash)
	if err != nil {
		logger.Error("get password attempt state", zap.Error(err))
		return fail(500, "Failed to verify password")
	}
	if attemptState.LockedUntil != nil && time.Now().Before(*attemptState.LockedUntil) {
		return fail(http.StatusLocked, "Too many invalid password attempts from this device. Try again later.")
	}
	if attemptState.CaptchaRequired {
		ok, cerr := verifyCaptchaToken(ctx, captchaToken, getClientIP(r))
		if cerr != nil || !ok {
			return fail(http.StatusTooManyRequests, "CAPTCHA verification is required before retrying this password-protected link")
		}
	}
	// The link-wide password_locked_until is not enforced. It counts
	// failures from every visitor together, so five wrong guesses from anyone would
	// lock the link for everyone for passwordLockoutMins, and an attacker could keep
	// a link unusable by repeating that. Guessing is limited per visitor instead:
	// the per-device lockout and CAPTCHA escalation above, the authLimiter on both
	// routes, and the failure delay below. The column is still written for operators
	// to see; it just does not block.
	if err := verifyPasswordSecure(*passwordHash, password); err != nil {
		if errors.Is(err, errPasswordHasherBusy) {
			// Not a wrong guess: nothing is recorded against the visitor.
			return fail(http.StatusServiceUnavailable, "The server is busy. Please try again in a moment.")
		}
		if !isPasswordMismatch(err) {
			logger.Error("compare link password", zap.Error(err))
			return fail(500, "Failed to verify password")
		}
		failureState, stateErr := security.RecordPasswordFailure(ctx, code, subjectHash)
		if stateErr != nil {
			logger.Error("record password attempt state", zap.Error(stateErr))
			return fail(500, "Failed to verify password")
		}
		lockUntil := time.Now().UTC().Add(passwordLockoutMins * time.Minute)
		if failureState.LockedUntil != nil && failureState.LockedUntil.After(lockUntil) {
			lockUntil = *failureState.LockedUntil
		}
		updCtx, updCancel := db.WithTimeout(ctx)
		defer updCancel()
		_, updateErr := db.Pool.Exec(updCtx, linkPasswordFailureSQL,
			code, maxPasswordAttempts, lockUntil, subjectHash, failureState.CaptchaRequired)
		if updateErr != nil {
			logger.Error("record password verification failure", zap.String("code", code), zap.Error(updateErr))
			return fail(500, "Failed to verify password")
		}
		message := "Invalid password"
		if failureState.CaptchaRequired {
			message = "Invalid password. CAPTCHA is now required before retrying."
		}
		time.Sleep(failedPasswordDelay)
		return fail(401, message)
	}
	if err := security.ClearPasswordAttempts(ctx, code, subjectHash); err != nil {
		logger.Warn("clear per-subject password attempts", zap.String("code", code), zap.Error(err))
	}
	if passwordAttempts > 0 || passwordLockedUntil != nil {
		resetCtx, resetCancel := db.WithTimeout(ctx)
		defer resetCancel()
		if _, err := db.Pool.Exec(resetCtx,
			`UPDATE links SET password_attempts = 0, password_locked_until = NULL, password_attempt_subject_hash = NULL, password_captcha_required = FALSE, updated_at = NOW()
			 WHERE short_code = $1 AND deleted_at IS NULL`, code); err != nil {
			logger.Error("reset password verification counters", zap.String("code", code), zap.Error(err))
			return fail(500, "Failed to verify password")
		}
	}
	validatedURL, err := validateRedirectURL(redirectURL)
	if err != nil {
		logger.Error("invalid redirect URL after password verification", zap.String("code", code), zap.Error(err))
		return fail(400, "Invalid redirect URL")
	}
	// The per-click malicious-URL check every other branch gets. A protected link
	// returns from redirectHandler before that check, so its destination was only
	// ever scanned when the link was created. A flagged destination is answered with
	// the warning interstitial instead.
	if malwareScanEnabled {
		if sb, _ := security.CheckURLSafety(ctx, validatedURL); sb.IsMalicious {
			_ = security.FlagLinkMalicious(ctx, code, strings.Join(sb.ThreatTypes, ","))
			return linkPasswordVerdict{Destination: warningPageURL(code, validatedURL, sb.ThreatTypes), OK: true}
		}
	}
	enqueueAnalytics(code, r)
	return linkPasswordVerdict{Destination: validatedURL, OK: true}
}

// Password-protected link page handlers

// linkCodeFromPasswordPath extracts and validates the alias from /password/{code}.
// The value is reflected back into the rendered form, so it must be constrained
// to the alias charset before it is used anywhere.
func linkCodeFromPasswordPath(r *http.Request) (string, bool) {
	code := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/password/"))
	if code == "" || len(code) > maxAliasLength || !aliasRegex.MatchString(code) {
		return "", false
	}
	return code, true
}

func passwordPageHandler(w http.ResponseWriter, r *http.Request) {
	code, ok := linkCodeFromPasswordPath(r)
	if !ok {
		http.Error(w, "Link code required", http.StatusBadRequest)
		return
	}
	renderPasswordPageForDomain(w, code, stripHostPort(r.URL.Query().Get("__d")), http.StatusOK, "")
}

// passwordVerifyHandler serves and processes the server-rendered password gate.
//
// The POST path delegates to checkLinkPassword, the same guarded routine the
// JSON API uses, so lockout, CAPTCHA escalation, attempt counters and the
// failure delay all apply here too. It also redirects only to the destination
// that routine has already run through validateRedirectURL.
func passwordVerifyHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		passwordPageHandler(w, r)
		return
	}
	code, ok := linkCodeFromPasswordPath(r)
	if !ok {
		http.Error(w, "Link code required", http.StatusBadRequest)
		return
	}
	if !requireDB(w) {
		return
	}
	domainHint := stripHostPort(r.URL.Query().Get("__d"))
	password := r.FormValue("password")
	if password == "" {
		renderPasswordPageForDomain(w, code, domainHint, http.StatusOK, "")
		return
	}

	// The path segment is the user-facing alias (resolved in the host's domain
	// namespace); legacy /password/<shortCode> URLs still resolve.
	internalCode := resolvePasswordLinkCode(r.Context(), r, code)
	verdict := checkLinkPassword(r.Context(), r, internalCode, password, strings.TrimSpace(r.FormValue("captchaToken")))
	if !verdict.OK {
		// 404/410/400 are terminal conditions rather than bad-password attempts,
		// so they get a plain response instead of re-rendering the form.
		switch verdict.Status {
		case http.StatusGone:
			renderLinkExpiredPage(w)
		case http.StatusInternalServerError:
			renderLinkErrorPage(w)
		case http.StatusNotFound, http.StatusBadRequest:
			http.Error(w, verdict.Message, verdict.Status)
		default:
			renderPasswordPageForDomain(w, code, domainHint, verdict.Status, verdict.Message)
		}
		return
	}
	http.Redirect(w, r, verdict.Destination, http.StatusFound)
}
