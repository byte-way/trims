package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/oauth2"

	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/clientip"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/email"
	"github.com/byte-way/trims/server/internal/geo"
	"github.com/byte-way/trims/server/internal/platformflags"
	"github.com/byte-way/trims/server/internal/ua"
)

var claimSecretKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{3,50}$`)

// isSecure returns true when the app is served over HTTPS.
func isSecure() bool {
	return strings.HasPrefix(os.Getenv("BASE_URL"), "https://")
}

// cookieDomain returns the configured cookie domain.
// If empty, cookies are host-only (recommended for most self-hosted deployments).
func cookieDomain() string {
	d := strings.TrimSpace(os.Getenv("COOKIE_DOMAIN"))
	return d
}

func secureCookie(name, value string, maxAge int, sameSite http.SameSite, httpOnly bool) *http.Cookie {
	c := &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: httpOnly,
		Secure:   isSecure(),
		SameSite: sameSite,
	}
	if os.Getenv("APP_ENV") == "production" {
		if sameSite == http.SameSiteDefaultMode {
			c.SameSite = http.SameSiteLaxMode
		}
		c.Secure = true
		if cd := cookieDomain(); cd != "" {
			c.Domain = cd
		}
	}
	return c
}

func oauthCookie(name, value string, maxAge int) *http.Cookie {
	secure := isSecure()
	sameSite := http.SameSiteNoneMode
	// SameSite=None requires Secure=true; fall back to Lax on plain http (local dev)
	if !secure {
		sameSite = http.SameSiteLaxMode
	}
	c := &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: sameSite,
	}
	if os.Getenv("APP_ENV") == "production" {
		c.SameSite = http.SameSiteNoneMode
		c.Secure = true // SameSite=None requires Secure=true
		if cd := cookieDomain(); cd != "" {
			c.Domain = cd
		}
	}
	return c
}

func authTokenCookie(value string, maxAge int) *http.Cookie {
	return secureCookie("auth_token", value, maxAge, http.SameSiteLaxMode, true)
}

func refreshTokenCookie(value string, maxAge int) *http.Cookie {
	return secureCookie("refresh_token", value, maxAge, http.SameSiteStrictMode, true)
}

func setNoStoreHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, proxy-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
}

func authErrorCode(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "bad_request"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusMethodNotAllowed:
		return "method_not_allowed"
	case http.StatusTooManyRequests:
		return "rate_limit_exceeded"
	default:
		if status >= 500 {
			return "internal_error"
		}
		return "request_failed"
	}
}

func authErrorResolution(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "Check the request fields and retry."
	case http.StatusUnauthorized:
		return "Sign in again or send a valid Authorization bearer token."
	case http.StatusForbidden:
		return "Use credentials with permission for this operation."
	case http.StatusNotFound:
		return "Check the resource identifier and endpoint path, then retry."
	case http.StatusMethodNotAllowed:
		return "Use an HTTP method supported by this endpoint."
	case http.StatusTooManyRequests:
		return "Wait for the Retry-After interval before retrying."
	default:
		return "Retry later; contact support@trims.app if the problem persists."
	}
}

func errorResponse(w http.ResponseWriter, message string, status int) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		// `error` remains for compatibility with existing clients.
		"error":      message,
		"code":       authErrorCode(status),
		"status":     status,
		"message":    message,
		"resolution": authErrorResolution(status),
	})
}

func expireAuthTokenCookies(w http.ResponseWriter) {
	// Use authTokenCookie with empty value and negative MaxAge for consistency
	c := authTokenCookie("", -1)
	c.Expires = time.Unix(0, 0)
	http.SetCookie(w, c)
	rf := refreshTokenCookie("", -1)
	rf.Expires = time.Unix(0, 0)
	http.SetCookie(w, rf)

	// Also send domain-scoped variant if cookie domain is configured
	if cd := cookieDomain(); cd != "" {
		c2 := authTokenCookie("", -1)
		c2.Domain = cd
		c2.Expires = time.Unix(0, 0)
		http.SetCookie(w, c2)
		rf2 := refreshTokenCookie("", -1)
		rf2.Domain = cd
		rf2.Expires = time.Unix(0, 0)
		http.SetCookie(w, rf2)
	}
}

func configuredRedirectAllowlist() map[string]struct{} {
	out := map[string]struct{}{}
	for _, key := range []string{"FRONTEND_URL", "BASE_URL"} {
		v := strings.TrimRight(strings.TrimSpace(os.Getenv(key)), "/")
		if v != "" {
			out[v] = struct{}{}
		}
	}
	for _, raw := range strings.Split(os.Getenv("AUTH_REDIRECT_WHITELIST"), ",") {
		v := strings.TrimRight(strings.TrimSpace(raw), "/")
		if v != "" {
			out[v] = struct{}{}
		}
	}
	return out
}

func canonicalRedirect(target string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(target))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", false
	}
	if parsed.Scheme != "https" && !(os.Getenv("APP_ENV") != "production" && parsed.Scheme == "http") {
		return "", false
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return strings.TrimRight(parsed.String(), "/"), true
}

func isAllowedRedirect(target string) bool {
	canonical, ok := canonicalRedirect(target)
	if !ok {
		return false
	}
	_, exists := configuredRedirectAllowlist()[canonical]
	return exists
}

type GoogleUser struct {
	ID      string `json:"id"`
	Email   string `json:"email"`
	Name    string `json:"name"`
	Picture string `json:"picture"`
	// VerifiedEmail is Google's assertion that it has verified ownership of the
	// email. Only when this is true do we link the Google identity to an
	// existing account with the same email (pointer so a missing field, which
	// Google's primary email always is: isn't treated as an explicit false).
	VerifiedEmail *bool `json:"verified_email"`
}

const (
	accessTokenTTL  = 15 * time.Minute
	refreshTokenTTL = 30 * 24 * time.Hour
)

// EmailSender is the package-level email sender, initialised from main.
// Nil when BREVO_API_KEY is not set (email delivery disabled).
var EmailSender *email.Sender

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func randomID() string {
	v, err := randomToken(24)
	if err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return v
}

func tokenHash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// DevTokenLoggingAllowed reports whether a sign-in secret (reset token, magic
// link, verification or deletion code) may be written to the log because no
// email sender is configured. Only when APP_ENV is explicitly "development":
// those tokens log the holder straight into an account, so a production
// deployment with a broken mail setup must not put them in its logs.
func DevTokenLoggingAllowed() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("APP_ENV")), "development")
}

// recoverGoroutine is deferred at the top of every detached background
// goroutine. A panic in such a goroutine is not caught by net/http's
// per-request recovery, so without this a nil deref or downstream panic would
// crash the whole process.
func recoverGoroutine(op string) {
	if rec := recover(); rec != nil {
		zap.L().Error("[AUTH] background goroutine panicked", zap.String("op", op), zap.Any("recover", rec))
	}
}

func hashClientSignal(v string) string {
	seed := strings.TrimSpace(os.Getenv("IP_SALT"))
	if seed == "" {
		// Generate a process-lifetime random salt so fingerprints
		// are at least unpredictable within a single process.
		seed = processIPSalt
	}
	sum := sha256.Sum256([]byte(seed + ":" + v))
	return hex.EncodeToString(sum[:])
}

// processIPSalt is a random fallback used when IP_SALT env var is unset.
var processIPSalt = func() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "trims-fallback-salt-insecure"
	}
	return base64.RawURLEncoding.EncodeToString(b)
}()

// oauthBindingKey derives a dedicated key for OAuth state binding from
// JWT_SECRET via HMAC with a fixed label, so session signing and OAuth state
// binding never share key material. The label also keeps this key independent
// from the 2FA-challenge key derived the same way.
func oauthBindingKey() []byte {
	mac := hmac.New(sha256.New, JWTSecret())
	mac.Write([]byte("oauth-state-binding-v1"))
	return mac.Sum(nil)
}

// oauthBindingHash is the older binding, which mixed in the User-Agent. It is
// still accepted on the callback so a sign-in started before this release can
// finish, but new sign-ins use oauthStateBindingHash.
func oauthBindingHash(r *http.Request, nonce string) string {
	mac := hmac.New(sha256.New, oauthBindingKey())
	mac.Write([]byte(strings.TrimSpace(r.UserAgent()) + "|" + nonce))
	return hex.EncodeToString(mac.Sum(nil))
}

// oauthStateBindingHash binds the Google sign-in nonce to this server.
//
// It does not mix in the User-Agent. A browser can send a different User-Agent
// on the callback than on the start (Chrome's per-site "Desktop site" setting
// does this, because the callback arrives as part of a navigation that began on
// accounts.google.com), and every Google sign-in in such a browser would fail
// with "sign-in session expired". The nonce cookie already ties the flow to the
// browser that started it.
func oauthStateBindingHash(nonce string) string {
	mac := hmac.New(sha256.New, oauthBindingKey())
	mac.Write([]byte("v2|" + nonce))
	return hex.EncodeToString(mac.Sum(nil))
}

// oauthCookieValues returns every value the browser sent for name. A browser
// can hold two cookies with the same name (one for api.trims.app and one for
// .trims.app, left by a deploy with a different COOKIE_DOMAIN) and r.Cookie
// returns only the first, which can be the stale one.
func oauthCookieValues(r *http.Request, name string) []string {
	var out []string
	for _, c := range r.Cookies() {
		if c.Name == name && c.Value != "" {
			out = append(out, c.Value)
		}
	}
	return out
}

// anyValueEquals compares want against every value in constant time.
func anyValueEquals(values []string, want string) bool {
	if want == "" {
		return false
	}
	match := false
	for _, v := range values {
		if subtle.ConstantTimeCompare([]byte(v), []byte(want)) == 1 {
			match = true
		}
	}
	return match
}

// clearOAuthCookies expires the Google sign-in cookies in every form a browser
// may hold them: the configured shared-domain form and the host-only form.
// Expiring only one form left the other behind, and that leftover copy kept
// breaking later sign-ins in the same browser.
func clearOAuthCookies(w http.ResponseWriter, names ...string) {
	for _, name := range names {
		c := oauthCookie(name, "", -1)
		http.SetCookie(w, c)
		if c.Domain != "" {
			hostOnly := oauthCookie(name, "", -1)
			hostOnly.Domain = ""
			http.SetCookie(w, hostOnly)
		}
	}
}

// isEmailBanned reports whether a platform operator has blocklisted the email.
// Used as an explicit, clearly-messaged gate on the OAuth and magic-link login
// paths (defense-in-depth; issueAccessToken also refuses banned users).
func isEmailBanned(ctx context.Context, emailAddr string) bool {
	if db.Pool == nil {
		return false
	}
	var n int
	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM banned_emails WHERE lower(email) = lower($1)`,
		strings.TrimSpace(emailAddr)).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

// dummyPasswordHash is a valid v2 hash compared against when a login can't find
// a usable credential, so response timing doesn't reveal whether an email
// exists or is Google-only. Computed lazily to avoid init-order issues with the
// password pepper env var.
var (
	dummyHashOnce sync.Once
	dummyHashVal  string
)

func dummyPasswordHash() string {
	dummyHashOnce.Do(func() {
		if h, err := hashPassword("timing-equalization-placeholder"); err == nil {
			dummyHashVal = h
		}
	})
	return dummyHashVal
}

func defaultRedirectURL() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("FRONTEND_URL")), "/"); v != "" {
		return v
	}
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("BASE_URL")), "/"); v != "" {
		return v
	}
	return "https://trims.app"
}

// issueAccessTokenForSession mints an access token bound to one refresh-token
// family (the "sid" claim), so revoking that single session also stops its
// access token in RequireAuth. sessionID may be "" (token not bound).
func issueAccessTokenForSession(ctx context.Context, w http.ResponseWriter, userID string, profile GoogleUser, sessionID string) error {
	version, err := CurrentUserTokenVersion(ctx, userID)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	accessJTI := randomID()
	claims := Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        accessJTI,
			Subject:   userID,
			Audience:  jwt.ClaimStrings{jwtAudience()},
			Issuer:    jwtIssuer(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(accessTokenTTL)),
		},
		// PII (email, name, picture) excluded from JWT.
		// HandleMe reads profile from DB instead.
		TokenVersion: version,
		SessionID:    strings.TrimSpace(sessionID),
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	accessRaw, err := token.SignedString(JWTSecret())
	if err != nil {
		return err
	}
	// The JWT itself still expires after accessTokenTTL (15 min): the backend
	// rejects an expired token regardless of the cookie's lifetime. We give the
	// cookie a long MaxAge (matching the refresh token) so the browser keeps it
	// as a "logged-in" hint: the client refreshes the access token in
	// the background instead of the user being bounced to login every 15 minutes.
	// This is the standard short-access-token + long-refresh-token pattern.
	http.SetCookie(w, authTokenCookie(accessRaw, int(refreshTokenTTL.Seconds())))
	return nil
}

func issueRefreshToken(ctx context.Context, w http.ResponseWriter, r *http.Request, userID, familyID string) (string, string, error) {
	if strings.TrimSpace(familyID) == "" {
		familyID = randomID()
	}
	refreshRaw, err := randomToken(48)
	if err != nil {
		return "", "", err
	}
	refreshJTI := randomID()
	refreshExp := time.Now().UTC().Add(refreshTokenTTL)
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	_, err = db.Pool.Exec(dbCtx, `
		INSERT INTO auth_refresh_tokens (
			user_id, jti, token_hash, family_id, issued_at, expires_at, client_ip_hash, user_agent_hash
		) VALUES ($1, $2, $3, $4, NOW(), $5, $6, $7)`,
		userID,
		refreshJTI,
		tokenHash(refreshRaw),
		familyID,
		refreshExp,
		hashClientSignal(clientip.From(r)),
		hashClientSignal(strings.TrimSpace(r.UserAgent())),
	)
	if err != nil {
		return "", "", err
	}
	http.SetCookie(w, refreshTokenCookie(refreshRaw, int(refreshTokenTTL.Seconds())))

	// Record a visible device session for the security settings page. Keyed by
	// family_id (stable across access-token rotation) so it survives silent
	// refreshes. Best-effort, never fail a login because session logging failed.
	recordLoginSession(ctx, r, userID, familyID)

	return refreshRaw, familyID, nil
}

// recordLoginSession inserts a row into the sessions table (the one the security
// settings page reads via security.GetUserSessions) so every login shows up as
// an active device. token_hash stores the refresh-token family_id, which is the
// durable session identity, letting us mark the current device and revoke it.
func recordLoginSession(ctx context.Context, r *http.Request, userID, familyID string) {
	if db.Pool == nil || r == nil || strings.TrimSpace(familyID) == "" {
		return
	}
	uaStr := strings.TrimSpace(r.UserAgent())
	device, browser, osName := ua.Parse(uaStr)
	deviceName := ua.ParseFull(uaStr).DeviceName
	ip := clientip.From(r)
	var country, city string
	if ip != "" {
		g := geo.LookupSync(ip)
		country, city = g.Country, g.City
	}
	var ipArg any
	if ip != "" {
		ipArg = ip
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	if _, err := db.Pool.Exec(dbCtx, `
		INSERT INTO sessions (user_id, token_hash, ip_address, user_agent,
			device_name, device_type, browser, os, country, city, is_current)
		VALUES ($1, $2, $3::inet, $4, $5, $6, $7, $8, $9, $10, TRUE)`,
		userID, familyID, ipArg, uaStr, deviceName, device, browser, osName, country, city); err != nil {
		zap.L().Warn("[AUTH] record login session failed", zap.Error(err))
	}
}

// CurrentSessionFamily returns the refresh-token family_id for the caller's
// current refresh_token cookie, or "" if none. Used to mark the "current"
// device in the sessions list (sessions.token_hash stores the family_id).
func CurrentSessionFamily(ctx context.Context, r *http.Request) string {
	if db.Pool == nil || r == nil {
		return ""
	}
	c, err := r.Cookie("refresh_token")
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return ""
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var fam string
	_ = db.Pool.QueryRow(dbCtx,
		`SELECT family_id FROM auth_refresh_tokens WHERE token_hash = $1 AND revoked_at IS NULL ORDER BY issued_at DESC LIMIT 1`,
		tokenHash(c.Value)).Scan(&fam)
	return fam
}

// RevokeFamily revokes all refresh tokens in a session family, logging
// out that device. Used when a session is revoked from the settings page.
func RevokeFamily(ctx context.Context, userID, familyID string) {
	if err := RevokeSessionFamily(ctx, userID, familyID); err != nil {
		zap.L().Warn("[AUTH] revoke session family failed", zap.Error(err))
	}
}

// IssueSessionPublic starts a new signed-in session: a refresh-token family plus
// an access token bound to it. Prefer this over calling the two wrappers above
// separately, so the access token carries the session id.
func IssueSessionPublic(ctx context.Context, w http.ResponseWriter, r *http.Request, userID string, profile GoogleUser) error {
	return issueSession(ctx, w, r, userID, profile)
}

func issueSession(ctx context.Context, w http.ResponseWriter, r *http.Request, userID string, profile GoogleUser) error {
	// Fail before persisting a refresh token if the account cannot hold a session
	// at all (unknown, banned).
	if _, err := CurrentUserTokenVersion(ctx, userID); err != nil {
		return err
	}
	_, familyID, err := issueRefreshToken(ctx, w, r, userID, "")
	if err != nil {
		return err
	}
	return issueAccessTokenForSession(ctx, w, userID, profile, familyID)
}

// HandleGoogleLogin redirects the user to Google's OAuth consent screen.
func HandleGoogleLogin(w http.ResponseWriter, r *http.Request) {
	oauthConfig := NewGoogleOAuthConfig()

	nonce, err := randomToken(32)
	if err != nil {
		zap.L().Error("[AUTH] failed to generate state", zap.Error(err))
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	// A cached copy of this redirect would send the browser to Google with an
	// old state and no fresh cookie, failing every sign-in in that browser.
	setNoStoreHeaders(w)
	// Remove leftovers from earlier attempts first; the fresh cookies below are
	// set after, so they win.
	clearOAuthCookies(w, "oauth_state", "oauth_state_bind", "oauth_redirect", oauthNextCookie)
	http.SetCookie(w, oauthCookie("oauth_state", nonce, 300))
	http.SetCookie(w, oauthCookie("oauth_state_bind", oauthStateBindingHash(nonce), 300))

	redirectURL := defaultRedirectURL()
	if raw := strings.TrimSpace(r.URL.Query().Get("redirect")); raw != "" && isAllowedRedirect(raw) {
		if canonical, ok := canonicalRedirect(raw); ok {
			redirectURL = canonical
		}
	}
	http.SetCookie(w, oauthCookie("oauth_redirect", redirectURL, 300))
	// Where to land inside the app afterwards, for example an invitation
	//. Only a same-site path is kept; the origin always comes from the
	// allowlist above, so this cannot redirect off the site.
	if next := safeNextPath(r.URL.Query().Get("next")); next != "" {
		http.SetCookie(w, oauthCookie(oauthNextCookie, url.QueryEscape(next), 300))
	}

	authURL := oauthConfig.AuthCodeURL(nonce, oauth2.AccessTypeOnline, oauth2.SetAuthURLParam("prompt", "select_account"))
	http.Redirect(w, r, authURL, http.StatusTemporaryRedirect)
}

// require2FAChallenge gates redirect-based logins (Google OAuth, magic link)
// on TOTP. If the user has 2FA enabled it mints the same short-lived temp token
// the password login uses, stores it in Redis, and redirects the browser to the
// existing /verify-2fa page instead of establishing a session. Returns true
// when it has taken over the response (the caller must return immediately).
//
// The challenge token is self-signed (see twofa_challenge.go), so this does not
// degrade when Redis is unavailable. A DB error while reading totp_enabled
// refuses the login, because 2FA might be on.
func require2FAChallenge(w http.ResponseWriter, r *http.Request, userID, next string) bool {
	var totpEnabled bool
	err := db.Pool.QueryRow(r.Context(), `SELECT totp_enabled FROM users WHERE id = $1`, userID).Scan(&totpEnabled)
	if err != nil {
		// Fail closed. If we can't determine whether 2FA is on, we must not
		// establish a session, otherwise a transient DB error bypasses
		// 2FA for OAuth / magic-link logins. Take over the response and block.
		zap.L().Error("[AUTH] 2FA gate: totp_enabled lookup failed; refusing login", zap.Error(err))
		http.Error(w, "authentication temporarily unavailable, please retry", http.StatusServiceUnavailable)
		return true
	}
	if !totpEnabled {
		return false
	}
	tempToken, bindSecret, err := IssueTwoFactorChallenge(userID)
	if err != nil {
		zap.L().Error("[AUTH] failed to issue 2FA challenge", zap.Error(err))
		http.Error(w, "failed to start 2FA challenge", http.StatusInternalServerError)
		return true
	}
	setTwoFactorChallengeCookies(w, tempToken, bindSecret)

	// The token is not in the URL, where it would put a five-minute proof of
	// first-factor success into browser history, history sync, Referer headers and
	// every screenshot of the page. It travels in an HttpOnly cookie and is bound
	// to a second cookie, so a URL on its own is inert.
	challenge := defaultRedirectURL() + "/verify-2fa"
	// Only preserve a relative same-origin path (starts with "/" but not "//")
	// as the next destination. This mirrors how the client-side login flow
	// forwards `next` and blocks open-redirect abuse via crafted OAuth URLs.
	if n := strings.TrimSpace(next); strings.HasPrefix(n, "/") && !strings.HasPrefix(n, "//") {
		challenge += "?next=" + url.QueryEscape(n)
	}
	http.Redirect(w, r, challenge, http.StatusTemporaryRedirect)
	return true
}

// setTwoFactorChallengeCookies stores the pending challenge and its binding
// secret. Both are HttpOnly and expire with the challenge, so an abandoned
// sign-in leaves nothing behind.
func setTwoFactorChallengeCookies(w http.ResponseWriter, token, bindSecret string) {
	ttl := int(twoFactorChallengeTTL.Seconds())
	http.SetCookie(w, secureCookie(TwoFactorChallengeCookie, token, ttl, http.SameSiteLaxMode, true))
	http.SetCookie(w, secureCookie(TwoFactorBindCookie, bindSecret, ttl, http.SameSiteLaxMode, true))
}

// ClearTwoFactorChallengeCookies removes them once the challenge is settled, so a
// completed or failed attempt cannot be resumed from the same browser later.
func ClearTwoFactorChallengeCookies(w http.ResponseWriter) {
	for _, name := range []string{TwoFactorChallengeCookie, TwoFactorBindCookie} {
		c := secureCookie(name, "", -1, http.SameSiteLaxMode, true)
		c.Expires = time.Unix(0, 0)
		http.SetCookie(w, c)
	}
}

// TwoFactorChallengeFromRequest returns the pending challenge token and binding
// secret from cookies. bodyToken is a fallback for the password-login path while
// an older cached frontend may still be posting the token explicitly; the binding
// cookie is required either way, so the fallback is not a bypass.
func TwoFactorChallengeFromRequest(r *http.Request, bodyToken string) (token, bindSecret string) {
	if c, err := r.Cookie(TwoFactorChallengeCookie); err == nil {
		token = strings.TrimSpace(c.Value)
	}
	if token == "" {
		token = strings.TrimSpace(bodyToken)
	}
	if c, err := r.Cookie(TwoFactorBindCookie); err == nil {
		bindSecret = strings.TrimSpace(c.Value)
	}
	return token, bindSecret
}

// HandleGoogleCallbackWrapper returns a handler that processes the Google OAuth callback.
// Uses db.Pool (pgxpool) instead of MongoDB.
func HandleGoogleCallbackWrapper() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		handleGoogleCallback(w, r)
	}
}

func handleGoogleCallback(w http.ResponseWriter, r *http.Request) {
	oauthConfig := NewGoogleOAuthConfig()

	setNoStoreHeaders(w)

	// Every copy of each cookie is checked, not just the first, so a stale copy
	// under the same name cannot shadow the fresh one and fail the sign-in.
	states := oauthCookieValues(r, "oauth_state")
	binds := oauthCookieValues(r, "oauth_state_bind")
	if len(states) == 0 || len(binds) == 0 {
		zap.L().Warn("[AUTH] oauth state cookies missing", zap.Int("state_cookies", len(states)), zap.Int("bind_cookies", len(binds)))
		oauthFailureRedirect(w, r, OAuthErrState)
		return
	}
	stateParam := r.URL.Query().Get("state")
	if !anyValueEquals(states, stateParam) {
		zap.L().Warn("[AUTH] state mismatch", zap.Int("state_cookies", len(states)), zap.Int("param_len", len(stateParam)))
		oauthFailureRedirect(w, r, OAuthErrState)
		return
	}
	// The v2 binding, or the older User-Agent binding for a sign-in that started
	// before this release.
	if !anyValueEquals(binds, oauthStateBindingHash(stateParam)) && !anyValueEquals(binds, oauthBindingHash(r, stateParam)) {
		zap.L().Warn("[AUTH] oauth state binding mismatch", zap.Int("bind_cookies", len(binds)))
		oauthFailureRedirect(w, r, OAuthErrState)
		return
	}

	clearOAuthCookies(w, "oauth_state", "oauth_state_bind")

	code := r.URL.Query().Get("code")
	if code == "" {
		// Includes the user pressing "Cancel" on Google's consent screen, which
		// comes back as ?error=access_denied with no code.
		oauthFailureRedirect(w, r, OAuthErrFailed)
		return
	}

	exchangeCtx, exchangeCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer exchangeCancel()
	token, err := oauthConfig.Exchange(exchangeCtx, code)
	if err != nil {
		zap.L().Error("[AUTH] token exchange failed", zap.Error(err))
		oauthFailureRedirect(w, r, OAuthErrFailed)
		return
	}

	// Bound the userinfo fetch with a timeout, so a slow or hung Google response
	// cannot pin the handler goroutine (and a connection) indefinitely.
	uiCtx, uiCancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer uiCancel()
	client := oauthConfig.Client(uiCtx, token)
	userinfoReq, err := http.NewRequestWithContext(uiCtx, http.MethodGet, "https://www.googleapis.com/oauth2/v2/userinfo", nil)
	if err != nil {
		oauthFailureRedirect(w, r, OAuthErrFailed)
		return
	}
	resp, err := client.Do(userinfoReq)
	if err != nil {
		zap.L().Error("[AUTH] google userinfo fetch failed", zap.Error(err))
		oauthFailureRedirect(w, r, OAuthErrFailed)
		return
	}
	defer resp.Body.Close()

	var googleUser GoogleUser
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&googleUser); err != nil {
		zap.L().Error("[AUTH] google userinfo decode failed", zap.Error(err))
		oauthFailureRedirect(w, r, OAuthErrFailed)
		return
	}

	// Require a present, Google-verified email. We link a Google sign-in to an
	// existing account by email, so an unverified address must never be trusted
	// (that would let someone claim an account they don't own). Google's primary
	// email is always verified; the field is only ever explicitly false for
	// secondary/unverified addresses.
	googleUser.Email = strings.ToLower(strings.TrimSpace(googleUser.Email))
	if strings.TrimSpace(googleUser.ID) == "" {
		oauthFailureRedirect(w, r, OAuthErrFailed)
		return
	}
	if googleUser.Email == "" {
		oauthFailureRedirect(w, r, OAuthErrEmailUnverified)
		return
	}
	if googleUser.VerifiedEmail != nil && !*googleUser.VerifiedEmail {
		oauthFailureRedirect(w, r, OAuthErrEmailUnverified)
		return
	}

	// Refuse blocklisted accounts explicitly (defense-in-depth + clear message).
	// issueAccessToken would also fail for a banned user, but checking here
	// avoids re-linking/mutating a banned account's profile in upsertUser.
	if isEmailBanned(r.Context(), googleUser.Email) {
		oauthFailureRedirect(w, r, OAuthErrBanned)
		return
	}

	userID, err := upsertUser(googleUser)
	if errors.Is(err, ErrAccountDeleted) {
		oauthFailureRedirect(w, r, OAuthErrAccountDeleted)
		return
	}
	if err != nil {
		zap.L().Error("[AUTH] google upsert user failed", zap.Error(err))
		oauthFailureRedirect(w, r, OAuthErrFailed)
		return
	}
	// Recover the intended post-login destination early so we can forward it
	// through the 2FA challenge as well as the direct-login redirect. Values
	// are validated against the redirect allow-list; we then keep only the
	// URL path so /verify-2fa can safely router.push it as a relative route.
	nextPath := "/dashboard"
	if c, err := r.Cookie("oauth_redirect"); err == nil && c.Value != "" && isAllowedRedirect(c.Value) {
		if u, err := url.Parse(c.Value); err == nil && u.Path != "" {
			nextPath = u.Path
		}
	}
	// The in-app path the sign-in started from, for example an invitation. Read
	// once and expired now, before any redirect writes the headers.
	appNext := oauthNextFromCookie(r)
	clearOAuthCookies(w, oauthNextCookie)
	if appNext != "" {
		nextPath = appNext
	}
	// Enforce 2FA before establishing a session (parity with password login).
	if require2FAChallenge(w, r, userID, nextPath) {
		return
	}
	if err := issueSession(r.Context(), w, r, userID, googleUser); err != nil {
		zap.L().Error("[AUTH] failed to issue session tokens", zap.Error(err))
		oauthFailureRedirect(w, r, OAuthErrFailed)
		return
	}

	// Which allowlisted frontend origin started this flow. HandleGoogleLogin
	// always writes this cookie, defaulting to defaultRedirectURL(), so it is
	// never empty.
	//
	// It also cannot carry a deep link: isAllowedRedirect tests membership of the
	// redirect allowlist, which holds origins, so any value with a path fails the
	// check and falls back to the default origin
	// (?redirect=https://trims.app/invite/abc stores "https://trims.app").
	//
	// So a non-empty cookie is not "an explicit destination the user was
	// deep-linked to". Treating it as one would return before the first-run check
	// below, and every Google sign-up would land in the app with no workspace and
	// skip onboarding. Email/password sign-up returns needs_onboarding, and the
	// client routes on that.
	origin := defaultRedirectURL()
	if c, err := r.Cookie("oauth_redirect"); err == nil && c.Value != "" && isAllowedRedirect(c.Value) {
		origin = strings.TrimRight(c.Value, "/")
	}
	clearOAuthCookies(w, "oauth_redirect")

	// Google sign-in creates a user but never a workspace. Route first-run users
	// into onboarding, matching what the magic-link handler already does.
	var hasWorkspace bool
	wsCtx, wsCancel := db.WithTimeout(r.Context())
	if err := db.Pool.QueryRow(wsCtx,
		`SELECT EXISTS(
			SELECT 1 FROM workspace_members wm
			  JOIN workspaces w ON w.id = wm.workspace_id
			 WHERE wm.user_id = $1 AND w.deleted_at IS NULL)`,
		userID).Scan(&hasWorkspace); err != nil {
		// Fail toward the dashboard rather than trapping an existing user in
		// onboarding because of a transient query failure.
		zap.L().Warn("[AUTH] google callback: workspace lookup failed", zap.Error(err))
		hasWorkspace = true
	}
	wsCancel()

	http.Redirect(w, r, googleLoginDestinationNext(origin, appNext, hasWorkspace), http.StatusTemporaryRedirect)
}

// oauthNextCookie carries the in-app path a Google sign-in started from
// (HandleGoogleLogin's ?next=), query-escaped so cookie sanitising cannot alter
// it.
const oauthNextCookie = "oauth_next"

// safeNextPath returns raw when it is a same-site path ("/invite/abc?x=1") and
// "" otherwise. Same rule as the frontend's safeNextPath (src/lib/safe-next.ts):
// "//evil" and "/\evil" are protocol-relative and refused, as are control
// characters, which a browser can normalise away.
func safeNextPath(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" || len(v) > 512 || !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") || strings.Contains(v, `\`) {
		return ""
	}
	for _, c := range v {
		if c < 0x20 || c == 0x7f {
			return ""
		}
	}
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return ""
	}
	return v
}

// oauthNextFromCookie reads and re-validates the oauth_next cookie.
func oauthNextFromCookie(r *http.Request) string {
	c, err := r.Cookie(oauthNextCookie)
	if err != nil || c.Value == "" {
		return ""
	}
	v, err := url.QueryUnescape(c.Value)
	if err != nil {
		return ""
	}
	return safeNextPath(v)
}

// googleLoginDestination is where a completed Google sign-in lands. It is a
// function so the precedence, and the first-run check in particular, is testable
// without standing up an OAuth flow.
func googleLoginDestination(origin string, hasWorkspace bool) string {
	return googleLoginDestinationNext(origin, "", hasWorkspace)
}

// googleLoginDestinationNext also honours the in-app path the sign-in started
// from. An invitation wins even on a first run, because accepting it
// is what gives the new user a workspace; any other path waits for onboarding.
func googleLoginDestinationNext(origin, next string, hasWorkspace bool) string {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	if origin == "" {
		origin = defaultRedirectURL()
	}
	next = safeNextPath(next)
	if strings.HasPrefix(next, "/invite/") {
		return origin + next
	}
	if !hasWorkspace {
		// First run wins. A deep link into the app is useless before a workspace
		// exists: every workspace-scoped screen would render empty.
		return origin + "/onboarding"
	}
	if next != "" {
		return origin + next
	}
	return origin + "/?login=success"
}

// upsertUser resolves the app user for a Google sign-in, linking by identity in
// priority order:
//  1. Existing account already linked to this google_id  -> log in, refresh profile.
//  2. Existing account with the same (verified) email    -> link google_id onto it.
//     This is what lets a password-first account also sign in with Google: safe
//     because Google has verified email ownership (equivalent proof to a password
//     reset link). The caller guarantees the email is verified before we get here.
//  3. No match                                           -> create a new account.
//
// A plain INSERT ... ON CONFLICT (google_id) would not do: for a pre-existing
// password account it hits the UNIQUE email constraint, a different index, and
// fails.
func upsertUser(gu GoogleUser) (string, error) {
	ctx, cancel := db.WithTimeout(context.Background())
	defer cancel()

	email := strings.ToLower(strings.TrimSpace(gu.Email))

	// 1. Returning Google user (already linked).
	//
	// A deleted account must never be resurrected by signing in with Google
	// again. Account deletion anonymises the email and clears google_id; this is
	// the second guard for rows where google_id survived. "Deleted" is either
	// the anonymised email or a deleted_at value (read through to_jsonb so the
	// query works whether or not the column exists in this schema). Such a row
	// has its google_id detached and a fresh account is created below.
	var userID string
	var deleted bool
	err := db.Pool.QueryRow(ctx,
		`SELECT u.id,
		        (u.email LIKE 'deleted+%@deleted.trims.local' OR (to_jsonb(u)->>'deleted_at') IS NOT NULL)
		   FROM users u WHERE u.google_id = $1`, gu.ID).Scan(&userID, &deleted)
	if err == nil && deleted {
		if _, derr := db.Pool.Exec(ctx, `UPDATE users SET google_id = NULL, updated_at = NOW() WHERE id = $1`, userID); derr != nil {
			return "", derr
		}
		userID = ""
		err = pgx.ErrNoRows
	}
	if err == nil {
		_, _ = db.Pool.Exec(ctx,
			`UPDATE users SET email = $1,
			   name = COALESCE(NULLIF(name,''), NULLIF($2,'')),
			   avatar_url = COALESCE(NULLIF(avatar_url,''), NULLIF($3,'')),
			   updated_at = NOW()
			 WHERE id = $4`,
			email, gu.Name, gu.Picture, userID)
		return userID, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}

	// 2. Existing account with the same verified email -> link Google onto it.
	// Soft-deleted rows (deleted_at set but email kept) are skipped; a fresh
	// account cannot be created while one holds the email, so refuse instead.
	var verified bool
	err = db.Pool.QueryRow(ctx,
		`SELECT u.id, (to_jsonb(u)->>'deleted_at') IS NOT NULL, COALESCE(u.email_verified, false)
		   FROM users u WHERE LOWER(u.email) = $1`, email).Scan(&userID, &deleted, &verified)
	if err == nil && deleted {
		return "", ErrAccountDeleted
	}
	if err == nil {
		// An unverified row may have been created by someone else with this
		// address. Google has just proven ownership, so revoke whatever that
		// person set up (password, sessions, 2FA, API credentials) before
		// linking. See claimUnverifiedAccount.
		if !verified {
			if _, cerr := claimUnverifiedAccount(context.Background(), userID, true, "google"); cerr != nil {
				return "", cerr
			}
		}
		_, uerr := db.Pool.Exec(ctx,
			`UPDATE users SET google_id = COALESCE(google_id, $1),
			   name = COALESCE(NULLIF(name,''), NULLIF($2,'')),
			   avatar_url = COALESCE(NULLIF(avatar_url,''), NULLIF($3,'')),
			   email_verified = true,
			   email_verified_at = COALESCE(email_verified_at, NOW()),
			   updated_at = NOW()
			 WHERE id = $4`,
			gu.ID, gu.Name, gu.Picture, userID)
		if uerr != nil {
			return "", uerr
		}
		return userID, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}

	// 3. Brand-new account. Google has already verified the email.
	err = db.Pool.QueryRow(ctx,
		`INSERT INTO users (email, google_id, name, avatar_url, email_verified, email_verified_at)
		 VALUES ($1, $2, $3, $4, true, NOW())
		 RETURNING id`,
		email, gu.ID, gu.Name, gu.Picture).Scan(&userID)
	if err != nil {
		// Concurrent first-login race: another request created the row (by
		// google_id or email) between our lookups above and this INSERT, so the
		// unique constraint fired. Resolve by re-reading instead of returning a
		// 500 to a legitimate user.
		if isPgUniqueViolation(err) {
			if id := findExistingUserID(ctx, gu.ID, email); id != "" {
				return id, nil
			}
		}
		return "", err
	}
	return userID, nil
}

// isPgUniqueViolation reports whether err is a Postgres unique-constraint
// violation (SQLSTATE 23505).
func isPgUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// findExistingUserID resolves a user by google_id first, then by email.
func findExistingUserID(ctx context.Context, googleID, email string) string {
	var id string
	if err := db.Pool.QueryRow(ctx, `SELECT id FROM users WHERE google_id = $1`, googleID).Scan(&id); err == nil && id != "" {
		return id
	}
	if err := db.Pool.QueryRow(ctx, `SELECT id FROM users WHERE LOWER(email) = $1`, email).Scan(&id); err == nil {
		return id
	}
	return ""
}

// RevokeUserSessions signs a user out of every device.
//
// Exported for the operator console's force-sign-out. It is the same code path
// the password-reset flow uses: a second implementation would be
// the one that forgets to revoke refresh-token families, and HandleRefresh does
// not consult token_version, so bumping the version alone would leave a stolen
// refresh token minting fresh access tokens indefinitely.
func RevokeUserSessions(ctx context.Context, userID string) error {
	return revokeUserSessions(ctx, userID)
}

func revokeUserSessions(ctx context.Context, userID string) error {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	tx, err := db.Pool.Begin(dbCtx)
	if err != nil {
		return err
	}
	defer tx.Rollback(dbCtx)
	if _, err := tx.Exec(dbCtx, `UPDATE users SET token_version = token_version + 1, updated_at = NOW() WHERE id = $1`, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(dbCtx, `UPDATE auth_refresh_tokens SET revoked_at = NOW(), updated_at = NOW() WHERE user_id = $1 AND revoked_at IS NULL`, userID); err != nil {
		return err
	}
	if err := tx.Commit(dbCtx); err != nil {
		return err
	}
	// Invalidate the in-process token version cache so the revocation takes
	// effect immediately without waiting for the 30-second TTL to expire.
	InvalidateTokenVersionCache(userID)
	// The devices list reads `sessions`; without this every signed-out device
	// kept showing as active.
	if _, err := markSessionsRevoked(ctx, userID, ""); err != nil {
		zap.L().Warn("[AUTH] mark sessions revoked failed", zap.Error(err))
	}
	return nil
}

// HandleRefresh rotates refresh tokens and issues a new access token.
func HandleRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	setNoStoreHeaders(w)
	c, err := r.Cookie("refresh_token")
	if err != nil || strings.TrimSpace(c.Value) == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	hash := tokenHash(c.Value)
	dbCtx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	tx, err := db.Pool.Begin(dbCtx)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(dbCtx)

	var (
		userID, familyID, prevJTI, ipHash, uaHash string
		expiresAt                                 time.Time
		revokedAt                                 *time.Time
		email, name, picture                      string
	)
	err = tx.QueryRow(dbCtx, `
		SELECT t.user_id::text, t.family_id, t.jti, t.expires_at, t.revoked_at, COALESCE(t.client_ip_hash, ''), COALESCE(t.user_agent_hash, '')
		FROM auth_refresh_tokens t
		WHERE t.token_hash = $1
		LIMIT 1`, hash).Scan(&userID, &familyID, &prevJTI, &expiresAt, &revokedAt, &ipHash, &uaHash)
	if errors.Is(err, pgx.ErrNoRows) || err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	// Refresh-token reuse detection: presenting a token that was already rotated
	// (revoked) is the signature of a captured/replayed token. Revoke the whole
	// family so neither the attacker nor the victim can continue on it.
	if revokedAt != nil {
		_, _ = tx.Exec(dbCtx, `UPDATE auth_refresh_tokens SET revoked_at = NOW(), updated_at = NOW() WHERE family_id = $1 AND revoked_at IS NULL`, familyID)
		_ = tx.Commit(dbCtx)
		zap.L().Warn("[AUTH] refresh token reuse detected; family revoked", zap.String("family", familyID))
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if time.Now().After(expiresAt) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	// Validate user-agent binding (stable across networks, unlike IP).
	// IP binding removed: mobile users roam between Wi-Fi/cellular
	// frequently, causing false-positive session revocations.
	if uaHash != "" && uaHash != hashClientSignal(strings.TrimSpace(r.UserAgent())) {
		_, _ = tx.Exec(dbCtx, `UPDATE auth_refresh_tokens SET revoked_at = NOW(), updated_at = NOW() WHERE family_id = $1`, familyID)
		_ = tx.Commit(dbCtx)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	// Refuse refresh for accounts that can no longer hold a session: deleted
	// (anonymized to deleted+<id>@deleted.trims.local) or banned, so a refresh
	// token that escaped revocation cannot keep minting access tokens for a
	// deleted account.
	//
	// token_version is not compared here: refresh rows do not record
	// a version, and "sign out other devices" bumps the version while keeping the
	// caller's family alive. Every path that should end all sessions revokes the
	// refresh rows themselves (revokeUserSessions), and the access token minted
	// below always carries the current version.
	if err := tx.QueryRow(dbCtx, `
		SELECT u.email, COALESCE(u.name, ''), COALESCE(u.avatar_url, '')
		  FROM users u
		 WHERE u.id = $1
		   AND u.email NOT LIKE 'deleted+%@deleted.trims.local'
		   AND (to_jsonb(u)->>'deleted_at') IS NULL
		   AND NOT EXISTS (SELECT 1 FROM banned_emails b WHERE lower(b.email) = lower(u.email))`,
		userID).Scan(&email, &name, &picture); err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	// A device revoked from the settings page has its sessions row marked; honour
	// it even if a refresh row for the family somehow survived.
	var sessionRevoked bool
	_ = tx.QueryRow(dbCtx,
		`SELECT EXISTS(SELECT 1 FROM sessions WHERE token_hash = $1 AND user_id = $2 AND revoked_at IS NOT NULL)`,
		familyID, userID).Scan(&sessionRevoked)
	if sessionRevoked {
		_, _ = tx.Exec(dbCtx, `UPDATE auth_refresh_tokens SET revoked_at = NOW(), updated_at = NOW() WHERE family_id = $1 AND revoked_at IS NULL`, familyID)
		_ = tx.Commit(dbCtx)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	newRefresh, err := randomToken(48)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	newJTI := randomID()
	// Atomic rotation: only one caller may flip revoked_at from NULL. Under
	// concurrent refreshes with the same token, the loser matches 0 rows.
	rot, err := tx.Exec(dbCtx, `
		UPDATE auth_refresh_tokens
		SET revoked_at = NOW(), rotated_at = NOW(), replaced_by_jti = $2, updated_at = NOW()
		WHERE token_hash = $1 AND revoked_at IS NULL`, hash, newJTI)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if rot.RowsAffected() == 0 {
		// A concurrent refresh already rotated this token. The other request
		// wins and the user keeps a valid session through it; this one fails
		// without revoking the family (benign double-submit, not theft).
		_ = tx.Rollback(dbCtx)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if _, err := tx.Exec(dbCtx, `
		INSERT INTO auth_refresh_tokens (
			user_id, jti, token_hash, family_id, issued_at, expires_at, client_ip_hash, user_agent_hash
		) VALUES ($1, $2, $3, $4, NOW(), $5, $6, $7)`,
		userID, newJTI, tokenHash(newRefresh), familyID, time.Now().UTC().Add(refreshTokenTTL),
		hashClientSignal(clientip.From(r)), hashClientSignal(strings.TrimSpace(r.UserAgent())),
	); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if err := tx.Commit(dbCtx); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	// Refresh token persisted; issue fresh access token + new refresh cookie.
	profile := GoogleUser{Email: email, Name: name, Picture: picture}
	if err := issueAccessTokenForSession(r.Context(), w, userID, profile, familyID); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	// Overwrite refresh cookie with rotation result to ensure newest opaque token is stored.
	http.SetCookie(w, refreshTokenCookie(newRefresh, int(refreshTokenTTL.Seconds())))
	// Move "last active" on the devices list (throttled per session).
	touchSessionActivity(r.Context(), familyID)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
}

// HandleLogout clears the auth cookie.
func HandleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	setNoStoreHeaders(w)
	// Sign out this device only, not every browser the user is signed in on. The
	// refresh cookie identifies the session family; revoking it ends the refresh
	// path, marks the sessions row revoked (devices list) and flags the family so
	// its access token stops working in RequireAuth.
	revokeFamilyByRefreshCookie(r.Context(), r)
	if uid := PeekUserID(r); uid != "" {
		// No refresh cookie but a live access token (e.g. it was sent as the
		// only credential): resolve the family from the token's sid claim.
		if c, err := r.Cookie("auth_token"); err == nil {
			if claims, perr := ParseAccessToken(c.Value); perr == nil && claims.SessionID != "" {
				if err := RevokeSessionFamily(r.Context(), uid, claims.SessionID); err != nil {
					zap.L().Warn("[AUTH] failed to revoke session on logout", zap.Error(err))
				}
			}
		}
	}
	w.Header().Set("Clear-Site-Data", "\"cache\", \"storage\", \"cookies\"")
	expireAuthTokenCookies(w)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]any{"success": true})
}

// HandleMe returns the current user info from the database.
// Trusts the context UserIDKey set by RequireAuth middleware.
func HandleMe(w http.ResponseWriter, r *http.Request) {
	setNoStoreHeaders(w)

	uid, ok := r.Context().Value(UserIDKey).(string)
	if !ok || uid == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	// Always read the profile from the DB: the JWT carries no personal data.
	//
	// has_password: whether a password exists at all, never the hash or its shape.
	// Google sign-up leaves password_hash NULL, so the settings page uses this to
	// decide whether to ask for a current password the user could never supply.
	//
	// Computed in SQL rather than returned as a nullable string so no part of the hash
	// can reach a client through this endpoint. Same test the change-password handler
	// uses, so the UI and the server agree on what "has a password" means.
	profile, err := UserProfile(r.Context(), uid)
	if err != nil {
		http.Error(w, "user not found", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(profile)
}

// UserProfile returns the user object exactly as GET /auth/me serves it, so
// endpoints that update the profile (PATCH /api/users/me) can answer with the
// same shape.
func UserProfile(ctx context.Context, uid string) (map[string]any, error) {
	var userEmail, name, picture, timezone string
	var emailVerified bool
	var platformRole *string
	var totpEnabled bool
	var hasPassword bool
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	err := db.Pool.QueryRow(dbCtx, `SELECT email, COALESCE(name,''), COALESCE(avatar_url,''), email_verified, platform_role, COALESCE(totp_enabled,false), COALESCE(timezone,''), (password_hash IS NOT NULL AND password_hash <> '') FROM users WHERE id = $1`, uid).Scan(&userEmail, &name, &picture, &emailVerified, &platformRole, &totpEnabled, &timezone, &hasPassword)
	if err != nil {
		return nil, err
	}
	role := ""
	if platformRole != nil {
		role = *platformRole
	}

	return map[string]any{
		"id":             uid,
		"email":          userEmail,
		"name":           name,
		"picture":        picture,
		"email_verified": emailVerified,
		"platform_role":  role,
		"totp_enabled":   totpEnabled,
		// Sits beside totp_enabled: both are booleans describing which
		// security controls the account has, which is what the settings page
		// needs to decide what to render.
		"has_password": hasPassword,
		// Empty means the user has not chosen one; the client then formats in the
		// browser's zone rather than guessing on the server's behalf.
		"timezone": timezone,
	}, nil
}

// HandleClaimLinksWrapper returns a handler that claims anonymous links for the logged-in user.
// Uses db.Pool (pgxpool) instead of MongoDB.
func HandleClaimLinksWrapper() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		uid, ok := r.Context().Value(UserIDKey).(string)
		if !ok || uid == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		var req struct {
			SecretKeys []string `json:"secretKeys"`
		}
		dec := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		if dec.More() {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}

		if len(req.SecretKeys) == 0 {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"claimed": 0})
			return
		}

		if len(req.SecretKeys) > 20 {
			http.Error(w, "too many secret keys (max 20)", http.StatusBadRequest)
			return
		}
		normalized := make([]string, 0, len(req.SecretKeys))
		seen := make(map[string]struct{}, len(req.SecretKeys))
		for _, key := range req.SecretKeys {
			k := strings.TrimSpace(key)
			if !claimSecretKeyPattern.MatchString(k) {
				http.Error(w, "invalid secret key format", http.StatusBadRequest)
				return
			}
			if _, exists := seen[k]; exists {
				continue
			}
			seen[k] = struct{}{}
			normalized = append(normalized, k)
		}
		if len(normalized) == 0 {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"claimed": 0})
			return
		}

		fpCookie, err := r.Cookie("trims_anon_fp")
		if err != nil || strings.TrimSpace(fpCookie.Value) == "" {
			http.Error(w, "missing anonymous fingerprint", http.StatusBadRequest)
			return
		}
		fpHash := hashClientSignal(strings.TrimSpace(fpCookie.Value) + "|" + strings.TrimSpace(r.UserAgent()) + "|" + strings.TrimSpace(r.Header.Get("Accept-Language")) + "|" + strings.TrimSpace(r.Header.Get("Accept")))

		ctx, cancel := db.WithTimeout(r.Context())
		defer cancel()

		// Claim only anonymous links that match the authenticated browser fingerprint.
		//
		// workspace_id is set alongside user_id, and not doing so was the whole
		// bug this endpoint appears to solve: the links list is workspace-scoped
		// (`workspace_id=$1`), so a link claimed with only a user_id stays
		// invisible and the claim looks like it failed. COALESCE keeps an
		// already-assigned workspace, and a user with no workspace yet leaves the
		// column NULL rather than the statement failing.
		tag, err := db.Pool.Exec(ctx,
			`UPDATE links l
			    SET user_id = $1,
			        workspace_id = COALESCE(l.workspace_id, (
			          SELECT w.id
			            FROM workspaces w
			            LEFT JOIN workspace_members wm
			              ON wm.workspace_id = w.id AND wm.user_id = $1
			           WHERE w.deleted_at IS NULL
			             AND (w.owner_id = $1 OR wm.user_id IS NOT NULL)
			           ORDER BY w.created_at DESC
			           LIMIT 1
			        )),
			        updated_at = NOW()
			 WHERE l.short_code = ANY($2) AND l.user_id IS NULL AND l.creator_fingerprint = $3`,
			uid, normalized, fpHash)
		if err != nil {
			http.Error(w, "failed to claim links", http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"claimed": tag.RowsAffected()})
	}
}

// Password-Based Authentication Handlers

// HandleRegister handles user registration with email/password
func HandleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Operator kill switch. Checked before the body is read so a signup flood
	// costs as little as possible while the pause is on. 503 (not 403) because
	// this is a temporary platform state, and it is the status that tells clients
	// and crawlers to come back rather than to give up.
	if s := platformflags.Get(r.Context(), platformflags.KeySignupsPaused); s.Enabled {
		msg := strings.TrimSpace(s.Reason)
		if msg == "" {
			msg = "New sign-ups are temporarily paused. Please try again shortly."
		}
		w.Header().Set("Retry-After", "900")
		errorResponse(w, msg, http.StatusServiceUnavailable)
		return
	}

	var req struct {
		Name          string `json:"name"`
		Email         string `json:"email"`
		Password      string `json:"password"`
		WorkspaceName string `json:"workspace_name"`
		WorkspaceSlug string `json:"workspace_slug"`
		Plan          string `json:"plan"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	// Validate fields
	req.Name = strings.TrimSpace(req.Name)
	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	// Never trim passwords: hash the raw input as-is
	req.WorkspaceName = strings.TrimSpace(req.WorkspaceName)
	req.WorkspaceSlug = strings.TrimSpace(req.WorkspaceSlug)
	req.Plan = strings.TrimSpace(req.Plan)

	if req.Name == "" {
		errorResponse(w, "Name is required", 400)
		return
	}
	if req.Email == "" || !strings.Contains(req.Email, "@") {
		errorResponse(w, "Valid email is required", 400)
		return
	}
	if msg := ValidatePassword(req.Password); msg != "" {
		errorResponse(w, msg, 400)
		return
	}
	// Workspace fields are optional. Sign-up creates the account only, and
	// onboarding owns workspace creation, which gives Google sign-ups the same
	// first-run experience. The fields are still accepted when supplied, for API
	// clients and the test suites.
	createWorkspace := req.WorkspaceName != "" || req.WorkspaceSlug != ""
	if createWorkspace {
		if req.WorkspaceName == "" {
			errorResponse(w, "Workspace name is required", 400)
			return
		}
		if req.WorkspaceSlug == "" {
			errorResponse(w, "Workspace slug is required", 400)
			return
		}
		// Validate slug format: lowercase alphanumeric + hyphens, 3-50 chars
		slugRegex := regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}[a-z0-9]$`)
		if !slugRegex.MatchString(req.WorkspaceSlug) {
			errorResponse(w, "Slug must be 3-50 characters, lowercase letters, numbers, and hyphens only", 400)
			return
		}
	}
	// Force all registrations to basic plan. Upgrades happen through billing.
	req.Plan = "basic"

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	// Reject emails that a platform operator has banned (blocklist). Checked
	// before the "already registered" check so the ban is authoritative.
	var bannedCount int
	// lower() on both sides, like every other ban check: a blocklist row stored
	// with different case must still block re-registration.
	if err := db.Pool.QueryRow(ctx, "SELECT COUNT(*) FROM banned_emails WHERE lower(email) = lower($1)", req.Email).Scan(&bannedCount); err == nil && bannedCount > 0 {
		errorResponse(w, "This email address cannot be used to register.", 403)
		return
	}

	// Check if email already exists
	var emailCount int
	err := db.Pool.QueryRow(ctx, "SELECT COUNT(*) FROM users WHERE LOWER(email) = $1", req.Email).Scan(&emailCount)
	if err != nil {
		zap.L().Error("[AUTH] register email check failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	if emailCount > 0 {
		errorResponse(w, "Email already registered", 409)
		return
	}

	// Check if the workspace slug already exists. deleted_at is null matches GET
	// /api/workspaces/check-slug, so sign-up never rejects a slug the app has just
	// reported as available.
	if createWorkspace {
		var slugCount int
		err = db.Pool.QueryRow(ctx,
			"SELECT COUNT(*) FROM workspaces WHERE slug = $1 AND deleted_at IS NULL",
			req.WorkspaceSlug).Scan(&slugCount)
		if err != nil {
			zap.L().Error("[AUTH] register slug check failed", zap.Error(err))
			errorResponse(w, "Server error", 500)
			return
		}
		if slugCount > 0 {
			errorResponse(w, "Workspace slug already taken", 409)
			return
		}
	}

	// Hash password with bcrypt
	hash, err := hashPassword(req.Password)
	if err != nil {
		zap.L().Error("[AUTH] password hash failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	// Begin transaction
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		zap.L().Error("[AUTH] register tx begin failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	defer tx.Rollback(ctx)

	// Insert user
	var userID string
	err = tx.QueryRow(ctx,
		`INSERT INTO users (email, name, password_hash, created_at, updated_at)
		 VALUES ($1, $2, $3, NOW(), NOW())
		 RETURNING id`,
		req.Email, req.Name, hash).Scan(&userID)
	if err != nil {
		zap.L().Error("[AUTH] register user insert failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	// Insert workspace. Skipped when the client didn't ask for one: onboarding
	// creates it, so the account isn't left with a throwaway workspace that the
	// user then has to name a second time.
	var workspaceID string
	if createWorkspace {
		err = tx.QueryRow(ctx,
			`INSERT INTO workspaces (name, slug, owner_id, created_at, updated_at, plan)
		 VALUES ($1, $2, $3, NOW(), NOW(), $4)
		 RETURNING id`,
			req.WorkspaceName, req.WorkspaceSlug, userID, req.Plan).Scan(&workspaceID)
		if err != nil {
			zap.L().Error("[AUTH] register workspace insert failed", zap.Error(err))
			errorResponse(w, "Server error", 500)
			return
		}

		// Insert workspace member (owner)
		_, err = tx.Exec(ctx,
			`INSERT INTO workspace_members (workspace_id, user_id, role, joined_at, updated_at)
		 VALUES ($1, $2, 'owner', NOW(), NOW())`,
			workspaceID, userID)
		if err != nil {
			zap.L().Error("[AUTH] register workspace member insert failed", zap.Error(err))
			errorResponse(w, "Server error", 500)
			return
		}

		// Insert subscription
		_, err = tx.Exec(ctx,
			`INSERT INTO subscriptions (workspace_id, plan, status, created_at, updated_at)
		 VALUES ($1, $2, 'active', NOW(), NOW())`,
			workspaceID, req.Plan)
		if err != nil {
			zap.L().Error("[AUTH] register subscription insert failed", zap.Error(err))
			errorResponse(w, "Server error", 500)
			return
		}
	}

	// Commit transaction
	if err := tx.Commit(ctx); err != nil {
		zap.L().Error("[AUTH] register tx commit failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	// Send the email-verification link (best-effort, async, never blocks signup).
	sendEmailVerification(userID, req.Email)

	// Generate JWT session token
	profile := GoogleUser{Email: req.Email, Name: req.Name, Picture: ""}
	if err := issueSession(r.Context(), w, r, userID, profile); err != nil {
		zap.L().Error("[AUTH] register session issue failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	resp := map[string]any{
		"user": map[string]any{
			"id":         userID,
			"email":      req.Email,
			"name":       req.Name,
			"avatar_url": "",
		},
		// Tells the client whether first-run setup is still needed. Callers that
		// supplied workspace details get the same "workspace" object as before.
		"needs_onboarding": !createWorkspace,
	}
	if createWorkspace {
		resp["workspace"] = map[string]any{
			"id":   workspaceID,
			"name": req.WorkspaceName,
			"slug": req.WorkspaceSlug,
			"plan": req.Plan,
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(resp)
}

// HandleLogin handles user login with email/password
func HandleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// There is no remember_me: every session lasts refreshTokenTTL (30 days). The
	// decoder ignores unknown fields, so clients that still send it keep working.
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	// Never trim passwords: compare the raw input as-is

	if req.Email == "" || req.Password == "" {
		errorResponse(w, "Email and password are required", 400)
		return
	}
	if len(req.Password) > 128 {
		errorResponse(w, "Password must be 128 characters or fewer", 400)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	// Brute-force lockout (read-only check: increment only on failure).
	// Counted against both the email and the source IP so that password
	// spraying across many accounts is caught too, and backed by an in-process
	// fallback so a Redis outage doesn't disable lockout. See loginguard.go.
	failureSubjects := []loginFailureSubject{
		emailFailureSubject(req.Email),
		ipFailureSubject(clientip.From(r)),
	}
	if loginLockedOut(ctx, failureSubjects...) {
		errorResponse(w, "Too many failed attempts. Try again in 15 minutes.", 423)
		return
	}

	// Find user by email
	var userID, name, avatarURL, passwordHash string
	var totpEnabled bool
	err := db.Pool.QueryRow(ctx,
		`SELECT id, email, COALESCE(name, ''), COALESCE(avatar_url, ''), COALESCE(password_hash, ''), totp_enabled
		 FROM users WHERE LOWER(email) = $1`,
		req.Email).Scan(&userID, &req.Email, &name, &avatarURL, &passwordHash, &totpEnabled)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Equalize timing with the valid-user path (run a bcrypt compare) and
			// return a generic error, so login can't enumerate which emails exist.
			_ = comparePassword(dummyPasswordHash(), req.Password)
			recordLoginFailure(ctx, failureSubjects...)
			errorResponse(w, "Invalid credentials", 401)
			return
		}
		zap.L().Error("[AUTH] login user lookup failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	// Google-only account (no password set). Same generic error and equivalent
	// work as a bad password, so login reveals neither account existence nor the
	// sign-in method.
	if passwordHash == "" {
		_ = comparePassword(dummyPasswordHash(), req.Password)
		recordLoginFailure(ctx, failureSubjects...)
		errorResponse(w, "Invalid credentials", 401)
		return
	}

	// Verify the password before checking the ban list, so a suspended account is
	// only ever revealed to someone who already proved they own the credentials.
	if err := comparePassword(passwordHash, req.Password); err != nil {
		recordLoginFailure(ctx, failureSubjects...)
		errorResponse(w, "Invalid credentials", 401)
		return
	}

	// Reject banned accounts (only after successful authentication). Banning
	// revokes existing sessions; this stops password re-authentication.
	var loginBanned int
	if e := db.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM banned_emails WHERE lower(email) = lower($1)`, req.Email).Scan(&loginBanned); e == nil && loginBanned > 0 {
		errorResponse(w, "This account has been suspended.", 403)
		return
	}

	// Clear failure counters on successful login
	clearLoginFailures(ctx, failureSubjects...)

	// Rehash a legacy (v1) password with the current (v2) scheme now that the
	// plaintext is verified. Best effort: a failure never blocks the login.
	if PasswordNeedsUpgrade(passwordHash) {
		if newHash, herr := hashPassword(req.Password); herr == nil {
			if _, uerr := db.Pool.Exec(ctx, `UPDATE users SET password_hash = $1, updated_at = NOW() WHERE id = $2`, newHash, userID); uerr != nil {
				zap.L().Warn("[AUTH] password rehash-on-login failed", zap.Error(uerr))
			}
		}
	}

	// Check if 2FA is enabled
	if totpEnabled {
		// Signed, self-contained challenge token: no Redis dependency, so this
		// works (and stays enforced) during a cache outage. See
		// twofa_challenge.go.
		tempToken, bindSecret, err := IssueTwoFactorChallenge(userID)
		if err != nil {
			zap.L().Error("[AUTH] login temp token generation failed", zap.Error(err))
			errorResponse(w, "Server error", 500)
			return
		}
		setTwoFactorChallengeCookies(w, tempToken, bindSecret)

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"requires_2fa": true,
			// Still returned, but the client does not forward it in the URL. The
			// client's check is `requires_2fa && temp_token`, so dropping it while an
			// older cached bundle is live would stop the redirect to /verify-2fa for
			// every 2FA account. The value is useless without its binding cookie, so
			// returning it costs nothing.
			"temp_token": tempToken,
		})
		return
	}

	// No 2FA required - issue session tokens
	profile := GoogleUser{Email: req.Email, Name: name, Picture: avatarURL}
	if err := issueSession(r.Context(), w, r, userID, profile); err != nil {
		zap.L().Error("[AUTH] login session issue failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	// The session row is recorded by recordLoginSession, which writes the `sessions`
	// table: the one security.GetUserSessions reads for the active-devices list.

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"user": map[string]any{
			"id":           userID,
			"email":        req.Email,
			"name":         name,
			"avatar_url":   avatarURL,
			"totp_enabled": totpEnabled,
		},
	})
}

// sendEmailVerification generates a single-use verification token, stores its
// hash, and emails the recipient a confirmation link. Best-effort and async:
// it must never block or fail the signup flow.
func sendEmailVerification(userID, emailAddr string) {
	go func() {
		defer recoverGoroutine("sendEmailVerification")
		if db.Pool == nil {
			return
		}
		ctx, cancel := db.WithTimeout(context.Background())
		defer cancel()
		token, err := randomToken(32)
		if err != nil {
			zap.L().Error("[AUTH] verification token generation failed", zap.Error(err))
			return
		}
		th := tokenHash(token)
		if _, err := db.Pool.Exec(ctx,
			`INSERT INTO email_verification_tokens (user_id, token_hash, expires_at, created_at)
			 VALUES ($1, $2, NOW() + INTERVAL '24 hours', NOW())`,
			userID, th); err != nil {
			zap.L().Error("[AUTH] verification token insert failed", zap.Error(err))
			return
		}
		frontendURL := strings.TrimRight(os.Getenv("FRONTEND_URL"), "/")
		if frontendURL == "" {
			frontendURL = strings.TrimRight(os.Getenv("BASE_URL"), "/")
		}
		verifyURL := fmt.Sprintf("%s/verify-email?token=%s", frontendURL, token)
		if EmailSender != nil {
			if err := EmailSender.SendEmailVerification(ctx, emailAddr, verifyURL); err != nil {
				zap.L().Error("[AUTH] failed to send verification email", zap.Error(err), zap.String("email", emailAddr))
			}
		} else if DevTokenLoggingAllowed() {
			zap.L().Warn("[AUTH] email sender not configured: verification token logged only (development)",
				zap.String("email", emailAddr), zap.String("token", token))
		} else {
			zap.L().Error("[AUTH] email sender not configured: verification email NOT sent", zap.String("email", emailAddr))
		}
	}()
}

// HandleVerifyEmail consumes a verification token and marks the user's email
// verified. POST /api/auth/verify-email  {"token":"..."}
func HandleVerifyEmail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	token := strings.TrimSpace(req.Token)
	if token == "" {
		errorResponse(w, "Token is required", 400)
		return
	}
	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	th := tokenHash(token)
	var tokenID, userID string
	err := db.Pool.QueryRow(ctx,
		`SELECT id, user_id FROM email_verification_tokens
		 WHERE token_hash = $1 AND used = false AND expires_at > NOW()`,
		th).Scan(&tokenID, &userID)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "This verification link is invalid or has expired", 400)
		return
	}
	if err != nil {
		zap.L().Error("[AUTH] verify email lookup failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		errorResponse(w, "Server error", 500)
		return
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE email_verification_tokens SET used = true WHERE id = $1`, tokenID); err != nil {
		errorResponse(w, "Server error", 500)
		return
	}
	if _, err := tx.Exec(ctx,
		`UPDATE users SET email_verified = true, email_verified_at = NOW(), updated_at = NOW() WHERE id = $1`,
		userID); err != nil {
		errorResponse(w, "Server error", 500)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		errorResponse(w, "Server error", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "message": "Email verified."})
}

// HandleResendVerification re-sends the verification link to the authenticated
// user if their email isn't verified yet. POST /api/auth/resend-verification
func HandleResendVerification(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	userID, _ := r.Context().Value(UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	var emailAddr string
	var verified bool
	if err := db.Pool.QueryRow(ctx, `SELECT email, email_verified FROM users WHERE id = $1`, userID).Scan(&emailAddr, &verified); err != nil {
		errorResponse(w, "Server error", 500)
		return
	}
	if verified {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "message": "Email already verified."})
		return
	}
	// Rate limit: max 3 resends per user per 15 minutes.
	if cache.Client != nil {
		rlKey := fmt.Sprintf("trims:verify_resend_rl:%s", userID)
		cnt, _ := cache.Client.Incr(ctx, rlKey).Result()
		if cnt == 1 {
			cache.Client.Expire(ctx, rlKey, 15*time.Minute)
		}
		if cnt > 3 {
			errorResponse(w, "Too many requests. Please wait a few minutes and try again.", http.StatusTooManyRequests)
			return
		}
	}
	sendEmailVerification(userID, emailAddr)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "message": "Verification email sent."})
}

// googleAccountNoPasswordMessage is the answer for an account that signs in with
// Google. It has no TRIMS password, and by design never gets one: no reset link
// is sent for it, and a link minted before that rule is refused.
const googleAccountNoPasswordMessage = "This account signs in with Google, so it has no password to reset. Sign in with Google instead."

// writeGoogleAccountNoPassword refuses a password reset for a Google sign-in
// account. Same shape as errorResponse, with code "google_account" so the reset
// page can offer Google sign-in instead of "request a new link".
func writeGoogleAccountNoPassword(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":      googleAccountNoPasswordMessage,
		"code":       "google_account",
		"status":     http.StatusBadRequest,
		"message":    googleAccountNoPasswordMessage,
		"resolution": "Sign in with Google.",
	})
}

// HandleForgotPassword handles password reset request
func HandleForgotPassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	if req.Email == "" {
		errorResponse(w, "Email is required", 400)
		return
	}

	// Per-email cap, on top of the per-IP limiter the route is already wrapped in.
	// The per-IP limit stops one address hammering the endpoint; this stops an
	// attacker rotating IPs to mail-bomb a single victim with reset links.
	//
	// Returns a real 429 rather than a fake "a reset link was sent". Telling a user
	// it worked and then sending nothing is how a rate limit gets reported as a
	// broken product. It stays enumeration-safe because the counter is keyed on the
	// submitted address and incremented before any lookup, so it behaves the same
	// whether or not the account exists.
	if ok, retryAfter := AllowEmailAction(r.Context(), LimitPasswordReset, req.Email); !ok {
		WriteEmailRateLimited(w, retryAfter)
		return
	}

	// Always return 200 to prevent email enumeration
	// Process in background
	go func() {
		defer recoverGoroutine("forgotPassword")
		if db.Pool == nil {
			return
		}
		ctx, cancel := db.WithTimeout(context.Background())
		defer cancel()

		var userID string
		var googleOnly bool
		err := db.Pool.QueryRow(ctx,
			`SELECT id, (google_id IS NOT NULL AND COALESCE(password_hash, '') = '')
			   FROM users WHERE LOWER(email) = $1`, req.Email).Scan(&userID, &googleOnly)
		if err != nil {
			// User not found - return
			return
		}

		frontendURL := strings.TrimRight(os.Getenv("FRONTEND_URL"), "/")

		// An account that signs in with Google has no password, and must not get one
		// through a reset link. Its owner gets a pointer back to Google sign-in
		// instead, so the request does not just vanish. The response below is the
		// same either way, so this reveals nothing about the address.
		if googleOnly {
			if EmailSender != nil {
				if err := EmailSender.SendGooglePasswordReset(ctx, req.Email, frontendURL+"/login"); err != nil {
					zap.L().Error("[AUTH] failed to send Google sign-in notice",
						zap.Error(err), zap.String("email", req.Email))
				}
			}
			return
		}

		// Generate reset token
		token, err := randomToken(32)
		if err != nil {
			zap.L().Error("[AUTH] forgot password token generation failed", zap.Error(err))
			return
		}

		// Hash token
		tokenHash := tokenHash(token)

		// Store in database
		_, err = db.Pool.Exec(ctx,
			`INSERT INTO password_reset_tokens (user_id, token_hash, expires_at, created_at)
			 VALUES ($1, $2, NOW() + INTERVAL '1 hour', NOW())`,
			userID, tokenHash)
		if err != nil {
			zap.L().Error("[AUTH] forgot password token insert failed", zap.Error(err))
			return
		}

		resetURL := fmt.Sprintf("%s/reset-password?token=%s", frontendURL, token)
		if EmailSender != nil {
			if err := EmailSender.SendPasswordReset(ctx, req.Email, resetURL); err != nil {
				zap.L().Error("[AUTH] failed to send password reset email",
					zap.Error(err), zap.String("email", req.Email))
			}
		} else if DevTokenLoggingAllowed() {
			zap.L().Warn("[AUTH] email sender not configured: password reset token logged only (development)",
				zap.String("email", req.Email),
				zap.String("token", token))
		} else {
			zap.L().Error("[AUTH] email sender not configured: password reset email NOT sent", zap.String("email", req.Email))
		}
	}()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"message": "If that email exists, a reset link was sent.",
	})
}

func HandleValidateResetToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token == "" {
		errorResponse(w, "Token is required", 400)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	hashedToken := tokenHash(token)
	var tokenID string
	var googleOnly bool
	err := db.Pool.QueryRow(ctx,
		`SELECT t.id, (u.google_id IS NOT NULL AND COALESCE(u.password_hash, '') = '')
		   FROM password_reset_tokens t
		   JOIN users u ON u.id = t.user_id
		  WHERE t.token_hash = $1 AND t.used = false AND t.expires_at > NOW()`,
		hashedToken,
	).Scan(&tokenID, &googleOnly)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "Invalid or expired reset link", 400)
			return
		}
		zap.L().Error("[AUTH] validate reset token lookup failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	// A link minted before Google accounts stopped getting them: say why it
	// cannot be used instead of showing a form that will be refused.
	if googleOnly {
		writeGoogleAccountNoPassword(w)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"valid": true})
}

// HandleResetPassword handles password reset with token
func HandleResetPassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		Token       string `json:"token"`
		NewPassword string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	req.Token = strings.TrimSpace(req.Token)
	// Never trim passwords: hash the raw input as-is

	if req.Token == "" {
		errorResponse(w, "Token is required", 400)
		return
	}
	if msg := ValidatePassword(req.NewPassword); msg != "" {
		errorResponse(w, msg, 400)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	// Hash token
	tokenHash := tokenHash(req.Token)

	// Find token in database
	var userID, tokenID string
	var used, googleOnly bool
	var expiresAt time.Time
	err := db.Pool.QueryRow(ctx,
		`SELECT t.id, t.user_id, t.used, t.expires_at,
		        (u.google_id IS NOT NULL AND COALESCE(u.password_hash, '') = '')
		   FROM password_reset_tokens t
		   JOIN users u ON u.id = t.user_id
		  WHERE t.token_hash = $1 AND t.used = false AND t.expires_at > NOW()`,
		tokenHash).Scan(&tokenID, &userID, &used, &expiresAt, &googleOnly)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "Invalid or expired reset link", 400)
			return
		}
		zap.L().Error("[AUTH] reset password token lookup failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	// A Google sign-in account has no password and must not get one this way.
	// The link is burned so it cannot be tried again.
	if googleOnly {
		if _, err := db.Pool.Exec(ctx, `UPDATE password_reset_tokens SET used = true WHERE id = $1`, tokenID); err != nil {
			zap.L().Warn("[AUTH] reset password: burn Google-account token", zap.Error(err))
		}
		writeGoogleAccountNoPassword(w)
		return
	}

	// Hash new password
	newHash, err := hashPassword(req.NewPassword)
	if err != nil {
		zap.L().Error("[AUTH] reset password hash failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	// Begin transaction
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		zap.L().Error("[AUTH] reset password tx begin failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	defer tx.Rollback(ctx)

	// Update user password and increment token version. The google_id guard is
	// the same rule as the check above, repeated in the write itself so no race
	// can give a Google sign-in account a password.
	tag, err := tx.Exec(ctx,
		`UPDATE users SET password_hash = $1, updated_at = NOW(), token_version = token_version + 1
		 WHERE id = $2 AND NOT (google_id IS NOT NULL AND COALESCE(password_hash, '') = '')`,
		newHash, userID)
	if err != nil {
		zap.L().Error("[AUTH] reset password user update failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	if tag.RowsAffected() == 0 {
		writeGoogleAccountNoPassword(w)
		return
	}

	// Mark token as used
	_, err = tx.Exec(ctx,
		`UPDATE password_reset_tokens SET used = true WHERE id = $1`,
		tokenID)
	if err != nil {
		zap.L().Error("[AUTH] reset password token update failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	// Revoke every refresh-token family for this user. The token_version bump
	// above invalidates access tokens, but HandleRefresh does not check
	// token_version, so without this a stolen/older refresh token could keep
	// minting fresh access tokens after the reset, defeating the purpose of
	// resetting a compromised account.
	if _, err = tx.Exec(ctx,
		`UPDATE auth_refresh_tokens SET revoked_at = NOW(), updated_at = NOW() WHERE user_id = $1 AND revoked_at IS NULL`,
		userID); err != nil {
		zap.L().Error("[AUTH] reset password refresh-token revoke failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	// Invalidate any other outstanding reset tokens for this user so a second
	// emailed link can't be used after the account is already recovered.
	if _, err = tx.Exec(ctx,
		`UPDATE password_reset_tokens SET used = true WHERE user_id = $1 AND used = false`,
		userID); err != nil {
		zap.L().Error("[AUTH] reset password sibling-token invalidate failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	// Commit transaction
	if err := tx.Commit(ctx); err != nil {
		zap.L().Error("[AUTH] reset password tx commit failed", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	// Invalidate token version cache
	InvalidateTokenVersionCache(userID)

	// Force re-login everywhere by revoking the rows in `sessions`, the table the
	// security settings page reads, so old devices stop appearing signed in after a
	// reset. Access tokens are already dead (the token_version bump above, plus the
	// refresh-family revoke).
	//
	// Errors are logged rather than returned: the password has already been changed
	// and committed, and failing the request now would tell the user their reset did
	// not work when it did.
	if _, err := markSessionsRevoked(ctx, userID, ""); err != nil {
		zap.L().Warn("[AUTH] reset password session revoke failed", zap.Error(err))
	}
	// The reset link proves control of the mailbox. On an account whose address
	// was never verified, also revoke the 2FA device and API credentials that
	// whoever registered it may have set up, and mark the address verified. The
	// new password stays. Logged, not returned: the reset itself has committed.
	if _, err := claimUnverifiedAccount(r.Context(), userID, false, "password_reset"); err != nil {
		zap.L().Warn("[AUTH] reset password: claim unverified account failed", zap.Error(err))
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"message": "Password reset successfully. Please log in.",
	})
}

// HandleMagicLink handles magic link request
func HandleMagicLink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	if req.Email == "" {
		errorResponse(w, "Email is required", 400)
		return
	}

	// Per-email cap, complementing the per-IP limiter this route is wrapped in, so
	// an attacker rotating IPs cannot email-bomb one victim. Over the cap the
	// answer is a real 429 with Retry-After, not "a magic link was sent" with
	// nothing sent.
	if ok, retryAfter := AllowEmailAction(r.Context(), LimitMagicLink, req.Email); !ok {
		WriteEmailRateLimited(w, retryAfter)
		return
	}

	// Always return 200 to prevent email enumeration
	// Process in background
	go func() {
		defer recoverGoroutine("magicLink")
		if db.Pool == nil {
			return
		}
		ctx, cancel := db.WithTimeout(context.Background())
		defer cancel()

		var userID, email, name, avatarURL string
		err := db.Pool.QueryRow(ctx,
			`SELECT id, email, COALESCE(name, ''), COALESCE(avatar_url, '') FROM users WHERE LOWER(email) = $1`,
			req.Email).Scan(&userID, &email, &name, &avatarURL)
		if err != nil {
			// User not found - return
			return
		}

		// Generate magic link token
		token, err := randomToken(32)
		if err != nil {
			zap.L().Error("[AUTH] magic link token generation failed", zap.Error(err))
			return
		}

		// Hash token
		tokenHash := tokenHash(token)

		// Store in database
		_, err = db.Pool.Exec(ctx,
			`INSERT INTO magic_link_tokens (user_id, token_hash, expires_at, created_at)
			 VALUES ($1, $2, NOW() + INTERVAL '15 minutes', NOW())`,
			userID, tokenHash)
		if err != nil {
			zap.L().Error("[AUTH] magic link token insert failed", zap.Error(err))
			return
		}

		// Falling back to BASE_URL matches the verification email above; without it
		// an unset FRONTEND_URL yields a relative URL that is useless in email.
		frontendURL := strings.TrimRight(strings.TrimSpace(os.Getenv("FRONTEND_URL")), "/")
		if frontendURL == "" {
			frontendURL = strings.TrimRight(strings.TrimSpace(os.Getenv("BASE_URL")), "/")
		}
		if frontendURL == "" {
			zap.L().Error("[AUTH] magic link: neither FRONTEND_URL nor BASE_URL set; cannot build a usable link")
			return
		}
		magicURL := buildMagicLinkURL(frontendURL, token)
		if EmailSender != nil {
			if err := EmailSender.SendMagicLink(ctx, req.Email, magicURL); err != nil {
				zap.L().Error("[AUTH] failed to send magic link email",
					zap.Error(err), zap.String("email", req.Email))
			}
		} else if DevTokenLoggingAllowed() {
			zap.L().Warn("[AUTH] email sender not configured: magic link token logged only (development)",
				zap.String("email", req.Email),
				zap.String("token", token))
		} else {
			zap.L().Error("[AUTH] email sender not configured: magic link email NOT sent", zap.String("email", req.Email))
		}
	}()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"message": "If that email exists, a magic link was sent.",
	})
}

// buildMagicLinkURL builds the sign-in URL that goes into the email.
//
// The path must be "/magic-link", not "/auth/magic-link".
//
// The frontend page lives at src/app/(auth)/magic-link/page.tsx, and "(auth)" is a
// Next.js route group: parenthesised directories organise files without
// contributing a URL segment. So the page is served at /magic-link, and
// /auth/magic-link is not a route at all: on Cloudflare Pages, where the dev-only
// /auth/:path* rewrite is disabled, it answered 404. Every magic link we emailed
// led to a dead page, which is why the sign-in link never logged anybody in.
//
// /verify-email in this same file already had it right, which is what made the
// mistake easy to miss by eye.
func buildMagicLinkURL(frontendURL, token string) string {
	return fmt.Sprintf("%s/magic-link?token=%s",
		strings.TrimRight(frontendURL, "/"), url.QueryEscape(token))
}

// magicLinkToken extracts the sign-in token from a verify request, accepting
// either URL shape: /auth/magic-link/verify?token=<token>, which the frontend
// requests, or the token as the last path segment. Accepting both keeps operator
// impersonation links and links already sitting in someone's inbox working.
func magicLinkToken(r *http.Request) string {
	if t := strings.TrimSpace(r.URL.Query().Get("token")); t != "" {
		return t
	}
	t := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/auth/magic-link/"))
	// "verify" is the endpoint name, not a token. Without this, a request that
	// omitted the query parameter would look up the hash of "verify" and report an
	// expired link rather than a missing token.
	if strings.EqualFold(t, "verify") {
		return ""
	}
	// A nested path is not a token either; only the single segment directly after
	// the prefix can be one.
	if strings.Contains(t, "/") {
		return ""
	}
	return t
}

// magicLinkFailure reports a failed magic-link verification.
//
// This endpoint is reached by a browser navigation (the success path ends in an
// http.Redirect), so answering with a bare JSON body dumped raw text onto the
// screen: the visitor clicked a button in an email and got
// `{"error":"Invalid or expired magic link"}` as a page. Send them to the login
// screen with the reason instead; the login page already renders ?error=.
//
// Programmatic callers (fetch/XHR, which do not ask for HTML) still get JSON, so
// the change is invisible to them.
func magicLinkFailure(w http.ResponseWriter, r *http.Request, message string, status int) {
	if !strings.Contains(r.Header.Get("Accept"), "text/html") {
		errorResponse(w, message, status)
		return
	}
	target := defaultRedirectURL() + "/login?error=" + url.QueryEscape(message)
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// HandleMagicLinkVerify handles magic link verification and login
func HandleMagicLinkVerify(w http.ResponseWriter, r *http.Request) {
	token := magicLinkToken(r)
	if token == "" {
		magicLinkFailure(w, r, "Token is required", 400)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	// Hash token
	tokenHash := tokenHash(token)

	// Consume the token atomically. Marking it used in one statement with
	// RETURNING makes exactly one caller win: a SELECT followed by a separate
	// UPDATE would let two concurrent redemptions both pass, and a failed UPDATE
	// would let the login proceed with the token unused.
	// twoFARecoveryConfirmHandler consumes its token the same way.
	//
	// Operator impersonation links (admin_handlers.go) are minted into this same
	// table, so this is what makes an impersonation link one-shot.
	var userID, tokenID, impersonator string
	err := db.Pool.QueryRow(ctx,
		`UPDATE magic_link_tokens
		    SET used = true
		  WHERE token_hash = $1 AND used = false AND expires_at > NOW()
		  RETURNING id, user_id, COALESCE(impersonated_by::text, '')`,
		tokenHash).Scan(&tokenID, &userID, &impersonator)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			magicLinkFailure(w, r, "That sign-in link is invalid or has expired. Request a new one.", 400)
			return
		}
		zap.L().Error("[AUTH] magic link verify lookup failed", zap.Error(err))
		magicLinkFailure(w, r, "Server error", 500)
		return
	}

	// Get user info
	var email, name, avatarURL string
	var emailVerified bool
	err = db.Pool.QueryRow(ctx,
		`SELECT email, COALESCE(name, ''), COALESCE(avatar_url, ''), COALESCE(email_verified, false) FROM users WHERE id = $1`,
		userID).Scan(&email, &name, &avatarURL, &emailVerified)
	if err != nil {
		zap.L().Error("[AUTH] magic link verify user lookup failed", zap.Error(err))
		magicLinkFailure(w, r, "Server error", 500)
		return
	}

	// Refuse blocklisted accounts (defense-in-depth; the token was already
	// consumed above, which is fine: a banned user shouldn't get a session).
	if isEmailBanned(ctx, email) {
		magicLinkFailure(w, r, "This account has been suspended.", 403)
		return
	}

	// Compute the post-login destination (dashboard or onboarding) up front so it
	// can be preserved across the 2FA hop.
	//
	// /dashboard, not "/" + workspaceSlug: a single-segment path that is not a
	// reserved segment is a short code to web/src/lib/shortlink-routes.ts, so the
	// edge would proxy the slug to the redirect origin and a successful sign-in
	// would end on /link/not-found. The dashboard selects the workspace from
	// stored state, the same as after Google sign-in.
	var hasWorkspace bool
	_ = db.Pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM workspaces WHERE owner_id = $1 AND deleted_at IS NULL)`,
		userID).Scan(&hasWorkspace)
	nextPath := "/onboarding"
	if hasWorkspace {
		nextPath = "/dashboard"
	}

	// Operator "sign in as": a marked, 30-minute, non-refreshable session. The
	// operator already passed superadmin + fresh 2FA step-up to mint the link,
	// which is why the TARGET's 2FA challenge does not apply. The session cannot
	// change credentials, billing or delete the account (ImpersonationBlocked).
	if impersonator != "" {
		if err := issueImpersonationSession(ctx, w, userID, impersonator); err != nil {
			zap.L().Error("[AUTH] impersonation session issue failed", zap.Error(err))
			magicLinkFailure(w, r, "Server error", 500)
			return
		}
		zap.L().Warn("[AUTH] impersonation session started", zap.String("operator", impersonator), zap.String("user", userID))
		redirectAfterMagicLink(w, r, nextPath)
		return
	}

	// The link proves control of the mailbox. If the address was never verified,
	// the account may have been registered by someone else, so revoke what they
	// set up before signing the owner in (claimUnverifiedAccount). Never on the
	// impersonation path above: support must not alter the account.
	if !emailVerified {
		if _, cerr := claimUnverifiedAccount(r.Context(), userID, true, "magic_link"); cerr != nil {
			zap.L().Error("[AUTH] magic link: claim unverified account failed", zap.Error(cerr))
			magicLinkFailure(w, r, "Server error", 500)
			return
		}
	}

	// Issue session tokens
	profile := GoogleUser{Email: email, Name: name, Picture: avatarURL}
	// Enforce 2FA before establishing a session (parity with password login).
	if require2FAChallenge(w, r, userID, nextPath) {
		return
	}
	if err := issueSession(r.Context(), w, r, userID, profile); err != nil {
		zap.L().Error("[AUTH] magic link verify session issue failed", zap.Error(err))
		magicLinkFailure(w, r, "Server error", 500)
		return
	}

	// Land on "/?login=success" rather than "/dashboard" directly, matching the
	// Google callback. The middleware turns that into /dashboard once it can see
	// the freshly-set cookie, which avoids a race where the dashboard's own guard
	// reads the request before the Set-Cookie has been applied and bounces the
	// user straight back to /login.
	target := defaultRedirectURL() + "/?login=success"
	if nextPath == "/onboarding" {
		target = defaultRedirectURL() + "/onboarding"
	}
	http.Redirect(w, r, target, http.StatusTemporaryRedirect)
}

// Password hashing schemes:
//
//	v2 (current): bcrypt(base64(HMAC-SHA256(pepper, password))). The HMAC step
//	  bounds the bcrypt input to a fixed 44 bytes, so long passwords do not
//	  overflow bcrypt's 72-byte limit, and the pepper is mixed in as the HMAC
//	  key (stronger than plain concatenation). Stored with a "v2$" prefix.
//	v1 (legacy): bcrypt(password + pepper), no prefix. Still verified for
//	  accounts created before v2; upgraded to v2 on next successful login.
const passwordHashV2Prefix = "v2$"

func passwordPepper() string {
	return strings.TrimSpace(os.Getenv("PASSWORD_PEPPER"))
}

// prehashPassword derives a fixed-length bcrypt input from the password and
// pepper via HMAC-SHA256, keeping bcrypt's input well under its 72-byte cap
// regardless of password length.
func prehashPassword(password string) []byte {
	mac := hmac.New(sha256.New, []byte(passwordPepper()))
	mac.Write([]byte(password))
	return []byte(base64.RawStdEncoding.EncodeToString(mac.Sum(nil)))
}

// hashPassword hashes a password using the current (v2) scheme.
func hashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword(prehashPassword(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return passwordHashV2Prefix + string(hash), nil
}

// comparePassword verifies a plaintext password against a stored hash of either
// scheme (v2 prefixed, or legacy v1).
func comparePassword(hash, password string) error {
	if strings.HasPrefix(hash, passwordHashV2Prefix) {
		return bcrypt.CompareHashAndPassword(
			[]byte(strings.TrimPrefix(hash, passwordHashV2Prefix)), prehashPassword(password))
	}
	// Legacy v1: bcrypt(password + pepper).
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password+passwordPepper()))
}

// PasswordNeedsUpgrade reports whether a stored hash uses the legacy (v1) scheme
// and should be re-hashed to v2 after a successful login.
func PasswordNeedsUpgrade(hash string) bool {
	return hash != "" && !strings.HasPrefix(hash, passwordHashV2Prefix)
}

// HashPasswordPublic is an exported wrapper for use from internal/app.
func HashPasswordPublic(password string) (string, error) { return hashPassword(password) }

// ComparePasswordPublic is an exported wrapper for use from internal/app.
func ComparePasswordPublic(hash, password string) error { return comparePassword(hash, password) }
