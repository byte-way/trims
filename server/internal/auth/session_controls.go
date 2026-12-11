package auth

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/db"
)

// SessionFamilyFor returns the refresh-token family of the caller's current
// session, but only when that family belongs to userID. "" when there is none.
//
// The family is the durable identity of one signed-in device: it survives
// access-token rotation, unlike the access token's JTI. Anything that must be
// scoped to "this browser, not every browser of this user" (admin step-up) keys
// on it.
func SessionFamilyFor(ctx context.Context, r *http.Request, userID string) string {
	if db.Pool == nil || r == nil || strings.TrimSpace(userID) == "" {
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
		`SELECT family_id FROM auth_refresh_tokens
		  WHERE token_hash = $1 AND user_id = $2 AND revoked_at IS NULL AND expires_at > NOW()
		  ORDER BY issued_at DESC LIMIT 1`,
		tokenHash(c.Value), userID).Scan(&fam)
	return fam
}

// RevokeOtherSessions signs userID out of every device except the caller's
// current one, and immediately re-issues the caller's access token so the
// current browser keeps working.
//
// Used when the account's security posture changes (2FA turned on, operator
// role granted). Without it, a session opened before 2FA existed, possibly by
// someone who only had the password, stayed valid afterwards and passed every
// "is 2FA enabled on this account" check.
func RevokeOtherSessions(ctx context.Context, w http.ResponseWriter, r *http.Request, userID string) error {
	_, err := RevokeOtherSessionsCount(ctx, w, r, userID)
	return err
}

// RevokeOtherSessionsCount is RevokeOtherSessions that also reports how many
// other devices (sessions rows) were signed out. Backs
// POST /api/auth/sessions/revoke-others.
func RevokeOtherSessionsCount(ctx context.Context, w http.ResponseWriter, r *http.Request, userID string) (int, error) {
	if db.Pool == nil || strings.TrimSpace(userID) == "" {
		return 0, nil
	}
	keep := SessionFamilyFor(ctx, r, userID)
	if err := revokeAllExcept(ctx, userID, keep); err != nil {
		return 0, err
	}
	n, err := markSessionsRevoked(ctx, userID, keep)
	if err != nil {
		zap.L().Warn("[AUTH] mark other sessions revoked failed", zap.Error(err))
	}
	if w != nil && keep != "" {
		if err := issueAccessTokenForSession(ctx, w, userID, GoogleUser{}, keep); err != nil {
			zap.L().Warn("[AUTH] re-issue access token after revoking other sessions", zap.Error(err))
		}
	}
	return n, nil
}

// revokeAllExcept bumps token_version and revokes every refresh family of the
// user except keep ("" = revoke all).
func revokeAllExcept(ctx context.Context, userID, keep string) error {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	tx, err := db.Pool.Begin(dbCtx)
	if err != nil {
		return err
	}
	defer tx.Rollback(dbCtx)
	// Bumping the version kills every outstanding access token, including the
	// caller's; the caller gets a fresh one below.
	if _, err := tx.Exec(dbCtx, `UPDATE users SET token_version = token_version + 1, updated_at = NOW() WHERE id = $1`, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(dbCtx,
		`UPDATE auth_refresh_tokens SET revoked_at = NOW(), updated_at = NOW()
		  WHERE user_id = $1 AND revoked_at IS NULL AND ($2 = '' OR family_id <> $2)`,
		userID, keep); err != nil {
		return err
	}
	if err := tx.Commit(dbCtx); err != nil {
		return err
	}
	InvalidateTokenVersionCache(userID)
	return nil
}

// revokeFamilyByRefreshCookie revokes the session family the request's
// refresh_token cookie belongs to, whoever it belongs to. Used by logout when the
// access token has already expired, so "Log out" really ends the session on the
// server instead of only deleting the browser's cookies.
func revokeFamilyByRefreshCookie(ctx context.Context, r *http.Request) {
	if db.Pool == nil || r == nil {
		return
	}
	c, err := r.Cookie("refresh_token")
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var userID, familyID string
	if err := db.Pool.QueryRow(dbCtx,
		`SELECT user_id::text, family_id FROM auth_refresh_tokens WHERE token_hash = $1 LIMIT 1`,
		tokenHash(c.Value)).Scan(&userID, &familyID); err != nil || familyID == "" {
		return
	}
	if err := RevokeSessionFamily(ctx, userID, familyID); err != nil {
		zap.L().Warn("[AUTH] revoke session family on logout failed", zap.Error(err))
	}
}

// impersonationTTL bounds an operator's "sign in as" session. There is no
// refresh token, so it ends.
const impersonationTTL = 30 * time.Minute

// issueImpersonationSession signs the browser in as userID on behalf of
// operatorID: a short access token carrying the imp claim, and no refresh
// token. Any refresh cookie already in the browser is expired, so the session
// cannot be extended into the operator's own (or anyone's) session.
func issueImpersonationSession(ctx context.Context, w http.ResponseWriter, userID, operatorID string) error {
	version, err := CurrentUserTokenVersion(ctx, userID)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	claims := Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        randomID(),
			Subject:   userID,
			Audience:  jwt.ClaimStrings{jwtAudience()},
			Issuer:    jwtIssuer(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(impersonationTTL)),
		},
		TokenVersion: version,
		Impersonator: operatorID,
	}
	raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(JWTSecret())
	if err != nil {
		return err
	}
	http.SetCookie(w, authTokenCookie(raw, int(impersonationTTL.Seconds())))
	http.SetCookie(w, refreshTokenCookie("", -1))
	return nil
}

// redirectAfterMagicLink sends the browser to the same landing page the normal
// magic-link sign-in uses.
func redirectAfterMagicLink(w http.ResponseWriter, r *http.Request, nextPath string) {
	target := defaultRedirectURL() + "/?login=success"
	if nextPath == "/onboarding" {
		target = defaultRedirectURL() + "/onboarding"
	}
	http.Redirect(w, r, target, http.StatusTemporaryRedirect)
}
