package workflows

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/email"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/byte-way/trims/server/internal/security"
	"github.com/byte-way/trims/server/internal/wsauth"
)

// MaxWorkflowsPerWorkspace caps workflows per workspace; each one runs on
// every matching event, so this bounds how far one event fans out.
const MaxWorkflowsPerWorkspace = 100

// MaxWorkflowEmailsPerHour caps send_email deliveries per workspace and hour.
const MaxWorkflowEmailsPerHour = 200

// slackTextEscaper applies Slack's text escaping to event values.
var slackTextEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// outboundClient is SSRF-hardened: user-supplied workflow/webhook/Slack URLs
// cannot be used to reach private/reserved IPs (incl. via DNS rebinding or
// redirects to the cloud metadata endpoint).
var outboundClient = security.NewSafeHTTPClient(10 * time.Second)

// Workflow represents an event-driven automation rule.
type Workflow struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspaceId"`
	Name        string          `json:"name"`
	Description *string         `json:"description,omitempty"`
	Trigger     string          `json:"trigger"`
	Action      string          `json:"action"`
	Conditions  json.RawMessage `json:"conditions,omitempty"`
	ActionData  json.RawMessage `json:"actionData,omitempty"`
	Enabled     bool            `json:"enabled"`
	CreatedAt   time.Time       `json:"createdAt"`
	UpdatedAt   time.Time       `json:"updatedAt"`
}

// Valid triggers
var ValidTriggers = map[string]bool{
	"link.created":     true,
	"link.clicked":     true,
	"link.expired":     true,
	"lead.created":     true,
	"sale.created":     true,
	"customer.created": true,
	"click.threshold":  true,
}

// Valid actions
var ValidActions = map[string]bool{
	"send_webhook":        true,
	"send_slack":          true,
	"send_email":          true,
	"disable_link":        true,
	"tag_link":            true,
	"archive_link":        true,
	"create_notification": true,
}

// HandleWorkflows routes GET (list) and POST (create)
func HandleWorkflows(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		handleList(w, r)
	case http.MethodPost:
		handleCreate(w, r)
	default:
		httpjson.Error(w, "method not allowed", 405)
	}
}

// HandleWorkflowItem routes PATCH (update) and DELETE
func HandleWorkflowItem(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPatch:
		handleUpdate(w, r)
	case http.MethodDelete:
		handleDelete(w, r)
	default:
		httpjson.Error(w, "method not allowed", 405)
	}
}

func handleList(w http.ResponseWriter, r *http.Request) {
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		httpjson.Error(w, "unauthorized", 401)
		return
	}
	wsID := extractWorkspaceID(r)
	if wsID == "" {
		httpjson.Error(w, "workspaceId required", 400)
		return
	}
	// Membership + role check; API keys may only read their own workspace.
	if !wsauth.Require(w, r, wsID, "viewer") {
		return
	}
	// Secrets in action_data go only to roles that can edit the workflow (and to
	// API keys). A viewer or client must not get the send_webhook signing secret,
	// or they could forge signed payloads with it.
	showSecrets := wsauth.TrustedWorkspace(r) != ""
	if !showSecrets {
		role, _, err := wsauth.Role(r.Context(), wsID, userID)
		if err != nil {
			httpjson.Error(w, "database error", 500)
			return
		}
		showSecrets = wsauth.Rank[role] >= wsauth.Rank["editor"]
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	rows, err := db.Pool.Query(ctx,
		`SELECT id, workspace_id, name, description, trigger, action, conditions, action_data, enabled, created_at, updated_at
		 FROM workflows WHERE workspace_id = $1 ORDER BY created_at DESC`, wsID)
	if err != nil {
		httpjson.Error(w, "query failed", 500)
		return
	}
	defer rows.Close()

	workflows := []Workflow{}
	for rows.Next() {
		var wf Workflow
		if rows.Scan(&wf.ID, &wf.WorkspaceID, &wf.Name, &wf.Description, &wf.Trigger, &wf.Action,
			&wf.Conditions, &wf.ActionData, &wf.Enabled, &wf.CreatedAt, &wf.UpdatedAt) == nil {
			// action_data secrets are encrypted at rest; return plaintext so the
			// edit form round-trips as before (editors only, see above).
			if showSecrets {
				wf.ActionData = DecryptActionSecrets(wf.ActionData)
			} else {
				wf.ActionData = RedactActionSecrets(wf.ActionData)
			}
			workflows = append(workflows, wf)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"workflows": workflows})
}

func handleCreate(w http.ResponseWriter, r *http.Request) {
	userID, ok := r.Context().Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		httpjson.Error(w, "unauthorized", 401)
		return
	}

	var req struct {
		WorkspaceID string          `json:"workspaceId"`
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Trigger     string          `json:"trigger"`
		Action      string          `json:"action"`
		Conditions  json.RawMessage `json:"conditions"`
		ActionData  json.RawMessage `json:"actionData"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Error(w, "invalid request body", 400)
		return
	}
	// An API key's workspace overrides whatever the body names.
	if trusted := wsauth.TrustedWorkspace(r); trusted != "" {
		req.WorkspaceID = trusted
	}

	if req.WorkspaceID == "" || req.Name == "" || req.Trigger == "" || req.Action == "" {
		httpjson.Error(w, "workspaceId, name, trigger, and action are required", 400)
		return
	}
	// Creating automations is a content write: viewers must not be able to.
	if !wsauth.Require(w, r, req.WorkspaceID, "editor") {
		return
	}
	if !ValidTriggers[req.Trigger] {
		httpjson.Error(w, "invalid trigger: "+req.Trigger, 400)
		return
	}
	if !ValidActions[req.Action] {
		httpjson.Error(w, "invalid action: "+req.Action, 400)
		return
	}
	// Workflows are a Pro+ feature. Free users get the upgrade modal after
	// input validation so they still see clear errors for typos.
	//
	// The plan is the target workspace's. GetUserPlan returned the best plan the
	// user has anywhere, so a member of any paid workspace (even a viewer) could
	// create workflows in their own free one.
	if plan, err := saas.GetWorkspacePlan(r.Context(), req.WorkspaceID); err != nil || !saas.HasFeature(plan, saas.FeatureWorkflows) {
		saas.WriteUpgradeRequired(w, saas.FeatureWorkflows, "Workflows are available on the Pro plan.")
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	var desc any
	if req.Description != "" {
		desc = req.Description
	}

	// Every enabled workflow runs once per matching event, so the row count is
	// how far one event fans out (emails to every member, webhooks, Slack
	// posts). Not atomic: a burst can overshoot by a few, fine for a ceiling.
	var count int
	if err := db.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM workflows WHERE workspace_id = $1`, req.WorkspaceID).Scan(&count); err != nil {
		httpjson.Error(w, "failed to create workflow", 500)
		return
	}
	if count >= MaxWorkflowsPerWorkspace {
		httpjson.Error(w, "this workspace has reached the limit of "+strconv.Itoa(MaxWorkflowsPerWorkspace)+" workflows", 409)
		return
	}

	var id string
	err := db.Pool.QueryRow(ctx, `
		INSERT INTO workflows (workspace_id, name, description, trigger, action, conditions, action_data)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id
	`, req.WorkspaceID, req.Name, desc, req.Trigger, req.Action, req.Conditions, EncryptActionSecrets(req.ActionData)).Scan(&id)
	if err != nil {
		zap.L().Error("create workflow", zap.Error(err))
		httpjson.Error(w, "failed to create workflow", 500)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(201)
	json.NewEncoder(w).Encode(map[string]string{"id": id})
}

func handleUpdate(w http.ResponseWriter, r *http.Request) {
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		httpjson.Error(w, "unauthorized", 401)
		return
	}
	parts := strings.Split(r.URL.Path, "/")
	if len(parts) < 4 {
		httpjson.Error(w, "workflow ID required", 400)
		return
	}
	wfID := parts[len(parts)-1]

	// Authorize: look up the workflow's workspace and verify the caller
	// belongs to it. Without this anyone authenticated could mutate any
	// workspace's workflows just by knowing the ID.
	authCtx, authCancel := db.WithTimeout(r.Context())
	defer authCancel()
	var wsID string
	if err := db.Pool.QueryRow(authCtx,
		`SELECT workspace_id::text FROM workflows WHERE id::text = $1`, wfID).Scan(&wsID); err != nil {
		httpjson.Error(w, "workflow not found", 404)
		return
	}
	// Editing a workflow needs editor in the workflow's own workspace.
	if !wsauth.Require(w, r, wsID, "editor") {
		return
	}

	var req struct {
		Name        *string          `json:"name"`
		Description *string          `json:"description"`
		Trigger     *string          `json:"trigger"`
		Action      *string          `json:"action"`
		Conditions  *json.RawMessage `json:"conditions"`
		ActionData  *json.RawMessage `json:"actionData"`
		Enabled     *bool            `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Error(w, "invalid request body", 400)
		return
	}

	// Pausing stays open so downgraded users can stop runaway workflows.
	// Everything else, re-enabling included, requires the plan: with enabling
	// exempt, a downgraded workspace could switch paused automations back on.
	isOnlyPause := req.Name == nil && req.Description == nil && req.Trigger == nil &&
		req.Action == nil && req.Conditions == nil && req.ActionData == nil &&
		req.Enabled != nil && !*req.Enabled
	if !isOnlyPause {
		// The workflow's own workspace plan, not the user's best plan anywhere.
		if plan, err := saas.GetWorkspacePlan(r.Context(), wsID); err != nil || !saas.HasFeature(plan, saas.FeatureWorkflows) {
			saas.WriteUpgradeRequired(w, saas.FeatureWorkflows, "Editing workflows requires the Pro plan.")
			return
		}
	}

	updates := []string{}
	args := []any{}
	idx := 1

	if req.Name != nil {
		updates = append(updates, "name = $"+strconv.Itoa(idx))
		args = append(args, *req.Name)
		idx++
	}
	if req.Description != nil {
		updates = append(updates, "description = $"+strconv.Itoa(idx))
		args = append(args, *req.Description)
		idx++
	}
	if req.Trigger != nil {
		if !ValidTriggers[*req.Trigger] {
			httpjson.Error(w, "invalid trigger", 400)
			return
		}
		updates = append(updates, "trigger = $"+strconv.Itoa(idx))
		args = append(args, *req.Trigger)
		idx++
	}
	if req.Action != nil {
		if !ValidActions[*req.Action] {
			httpjson.Error(w, "invalid action", 400)
			return
		}
		updates = append(updates, "action = $"+strconv.Itoa(idx))
		args = append(args, *req.Action)
		idx++
	}
	if req.Conditions != nil {
		updates = append(updates, "conditions = $"+strconv.Itoa(idx))
		args = append(args, *req.Conditions)
		idx++
	}
	if req.ActionData != nil {
		updates = append(updates, "action_data = $"+strconv.Itoa(idx))
		args = append(args, []byte(EncryptActionSecrets(*req.ActionData)))
		idx++
	}
	if req.Enabled != nil {
		updates = append(updates, "enabled = $"+strconv.Itoa(idx))
		args = append(args, *req.Enabled)
		idx++
	}

	if len(updates) == 0 {
		httpjson.Error(w, "no fields to update", 400)
		return
	}

	updates = append(updates, "updated_at = NOW()")
	// Scope by workspace too so the id alone can never reach another tenant's row.
	args = append(args, wfID, wsID)
	query := "UPDATE workflows SET " + strings.Join(updates, ", ") + " WHERE id::text = $" + strconv.Itoa(idx) + " AND workspace_id::text = $" + strconv.Itoa(idx+1)

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	_, err := db.Pool.Exec(ctx, query, args...)
	if err != nil {
		httpjson.Error(w, "failed to update workflow", 500)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"success": true})
}

func handleDelete(w http.ResponseWriter, r *http.Request) {
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		httpjson.Error(w, "unauthorized", 401)
		return
	}
	parts := strings.Split(r.URL.Path, "/")
	if len(parts) < 4 {
		httpjson.Error(w, "workflow ID required", 400)
		return
	}
	wfID := parts[len(parts)-1]

	// Authorize: same logic as update, confirm the caller can access this
	// workflow's workspace before allowing the delete.
	authCtx, authCancel := db.WithTimeout(r.Context())
	defer authCancel()
	var wsID string
	if err := db.Pool.QueryRow(authCtx,
		`SELECT workspace_id::text FROM workflows WHERE id::text = $1`, wfID).Scan(&wsID); err != nil {
		httpjson.Error(w, "workflow not found", 404)
		return
	}
	// Deleting needs editor in the workflow's own workspace.
	if !wsauth.Require(w, r, wsID, "editor") {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	// workspace_id in the WHERE keeps the delete tenant-scoped.
	_, err := db.Pool.Exec(ctx, `DELETE FROM workflows WHERE id::text = $1 AND workspace_id::text = $2`, wfID, wsID)
	if err != nil {
		httpjson.Error(w, "failed to delete workflow", 500)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"success": true})
}

// Execute fires matching workflows for an event

func Execute(workspaceID, trigger string, payload map[string]any) {
	ctx, cancel := db.WithTimeout(context.Background())
	defer cancel()

	rows, err := db.Pool.Query(ctx,
		`SELECT id, action, action_data, conditions FROM workflows
		 WHERE workspace_id::text = $1 AND trigger = $2 AND enabled = TRUE`, workspaceID, trigger)
	if err != nil {
		zap.L().Error("query workflows for execution", zap.Error(err))
		return
	}
	defer rows.Close()

	for rows.Next() {
		var id, action string
		var actionData, conditions json.RawMessage
		if rows.Scan(&id, &action, &actionData, &conditions) != nil {
			continue
		}
		// Skip workflows whose conditions don't match the payload.
		if !evaluateConditions(conditions, payload) {
			continue
		}
		// Fire-and-forget execution. Decrypt action_data secrets first so the
		// perform* handlers receive plaintext (e.g. the webhook signing secret).
		go executeAction(workspaceID, id, action, DecryptActionSecrets(actionData), trigger, payload)
	}
}

// evaluateConditions parses the workflow's stored JSONB condition tree and
// returns true if the payload matches. Schema (mirrors Dub's):
//
//	{
//	  "all": [ {"field": "country", "op": "eq", "value": "US"}, ... ],
//	  "any": [ ... ]
//	}
//
// `all` is AND, `any` is OR. An empty / absent block is treated as
// "no conditions" and matches everything. Operators: eq, ne, gt, lt, gte,
// lte, contains, startsWith, endsWith, in.
func evaluateConditions(raw json.RawMessage, payload map[string]any) bool {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "{}" {
		return true
	}
	var spec struct {
		All []conditionClause `json:"all"`
		Any []conditionClause `json:"any"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		return true // malformed conditions: don't block triggers
	}
	if len(spec.All) > 0 {
		for _, c := range spec.All {
			if !c.matches(payload) {
				return false
			}
		}
	}
	if len(spec.Any) > 0 {
		ok := false
		for _, c := range spec.Any {
			if c.matches(payload) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

type conditionClause struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value any    `json:"value"`
}

func (c conditionClause) matches(payload map[string]any) bool {
	got := lookupField(payload, c.Field)
	switch strings.ToLower(c.Op) {
	case "", "eq", "==":
		return fmt.Sprint(got) == fmt.Sprint(c.Value)
	case "ne", "!=":
		return fmt.Sprint(got) != fmt.Sprint(c.Value)
	case "contains":
		return strings.Contains(fmt.Sprint(got), fmt.Sprint(c.Value))
	case "startswith":
		return strings.HasPrefix(fmt.Sprint(got), fmt.Sprint(c.Value))
	case "endswith":
		return strings.HasSuffix(fmt.Sprint(got), fmt.Sprint(c.Value))
	case "gt", "gte", "lt", "lte":
		ag, eg := toFloat(got)
		av, ev := toFloat(c.Value)
		if !eg || !ev {
			return false
		}
		switch c.Op {
		case "gt":
			return ag > av
		case "gte":
			return ag >= av
		case "lt":
			return ag < av
		case "lte":
			return ag <= av
		}
	case "in":
		list, ok := c.Value.([]any)
		if !ok {
			return false
		}
		s := fmt.Sprint(got)
		for _, v := range list {
			if fmt.Sprint(v) == s {
				return true
			}
		}
	}
	return false
}

func lookupField(payload map[string]any, field string) any {
	if payload == nil || field == "" {
		return nil
	}
	if v, ok := payload[field]; ok {
		return v
	}
	// Support dotted paths: "data.country"
	parts := strings.Split(field, ".")
	var cur any = payload
	for _, p := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[p]
	}
	return cur
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	}
	return 0, false
}

func executeAction(workspaceID, workflowID, action string, actionData json.RawMessage, trigger string, payload map[string]any) {
	defer func() {
		if r := recover(); r != nil {
			zap.L().Error("workflow action panicked",
				zap.String("workflow", workflowID), zap.Any("panic", r))
		}
	}()

	switch action {
	case "create_notification":
		performCreateNotification(workspaceID, actionData, payload)
	case "send_webhook":
		performSendWebhook(workspaceID, actionData, payload)
	case "send_slack":
		performSendSlack(workspaceID, actionData, payload)
	case "send_email":
		performSendEmail(workspaceID, actionData, payload)
	case "tag_link":
		performTagLink(workspaceID, actionData, payload)
	case "archive_link", "disable_link":
		// "disable_link" is kept as an id for existing workflows; it archives
		// the link (reversible) instead of soft-deleting it.
		performArchiveLink(workspaceID, payload)
	default:
		zap.L().Warn("unknown workflow action", zap.String("action", action))
		return
	}
	zap.L().Info("workflow action executed",
		zap.String("workflow", workflowID),
		zap.String("action", action),
		zap.String("trigger", trigger))
}

// Action implementations

// performArchiveLink archives (archived=true) the trigger's link. Scoped to the
// workflow's workspace so a crafted payload can't archive another tenant's link.
// It never sets deleted_at, which the UI cannot reverse.
func performArchiveLink(workspaceID string, payload map[string]any) {
	linkID, _ := payload["linkId"].(string)
	if linkID == "" || db.Pool == nil {
		return
	}
	// No workspace, no write: the unscoped fallback archived any link by id.
	if workspaceID == "" {
		return
	}
	ctx, cancel := db.WithTimeout(context.Background())
	defer cancel()
	_, err := db.Pool.Exec(ctx,
		`UPDATE links SET archived = TRUE, updated_at = NOW()
		  WHERE id::text = $1 AND workspace_id::text = $2 AND deleted_at IS NULL`, linkID, workspaceID)
	if err != nil {
		zap.L().Warn("workflow archive_link failed", zap.String("link", linkID), zap.Error(err))
	}
}

// performCreateNotification writes a `notifications` row scoped to the
// workspace. action_data shape: `{ "title": "...", "message": "..." }`.
// Falls back to a generic "Workflow triggered" when action_data is empty.
func performCreateNotification(workspaceID string, actionData json.RawMessage, payload map[string]any) {
	if workspaceID == "" {
		return
	}
	var spec struct {
		Title   string `json:"title"`
		Message string `json:"message"`
		Href    string `json:"href"`
	}
	_ = json.Unmarshal(actionData, &spec)
	title := strings.TrimSpace(spec.Title)
	if title == "" {
		title = "Workflow triggered"
	}
	message := strings.TrimSpace(spec.Message)
	if message == "" {
		message = "A workflow on your workspace just fired."
	}
	ctx, cancel := db.WithTimeout(context.Background())
	defer cancel()
	// Resolve the workspace's members (owner + invited members). The
	// notifications endpoint is keyed on user_id, so a row with only
	// workspace_id wouldn't surface in anyone's bell: we need one row per
	// recipient.
	members, err := workspaceMemberIDs(ctx, workspaceID)
	if err != nil || len(members) == 0 {
		zap.L().Warn("workflow create_notification: no recipients", zap.String("workspace", workspaceID), zap.Error(err))
		return
	}
	titleExpanded := expandTemplate(title, payload)
	bodyExpanded := expandTemplate(message, payload)
	for _, uid := range members {
		if _, err := db.Pool.Exec(ctx, `
			INSERT INTO notifications (workspace_id, user_id, notification_type, title, body, href, created_at)
			VALUES ($1, $2, 'workflow', $3, $4, $5, NOW())
		`, workspaceID, uid, titleExpanded, bodyExpanded, spec.Href); err != nil {
			zap.L().Error("workflow create_notification", zap.Error(err))
		}
	}
}

// workspaceMemberIDs returns every user id that should see workspace-scoped
// notifications (the owner plus any joined member).
func workspaceMemberIDs(ctx context.Context, workspaceID string) ([]string, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT DISTINCT user_id::text FROM (
			SELECT owner_id AS user_id FROM workspaces WHERE id::text = $1 AND deleted_at IS NULL
			UNION ALL
			SELECT user_id           FROM workspace_members WHERE workspace_id::text = $1
		) members WHERE user_id IS NOT NULL
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil && id != "" {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// workspaceMemberEmails returns the verified email address of every workspace
// member, lowercased.
//
// Recipients are restricted to members. A workflow's `to` field is
// user-supplied, so honouring it unchecked would let any signed-up account send
// mail from the TRIMS sending domain to an arbitrary address: an open relay, and
// a fast route to the domain being blocklisted.
func workspaceMemberEmails(ctx context.Context, workspaceID string) (map[string]string, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT DISTINCT LOWER(u.email), u.id::text
		FROM users u
		WHERE u.id::text IN (
			SELECT user_id::text FROM (
				SELECT owner_id AS user_id FROM workspaces WHERE id::text = $1 AND deleted_at IS NULL
				UNION ALL
				SELECT user_id           FROM workspace_members WHERE workspace_id::text = $1
			) m WHERE user_id IS NOT NULL
		)
		AND COALESCE(u.email, '') <> ''
		-- An unverified address is only a claim: a second account signed up
		-- with someone else's address and added to the workspace made that
		-- address a recipient.
		AND u.email_verified
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var addr, uid string
		if rows.Scan(&addr, &uid) == nil && addr != "" {
			out[addr] = uid
		}
	}
	return out, rows.Err()
}

// performSendWebhook fires the payload at a user-supplied URL. action_data:
// `{ "url": "https://...", "secret": "..." }`. The body is the trigger payload
// signed with HMAC-SHA256 in `Trims-Signature` (matches the dispatcher).
func performSendWebhook(workspaceID string, actionData json.RawMessage, payload map[string]any) {
	var spec struct {
		URL    string `json:"url"`
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(actionData, &spec)
	if spec.URL == "" {
		return
	}
	body, _ := json.Marshal(map[string]any{
		"workspaceId": workspaceID,
		"data":        payload,
	})
	req, err := http.NewRequest(http.MethodPost, spec.URL, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Trims-Workflows/1.0")
	if spec.Secret != "" {
		mac := hmac.New(sha256.New, []byte(spec.Secret))
		mac.Write(body)
		req.Header.Set("Trims-Signature", hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := outboundClient.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}

// performSendSlack delivers a plain-text message to a Slack incoming webhook
// URL stored in action_data: `{ "url": "https://hooks.slack.com/...", "text": "..." }`.
func performSendSlack(_ string, actionData json.RawMessage, payload map[string]any) {
	var spec struct {
		URL  string `json:"url"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(actionData, &spec)
	if spec.URL == "" {
		return
	}
	// The author's template keeps its formatting; values from the event are
	// escaped for Slack (& < >). Lead names and emails come from strangers, and
	// unescaped "<!channel>" or "<https://x|label>" became mentions and links.
	safe := make(map[string]any, len(payload))
	for k, v := range payload {
		safe[k] = slackTextEscaper.Replace(fmt.Sprint(v))
	}
	text := expandTemplate(spec.Text, safe)
	if text == "" {
		text = "A Trims workflow fired."
	}
	body, _ := json.Marshal(map[string]string{"text": text})
	req, err := http.NewRequest(http.MethodPost, spec.URL, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := outboundClient.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}

// performSendEmail sends the workflow's email to its configured recipient
// through the same email.Sender the rest of the product uses, and also records
// it in the bell feed. Nothing drains the notifications table except the in-app
// list, so a notifications row alone would never become an email.
func performSendEmail(workspaceID string, actionData json.RawMessage, payload map[string]any) {
	var spec struct {
		To      string `json:"to"`
		Subject string `json:"subject"`
		Body    string `json:"body"`
	}
	_ = json.Unmarshal(actionData, &spec)
	if workspaceID == "" || spec.Subject == "" {
		return
	}
	subject := expandTemplate(spec.Subject, payload)
	body := expandTemplate(spec.Body, payload)

	ctx, cancel := db.WithTimeout(context.Background())
	defer cancel()

	// In-app copy first: it must not depend on email being configured.
	members, err := workspaceMemberIDs(ctx, workspaceID)
	if err != nil || len(members) == 0 {
		zap.L().Warn("workflow send_email: no recipients",
			zap.String("workspace", workspaceID), zap.Error(err))
		return
	}
	for _, uid := range members {
		if _, insErr := db.Pool.Exec(ctx, `
			INSERT INTO notifications (workspace_id, user_id, notification_type, title, body, created_at)
			VALUES ($1, $2, 'email', $3, $4, NOW())
		`, workspaceID, uid, subject, body); insErr != nil {
			zap.L().Error("workflow send_email: notification insert", zap.Error(insErr))
		}
	}

	// Reuses the singleton internal/app builds at startup, so workflow mail goes out
	// through the same provider and verified sender as auth and report email.
	if auth.EmailSender == nil {
		zap.L().Warn("workflow send_email: email provider not configured, in-app notification only",
			zap.String("workspace", workspaceID))
		return
	}

	allowed, err := workspaceMemberEmails(ctx, workspaceID)
	if err != nil || len(allowed) == 0 {
		zap.L().Warn("workflow send_email: could not resolve member emails",
			zap.String("workspace", workspaceID), zap.Error(err))
		return
	}

	// Resolve recipients. A configured `to` is honoured only when it belongs to a
	// workspace member; anything else would make this an open relay.
	var recipients []string
	if to := strings.ToLower(strings.TrimSpace(spec.To)); to != "" {
		if _, ok := allowed[to]; ok {
			recipients = []string{to}
		} else {
			zap.L().Warn("workflow send_email: recipient is not a workspace member, falling back to members",
				zap.String("workspace", workspaceID))
		}
	}
	if len(recipients) == 0 {
		for addr := range allowed {
			recipients = append(recipients, addr)
		}
	}

	html := workflowEmailHTML(subject, body)
	for _, addr := range recipients {
		// Workflow mail uses the same provider account and sender as password
		// resets and sign-in codes. Capped per workspace and hour so one
		// workspace cannot use up that quota or the sender's reputation.
		// Fails open without Redis; the in-app copy above is always written.
		if !cache.AllowN(ctx, "wfmail:"+workspaceID, MaxWorkflowEmailsPerHour, time.Hour) {
			zap.L().Warn("workflow send_email: hourly limit reached", zap.String("workspace", workspaceID))
			return
		}
		if sendErr := auth.EmailSender.Send(ctx, addr, subject, html); sendErr != nil {
			zap.L().Error("workflow send_email: delivery failed",
				zap.String("workspace", workspaceID), zap.Error(sendErr))
			continue
		}
		zap.L().Info("workflow send_email: delivered", zap.String("workspace", workspaceID))
	}
}

// workflowEmailHTML renders a workflow's body through the shared transactional shell
// (internal/email.RenderTransactional), so workflow mail looks like every other email the
// product sends.
//
// Bodies are user-authored and expanded from event payloads, so they stay escaped rather
// than trusted, and newlines are preserved with white-space:pre-wrap. Escaping is done
// here and the result is handed to the shell as pre-rendered HTML, which is the one place
// the shell accepts markup.
func workflowEmailHTML(subject, body string) string {
	esc := func(s string) string {
		s = strings.ReplaceAll(s, "&", "&amp;")
		s = strings.ReplaceAll(s, "<", "&lt;")
		s = strings.ReplaceAll(s, ">", "&gt;")
		s = strings.ReplaceAll(s, `"`, "&quot;")
		return s
	}
	return email.RenderTransactional(email.Template{
		Subject:   subject,
		Preheader: "Triggered by one of your TRIMS workflows.",
		Headline:  subject,
		// pre-wrap so a multi-line workflow body keeps its shape inside the card.
		Intro: `<span style="white-space:pre-wrap;">` + esc(body) + `</span>`,
		FooterNote: "Sent automatically by a TRIMS workflow. To stop these, open Workflows " +
			"and disable or delete the rule that triggered it.",
	})
}

// performTagLink applies a tag to the link the trigger event refers to.
// action_data: `{ "tagName": "..." }`. The tag is created if missing.
func performTagLink(workspaceID string, actionData json.RawMessage, payload map[string]any) {
	if workspaceID == "" {
		return
	}
	linkID, _ := payload["linkId"].(string)
	if linkID == "" {
		return
	}
	var spec struct {
		TagName string `json:"tagName"`
	}
	_ = json.Unmarshal(actionData, &spec)
	if spec.TagName = strings.TrimSpace(spec.TagName); spec.TagName == "" {
		return
	}
	ctx, cancel := db.WithTimeout(context.Background())
	defer cancel()

	var tagID string
	if err := db.Pool.QueryRow(ctx, `
		SELECT id::text FROM tags WHERE workspace_id = $1 AND name = $2
	`, workspaceID, spec.TagName).Scan(&tagID); err != nil {
		_ = db.Pool.QueryRow(ctx, `
			INSERT INTO tags (workspace_id, name)
			VALUES ($1, $2)
			RETURNING id::text
		`, workspaceID, spec.TagName).Scan(&tagID)
	}
	if tagID == "" {
		return
	}
	// Only a live link of the workflow's own workspace gets the tag. The plain
	// insert took any link id in the payload, so a tag could land on another
	// tenant's link.
	_, _ = db.Pool.Exec(ctx, `
		INSERT INTO link_tags (link_id, tag_id)
		SELECT l.id, $2::uuid FROM links l
		 WHERE l.id::text = $1 AND l.workspace_id::text = $3 AND l.deleted_at IS NULL
		ON CONFLICT DO NOTHING
	`, linkID, tagID, workspaceID)
}

// expandTemplate replaces `{{field}}` placeholders inside a template with
// the corresponding value from the payload. Missing fields render as empty.
func expandTemplate(tmpl string, payload map[string]any) string {
	if tmpl == "" || payload == nil {
		return tmpl
	}
	out := tmpl
	for k, v := range payload {
		out = strings.ReplaceAll(out, "{{"+k+"}}", fmt.Sprint(v))
	}
	return out
}

// extractWorkspaceID prefers the API key's workspace; for sessions the query
// value is only a claim and must go through wsauth.Require.
func extractWorkspaceID(r *http.Request) string {
	if v := wsauth.TrustedWorkspace(r); v != "" {
		return v
	}
	if v := r.URL.Query().Get("workspaceId"); v != "" {
		return v
	}
	v, _ := r.Context().Value(auth.WorkspaceIDKey).(string)
	return v
}
