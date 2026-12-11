package postbacks

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cryptobox"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/events"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/byte-way/trims/server/internal/security"
	"github.com/byte-way/trims/server/internal/wsauth"
)

// outboundClient is SSRF-hardened so user-configured postback URLs cannot reach
// private/reserved IPs (incl. via redirect or DNS rebinding).
var outboundClient = security.NewSafeHTTPClient(10 * time.Second)

// HandlePostbackConfigs routes GET/POST for /api/postbacks
func HandlePostbackConfigs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		listConfigs(w, r)
	case http.MethodPost:
		createConfig(w, r)
	default:
		httpjson.Error(w, "method not allowed", 405)
	}
}

// HandlePostbackConfigItem routes PATCH and DELETE for /api/postbacks/:id
func HandlePostbackConfigItem(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPatch:
		updateConfig(w, r)
	case http.MethodDelete:
		deleteConfig(w, r)
	default:
		httpjson.Error(w, "method not allowed", 405)
	}
}

// HandlePostbackEvents routes GET for /api/postbacks/events
func HandlePostbackEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpjson.Error(w, "method not allowed", 405)
		return
	}
	wsID := resolveWorkspace(r)
	if wsID == "" {
		httpjson.Error(w, "workspace required", 400)
		return
	}
	// Delivery logs are workspace data: members only, API keys only their own.
	if !wsauth.Require(w, r, wsID, "viewer") {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	rows, err := db.Pool.Query(ctx,
		`SELECT id, event_type, status_code, COALESCE(error_message,''), created_at
		 FROM postback_events WHERE workspace_id = $1
		 ORDER BY created_at DESC LIMIT 50`, wsID)
	if err != nil {
		httpjson.Error(w, "query failed", 500)
		return
	}
	defer rows.Close()

	type event struct {
		ID         string `json:"id"`
		EventType  string `json:"eventType"`
		StatusCode int    `json:"statusCode"`
		Error      string `json:"error,omitempty"`
		CreatedAt  string `json:"createdAt"`
	}
	events := []event{}
	for rows.Next() {
		var e event
		var ca time.Time
		if rows.Scan(&e.ID, &e.EventType, &e.StatusCode, &e.Error, &ca) == nil {
			e.CreatedAt = ca.UTC().Format(time.RFC3339)
			events = append(events, e)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"events": events})
}

// SupportedEventTypes are the postback event kinds that are emitted. "click" is
// not emitted and is rejected.
var SupportedEventTypes = []string{"lead", "sale"}

// NormalizeEventType maps both the config form ("lead"/"sale") and the
// dispatch form ("lead.created"/"sale.created") to the canonical short form.
// Unknown values are returned lowercased and trimmed.
func NormalizeEventType(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimSuffix(s, ".created")
	return s
}

func isSupportedEventType(s string) bool {
	n := NormalizeEventType(s)
	for _, v := range SupportedEventTypes {
		if v == n {
			return true
		}
	}
	return false
}

// FirePostbacks sends a postback to every enabled config in the workspace that
// matches the event. It is wired to events.OnConversion, so it runs for each
// lead.created and sale.created event. Configs store "lead" or "sale", and older
// rows may store the dispatch form, so both sides are normalised before matching.
func FirePostbacks(workspaceID, eventType string, payload map[string]any) {
	if db.Pool == nil || !isSupportedEventType(eventType) {
		return
	}
	ctx, cancel := db.WithTimeout(context.Background())
	defer cancel()

	// Postbacks are a paid feature; a workspace that downgraded keeps its configs
	// but stops sending.
	plan, err := saas.GetWorkspacePlan(ctx, workspaceID)
	if err != nil || !saas.HasFeature(plan, saas.FeatureAdvancedAnalytics) {
		return
	}

	rows, err := db.Pool.Query(ctx,
		`SELECT id, url, COALESCE(secret, '') FROM postback_configs
		 WHERE workspace_id = $1 AND enabled = TRUE
		   AND lower(regexp_replace(trim(event_type), '\.created$', '')) = $2`,
		workspaceID, NormalizeEventType(eventType))
	if err != nil {
		zap.L().Error("load postback configs", zap.Error(err))
		return
	}
	defer rows.Close()

	type config struct{ id, url, secret string }
	var configs []config
	for rows.Next() {
		var c config
		if rows.Scan(&c.id, &c.url, &c.secret) == nil {
			c.secret = cryptobox.MaybeDecrypt(c.secret)
			configs = append(configs, c)
		}
	}
	rows.Close()

	for _, c := range configs {
		go sendPostback(workspaceID, c.id, c.url, c.secret, eventType, payload)
	}
}

// sendPostback POSTs one event as JSON and records the outcome. A config with a
// secret gets the same signature header webhooks carry, so a receiver can check
// the request came from TRIMS.
func sendPostback(workspaceID, configID, target, secret, eventType string, payload map[string]any) {
	body, _ := json.Marshal(map[string]any{
		"event":       eventType,
		"timestamp":   time.Now().UTC().Format(time.RFC3339),
		"workspaceId": workspaceID,
		"data":        payload,
	})

	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		logDelivery(workspaceID, configID, eventType, 0, deliveryError(err))
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(events.EventHeader, eventType)
	if secret != "" {
		req.Header.Set(events.SignatureHeader, events.SignatureHeaderValue(secret, time.Now().Unix(), body))
	}

	resp, err := outboundClient.Do(req)
	if err != nil {
		logDelivery(workspaceID, configID, eventType, 0, deliveryError(err))
		return
	}
	resp.Body.Close()
	logDelivery(workspaceID, configID, eventType, resp.StatusCode, "")
}

// logDelivery records one attempt in postback_events, which the Postbacks page
// lists.
func logDelivery(workspaceID, configID, eventType string, statusCode int, errMsg string) {
	if db.Pool == nil {
		return
	}
	ctx, cancel := db.WithTimeout(context.Background())
	defer cancel()
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO postback_events (workspace_id, config_id, event_type, status_code, error_message)
		 VALUES ($1, $2, $3, $4, NULLIF($5, ''))`,
		workspaceID, configID, eventType, statusCode, errMsg); err != nil {
		zap.L().Error("log postback delivery", zap.Error(err))
	}
}

// deliveryError is the reason stored in postback_events, which every member
// can read through /api/postbacks/events. (*url.Error).Error() prints the whole
// postback URL, query string included, and a refused private address names
// the IP the host resolved to. The cause is kept, so timeouts still read as
// timeouts.
func deliveryError(err error) string {
	if errors.Is(err, security.ErrBlockedAddress) {
		return "the address is private or reserved"
	}
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return ue.Op + ": " + ue.Err.Error()
	}
	return err.Error()
}

func listConfigs(w http.ResponseWriter, r *http.Request) {
	wsID := resolveWorkspace(r)
	if wsID == "" {
		httpjson.Error(w, "workspace required", 400)
		return
	}
	// Listing configs requires membership; API keys only their own workspace.
	if !wsauth.Require(w, r, wsID, "viewer") {
		return
	}
	// A postback URL often carries the receiver's token in its query string.
	// Viewers see scheme and host only. Editors, who can change the URL, and
	// API keys see all of it.
	fullURLs := wsauth.TrustedWorkspace(r) != ""
	if !fullURLs {
		role, _, err := wsauth.Role(r.Context(), wsID, currentUser(r))
		if err != nil {
			httpjson.Error(w, "database error", 500)
			return
		}
		fullURLs = wsauth.Rank[role] >= wsauth.Rank["editor"]
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	rows, err := db.Pool.Query(ctx,
		`SELECT id, url, event_type, enabled, created_at
		 FROM postback_configs WHERE workspace_id = $1 ORDER BY created_at`, wsID)
	if err != nil {
		httpjson.Error(w, "query failed", 500)
		return
	}
	defer rows.Close()

	type cfg struct {
		ID        string `json:"id"`
		URL       string `json:"url"`
		EventType string `json:"eventType"`
		Enabled   bool   `json:"enabled"`
		CreatedAt string `json:"createdAt"`
	}
	cfgs := []cfg{}
	for rows.Next() {
		var c cfg
		var ca time.Time
		if rows.Scan(&c.ID, &c.URL, &c.EventType, &c.Enabled, &ca) == nil {
			c.CreatedAt = ca.UTC().Format(time.RFC3339)
			if !fullURLs {
				c.URL = maskPostbackURL(c.URL)
			}
			cfgs = append(cfgs, c)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"postbacks": cfgs})
}

// maskPostbackURL keeps the scheme and host of a URL and drops the path and
// query, where a receiver's token lives.
func maskPostbackURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host + "/…"
}

func createConfig(w http.ResponseWriter, r *http.Request) {
	userID, ok := r.Context().Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		httpjson.Error(w, "unauthorized", 401)
		return
	}

	var req struct {
		WorkspaceID string `json:"workspaceId"`
		URL         string `json:"url"`
		EventType   string `json:"eventType"`
		Secret      string `json:"secret"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Error(w, "invalid request body", 400)
		return
	}
	if trusted := wsauth.TrustedWorkspace(r); trusted != "" {
		req.WorkspaceID = trusted
	} else if req.WorkspaceID == "" {
		req.WorkspaceID = resolveWorkspace(r)
	}
	if req.WorkspaceID == "" || req.URL == "" || req.EventType == "" {
		httpjson.Error(w, "workspaceId, url, and eventType required", 400)
		return
	}
	// Editor in the target workspace, or a caller could plant a postback URL in
	// someone else's workspace and exfiltrate their conversion data (IDOR).
	if !wsauth.Require(w, r, req.WorkspaceID, "editor") {
		return
	}
	if !requirePostbacksFeature(w, r, req.WorkspaceID) {
		return
	}
	if !strings.HasPrefix(req.URL, "http://") && !strings.HasPrefix(req.URL, "https://") {
		httpjson.Error(w, "url must be an absolute http(s) URL", 400)
		return
	}
	// Clicks are never sent as postbacks, so a click config could never fire.
	if NormalizeEventType(req.EventType) == "click" {
		httpjson.Error(w, "click postbacks are not supported; eventType must be lead or sale", 400)
		return
	}
	if !isSupportedEventType(req.EventType) {
		httpjson.Error(w, "eventType must be lead or sale", 400)
		return
	}
	req.EventType = NormalizeEventType(req.EventType)
	// Every postback is signed (Trims-Signature). Without a caller-supplied
	// secret we mint one and return it exactly once.
	secret := strings.TrimSpace(req.Secret)
	if secret == "" {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			httpjson.Error(w, "failed to generate secret", 500)
			return
		}
		secret = "whsec_" + hex.EncodeToString(b)
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	// Each config is one outbound POST per conversion; the cap bounds how far
	// one event fans out (not atomic: a burst can overshoot by a few).
	var count int
	if err := db.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM postback_configs WHERE workspace_id = $1`, req.WorkspaceID).Scan(&count); err != nil {
		httpjson.Error(w, "failed to create postback", 500)
		return
	}
	if count >= MaxPostbacksPerWorkspace {
		httpjson.Error(w, "this workspace has reached the limit of "+strconv.Itoa(MaxPostbacksPerWorkspace)+" postbacks", 409)
		return
	}
	var id string
	err := db.Pool.QueryRow(ctx,
		`INSERT INTO postback_configs (workspace_id, url, event_type, secret)
		 VALUES ($1, $2, $3, NULLIF($4, '')) RETURNING id`,
		req.WorkspaceID, req.URL, req.EventType, cryptobox.EncryptOrSelf(secret)).Scan(&id)
	if err != nil {
		zap.L().Error("create postback config", zap.Error(err))
		httpjson.Error(w, "failed to create postback", 500)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(201)
	// secret is shown once; list never returns it.
	json.NewEncoder(w).Encode(map[string]string{"id": id, "eventType": req.EventType, "secret": secret})
}

func updateConfig(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(r.URL.Path, "/")
	configID := parts[len(parts)-1]

	var req struct {
		Enabled *bool   `json:"enabled"`
		URL     *string `json:"url"`
		Secret  *string `json:"secret"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Error(w, "invalid request body", 400)
		return
	}

	// Authorize against the config's workspace (404 rather than 403 so we don't
	// disclose whether a config id exists in another tenant).
	ws, found := configWorkspace(r.Context(), configID)
	if !found {
		httpjson.Error(w, "postback not found", 404)
		return
	}
	// Editing a postback needs editor in the config's own workspace.
	if !wsauth.Require(w, r, ws, "editor") {
		return
	}
	// Switching a postback off stays open after a downgrade; anything else
	// needs the plan of the config's own workspace.
	onlyDisables := req.Enabled != nil && !*req.Enabled && req.URL == nil && req.Secret == nil
	if !onlyDisables && !requirePostbacksFeature(w, r, ws) {
		return
	}
	if req.Secret != nil && strings.TrimSpace(*req.Secret) == "" {
		// An empty secret is refused rather than switching signing off.
		httpjson.Error(w, "secret cannot be empty", 400)
		return
	}
	if req.URL != nil && !strings.HasPrefix(*req.URL, "http://") && !strings.HasPrefix(*req.URL, "https://") {
		httpjson.Error(w, "url must be an absolute http(s) URL", 400)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	if req.Enabled != nil {
		// workspace_id keeps the write tenant-scoped even if the id is reused.
		db.Pool.Exec(ctx, `UPDATE postback_configs SET enabled = $1, updated_at = NOW() WHERE id = $2::uuid AND workspace_id::text = $3`, *req.Enabled, configID, ws)
	}
	if req.URL != nil {
		db.Pool.Exec(ctx, `UPDATE postback_configs SET url = $1, updated_at = NOW() WHERE id = $2::uuid AND workspace_id::text = $3`, *req.URL, configID, ws)
	}
	if req.Secret != nil {
		db.Pool.Exec(ctx, `UPDATE postback_configs SET secret = NULLIF($1, ''), updated_at = NOW() WHERE id = $2::uuid AND workspace_id::text = $3`,
			cryptobox.EncryptOrSelf(strings.TrimSpace(*req.Secret)), configID, ws)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"success": true})
}

func deleteConfig(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(r.URL.Path, "/")
	configID := parts[len(parts)-1]

	ws, found := configWorkspace(r.Context(), configID)
	if !found {
		httpjson.Error(w, "postback not found", 404)
		return
	}
	// Deleting needs editor in the config's workspace.
	if !wsauth.Require(w, r, ws, "editor") {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	tag, err := db.Pool.Exec(ctx, `
		DELETE FROM postback_configs
		WHERE id = $1::uuid AND workspace_id::text = $2`, configID, ws)
	if err != nil || tag.RowsAffected() == 0 {
		httpjson.Error(w, "postback not found", 404)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"success": true})
}

// currentUser pulls the authenticated user id from the request context.
func currentUser(r *http.Request) string {
	if uid, ok := r.Context().Value(auth.UserIDKey).(string); ok {
		return uid
	}
	return ""
}

// configWorkspace returns the workspace a postback config belongs to.
func configWorkspace(ctx context.Context, configID string) (string, bool) {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var ws string
	if err := db.Pool.QueryRow(dbCtx, `SELECT workspace_id::text FROM postback_configs WHERE id = $1::uuid`, configID).Scan(&ws); err != nil {
		return "", false
	}
	return ws, true
}

// MaxPostbacksPerWorkspace caps postback configs per workspace. Far above
// normal use; it bounds the fan-out of one conversion.
const MaxPostbacksPerWorkspace = 50

// requirePostbacksFeature checks the plan of the workspace a postback is written
// to. The route's gateFeatureOnWrite resolves the plan from ?workspace= or the
// user's best plan anywhere, while the handlers write to the workspace in the
// body (create) or the config's own workspace (update), so a member of any paid
// workspace could create or edit postbacks in a free one.
func requirePostbacksFeature(w http.ResponseWriter, r *http.Request, wsID string) bool {
	plan, err := saas.GetWorkspacePlan(r.Context(), wsID)
	if err != nil {
		httpjson.Error(w, "failed to resolve subscription plan", 500)
		return false
	}
	if !saas.HasFeature(plan, saas.FeatureAdvancedAnalytics) {
		saas.WriteUpgradeRequired(w, saas.FeatureAdvancedAnalytics, saas.UpgradeMessage(saas.FeatureAdvancedAnalytics, "Postbacks"))
		return false
	}
	return true
}

// resolveWorkspace prefers the API key's workspace; anything else is a claim
// that must pass wsauth.Require.
func resolveWorkspace(r *http.Request) string {
	if ws := wsauth.TrustedWorkspace(r); ws != "" {
		return ws
	}
	if ws := r.URL.Query().Get("workspaceId"); ws != "" {
		return ws
	}
	if ws, ok := r.Context().Value(auth.WorkspaceIDKey).(string); ok {
		return ws
	}
	return ""
}
