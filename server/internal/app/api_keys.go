package app

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
	"go.uber.org/zap"
)

// apiKeyScopes is the scope vocabulary auth.ScopeAllowsRequest understands for
// api_keys rows. "*" and "full" are the same as admin there.
var apiKeyScopes = map[string]bool{
	"read:links": true, "write:links": true, "read:analytics": true,
	"read:team": true, "write:team": true,
	"read:conversions": true, "write:conversions": true,
	"admin": true, "*": true, "full": true,
}

// normalizeAPIKeyScopes trims, de-duplicates and checks requested key scopes.
// Unknown names are refused, so a key cannot be created with scopes that do
// nothing (a dot-form "links.read" never matches here).
func normalizeAPIKeyScopes(in []string) ([]string, error) {
	if len(in) > len(apiKeyScopes) {
		return nil, fmt.Errorf("too many scopes")
	}
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.ToLower(strings.TrimSpace(s))
		if !apiKeyScopes[s] {
			if len(s) > 64 {
				s = s[:64]
			}
			return nil, fmt.Errorf("invalid scope: %s", s)
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("at least one scope is required")
	}
	return out, nil
}

func listAPIKeysHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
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

	workspaceID := strings.TrimSpace(r.URL.Query().Get("workspace_id"))
	if workspaceID == "" {
		errorResponse(w, "workspace_id required", 400)
		return
	}
	// A junk id made Postgres fail the uuid cast (500). A key bound to one
	// workspace must not list its creator's keys for another.
	if !looksLikeUUID(workspaceID) || !credentialAllowsWorkspace(ctx, workspaceID) {
		jsonResponse(w, map[string]any{"keys": []any{}}, 200)
		return
	}

	rows, err := db.Pool.Query(r.Context(),
		`SELECT id, name, key_prefix, scopes, last_used_at, created_at
		 FROM api_keys WHERE user_id = $1 AND workspace_id = $2 AND revoked_at IS NULL
		 ORDER BY created_at DESC`,
		userID, workspaceID)
	if err != nil {
		logger.Error("failed to query api keys", zap.Error(err))
		errorResponse(w, "Failed to fetch API keys", 500)
		return
	}
	defer rows.Close()

	type apiKey struct {
		ID         string    `json:"id"`
		Name       string    `json:"name"`
		Prefix     string    `json:"prefix"`
		Scopes     []string  `json:"scopes"`
		LastUsedAt *string   `json:"last_used_at"`
		CreatedAt  time.Time `json:"created_at"`
	}

	var keys []apiKey
	for rows.Next() {
		var k apiKey
		var lastUsed *time.Time
		err := rows.Scan(&k.ID, &k.Name, &k.Prefix, &k.Scopes, &lastUsed, &k.CreatedAt)
		if err != nil {
			continue
		}
		if lastUsed != nil {
			formatted := lastUsed.Format(time.RFC3339)
			k.LastUsedAt = &formatted
		}
		keys = append(keys, k)
	}

	jsonResponse(w, map[string]any{"keys": keys}, 200)
}

func createAPIKeyHandler(w http.ResponseWriter, r *http.Request) {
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
	// Only a signed-in person mints keys. An admin-scoped key could otherwise
	// create more keys, so revoking a leaked key did not lock its holder out.
	if !auth.IsSessionAuth(ctx) {
		errorResponse(w, "API keys can only be created from a signed-in session", http.StatusForbidden)
		return
	}

	var req struct {
		Name        string   `json:"name"`
		Scopes      []string `json:"scopes"`
		WorkspaceID string   `json:"workspace_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	req.Name = strings.TrimSpace(req.Name)
	req.WorkspaceID = strings.TrimSpace(req.WorkspaceID)
	if req.Name == "" || len(req.Scopes) == 0 || req.WorkspaceID == "" {
		errorResponse(w, "name, scopes, and workspace_id required", 400)
		return
	}
	// The name is stored and listed; NUL bytes make Postgres fail the insert.
	if len(req.Name) > 100 || strings.ContainsRune(req.Name, 0) {
		errorResponse(w, "name must be at most 100 characters", 400)
		return
	}
	scopes, scopeErr := normalizeAPIKeyScopes(req.Scopes)
	if scopeErr != nil {
		errorResponse(w, scopeErr.Error(), 400)
		return
	}
	req.Scopes = scopes

	// Authorize: the caller must be a workspace admin. Membership alone is not
	// enough: API-key auth populates the trusted WorkspaceIDKey, so a key is a
	// long-lived credential carrying workspace-wide authority. Minting one is a
	// credential-management action, so it belongs with the other admin-gated
	// settings rather than with ordinary editor content writes.
	if !requireWorkspaceRoleAtLeast(w, r, req.WorkspaceID, userID, "admin") {
		return
	}

	// API access is paid per workspace, so the key's own workspace must have
	// it. This read the caller's best plan anywhere, so a viewer in someone
	// else's paid workspace could create keys for their own free one.
	if plan, _ := saas.GetWorkspacePlan(ctx, req.WorkspaceID); !saas.HasFeature(plan, saas.FeatureAPIAccess) {
		saas.WriteUpgradeRequired(w, saas.FeatureAPIAccess, "API access is available on the Pro plan. Upgrade this workspace to create API keys.")
		return
	}

	// Generate API key: trims_<random>
	randomBytes := make([]byte, 32)
	if _, err := rand.Read(randomBytes); err != nil {
		logger.Error("failed to generate random bytes", zap.Error(err))
		errorResponse(w, "Failed to generate API key", 500)
		return
	}
	rawKey := "trims_" + hex.EncodeToString(randomBytes)
	hash := sha256.Sum256([]byte(rawKey))
	hashHex := hex.EncodeToString(hash[:])
	prefix := "trims_" + rawKey[6:12]

	var id string
	err := db.Pool.QueryRow(r.Context(),
		`INSERT INTO api_keys (user_id, workspace_id, name, key_hash, key_prefix, scopes)
		 VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		userID, req.WorkspaceID, req.Name, hashHex, prefix, req.Scopes).Scan(&id)
	if err != nil {
		logger.Error("failed to create api key", zap.Error(err))
		errorResponse(w, "Failed to create API key", 500)
		return
	}

	jsonResponse(w, map[string]any{"key": rawKey, "id": id}, 201)
}

func revokeAPIKeyHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodDelete {
		errorResponse(w, "Method not allowed", 405)
		return
	}

	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	keyID := strings.TrimPrefix(r.URL.Path, "/api/keys/")
	if keyID == "" {
		errorResponse(w, "key ID required", 400)
		return
	}
	// api_keys.id is a UUID: a junk id made Postgres fail the cast and the
	// handler answered 500 instead of 404.
	if !looksLikeUUID(keyID) {
		errorResponse(w, "API key not found", 404)
		return
	}

	// boundWorkspace: a key bound to one workspace may revoke its creator's keys
	// for that workspace only, not for every workspace.
	result, err := db.Pool.Exec(r.Context(),
		`UPDATE api_keys SET revoked_at = NOW()
		  WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL
		    AND ($3 = '' OR workspace_id::text = $3)`,
		keyID, userID, boundWorkspace(ctx))
	if err != nil {
		logger.Error("failed to revoke api key", zap.Error(err))
		errorResponse(w, "Failed to revoke API key", 500)
		return
	}

	if result.RowsAffected() == 0 {
		errorResponse(w, "API key not found", 404)
		return
	}

	jsonResponse(w, map[string]any{"success": true}, 200)
}
