package webhooks

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/events"
	"github.com/byte-way/trims/server/internal/httpjson"

	"github.com/byte-way/trims/server/internal/auditlog"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/clientip"
	"github.com/byte-way/trims/server/internal/cryptobox"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/byte-way/trims/server/internal/security"
	"github.com/byte-way/trims/server/internal/wsauth"
)

// testClient is SSRF-hardened so the "send test event" button cannot be abused
// to probe internal services / cloud metadata via a webhook URL.
var testClient = security.NewSafeHTTPClient(10 * time.Second)

// Delivery struct shared between list and inline
type Delivery struct {
	ID         string `json:"id"`
	Timestamp  string `json:"timestamp"`
	Event      string `json:"event"`
	Status     string `json:"status"`
	StatusCode int    `json:"status_code"`
	DurationMs int    `json:"duration_ms"`
}

// Route handlers

// HandleWebhookConfigs routes GET (list) and POST (create) for /api/webhooks
func HandleWebhookConfigs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		listConfigs(w, r)
	case http.MethodPost:
		createConfig(w, r)
	default:
		httpjson.Error(w, "method not allowed", 405)
	}
}

// HandleWebhookConfigItem routes PATCH, DELETE, POST for /api/webhooks/:id and /api/webhooks/:id/test
func HandleWebhookConfigItem(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/test") {
		testConfig(w, r)
		return
	}
	switch r.Method {
	case http.MethodPatch:
		updateConfig(w, r)
	case http.MethodDelete:
		deleteConfig(w, r)
	default:
		httpjson.Error(w, "method not allowed", 405)
	}
}

// HandleWebhookDeliveries routes GET for /api/webhooks/deliveries
func HandleWebhookDeliveries(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpjson.Error(w, "method not allowed", 405)
		return
	}
	wsID := resolveWorkspaceID(r)
	if !wsauth.Require(w, r, wsID, "viewer") {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	rows, err := db.Pool.Query(ctx,
		`SELECT id, url, event_type, status_code, COALESCE(error_message,''), created_at
		 FROM webhook_deliveries WHERE workspace_id = $1
		 ORDER BY created_at DESC LIMIT 50`, wsID)
	if err != nil {
		httpjson.Error(w, "query failed", 500)
		return
	}
	defer rows.Close()

	deliveries := []Delivery{}
	for rows.Next() {
		var d Delivery
		var errMsg string
		var ca time.Time
		if rows.Scan(&d.ID, &d.Event, &d.Event, &d.StatusCode, &errMsg, &ca) == nil {
			d.Timestamp = ca.UTC().Format(time.RFC3339)
			if d.StatusCode >= 200 && d.StatusCode < 300 {
				d.Status = "success"
			} else {
				d.Status = "failed"
			}
			deliveries = append(deliveries, d)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"deliveries": deliveries})
}

// List with inline deliveries (matches frontend shape)

func listConfigs(w http.ResponseWriter, r *http.Request) {
	wsID := resolveWorkspaceID(r)
	if !wsauth.Require(w, r, wsID, "viewer") {
		return
	}

	// Integration rows hold bearer URLs: anyone with a Slack or Discord incoming
	// webhook URL can post into that channel. Below admin (the role that installs
	// and removes them) they are shown as scheme and host only. API keys keep
	// the full URL, as before.
	fullIntegrationURLs := wsauth.TrustedWorkspace(r) != ""
	if !fullIntegrationURLs {
		userID, _ := r.Context().Value(auth.UserIDKey).(string)
		role, _, err := wsauth.Role(r.Context(), wsID, userID)
		if err != nil {
			httpjson.Error(w, "database error", 500)
			return
		}
		fullIntegrationURLs = wsauth.Rank[role] >= wsauth.Rank["admin"]
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	rows, err := db.Pool.Query(ctx,
		`SELECT id, url, enabled, events, created_at, (disabled_at IS NOT NULL), COALESCE(failure_count, 0), COALESCE(receiver, '')
		 FROM webhook_configs WHERE workspace_id = $1 ORDER BY created_at`, wsID)
	if err != nil {
		httpjson.Error(w, "query failed", 500)
		return
	}
	defer rows.Close()

	type webhookOut struct {
		ID              string     `json:"id"`
		URL             string     `json:"url"`
		Events          []string   `json:"events"`
		Active          bool       `json:"active"`
		Disabled        bool       `json:"disabled"`
		FailureCount    int        `json:"failure_count"`
		CreatedAt       string     `json:"created_at"`
		LastTriggeredAt *string    `json:"last_triggered_at"`
		Deliveries      []Delivery `json:"deliveries"`
	}

	webhooksList := []webhookOut{}
	masked := []bool{}
	for rows.Next() {
		var wh webhookOut
		var ca time.Time
		var receiver string
		if rows.Scan(&wh.ID, &wh.URL, &wh.Active, &wh.Events, &ca, &wh.Disabled, &wh.FailureCount, &receiver) == nil {
			wh.CreatedAt = ca.UTC().Format(time.RFC3339)
			wh.Deliveries = []Delivery{}
			webhooksList = append(webhooksList, wh)
			masked = append(masked, !fullIntegrationURLs && isIntegrationReceiver(receiver))
		}
	}
	rows.Close()

	// Fetch recent deliveries for each webhook (last 10 per URL)
	for i := range webhooksList {
		dRows, err := db.Pool.Query(ctx,
			`SELECT id, event_type, status_code, created_at
			 FROM webhook_deliveries WHERE workspace_id = $1 AND url = $2
			 ORDER BY created_at DESC LIMIT 10`, wsID, webhooksList[i].URL)
		if err != nil {
			continue
		}
		for dRows.Next() {
			var d Delivery
			var dca time.Time
			if dRows.Scan(&d.ID, &d.Event, &d.StatusCode, &dca) == nil {
				d.Timestamp = dca.UTC().Format(time.RFC3339)
				if d.StatusCode >= 200 && d.StatusCode < 300 {
					d.Status = "success"
				} else {
					d.Status = "failed"
				}
				webhooksList[i].Deliveries = append(webhooksList[i].Deliveries, d)
			}
		}
		dRows.Close()
		if len(webhooksList[i].Deliveries) > 0 {
			last := webhooksList[i].Deliveries[0].Timestamp
			webhooksList[i].LastTriggeredAt = &last
		}
	}
	// After the deliveries lookup, which matches on the full URL.
	for i := range webhooksList {
		if masked[i] {
			webhooksList[i].URL = maskWebhookURL(webhooksList[i].URL)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"webhooks": webhooksList})
}

// maskWebhookURL keeps the scheme and host of a URL and drops the rest, which
// for an incoming-webhook URL is the secret part.
func maskWebhookURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host + "/…"
}

// Create

func createConfig(w http.ResponseWriter, r *http.Request) {
	userID, ok := r.Context().Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		httpjson.Error(w, "unauthorized", 401)
		return
	}

	var req struct {
		WorkspaceID string   `json:"workspaceId"`
		URL         string   `json:"url"`
		Secret      string   `json:"secret"`
		Events      []string `json:"events"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Error(w, "invalid request body", 400)
		return
	}
	if trusted := wsauth.TrustedWorkspace(r); trusted != "" {
		req.WorkspaceID = trusted
	}
	if req.WorkspaceID == "" || req.URL == "" {
		httpjson.Error(w, "workspaceId and url required", 400)
		return
	}
	if !wsauth.Require(w, r, req.WorkspaceID, "editor") {
		return
	}
	// The route's gateFeatureOnWrite reads the plan of the workspace in the query
	// string, or the user's best plan anywhere, but the row goes into the
	// workspace named in the body. Check that workspace's own plan.
	if !requireWebhooksFeature(w, r, req.WorkspaceID) {
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if !validWebhookURL(req.URL) {
		httpjson.Error(w, "webhook URL must use HTTPS", 400)
		return
	}
	evs, bad := normalizeEvents(req.Events)
	if bad != "" {
		httpjson.Error(w, "unsupported event: "+bad+" (supported: "+strings.Join(events.SupportedEvents, ", ")+")", 400)
		return
	}
	req.Events = evs
	// Every webhook is signed. When the caller does not bring their own secret
	// we mint a 32-byte random one and return it exactly once.
	secret := strings.TrimSpace(req.Secret)
	if secret == "" {
		s, err := generateSecret()
		if err != nil {
			httpjson.Error(w, "failed to generate secret", 500)
			return
		}
		secret = s
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	// Each row is one outbound POST per event, so the number of rows is how far
	// one event fans out. Without a cap a single editor could turn every link or
	// lead event into thousands of requests from TRIMS. Not atomic: a burst can
	// overshoot by a few, which is fine for a ceiling.
	var count int
	if err := db.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM webhook_configs WHERE workspace_id = $1`, req.WorkspaceID).Scan(&count); err != nil {
		httpjson.Error(w, "failed to create webhook", 500)
		return
	}
	if count >= MaxWebhooksPerWorkspace {
		httpjson.Error(w, "this workspace has reached the limit of "+strconv.Itoa(MaxWebhooksPerWorkspace)+" webhooks", 409)
		return
	}
	var id string
	var ca time.Time
	err := db.Pool.QueryRow(ctx,
		`INSERT INTO webhook_configs (workspace_id, url, secret, events)
		 VALUES ($1, $2, $3, $4) RETURNING id, created_at`,
		req.WorkspaceID, req.URL, cryptobox.EncryptOrSelf(secret), req.Events).Scan(&id, &ca)
	if err != nil {
		zap.L().Error("create webhook config", zap.Error(err))
		httpjson.Error(w, "failed to create webhook", 500)
		return
	}

	auditlog.Record(r.Context(), auditlog.RecordParams{
		WorkspaceID:  req.WorkspaceID,
		UserID:       userID,
		Action:       "webhook.created",
		ResourceType: "webhook",
		ResourceID:   id,
		Description:  "Created webhook → " + req.URL,
		IPAddress:    auditClientIP(r),
		UserAgent:    r.UserAgent(),
	})

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(201)
	json.NewEncoder(w).Encode(map[string]any{
		"webhook": map[string]any{
			"id":                id,
			"url":               req.URL,
			"events":            req.Events,
			"active":            true,
			"disabled":          false,
			"failure_count":     0,
			"created_at":        ca.UTC().Format(time.RFC3339),
			"last_triggered_at": nil,
			"deliveries":        []any{},
		},
		// Shown once; never returned by list/get.
		"secret": secret,
	})
}

// MaxWebhooksPerWorkspace caps webhook_configs rows per workspace (integration
// rows included). Far above normal use; it bounds the fan-out of one event.
const MaxWebhooksPerWorkspace = 50

// validWebhookURL is the HTTPS check shared by create and update (plain http
// only to localhost, for local development). It parses the URL: the prefix
// check it replaces let http://localhost.evil.example/ and
// http://localhost@evil.example/ through, so signed lead data went over plain
// HTTP to any public host.
func validWebhookURL(u string) bool {
	p, err := url.Parse(u)
	if err != nil || p.Host == "" {
		return false
	}
	switch strings.ToLower(p.Scheme) {
	case "https":
		return true
	case "http":
		return strings.EqualFold(p.Hostname(), "localhost")
	}
	return false
}

// normalizeEvents trims/dedupes event names and returns the first unsupported
// one (if any). An empty list means "all events".
func normalizeEvents(in []string) ([]string, string) {
	out := []string{}
	seen := map[string]bool{}
	for _, e := range in {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" || seen[e] {
			continue
		}
		if !events.IsSupportedEvent(e) {
			return nil, e
		}
		seen[e] = true
		out = append(out, e)
	}
	return out, ""
}

// generateSecret returns a 32-byte random secret, hex encoded with a whsec_ prefix.
func generateSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "whsec_" + hex.EncodeToString(b), nil
}

// Update (toggle, URL change, etc.)

func updateConfig(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(r.URL.Path, "/")
	configID := parts[len(parts)-1]
	wsID, ok := authorizeConfig(w, r, configID, "editor")
	if !ok {
		return
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)

	var req struct {
		URL     *string  `json:"url"`
		Secret  *string  `json:"secret"`
		Active  *bool    `json:"active"`
		Enabled *bool    `json:"enabled"`
		Events  []string `json:"events"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Error(w, "invalid request body", 400)
		return
	}
	if req.URL != nil {
		u := strings.TrimSpace(*req.URL)
		if !validWebhookURL(u) {
			httpjson.Error(w, "webhook URL must use HTTPS", 400)
			return
		}
		req.URL = &u
	}
	if req.Events != nil {
		evs, bad := normalizeEvents(req.Events)
		if bad != "" {
			httpjson.Error(w, "unsupported event: "+bad+" (supported: "+strings.Join(events.SupportedEvents, ", ")+")", 400)
			return
		}
		req.Events = evs
	}
	// Frontend sends "active", backend stores "enabled".
	active := req.Active
	if active == nil {
		active = req.Enabled
	}
	// Switching a webhook off stays open after a downgrade (like DELETE);
	// every other change needs the plan of the webhook's workspace.
	onlyDisables := req.URL == nil && req.Secret == nil && req.Events == nil && active != nil && !*active
	if !onlyDisables && !requireWebhooksFeature(w, r, wsID) {
		return
	}
	if req.Secret != nil && strings.TrimSpace(*req.Secret) == "" {
		// Every webhook is signed; an empty secret is refused rather than switching
		// signing off.
		httpjson.Error(w, "secret cannot be empty", 400)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	changed := []string{}
	exec := func(field, q string, args ...any) bool {
		if _, err := db.Pool.Exec(ctx, q, args...); err != nil {
			zap.L().Error("update webhook config", zap.String("field", field), zap.Error(err))
			httpjson.Error(w, "failed to update webhook", 500)
			return false
		}
		changed = append(changed, field)
		return true
	}
	if req.URL != nil && !exec("url", `UPDATE webhook_configs SET url = $1, updated_at = NOW() WHERE id = $2 AND workspace_id::text = $3`, *req.URL, configID, wsID) {
		return
	}
	if req.Secret != nil && !exec("secret", `UPDATE webhook_configs SET secret = $1, updated_at = NOW() WHERE id = $2 AND workspace_id::text = $3`, cryptobox.EncryptOrSelf(strings.TrimSpace(*req.Secret)), configID, wsID) {
		return
	}
	if active != nil {
		if *active {
			// Re-enabling also lifts an automatic disable and resets the counters,
			// otherwise the dispatcher (which filters disabled_at is null) keeps
			// skipping a webhook the UI shows as active.
			if !exec("active", `UPDATE webhook_configs SET enabled = TRUE, disabled_at = NULL, consecutive_failures = 0, failure_count = 0, updated_at = NOW() WHERE id = $1 AND workspace_id::text = $2`, configID, wsID) {
				return
			}
		} else if !exec("active", `UPDATE webhook_configs SET enabled = FALSE, updated_at = NOW() WHERE id = $1 AND workspace_id::text = $2`, configID, wsID) {
			return
		}
	}
	if req.Events != nil && !exec("events", `UPDATE webhook_configs SET events = $1, updated_at = NOW() WHERE id = $2 AND workspace_id::text = $3`, req.Events, configID, wsID) {
		return
	}

	if len(changed) > 0 {
		auditlog.Record(r.Context(), auditlog.RecordParams{
			WorkspaceID:  wsID,
			UserID:       userID,
			Action:       "webhook.updated",
			ResourceType: "webhook",
			ResourceID:   configID,
			Description:  "Updated webhook (" + strings.Join(changed, ", ") + ")",
			IPAddress:    auditClientIP(r),
			UserAgent:    r.UserAgent(),
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"success": true})
}

// Delete

func deleteConfig(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(r.URL.Path, "/")
	configID := parts[len(parts)-1]
	wsID, ok := authorizeConfig(w, r, configID, "editor")
	if !ok {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	var url string
	_ = db.Pool.QueryRow(ctx, `SELECT COALESCE(url,'') FROM webhook_configs WHERE id = $1 AND workspace_id::text = $2`, configID, wsID).Scan(&url)
	_, err := db.Pool.Exec(ctx, `DELETE FROM webhook_configs WHERE id = $1 AND workspace_id::text = $2`, configID, wsID)
	if err != nil {
		httpjson.Error(w, "failed to delete webhook", 500)
		return
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	auditlog.Record(r.Context(), auditlog.RecordParams{
		WorkspaceID:  wsID,
		UserID:       userID,
		Action:       "webhook.deleted",
		ResourceType: "webhook",
		ResourceID:   configID,
		Description:  "Deleted webhook → " + url,
		IPAddress:    auditClientIP(r),
		UserAgent:    r.UserAgent(),
	})

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"success": true})
}

// Test webhook endpoint

func testConfig(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(r.URL.Path, "/")
	// /api/webhooks/{id}/test -> id is at len-2
	if len(parts) < 2 {
		httpjson.Error(w, "webhook ID required", 400)
		return
	}
	configID := parts[len(parts)-2]
	cfgWorkspace, ok := authorizeConfig(w, r, configID, "editor")
	if !ok {
		return
	}
	if !requireWebhooksFeature(w, r, cfgWorkspace) {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	var url, secret, workspaceID string
	err := db.Pool.QueryRow(ctx,
		`SELECT url, COALESCE(secret,''), workspace_id::text FROM webhook_configs WHERE id = $1`, configID).Scan(&url, &secret, &workspaceID)
	if err != nil {
		httpjson.Error(w, "webhook not found", 404)
		return
	}
	// Stored encrypted at rest; decrypt (tolerant of legacy plaintext) for use.
	secret = cryptobox.MaybeDecrypt(secret)

	// Send a test event
	// Same envelope as real events: {id,type,workspaceId,timestamp,data}.
	testEventID := "evt_test_" + uuid.NewString()
	testPayload := events.Event{
		ID:          testEventID,
		Type:        "webhook.test",
		WorkspaceID: workspaceID,
		Timestamp:   time.Now().UTC(),
		Data:        map[string]any{"message": "This is a test webhook from Trims"},
	}
	body, _ := json.Marshal(testPayload)

	req, reqErr := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if reqErr != nil {
		httpjson.Error(w, "invalid webhook URL: "+reqErr.Error(), 400)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Trims-Webhook/1.0")
	req.Header.Set("X-Trims-Event", "webhook.test")
	req.Header.Set(events.EventHeader, "webhook.test")
	req.Header.Set(events.EventIDHeader, testEventID)
	req.Header.Set(events.DeliveryHeader, events.DeliveryID(testEventID, configID))
	// Same signature scheme as real deliveries. The raw secret is never sent.
	if secret != "" {
		req.Header.Set(events.SignatureHeader, events.SignatureHeaderValue(secret, time.Now().Unix(), body))
	}

	start := time.Now()
	resp, doErr := testClient.Do(req)
	durationMs := int(time.Since(start).Milliseconds())

	// Record the attempt in the deliveries log (best-effort).
	recordDelivery := func(statusCode int, errMsg string) {
		_, _ = db.Pool.Exec(ctx,
			`INSERT INTO webhook_deliveries (workspace_id, url, event_type, status_code, error_message, attempt, config_id, event_id)
			 VALUES (NULLIF($1,'')::uuid, $2, $3, $4, NULLIF($5,''), 1, $6::uuid, $7)`,
			workspaceID, url, "webhook.test", statusCode, errMsg, configID, testEventID)
	}

	if doErr != nil {
		recordDelivery(0, doErr.Error())
		// Give the user an actionable reason instead of a generic failure.
		httpjson.Error(w, "Could not reach "+url+": "+humanizeWebhookError(doErr), 502)
		return
	}
	resp.Body.Close()
	recordDelivery(resp.StatusCode, "")

	// Any HTTP response means the endpoint is reachable. Report the status so
	// the user can see a non-2xx from their own server, but don't treat a
	// reachable-but-erroring endpoint as a hard failure of the test itself.
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	json.NewEncoder(w).Encode(map[string]any{
		"success":    resp.StatusCode >= 200 && resp.StatusCode < 300,
		"statusCode": resp.StatusCode,
		"durationMs": durationMs,
	})
}

// resolveWorkspaceID: an API key's own workspace wins; otherwise the query
// string. The result is only a claim: callers must pass it through
// wsauth.Require before touching data.
func resolveWorkspaceID(r *http.Request) string {
	if ws := wsauth.TrustedWorkspace(r); ws != "" {
		return ws
	}
	if ws := r.URL.Query().Get("workspaceId"); ws != "" {
		return ws
	}
	if ws := r.URL.Query().Get("workspace"); ws != "" {
		return ws
	}
	return ""
}

// authorizeConfig loads a webhook's workspace and checks the caller's role in
// it. Unknown ids and other tenants' ids both return 404.
//
// Rows written by an integration install (receiver slack, zapier, make,
// discord, segment) need admin, the role the install itself needs. With editor
// an editor could repoint the Segment row's URL, and the dispatcher would then
// send the workspace's Segment write key (HTTP Basic auth) to that URL.
func authorizeConfig(w http.ResponseWriter, r *http.Request, configID, minRole string) (string, bool) {
	if strings.TrimSpace(configID) == "" {
		httpjson.Error(w, "webhook ID required", 400)
		return "", false
	}
	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	var wsID, receiver string
	if err := db.Pool.QueryRow(ctx,
		`SELECT workspace_id::text, COALESCE(receiver, '') FROM webhook_configs WHERE id::text = $1`, configID).Scan(&wsID, &receiver); err != nil {
		httpjson.Error(w, "webhook not found", 404)
		return "", false
	}
	if isIntegrationReceiver(receiver) && wsauth.Rank[minRole] < wsauth.Rank["admin"] {
		minRole = "admin"
	}
	if !wsauth.Require(w, r, wsID, minRole) {
		return "", false
	}
	return wsID, true
}

// isIntegrationReceiver reports whether a webhook_configs row belongs to an
// integration install rather than to the generic webhooks API.
func isIntegrationReceiver(receiver string) bool {
	switch strings.TrimSpace(receiver) {
	case "", string(events.ReceiverUser):
		return false
	}
	return true
}

// requireWebhooksFeature applies the plan gate of POST /api/webhooks to edits
// and test sends of an existing webhook. /api/webhooks/{id} is registered
// without gateFeatureOnWrite, so a free workspace could take any row (for
// example one made by a free integration install) and repoint it at any URL.
// The plan is the plan of the workspace that owns the webhook. DELETE is not
// gated, so a downgraded workspace can still clean up.
func requireWebhooksFeature(w http.ResponseWriter, r *http.Request, wsID string) bool {
	plan, err := saas.GetWorkspacePlan(r.Context(), wsID)
	if err != nil {
		httpjson.Error(w, "failed to resolve subscription plan", 500)
		return false
	}
	if !saas.HasFeature(plan, saas.FeatureAPIAccess) {
		saas.WriteUpgradeRequired(w, saas.FeatureAPIAccess, saas.UpgradeMessage(saas.FeatureAPIAccess, "Webhooks"))
		return false
	}
	return true
}

// auditClientIP extracts the client IP for audit logging. Delegates to
// internal/clientip so forwarded headers are only trusted from our own proxies.
func auditClientIP(r *http.Request) string {
	return clientip.From(r)
}

// humanizeWebhookError turns a raw Go transport error into something an end
// user can act on (e.g. "no server is listening" instead of a dial error dump).
func humanizeWebhookError(err error) string {
	if errors.Is(err, security.ErrBlockedAddress) {
		// The raw error names the private address the host resolved to, so the
		// test button told an editor what an internal host name resolves to.
		return "the address is private or reserved"
	}
	raw := err.Error()
	low := strings.ToLower(raw)
	switch {
	case strings.Contains(low, "connection refused"):
		return "no server is listening at that address"
	case strings.Contains(low, "no such host"), strings.Contains(low, "lookup"):
		return "the host name could not be resolved"
	case strings.Contains(low, "timeout"), strings.Contains(low, "deadline exceeded"):
		return "the request timed out after 10s"
	case strings.Contains(low, "certificate"), strings.Contains(low, "tls"), strings.Contains(low, "x509"):
		return "the TLS certificate could not be verified"
	default:
		return raw
	}
}
