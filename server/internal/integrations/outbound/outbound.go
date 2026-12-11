// Package outbound packages the simple "user pastes a URL" integrations:
//
//   - Zapier: REST hooks subscribe / unsubscribe (Zapier-driven).
//   - Make:   user-supplied webhook URL.
//   - Discord: user-supplied incoming webhook URL.
//   - Segment: workspace write-key + Segment-shaped payload.
//
// All four boil down to: store a webhook_configs row with the right
// `receiver` tag and let `internal/events/dispatcher.go` handle delivery and
// per-receiver payload transformation.
package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cryptobox"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/events"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/integrations"
	"github.com/byte-way/trims/server/internal/wsauth"
)

// Zapier: REST hooks
//
// Zapier's REST Hooks pattern asks the third-party app (us) to expose
// "subscribe" + "unsubscribe" endpoints that take a target URL. The Zap engine
// calls those when the user enables / disables the Zap. Our subscribe endpoint
// stores a `webhook_configs` row with `receiver=zapier`. When events fire the
// dispatcher POSTs to that URL.

// HandleZapierSubscribe persists a Zapier hook URL.
//
// POST /api/integrations/zapier/subscribe
//
//	{ "targetUrl": "https://hooks.zapier.com/...", "events": ["link.created"] }
func HandleZapierSubscribe(w http.ResponseWriter, r *http.Request) {
	wsID, userID, ok := requireAuth(w, r)
	if !ok {
		return
	}

	var body struct {
		TargetURL string   `json:"targetUrl"`
		Events    []string `json:"events"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if body.TargetURL == "" || !isHTTPSURL(body.TargetURL) {
		writeError(w, http.StatusBadRequest, "targetUrl must be a valid https URL")
		return
	}
	if !hostIs(body.TargetURL, "zapier.com") {
		writeError(w, http.StatusBadRequest, "targetUrl must point at Zapier")
		return
	}
	if len(body.Events) == 0 {
		body.Events = []string{"link.created", "link.clicked", "lead.created", "sale.created"}
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	installation, err := integrations.Install(ctx, integrations.InstallRequest{
		WorkspaceID:     wsID,
		UserID:          userID,
		Slug:            "zapier",
		AllowComingSoon: true,
	})
	if err != nil {
		zap.L().Error("zapier install row", zap.Error(err))
		writeError(w, http.StatusInternalServerError, "install failed")
		return
	}

	id, err := upsertWebhook(ctx, wsID, installation.ID, "zapier", body.TargetURL, "", body.Events)
	if err != nil {
		zap.L().Error("zapier webhook insert", zap.Error(err))
		writeError(w, http.StatusInternalServerError, "failed to persist hook")
		return
	}
	httpjson.Write(w, http.StatusCreated, map[string]string{"id": id})
}

// HandleZapierUnsubscribe deletes the hook by its TRIMS id (returned by
// /subscribe). Zapier calls this when the Zap is turned off.
//
// DELETE /api/integrations/zapier/unsubscribe?id=...
func HandleZapierUnsubscribe(w http.ResponseWriter, r *http.Request) {
	wsID, _, ok := requireAuth(w, r)
	if !ok {
		return
	}
	id := r.URL.Query().Get("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "id required")
		return
	}
	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	tag, err := db.Pool.Exec(ctx,
		`DELETE FROM webhook_configs WHERE id = $1 AND workspace_id = $2 AND receiver = 'zapier'`,
		id, wsID)
	if err != nil || tag.RowsAffected() == 0 {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]bool{"removed": true})
}

// Make: user-supplied webhook URL

// HandleMakeInstall stores a Make.com webhook URL.
//
// POST /api/integrations/make/install
//
//	{ "webhookUrl": "https://hook.eu1.make.com/abc", "events": [...] }
func HandleMakeInstall(w http.ResponseWriter, r *http.Request) {
	handleSimpleInstall(w, r, simpleInstallSpec{
		Slug:          "make",
		Receiver:      "make",
		Hosts:         []string{"make.com"},
		FormFieldName: "webhookUrl",
		FriendlyName:  "Make",
		DefaultEvents: []string{"link.created", "link.clicked", "lead.created", "sale.created"},
	})
}

// HandleMakeUninstall removes the integration. POST /api/integrations/make/uninstall
func HandleMakeUninstall(w http.ResponseWriter, r *http.Request) {
	handleSimpleUninstall(w, r, "make")
}

// Discord: user-supplied incoming webhook URL

// HandleDiscordInstall stores a Discord webhook URL.
//
// POST /api/integrations/discord/install
//
//	{ "webhookUrl": "https://discord.com/api/webhooks/...", "events": [...] }
func HandleDiscordInstall(w http.ResponseWriter, r *http.Request) {
	handleSimpleInstall(w, r, simpleInstallSpec{
		Slug:          "discord",
		Receiver:      "discord",
		Hosts:         []string{"discord.com", "discordapp.com"},
		FormFieldName: "webhookUrl",
		FriendlyName:  "Discord",
		DefaultEvents: []string{"link.created", "link.clicked", "lead.created", "sale.created"},
	})
}

// HandleDiscordUninstall removes the integration.
func HandleDiscordUninstall(w http.ResponseWriter, r *http.Request) {
	handleSimpleUninstall(w, r, "discord")
}

// Segment: workspace write key

// HandleSegmentInstall persists a Segment write key. We send to
// `https://api.segment.io/v1/track` with HTTP Basic auth where the username is
// the workspace's write key (the dispatcher handles the auth header).
//
// POST /api/integrations/segment/install
//
//	{ "writeKey": "...", "events": [...] }
func HandleSegmentInstall(w http.ResponseWriter, r *http.Request) {
	wsID, userID, ok := requireAuth(w, r)
	if !ok {
		return
	}

	var body struct {
		WriteKey string   `json:"writeKey"`
		Events   []string `json:"events"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	body.WriteKey = strings.TrimSpace(body.WriteKey)
	if body.WriteKey == "" {
		writeError(w, http.StatusBadRequest, "writeKey required")
		return
	}
	if len(body.Events) == 0 {
		body.Events = []string{"link.clicked", "lead.created", "sale.created"}
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	settings, _ := json.Marshal(map[string]any{
		"endpoint": "https://api.segment.io/v1/track",
	})
	credentials, _ := json.Marshal(map[string]any{
		"writeKey": body.WriteKey, // encrypted at rest by integrations.Install
	})
	installation, err := integrations.Install(ctx, integrations.InstallRequest{
		WorkspaceID:     wsID,
		UserID:          userID,
		Slug:            "segment",
		Settings:        settings,
		Credentials:     credentials,
		AllowComingSoon: true,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "install failed")
		return
	}
	id, err := upsertWebhook(ctx, wsID, installation.ID, "segment",
		"https://api.segment.io/v1/track", body.WriteKey, body.Events)
	if err != nil {
		zap.L().Error("segment webhook insert", zap.Error(err))
		writeError(w, http.StatusInternalServerError, "failed to persist hook")
		return
	}
	httpjson.Write(w, http.StatusCreated, map[string]string{"id": id})
}

// HandleSegmentUninstall removes the segment integration.
func HandleSegmentUninstall(w http.ResponseWriter, r *http.Request) {
	handleSimpleUninstall(w, r, "segment")
}

// Shared helpers

type simpleInstallSpec struct {
	Slug          string
	Receiver      string
	Hosts         []string // the URL's host must be one of these or a subdomain
	FormFieldName string
	FriendlyName  string
	DefaultEvents []string
}

func handleSimpleInstall(w http.ResponseWriter, r *http.Request, spec simpleInstallSpec) {
	wsID, userID, ok := requireAuth(w, r)
	if !ok {
		return
	}

	var raw map[string]any
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	hookURL, _ := raw[spec.FormFieldName].(string)
	hookURL = strings.TrimSpace(hookURL)
	if hookURL == "" || !isHTTPSURL(hookURL) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("%s URL is required", spec.FriendlyName))
		return
	}
	if len(spec.Hosts) > 0 && !hostIs(hookURL, spec.Hosts...) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("URL must be hosted on %s", spec.Hosts[0]))
		return
	}

	eventsList := spec.DefaultEvents
	if v, ok := raw["events"].([]any); ok && len(v) > 0 {
		eventsList = eventsList[:0]
		for _, e := range v {
			if s, ok := e.(string); ok {
				eventsList = append(eventsList, s)
			}
		}
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	settings, _ := json.Marshal(map[string]any{
		"webhookUrl": hookURL,
		"events":     eventsList,
	})
	installation, err := integrations.Install(ctx, integrations.InstallRequest{
		WorkspaceID:     wsID,
		UserID:          userID,
		Slug:            spec.Slug,
		Settings:        settings,
		AllowComingSoon: true,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "install failed")
		return
	}
	id, err := upsertWebhook(ctx, wsID, installation.ID, spec.Receiver, hookURL, "", eventsList)
	if err != nil {
		zap.L().Error("simple install: webhook insert",
			zap.String("slug", spec.Slug),
			zap.Error(err))
		writeError(w, http.StatusInternalServerError, "failed to persist hook")
		return
	}
	httpjson.Write(w, http.StatusCreated, map[string]string{"id": id})
}

func handleSimpleUninstall(w http.ResponseWriter, r *http.Request, slug string) {
	wsID, userID, ok := requireAuth(w, r)
	if !ok {
		return
	}
	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	// Drop webhook rows belonging to this integration on this workspace.
	_, _ = db.Pool.Exec(ctx, `
		DELETE FROM webhook_configs wc
		 USING installed_integrations ii
		 JOIN integrations i ON i.id = ii.integration_id
		 WHERE wc.installation_id = ii.id::text
		   AND ii.workspace_id = $1
		   AND i.slug = $2
	`, wsID, slug)

	deleted, err := integrations.Uninstall(ctx, integrations.UninstallRequest{
		WorkspaceID: wsID,
		UserID:      userID,
		Slug:        slug,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "uninstall failed")
		return
	}
	if !deleted {
		writeError(w, http.StatusNotFound, "not installed")
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]bool{"removed": true})
}

func upsertWebhook(ctx context.Context, workspaceID, installationID, receiver, hookURL, secret string, eventsList []string) (string, error) {
	if eventsList == nil {
		eventsList = []string{}
	}
	// One hook per (workspace, installation): replace old rows so re-installs
	// don't accumulate orphan deliveries.
	if _, err := db.Pool.Exec(ctx,
		`DELETE FROM webhook_configs WHERE workspace_id = $1 AND installation_id = $2`,
		workspaceID, installationID); err != nil {
		return "", err
	}
	var id string
	if err := db.Pool.QueryRow(ctx, `
		INSERT INTO webhook_configs (
			workspace_id, url, secret, enabled, events, receiver, installation_id
		)
		VALUES ($1, $2, $3, TRUE, $4, $5, $6)
		RETURNING id::text
	`, workspaceID, hookURL, cryptobox.EncryptOrSelf(secret), eventsList, receiver, installationID).Scan(&id); err != nil {
		return "", err
	}
	// Sanity: identify the receiver from the host whatever the caller claimed.
	_ = events.IdentifyReceiver(hookURL, receiver)
	return id, nil
}

// Auth + JSON helpers

// requireAuth resolves the target workspace and checks the caller is an admin
// of it. Every caller installs or removes an integration (a credential/outbound
// data path), so admin is required. Only an API key's workspace is trusted.
func requireAuth(w http.ResponseWriter, r *http.Request) (workspaceID, userID string, ok bool) {
	wsID := wsauth.TrustedWorkspace(r)
	if wsID == "" {
		wsID, _ = r.Context().Value(auth.WorkspaceIDKey).(string)
	}
	if wsID == "" {
		wsID = r.URL.Query().Get("workspaceId")
		if wsID == "" {
			// Allow workspaceId in body for POSTs.
			var peek struct {
				WorkspaceID string `json:"workspaceId"`
			}
			// Drain body once and re-attach for downstream readers.
			if r.Body != nil {
				buf := make([]byte, 0, 1024)
				tmp := make([]byte, 1024)
				for {
					n, err := r.Body.Read(tmp)
					if n > 0 {
						buf = append(buf, tmp[:n]...)
					}
					if err != nil {
						break
					}
				}
				_ = json.Unmarshal(buf, &peek)
				r.Body = http.NoBody
				if len(buf) > 0 {
					r.Body = newReadCloser(buf)
				}
				wsID = peek.WorkspaceID
			}
		}
	}
	uid, _ := r.Context().Value(auth.UserIDKey).(string)
	if wsID == "" || uid == "" {
		writeError(w, http.StatusUnauthorized, "authentication and workspaceId required")
		return "", "", false
	}
	// The id above is caller-supplied for sessions; verify admin membership.
	if !wsauth.Require(w, r, wsID, "admin") {
		return "", "", false
	}
	return wsID, uid, true
}

func isHTTPSURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	return u.Scheme == "https" && u.Host != ""
}

// hostIs reports whether the URL's host is one of domains or a subdomain of one.
// It replaces substring checks on the whole URL, under which
// https://collector.example/?make.com counted as "hosted on make.com", so the
// free integration installs worked as a generic webhook to any host.
func hostIs(raw string, domains ...string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if h == "" {
		return false
	}
	for _, d := range domains {
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

func writeError(w http.ResponseWriter, code int, msg string) {
	httpjson.Write(w, code, map[string]any{"error": msg, "message": msg})
}

// readCloser wraps a byte slice as an io.ReadCloser; used to "rewind" the
// request body once we've peeked at it for workspaceId.
type readCloser struct {
	buf []byte
	pos int
}

func newReadCloser(b []byte) *readCloser { return &readCloser{buf: b} }
func (r *readCloser) Read(p []byte) (int, error) {
	if r.pos >= len(r.buf) {
		return 0, errEOF
	}
	n := copy(p, r.buf[r.pos:])
	r.pos += n
	return n, nil
}
func (r *readCloser) Close() error { return nil }

var errEOF = errors.New("EOF")

// AppsFlyer: record app IDs to attribute postbacks

// HandleAppsFlyerInstall persists an AppsFlyer app id (or "App ID list") on
// the workspace's installation row so the postback receiver can resolve which
// workspace each ?appId= belongs to. Mirrors Dub's `installAppsFlyerAction`.
//
// POST /api/integrations/appsflyer/install
//
//	{ "webhookUrl": "id123456789" }
//
// (The "url-form" frontend reuses the same field name; the value is the
// AppsFlyer app id, not a URL.)
func HandleAppsFlyerInstall(w http.ResponseWriter, r *http.Request) {
	wsID, userID, ok := requireAuth(w, r)
	if !ok {
		return
	}
	var body struct {
		AppID    string `json:"webhookUrl"` // re-using the form field
		AltAppID string `json:"appId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	appID := strings.TrimSpace(body.AppID)
	if appID == "" {
		appID = strings.TrimSpace(body.AltAppID)
	}
	if appID == "" {
		writeError(w, http.StatusBadRequest, "AppsFlyer App ID is required")
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	// Read existing settings, append the appId, persist.
	var existing struct {
		AppIDs []string `json:"appIds"`
	}
	if raw, err := integrations.LookupSettings(ctx, wsID, "appsflyer"); err == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &existing)
	}
	if !slices.Contains(existing.AppIDs, appID) {
		existing.AppIDs = append(existing.AppIDs, appID)
	}
	settings, _ := json.Marshal(existing)

	if _, err := integrations.Install(ctx, integrations.InstallRequest{
		WorkspaceID:     wsID,
		UserID:          userID,
		Slug:            "appsflyer",
		Settings:        settings,
		AllowComingSoon: true,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "install failed")
		return
	}
	httpjson.Write(w, http.StatusCreated, map[string]any{
		"appIds": existing.AppIDs,
	})
}

// HandleAppsFlyerUninstall removes the AppsFlyer integration entirely.
func HandleAppsFlyerUninstall(w http.ResponseWriter, r *http.Request) {
	handleSimpleUninstall(w, r, "appsflyer")
}
