// Package integrations contains the install / uninstall / list-installed
// handlers for the marketplace, plus per-vendor receivers (Stripe, ...).
//
// The install model mirrors Dub's `lib/integrations/install.ts`:
// `installed_integrations` rows are upserted on `(user_id, integration_id,
// workspace_id)`, carrying optional encrypted credentials and per-workspace
// settings. Installation is idempotent and uninstall preserves audit data
// via the `integration_webhook_events` table.
package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/wsauth"
)

type Integration struct {
	ID          string  `json:"id"`
	Slug        string  `json:"slug"`
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
	Developer   string  `json:"developer"`
	Website     string  `json:"website"`
	Category    *string `json:"category,omitempty"`
	Verified    bool    `json:"verified"`
	ComingSoon  bool    `json:"comingSoon"`
}

type InstalledIntegration struct {
	ID            string          `json:"id"`
	IntegrationID string          `json:"integrationId"`
	Slug          string          `json:"slug"`
	Name          string          `json:"name"`
	Settings      json.RawMessage `json:"settings,omitempty"`
	InstalledAt   time.Time       `json:"installedAt"`
	InstalledBy   *string         `json:"installedBy,omitempty"`
}

// HandleListInstalled responds to GET /api/installed-integrations.
func HandleListInstalled(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		errorJSON(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	wsID, err := requireWorkspace(r)
	if err != nil {
		errorJSON(w, err.Error(), http.StatusBadRequest)
		return
	}
	// Session-supplied workspace ids are claims; members only.
	if !wsauth.Require(w, r, wsID, "viewer") {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	rows, err := db.Pool.Query(ctx, `
		SELECT ii.id, ii.integration_id, i.slug, i.name,
		       COALESCE(ii.settings, '{}'::jsonb), ii.created_at,
		       ii.user_id::text
		  FROM installed_integrations ii
		  JOIN integrations i ON i.id = ii.integration_id
		 WHERE ii.workspace_id = $1
		 ORDER BY ii.created_at DESC
	`, wsID)
	if err != nil {
		zap.L().Error("list installed integrations", zap.Error(err))
		errorJSON(w, "query failed", http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	out := []InstalledIntegration{}
	for rows.Next() {
		var ii InstalledIntegration
		if err := rows.Scan(&ii.ID, &ii.IntegrationID, &ii.Slug, &ii.Name,
			&ii.Settings, &ii.InstalledAt, &ii.InstalledBy); err == nil {
			out = append(out, ii)
		}
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"integrations": out})
}

// HandleInstall responds to POST /api/integrations/install with body
// `{ "slug": "stripe", "settings": {...}, "credentials": {...} }`.
//
// Returns the installation row, upserting on (user, integration, workspace).
// For OAuth-flow integrations (Slack, HubSpot) this endpoint is bypassed and
// the per-vendor callback writes the row directly. We expose this for
// integrations that rely on a workspace-side toggle (Stripe before the Stripe
// App finishes its handshake, Bitly importer, etc.).
func HandleInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		errorJSON(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	wsID, err := requireWorkspace(r)
	if err != nil {
		errorJSON(w, err.Error(), http.StatusBadRequest)
		return
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		errorJSON(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var body struct {
		Slug        string          `json:"slug"`
		Settings    json.RawMessage `json:"settings,omitempty"`
		Credentials json.RawMessage `json:"credentials,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		errorJSON(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if body.Slug = strings.TrimSpace(body.Slug); body.Slug == "" {
		errorJSON(w, "slug required", http.StatusBadRequest)
		return
	}
	if ownConnectFlow[strings.ToLower(body.Slug)] {
		errorJSON(w, "connect "+body.Slug+" from its own setup flow, not the generic install", http.StatusConflict)
		return
	}
	// Installing stores credentials on the workspace: admin only. Checked after
	// the request is validated, so a request that can never succeed (an own-flow
	// slug) is refused without a membership lookup.
	if !wsauth.Require(w, r, wsID, "admin") {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	row, err := Install(ctx, InstallRequest{
		WorkspaceID: wsID,
		UserID:      userID,
		Slug:        body.Slug,
		Settings:    body.Settings,
		Credentials: body.Credentials,
	})
	if err != nil {
		if errors.Is(err, ErrIntegrationNotFound) {
			errorJSON(w, "integration not found", http.StatusNotFound)
			return
		}
		if errors.Is(err, ErrComingSoon) {
			errorJSON(w, "this integration is not yet available", http.StatusUnprocessableEntity)
			return
		}
		zap.L().Error("install integration", zap.Error(err))
		errorJSON(w, "failed to install integration", http.StatusInternalServerError)
		return
	}
	httpjson.Write(w, http.StatusOK, row)
}

// ownConnectFlow lists integrations that have their own connect path (OAuth,
// a vendor install, or a vendor-specific endpoint). Their receivers pick the
// workspace from what that path stores: the Slack team id, the HubSpot hub_id,
// the AppsFlyer app ids. Through the generic install an admin could store any
// value there and claim another customer's Slack team or HubSpot portal
// (LIMIT 1 lookups), so these slugs are refused here. Vendor code calls
// Install directly and is not affected.
var ownConnectFlow = map[string]bool{
	"slack": true, "hubspot": true, "bitly": true, "shopify": true, "stripe": true,
	"zapier": true, "make": true, "discord": true, "segment": true,
	"appsflyer": true, "singular": true,
}

// HandleUninstall responds to POST /api/integrations/uninstall with body
// `{ "slug": "stripe" }` or `{ "installationId": "uuid" }`.
func HandleUninstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		errorJSON(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	wsID, err := requireWorkspace(r)
	if err != nil {
		errorJSON(w, err.Error(), http.StatusBadRequest)
		return
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		errorJSON(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	// Disconnecting an integration is a workspace settings change: admin only.
	if !wsauth.Require(w, r, wsID, "admin") {
		return
	}

	var body struct {
		Slug           string `json:"slug,omitempty"`
		InstallationID string `json:"installationId,omitempty"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.InstallationID == "" {
		body.InstallationID = r.URL.Query().Get("installationId")
	}
	if body.Slug == "" {
		body.Slug = r.URL.Query().Get("slug")
	}
	if body.Slug == "" && body.InstallationID == "" {
		errorJSON(w, "slug or installationId required", http.StatusBadRequest)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	deleted, err := Uninstall(ctx, UninstallRequest{
		WorkspaceID:    wsID,
		UserID:         userID,
		Slug:           body.Slug,
		InstallationID: body.InstallationID,
	})
	if err != nil {
		zap.L().Error("uninstall integration", zap.Error(err))
		errorJSON(w, "failed to uninstall integration", http.StatusInternalServerError)
		return
	}
	if !deleted {
		errorJSON(w, "integration not installed", http.StatusNotFound)
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"removed": true})
}

// HandleInterest responds to POST /api/integrations/interest with body
// `{ "slug": "shopify", "email": "..." }`. Persists a waitlist signup so we
// can let the user know once the integration ships.
func HandleInterest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		errorJSON(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var body struct {
		Slug string `json:"slug,omitempty"`
		// Tolerate the legacy field name from the marketplace card.
		Integration string `json:"integration,omitempty"`
		Email       string `json:"email,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		errorJSON(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	slug := strings.TrimSpace(body.Slug)
	if slug == "" {
		slug = strings.TrimSpace(body.Integration)
	}
	if slug == "" {
		errorJSON(w, "slug required", http.StatusBadRequest)
		return
	}

	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	wsID, _ := requireWorkspace(r)

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	// Public endpoint: attach the workspace only when the caller belongs to it,
	// rather than recording interest against an arbitrary workspace id.
	if wsID != "" && wsID != wsauth.TrustedWorkspace(r) {
		if _, ok, _ := wsauth.Role(ctx, wsID, userID); !ok {
			wsID = ""
		}
	}

	var (
		userArg any = nil
		wsArg   any = nil
	)
	if userID != "" {
		userArg = userID
	}
	if wsID != "" {
		wsArg = wsID
	}

	_, err := db.Pool.Exec(ctx, `
		INSERT INTO integration_interest (integration_slug, user_id, workspace_id, email)
		VALUES ($1, $2, $3, NULLIF($4, ''))
		ON CONFLICT (integration_slug, user_id, workspace_id) DO UPDATE
		SET email = COALESCE(EXCLUDED.email, integration_interest.email),
		    created_at = NOW()
	`, slug, userArg, wsArg, body.Email)
	if err != nil {
		zap.L().Error("record integration interest", zap.Error(err))
		errorJSON(w, "failed to record interest", http.StatusInternalServerError)
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"saved": true})
}

// Internal API (re-used by per-vendor callbacks)

var (
	ErrIntegrationNotFound = errors.New("integration not found")
	ErrComingSoon          = errors.New("integration coming soon")
)

type InstallRequest struct {
	WorkspaceID string
	UserID      string
	Slug        string
	Settings    json.RawMessage
	Credentials json.RawMessage
	// AllowComingSoon lets internal callers (e.g. seeded test fixtures) bypass
	// the coming_soon flag. Public HTTP callers always run with this false.
	AllowComingSoon bool
}

// Install upserts an installed_integrations row and returns the installation.
func Install(ctx context.Context, req InstallRequest) (*InstalledIntegration, error) {
	var integrationID string
	var slug, name string
	var comingSoon bool
	err := db.Pool.QueryRow(ctx, `
		SELECT id::text, slug, name, coming_soon FROM integrations
		 WHERE slug = $1
		   AND (workspace_id IS NULL OR workspace_id = $2)
		 LIMIT 1
	`, req.Slug, req.WorkspaceID).Scan(&integrationID, &slug, &name, &comingSoon)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrIntegrationNotFound
		}
		return nil, err
	}
	if comingSoon && !req.AllowComingSoon {
		return nil, ErrComingSoon
	}

	settings := req.Settings
	if len(settings) == 0 {
		settings = []byte("{}")
	}

	var (
		id        string
		createdAt time.Time
		credsArg  any = nil
	)
	if len(req.Credentials) > 0 {
		// Encrypt secret fields (accessToken, refresh_token, writeKey, ...) at rest.
		credsArg = string(EncryptCredentialSecrets(req.Credentials))
	}

	err = db.Pool.QueryRow(ctx, `
		INSERT INTO installed_integrations (user_id, integration_id, workspace_id, settings, credentials)
		VALUES ($1, $2, $3, $4::jsonb, $5::jsonb)
		ON CONFLICT (user_id, integration_id, workspace_id) DO UPDATE
		SET settings    = COALESCE(EXCLUDED.settings, installed_integrations.settings),
		    credentials = COALESCE(EXCLUDED.credentials, installed_integrations.credentials),
		    updated_at  = NOW()
		RETURNING id::text, created_at
	`, req.UserID, integrationID, req.WorkspaceID, string(settings), credsArg).Scan(&id, &createdAt)
	if err != nil {
		return nil, err
	}

	return &InstalledIntegration{
		ID:            id,
		IntegrationID: integrationID,
		Slug:          slug,
		Name:          name,
		Settings:      settings,
		InstalledAt:   createdAt,
		InstalledBy:   strPtr(req.UserID),
	}, nil
}

type UninstallRequest struct {
	WorkspaceID    string
	UserID         string
	Slug           string
	InstallationID string
}

// Uninstall deletes an installed_integrations row. The caller is checked
// against the workspace; only members can remove an installation.
func Uninstall(ctx context.Context, req UninstallRequest) (bool, error) {
	if req.InstallationID != "" {
		tag, err := db.Pool.Exec(ctx,
			`DELETE FROM installed_integrations
			   WHERE id = $1 AND workspace_id = $2`,
			req.InstallationID, req.WorkspaceID)
		if err != nil {
			return false, err
		}
		return tag.RowsAffected() > 0, nil
	}

	tag, err := db.Pool.Exec(ctx, `
		DELETE FROM installed_integrations ii
		 USING integrations i
		 WHERE ii.integration_id = i.id
		   AND ii.workspace_id = $1
		   AND i.slug = $2
	`, req.WorkspaceID, req.Slug)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// LookupSettings returns the per-installation settings JSON for a given
// (workspace, slug) pair. Used by the Stripe webhook handler to read e.g.
// `{"freeTrials":{"enabled":true}}`.
func LookupSettings(ctx context.Context, workspaceID, slug string) (json.RawMessage, error) {
	var s []byte
	err := db.Pool.QueryRow(ctx, `
		SELECT COALESCE(ii.settings, '{}'::jsonb)
		  FROM installed_integrations ii
		  JOIN integrations i ON i.id = ii.integration_id
		 WHERE ii.workspace_id = $1 AND i.slug = $2
		 LIMIT 1
	`, workspaceID, slug).Scan(&s)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// Webhook event log

// LogWebhookEvent writes a row to integration_webhook_events. Idempotent on
// (integration_slug, event_id); duplicate inserts are skipped so
// webhook providers can replay safely.
func LogWebhookEvent(
	ctx context.Context,
	workspaceID, slug, eventType, eventID string,
	statusCode int,
	response string,
	payload []byte,
) {
	var wsArg any = nil
	if workspaceID != "" {
		wsArg = workspaceID
	}
	_, err := db.Pool.Exec(ctx, `
		INSERT INTO integration_webhook_events
			(workspace_id, integration_slug, event_type, event_id, status_code, response, payload)
		VALUES ($1, $2, $3, NULLIF($4, ''), $5, $6, $7::jsonb)
		ON CONFLICT (integration_slug, event_id) DO NOTHING
	`, wsArg, slug, eventType, eventID, statusCode, response, string(payload))
	if err != nil {
		zap.L().Warn("log integration webhook event",
			zap.String("slug", slug),
			zap.String("event_id", eventID),
			zap.Error(err))
	}
}

// IsEventProcessed checks the audit table to short-circuit duplicate webhook
// deliveries before any heavy lifting.
func IsEventProcessed(ctx context.Context, slug, eventID string) (bool, error) {
	if eventID == "" {
		return false, nil
	}
	var n int
	err := db.Pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM integration_webhook_events
		 WHERE integration_slug = $1 AND event_id = $2
	`, slug, eventID).Scan(&n)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// requireWorkspace returns the API key's workspace, else the query/context
// value. Only the former is trusted; callers must wsauth.Require the result.
func requireWorkspace(r *http.Request) (string, error) {
	if v := wsauth.TrustedWorkspace(r); v != "" {
		return v, nil
	}
	if v := r.URL.Query().Get("workspaceId"); v != "" {
		return v, nil
	}
	if v, ok := r.Context().Value(auth.WorkspaceIDKey).(string); ok && v != "" {
		return v, nil
	}
	if r.Method != http.MethodGet {
		var hint struct {
			WorkspaceID string `json:"workspaceId"`
		}
		// Body has already been consumed by the time we get here in normal
		// flows, so this path is only used by the JSON peek further up.
		_ = hint
	}
	return "", fmt.Errorf("workspace required")
}

func errorJSON(w http.ResponseWriter, msg string, code int) {
	httpjson.Write(w, code, map[string]any{"error": msg, "message": msg})
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
