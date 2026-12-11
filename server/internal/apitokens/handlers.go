package apitokens

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/apiquota"
	"github.com/byte-way/trims/server/internal/auditlog"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/clientip"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/byte-way/trims/server/internal/wsauth"
)

type APIToken struct {
	ID          string     `json:"id"`
	WorkspaceID string     `json:"workspaceId"`
	UserID      string     `json:"userId"`
	Name        string     `json:"name"`
	PartialKey  string     `json:"partialKey"`
	Scopes      *string    `json:"scopes,omitempty"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
	LastUsedAt  *time.Time `json:"lastUsedAt,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
}

// Valid scopes
var ValidScopes = map[string]bool{
	"links.read":        true,
	"links.write":       true,
	"tags.read":         true,
	"tags.write":        true,
	"domains.read":      true,
	"domains.write":     true,
	"analytics.read":    true,
	"conversions.read":  true,
	"conversions.write": true,
	"folders.read":      true,
	"folders.write":     true,
	"webhooks.read":     true,
	"webhooks.write":    true,
}

func HandleTokens(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		handleList(w, r)
	case http.MethodPost:
		if strings.HasPrefix(r.URL.Path, "/api/tokens/") && strings.HasSuffix(r.URL.Path, "/rotate") {
			handleRotate(w, r)
			return
		}
		// Create only at exactly /api/tokens: that is the route internal/app gates on
		// the API-access plan feature. /api/tokens/ is registered without the gate,
		// so a downgraded user can still revoke; treating any other POST under it as
		// create would let a free account mint a token.
		if r.URL.Path != "/api/tokens" {
			httpjson.Error(w, "not found", http.StatusNotFound)
			return
		}
		handleCreate(w, r)
	case http.MethodDelete:
		handleDelete(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

type CreateTokenRequest struct {
	Name        string `json:"name"`
	Scopes      string `json:"scopes"`      // space-separated
	ExpiresIn   *int   `json:"expiresIn"`   // seconds, optional
	WorkspaceID string `json:"workspaceId"` // body fallback for cookie-auth clients
}

func handleCreate(w http.ResponseWriter, r *http.Request) {
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if !requireSession(w, r) {
		return
	}

	var req CreateTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Error(w, "invalid JSON", 400)
		return
	}

	// Allow workspaceId to come from the request body for cookie-auth clients
	// (the auth middleware only sets WorkspaceIDKey for API key auth).
	wsID := extractWorkspaceID(r)
	if wsID == "" && req.WorkspaceID != "" {
		wsID = req.WorkspaceID
	}
	if wsID == "" || userID == "" {
		httpjson.Error(w, "auth required", 401)
		return
	}
	// A token carries workspace-wide authority, so minting one is an admin action
	// (same rule as /api/keys). Before this, any signed-in user could mint a
	// full-access key for any workspace id they knew.
	if !wsauth.Require(w, r, wsID, "admin") {
		return
	}
	// API access is paid per workspace. The route gate in internal/app cannot see a
	// workspace named only in the body, so it fell back to the caller's best
	// plan anywhere: a viewer in someone else's paid workspace could mint tokens
	// for their own free one.
	if !workspaceHasAPIAccess(w, r, wsID) {
		return
	}

	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		httpjson.Error(w, "name is required", 400)
		return
	}
	if len(req.Name) > maxTokenNameLen || strings.ContainsRune(req.Name, 0) {
		httpjson.Error(w, fmt.Sprintf("name must be at most %d characters", maxTokenNameLen), 400)
		return
	}

	// Validate scopes. An omitted scope list still means "all access", but we
	// persist that decision explicitly as ScopeAll instead of storing NULL, so a
	// blank column can never be mistaken for a superuser token. See HasScope.
	req.Scopes = strings.TrimSpace(req.Scopes)
	if req.Scopes == "" {
		req.Scopes = ScopeAll
	}
	if req.Scopes != ScopeAll {
		seen := map[string]bool{}
		var scopes []string
		for _, s := range strings.Fields(req.Scopes) {
			if !ValidScopes[s] {
				if len(s) > 64 {
					s = s[:64]
				}
				httpjson.Error(w, fmt.Sprintf("invalid scope: %s", s), 400)
				return
			}
			if !seen[s] {
				seen[s] = true
				scopes = append(scopes, s)
			}
		}
		req.Scopes = strings.Join(scopes, " ")
	}

	// time.Duration overflows past about 292 years, which would wrap a huge
	// expiresIn into a token that is already expired.
	if req.ExpiresIn != nil && *req.ExpiresIn > maxTokenTTLSeconds {
		httpjson.Error(w, "expiresIn can be at most 10 years (315360000 seconds)", 400)
		return
	}

	// Generate API key: trims_XXXXXXXX (32 random bytes hex = 64 chars)
	rawBytes := make([]byte, 32)
	if _, err := rand.Read(rawBytes); err != nil {
		httpjson.Error(w, "failed to generate key", 500)
		return
	}
	rawKey := "trims_" + hex.EncodeToString(rawBytes)
	partialKey := rawKey[len(rawKey)-8:]

	hash := sha256.Sum256([]byte(rawKey))
	hashedKey := hex.EncodeToString(hash[:])

	var expiresAt *time.Time
	if req.ExpiresIn != nil && *req.ExpiresIn > 0 {
		t := time.Now().Add(time.Duration(*req.ExpiresIn) * time.Second)
		expiresAt = &t
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	var id string
	err := db.Pool.QueryRow(ctx, `
		INSERT INTO api_tokens (workspace_id, user_id, name, hashed_key, partial_key, scopes, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id
	`, wsID, userID, req.Name, hashedKey, partialKey, req.Scopes, expiresAt).Scan(&id)
	if err != nil {
		zap.L().Error("create api token", zap.Error(err))
		httpjson.Error(w, "failed to create token", 500)
		return
	}

	// Return the raw key once: it can never be retrieved again
	auditlog.Record(r.Context(), auditlog.RecordParams{
		WorkspaceID:  wsID,
		UserID:       userID,
		Action:       "token.created",
		ResourceType: "token",
		ResourceID:   id,
		Description:  "Created API token \"" + req.Name + "\"",
		IPAddress:    clientip.From(r),
		UserAgent:    r.UserAgent(),
	})

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]any{
		"id":         id,
		"name":       req.Name,
		"key":        rawKey,
		"partialKey": partialKey,
		"scopes":     req.Scopes,
		"expiresAt":  expiresAt,
	})
}

func handleList(w http.ResponseWriter, r *http.Request) {
	wsID := extractWorkspaceID(r)
	if !wsauth.Require(w, r, wsID, "admin") {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	rows, err := db.Pool.Query(ctx, `
		SELECT id, workspace_id, user_id, name, partial_key, scopes, expires_at, last_used_at, created_at
		FROM api_tokens WHERE workspace_id = $1 ORDER BY created_at DESC
	`, wsID)
	if err != nil {
		httpjson.Error(w, "query failed", 500)
		return
	}
	defer rows.Close()

	var tokens []APIToken
	for rows.Next() {
		var t APIToken
		if err := rows.Scan(&t.ID, &t.WorkspaceID, &t.UserID, &t.Name, &t.PartialKey,
			&t.Scopes, &t.ExpiresAt, &t.LastUsedAt, &t.CreatedAt); err == nil {
			tokens = append(tokens, t)
		}
	}
	if tokens == nil {
		tokens = []APIToken{}
	}

	// Surface this month's API consumption alongside the keys, so a customer can
	// see where they stand without having to read response headers.
	//
	// The allowance ships with it: a bare "12,304 requests" tells a customer
	// nothing, and the monthly quota is a cliff they should see coming rather than
	// discover through 429s. percentUsed is computed here so every client agrees
	// on the number that triggers the warning.
	used, resetsAt := apiquota.Usage(r.Context(), wsID)
	limits := planLimitsFor(r.Context(), wsID)

	usage := map[string]any{
		"requestsThisMonth": used,
		"resetsAt":          resetsAt.Format(time.RFC3339),
		"quota":             limits.RequestsPerMonth,
		"ratePerMinute":     limits.RatePerMinute,
	}
	if limits.RequestsPerMonth > 0 {
		pct := int(math.Round(float64(used) / float64(limits.RequestsPerMonth) * 100))
		usage["percentUsed"] = pct
		usage["remaining"] = max(0, limits.RequestsPerMonth-used)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"tokens": tokens,
		"usage":  usage,
	})
}

// PlanLimitsFunc resolves a workspace's developer-API allowance. Injected from
// internal/app so this screen and the enforcer in internal/publicapi share one
// resolver. It takes the workspace, not the user: the counters are per
// workspace, and the user's best plan anywhere overstated a free workspace's
// allowance.
type PlanLimitsFunc func(ctx context.Context, workspaceID string) apiquota.Limits

var planLimits PlanLimitsFunc

// SetPlanLimits registers the allowance lookup.
func SetPlanLimits(fn PlanLimitsFunc) { planLimits = fn }

func planLimitsFor(ctx context.Context, workspaceID string) apiquota.Limits {
	if planLimits == nil || workspaceID == "" {
		return apiquota.Limits{}
	}
	return planLimits(ctx, workspaceID)
}

// workspaceHasAPIAccess writes the upgrade response and returns false when the
// workspace's own plan does not include API access. Variable so tests can
// replace the plan lookup.
var workspacePlanHasAPIAccess = func(ctx context.Context, workspaceID string) (bool, error) {
	plan, err := saas.GetWorkspacePlan(ctx, workspaceID)
	if err != nil {
		return false, err
	}
	return saas.HasFeature(plan, saas.FeatureAPIAccess), nil
}

func workspaceHasAPIAccess(w http.ResponseWriter, r *http.Request, workspaceID string) bool {
	ok, err := workspacePlanHasAPIAccess(r.Context(), workspaceID)
	if err != nil {
		zap.L().Warn("api tokens: plan lookup failed", zap.Error(err))
		httpjson.Error(w, "could not check this workspace's plan, please retry", http.StatusServiceUnavailable)
		return false
	}
	if !ok {
		saas.WriteUpgradeRequired(w, saas.FeatureAPIAccess, "API access is available on the Pro plan. Upgrade this workspace to create API tokens.")
		return false
	}
	return true
}

const (
	// maxTokenNameLen bounds the display name, which is stored and copied into
	// audit-log descriptions.
	maxTokenNameLen = 100
	// maxTokenTTLSeconds is the longest expiresIn accepted: 10 years.
	maxTokenTTLSeconds = 10 * 365 * 24 * 60 * 60
)

func handleDelete(w http.ResponseWriter, r *http.Request) {
	wsID := extractWorkspaceID(r)
	tokenID := strings.TrimPrefix(r.URL.Path, "/api/tokens/")
	if wsID == "" || tokenID == "" {
		httpjson.Error(w, "token ID required", 400)
		return
	}
	if !wsauth.Require(w, r, wsID, "admin") {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	var name string
	err := db.Pool.QueryRow(ctx,
		`DELETE FROM api_tokens WHERE id::text = $1 AND workspace_id::text = $2 RETURNING COALESCE(name,'')`,
		tokenID, wsID).Scan(&name)
	if err != nil {
		httpjson.Error(w, "token not found", 404)
		return
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	auditlog.Record(r.Context(), auditlog.RecordParams{
		WorkspaceID:  wsID,
		UserID:       userID,
		Action:       "token.revoked",
		ResourceType: "token",
		ResourceID:   tokenID,
		Description:  "Revoked API token \"" + name + "\"",
		IPAddress:    clientip.From(r),
		UserAgent:    r.UserAgent(),
	})

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// newRawKey mints a "trims_<64 hex>" key and its sha256 hash / partial form.
func newRawKey() (raw, hashed, partial string, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", "", "", err
	}
	raw = "trims_" + hex.EncodeToString(b)
	sum := sha256.Sum256([]byte(raw))
	return raw, hex.EncodeToString(sum[:]), raw[len(raw)-8:], nil
}

// handleRotate serves POST /api/tokens/{id}/rotate (workspace admin).
//
// The token keeps its id, name, scopes and expiry; its secret is replaced, so
// the old key stops authenticating immediately (Resolve looks up by hash) and
// the new key is returned exactly once.
func handleRotate(w http.ResponseWriter, r *http.Request) {
	wsID := extractWorkspaceID(r)
	tokenID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/tokens/"), "/rotate")
	if wsID == "" || tokenID == "" || strings.Contains(tokenID, "/") {
		httpjson.Error(w, "token ID required", 400)
		return
	}
	if !requireSession(w, r) {
		return
	}
	if !wsauth.Require(w, r, wsID, "admin") {
		return
	}
	raw, hashed, partial, err := newRawKey()
	if err != nil {
		httpjson.Error(w, "failed to generate key", 500)
		return
	}
	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	var name string
	var scopes *string
	var expiresAt *time.Time
	if err := db.Pool.QueryRow(ctx, `
		UPDATE api_tokens SET hashed_key = $3, partial_key = $4, last_used_at = NULL
		 WHERE id::text = $1 AND workspace_id::text = $2
		 RETURNING COALESCE(name,''), scopes, expires_at`,
		tokenID, wsID, hashed, partial).Scan(&name, &scopes, &expiresAt); err != nil {
		httpjson.Error(w, "token not found", 404)
		return
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	auditlog.Record(r.Context(), auditlog.RecordParams{
		WorkspaceID:  wsID,
		UserID:       userID,
		Action:       "token.rotated",
		ResourceType: "token",
		ResourceID:   tokenID,
		Description:  "Rotated API token \"" + name + "\" (old key revoked)",
		IPAddress:    clientip.From(r),
		UserAgent:    r.UserAgent(),
	})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]any{
		"id":         tokenID,
		"name":       name,
		"key":        raw,
		"partialKey": partial,
		"scopes":     scopes,
		"expiresAt":  expiresAt,
	})
}

// Auth Middleware: Validate Bearer token

type TokenInfo struct {
	ID          string
	WorkspaceID string
	UserID      string
	Scopes      string
}

// Resolve validates a "Bearer trims_xxx" token and returns token info.
func Resolve(ctx context.Context, rawKey string) (*TokenInfo, error) {
	hash := sha256.Sum256([]byte(rawKey))
	hashedKey := hex.EncodeToString(hash[:])

	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	var info TokenInfo
	var expiresAt *time.Time
	var scopes *string
	// Offboarding parity with resolveDashboardAPIKey: a developer token must stop
	// working the moment its owner is banned or its workspace is soft-deleted.
	// Account deletion soft-deletes the workspace rather than cascading, so the
	// query has to check both. A filtered-out row surfaces as ErrNoRows and falls
	// through to the api_keys path, which applies the same checks, so both
	// ultimately return "invalid".
	//
	// The token's creator must also still own or belong to the workspace. Removing
	// a member (or a member leaving) does not touch their tokens, and
	// wsauth.Require trusts an API key's workspace without a membership check.
	err := db.Pool.QueryRow(dbCtx, `
		SELECT t.id, t.workspace_id, t.user_id, t.scopes, t.expires_at
		FROM api_tokens t
		JOIN users u ON u.id = t.user_id
		JOIN workspaces w ON w.id = t.workspace_id
		WHERE t.hashed_key = $1
		  AND w.deleted_at IS NULL
		  AND NOT EXISTS (SELECT 1 FROM banned_emails b WHERE b.email = lower(u.email))
		  AND (w.owner_id = t.user_id OR EXISTS (
		        SELECT 1 FROM workspace_members wm
		         WHERE wm.workspace_id = t.workspace_id AND wm.user_id = t.user_id))
	`, hashedKey).Scan(&info.ID, &info.WorkspaceID, &info.UserID, &scopes, &expiresAt)
	if err != nil {
		// Unified auth: a key created in Settings -> API (the api_keys table) also
		// works on the public /api/v1 API. Fall back to resolving it there and
		// translate its colon-form scopes to the dot-form this API expects.
		if k, kerr := resolveDashboardAPIKey(ctx, hashedKey); kerr == nil {
			return k, nil
		}
		return nil, fmt.Errorf("invalid API key")
	}

	if expiresAt != nil && time.Now().After(*expiresAt) {
		return nil, fmt.Errorf("API key expired")
	}

	if scopes != nil {
		info.Scopes = *scopes
	}

	// Update last_used_at, at most once a minute per token. Minute granularity is
	// plenty for "when was this key last used" and keeps a hot-row write off every
	// request.
	if shouldTouchLastUsed(ctx, info.ID) {
		go func(id string) {
			c, can := db.WithTimeout(context.Background())
			defer can()
			_, _ = db.Pool.Exec(c, `UPDATE api_tokens SET last_used_at = NOW() WHERE id = $1`, id)
		}(info.ID)
	}

	return &info, nil
}

// shouldTouchLastUsed rate-limits the last_used_at write via a short-lived Redis
// marker. Without Redis it returns true, so every request writes.
func shouldTouchLastUsed(ctx context.Context, tokenID string) bool {
	if cache.Client == nil {
		return true
	}
	c, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	ok, err := cache.Client.SetNX(c, "trims:apitoken:touch:"+tokenID, 1, time.Minute).Result()
	if err != nil {
		return false // Redis unhappy: skip the write rather than pile on
	}
	return ok
}

// resolveDashboardAPIKey resolves a Settings -> API key (api_keys table) so the
// same key works on the public /api/v1 API. Its colon-form scopes (read:links)
// are mapped to the dot-form (links.read) the public API checks. `admin` maps
// to all-access; a key with scopes but none recognized is denied.
func resolveDashboardAPIKey(ctx context.Context, hashedKey string) (*TokenInfo, error) {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var info TokenInfo
	var scopes []string
	var expiresAt *time.Time
	// Same offboarding rules as Resolve: a live workspace, and a creator who
	// still owns or belongs to it.
	err := db.Pool.QueryRow(dbCtx, `
		SELECT ak.id::text, ak.workspace_id::text, ak.user_id::text, COALESCE(ak.scopes, '{}'), ak.expires_at
		FROM api_keys ak
		JOIN users u ON u.id = ak.user_id
		JOIN workspaces w ON w.id = ak.workspace_id
		WHERE ak.key_hash = $1 AND ak.revoked_at IS NULL
		  AND w.deleted_at IS NULL
		  AND NOT EXISTS (SELECT 1 FROM banned_emails b WHERE b.email = lower(u.email))
		  AND (w.owner_id = ak.user_id OR EXISTS (
		        SELECT 1 FROM workspace_members wm
		         WHERE wm.workspace_id = ak.workspace_id AND wm.user_id = ak.user_id))
	`, hashedKey).Scan(&info.ID, &info.WorkspaceID, &info.UserID, &scopes, &expiresAt)
	if err != nil {
		return nil, fmt.Errorf("invalid API key")
	}
	if expiresAt != nil && time.Now().After(*expiresAt) {
		return nil, fmt.Errorf("API key expired")
	}
	info.Scopes = mapDashboardScopes(scopes)
	// At most one write a minute per key, like RequireAuth's legacy-key path.
	// Comparing id as a uuid lets the update use the primary key.
	go func() {
		c, can := db.WithTimeout(context.Background())
		defer can()
		_, _ = db.Pool.Exec(c, `
			UPDATE api_keys SET last_used_at = NOW()
			 WHERE id = $1::uuid
			   AND (last_used_at IS NULL OR last_used_at < NOW() - INTERVAL '1 minute')`, info.ID)
	}()
	return &info, nil
}

// mapDashboardScopes converts api_keys colon-form scopes to the public API's
// space-separated dot-form. Returns ScopeAll for admin keys, and "none" when the
// key has scopes but none map (deny-by-default rather than all-access).
func mapDashboardScopes(scopes []string) string {
	for _, s := range scopes {
		if strings.EqualFold(strings.TrimSpace(s), "admin") ||
			strings.TrimSpace(s) == "*" || strings.EqualFold(strings.TrimSpace(s), "full") {
			return ScopeAll // explicit all-access
		}
	}
	m := map[string]string{
		"read:links":        "links.read",
		"write:links":       "links.write",
		"read:analytics":    "analytics.read",
		"read:team":         "team.read",
		"write:team":        "team.write",
		"read:conversions":  "conversions.read",
		"write:conversions": "conversions.write",
	}
	out := []string{}
	for _, s := range scopes {
		if dot, ok := m[strings.ToLower(strings.TrimSpace(s))]; ok {
			out = append(out, dot)
		}
	}
	if len(out) == 0 {
		return "none" // had scopes but none recognized → deny public-API access
	}
	return strings.Join(out, " ")
}

// ScopeAll is the explicit all-access sentinel.
//
// Full access must be stated on purpose. If the absence of scopes meant all
// access, any row that ended up with a NULL or blank scopes column (a bad
// migration, a partial insert) would become a superuser token.
const ScopeAll = "*"

// HasScope reports whether the token carries the required scope.
//
// Deny-by-default: an empty scope string grants nothing.
func (t *TokenInfo) HasScope(scope string) bool {
	if strings.TrimSpace(t.Scopes) == "" {
		return false
	}
	for _, s := range strings.Fields(t.Scopes) {
		if s == ScopeAll {
			return true
		}
		if s == scope {
			return true
		}
		// "links.write" implies "links.read"
		if strings.HasSuffix(s, ".write") && strings.TrimSuffix(s, ".write")+".read" == scope {
			return true
		}
	}
	return false
}

// requireSession refuses to mint or rotate a key for a caller that is itself
// an API key. An all-access key could otherwise create new keys for its
// workspace, so revoking a leaked key did not lock its holder out: they had
// already made another one. Listing and revoking still accept a key.
func requireSession(w http.ResponseWriter, r *http.Request) bool {
	if auth.IsSessionAuth(r.Context()) {
		return true
	}
	httpjson.Error(w, "API tokens can only be created or rotated from a signed-in session", http.StatusForbidden)
	return false
}

// extractWorkspaceID returns the API key's own workspace when present, else the
// query string. The query value is only a claim: every caller checks it with
// wsauth.Require.
func extractWorkspaceID(r *http.Request) string {
	if v := wsauth.TrustedWorkspace(r); v != "" {
		return v
	}
	if v := r.URL.Query().Get("workspaceId"); v != "" {
		return v
	}
	return r.URL.Query().Get("workspace")
}
