// Package bitlyimport implements the TRIMS Bitly importer:
//
//   - GET  /api/integrations/bitly/install: start OAuth (302).
//   - GET  /api/integrations/bitly/callback: exchange code, stash token in
//     Redis, redirect into the dashboard's import modal.
//   - GET  /api/integrations/bitly/groups: list Bitly groups for the
//     workspace (the import modal calls this once OAuth is complete).
//   - POST /api/integrations/bitly/import: kick off an import job; returns
//     the bitly_imports row id so the UI can poll status.
//
// A background worker (`startBitlyImportWorker`) drains queued rows in
// `bitly_imports`, paginates through Bitly's `/v4/groups/.../bitlinks`
// endpoint, and bulk-inserts links into TRIMS. Mirrors the Dub design at
// `reference/dub/apps/web/app/(ee)/api/cron/import/bitly/`.
package bitlyimport

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/integrations"
	"github.com/byte-way/trims/server/internal/integrations/oauthstate"
	"github.com/byte-way/trims/server/internal/wsauth"
)

const accessTokenKeyPrefix = "import:bitly:"
const tokenTTL = 24 * time.Hour

type config struct {
	clientID     string
	clientSecret string
	redirectURI  string
	stateSecret  string
}

func loadConfig() config {
	c := config{
		clientID:     os.Getenv("BITLY_CLIENT_ID"),
		clientSecret: os.Getenv("BITLY_CLIENT_SECRET"),
		redirectURI:  os.Getenv("BITLY_REDIRECT_URI"),
		// Prefers INTEGRATIONS_STATE_SECRET, else a key derived from JWT_SECRET
		// (never JWT_SECRET verbatim). See oauthstate.Secret.
		stateSecret: oauthstate.MustSecret(),
	}
	if c.redirectURI == "" {
		c.redirectURI = strings.TrimRight(os.Getenv("APP_BASE_URL"), "/") + "/api/integrations/bitly/callback"
	}
	return c
}

// OAuth

func HandleInstall(w http.ResponseWriter, r *http.Request) {
	cfg := loadConfig()
	if cfg.clientID == "" {
		http.Error(w, "Bitly integration is not configured (BITLY_CLIENT_ID missing)", http.StatusServiceUnavailable)
		return
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	// The signed state is trusted by the callback, so the role is checked
	// here: connecting an integration is an admin action (as for Slack/HubSpot).
	wsID, ok := requireWorkspace(w, r, "admin")
	if !ok {
		return
	}
	state, err := oauthstate.Issue(cfg.stateSecret, wsID, userID)
	if err != nil {
		http.Error(w, "state error", http.StatusInternalServerError)
		return
	}
	q := url.Values{}
	q.Set("client_id", cfg.clientID)
	q.Set("redirect_uri", cfg.redirectURI)
	q.Set("state", state)
	http.Redirect(w, r, "https://bitly.com/oauth/authorize?"+q.Encode(), http.StatusFound)
}

// HandleCallback exchanges the OAuth code for an access token. Bitly returns
// a form-encoded body, not JSON, so we parse it that way.
func HandleCallback(w http.ResponseWriter, r *http.Request) {
	cfg := loadConfig()
	if cfg.clientID == "" || cfg.clientSecret == "" {
		http.Error(w, "Bitly integration is not configured", http.StatusServiceUnavailable)
		return
	}
	q := r.URL.Query()
	wsID, userID, err := oauthstate.Parse(cfg.stateSecret, q.Get("state"))
	if err != nil {
		http.Error(w, "state error: "+err.Error(), http.StatusBadRequest)
		return
	}
	// Without this, a consent link sent to a victim would store the victim's
	// Bitly token on the attacker's workspace, and the attacker could import
	// every link in the victim's Bitly account.
	if !oauthstate.SameUser(r, userID) {
		http.Error(w, oauthstate.ErrOtherBrowser.Error(), http.StatusForbidden)
		return
	}
	code := q.Get("code")
	if code == "" {
		http.Error(w, "missing code", http.StatusBadRequest)
		return
	}

	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", cfg.clientID)
	form.Set("client_secret", cfg.clientSecret)
	form.Set("redirect_uri", cfg.redirectURI)

	req, _ := http.NewRequestWithContext(r.Context(), http.MethodPost,
		"https://api-ssl.bitly.com/oauth/access_token",
		strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		http.Error(w, "bitly token exchange failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		http.Error(w, "bitly token exchange returned non-200", http.StatusBadGateway)
		return
	}
	parsed, err := url.ParseQuery(string(body))
	if err != nil {
		http.Error(w, "bitly token exchange returned malformed body", http.StatusBadGateway)
		return
	}
	token := parsed.Get("access_token")
	if token == "" {
		http.Error(w, "bitly did not return access_token", http.StatusBadGateway)
		return
	}

	// Stash the token in Redis. We keep it out of `installed_integrations`
	// because Bitly is a one-shot migration, not a persistent integration.
	_ = cache.SetEx(r.Context(), accessTokenKeyPrefix+wsID, token, tokenTTL)

	http.Redirect(w, r, "/integrations/bitly?connected=1", http.StatusFound)
}

// Group + tag listing

type BitlyGroup struct {
	GUID     string   `json:"guid"`
	Name     string   `json:"name"`
	BSDs     []string `json:"bsds"` // custom domains attached to this group
	Tags     []string `json:"tags"`
	IsActive bool     `json:"is_active"`
}

// HandleGroups returns the active Bitly groups + their custom domains for the
// workspace. The UI uses this to render the import picker.
func HandleGroups(w http.ResponseWriter, r *http.Request) {
	wsID, ok := requireWorkspace(w, r, "admin")
	if !ok {
		return
	}
	token, _ := cache.GetString(r.Context(), accessTokenKeyPrefix+wsID)
	if token == "" {
		http.Error(w, "Bitly is not connected for this workspace", http.StatusBadRequest)
		return
	}

	groupsResp, err := bitlyJSONGet(r.Context(), token, "https://api-ssl.bitly.com/v4/groups", nil)
	if err != nil {
		http.Error(w, "failed to fetch bitly groups: "+err.Error(), http.StatusBadGateway)
		return
	}
	var raw struct {
		Groups []BitlyGroup `json:"groups"`
	}
	if err := json.Unmarshal(groupsResp, &raw); err != nil {
		http.Error(w, "failed to decode bitly groups", http.StatusBadGateway)
		return
	}

	out := []BitlyGroup{}
	for _, g := range raw.Groups {
		if !g.IsActive {
			continue
		}
		// Pull tags for the group; non-fatal if it fails.
		if tagsResp, err := bitlyJSONGet(r.Context(), token,
			"https://api-ssl.bitly.com/v4/groups/"+url.PathEscape(g.GUID)+"/tags", nil); err == nil {
			var tagsBody struct {
				Tags []string `json:"tags"`
			}
			_ = json.Unmarshal(tagsResp, &tagsBody)
			g.Tags = tagsBody.Tags
		}
		out = append(out, g)
	}

	httpjson.Write(w, http.StatusOK, map[string]any{"groups": out})
}

// Import job

type importRequest struct {
	GroupGUID  string   `json:"groupGuid"`
	Domains    []string `json:"domains"`
	FolderID   string   `json:"folderId,omitempty"`
	ImportTags bool     `json:"importTags"`
}

// HandleStartImport queues a Bitly import job. Returns the row id so the UI
// can poll status / progress.
func HandleStartImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		http.Error(w, "auth required", http.StatusUnauthorized)
		return
	}
	wsID, ok := requireWorkspace(w, r, "admin")
	if !ok {
		return
	}
	// An import creates links, so it honours the operator's creation pause like
	// POST /api/shorten and the CSV import do.
	if msg, paused := integrations.CreationPaused(r.Context()); paused {
		w.Header().Set("Retry-After", "600")
		http.Error(w, msg, http.StatusServiceUnavailable)
		return
	}

	var body importRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	body.GroupGUID = strings.TrimSpace(body.GroupGUID)
	if body.GroupGUID == "" {
		http.Error(w, "groupGuid required", http.StatusBadRequest)
		return
	}
	if len(body.Domains) == 0 {
		http.Error(w, "at least one domain is required", http.StatusBadRequest)
		return
	}

	token, _ := cache.GetString(r.Context(), accessTokenKeyPrefix+wsID)
	if token == "" {
		http.Error(w, "Bitly token expired; reconnect from the integrations page", http.StatusBadRequest)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	var folderArg any = nil
	if body.FolderID = strings.TrimSpace(body.FolderID); body.FolderID != "" {
		// The folder id is a client claim. Every imported link is filed under
		// it, so it must belong to this workspace (same rule as
		// main.folderInWorkspace) or the import writes into another tenant's folder.
		var inWorkspace bool
		if err := db.Pool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM folders WHERE id::text = $1 AND workspace_id::text = $2)`,
			body.FolderID, wsID).Scan(&inWorkspace); err != nil {
			http.Error(w, "failed to check folder", http.StatusInternalServerError)
			return
		}
		if !inWorkspace {
			http.Error(w, "folder not found in this workspace", http.StatusBadRequest)
			return
		}
		folderArg = body.FolderID
	}

	var id string
	err := db.Pool.QueryRow(ctx, `
		INSERT INTO bitly_imports (workspace_id, user_id, group_guid, domains, folder_id, import_tags, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'queued')
		RETURNING id::text
	`, wsID, userID, body.GroupGUID, body.Domains, folderArg, body.ImportTags).Scan(&id)
	if err != nil {
		zap.L().Error("queue bitly import", zap.Error(err))
		http.Error(w, "failed to queue import", http.StatusInternalServerError)
		return
	}
	httpjson.Write(w, http.StatusCreated, map[string]string{"importId": id})
}

// HandleStatus returns progress for a single import row.
func HandleStatus(w http.ResponseWriter, r *http.Request) {
	wsID, ok := requireWorkspace(w, r, "viewer")
	if !ok {
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/integrations/bitly/imports/")
	id = strings.TrimSuffix(id, "/")
	if id == "" {
		http.Error(w, "import id required", http.StatusBadRequest)
		return
	}
	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	var (
		status     string
		count      int
		lastErr    sql.NullString
		startedAt  sql.NullTime
		finishedAt sql.NullTime
		groupGUID  string
	)
	err := db.Pool.QueryRow(ctx, `
		SELECT status, imported_count, last_error, started_at, finished_at, group_guid
		  FROM bitly_imports
		 WHERE id = $1 AND workspace_id = $2
	`, id, wsID).Scan(&status, &count, &lastErr, &startedAt, &finishedAt, &groupGUID)
	if err != nil {
		http.Error(w, "import not found", http.StatusNotFound)
		return
	}
	out := map[string]any{
		"id":            id,
		"status":        status,
		"importedCount": count,
		"groupGuid":     groupGUID,
	}
	if lastErr.Valid {
		out["error"] = lastErr.String
	}
	if startedAt.Valid {
		out["startedAt"] = startedAt.Time.UTC().Format(time.RFC3339)
	}
	if finishedAt.Valid {
		out["finishedAt"] = finishedAt.Time.UTC().Format(time.RFC3339)
	}
	httpjson.Write(w, http.StatusOK, out)
}

// Background worker

// StartImportWorker drains the `bitly_imports` table on an interval. Call once
// from main during boot. Cancellation shuts the loop down cleanly.
func StartImportWorker(parent context.Context) {
	go func() {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-parent.Done():
				return
			case <-ticker.C:
				processOnePending(parent)
			}
		}
	}()
}

func processOnePending(parent context.Context) {
	defer func() {
		if r := recover(); r != nil {
			zap.L().Error("bitly worker panic", zap.Any("recover", r))
		}
	}()

	ctx, cancel := db.WithTimeout(parent)
	defer cancel()

	// While link creation is paused, queued imports wait instead of running.
	if _, paused := integrations.CreationPaused(ctx); paused {
		return
	}

	var (
		id          string
		workspaceID string
		userID      string
		groupGUID   string
		domains     []string
		folderID    sql.NullString
		importTags  bool
		cursor      sql.NullString
	)
	err := db.Pool.QueryRow(ctx, `
		UPDATE bitly_imports
		   SET status = 'running',
		       started_at = COALESCE(started_at, NOW()),
		       updated_at = NOW()
		 WHERE id = (
		     SELECT id FROM bitly_imports
		      WHERE status IN ('queued', 'rate_limited')
		      ORDER BY created_at
		      LIMIT 1 FOR UPDATE SKIP LOCKED
		 )
		 RETURNING id::text, workspace_id::text, user_id::text, group_guid, domains, folder_id::text, import_tags, cursor
	`).Scan(&id, &workspaceID, &userID, &groupGUID, &domains, &folderID, &importTags, &cursor)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			zap.L().Warn("bitly worker pick row", zap.Error(err))
		}
		return
	}

	// Fetch the workspace's stored Bitly token.
	token, _ := cache.GetString(parent, accessTokenKeyPrefix+workspaceID)
	if token == "" {
		failImport(parent, id, "Bitly token expired before import could run")
		return
	}

	cursorStr := ""
	if cursor.Valid {
		cursorStr = cursor.String
	}

	links, nextCursor, rateLimited, err := fetchBitlinks(parent, token, groupGUID, cursorStr)
	if err != nil {
		// Transient failure: push back to queued so the next tick retries.
		_, _ = db.Pool.Exec(ctx, `
			UPDATE bitly_imports
			   SET status = 'queued', last_error = $2, updated_at = NOW()
			 WHERE id = $1
		`, id, err.Error())
		return
	}
	if rateLimited {
		_, _ = db.Pool.Exec(ctx, `
			UPDATE bitly_imports
			   SET status = 'rate_limited', last_error = 'rate limited', updated_at = NOW()
			 WHERE id = $1
		`, id)
		return
	}

	folderArg := any(nil)
	if folderID.Valid {
		folderArg = folderID.String
	}

	created, err := persistBitlyLinks(parent, workspaceID, userID, folderArg, domains, links)
	if err != nil {
		failImport(parent, id, fmt.Sprintf("persist links: %v", err))
		return
	}

	// Done? nextCursor empty == final page per Bitly's API contract.
	if nextCursor == "" {
		_, _ = db.Pool.Exec(ctx, `
			UPDATE bitly_imports
			   SET status = 'complete',
			       imported_count = imported_count + $2,
			       cursor = NULL,
			       finished_at = NOW(),
			       updated_at = NOW()
			 WHERE id = $1
		`, id, created)
		// Token is single-use; clean up to keep Redis tidy.
		_ = cache.DeleteKey(parent, accessTokenKeyPrefix+workspaceID)
		return
	}

	_, _ = db.Pool.Exec(ctx, `
		UPDATE bitly_imports
		   SET status = 'queued',
		       imported_count = imported_count + $2,
		       cursor = $3,
		       updated_at = NOW()
		 WHERE id = $1
	`, id, created, nextCursor)
}

func failImport(parent context.Context, id, message string) {
	ctx, cancel := db.WithTimeout(parent)
	defer cancel()
	_, _ = db.Pool.Exec(ctx, `
		UPDATE bitly_imports
		   SET status = 'failed',
		       last_error = $2,
		       finished_at = NOW(),
		       updated_at = NOW()
		 WHERE id = $1
	`, id, message)
}

// Bitly API helpers

type bitlyLink struct {
	ID          string   `json:"id"` // "domain/key"
	LongURL     string   `json:"long_url"`
	Archived    bool     `json:"archived"`
	CreatedAt   string   `json:"created_at"`
	Tags        []string `json:"tags"`
	CustomLinks []string `json:"custom_bitlinks"`
}

type bitlinksPage struct {
	Links      []bitlyLink `json:"links"`
	Pagination struct {
		SearchAfter string `json:"search_after"`
	} `json:"pagination"`
}

// fetchBitlinks pulls a page of Bitly links. Returns links, nextCursor, and a
// rate-limited flag.
func fetchBitlinks(ctx context.Context, token, groupGUID, cursor string) ([]bitlyLink, string, bool, error) {
	q := url.Values{}
	q.Set("size", "100")
	if cursor != "" {
		q.Set("search_after", cursor)
	}
	// groupGUID comes from the import request body; escape it so it stays one
	// path segment on api-ssl.bitly.com.
	u := fmt.Sprintf("https://api-ssl.bitly.com/v4/groups/%s/bitlinks?%s", url.PathEscape(groupGUID), q.Encode())
	body, status, err := bitlyHTTP(ctx, token, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", false, err
	}
	if status == http.StatusTooManyRequests {
		return nil, cursor, true, nil
	}
	if status >= 300 {
		return nil, "", false, fmt.Errorf("bitly returned %d", status)
	}
	var page bitlinksPage
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, "", false, err
	}
	return page.Links, page.Pagination.SearchAfter, false, nil
}

func bitlyJSONGet(ctx context.Context, token, u string, _ url.Values) ([]byte, error) {
	body, status, err := bitlyHTTP(ctx, token, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if status >= 300 {
		return nil, fmt.Errorf("bitly returned %d", status)
	}
	return body, nil
}

func bitlyHTTP(ctx context.Context, token, method, u string, body io.Reader) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	return out, resp.StatusCode, err
}

// Persisting imported links

func persistBitlyLinks(parent context.Context, workspaceID, userID string, folderID any, domains []string, links []bitlyLink) (int, error) {
	if len(links) == 0 {
		return 0, nil
	}
	domainSet := make(map[string]struct{}, len(domains))
	for _, d := range domains {
		domainSet[strings.ToLower(d)] = struct{}{}
	}
	ctx, cancel := db.WithTimeout(parent)
	defer cancel()

	// Bulk insert with ON CONFLICT DO NOTHING so re-running a partially
	// completed import is idempotent on (short_code, workspace).
	created, refused := 0, 0
	defer func() {
		if refused > 0 {
			zap.L().Warn("bitly: skipped links whose destination failed the link checks",
				zap.String("workspace", workspaceID), zap.Int("skipped", refused))
		}
	}()
	for _, link := range links {
		domain, key := splitDomainKey(link.ID)
		if domain == "" || key == "" {
			continue
		}
		if _, ok := domainSet[strings.ToLower(domain)]; !ok {
			continue
		}
		// The destination came from a Bitly account, not from TRIMS, so it gets
		// the checks of link creation: http(s) only, no private or reserved
		// address, not on a malicious-destination list. No DNS lookup, so an old
		// link whose domain has lapsed still imports.
		if err := integrations.CheckDestination(ctx, link.LongURL, false); err != nil {
			refused++
			continue
		}

		createdAt, _ := time.Parse(time.RFC3339, link.CreatedAt)
		if createdAt.IsZero() {
			createdAt = time.Now().UTC()
		}

		var folderArg any
		if folderID != nil {
			folderArg = folderID
		}

		_, err := db.Pool.Exec(ctx, `
			INSERT INTO links (
				user_id, workspace_id, original_url, short_code, alias,
				archived, folder_id, created_at, updated_at
			)
			VALUES ($1, $2, $3, $4, $4, $5, $6, $7, NOW())
			ON CONFLICT (short_code) DO NOTHING
		`, userID, workspaceID, link.LongURL, key, link.Archived, folderArg, createdAt)
		if err != nil {
			zap.L().Warn("bitly: insert link",
				zap.String("short", link.ID), zap.Error(err))
			continue
		}
		created++

		// custom_bitlinks: separate aliases for the same destination URL.
		for _, custom := range link.CustomLinks {
			cdomain, ckey := hostFromCustomURL(custom)
			if cdomain == "" || ckey == "" {
				continue
			}
			if _, ok := domainSet[strings.ToLower(cdomain)]; !ok {
				continue
			}
			_, _ = db.Pool.Exec(ctx, `
				INSERT INTO links (
					user_id, workspace_id, original_url, short_code, alias,
					archived, folder_id, created_at, updated_at
				)
				VALUES ($1, $2, $3, $4, $4, $5, $6, $7, NOW())
				ON CONFLICT (short_code) DO NOTHING
			`, userID, workspaceID, link.LongURL, ckey, link.Archived, folderArg, createdAt)
		}
	}
	return created, nil
}

func splitDomainKey(id string) (string, string) {
	if id == "" {
		return "", ""
	}
	i := strings.Index(id, "/")
	if i < 0 {
		return "", ""
	}
	return id[:i], id[i+1:]
}

func hostFromCustomURL(raw string) (string, string) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", ""
	}
	return u.Hostname(), strings.TrimPrefix(u.Path, "/")
}

// requireWorkspace resolves the workspace the way the Slack install does: an
// API key's own workspace wins, otherwise the ?workspaceId= claim, which
// wsauth.Require then checks for membership and minRole.
func requireWorkspace(w http.ResponseWriter, r *http.Request, minRole string) (string, bool) {
	wsID := wsauth.TrustedWorkspace(r)
	if wsID == "" {
		wsID = strings.TrimSpace(r.URL.Query().Get("workspaceId"))
	}
	if wsID == "" {
		http.Error(w, "workspace required", http.StatusBadRequest)
		return "", false
	}
	if !wsauth.Require(w, r, wsID, minRole) {
		return "", false
	}
	return wsID, true
}
