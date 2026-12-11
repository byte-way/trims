package auth

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/security"
)

// Per-session revocation
//
// A "session" is one refresh-token family (auth_refresh_tokens.family_id). The
// sessions table, which backs the devices list, stores that family id in its
// token_hash column. Access tokens carry it as the "sid" claim.
//
// Revoking one session must not bump token_version (that signs out every
// device), so RequireAuth instead asks "has this sid been revoked?". The answer
// lives in Redis (security.MarkSessionRevoked / IsSessionRevoked, shared by all
// replicas) and is cached in-process for sessionRevokedCacheTTL so the check is
// not a Redis round-trip per request. Revocations made by this process update
// the local cache immediately; other replicas see them within the TTL.
// Without Redis the check is a no-op and a revoked session's access token lives
// out its remaining (at most 15-minute) lifetime; its refresh path is already
// dead in the database either way.

const sessionRevokedCacheTTL = 15 * time.Second

type sidCacheEntry struct {
	revoked   bool
	expiresAt time.Time
}

var (
	sidCacheMu sync.Mutex
	sidCache   = make(map[string]sidCacheEntry, 1024)
)

// sessionFamilyRevoked reports whether the access token's session was revoked.
func sessionFamilyRevoked(ctx context.Context, sid string) bool {
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return false
	}
	now := time.Now()
	sidCacheMu.Lock()
	e, ok := sidCache[sid]
	sidCacheMu.Unlock()
	if ok && now.Before(e.expiresAt) {
		return e.revoked
	}
	revoked := security.IsSessionRevoked(ctx, sid)
	ttl := sessionRevokedCacheTTL
	if revoked {
		// Revocation is permanent; keep it longer to save lookups.
		ttl = 15 * time.Minute
	}
	sidCacheMu.Lock()
	if len(sidCache) > 50000 {
		for k, v := range sidCache {
			if now.After(v.expiresAt) {
				delete(sidCache, k)
			}
		}
	}
	sidCache[sid] = sidCacheEntry{revoked: revoked, expiresAt: now.Add(ttl)}
	sidCacheMu.Unlock()
	return revoked
}

func markSIDRevokedLocal(sid string) {
	if sid == "" {
		return
	}
	sidCacheMu.Lock()
	sidCache[sid] = sidCacheEntry{revoked: true, expiresAt: time.Now().Add(15 * time.Minute)}
	sidCacheMu.Unlock()
}

// RevokeSessionFamily signs one device out: revokes its refresh tokens, marks
// its sessions row revoked and flags the family so its current access token is
// refused by RequireAuth.
func RevokeSessionFamily(ctx context.Context, userID, familyID string) error {
	familyID = strings.TrimSpace(familyID)
	if db.Pool == nil || familyID == "" || strings.TrimSpace(userID) == "" {
		return nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	if _, err := db.Pool.Exec(dbCtx,
		`UPDATE auth_refresh_tokens SET revoked_at = NOW(), updated_at = NOW()
		  WHERE user_id = $1 AND family_id = $2 AND revoked_at IS NULL`,
		userID, familyID); err != nil {
		return err
	}
	if _, err := db.Pool.Exec(dbCtx,
		`UPDATE sessions SET revoked_at = NOW()
		  WHERE user_id = $1 AND token_hash = $2 AND revoked_at IS NULL`,
		userID, familyID); err != nil {
		zap.L().Warn("[AUTH] mark session row revoked failed", zap.Error(err))
	}
	markSIDRevokedLocal(familyID)
	_ = security.MarkSessionRevoked(ctx, familyID)
	return nil
}

// markSessionsRevoked marks every live sessions row of the user revoked except
// the one whose family is keep ("" = all), flags each family as revoked, and
// returns how many rows it changed.
func markSessionsRevoked(ctx context.Context, userID, keep string) (int, error) {
	if db.Pool == nil || strings.TrimSpace(userID) == "" {
		return 0, nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	rows, err := db.Pool.Query(dbCtx,
		`UPDATE sessions SET revoked_at = NOW()
		  WHERE user_id = $1 AND revoked_at IS NULL AND ($2 = '' OR token_hash <> $2)
		  RETURNING token_hash`,
		userID, keep)
	if err != nil {
		return 0, err
	}
	var fams []string
	for rows.Next() {
		var f string
		if rows.Scan(&f) == nil && f != "" {
			fams = append(fams, f)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, f := range fams {
		markSIDRevokedLocal(f)
		_ = security.MarkSessionRevoked(ctx, f)
	}
	return len(fams), nil
}

// "Last active" tracking

const sessionActivityThrottle = 5 * time.Minute

var (
	activityMu   sync.Mutex
	activityLast = make(map[string]time.Time, 1024)
)

// touchSessionActivity updates sessions.last_active_at for a family at most
// once per sessionActivityThrottle per process. Runs detached so a slow write
// never delays the refresh response.
func touchSessionActivity(ctx context.Context, familyID string) {
	if familyID == "" || db.Pool == nil {
		return
	}
	now := time.Now()
	activityMu.Lock()
	if last, ok := activityLast[familyID]; ok && now.Sub(last) < sessionActivityThrottle {
		activityMu.Unlock()
		return
	}
	activityLast[familyID] = now
	if len(activityLast) > 50000 {
		for k, v := range activityLast {
			if now.Sub(v) > sessionActivityThrottle {
				delete(activityLast, k)
			}
		}
	}
	activityMu.Unlock()
	go func() {
		defer func() { _ = recover() }()
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		security.UpdateSessionActivity(bg, familyID)
	}()
}

// OAuth failure redirects

// Error codes appended as ?error=<code> to the frontend /login page when Google
// sign-in fails. The login page maps them to messages.
const (
	OAuthErrState           = "oauth_state"
	OAuthErrFailed          = "oauth_failed"
	OAuthErrEmailUnverified = "email_unverified"
	OAuthErrBanned          = "account_banned"
	OAuthErrAccountDeleted  = "account_deleted"
)

// ErrAccountDeleted is returned by upsertUser when the only account matching a
// Google sign-in is soft-deleted; the callback maps it to account_deleted.
var ErrAccountDeleted = errors.New("account deleted")

// RevokeAllUserSessions signs userID out everywhere: bumps users.token_version
// (kills every access token), revokes every refresh token and marks every
// sessions row revoked (also flagged in Redis so RequireAuth refuses the
// session ids at once). Same path as password reset and operator sign-out.
func RevokeAllUserSessions(ctx context.Context, userID string) error {
	if db.Pool == nil || strings.TrimSpace(userID) == "" {
		return nil
	}
	return revokeUserSessions(ctx, userID)
}

// oauthLoginErrorURL is where a failed Google sign-in sends the browser.
func oauthLoginErrorURL(code string) string {
	return defaultRedirectURL() + "/login?error=" + url.QueryEscape(code)
}

// oauthFailureRedirect sends a failed Google callback back into the app. A
// plain-text http.Error would render as a bare error page on the API domain
// with no way back.
func oauthFailureRedirect(w http.ResponseWriter, r *http.Request, code string) {
	clearOAuthCookies(w, "oauth_state", "oauth_state_bind", "oauth_redirect", oauthNextCookie)
	http.Redirect(w, r, oauthLoginErrorURL(code), http.StatusTemporaryRedirect)
}

// Password policy

// ValidatePassword applies the account password rule the sign-up form shows:
// 8-128 characters with at least one uppercase letter, one lowercase letter,
// one number and one symbol. Returns "" when the password is acceptable,
// otherwise a message suitable for the user. Used by registration, password
// reset and change-password so the three cannot drift apart.
func ValidatePassword(pw string) string {
	if len(pw) < 8 {
		return "Password must be at least 8 characters"
	}
	if len(pw) > 128 {
		return "Password must be 128 characters or fewer"
	}
	var upper, lower, digit, symbol bool
	for _, c := range pw {
		switch {
		case c >= 'A' && c <= 'Z':
			upper = true
		case c >= 'a' && c <= 'z':
			lower = true
		case c >= '0' && c <= '9':
			digit = true
		default:
			// Same as the sign-up form's /[^a-zA-Z0-9]/: anything that is not an
			// ASCII letter or digit counts as a symbol.
			symbol = true
		}
	}
	if !upper || !lower || !digit || !symbol {
		return "Password must include an uppercase letter, a lowercase letter, a number and a symbol"
	}
	return ""
}
