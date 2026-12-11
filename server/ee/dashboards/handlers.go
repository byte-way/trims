package dashboards

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"

	"github.com/byte-way/trims/server/internal/analytics"
	"github.com/byte-way/trims/server/internal/auditlog"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/clientip"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/byte-way/trims/server/internal/wsauth"
)

// publicDashboardCacheKey is the Redis key for a public dashboard payload.
// Cached for a short TTL (60s): the public endpoint is unauthenticated and
// runs ~9 analytics queries per request, so caching protects the DB from being
// pounded if a dashboard link gets shared widely. Cache is invalidated on edit
// and delete; password gating runs before the cache lookup.
func publicDashboardCacheKey(id string) string {
	return "trims:pubdash:" + id
}

func invalidatePublicDashboardCache(ctx context.Context, id string) {
	_ = cache.DeleteKey(ctx, publicDashboardCacheKey(id))
}

// InvalidateWorkspacePublicDashboardCache makes branding changes visible on
// every public dashboard immediately instead of waiting for the payload TTL.
func InvalidateWorkspacePublicDashboardCache(ctx context.Context, workspaceID string) {
	if db.Pool == nil || strings.TrimSpace(workspaceID) == "" {
		return
	}
	rows, err := db.Pool.Query(ctx, `SELECT id::text FROM dashboards WHERE workspace_id = $1::uuid`, workspaceID)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			invalidatePublicDashboardCache(ctx, id)
		}
	}
}

var dashboardSectionKeys = []string{
	"overview", "traffic", "quality", "geo", "cities", "devices", "browsers", "os", "languages",
	"referrers", "social", "search", "utm", "hourly", "top_links", "conversions", "funnel",
	"retention", "cohorts", "dark_social", "performance", "forecast", "smart_insights", "live", "click_log",
}

func defaultDashboardSections() map[string]bool {
	sections := make(map[string]bool, len(dashboardSectionKeys))
	for _, key := range dashboardSectionKeys {
		sections[key] = true
	}
	return sections
}

// Missing keys are enabled for forward compatibility. Only an explicit false
// hides a section, so older dashboards automatically gain newly shipped data.
func dashboardSectionEnabled(sections map[string]bool, key string) bool {
	enabled, exists := sections[key]
	return !exists || enabled
}

type Dashboard struct {
	ID              string          `json:"id"`
	WorkspaceID     string          `json:"workspaceId"`
	UserID          *string         `json:"userId,omitempty"`
	LinkID          *string         `json:"linkId,omitempty"`
	FolderID        *string         `json:"folderId,omitempty"`
	Name            *string         `json:"name,omitempty"`
	DoIndex         bool            `json:"doIndex"`
	Password        *string         `json:"-"`
	HasPassword     bool            `json:"hasPassword"`
	ShowConversions bool            `json:"showConversions"`
	Sections        map[string]bool `json:"sections,omitempty"`
	CreatedAt       time.Time       `json:"createdAt"`
	UpdatedAt       time.Time       `json:"updatedAt"`
}

type CreateDashboardRequest struct {
	WorkspaceID     string          `json:"workspaceId,omitempty"`
	LinkID          *string         `json:"linkId,omitempty"`
	FolderID        *string         `json:"folderId,omitempty"`
	Name            string          `json:"name,omitempty"`
	DoIndex         bool            `json:"doIndex"`
	Password        *string         `json:"password,omitempty"`
	ShowConversions bool            `json:"showConversions"`
	Sections        map[string]bool `json:"sections,omitempty"`
}

func HandleDashboards(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		handleListDashboards(w, r)
	case http.MethodPost:
		handleCreateDashboard(w, r)
	case http.MethodPatch, http.MethodPut:
		handleUpdateDashboard(w, r)
	case http.MethodDelete:
		handleDeleteDashboard(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleUpdateDashboard edits an existing dashboard's config (name, sections,
// conversions, indexing, password). Route: PATCH /api/dashboards/:id
// Authorized by workspace membership. Only the provided fields are changed.
func handleUpdateDashboard(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/dashboards/")
	if id == "" || strings.Contains(id, "/") {
		httpjson.Error(w, "dashboard ID required", 400)
		return
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		httpjson.Error(w, "unauthorized", 401)
		return
	}

	var req struct {
		Name            *string         `json:"name,omitempty"`
		DoIndex         *bool           `json:"doIndex,omitempty"`
		ShowConversions *bool           `json:"showConversions,omitempty"`
		Sections        map[string]bool `json:"sections,omitempty"`
		Password        *string         `json:"password,omitempty"` // "" clears, non-empty sets, omitted leaves as-is
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Error(w, "invalid JSON body", 400)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	// Load the dashboard's own workspace, then require editor there (the old
	// membership-only check let viewers edit and ignored API-key scoping).
	var wsID string
	err := db.Pool.QueryRow(ctx,
		`SELECT workspace_id::text FROM dashboards WHERE id::text = $1`, id).Scan(&wsID)
	if err != nil {
		httpjson.Error(w, "dashboard not found", 404)
		return
	}
	if !wsauth.Require(w, r, wsID, "editor") || !workspacePlanAllows(w, r, wsID) {
		return
	}

	// Build a dynamic UPDATE from only the provided fields.
	sets := []string{}
	args := []any{}
	add := func(expr string, val any) {
		args = append(args, val)
		sets = append(sets, expr+" = $"+strconv.Itoa(len(args)))
	}
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if n == "" {
			sets = append(sets, "name = NULL")
		} else {
			add("name", n)
		}
	}
	if req.DoIndex != nil {
		add("do_index", *req.DoIndex)
	}
	if req.ShowConversions != nil {
		add("show_conversions", *req.ShowConversions)
	}
	if req.Sections != nil {
		sectionsJSON, _ := json.Marshal(req.Sections)
		add("sections", sectionsJSON)
	}
	if req.Password != nil {
		if strings.TrimSpace(*req.Password) == "" {
			sets = append(sets, "password = NULL")
		} else {
			hashed, herr := bcrypt.GenerateFromPassword([]byte(*req.Password), bcrypt.DefaultCost)
			if herr != nil {
				httpjson.Error(w, "failed to hash password", 500)
				return
			}
			add("password", string(hashed))
		}
	}
	if len(sets) == 0 {
		httpjson.Error(w, "no fields to update", 400)
		return
	}
	sets = append(sets, "updated_at = NOW()")

	// Scope by workspace too so the id alone can never reach another tenant's row.
	args = append(args, id, wsID)
	query := "UPDATE dashboards SET " + strings.Join(sets, ", ") +
		" WHERE id::text = $" + strconv.Itoa(len(args)-1) + " AND workspace_id::text = $" + strconv.Itoa(len(args))
	if _, err := db.Pool.Exec(ctx, query, args...); err != nil {
		httpjson.Error(w, "failed to update dashboard", 500)
		return
	}
	// Bust the public cache so the change is visible immediately.
	invalidatePublicDashboardCache(ctx, id)

	auditlog.Record(r.Context(), auditlog.RecordParams{
		WorkspaceID:  wsID,
		UserID:       userID,
		Action:       "dashboard.updated",
		ResourceType: "dashboard",
		ResourceID:   id,
		Description:  "Updated shared dashboard",
		IPAddress:    auditClientIP(r),
		UserAgent:    r.UserAgent(),
	})

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

func handleCreateDashboard(w http.ResponseWriter, r *http.Request) {
	var req CreateDashboardRequest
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
	if wsID == "" {
		httpjson.Error(w, "workspace required", 400)
		return
	}

	userID, _ := r.Context().Value(auth.UserIDKey).(string)

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	// Creating a shared dashboard publishes workspace analytics: editor only.
	if !wsauth.Require(w, r, wsID, "editor") || !workspacePlanAllows(w, r, wsID) {
		return
	}

	// A link scope must be a live link of this workspace. linkId was inserted as
	// sent, so an editor of any workspace could scope a public dashboard to another
	// tenant's link and read that link's analytics on /d/{id} (the focus-link
	// queries there select by short code alone).
	if req.LinkID != nil && strings.TrimSpace(*req.LinkID) == "" {
		req.LinkID = nil
	}
	if req.FolderID != nil && strings.TrimSpace(*req.FolderID) == "" {
		req.FolderID = nil
	}
	if req.FolderID != nil {
		// The public view never applied a folder scope, so a "folder" dashboard
		// published the whole workspace. Refuse it until the scope exists.
		httpjson.Error(w, "folder-scoped dashboards are not supported yet; scope the dashboard to a link or to the whole workspace", 400)
		return
	}
	if req.LinkID != nil {
		trimmed := strings.TrimSpace(*req.LinkID)
		req.LinkID = &trimmed
		var inWorkspace bool
		if err := db.Pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM links WHERE id::text = $1 AND workspace_id = $2::uuid AND deleted_at IS NULL)`,
			trimmed, wsID).Scan(&inWorkspace); err != nil {
			httpjson.Error(w, "failed to validate link", 500)
			return
		}
		if !inWorkspace {
			httpjson.Error(w, "link not found in this workspace", 404)
			return
		}
	}

	// Hash the password at rest with bcrypt so a leaked DB doesn't expose
	// raw passwords. Empty-or-nil -> store NULL (public dashboard).
	var passwordArg any = nil
	if req.Password != nil && strings.TrimSpace(*req.Password) != "" {
		hashed, err := bcrypt.GenerateFromPassword([]byte(*req.Password), bcrypt.DefaultCost)
		if err != nil {
			httpjson.Error(w, "failed to hash password", 500)
			return
		}
		passwordArg = string(hashed)
	}

	// Keep one canonical default set. Future section keys remain visible because
	// the public renderer treats only explicit false values as disabled.
	sections := req.Sections
	if sections == nil {
		sections = defaultDashboardSections()
	}
	sectionsJSON, _ := json.Marshal(sections)

	var nameArg any = nil
	if strings.TrimSpace(req.Name) != "" {
		nameArg = strings.TrimSpace(req.Name)
	}

	var id string
	err := db.Pool.QueryRow(ctx, `
		INSERT INTO dashboards (workspace_id, user_id, link_id, folder_id, do_index, password, show_conversions, sections, name)
		VALUES ($1::uuid, NULLIF($2,'')::uuid, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id
	`, wsID, userID, req.LinkID, req.FolderID, req.DoIndex, passwordArg, req.ShowConversions, sectionsJSON, nameArg).Scan(&id)
	if err != nil {
		errMsg := err.Error()
		if strings.Contains(errMsg, "unique") || strings.Contains(errMsg, "duplicate") {
			httpjson.Error(w, "A dashboard already exists for this link/folder. Try creating one without a specific link scope.", 409)
		} else if strings.Contains(errMsg, "does not exist") || strings.Contains(errMsg, "column") {
			httpjson.Error(w, "Database not migrated. Run: psql -f migrations/032_dashboard_sections.sql", 500)
		} else {
			// The raw database error stays out of the response.
			zap.L().Warn("create dashboard", zap.Error(err))
			httpjson.Error(w, "failed to create dashboard", 500)
		}
		return
	}

	auditlog.Record(r.Context(), auditlog.RecordParams{
		WorkspaceID:  wsID,
		UserID:       userID,
		Action:       "dashboard.created",
		ResourceType: "dashboard",
		ResourceID:   id,
		Description:  "Created shared dashboard",
		IPAddress:    auditClientIP(r),
		UserAgent:    r.UserAgent(),
	})

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]string{"id": id})
}

func handleListDashboards(w http.ResponseWriter, r *http.Request) {
	wsID := extractWorkspaceID(r)
	if wsID == "" {
		httpjson.Error(w, "workspace required", 400)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	// Only members may list a workspace's dashboards; API keys only their own.
	if !wsauth.Require(w, r, wsID, "viewer") {
		return
	}

	rows, err := db.Pool.Query(ctx, `
		SELECT id, workspace_id, user_id, link_id, folder_id, name, do_index,
		       password IS NOT NULL, show_conversions, COALESCE(sections, '{}'::jsonb), created_at, updated_at
		FROM dashboards WHERE workspace_id = $1
		ORDER BY created_at DESC
	`, wsID)
	if err != nil {
		httpjson.Error(w, "query failed", 500)
		return
	}
	defer rows.Close()

	var dashboards []Dashboard
	for rows.Next() {
		var d Dashboard
		var sectionsRaw []byte
		if err := rows.Scan(&d.ID, &d.WorkspaceID, &d.UserID, &d.LinkID, &d.FolderID, &d.Name,
			&d.DoIndex, &d.HasPassword, &d.ShowConversions, &sectionsRaw, &d.CreatedAt, &d.UpdatedAt); err == nil {
			if len(sectionsRaw) > 0 {
				json.Unmarshal(sectionsRaw, &d.Sections)
			}
			dashboards = append(dashboards, d)
		}
	}
	if dashboards == nil {
		dashboards = []Dashboard{}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"dashboards": dashboards})
}

func handleDeleteDashboard(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/dashboards/")
	if id == "" {
		httpjson.Error(w, "dashboard ID required", 400)
		return
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		httpjson.Error(w, "unauthorized", 401)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	// The UI deletes by id alone: load the dashboard's workspace and require
	// editor there before deleting, scoped by workspace_id.
	var wsID string
	if err := db.Pool.QueryRow(ctx,
		`SELECT workspace_id::text FROM dashboards WHERE id::text = $1`, id).Scan(&wsID); err != nil {
		httpjson.Error(w, "dashboard not found", 404)
		return
	}
	if !wsauth.Require(w, r, wsID, "editor") {
		return
	}
	tag, err := db.Pool.Exec(ctx,
		`DELETE FROM dashboards WHERE id::text = $1 AND workspace_id::text = $2`, id, wsID)
	if err != nil || tag.RowsAffected() == 0 {
		httpjson.Error(w, "dashboard not found", 404)
		return
	}
	invalidatePublicDashboardCache(ctx, id)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// HandlePublicDashboard serves the public view of a dashboard at /d/{id}: its
// analytics JSON, or with ?meta=1 only its branding and dashboard metadata.
// There is no sign-in; a dashboard can have a password instead.
func HandlePublicDashboard(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/d/")
	if id == "" {
		http.NotFound(w, r)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	d, ok := loadPublicDashboard(ctx, id)
	if !ok {
		http.NotFound(w, r)
		return
	}

	// Branding is safe public metadata and must be available before password
	// verification so white-label loading, password, error, and server metadata
	// never flash the platform identity.
	branding := loadDashboardBranding(ctx, d.WorkspaceID)
	dashName := ""
	if d.Name != nil {
		dashName = *d.Name
	}
	public := map[string]any{
		"branding": branding,
		"dashboard": map[string]any{
			"id": d.ID, "name": dashName, "do_index": d.DoIndex,
			"has_password": d.Password != nil && *d.Password != "",
		},
	}
	if r.URL.Query().Get("meta") == "1" {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(public)
		return
	}
	if !checkDashboardPassword(w, r, ctx, id, d.Password, public) {
		return
	}

	// Build the link-scope filter. If the dashboard is scoped to a single link,
	// only that link's data is shown. Otherwise the whole workspace is used.
	scopeByLink := d.LinkID != nil && *d.LinkID != ""
	var scopedShortCode string
	if scopeByLink {
		// A dashboard scoped to a deleted link is gone with it. A failed lookup must
		// not leave scopedShortCode empty, because that would widen the dashboard to
		// the whole workspace.
		//
		// The link must still belong to the dashboard's workspace. Otherwise a
		// dashboard scoped to another tenant's link, or to a link later moved to
		// another workspace, would serve that link's analytics publicly.
		if err := db.Pool.QueryRow(ctx,
			`SELECT short_code FROM links WHERE id = $1::uuid AND workspace_id = $2::uuid AND deleted_at IS NULL`, *d.LinkID, d.WorkspaceID).
			Scan(&scopedShortCode); err != nil || scopedShortCode == "" {
			httpjson.Error(w, "Dashboard not found", http.StatusNotFound)
			return
		}
	}

	// Cache lookup (post password verification). The payload is identical for
	// every visitor with the same scope, so we cache the JSON for 60s.
	cacheKey := publicDashboardCacheKey(d.ID)
	if serveCachedDashboard(w, ctx, cacheKey, d.DoIndex) {
		return
	}

	s := dashboardScope{workspaceID: d.WorkspaceID, since: time.Now().AddDate(0, 0, -30), code: scopedShortCode}
	data := loadPublicDashboardData(ctx, d, s)
	data.dropHidden(d.Sections)

	w.Header().Set("Content-Type", "application/json")
	setRobotsTag(w, d.DoIndex)
	writeDashboardPayload(w, ctx, data.payload(branding, map[string]any{
		"id":               d.ID,
		"name":             dashName,
		"show_conversions": d.ShowConversions,
		"do_index":         d.DoIndex,
		"sections":         d.Sections,
		"scoped_link":      scopedShortCode,
		"is_link_scoped":   scopeByLink,
	}), cacheKey)
}

// loadPublicDashboard reads a dashboard for its public view, with its password
// hash in Password and its sections filled in. It reports false for a missing
// dashboard and for one the public view must not serve.
func loadPublicDashboard(ctx context.Context, id string) (d Dashboard, ok bool) {
	var sectionsRaw []byte
	// A dashboard of a deleted workspace is gone with it. Workspace and account
	// deletion are soft deletes that leave dashboard rows behind, and this lookup
	// had no workspace check, so the public URL kept serving the analytics.
	err := db.Pool.QueryRow(ctx, `
		SELECT d.id, d.workspace_id, d.link_id, d.folder_id, d.name, d.do_index, d.password, d.show_conversions, COALESCE(d.sections, '{}'::jsonb), d.created_at
		FROM dashboards d
		JOIN workspaces w ON w.id = d.workspace_id AND w.deleted_at IS NULL
		WHERE d.id = $1
	`, id).Scan(&d.ID, &d.WorkspaceID, &d.LinkID, &d.FolderID, &d.Name, &d.DoIndex, &d.Password, &d.ShowConversions, &sectionsRaw, &d.CreatedAt)
	if err != nil {
		return d, false
	}
	// Folder scope is not implemented, and ignoring it would publish the whole
	// workspace. Fail closed until it exists; creation refuses folderId.
	if d.FolderID != nil && strings.TrimSpace(*d.FolderID) != "" {
		return d, false
	}
	d.Sections = map[string]bool{}
	if len(sectionsRaw) > 0 {
		json.Unmarshal(sectionsRaw, &d.Sections)
	}
	if len(d.Sections) == 0 {
		d.Sections = defaultDashboardSections()
	}
	return d, true
}

// loadDashboardBranding reads the workspace branding the public view shows.
func loadDashboardBranding(ctx context.Context, workspaceID string) map[string]any {
	var brandName, brandLogo, brandColor, brandFavicon string
	var brandWhiteLabel bool
	_ = db.Pool.QueryRow(ctx, `
		SELECT COALESCE(name,''), COALESCE(logo_url,''), COALESCE(brand_color,''),
		       COALESCE(favicon_url,''), COALESCE(white_label,false)
		FROM workspaces WHERE id = $1 AND deleted_at IS NULL
	`, workspaceID).Scan(&brandName, &brandLogo, &brandColor, &brandFavicon, &brandWhiteLabel)
	return map[string]any{
		"workspace_name": brandName, "logo": brandLogo, "brand_color": brandColor,
		"favicon": brandFavicon, "white_label": brandWhiteLabel,
	}
}

// checkDashboardPassword reads the password the visitor sent and checks it
// against the dashboard's, when it has one. Wrong guesses are counted per
// dashboard and client IP, and a locked-out visitor is refused even with the
// right password. It answers the request itself when the visitor may not see
// the dashboard, with public (the branding and dashboard metadata) in the
// answer so the password form can be drawn.
func checkDashboardPassword(w http.ResponseWriter, r *http.Request, ctx context.Context, id string, passwordHash *string, public map[string]any) (proceed bool) {
	// Accept passwords in a POST body so secrets do not leak into URLs, browser
	// history, referrers, or proxy logs. Query support remains for old links.
	var supplied string
	if r.Method == http.MethodPost {
		var body struct {
			Password string `json:"password"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body)
		supplied = body.Password
	} else {
		supplied = r.URL.Query().Get("password")
	}
	if len(supplied) > 256 {
		httpjson.Error(w, "password is too long", http.StatusBadRequest)
		return
	}
	if passwordHash == nil || *passwordHash == "" {
		return true
	}
	needPassword := func(status int, msg string) {
		w.Header().Set("Content-Type", "application/json")
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "900")
		}
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]any{"error": msg, "needs_password": true, "branding": public["branding"], "dashboard": public["dashboard"]})
	}
	// The lock is checked before the password, so a correct guess during a
	// lockout is refused too and the counter really slows a guesser down.
	attemptKey := "trims:pubdash:password:" + id + ":" + auditClientIP(r)
	if cache.Client != nil {
		if n, _ := cache.Client.Get(ctx, attemptKey).Int64(); n >= publicDashboardMaxPasswordAttempts {
			needPassword(http.StatusTooManyRequests, "too many attempts")
			return
		}
	}
	// An empty password is the first visit asking for the form, not a guess.
	if supplied == "" {
		needPassword(http.StatusUnauthorized, "password required")
		return
	}
	if !verifyDashboardPassword(*passwordHash, supplied) {
		if cache.Client != nil {
			attempts, _ := cache.Client.Incr(ctx, attemptKey).Result()
			if attempts == 1 {
				_ = cache.Client.Expire(ctx, attemptKey, 15*time.Minute).Err()
			}
		}
		needPassword(http.StatusUnauthorized, "password required")
		return
	}
	return true
}

// serveCachedDashboard writes the cached payload when there is one, and
// reports whether it did.
func serveCachedDashboard(w http.ResponseWriter, ctx context.Context, cacheKey string, index bool) bool {
	cached, err := cache.GetString(ctx, cacheKey)
	if err != nil || cached == "" {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Cache", "HIT")
	setRobotsTag(w, index)
	w.Write([]byte(cached))
	return true
}

// setRobotsTag tells crawlers whether the owner lets them index the dashboard.
func setRobotsTag(w http.ResponseWriter, index bool) {
	if index {
		w.Header().Set("X-Robots-Tag", "index, follow")
	} else {
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	}
}

// dashboardScope is what the public dashboard's queries filter on.
type dashboardScope struct {
	workspaceID string
	since       time.Time // start of the 30-day window
	code        string    // the scoped link's short_code; "" = the whole workspace
}

// publicDashboardData is the analytics in a public dashboard payload.
type publicDashboardData struct {
	totals                               dashboardTotals
	daily                                []dailyRow
	hourly                               [][]int
	countries                            []countryRow
	referrers, social, search            []referrerRow
	devices                              []deviceRow
	browsers, operatingSystems           []breakdownRow
	cities, languages                    []breakdownRow
	utmSources, utmMediums, utmCampaigns []breakdownRow
	topLinks                             []linkRow
	funnel, cohorts                      []map[string]any
	retention                            map[string]any
	focusCode                            string // the link the insight sections describe
	insights                             focusInsights
	recentClicks                         []map[string]any
	conversions                          map[string]any
}

// loadPublicDashboardData runs the public dashboard's queries. The browser, OS,
// city, language, UTM, social and search breakdowns are queried only when their
// section is on, to keep this public, unauthenticated endpoint's cost bounded.
func loadPublicDashboardData(ctx context.Context, d Dashboard, s dashboardScope) publicDashboardData {
	t := loadDashboardTotals(ctx, s)
	p := publicDashboardData{
		totals:           t,
		daily:            loadDashboardDaily(ctx, s),
		hourly:           loadDashboardHourly(ctx, s),
		countries:        loadDashboardCountries(ctx, s, t.clicks),
		referrers:        loadDashboardReferrers(ctx, s, t.clicks),
		devices:          loadDashboardDevices(ctx, s, t.clicks),
		topLinks:         loadDashboardTopLinks(ctx, s),
		social:           []referrerRow{},
		search:           []referrerRow{},
		browsers:         []breakdownRow{},
		operatingSystems: []breakdownRow{},
		cities:           []breakdownRow{},
		languages:        []breakdownRow{},
		utmSources:       []breakdownRow{},
		utmMediums:       []breakdownRow{},
		utmCampaigns:     []breakdownRow{},
	}
	if dashboardSectionEnabled(d.Sections, "browsers") {
		p.browsers = loadDashboardBreakdown(ctx, s, t.clicks, "browser")
	}
	if dashboardSectionEnabled(d.Sections, "os") {
		p.operatingSystems = loadDashboardBreakdown(ctx, s, t.clicks, "os")
	}
	if dashboardSectionEnabled(d.Sections, "cities") {
		p.cities = loadDashboardBreakdown(ctx, s, t.clicks, "city")
	}
	if dashboardSectionEnabled(d.Sections, "languages") {
		p.languages = loadDashboardBreakdown(ctx, s, t.clicks, "language")
	}
	// UTM attribution lives on the link row, so it needs the utm_* columns.
	if dashboardSectionEnabled(d.Sections, "utm") {
		p.utmSources = loadDashboardUTM(ctx, s, t.clicks, "utm_source")
		p.utmMediums = loadDashboardUTM(ctx, s, t.clicks, "utm_medium")
		p.utmCampaigns = loadDashboardUTM(ctx, s, t.clicks, "utm_campaign")
	}
	// Attribution groups reuse the same stored referrer field as the authenticated
	// analytics page rather than approximating categories in the browser.
	if dashboardSectionEnabled(d.Sections, "social") {
		p.social = loadDashboardReferrerGroup(ctx, s, t.clicks, analytics.SocialReferrerSQL("ae.referer"))
	}
	if dashboardSectionEnabled(d.Sections, "search") {
		p.search = loadDashboardReferrerGroup(ctx, s, t.clicks, `(ae.referer ILIKE '%google.%' OR ae.referer ILIKE '%bing.%' OR ae.referer ILIKE '%duckduckgo.%' OR ae.referer ILIKE '%yahoo.%')`)
	}
	p.funnel = []map[string]any{
		{"name": "Human clicks", "value": t.clicks},
		{"name": "Unique sessions", "value": t.sessions},
		{"name": "Return visitors", "value": t.returning},
		{"name": "Conversions", "value": t.conversions},
	}
	p.cohorts, p.retention = loadDashboardCohorts(ctx, s)
	p.focusCode = s.code
	if p.focusCode == "" && len(p.topLinks) > 0 {
		p.focusCode = p.topLinks[0].Alias
	}
	p.insights = loadFocusInsights(ctx, p.focusCode, s.since, t.clicks)
	// Recent events are owner-controlled sections and omit IP,
	// session identifiers, user agents, and customer data.
	p.recentClicks = loadDashboardRecent(ctx, d.Sections, s)
	// Conversions: aggregate only (never individual customer PII). Opt-in via
	// the dashboard's show_conversions flag.
	p.conversions = loadDashboardConversions(ctx, d, d.Sections, s.code != "", s.since)
	return p
}

// dropHidden empties what the sections the owner switched off would show, so
// it is left out of the payload rather than only hidden by the page. This JSON
// is public. Same keys the page gates on.
//
// Some series feed more than one section (web/src/app/(ee)/d/[id]/client.tsx):
// the daily series also draws the overview sparklines and the forecast and
// insights history, countries also feed the overview and live cards, and so
// on. Those are dropped only when every section that reads them is off, so a
// section that is still on keeps its data.
func (p *publicDashboardData) dropHidden(sections map[string]bool) {
	show := func(key string) bool { return dashboardSectionEnabled(sections, key) }
	anyShown := func(keys ...string) bool {
		for _, k := range keys {
			if show(k) {
				return true
			}
		}
		return false
	}
	if !anyShown("traffic", "overview", "forecast", "smart_insights") {
		p.daily = []dailyRow{}
	}
	if !anyShown("hourly", "overview", "smart_insights") {
		p.hourly = make([][]int, 7)
		for i := range p.hourly {
			p.hourly[i] = make([]int, 24)
		}
	}
	// The top-links list (titles, aliases, destination hosts) is what the owner
	// hides with this switch, including the live tab's copy of it. focus_code is
	// kept: it names the link the insight sections describe.
	if !show("top_links") {
		p.topLinks = []linkRow{}
	}
	if !anyShown("geo", "overview", "live", "smart_insights") {
		p.countries = []countryRow{}
	}
	if !anyShown("devices", "quality", "smart_insights") {
		p.devices = []deviceRow{}
	}
	if !anyShown("referrers", "smart_insights") {
		p.referrers = []referrerRow{}
	}
	if !show("funnel") {
		p.funnel = []map[string]any{}
	}
	if !show("retention") {
		p.retention = map[string]any{"series": []map[string]any{}, "periodLabels": []string{}}
	}
	if !show("cohorts") {
		p.cohorts = []map[string]any{}
	}
	if !show("dark_social") {
		p.insights.darkSocial = nil
	}
	if !show("performance") {
		p.insights.performance = nil
	}
	if !show("forecast") {
		p.insights.forecast = nil
	}
	if !show("smart_insights") {
		p.insights.smartInsights = nil
		p.insights.alerts = []map[string]any{}
	}
}

// payload is the public dashboard JSON.
func (p *publicDashboardData) payload(branding, dashboard map[string]any) map[string]any {
	return map[string]any{
		"branding":            branding,
		"dashboard":           dashboard,
		"summary":             p.totals.summary(len(p.countries)),
		"daily":               p.daily,
		"countries":           p.countries,
		"referrers":           p.referrers,
		"social_referrers":    p.social,
		"search_referrers":    p.search,
		"devices":             p.devices,
		"browsers":            p.browsers,
		"operating_systems":   p.operatingSystems,
		"cities":              p.cities,
		"languages":           p.languages,
		"utm_sources":         p.utmSources,
		"utm_mediums":         p.utmMediums,
		"utm_campaigns":       p.utmCampaigns,
		"conversions":         p.conversions,
		"funnel":              p.funnel,
		"retention":           p.retention,
		"cohorts":             p.cohorts,
		"dark_social":         p.insights.darkSocial,
		"performance":         p.insights.performance,
		"forecast":            p.insights.forecast,
		"smart_insights":      p.insights.smartInsights,
		"alerts":              p.insights.alerts,
		"recent_clicks":       p.recentClicks,
		"focus_code":          p.focusCode,
		"top_links":           p.topLinks,
		"hourly_distribution": p.hourly,
	}
}

// dashboardTotals are the headline counts of the 30-day window, and of the
// window before it for the comparison deltas.
type dashboardTotals struct {
	clicks, unique, bots     int // human clicks, unique IPs, bot clicks
	activeLinks, activeDays  int
	prevClicks, prevUnique   int
	prevActiveDays           int
	sessions, returning, vpn int // stored audience quality and security counts
	conversions              int
}

// loadDashboardTotals reads the headline counts.
func loadDashboardTotals(ctx context.Context, s dashboardScope) (t dashboardTotals) {
	db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FILTER (WHERE ae.is_bot = false OR ae.is_bot IS NULL),
		        COUNT(DISTINCT ae.ip) FILTER (WHERE ae.is_bot = false OR ae.is_bot IS NULL),
		        COUNT(*) FILTER (WHERE ae.is_bot = true)
		 FROM analytics_events ae JOIN links l ON l.short_code = ae.short_code
		 WHERE l.workspace_id = $1 AND l.deleted_at IS NULL AND ae.created_at >= $2 AND ($3 = '' OR ae.short_code = $3)`,
		s.workspaceID, s.since, s.code).Scan(&t.clicks, &t.unique, &t.bots)

	// Previous-period metrics power the exact same comparison deltas as the
	// authenticated analytics page.
	prevSince := s.since.AddDate(0, 0, -30)
	_ = db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FILTER (WHERE ae.is_bot = false OR ae.is_bot IS NULL),
		        COUNT(DISTINCT ae.ip) FILTER (WHERE ae.is_bot = false OR ae.is_bot IS NULL),
		        COUNT(DISTINCT DATE(ae.created_at)) FILTER (WHERE ae.is_bot = false OR ae.is_bot IS NULL)
		 FROM analytics_events ae JOIN links l ON l.short_code = ae.short_code
		 WHERE l.workspace_id = $1 AND l.deleted_at IS NULL AND ae.created_at >= $2 AND ae.created_at < $3
		   AND ($4 = '' OR ae.short_code = $4)`,
		s.workspaceID, prevSince, s.since, s.code).Scan(&t.prevClicks, &t.prevUnique, &t.prevActiveDays)
	_ = db.Pool.QueryRow(ctx,
		`SELECT COUNT(DISTINCT DATE(ae.created_at)) FROM analytics_events ae
		 JOIN links l ON l.short_code = ae.short_code AND l.deleted_at IS NULL
		 WHERE l.workspace_id = $1 AND ae.created_at >= $2 AND ae.is_bot = false
		   AND ($3 = '' OR ae.short_code = $3)`,
		s.workspaceID, s.since, s.code).Scan(&t.activeDays)

	if s.code != "" {
		t.activeLinks = 1
	} else {
		db.Pool.QueryRow(ctx,
			`SELECT COUNT(*) FROM links WHERE workspace_id = $1 AND deleted_at IS NULL`,
			s.workspaceID).Scan(&t.activeLinks)
	}

	// Stored audience quality and security aggregates. No IPs or fingerprints
	// leave the backend.
	_ = db.Pool.QueryRow(ctx, `SELECT COUNT(DISTINCT ae.session_id),
		COUNT(DISTINCT ae.session_id) FILTER (WHERE ae.is_return_visitor = true),
		COUNT(*) FILTER (WHERE ae.is_vpn = true)
		FROM analytics_events ae JOIN links l ON l.short_code = ae.short_code AND l.deleted_at IS NULL
		WHERE l.workspace_id = $1 AND ae.created_at >= $2 AND ae.is_bot = false
		AND ($3 = '' OR ae.short_code = $3)`, s.workspaceID, s.since, s.code).
		Scan(&t.sessions, &t.returning, &t.vpn)

	_ = db.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM conversion_events ce
		JOIN links l ON l.short_code = ce.short_code AND l.deleted_at IS NULL
		WHERE l.workspace_id = $1 AND ce.occurred_at >= $2 AND ($3 = '' OR ce.short_code = $3)`,
		s.workspaceID, s.since, s.code).Scan(&t.conversions)
	return t
}

// summary is the payload's summary block. countries is how many countries the
// payload lists.
func (t dashboardTotals) summary(countries int) map[string]any {
	humanClicks := t.clicks
	allClicks := t.clicks + t.bots
	botPct := 0.0
	if allClicks > 0 {
		botPct = float64(t.bots) * 100 / float64(allClicks)
	}
	avgPerDay := 0.0
	if t.activeDays > 0 {
		avgPerDay = float64(t.clicks) / float64(t.activeDays)
	}
	avgPerVisitor := 0.0
	if t.unique > 0 {
		avgPerVisitor = float64(t.clicks) / float64(t.unique)
	}
	prevAvgPerDay := 0.0
	if t.prevActiveDays > 0 {
		prevAvgPerDay = float64(t.prevClicks) / float64(t.prevActiveDays)
	}
	prevAvgPerVisitor := 0.0
	if t.prevUnique > 0 {
		prevAvgPerVisitor = float64(t.prevClicks) / float64(t.prevUnique)
	}
	return map[string]any{
		"total_clicks":           t.clicks,
		"unique_visitors":        t.unique,
		"human_clicks":           humanClicks,
		"bot_clicks":             t.bots,
		"bot_percentage":         botPct,
		"active_links":           t.activeLinks,
		"active_days":            t.activeDays,
		"period_days":            30,
		"avg_clicks_per_day":     avgPerDay,
		"avg_clicks_per_visitor": avgPerVisitor,
		"countries":              countries,
		"unique_sessions":        t.sessions,
		"returning_visitors":     t.returning,
		"vpn_clicks":             t.vpn,
		"prev_period": map[string]any{
			"total_clicks": t.prevClicks, "unique_visitors": t.prevUnique,
			"active_links": t.activeLinks, "active_days": t.prevActiveDays,
			"avg_clicks_per_day": prevAvgPerDay, "avg_clicks_per_visitor": prevAvgPerVisitor,
		},
	}
}

type dailyRow struct {
	Date   string `json:"date"`
	Clicks int    `json:"clicks"`
	Unique int    `json:"unique_visitors"`
}

// loadDashboardDaily reads clicks and unique visitors per day.
func loadDashboardDaily(ctx context.Context, s dashboardScope) []dailyRow {
	daily := []dailyRow{}
	dRows, _ := db.Pool.Query(ctx,
		`SELECT DATE(ae.created_at)::text, COUNT(*), COUNT(DISTINCT ae.ip)
		 FROM analytics_events ae JOIN links l ON l.short_code = ae.short_code AND l.deleted_at IS NULL
		 WHERE l.workspace_id = $1 AND ae.created_at >= $2 AND ae.is_bot = false AND ($3 = '' OR ae.short_code = $3)
		 GROUP BY DATE(ae.created_at) ORDER BY DATE(ae.created_at)`,
		s.workspaceID, s.since, s.code)
	if dRows != nil {
		defer dRows.Close()
		for dRows.Next() {
			var dr dailyRow
			if dRows.Scan(&dr.Date, &dr.Clicks, &dr.Unique) == nil {
				daily = append(daily, dr)
			}
		}
	}
	return daily
}

type countryRow struct {
	Country string  `json:"country"`
	Clicks  int     `json:"clicks"`
	Pct     float64 `json:"pct"`
}

// loadDashboardCountries reads the 15 countries with the most clicks. Each
// share is a percentage of total, the window's human clicks.
func loadDashboardCountries(ctx context.Context, s dashboardScope, total int) []countryRow {
	countries := []countryRow{}
	cRows, _ := db.Pool.Query(ctx,
		`SELECT COALESCE(ae.country,'Unknown'), COUNT(*),
		        ROUND(COUNT(*)::numeric * 100 / NULLIF($4, 0), 1)
		 FROM analytics_events ae JOIN links l ON l.short_code = ae.short_code AND l.deleted_at IS NULL
		 WHERE l.workspace_id = $1 AND ae.created_at >= $2 AND ae.is_bot = false AND ae.country != '' AND ($3 = '' OR ae.short_code = $3)
		 GROUP BY ae.country ORDER BY COUNT(*) DESC LIMIT 15`,
		s.workspaceID, s.since, s.code, total)
	if cRows != nil {
		defer cRows.Close()
		for cRows.Next() {
			var cr countryRow
			if cRows.Scan(&cr.Country, &cr.Clicks, &cr.Pct) == nil {
				countries = append(countries, cr)
			}
		}
	}
	return countries
}

type referrerRow struct {
	Referrer string  `json:"referrer"`
	Clicks   int     `json:"clicks"`
	Pct      float64 `json:"pct"`
}

// loadDashboardReferrers reads the 10 referrer hosts with the most clicks.
func loadDashboardReferrers(ctx context.Context, s dashboardScope, total int) []referrerRow {
	referrers := []referrerRow{}
	rRows, _ := db.Pool.Query(ctx,
		`SELECT `+analytics.ReferrerHostSQL("ae.referer")+`, COUNT(*),
		        ROUND(COUNT(*)::numeric * 100 / NULLIF($4, 0), 1)
		 FROM analytics_events ae JOIN links l ON l.short_code = ae.short_code AND l.deleted_at IS NULL
		 WHERE l.workspace_id = $1 AND ae.created_at >= $2 AND ae.is_bot = false AND ($3 = '' OR ae.short_code = $3)
		 GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT 10`,
		s.workspaceID, s.since, s.code, total)
	if rRows != nil {
		defer rRows.Close()
		for rRows.Next() {
			var rr referrerRow
			if rRows.Scan(&rr.Referrer, &rr.Clicks, &rr.Pct) == nil {
				referrers = append(referrers, rr)
			}
		}
	}
	return referrers
}

type deviceRow struct {
	Device string  `json:"device"`
	Clicks int     `json:"clicks"`
	Pct    float64 `json:"pct"`
}

// loadDashboardDevices reads clicks by device type, most clicked first.
func loadDashboardDevices(ctx context.Context, s dashboardScope, total int) []deviceRow {
	devices := []deviceRow{}
	devRows, _ := db.Pool.Query(ctx,
		`SELECT COALESCE(ae.device,'Unknown'), COUNT(*),
		        ROUND(COUNT(*)::numeric * 100 / NULLIF($4, 0), 1)
		 FROM analytics_events ae JOIN links l ON l.short_code = ae.short_code AND l.deleted_at IS NULL
		 WHERE l.workspace_id = $1 AND ae.created_at >= $2 AND ae.is_bot = false AND ($3 = '' OR ae.short_code = $3)
		 GROUP BY ae.device ORDER BY COUNT(*) DESC LIMIT 10`,
		s.workspaceID, s.since, s.code, total)
	if devRows != nil {
		defer devRows.Close()
		for devRows.Next() {
			var dr deviceRow
			if devRows.Scan(&dr.Device, &dr.Clicks, &dr.Pct) == nil {
				devices = append(devices, dr)
			}
		}
	}
	return devices
}

type linkRow struct {
	Alias        string `json:"alias"`
	Title        string `json:"title"`
	OriginalURL  string `json:"original_url"`
	Clicks       int    `json:"clicks"`
	UniqueClicks int    `json:"unique_clicks"`
	CreatedAt    string `json:"created_at"`
}

// loadDashboardTopLinks reads the 10 links with the most clicks.
func loadDashboardTopLinks(ctx context.Context, s dashboardScope) []linkRow {
	topLinks := []linkRow{}
	// A password-protected link's destination is what its password guards; this
	// public payload printed it for every top link.
	lRows, _ := db.Pool.Query(ctx,
		`SELECT l.short_code, COALESCE(l.title,''),
		        CASE WHEN COALESCE(l.password_hash,'') = '' THEN COALESCE(l.original_url,'') ELSE '' END,
		        COUNT(ae.id), COUNT(DISTINCT ae.ip), l.created_at
		 FROM links l LEFT JOIN analytics_events ae
		   ON ae.short_code = l.short_code AND ae.created_at >= $2 AND ae.is_bot = false
		 WHERE l.workspace_id = $1 AND l.deleted_at IS NULL AND ($3 = '' OR l.short_code = $3)
		 GROUP BY l.short_code, l.title, l.original_url, l.password_hash, l.created_at
		 ORDER BY COUNT(ae.id) DESC LIMIT 10`,
		s.workspaceID, s.since, s.code)
	if lRows != nil {
		defer lRows.Close()
		for lRows.Next() {
			var lr linkRow
			var created time.Time
			if lRows.Scan(&lr.Alias, &lr.Title, &lr.OriginalURL, &lr.Clicks, &lr.UniqueClicks, &created) == nil {
				lr.CreatedAt = created.UTC().Format(time.RFC3339)
				topLinks = append(topLinks, lr)
			}
		}
	}
	return topLinks
}

type breakdownRow struct {
	Name   string  `json:"name"`
	Clicks int     `json:"clicks"`
	Pct    float64 `json:"pct"`
}

// loadDashboardBreakdown counts clicks by a column of analytics_events, top 10
// first. Each share is a percentage of total, the window's human clicks.
func loadDashboardBreakdown(ctx context.Context, s dashboardScope, total int, col string) []breakdownRow {
	out := []breakdownRow{}
	q := `SELECT COALESCE(NULLIF(ae.` + col + `,''),'Unknown'), COUNT(*),
	        ROUND(COUNT(*)::numeric * 100 / NULLIF($4, 0), 1)
	      FROM analytics_events ae JOIN links l ON l.short_code = ae.short_code AND l.deleted_at IS NULL
	      WHERE l.workspace_id = $1 AND ae.created_at >= $2 AND ae.is_bot = false AND ($3 = '' OR ae.short_code = $3)
	      GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT 10`
	rows, err := db.Pool.Query(ctx, q, s.workspaceID, s.since, s.code, total)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var br breakdownRow
		if rows.Scan(&br.Name, &br.Clicks, &br.Pct) == nil {
			out = append(out, br)
		}
	}
	return out
}

// loadDashboardUTM counts clicks by one of the links' UTM columns, top 10 first.
func loadDashboardUTM(ctx context.Context, s dashboardScope, total int, col string) []breakdownRow {
	out := []breakdownRow{}
	q := `SELECT COALESCE(NULLIF(l.` + col + `,''),'Unattributed'), COUNT(*),
	        ROUND(COUNT(*)::numeric * 100 / NULLIF($4, 0), 1)
	      FROM analytics_events ae JOIN links l ON l.short_code = ae.short_code AND l.deleted_at IS NULL
	      WHERE l.workspace_id = $1 AND ae.created_at >= $2 AND ae.is_bot = false AND ($3 = '' OR ae.short_code = $3)
	        AND COALESCE(l.` + col + `,'') <> ''
	      GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT 10`
	rows, err := db.Pool.Query(ctx, q, s.workspaceID, s.since, s.code, total)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var br breakdownRow
		if rows.Scan(&br.Name, &br.Clicks, &br.Pct) == nil {
			out = append(out, br)
		}
	}
	return out
}

// loadDashboardReferrerGroup reads the top 20 referrer hosts among the clicks
// whose referrer matches predicate, a SQL condition on ae.referer.
func loadDashboardReferrerGroup(ctx context.Context, s dashboardScope, total int, predicate string) []referrerRow {
	out := []referrerRow{}
	q := `SELECT ` + analytics.ReferrerHostSQL("ae.referer") + `, COUNT(*),
	        ROUND(COUNT(*)::numeric * 100 / NULLIF($4, 0), 1)
	      FROM analytics_events ae JOIN links l ON l.short_code = ae.short_code AND l.deleted_at IS NULL
	      WHERE l.workspace_id = $1 AND ae.created_at >= $2 AND ae.is_bot = false
	        AND ($3 = '' OR ae.short_code = $3) AND ` + predicate + `
	      GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT 20`
	rows, err := db.Pool.Query(ctx, q, s.workspaceID, s.since, s.code, total)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var row referrerRow
		if rows.Scan(&row.Referrer, &row.Clicks, &row.Pct) == nil {
			out = append(out, row)
		}
	}
	return out
}

// loadDashboardCohorts reads the weekly visitor cohorts once, for both the
// cohorts table and the retention chart.
func loadDashboardCohorts(ctx context.Context, s dashboardScope) ([]map[string]any, map[string]any) {
	cohortTotals := map[string]int{}
	cohortValues := map[string]map[int]float64{}
	maxWeek := -1
	cohortRows, _ := db.Pool.Query(ctx, `SELECT vc.cohort_date::text, vc.week_offset,
		SUM(vc.retained_visitors), SUM(vc.total_in_cohort)
		FROM visitor_cohorts vc JOIN links l ON l.short_code = vc.short_code AND l.deleted_at IS NULL
		WHERE l.workspace_id = $1 AND vc.cohort_date >= $2::date AND ($3 = '' OR vc.short_code = $3)
		GROUP BY vc.cohort_date, vc.week_offset ORDER BY vc.cohort_date, vc.week_offset`,
		s.workspaceID, s.since, s.code)
	if cohortRows != nil {
		defer cohortRows.Close()
		for cohortRows.Next() {
			var label string
			var offset, retained, cohortTotal int
			if cohortRows.Scan(&label, &offset, &retained, &cohortTotal) != nil {
				continue
			}
			if cohortValues[label] == nil {
				cohortValues[label] = map[int]float64{}
			}
			pct := 0.0
			if cohortTotal > 0 {
				pct = float64(retained) * 100 / float64(cohortTotal)
			}
			cohortValues[label][offset] = pct
			if offset == 0 || cohortTotals[label] == 0 {
				cohortTotals[label] = cohortTotal
			}
			if offset > maxWeek {
				maxWeek = offset
			}
		}
	}
	periodLabels := []string{}
	for i := 0; i <= maxWeek; i++ {
		periodLabels = append(periodLabels, "Week "+strconv.Itoa(i))
	}
	cohorts := []map[string]any{}
	retentionSeries := []map[string]any{}
	for label, byWeek := range cohortValues {
		values := make([]float64, len(periodLabels))
		for offset, value := range byWeek {
			if offset >= 0 && offset < len(values) {
				values[offset] = value
			}
		}
		cohorts = append(cohorts, map[string]any{"cohortLabel": label, "cohortSize": cohortTotals[label], "retentionValues": values, "periodLabels": periodLabels})
		retentionSeries = append(retentionSeries, map[string]any{"name": label, "data": values})
	}
	retention := map[string]any{"series": retentionSeries, "periodLabels": periodLabels}
	return cohorts, retention
}

// focusInsights are the insight sections of the payload. They describe one
// link: the scoped one, or else the workspace's most clicked link.
type focusInsights struct {
	darkSocial, performance, forecast, smartInsights map[string]any
	alerts                                           []map[string]any
}

// loadFocusInsights reads the insight sections for the link with this
// short_code. totalClicks, the window's human clicks, is what the dark social
// share is a percentage of. An empty code reads nothing.
func loadFocusInsights(ctx context.Context, focusCode string, since time.Time, totalClicks int) (fi focusInsights) {
	fi.alerts = []map[string]any{}
	if focusCode == "" {
		return fi
	}
	var darkCount int
	_ = db.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM analytics_events WHERE short_code=$1 AND created_at >= $2 AND dark_social=true`, focusCode, since).Scan(&darkCount)
	uas := []string{}
	if rows, err := db.Pool.Query(ctx, `SELECT COALESCE(user_agent,'') FROM analytics_events WHERE short_code=$1 AND created_at >= $2 AND dark_social=true ORDER BY created_at DESC LIMIT 10000`, focusCode, since); err == nil {
		for rows.Next() {
			var ua string
			if rows.Scan(&ua) == nil {
				uas = append(uas, ua)
			}
		}
		rows.Close()
	}
	classified := analytics.ClassifyDarkSocialSources(uas)
	darkPct := 0.0
	if totalClicks > 0 {
		darkPct = float64(darkCount) * 100 / float64(totalClicks)
	}
	fi.darkSocial = map[string]any{"total_clicks": totalClicks, "dark_social_clicks": darkCount, "dark_social_pct": darkPct, "sources": classified.Breakdown}

	var perfTotal, perfHuman, perfSessions int
	var avgScore, percentile float64
	_ = db.Pool.QueryRow(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE is_bot=false), COALESCE(AVG(click_score),0), COUNT(DISTINCT session_id) FROM analytics_events WHERE short_code=$1`, focusCode).
		Scan(&perfTotal, &perfHuman, &avgScore, &perfSessions)
	_ = db.Pool.QueryRow(ctx, `SELECT COALESCE(pct,0) FROM (SELECT short_code, PERCENT_RANK() OVER (ORDER BY click_count)*100 pct FROM links WHERE deleted_at IS NULL AND click_count > 0) ranked WHERE short_code=$1`, focusCode).Scan(&percentile)
	perfBotPct := 0.0
	if perfTotal > 0 {
		perfBotPct = float64(perfTotal-perfHuman) * 100 / float64(perfTotal)
	}
	fi.performance = map[string]any{"total_clicks": perfTotal, "human_clicks": perfHuman, "bot_percentage": perfBotPct, "avg_click_score": avgScore, "unique_sessions": perfSessions, "percentile_rank": percentile}

	series := []float64{}
	if rows, err := db.Pool.Query(ctx, `SELECT COUNT(*)::float8 FROM analytics_events WHERE short_code=$1 AND created_at >= NOW()-INTERVAL '90 days' AND is_bot=false GROUP BY DATE(created_at) ORDER BY DATE(created_at)`, focusCode); err == nil {
		for rows.Next() {
			var value float64
			if rows.Scan(&value) == nil {
				series = append(series, value)
			}
		}
		rows.Close()
	}
	fi.forecast = map[string]any{"forecast": analytics.Forecast(series, 7), "trend": analytics.LinearRegression(series), "series_length": len(series)}
	if features, err := analytics.GetLatestMLFeatures(ctx, focusCode); err == nil {
		fi.smartInsights = features
	}
	if rows, err := db.Pool.Query(ctx, `SELECT alert_type, message, COALESCE(severity,''), created_at FROM click_alerts WHERE short_code=$1 ORDER BY created_at DESC LIMIT 20`, focusCode); err == nil {
		for rows.Next() {
			var kind, message, severity string
			var created time.Time
			if rows.Scan(&kind, &message, &severity, &created) == nil {
				fi.alerts = append(fi.alerts, map[string]any{"alert_type": kind, "message": message, "severity": severity, "created_at": created.UTC().Format(time.RFC3339)})
			}
		}
		rows.Close()
	}
	return fi
}

// loadDashboardHourly reads the weekday by hour matrix.
func loadDashboardHourly(ctx context.Context, s dashboardScope) (hourly [][]int) {
	hourly = make([][]int, 7)
	for i := range hourly {
		hourly[i] = make([]int, 24)
	}
	hRows, _ := db.Pool.Query(ctx,
		`SELECT ((EXTRACT(DOW FROM ae.created_at)::int + 6) % 7), EXTRACT(HOUR FROM ae.created_at)::int, COUNT(*)
		 FROM analytics_events ae JOIN links l ON l.short_code = ae.short_code AND l.deleted_at IS NULL
		 WHERE l.workspace_id = $1 AND ae.created_at >= $2 AND ae.is_bot = false AND ($3 = '' OR ae.short_code = $3)
		 GROUP BY 1, 2`,
		s.workspaceID, s.since, s.code)
	if hRows != nil {
		defer hRows.Close()
		for hRows.Next() {
			var day, hour, cnt int
			if hRows.Scan(&day, &hour, &cnt) == nil && day >= 0 && day < 7 && hour >= 0 && hour < 24 {
				hourly[day][hour] = cnt
			}
		}
	}
	return hourly
}

// loadDashboardRecent reads recent events without visitor details.
func loadDashboardRecent(ctx context.Context, sections map[string]bool, s dashboardScope) (recentClicks []map[string]any) {
	recentClicks = []map[string]any{}
	if dashboardSectionEnabled(sections, "live") || dashboardSectionEnabled(sections, "click_log") {
		if rows, err := db.Pool.Query(ctx, `SELECT ae.short_code, COALESCE(ae.country,''), COALESCE(ae.city,''), COALESCE(ae.device,''), COALESCE(ae.device_name,''), COALESCE(ae.browser,''), COALESCE(ae.os,''), COALESCE(ae.referer,''), ae.created_at FROM analytics_events ae JOIN links l ON l.short_code=ae.short_code AND l.deleted_at IS NULL WHERE l.workspace_id=$1 AND ($2='' OR ae.short_code=$2) AND NOT COALESCE(ae.is_bot,false) ORDER BY ae.created_at DESC LIMIT 100`, s.workspaceID, s.code); err == nil {
			for rows.Next() {
				var code, country, city, device, deviceName, browser, osName, ref string
				var created time.Time
				if rows.Scan(&code, &country, &city, &device, &deviceName, &browser, &osName, &ref, &created) == nil {
					recentClicks = append(recentClicks, map[string]any{"url": code, "country": country, "city": city, "device": device, "device_name": deviceName, "browser": browser, "os": osName, "referer": ref, "time": created.UTC().Format(time.RFC3339)})
				}
			}
			rows.Close()
		}
	}
	return recentClicks
}

// loadDashboardConversions reads conversion totals.
func loadDashboardConversions(ctx context.Context, d Dashboard, sections map[string]bool, scopeByLink bool, since time.Time) (conversions map[string]any) {

	if d.ShowConversions && dashboardSectionEnabled(sections, "conversions") {
		var leads, sales int
		var revenue int64
		if scopeByLink && d.LinkID != nil {
			db.Pool.QueryRow(ctx,
				`SELECT COUNT(*) FROM lead_events WHERE workspace_id = $1 AND created_at >= $2 AND link_id = $3::uuid`,
				d.WorkspaceID, since, *d.LinkID).Scan(&leads)
			db.Pool.QueryRow(ctx,
				`SELECT COUNT(*), COALESCE(SUM(amount),0) FROM sale_events WHERE workspace_id = $1 AND created_at >= $2 AND link_id = $3::uuid`,
				d.WorkspaceID, since, *d.LinkID).Scan(&sales, &revenue)
		} else {
			db.Pool.QueryRow(ctx,
				`SELECT COUNT(*) FROM lead_events WHERE workspace_id = $1 AND created_at >= $2`,
				d.WorkspaceID, since).Scan(&leads)
			db.Pool.QueryRow(ctx,
				`SELECT COUNT(*), COALESCE(SUM(amount),0) FROM sale_events WHERE workspace_id = $1 AND created_at >= $2`,
				d.WorkspaceID, since).Scan(&sales, &revenue)
		}
		convRate := 0.0
		if leads > 0 {
			convRate = float64(sales) * 100 / float64(leads)
		}
		conversions = map[string]any{
			"leads": leads, "sales": sales, "revenue": revenue, "conversion_rate": convRate,
		}
	}
	return conversions
}

// writeDashboardPayload caches and writes the dashboard JSON.
func writeDashboardPayload(w http.ResponseWriter, ctx context.Context, payload map[string]any, cacheKey string) {
	body, err := json.Marshal(payload)
	if err != nil {
		httpjson.Error(w, "failed to encode dashboard", 500)
		return
	}
	// Best-effort cache write (60s TTL). Failures are silent: cache is purely
	// an optimization, the endpoint still works without Redis.
	_ = cache.SetEx(ctx, cacheKey, string(body), 60*time.Second)
	w.Header().Set("X-Cache", "MISS")
	w.Write(body)
}

// extractWorkspaceID prefers the API key's workspace; the query value is only
// a claim and must pass wsauth.Require.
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

// auditClientIP is the client IP for audit logging and the public password
// lockout. It delegates to internal/clientip, which trusts forwarded headers
// only from our own proxies (as internal/webhooks does). Trusting the leftmost
// X-Forwarded-For value from anyone would let a guesser send a new value on
// every request and get a fresh 10-attempt lockout bucket each time.
func auditClientIP(r *http.Request) string {
	return clientip.From(r)
}

// verifyDashboardPassword checks the supplied password against the stored hash.
// It supports bcrypt hashes (preferred) and falls back to a plain-text
// comparison for legacy rows created before hashing was introduced.
func verifyDashboardPassword(storedHash, supplied string) bool {
	if supplied == "" {
		return false
	}
	// bcrypt hashes always start with "$2a$", "$2b$", or "$2y$".
	if strings.HasPrefix(storedHash, "$2") {
		return bcrypt.CompareHashAndPassword([]byte(storedHash), []byte(supplied)) == nil
	}
	// Legacy plaintext rows created before hashing was introduced. Compared in
	// constant time so response timing does not reveal how much of a guess matched.
	return subtle.ConstantTimeCompare([]byte(storedHash), []byte(supplied)) == 1
}

// publicDashboardMaxPasswordAttempts is how many wrong passwords one IP may try
// on one dashboard per 15 minutes before it is refused without a check.
const publicDashboardMaxPasswordAttempts = 10

// workspacePlanAllows reports whether workspaceID's own plan includes advanced
// analytics, the feature shareable dashboards belong to, and writes the upgrade
// response when it does not. The route gate (saas.RequireFeature) only sees a
// workspace in the query or the API key, and otherwise uses the caller's best
// plan anywhere. The dashboard sends the workspace in the body, so a member of
// any paid workspace could publish dashboards for a free one.
func workspacePlanAllows(w http.ResponseWriter, r *http.Request, workspaceID string) bool {
	plan, err := saas.GetWorkspacePlan(r.Context(), workspaceID)
	if err != nil || !saas.HasFeature(plan, saas.FeatureAdvancedAnalytics) {
		saas.WriteUpgradeRequired(w, saas.FeatureAdvancedAnalytics, "Shareable dashboards are available on the Pro plan.")
		return false
	}
	return true
}
