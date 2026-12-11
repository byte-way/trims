package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/apiquota"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
)

var (
	jwtSecret     []byte
	jwtSecretOnce sync.Once
)

type Claims struct {
	jwt.RegisteredClaims
	Email        string `json:"email,omitempty"`
	Name         string `json:"name,omitempty"`
	Picture      string `json:"picture,omitempty"`
	TokenVersion int64  `json:"tv"`
	// Impersonator is the operator's user id on a session minted by the operator
	// console's "sign in as". Absent on every real session.
	Impersonator string `json:"imp,omitempty"`
	// SessionID is the refresh-token family (sessions.token_hash) this access
	// token was minted for. RequireAuth uses it to reject the token as soon as
	// that one session is revoked, without bumping token_version (which would
	// sign out every other device too). Empty on older tokens and on
	// impersonation tokens; those skip the per-session check.
	SessionID string `json:"sid,omitempty"`
}

type contextKey string

const (
	UserIDKey      contextKey = "userID"
	WorkspaceIDKey contextKey = "workspaceID"
	JTIKey         contextKey = "jti"
	TokenVerKey    contextKey = "tokenVersion"
	// AuthMethodKey records how the caller authenticated, so a handler can demand
	// an interactive session rather than any valid credential.
	AuthMethodKey contextKey = "authMethod"
	// ImpersonatorKey holds the operator id on an impersonation session.
	ImpersonatorKey contextKey = "impersonator"
)

// Auth method values stored under AuthMethodKey.
const (
	AuthMethodSession = "session" // JWT cookie or JWT bearer
	AuthMethodAPIKey  = "api_key" // trims_… API key
)

// IsSessionAuth reports whether the caller authenticated with an interactive
// session rather than a long-lived API key.
//
// The operator console requires this. ScopeAllowsRequest grants an "admin"-scoped
// key access to every path, so without this check an API key belonging to an
// operator was a complete read credential for the console: every user's email,
// the revenue screen and the audit log, with no proof of 2FA possession at
// request time. API keys live in CI config and shell history; a console session
// does not.
func IsSessionAuth(ctx context.Context) bool {
	m, _ := ctx.Value(AuthMethodKey).(string)
	return m == AuthMethodSession
}

func jwtIssuer() string {
	if v := strings.TrimSpace(os.Getenv("JWT_ISSUER")); v != "" {
		return v
	}
	return "trims"
}

func jwtAudience() string {
	if v := strings.TrimSpace(os.Getenv("JWT_AUDIENCE")); v != "" {
		return v
	}
	return "trims-api"
}

// minJWTSecretLen is the minimum accepted length (bytes) for JWT_SECRET. A
// shorter secret is brute-forceable offline from a single captured token.
const minJWTSecretLen = 32

// JWTSecret returns the cached JWT signing key. Loaded once from JWT_SECRET.
//
// Fail-closed: it panics rather than ever returning a nil/empty key. This
// matters because sync.Once marks itself done *before* the loader runs, so if
// the loader panicked, a naive implementation would leave jwtSecret nil and
// every subsequent call would sign/verify with an empty HMAC key,
// i.e. trivial token forgery for any user ID. The post-Do length check below
// guarantees we re-panic (deny) instead.
func JWTSecret() []byte {
	jwtSecretOnce.Do(loadJWTSecret)
	if len(jwtSecret) < minJWTSecretLen {
		panic("[AUTH] FATAL: JWT signing key not initialized")
	}
	return jwtSecret
}

func loadJWTSecret() {
	s := os.Getenv("JWT_SECRET")
	if len(s) < minJWTSecretLen {
		panic(fmt.Sprintf("[AUTH] FATAL: JWT_SECRET must be set and at least %d bytes", minJWTSecretLen))
	}
	jwtSecret = []byte(s)
}

func ParseAccessToken(raw string) (*Claims, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, fmt.Errorf("empty token")
	}
	claims := &Claims{}
	parser := jwt.NewParser(
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithLeeway(30*time.Second),
		jwt.WithIssuer(jwtIssuer()),
		jwt.WithAudience(jwtAudience()),
		jwt.WithIssuedAt(),
		// Without this, jwt/v5 treats a *missing* exp as valid: a token with no
		// expiry would never expire. All minted tokens set exp, so requiring it
		// here rejects malformed/forged tokens that omit it.
		jwt.WithExpirationRequired(),
	)
	token, err := parser.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		return JWTSecret(), nil
	})
	if err != nil || token == nil || !token.Valid {
		return nil, fmt.Errorf("invalid token: %w", err)
	}
	if claims.Subject == "" || claims.ID == "" {
		return nil, errors.New("invalid token claims")
	}
	return claims, nil
}

// Token version cache
//
// RequireAuth calls CurrentUserTokenVersion on every authenticated request.
// Under load this becomes a hot DB query.  We cache the version for a short
// TTL (30 s) so that revocation propagates within half a minute while
// eliminating the per-request DB round-trip for the vast majority of requests.
//
// The cache is conservative:
//   - TTL is short (30 s) so revoked tokens are blocked quickly.
//   - On logout / token rotation the entry is explicitly invalidated.
//   - Cache misses fall through to the DB, so correctness is preserved.

type tokenVersionEntry struct {
	version   int64
	expiresAt time.Time
}

var (
	tvCacheMu sync.RWMutex
	tvCache   = make(map[string]tokenVersionEntry, 1024)
)

// tokenVersionCacheTTL bounds how long a stale token version can live in the
// local cache. Overridable via AUTH_TOKEN_VERSION_CACHE_TTL_SECONDS. Even with
// pub/sub invalidation (below) this is the backstop for nodes that missed a
// message (e.g. a Redis blip), so keep it modest.
var tokenVersionCacheTTL = func() time.Duration {
	if v := strings.TrimSpace(os.Getenv("AUTH_TOKEN_VERSION_CACHE_TTL_SECONDS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return 30 * time.Second
}()

// tokenVersionInvalidationChannel carries user IDs whose cached token version
// must be dropped. Publishing on revocation (logout, password change, ban)
// makes the change take effect on every replica immediately instead of after
// the local TTL: closing the multi-replica revocation window.
const tokenVersionInvalidationChannel = "trims:auth:tv:invalidate"

var invalidationSubOnce sync.Once

func init() {
	go tokenVersionCacheEvictionLoop()
}

// ensureInvalidationSubscriber lazily starts the Redis subscriber the first
// time the auth path runs on a node that has Redis. It is a no-op without
// Redis, which leaves the local cache and its TTL.
func ensureInvalidationSubscriber() {
	if cache.Client == nil {
		return
	}
	invalidationSubOnce.Do(func() { go runInvalidationSubscriber() })
}

func runInvalidationSubscriber() {
	defer func() {
		if r := recover(); r != nil {
			zap.L().Error("[AUTH] token-version invalidation subscriber panicked", zap.Any("recover", r))
		}
	}()
	client := cache.Client
	if client == nil {
		return
	}
	sub := client.Subscribe(context.Background(), tokenVersionInvalidationChannel)
	defer func() { _ = sub.Close() }()
	// go-redis's Channel() transparently reconnects on transient errors.
	for msg := range sub.Channel() {
		uid := strings.TrimSpace(msg.Payload)
		if uid == "" {
			continue
		}
		tvCacheMu.Lock()
		delete(tvCache, uid)
		tvCacheMu.Unlock()
	}
}

func tokenVersionCacheEvictionLoop() {
	ticker := time.NewTicker(tokenVersionCacheTTL)
	defer ticker.Stop()
	for range ticker.C {
		now := time.Now()
		tvCacheMu.Lock()
		for uid, e := range tvCache {
			if now.After(e.expiresAt) {
				delete(tvCache, uid)
			}
		}
		tvCacheMu.Unlock()
	}
}

// InvalidateTokenVersionCache removes a user's cached token version.
// Call this immediately after revoking sessions (logout, password change).
func InvalidateTokenVersionCache(userID string) {
	if userID == "" {
		return
	}
	tvCacheMu.Lock()
	delete(tvCache, userID)
	tvCacheMu.Unlock()

	// Propagate to other replicas so revocation is fleet-wide immediately.
	// Best-effort: a failed publish only means peers fall back to their TTL.
	if cache.Client != nil {
		ensureInvalidationSubscriber()
		go func(uid string) {
			defer func() { _ = recover() }()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = cache.Client.Publish(ctx, tokenVersionInvalidationChannel, uid).Err()
		}(userID)
	}
}

// SessionStillValid applies the checks RequireAuth runs after a token's signature:
// the user's token_version must still match and the session family must not be
// revoked. It exists for handlers that parse a token themselves: the WebSocket
// upgrade did, and so kept streaming to a signed-out or revoked session until the
// access token expired.
//
// Like RequireAuth, any lookup failure counts as "not valid". The error return is
// kept so a caller can tell a retryable failure apart once the lookup reports one.
func SessionStillValid(ctx context.Context, claims *Claims) (bool, error) {
	if claims == nil {
		return false, nil
	}
	version, err := CurrentUserTokenVersion(ctx, claims.Subject)
	if err != nil || version != claims.TokenVersion {
		return false, nil
	}
	if sessionFamilyRevoked(ctx, claims.SessionID) {
		return false, nil
	}
	if claims.Impersonator != "" {
		ok, err := impersonatorStillAllowed(ctx, claims.Impersonator)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

// impersonatorStillAllowed reports whether the operator behind a "sign in as"
// token may still use it: a superadmin with 2FA whose email is not banned.
//
// The token carries the TARGET's token_version and no session id, so demoting,
// banning or signing out the operator did not end it; it ran its full 30
// minutes. Impersonation is rare, so this is one indexed lookup per request on
// those sessions only.
func impersonatorStillAllowed(ctx context.Context, operatorID string) (bool, error) {
	if db.Pool == nil {
		return false, errors.New("db unavailable")
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var ok bool
	err := db.Pool.QueryRow(dbCtx, `
		SELECT COALESCE(u.platform_role, '') = 'superadmin' AND COALESCE(u.totp_enabled, false)
		  FROM users u
		 WHERE u.id = $1
		   AND NOT EXISTS (SELECT 1 FROM banned_emails b WHERE lower(b.email) = lower(u.email))`,
		operatorID).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return ok, nil
}

// CurrentUserTokenVersion returns the current token_version for userID.
// Results are cached for tokenVersionCacheTTL to reduce DB load.
func CurrentUserTokenVersion(ctx context.Context, userID string) (int64, error) {
	if db.Pool == nil {
		return 0, errors.New("db unavailable")
	}
	// Start the cross-replica invalidation subscriber on any node that serves
	// auth, not only nodes that call InvalidateTokenVersionCache.
	ensureInvalidationSubscriber()

	now := time.Now()
	tvCacheMu.RLock()
	entry, ok := tvCache[userID]
	tvCacheMu.RUnlock()
	if ok && now.Before(entry.expiresAt) {
		return entry.version, nil
	}

	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var version int64
	// Defense-in-depth: also fail closed if the account's email is blocklisted.
	// The ban/delete flows already bump token_version (which invalidates JWTs),
	// but this guards any future path that blocklists an email without bumping.
	// lower(b.email) is used on both sides so comparison is case-insensitive
	// regardless of how the row was stored.
	err := db.Pool.QueryRow(dbCtx, `
		SELECT u.token_version FROM users u
		WHERE u.id = $1
		  AND NOT EXISTS (SELECT 1 FROM banned_emails b WHERE lower(b.email) = lower(u.email))`,
		userID).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errors.New("user not found")
	}
	if err != nil {
		return 0, err
	}
	if version <= 0 {
		version = 1
	}

	tvCacheMu.Lock()
	tvCache[userID] = tokenVersionEntry{version: version, expiresAt: now.Add(tokenVersionCacheTTL)}
	tvCacheMu.Unlock()

	return version, nil
}

// API-key scope enforcement.
//
// Scope vocabulary (matches the dashboard key-creation UI):
//   read:links, write:links, read:analytics, read:team, write:team, admin
// `admin` (or `*` / `full`) grants everything. A write requires the resource's
// write scope; a read is satisfied by that resource's read or write scope.
//
// Design notes:
//   - Only API-key requests are scoped; cookie/JWT dashboard sessions are not.
//   - Default deny. Anything outside the mapped vocabulary (billing, API keys,
//     security/sessions, domains, account export, and so on) requires a full
//     (admin) key for reads and writes alike, so a "read:team" key cannot GET
//     the full data export, list API keys or read active sessions.

func scopeListHas(scopes []string, want string) bool {
	for _, s := range scopes {
		if strings.EqualFold(strings.TrimSpace(s), want) {
			return true
		}
	}
	return false
}

// apiResourceForPath maps a request path to a scope "resource" bucket by parsing
// the first path segment after the API prefix.
//
// It does not use substring matching. strings.Contains would bucket
// `/anything/links/...` as "links", and a prefix match on "/api/v1" would
// collapse the whole public developer API into "links", so a "write:links" key
// would authorize writes to any future /api/v1/* route (billing, tokens,
// domains).
func apiResourceForPath(path string) string {
	p := strings.ToLower(strings.TrimSpace(path))
	// Strip a query string if one slipped in.
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	for _, pre := range []string{"/api/v1/", "/api/v1", "/api/"} {
		if strings.HasPrefix(p, pre) {
			p = strings.TrimPrefix(p, pre)
			break
		}
	}
	p = strings.TrimPrefix(p, "/")
	seg := p
	if i := strings.IndexByte(seg, '/'); i >= 0 {
		seg = seg[:i]
	}
	switch seg {
	case "links", "shorten":
		return "links"
	case "analytics", "analytics-export":
		return "analytics"
	case "team", "members", "invitations", "invites", "invite", "invitation":
		return "team"
	case "track", "customers", "conversions":
		// Conversion ingestion and reads. These fell to the default-deny branch, so
		// the curl the Customers page printed could only ever work with an admin key.
		return "conversions"
	default:
		return ""
	}
}

// APITokenResolver resolves a developer token (the api_tokens table, which is what
// the dashboard's "Create an API token" page issues). Set by main, because the
// apitokens package imports this one. Scopes are the dot form ("conversions.write").
//
// Without it, RequireAuth only knew the legacy api_keys table, so every token a user
// could create was rejected with 401 on /api/track/*.
var APITokenResolver func(ctx context.Context, raw string) (userID, workspaceID string, scopes []string, ok bool)

// APIKeyLimits resolves the developer-API allowance for a key's creator. main
// sets it to the resolver /api/v1 meters with (saas imports this package, so it
// cannot be called directly). Nil disables metering, for tests and the first
// moments of startup.
var APIKeyLimits func(ctx context.Context, userID string) apiquota.Limits

// meterAPIKeyRequest counts an API-key request on a dashboard /api/* route
// against the workspace's developer-API quota, exactly as /api/v1 does, and
// answers 429 when the minute rate or the month's allowance is spent.
//
// Keys and tokens are accepted on these routes, but only /api/v1 was metered,
// so calling /api/links instead of /api/v1/links skipped the paid monthly
// quota. Signed-in sessions are not metered here.
func meterAPIKeyRequest(w http.ResponseWriter, r *http.Request, userID, workspaceID string) bool {
	if APIKeyLimits == nil || strings.TrimSpace(workspaceID) == "" {
		return true
	}
	d := apiquota.Check(r.Context(), workspaceID, APIKeyLimits(r.Context(), userID))
	h := w.Header()
	h.Set("X-RateLimit-Limit", strconv.Itoa(d.RateLimit))
	h.Set("X-RateLimit-Remaining", strconv.Itoa(d.RateRemaining))
	h.Set("X-RateLimit-Reset", strconv.FormatInt(d.RateResetUnix, 10))
	h.Set("X-RateLimit-Quota-Limit", strconv.Itoa(d.QuotaLimit))
	h.Set("X-RateLimit-Quota-Remaining", strconv.Itoa(d.QuotaRemaining))
	h.Set("X-RateLimit-Quota-Reset", strconv.FormatInt(d.QuotaResetUnix, 10))
	switch d.Outcome {
	case apiquota.RateExceeded:
		h.Set("Retry-After", strconv.Itoa(d.RetryAfter))
		writeJSONStatus(w, http.StatusTooManyRequests, map[string]any{
			"error": "Too many requests. Slow down and retry shortly.", "code": "rate_limit_exceeded",
			"retryAfter": d.RetryAfter, "limit": d.RateLimit,
		})
		return false
	case apiquota.QuotaExceeded:
		h.Set("Retry-After", strconv.Itoa(d.RetryAfter))
		writeJSONStatus(w, http.StatusTooManyRequests, map[string]any{
			"error": "Monthly API quota exhausted for this workspace.", "code": "quota_exceeded",
			"quota": d.QuotaLimit, "used": d.QuotaUsed,
			"resetsAt":  time.Unix(d.QuotaResetUnix, 0).UTC().Format(time.RFC3339),
			"upgradeTo": "Upgrade the workspace plan to raise this limit.",
		})
		return false
	}
	return true
}

func writeJSONStatus(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// TokenScopeAllowsRequest is ScopeAllowsRequest for dot-form developer-token scopes.
// Deny by default, exactly like the colon-form check.
func TokenScopeAllowsRequest(scopes []string, method, path string) bool {
	if method == http.MethodOptions {
		return true
	}
	if scopeListHas(scopes, "*") {
		return true
	}
	write := method != http.MethodGet && method != http.MethodHead
	rw := func(resource string) bool {
		if write {
			return scopeListHas(scopes, resource+".write")
		}
		return scopeListHas(scopes, resource+".read") || scopeListHas(scopes, resource+".write")
	}
	switch apiResourceForPath(path) {
	case "links":
		return rw("links")
	case "analytics":
		return !write && scopeListHas(scopes, "analytics.read")
	case "team":
		return rw("team")
	case "conversions":
		return rw("conversions")
	default:
		return false
	}
}

// ScopeAllowsRequest reports whether an API key with the given scopes may
// perform (method, path).
func ScopeAllowsRequest(scopes []string, method, path string) bool {
	if method == http.MethodOptions {
		return true // CORS preflight carries no credentials/side effects
	}
	if scopeListHas(scopes, "admin") || scopeListHas(scopes, "*") || scopeListHas(scopes, "full") {
		return true
	}
	write := method != http.MethodGet && method != http.MethodHead
	switch apiResourceForPath(path) {
	case "links":
		if write {
			return scopeListHas(scopes, "write:links")
		}
		return scopeListHas(scopes, "read:links") || scopeListHas(scopes, "write:links")
	case "analytics":
		// Analytics is read-only in the vocabulary; writes need an admin key.
		return !write && scopeListHas(scopes, "read:analytics")
	case "team":
		if write {
			return scopeListHas(scopes, "write:team")
		}
		return scopeListHas(scopes, "read:team") || scopeListHas(scopes, "write:team")
	case "conversions":
		if write {
			return scopeListHas(scopes, "write:conversions")
		}
		return scopeListHas(scopes, "read:conversions") || scopeListHas(scopes, "write:conversions")
	default:
		// Default-deny: resources outside the vocabulary (billing, API keys,
		// security/sessions, domains, account export, ...) require a full (admin)
		// key for both reads and writes.
		return false
	}
}

// setPrivateAuthCacheHeaders marks a response as per-user and never cacheable by
// any shared cache/CDN. Applied to every authenticated response, including the
// OptionalAuth path, where the presence of a credential itself changes the body.
//   - "private" tells shared caches not to store it.
//   - CDN-Cache-Control / Cloudflare-CDN-Cache-Control are the CDN-layer
//     directives Cloudflare honors independently of browser Cache-Control.
//   - Vary: Cookie + Vary: Authorization ensure responses are never shared
//     across sessions or across differing credentials.
func setPrivateAuthCacheHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, no-store, no-cache, must-revalidate, proxy-revalidate")
	w.Header().Set("CDN-Cache-Control", "no-store")
	w.Header().Set("Cloudflare-CDN-Cache-Control", "no-store")
	w.Header().Add("Vary", "Cookie")
	w.Header().Add("Vary", "Authorization")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
}

// parseBearer extracts a bearer token, treating the scheme name
// case-insensitively per RFC 7235 (so "bearer x" works like "Bearer x").
func parseBearer(authHeader string) (string, bool) {
	const scheme = "bearer "
	if len(authHeader) >= len(scheme) && strings.EqualFold(authHeader[:len(scheme)], scheme) {
		return strings.TrimSpace(authHeader[len(scheme):]), true
	}
	return "", false
}

// RequireAuth blocks requests without a valid JWT cookie or Bearer token.
func RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setPrivateAuthCacheHeaders(w)

		var tokenStr string

		// Try Authorization: Bearer header first (scheme is case-insensitive).
		bearer, hasBearer := parseBearer(r.Header.Get("Authorization"))
		if hasBearer && strings.HasPrefix(bearer, "trims_") {
			// API key authentication
			rawKey := bearer
			hash := sha256.Sum256([]byte(rawKey))
			hashHex := hex.EncodeToString(hash[:])

			if db.Pool == nil {
				errorResponse(w, "Unauthorized", http.StatusUnauthorized)
				return
			}

			var userID, workspaceID string
			var scopes []string
			// Join users + banned_emails so a banned or suspended account's API key
			// stops working immediately. COALESCE(workspace_id) so a NULL column doesn't
			// Scan-error into a misleading 401. lower(b.email) on both sides for
			// case-insensitivity.
			dbCtx, cancel := db.WithTimeout(r.Context())
			// Offboarding: the key works only while its workspace is live
			// and its creator still owns or belongs to it, the same rule
			// apitokens.Resolve applies to developer tokens. Without it a removed
			// member's key kept working on every route that trusts the key's
			// workspace.
			//
			// A deleted account keeps its (anonymised) users row, and deletion does
			// not touch api_keys, so the email pattern is what stops its keys.
			err := db.Pool.QueryRow(dbCtx,
				`SELECT ak.user_id, COALESCE(ak.workspace_id::text, ''), COALESCE(ak.scopes, '{}') FROM api_keys ak
				 JOIN users u ON u.id = ak.user_id
				 JOIN workspaces w ON w.id = ak.workspace_id AND w.deleted_at IS NULL
				 WHERE ak.key_hash = $1 AND ak.revoked_at IS NULL
				   AND (ak.expires_at IS NULL OR ak.expires_at > NOW())
				   AND u.email NOT LIKE 'deleted+%@deleted.trims.local'
				   AND NOT EXISTS (SELECT 1 FROM banned_emails b WHERE lower(b.email) = lower(u.email))
				   AND (w.owner_id = ak.user_id OR EXISTS (
				         SELECT 1 FROM workspace_members wm
				          WHERE wm.workspace_id = ak.workspace_id AND wm.user_id = ak.user_id))`,
				hashHex,
			).Scan(&userID, &workspaceID, &scopes)
			cancel()

			if err != nil {
				// Not a legacy key: try a developer token (api_tokens).
				if APITokenResolver != nil {
					if uid, ws, tokScopes, ok := APITokenResolver(r.Context(), rawKey); ok {
						if !TokenScopeAllowsRequest(tokScopes, r.Method, r.URL.Path) {
							errorResponse(w, "This API token does not have permission for this operation", http.StatusForbidden)
							return
						}
						if !meterAPIKeyRequest(w, r, uid, ws) {
							return
						}
						ctx := context.WithValue(r.Context(), UserIDKey, uid)
						ctx = context.WithValue(ctx, WorkspaceIDKey, ws)
						ctx = context.WithValue(ctx, AuthMethodKey, AuthMethodAPIKey)
						next.ServeHTTP(w, r.WithContext(ctx))
						return
					}
				}
				errorResponse(w, "Unauthorized", http.StatusUnauthorized)
				return
			}

			// Enforce the key's scopes, so a read-only key cannot write or delete.
			// Cookie/JWT (dashboard) sessions are not scoped; only API keys are.
			if !ScopeAllowsRequest(scopes, r.Method, r.URL.Path) {
				errorResponse(w, "This API key does not have permission for this operation", http.StatusForbidden)
				return
			}
			if !meterAPIKeyRequest(w, r, userID, workspaceID) {
				return
			}

			// Refresh last_used_at at most once/minute per key (the SQL predicate
			// throttles writes so a busy key doesn't hammer one hot row on every
			// request). Detached goroutine, so it must recover and nil-guard:
			// a panic here is not caught by net/http and would crash the process.
			go func() {
				defer func() { _ = recover() }()
				if db.Pool == nil {
					return
				}
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_, _ = db.Pool.Exec(ctx,
					`UPDATE api_keys SET last_used_at = NOW()
					 WHERE key_hash = $1
					   AND (last_used_at IS NULL OR last_used_at < NOW() - INTERVAL '1 minute')`,
					hashHex)
			}()

			ctx := context.WithValue(r.Context(), UserIDKey, userID)
			ctx = context.WithValue(ctx, WorkspaceIDKey, workspaceID)
			ctx = context.WithValue(ctx, AuthMethodKey, AuthMethodAPIKey)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		if hasBearer {
			tokenStr = bearer
		} else {
			// Fall through to cookie-based auth
			cookie, err := r.Cookie("auth_token")
			if err != nil {
				errorResponse(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			tokenStr = cookie.Value
		}

		claims, err := ParseAccessToken(tokenStr)
		if err != nil {
			// Uniform message: don't reveal whether the signature verified but was
			// revoked vs. was never valid.
			errorResponse(w, "Unauthorized", http.StatusUnauthorized)
			return
		}

		version, err := CurrentUserTokenVersion(r.Context(), claims.Subject)
		if err != nil || version != claims.TokenVersion {
			errorResponse(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		// A single revoked session (settings page "Sign out", logout) ends its
		// access token within sessionRevokedCacheTTL instead of after the full
		// 15-minute access-token lifetime.
		if sessionFamilyRevoked(r.Context(), claims.SessionID) {
			errorResponse(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		// An impersonation session ends as soon as its operator loses the role.
		if claims.Impersonator != "" {
			ok, ierr := impersonatorStillAllowed(r.Context(), claims.Impersonator)
			if ierr != nil {
				zap.L().Warn("[AUTH] impersonator lookup failed", zap.Error(ierr))
				errorResponse(w, "Authentication temporarily unavailable, please retry", http.StatusServiceUnavailable)
				return
			}
			if !ok {
				errorResponse(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
		}
		// "Last active" on the devices list. Throttled in-process to one write
		// per session per 5 minutes and run detached, so the hot path only pays
		// a map lookup. Impersonation tokens carry no sid and are skipped.
		if claims.SessionID != "" && claims.Impersonator == "" {
			touchSessionActivity(r.Context(), claims.SessionID)
		}
		ctx := context.WithValue(r.Context(), UserIDKey, claims.Subject)
		ctx = context.WithValue(ctx, JTIKey, claims.ID)
		ctx = context.WithValue(ctx, TokenVerKey, claims.TokenVersion)
		ctx = context.WithValue(ctx, AuthMethodKey, AuthMethodSession)
		if claims.Impersonator != "" {
			ctx = context.WithValue(ctx, ImpersonatorKey, claims.Impersonator)
			if ImpersonationBlocked(r.URL.Path, r.Method) {
				zap.L().Warn("[AUTH] impersonation session refused a sensitive action",
					zap.String("operator", claims.Impersonator), zap.String("user", claims.Subject),
					zap.String("method", r.Method), zap.String("path", r.URL.Path))
				errorResponse(w, "This action is not available while an operator is signed in as this user.", http.StatusForbidden)
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
				zap.L().Warn("[AUTH] impersonated write",
					zap.String("operator", claims.Impersonator), zap.String("user", claims.Subject),
					zap.String("method", r.Method), zap.String("path", r.URL.Path))
			}
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// ImpersonatorFrom returns the operator's user id when the request runs on an
// impersonation session, "" otherwise.
func ImpersonatorFrom(ctx context.Context) string {
	v, _ := ctx.Value(ImpersonatorKey).(string)
	return v
}

// ImpersonationBlocked lists what an operator signed in as a user may never do:
// change how the account authenticates, take credentials away, move money, or
// delete the account. Support needs to see what the user sees, not own it.
func ImpersonationBlocked(path, method string) bool {
	p := strings.TrimRight(strings.ToLower(path), "/")
	for _, pre := range []string{
		"/api/security/password", "/api/security/2fa", "/api/security/sessions",
		"/api/users/me/delete-code", "/api/user/export",
		"/api/keys", "/api/tokens", "/api/billing", "/api/admin", "/auth/logout-all",
		"/api/auth/sessions",
		// Each of these outlives the 30-minute session: an OAuth grant to a
		// third-party app, the dev bootstrap endpoints, and leaving every shared
		// workspace.
		"/oauth/authorize", "/api/dev", "/api/users/me/leave-workspaces",
	} {
		if p == pre || strings.HasPrefix(p, pre+"/") {
			return true
		}
	}
	// Profile reads are fine; profile changes (email, name) and deletion are not.
	if p == "/api/users/me" && method != http.MethodGet && method != http.MethodHead {
		return true
	}
	if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
		return false
	}
	// Reads stay open so support can see what the user sees. These writes would
	// give someone access that outlasts the session, or a channel to move the
	// workspace's data out: team membership and invites, custom domains, and
	// every outbound integration (webhooks, integrations, postbacks, workflows,
	// embed tokens, shared dashboards, ad destinations), plus promo redemption.
	for _, pre := range []string{
		"/api/team", "/api/domains", "/api/webhooks", "/api/integrations",
		"/api/postbacks", "/api/workflows", "/api/embed-tokens", "/api/dashboards",
		"/api/ad-destinations", "/api/promo",
	} {
		if p == pre || strings.HasPrefix(p, pre+"/") {
			return true
		}
	}
	// Workspace transfer, leave, invite and deletion. Other workspace settings
	// (name, branding) stay editable for support.
	if rest := strings.TrimPrefix(p, "/api/workspaces/"); rest != p && rest != "" {
		parts := strings.SplitN(rest, "/", 2)
		if len(parts) == 1 && method == http.MethodDelete {
			return true
		}
		if len(parts) == 2 {
			switch parts[1] {
			case "transfer", "leave", "invite":
				return true
			}
		}
	}
	return false
}

// OptionalAuth attaches user info if a valid JWT cookie or Bearer token exists, but doesn't block.
func OptionalAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The response body varies with the caller's identity, so it must never
		// be shared by a CDN/cache regardless of whether a credential is present.
		setPrivateAuthCacheHeaders(w)

		var tokenStr string
		if bearer, ok := parseBearer(r.Header.Get("Authorization")); ok {
			tokenStr = bearer
		} else {
			cookie, err := r.Cookie("auth_token")
			if err != nil {
				next.ServeHTTP(w, r)
				return
			}
			tokenStr = cookie.Value
		}

		if claims, parseErr := ParseAccessToken(tokenStr); parseErr == nil {
			// Same revocation checks as RequireAuth. Checking only token_version
			// let a signed-out or revoked session (per-session sid revocation)
			// keep acting on these routes until its access token expired.
			if live, liveErr := SessionStillValid(r.Context(), claims); liveErr == nil && live {
				if claims.Impersonator != "" && ImpersonationBlocked(r.URL.Path, r.Method) {
					errorResponse(w, "This action is not available while an operator is signed in as this user.", http.StatusForbidden)
					return
				}
				ctx := context.WithValue(r.Context(), UserIDKey, claims.Subject)
				ctx = context.WithValue(ctx, JTIKey, claims.ID)
				ctx = context.WithValue(ctx, TokenVerKey, claims.TokenVersion)
				ctx = context.WithValue(ctx, AuthMethodKey, AuthMethodSession)
				if claims.Impersonator != "" {
					ctx = context.WithValue(ctx, ImpersonatorKey, claims.Impersonator)
				}
				r = r.WithContext(ctx)
			}
		}
		next.ServeHTTP(w, r)
	})
}

// PeekUserID returns a verified user ID from auth cookie when present.
func PeekUserID(r *http.Request) string {
	if r == nil {
		return ""
	}
	cookie, err := r.Cookie("auth_token")
	if err != nil {
		return ""
	}
	claims, err := ParseAccessToken(cookie.Value)
	if err != nil {
		return ""
	}
	// Honor revocation: a signature-valid token whose version was bumped
	// (logout everywhere, password change, ban, account deletion), whose single
	// session was signed out, or whose impersonating operator lost the role must
	// not resolve to a live identity. All cached lookups, so this stays cheap.
	if live, err := SessionStillValid(r.Context(), claims); err != nil || !live {
		return ""
	}
	return claims.Subject
}
