package embed

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/byte-way/trims/server/internal/wsauth"
)

const (
	EmbedTokenPrefix = "dub_embed_"
	// EmbedTokenTTL is the default lifetime when the creator sets none. Tokens
	// live in customers' public pages, so the old 24h default broke
	// every embedded widget a day after it was installed.
	EmbedTokenTTL = 365 * 24 * time.Hour
	// maxEmbedTokenTTL bounds a caller-chosen expiry.
	maxEmbedTokenTTL = 5 * 365 * 24 * time.Hour
)

// embedTokenExpiry resolves the expiry for a new token: an explicit RFC3339
// expiresAt (must be in the future, at most 5 years), else expiresInDays
// (1..1825), else the 1-year default.
func embedTokenExpiry(now time.Time, expiresAt string, expiresInDays *int) (time.Time, error) {
	if s := strings.TrimSpace(expiresAt); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return time.Time{}, fmt.Errorf("expiresAt must be an RFC3339 timestamp")
		}
		if !t.After(now) {
			return time.Time{}, fmt.Errorf("expiresAt must be in the future")
		}
		if t.Sub(now) > maxEmbedTokenTTL {
			return time.Time{}, fmt.Errorf("expiresAt can be at most 5 years ahead")
		}
		return t, nil
	}
	if expiresInDays != nil {
		d := *expiresInDays
		if d < 1 || d > 1825 {
			return time.Time{}, fmt.Errorf("expiresInDays must be between 1 and 1825")
		}
		return now.Add(time.Duration(d) * 24 * time.Hour), nil
	}
	return now.Add(EmbedTokenTTL), nil
}

// Create embed token: POST /api/embed-tokens

func HandleCreateToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpjson.Error(w, "method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		httpjson.Error(w, "unauthorized", 401)
		return
	}

	var req struct {
		WorkspaceID   string `json:"workspaceId"`
		LinkID        string `json:"linkId"`
		ExpiresAt     string `json:"expiresAt"`
		ExpiresInDays *int   `json:"expiresInDays"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Error(w, "invalid request body", 400)
		return
	}
	expiresAt, expErr := embedTokenExpiry(time.Now(), req.ExpiresAt, req.ExpiresInDays)
	if expErr != nil {
		httpjson.Error(w, expErr.Error(), 400)
		return
	}
	if trusted := wsauth.TrustedWorkspace(r); trusted != "" {
		req.WorkspaceID = trusted
	}
	if req.WorkspaceID == "" {
		httpjson.Error(w, "workspaceId required", 400)
		return
	}
	// Minting a token publishes the workspace's analytics outside the app, so
	// it needs editor in that workspace (API keys: their own workspace only).
	if !wsauth.Require(w, r, req.WorkspaceID, "editor") {
		return
	}
	// Embeddable analytics widgets are a Pro+ (advanced-analytics) capability of
	// the workspace being published. This read the caller's best plan anywhere,
	// so a member of any paid workspace could publish a free workspace's numbers.
	if !workspacePlanAllows(ctx, req.WorkspaceID) {
		saas.WriteUpgradeRequired(w, saas.FeatureAdvancedAnalytics, "Embeddable analytics widgets are available on the Pro plan.")
		return
	}

	// Generate secure token
	rawBytes := make([]byte, 32)
	_, _ = rand.Read(rawBytes)
	rawToken := EmbedTokenPrefix + hex.EncodeToString(rawBytes)
	hash := sha256.Sum256([]byte(rawToken))
	hashedToken := hex.EncodeToString(hash[:])
	partialToken := rawToken[len(rawToken)-8:]

	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	// A link-scoped token must point at a live link in this workspace. The id
	// was stored unchecked: another workspace's id was accepted (the reads are
	// workspace-scoped, so it then showed zeros) and a malformed one failed the
	// insert with a misleading "Database not migrated" 500.
	var linkID any
	if req.LinkID = strings.TrimSpace(req.LinkID); req.LinkID != "" {
		var ok bool
		if err := db.Pool.QueryRow(dbCtx, `
			SELECT EXISTS (SELECT 1 FROM links
			                WHERE id::text = $1 AND workspace_id::text = $2 AND deleted_at IS NULL)`,
			req.LinkID, req.WorkspaceID).Scan(&ok); err != nil || !ok {
			httpjson.Error(w, "link not found", 404)
			return
		}
		linkID = req.LinkID
	}

	var tokenID string
	err := db.Pool.QueryRow(dbCtx, `
		INSERT INTO embed_tokens (workspace_id, user_id, link_id, hashed_token, partial_token, expires_at)
		VALUES ($1::uuid, NULLIF($2,'')::uuid, $3, $4, $5, $6)
		RETURNING id
	`, req.WorkspaceID, userID, linkID, hashedToken, partialToken, expiresAt).Scan(&tokenID)
	if err != nil {
		zap.L().Error("create embed token", zap.Error(err))
		msg := err.Error()
		if strings.Contains(msg, "does not exist") || strings.Contains(msg, "column") || strings.Contains(msg, "null value") {
			httpjson.Error(w, "Database not migrated. Run: psql -f migrations/033_embed_tokens_fix.sql", 500)
		} else {
			httpjson.Error(w, "failed to create embed token", 500)
		}
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"id":        tokenID,
		"token":     rawToken,
		"expiresAt": expiresAt.UTC().Format(time.RFC3339),
	})
}

// Verify embed token: POST /api/embed-tokens/verify

func HandleVerifyToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpjson.Error(w, "method not allowed", 405)
		return
	}

	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Token == "" {
		httpjson.Error(w, "token required", 400)
		return
	}

	if !strings.HasPrefix(req.Token, EmbedTokenPrefix) {
		httpjson.Error(w, "invalid token format", 400)
		return
	}

	hash := sha256.Sum256([]byte(req.Token))
	hashedToken := hex.EncodeToString(hash[:])

	ctx := r.Context()
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	// This endpoint is public and the token sits in customers' public pages, so
	// the response leaves out the creator's user id.
	var wsID string
	var linkID *string
	var expiresAt time.Time
	err := db.Pool.QueryRow(dbCtx, `
		SELECT et.workspace_id, et.link_id, et.expires_at
		FROM embed_tokens et
		JOIN workspaces w ON w.id = et.workspace_id AND w.deleted_at IS NULL
		WHERE et.hashed_token = $1
	`, hashedToken).Scan(&wsID, &linkID, &expiresAt)
	if err != nil {
		httpjson.Error(w, "invalid or expired token", 401)
		return
	}

	if time.Now().After(expiresAt) {
		httpjson.Error(w, "token expired", 401)
		return
	}

	resp := map[string]any{
		"valid":       true,
		"workspaceId": wsID,
		"expiresAt":   expiresAt.UTC().Format(time.RFC3339),
	}
	if linkID != nil {
		resp["linkId"] = *linkID
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func HandleListTokens(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpjson.Error(w, "method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		httpjson.Error(w, "unauthorized", 401)
		return
	}

	wsID := r.URL.Query().Get("workspaceId")
	if trusted := wsauth.TrustedWorkspace(r); trusted != "" {
		wsID = trusted
	}
	if wsID == "" {
		httpjson.Error(w, "workspaceId required", 400)
		return
	}
	// Listing tokens is a read of workspace data: any member role.
	if !wsauth.Require(w, r, wsID, "viewer") {
		return
	}

	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	rows, err := db.Pool.Query(dbCtx, `
		SELECT id, link_id, expires_at, created_at
		FROM embed_tokens
		WHERE workspace_id = $1
		ORDER BY created_at DESC
		LIMIT 50
	`, wsID)
	if err != nil {
		httpjson.Error(w, "query failed", 500)
		return
	}
	defer rows.Close()

	type token struct {
		ID        string  `json:"id"`
		LinkID    *string `json:"linkId"`
		ExpiresAt string  `json:"expiresAt"`
		CreatedAt string  `json:"createdAt"`
		Active    bool    `json:"active"`
	}
	tokens := []token{}
	now := time.Now()
	for rows.Next() {
		var t token
		var exp, ca time.Time
		var lid *string
		if rows.Scan(&t.ID, &lid, &exp, &ca) == nil {
			t.LinkID = lid
			t.ExpiresAt = exp.UTC().Format(time.RFC3339)
			t.CreatedAt = ca.UTC().Format(time.RFC3339)
			t.Active = now.Before(exp)
			tokens = append(tokens, t)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"tokens": tokens})
}

func HandleDeleteToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		httpjson.Error(w, "method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		httpjson.Error(w, "unauthorized", 401)
		return
	}

	parts := strings.Split(r.URL.Path, "/")
	if len(parts) < 4 {
		httpjson.Error(w, "token ID required", 400)
		return
	}
	tokenID := parts[len(parts)-1]

	// Resolve the token's workspace and authorize against it, so nobody can remove
	// another workspace's embed tokens by id.
	wsID, err := tokenWorkspace(ctx, tokenID)
	if err != nil {
		httpjson.Error(w, "token not found", 404)
		return
	}
	// Revoking a token is a write: editor in the token's own workspace.
	if !wsauth.Require(w, r, wsID, "editor") {
		return
	}

	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	// workspace_id in the WHERE keeps the delete tenant-scoped.
	_, err = db.Pool.Exec(dbCtx, `DELETE FROM embed_tokens WHERE id::text = $1 AND workspace_id::text = $2`, tokenID, wsID)
	if err != nil {
		httpjson.Error(w, "failed to delete token", 500)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"success": true})
}

// Embed data endpoint: GET /api/embed/analytics
// Returns analytics data for an embed widget, authenticated by embed token

func HandleEmbedAnalytics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpjson.Error(w, "method not allowed", 405)
		return
	}

	tokenHeader := r.Header.Get("Authorization")
	if tokenHeader == "" || !strings.HasPrefix(tokenHeader, "Bearer ") {
		httpjson.Error(w, "Bearer token required", 401)
		return
	}
	rawToken := strings.TrimPrefix(tokenHeader, "Bearer ")

	if !strings.HasPrefix(rawToken, EmbedTokenPrefix) {
		httpjson.Error(w, "invalid embed token", 401)
		return
	}

	hash := sha256.Sum256([]byte(rawToken))
	hashedToken := hex.EncodeToString(hash[:])

	ctx := r.Context()
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	var wsID string
	var linkID *string
	var expiresAt time.Time
	err := db.Pool.QueryRow(dbCtx, `
		SELECT et.workspace_id, et.link_id, et.expires_at
		FROM embed_tokens et
		JOIN workspaces w ON w.id = et.workspace_id AND w.deleted_at IS NULL
		WHERE et.hashed_token = $1
	`, hashedToken).Scan(&wsID, &linkID, &expiresAt)
	if err != nil {
		httpjson.Error(w, "invalid token", 401)
		return
	}
	if time.Now().After(expiresAt) {
		httpjson.Error(w, "token expired", 401)
		return
	}

	// Return basic click summary for the workspace (or specific link).
	// deleted_at: a link-scoped token kept showing a deleted link's clicks.
	var totalClicks, totalLinks int64
	if linkID != nil {
		_ = db.Pool.QueryRow(dbCtx,
			`SELECT click_count FROM links WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL`,
			*linkID, wsID).Scan(&totalClicks)
		totalLinks = 1
	} else {
		_ = db.Pool.QueryRow(dbCtx,
			`SELECT COALESCE(SUM(click_count),0), COUNT(*) FROM links WHERE workspace_id = $1 AND deleted_at IS NULL`,
			wsID).Scan(&totalClicks, &totalLinks)
	}

	// CORS for embed.
	//
	// Widgets are embedded on arbitrary customer sites and authenticate with a
	// bearer token that lives in the customer's own page, so a wildcard origin is
	// the intended design here. What makes it safe is that credentials are never
	// permitted: we do not set Access-Control-Allow-Credentials, so a browser
	// will not attach the user's session cookies to a cross-origin call, and the
	// response only ever contains aggregate counts for the workspace the token
	// was minted for.
	//
	// Vary: Origin keeps shared caches from serving one origin's preflight result
	// to another.
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	w.Header().Set("Vary", "Origin")
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"workspaceId": wsID,
		"totalClicks": totalClicks,
		"totalLinks":  totalLinks,
		"linkId":      linkID,
	})
}

func RegisterRoutes(mux *http.ServeMux, authMiddleware func(http.Handler) http.Handler) {
	mux.Handle("/api/embed-tokens", authMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			HandleCreateToken(w, r)
		case http.MethodGet:
			HandleListTokens(w, r)
		default:
			httpjson.Error(w, "method not allowed", 405)
		}
	})))
	mux.Handle("/api/embed-tokens/verify", http.HandlerFunc(HandleVerifyToken))
	mux.Handle("/api/embed-tokens/", authMiddleware(http.HandlerFunc(HandleDeleteToken)))
	mux.HandleFunc("/api/embed/analytics", HandleEmbedAnalytics)
	mux.HandleFunc(WidgetPath, HandleEmbedWidget)
}

// CORS preflight handler
func init() {
	// nothing needed here; CORS handled inline
}

// TokenInfo returns workspace and link context from a verified embed token
func TokenInfo(token string) (workspaceID string, linkID *string, err error) {
	hash := sha256.Sum256([]byte(token))
	hashedToken := hex.EncodeToString(hash[:])

	ctx, cancel := db.WithTimeout(context.Background())
	defer cancel()

	// A soft-deleted workspace (account deletion) must stop publishing numbers.
	var expiresAt time.Time
	err = db.Pool.QueryRow(ctx, `
		SELECT et.workspace_id, et.link_id, et.expires_at
		FROM embed_tokens et
		JOIN workspaces w ON w.id = et.workspace_id AND w.deleted_at IS NULL
		WHERE et.hashed_token = $1
	`, hashedToken).Scan(&workspaceID, &linkID, &expiresAt)
	if err != nil {
		return "", nil, fmt.Errorf("invalid token")
	}
	if time.Now().After(expiresAt) {
		return "", nil, fmt.Errorf("token expired")
	}
	return workspaceID, linkID, nil
}
