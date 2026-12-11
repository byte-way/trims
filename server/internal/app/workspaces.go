package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/byte-way/trims/server/ee/dashboards"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/billing"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/byte-way/trims/server/internal/usage"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"
)

// resolveWorkspaceID decides which workspace a new link belongs to, in
// descending order of explicitness: the request body, the auth context (how the
// public v1 API injects an API token's workspace), the query string, and finally
// (for an authenticated caller only) the user's default workspace.
//
// That last step is for links created from the homepage shortener. Those
// requests carry the session (the fetch shim in
// web/src/components/system/fetch-proxy.tsx adds credentials) but no workspace,
// and listLinksHandler filters on `workspace_id=$1`, so without it the link
// would work and record clicks while staying invisible to the person who created
// it.
//
// fallback is a function rather than a value so the database is only consulted
// when every explicit source came up empty, which is the uncommon case.
// Anonymous callers never reach it: they may not name a workspace at all (the
// caller enforces that), and inventing one for them would attribute a stranger's
// link to a real account.
func resolveWorkspaceID(bodyWS, ctxWS, queryWS, queryWSAlt, userID string, fallback func() string) string {
	for _, candidate := range []string{bodyWS, ctxWS, queryWS, queryWSAlt} {
		if v := strings.TrimSpace(candidate); v != "" {
			return v
		}
	}
	if userID == "" || fallback == nil {
		return ""
	}
	return strings.TrimSpace(fallback())
}

// defaultWorkspaceForUser returns the workspace a link should land in when an
// authenticated caller names none, or "" when the user has no workspace yet
// (the link then stays workspace-less).
//
// Ordering mirrors the dashboard. GET /api/workspaces returns
// `ORDER BY w.created_at DESC`, and WorkspaceSwitcher selects `workspaces[0]`
// when nothing is active, so newest-first puts the link in the same workspace
// the user is looking at after a fresh sign-in. Any other ordering would still
// hide links from someone with more than one workspace.
//
// Membership predicate matches the one used everywhere else: owner or a row in
// workspace_members. The caller still runs this through requireWorkspaceAccess,
// so a race that deletes the workspace between the two queries fails closed
// rather than writing into something the user cannot see.
func defaultWorkspaceForUser(ctx context.Context, userID string) string {
	if userID == "" || db.Pool == nil {
		return ""
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	var id string
	err := db.Pool.QueryRow(dbCtx, `
		SELECT w.id::text
		  FROM workspaces w
		  LEFT JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id = $1
		 WHERE w.deleted_at IS NULL
		   AND (w.owner_id = $1 OR wm.user_id IS NOT NULL)
		 ORDER BY w.created_at DESC
		 LIMIT 1`, userID).Scan(&id)
	if err != nil {
		// No workspace is an ordinary state for a brand-new account, so it is not
		// an error. Anything else is worth knowing about but must not fail the
		// request: creating the link unattached is strictly better than refusing.
		if !errors.Is(err, pgx.ErrNoRows) {
			logger.Warn("resolve default workspace", zap.Error(err))
		}
		return ""
	}
	return id
}

type workspacePayload struct {
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	Plan        string `json:"plan"`
	Description string `json:"description"`
	Logo        string `json:"logo"`
}

// workspacePlanLimits reports a plan's limits in the workspace JSON shape, with
// -1 meaning unlimited. The numbers come from the saas plan table that
// enforcement uses, keyed by the real plan ids (Business is "intermediate",
// Premium is "advanced").
func workspacePlanLimits(plan string) map[string]int {
	p := saas.PlanForName(strings.TrimSpace(plan))
	unlimitedIfZero := func(n int) int {
		if n <= 0 {
			return -1
		}
		return n
	}
	return map[string]int{
		"links":       unlimitedIfZero(p.MaxLinksTotal),
		"clicks":      -1, // redirects are never metered
		"workspaces":  unlimitedIfZero(p.MaxWorkspaces),
		"teamMembers": unlimitedIfZero(p.MaxMembers),
		"apiCalls":    p.APIRequestsPerMonth,
		"storage":     -1, // not tracked or enforced
	}
}

// workspaceRow is the flat set of columns needed to build a workspace API
// response. Grouping them in a struct keeps callers readable: the previous
// long positional signature was hard to maintain as branding fields grew.
type workspaceRow struct {
	ID                    string
	Name                  string
	Slug                  string
	Plan                  string
	Description           string
	Logo                  string
	Role                  string // caller's effective role
	BrandColor            string
	FaviconURL            string
	CustomDashboardDomain string
	WhiteLabel            bool
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// workspaceResponse builds the JSON shape for a workspace. `Role` is the
// caller's effective role in the workspace ("owner" for the actual owner,
// otherwise the workspace_members.role: admin/editor/viewer/client). The
// frontend needs this to gate UI actions (invite / change role / remove) so
// non-admin members don't see buttons that will 403 on click. Pass "" if the
// role isn't relevant (e.g. workspace creation returns just the new record).
func workspaceResponse(row workspaceRow) map[string]any {
	plan := row.Plan
	if strings.TrimSpace(plan) == "" {
		plan = "free"
	}
	return map[string]any{
		"id":                      row.ID,
		"name":                    row.Name,
		"slug":                    row.Slug,
		"plan":                    plan,
		"description":             row.Description,
		"logo":                    row.Logo,
		"role":                    row.Role,
		"brand_color":             row.BrandColor,
		"favicon_url":             row.FaviconURL,
		"custom_dashboard_domain": row.CustomDashboardDomain,
		"white_label":             row.WhiteLabel,
		"createdAt":               row.CreatedAt.UTC().Format(time.RFC3339),
		"updatedAt":               row.UpdatedAt.UTC().Format(time.RFC3339),
		"settings": map[string]any{
			"timezone":      "UTC",
			"dateFormat":    "MM/DD/YYYY",
			"timeFormat":    "12h",
			"currency":      "USD",
			"language":      "en",
			"theme":         "system",
			"notifications": map[string]any{"email": true, "slack": false, "webhook": false, "frequency": "daily"},
		},
		"limits": workspacePlanLimits(plan),
		"billing": map[string]any{
			"currentPeriodStart": row.CreatedAt.UTC().Format(time.RFC3339),
			"currentPeriodEnd":   row.CreatedAt.AddDate(0, 1, 0).UTC().Format(time.RFC3339),
			"status":             "active",
		},
	}
}

func workspacesHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	switch r.Method {
	case http.MethodGet:
		// Include the caller's role and all branding fields so the client can
		// gate UI actions and populate the Brand & White-Label form without a
		// second round-trip.
		rows, err := db.Pool.Query(ctx,
			`SELECT w.id::text, w.name, w.slug, w.plan,
			        COALESCE(w.description,''), COALESCE(w.logo_url,''),
			        COALESCE(w.brand_color,''), COALESCE(w.favicon_url,''),
			        COALESCE(w.custom_dashboard_domain,''), COALESCE(w.white_label, false),
			        w.created_at, w.updated_at,
			        CASE WHEN w.owner_id = $1 THEN 'owner' ELSE COALESCE(wm.role,'') END AS caller_role
			 FROM workspaces w
			 LEFT JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id = $1
			 WHERE w.deleted_at IS NULL
			   AND (w.owner_id = $1 OR wm.user_id IS NOT NULL)
			 ORDER BY w.created_at DESC`, userID)
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
		defer rows.Close()
		workspaces := []map[string]any{}
		for rows.Next() {
			var row workspaceRow
			if rows.Scan(
				&row.ID, &row.Name, &row.Slug, &row.Plan,
				&row.Description, &row.Logo,
				&row.BrandColor, &row.FaviconURL, &row.CustomDashboardDomain, &row.WhiteLabel,
				&row.CreatedAt, &row.UpdatedAt, &row.Role,
			) == nil {
				workspaces = append(workspaces, workspaceResponse(row))
			}
		}
		jsonResponse(w, map[string]any{"workspaces": workspaces}, 200)
	case http.MethodPost:
		var req workspacePayload
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON", 400)
			return
		}
		req.Name = strings.TrimSpace(req.Name)
		req.Slug = strings.TrimSpace(req.Slug)
		// New workspaces always start on Free, whatever plan the client sends; paid
		// plans come only from billing.
		req.Plan = "free"
		if len(req.Name) < 3 || len(req.Name) > 50 {
			errorResponse(w, "Invalid workspace name", 400)
			return
		}
		if !regexp.MustCompile(`^[a-z0-9-]{3,30}$`).MatchString(req.Slug) {
			errorResponse(w, "Invalid workspace slug", 400)
			return
		}
		// Workspace-count limit: the best plan among the workspaces this user
		// owns (saas.OwnerPlan; membership of someone else's paid workspace
		// does not raise it). Free 1, Pro 3, Business 10, Premium unlimited
		// (MaxWorkspaces 0 = unlimited).
		ownerPlan, perr := saas.OwnerPlan(ctx, userID)
		if perr != nil {
			logger.Error("workspace create: resolve plan", zap.Error(perr))
			errorResponse(w, "Could not check your plan's workspace limit. Please try again.", 500)
			return
		}
		tx, err := db.Pool.Begin(ctx)
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
		defer tx.Rollback(ctx)
		if ownerPlan.MaxWorkspaces > 0 {
			// Serialise concurrent creates by the same user so two parallel
			// requests can't both pass the count check.
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('ws-create:' || $1))`, userID); err != nil {
				errorResponse(w, "Database error", 500)
				return
			}
			var owned int
			if err := tx.QueryRow(ctx,
				`SELECT COUNT(*) FROM workspaces WHERE owner_id = $1 AND deleted_at IS NULL`, userID).Scan(&owned); err != nil {
				errorResponse(w, "Database error", 500)
				return
			}
			if owned >= ownerPlan.MaxWorkspaces {
				next := saas.NextPlanUp(ownerPlan.Name)
				noun := "workspaces"
				if ownerPlan.MaxWorkspaces == 1 {
					noun = "workspace"
				}
				saas.WriteLimitReached(w, "workspaces", next, fmt.Sprintf(
					"Your %s plan includes %d %s. Upgrade to %s to create more, or delete a workspace you no longer need.",
					saas.PlanDisplayName(ownerPlan.Name), ownerPlan.MaxWorkspaces, noun, saas.PlanDisplayName(next)))
				return
			}
		}
		var id string
		var createdAt, updatedAt time.Time
		err = tx.QueryRow(ctx,
			`INSERT INTO workspaces (owner_id, name, slug, plan, description, logo_url)
			 VALUES ($1, $2, $3, $4, $5, $6)
			 RETURNING id::text, created_at, updated_at`,
			userID, req.Name, req.Slug, req.Plan, req.Description, req.Logo).Scan(&id, &createdAt, &updatedAt)
		if err != nil {
			if pgErr, ok := err.(*pgconn.PgError); ok && pgErr.Code == "23505" {
				errorResponse(w, "Workspace slug already exists", 409)
				return
			}
			errorResponse(w, "Failed to create workspace", 500)
			return
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO workspace_members (workspace_id, user_id, role, invited_by, joined_at, updated_at)
			 VALUES ($1, $2, 'owner', $2, NOW(), NOW())
			 ON CONFLICT (workspace_id, user_id) DO UPDATE SET role = 'owner', updated_at = NOW()`,
			id, userID); err != nil {
			errorResponse(w, "Failed to create workspace", 500)
			return
		}
		if err := tx.Commit(ctx); err != nil {
			errorResponse(w, "Failed to create workspace", 500)
			return
		}
		// The creator is always the owner of the workspace they just made.
		jsonResponse(w, map[string]any{"workspace": workspaceResponse(workspaceRow{
			ID: id, Name: req.Name, Slug: req.Slug, Plan: req.Plan,
			Description: req.Description, Logo: req.Logo, Role: "owner",
			CreatedAt: createdAt, UpdatedAt: updatedAt,
		})}, 201)
	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

// workspaceItemHandler handles PATCH and DELETE on a bare workspace id
// (/api/workspaces/:id). PATCH accepts JSON (name/slug/branding fields) or a
// multipart form with a "logo" file. DELETE soft-deletes the workspace (owner
// only).
func workspaceItemHandler(w http.ResponseWriter, r *http.Request, workspaceID string) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	if workspaceID == "" {
		errorResponse(w, "workspace id required", 400)
		return
	}
	// Resolve the role here instead of via requireWorkspaceAccess so each action
	// can refuse with its own message (a viewer trying to delete is told "owner
	// only", not "read-only access").
	callerRole, isMember, roleErr := effectiveWorkspaceRole(ctx, workspaceID, userID)
	if roleErr != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	if !isMember {
		errorResponse(w, "Workspace not found or unauthorized", 404)
		return
	}
	if r.Method == http.MethodPatch && workspaceRoleRank[callerRole] < workspaceRoleRank["editor"] {
		errorResponse(w, "You need the Editor role or higher to change this workspace's branding", 403)
		return
	}

	switch r.Method {
	case http.MethodDelete:
		deleteWorkspace(w, ctx, workspaceID, userID)
		return

	case http.MethodPatch:
		updateWorkspace(w, r, ctx, workspaceID, callerRole, userID)
		return

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

// deleteWorkspace answers DELETE /api/workspaces/{id}.
func deleteWorkspace(w http.ResponseWriter, ctx context.Context, workspaceID string, userID string) {
	var ownerID string
	if err := db.Pool.QueryRow(ctx, `SELECT COALESCE(owner_id::text,'') FROM workspaces WHERE id = $1 AND deleted_at IS NULL`, workspaceID).Scan(&ownerID); err != nil {
		errorResponse(w, "Workspace not found", 404)
		return
	}
	if ownerID != userID {
		errorResponse(w, "Only the workspace owner can delete this workspace", 403)
		return
	}
	// Cancel the paid subscription first. If that fails the workspace is not
	// deleted, so a customer is never billed for a workspace that no longer
	// exists. No-op (nil) for workspaces without a paid subscription.
	if err := billing.CancelWorkspaceSubscription(ctx, workspaceID); err != nil {
		logger.Error("workspace delete: cancel subscription failed",
			zap.String("workspace_id", workspaceID), zap.Error(err))
		errorResponse(w, "We couldn't cancel this workspace's subscription with the billing provider, so the workspace was not deleted. Please try again in a few minutes or cancel the subscription from Billing first.", http.StatusBadGateway)
		return
	}
	// The workspace, its links and its custom domains go together
	// (workspaceDeletionCleanup explains why).
	delTx, err := db.Pool.Begin(ctx)
	if err != nil {
		errorResponse(w, "Failed to delete workspace", 500)
		return
	}
	defer delTx.Rollback(ctx)
	if _, err := delTx.Exec(ctx, `UPDATE workspaces SET deleted_at = NOW(), updated_at = NOW() WHERE id = $1 AND deleted_at IS NULL`, workspaceID); err != nil {
		logger.Error("workspace delete", zap.String("workspace_id", workspaceID), zap.Error(err))
		errorResponse(w, "Failed to delete workspace", 500)
		return
	}
	cacheKeys, hosts, err := workspaceDeletionCleanup(ctx, delTx, []string{workspaceID})
	if err != nil {
		logger.Error("workspace delete: links and domains", zap.String("workspace_id", workspaceID), zap.Error(err))
		errorResponse(w, "Failed to delete workspace", 500)
		return
	}
	if err := delTx.Commit(ctx); err != nil {
		logger.Error("workspace delete: commit", zap.String("workspace_id", workspaceID), zap.Error(err))
		errorResponse(w, "Failed to delete workspace", 500)
		return
	}
	evictWorkspaceDeletionCaches(ctx, []string{workspaceID}, cacheKeys, hosts)
	saas.InvalidateWorkspacePlanCache(workspaceID)
	jsonResponse(w, map[string]any{"success": true}, 200)
}

// updateWorkspace answers PATCH /api/workspaces/{id}.
func updateWorkspace(w http.ResponseWriter, r *http.Request, ctx context.Context, workspaceID string, callerRole string, userID string) {
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(2 << 20); err != nil {
			errorResponse(w, "Invalid multipart form", 400)
			return
		}
		// Accept either "logo" (workspace logo) or "favicon" (dashboard tab
		// icon) in the same endpoint: same size/type rules, different DB
		// column and response key. Callers pass one file per request.
		field := "logo"
		file, _, err := r.FormFile(field)
		if err != nil {
			field = "favicon"
			file, _, err = r.FormFile(field)
			if err != nil {
				errorResponse(w, "logo or favicon file is required", 400)
				return
			}
		}
		defer file.Close()
		// Favicons are usually tiny: cap at 512 KB to keep the base64 data
		// URI stored in postgres small. Logos still get the full 2 MB.
		cap := int64(2 << 20)
		if field == "favicon" {
			cap = 512 << 10
		}
		data, err := io.ReadAll(io.LimitReader(file, cap+1))
		if err != nil || len(data) == 0 || int64(len(data)) > cap {
			errorResponse(w, fmt.Sprintf("%s must be between 1 byte and %d KB", field, cap/1024), 400)
			return
		}
		contentType := http.DetectContentType(data)
		// No SVG. DetectContentType never reports image/svg+xml (an SVG sniffs
		// as text/xml or text/plain), so this case could never match and the
		// error below invited a format that always failed.
		switch contentType {
		case "image/jpeg", "image/png", "image/gif", "image/webp":
		default:
			// http.DetectContentType doesn't know ICO: accept the raw magic
			// bytes for .ico so users can upload the classic favicon format.
			if field == "favicon" && len(data) >= 4 && data[0] == 0x00 && data[1] == 0x00 && data[2] == 0x01 && data[3] == 0x00 {
				contentType = "image/x-icon"
			} else {
				errorResponse(w, "Unsupported image format (use PNG, JPG, WebP, GIF"+func() string {
					if field == "favicon" {
						return ", or ICO)"
					}
					return ")"
				}(), 400)
				return
			}
		}
		dataURL := "data:" + contentType + ";base64," + base64.StdEncoding.EncodeToString(data)
		col := "logo_url"
		respKey := "logo"
		if field == "favicon" {
			col = "favicon_url"
			respKey = "favicon"
		}
		if _, err := db.Pool.Exec(ctx, `UPDATE workspaces SET `+col+` = $1, updated_at = NOW() WHERE id = $2`, dataURL, workspaceID); err != nil {
			errorResponse(w, "Failed to save "+field, 500)
			return
		}
		dashboards.InvalidateWorkspacePublicDashboardCache(ctx, workspaceID)
		jsonResponse(w, map[string]any{respKey: dataURL}, 200)
		return
	}

	var req struct {
		Name                  *string `json:"name"`
		Slug                  *string `json:"slug"`
		Description           *string `json:"description"`
		BrandColor            *string `json:"brand_color"`
		FaviconURL            *string `json:"favicon_url"`
		LogoURL               *string `json:"logo_url"`
		CustomDashboardDomain *string `json:"custom_dashboard_domain"`
		WhiteLabel            *bool   `json:"white_label"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	// Identity- and tenancy-level settings need admin, not merely editor.
	// requireWorkspaceAccess (applied above) only demands editor+ for writes, and
	// renaming the workspace, changing its slug (which changes public URLs), or
	// flipping white_label / custom_dashboard_domain must not be open to any
	// editor. This matches the dedicated settings routes.
	if req.Slug != nil || req.WhiteLabel != nil || req.CustomDashboardDomain != nil || req.Name != nil {
		if workspaceRoleRank[callerRole] < workspaceRoleRank["admin"] {
			errorResponse(w, "Only workspace admins or the owner can rename the workspace or change its slug, white-label or dashboard domain", 403)
			return
		}
	}

	updates := []string{}
	args := []any{}
	add := func(col string, val any) {
		args = append(args, val)
		updates = append(updates, fmt.Sprintf("%s = $%d", col, len(args)))
	}
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if len(n) < 3 || len(n) > 50 {
			errorResponse(w, "Invalid workspace name", 400)
			return
		}
		add("name", n)
	}
	if req.Slug != nil {
		s := strings.TrimSpace(*req.Slug)
		if !regexp.MustCompile(`^[a-z0-9-]{3,30}$`).MatchString(s) {
			errorResponse(w, "Invalid workspace slug", 400)
			return
		}
		add("slug", s)
	}
	if req.Description != nil {
		add("description", strings.TrimSpace(*req.Description))
	}
	if req.BrandColor != nil {
		// Public dashboards and any future server-rendered page get this value,
		// so only the #RRGGBB form the settings page sends is stored.
		if c := strings.TrimSpace(*req.BrandColor); c != "" && !brandColorRe.MatchString(c) {
			errorResponse(w, "Brand color must be a hex color such as #1A2B3C.", 400)
			return
		}
		add("brand_color", strings.TrimSpace(*req.BrandColor))
	}
	if req.FaviconURL != nil {
		add("favicon_url", strings.TrimSpace(*req.FaviconURL))
	}
	if req.LogoURL != nil {
		// Allows clearing the logo (empty string) from the settings UI. Anything
		// else must be an http(s) URL or an image data URL; uploads use
		// their own route. SVG is refused, as the uploader refuses it.
		if l := strings.ToLower(strings.TrimSpace(*req.LogoURL)); l != "" &&
			(!strings.HasPrefix(l, "https://") && !strings.HasPrefix(l, "http://") && !strings.HasPrefix(l, "data:image/") ||
				strings.HasPrefix(l, "data:image/svg")) {
			errorResponse(w, "Logo URL must start with https:// (or be an uploaded image).", 400)
			return
		}
		add("logo_url", strings.TrimSpace(*req.LogoURL))
	}
	if req.CustomDashboardDomain != nil && strings.TrimSpace(*req.CustomDashboardDomain) != "" {
		plan, _ := saas.GetUserPlan(ctx, userID)
		if !saas.HasFeature(plan, saas.FeatureWhiteLabel) {
			saas.WriteUpgradeRequired(w, saas.FeatureWhiteLabel, saas.UpgradeMessage(saas.FeatureWhiteLabel, "Custom dashboard domains"))
			return
		}
		if !isValidHostname(strings.TrimSpace(*req.CustomDashboardDomain)) {
			errorResponse(w, "Custom domain must be a valid hostname (e.g. dashboards.acme.com, no protocol, no trailing slash).", 400)
			return
		}
		// Saving a domain registers it with the Pages project, which must never
		// be asked to serve one of the platform's own names.
		if isPlatformDomain(*req.CustomDashboardDomain) {
			errorResponse(w, "This domain belongs to the platform and can't be used.", 400)
			return
		}
	}
	if req.FaviconURL != nil && strings.TrimSpace(*req.FaviconURL) != "" {
		// Only http(s) URLs are allowed. Blocks accidental javascript:/data: URIs
		// from being pasted into a document.write / <link href=""> later on.
		f := strings.TrimSpace(*req.FaviconURL)
		if !strings.HasPrefix(f, "https://") && !strings.HasPrefix(f, "http://") && !strings.HasPrefix(f, "data:image/") {
			errorResponse(w, "Favicon URL must start with https:// (or be an uploaded image).", 400)
			return
		}
	}
	if req.WhiteLabel != nil && *req.WhiteLabel {
		plan, _ := saas.GetUserPlan(ctx, userID)
		if !saas.HasFeature(plan, saas.FeatureWhiteLabel) {
			saas.WriteUpgradeRequired(w, saas.FeatureWhiteLabel, saas.UpgradeMessage(saas.FeatureWhiteLabel, "White-label branding"))
			return
		}
	}
	if req.CustomDashboardDomain != nil {
		// Lower case, like every Host the lookup compares against.
		cd := strings.ToLower(strings.TrimSpace(*req.CustomDashboardDomain))
		add("custom_dashboard_domain", cd)
		// Auto-provision the domain on Cloudflare Pages (best-effort, no-op
		// unless CF creds are configured) so the customer only adds a CNAME.
		if cd != "" {
			ensureDashboardDomain(cd)
		}
	}
	if req.WhiteLabel != nil {
		add("white_label", *req.WhiteLabel)
	}
	if len(updates) == 0 {
		errorResponse(w, "No fields to update", 400)
		return
	}

	args = append(args, workspaceID)
	query := fmt.Sprintf(
		`UPDATE workspaces SET %s, updated_at = NOW() WHERE id = $%d
			 RETURNING id::text, name, slug, plan,
			           COALESCE(description,''), COALESCE(logo_url,''),
			           COALESCE(brand_color,''), COALESCE(favicon_url,''),
			           COALESCE(custom_dashboard_domain,''), COALESCE(white_label,false),
			           created_at, updated_at`,
		strings.Join(updates, ", "), len(args))
	var row workspaceRow
	if err := db.Pool.QueryRow(ctx, query, args...).Scan(
		&row.ID, &row.Name, &row.Slug, &row.Plan,
		&row.Description, &row.Logo,
		&row.BrandColor, &row.FaviconURL, &row.CustomDashboardDomain, &row.WhiteLabel,
		&row.CreatedAt, &row.UpdatedAt,
	); err != nil {
		if pgErr, ok := err.(*pgconn.PgError); ok && pgErr.Code == "23505" {
			errorResponse(w, "Workspace slug already exists", 409)
			return
		}
		errorResponse(w, "Failed to update workspace", 500)
		return
	}
	// Resolve the caller's role in this workspace so the response matches
	// the shape of /api/workspaces (GET): role-aware UI needs it.
	row.Role, _, _ = effectiveWorkspaceRole(ctx, row.ID, userID)
	if req.Name != nil || req.BrandColor != nil || req.FaviconURL != nil || req.LogoURL != nil || req.CustomDashboardDomain != nil || req.WhiteLabel != nil {
		dashboards.InvalidateWorkspacePublicDashboardCache(ctx, row.ID)
	}
	jsonResponse(w, map[string]any{"workspace": workspaceResponse(row), "logo": row.Logo}, 200)
}

// workspaceDeletionCleanup soft-deletes the links and custom domains of the
// given workspaces inside tx. It returns the redirect-cache keys and domain hosts
// to evict once tx has committed.
//
// Deleting a workspace ("permanently delete the workspace and all of its data",
// in the UI's words) must also stop its links redirecting and release its
// verified domains, or they would keep resolving to the deleted workspace's links
// and block the owner from adding them to another workspace.
func workspaceDeletionCleanup(ctx context.Context, tx pgx.Tx, workspaceIDs []string) (cacheKeys, hosts []string, err error) {
	if len(workspaceIDs) == 0 {
		return nil, nil, nil
	}
	rows, err := tx.Query(ctx, `
		SELECT COALESCE(l.alias, l.short_code), COALESCE(d.domain, '')
		  FROM links l
		  LEFT JOIN domains d ON d.id = l.domain_id AND d.verified = true AND d.deleted_at IS NULL
		 WHERE l.workspace_id = ANY($1::uuid[]) AND l.deleted_at IS NULL`, workspaceIDs)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var alias, host string
		if err := rows.Scan(&alias, &host); err != nil {
			rows.Close()
			return nil, nil, err
		}
		cacheKeys = append(cacheKeys, redirectCacheKey(strings.ToLower(host), alias))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	drows, err := tx.Query(ctx,
		`SELECT domain FROM domains WHERE workspace_id = ANY($1::uuid[]) AND deleted_at IS NULL`, workspaceIDs)
	if err != nil {
		return nil, nil, err
	}
	for drows.Next() {
		var host string
		if err := drows.Scan(&host); err != nil {
			drows.Close()
			return nil, nil, err
		}
		hosts = append(hosts, host)
	}
	drows.Close()
	if err := drows.Err(); err != nil {
		return nil, nil, err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE links SET deleted_at = NOW(), updated_at = NOW() WHERE workspace_id = ANY($1::uuid[]) AND deleted_at IS NULL`,
		workspaceIDs); err != nil {
		return nil, nil, err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE domains SET deleted_at = NOW(), is_default = false, updated_at = NOW() WHERE workspace_id = ANY($1::uuid[]) AND deleted_at IS NULL`,
		workspaceIDs); err != nil {
		return nil, nil, err
	}
	return cacheKeys, hosts, nil
}

// evictWorkspaceDeletionCaches drops what workspaceDeletionCleanup returned.
func evictWorkspaceDeletionCaches(ctx context.Context, workspaceIDs, cacheKeys, hosts []string) {
	for _, k := range cacheKeys {
		evictRedirectCache(k)
	}
	for _, h := range hosts {
		invalidateDomainCache(h)
	}
	for _, id := range workspaceIDs {
		dashboards.InvalidateWorkspacePublicDashboardCache(ctx, id)
	}
}

func workspaceUsageHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/workspaces/"), "/"), "/")
	if len(parts) != 2 || parts[1] != "usage" {
		errorResponse(w, "Not found", 404)
		return
	}
	if !requireWorkspaceAccess(w, r, parts[0], userID) {
		return
	}
	var plan string
	if err := db.Pool.QueryRow(ctx, `SELECT plan FROM workspaces WHERE id::text=$1 AND deleted_at IS NULL`, parts[0]).Scan(&plan); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "Workspace not found", 404)
			return
		}
		errorResponse(w, "Database error", 500)
		return
	}
	// The plan the workspace is entitled to, as every gate resolves it. The
	// column can lag a grant that ended or a webhook still in flight.
	if entitled, perr := saas.GetWorkspacePlan(ctx, parts[0]); perr == nil {
		plan = entitled.Name
	}
	limits := workspacePlanLimits(plan)
	// These counts drive the "you are at your plan limit" UI, so a DB error is an
	// error: zeros would make a workspace at its cap look unused. Counted through
	// internal/usage, so this endpoint and the billing usage card agree, including
	// on whether the owner counts as a seat.
	linksCount, err := usage.LinksTotal(ctx, parts[0])
	if err != nil {
		logger.Error("workspace usage: links count", zap.Error(err))
		errorResponse(w, "Failed to load usage", 500)
		return
	}
	clicksCount, err := usage.ClicksTotal(ctx, parts[0])
	if err != nil {
		logger.Error("workspace usage: clicks count", zap.Error(err))
		errorResponse(w, "Failed to load usage", 500)
		return
	}
	// usage.Members counts the owner plus every distinct member.
	memberCount, err := usage.Members(ctx, parts[0])
	if err != nil {
		logger.Error("workspace usage: member count", zap.Error(err))
		errorResponse(w, "Failed to load usage", 500)
		return
	}
	jsonResponse(w, map[string]any{
		"links":       map[string]any{"current": linksCount, "limit": limits["links"]},
		"clicks":      map[string]any{"current": clicksCount, "limit": limits["clicks"]},
		"teamMembers": map[string]any{"current": memberCount, "limit": limits["teamMembers"]},
		// storage is not tracked yet; reported as null rather than a fake 0.
		"storage": map[string]any{"current": nil, "limit": limits["storage"]},
	}, 200)
}

// workspaceSettingsHandler serves a workspace's feature settings:
//
//	PATCH /api/workspaces/:id/settings  turn conversions or webhooks on or off
//	GET   /api/workspaces/:id/invite    the invite code and the feature switches
func workspaceSettingsHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	// Extract workspace ID from path: /api/workspaces/:id/settings or /api/workspaces/:id/invite-code etc.
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/workspaces/")
	parts := strings.SplitN(trimmed, "/", 2)
	if len(parts) < 2 {
		errorResponse(w, "Not found", 404)
		return
	}
	wsID := parts[0]
	action := parts[1]

	if !requireWorkspaceAccess(w, r, wsID, userID) {
		return
	}
	// Reading is open to members; changing a feature switch changes what the
	// whole workspace accepts, so it needs an admin.
	if r.Method != http.MethodGet && !requireWorkspaceRoleAtLeast(w, r, wsID, userID, "admin") {
		return
	}

	switch action {
	case "settings":
		if r.Method != http.MethodPatch {
			errorResponse(w, "Method not allowed", 405)
			return
		}
		var req struct {
			WebhooksEnabled *bool `json:"webhooksEnabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON", 400)
			return
		}
		if req.WebhooksEnabled == nil {
			errorResponse(w, "No fields to update", 400)
			return
		}
		dbCtx, cancel := db.WithTimeout(ctx)
		defer cancel()
		tag, err := db.Pool.Exec(dbCtx,
			`UPDATE workspaces SET webhooks_enabled = $1, updated_at = NOW()
			 WHERE id::text = $2 AND deleted_at IS NULL`, *req.WebhooksEnabled, wsID)
		if err != nil {
			logger.Error("workspace settings update", zap.String("workspace", wsID), zap.Error(err))
			errorResponse(w, "Failed to update settings", 500)
			return
		}
		if tag.RowsAffected() == 0 {
			errorResponse(w, "Workspace not found", 404)
			return
		}
		jsonResponse(w, map[string]any{"success": true, "webhooksEnabled": *req.WebhooksEnabled}, 200)

	case "invite":
		if r.Method != http.MethodGet {
			errorResponse(w, "Method not allowed", 405)
			return
		}
		dbCtx, cancel := db.WithTimeout(ctx)
		defer cancel()
		var inviteCode *string
		var webhooksEnabled bool
		// A query failure is an error. A 200 with webhooksEnabled false would show
		// webhooks as off on a workspace where they are on.
		if err := db.Pool.QueryRow(dbCtx,
			`SELECT invite_code, COALESCE(webhooks_enabled, TRUE)
			 FROM workspaces WHERE id::text = $1 AND deleted_at IS NULL`, wsID).
			Scan(&inviteCode, &webhooksEnabled); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				errorResponse(w, "Workspace not found", 404)
				return
			}
			logger.Error("workspace settings read", zap.String("workspace", wsID), zap.Error(err))
			errorResponse(w, "Failed to load settings", 500)
			return
		}
		jsonResponse(w, map[string]any{
			"inviteCode":      inviteCode,
			"webhooksEnabled": webhooksEnabled,
		}, 200)

	default:
		// Fall through to workspaceUsageHandler logic (handled by the mux pattern)
		errorResponse(w, "Not found", 404)
	}
}

func checkWorkspaceSlugHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requireDB(w) {
		return
	}

	slug := r.URL.Query().Get("slug")
	if slug == "" {
		errorResponse(w, "slug parameter required", 400)
		return
	}

	// Validate format: lowercase alphanumeric + hyphens, 3-50 chars
	slugRegex := regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}[a-z0-9]$`)
	if !slugRegex.MatchString(slug) {
		jsonResponse(w, map[string]any{
			"available": false,
			"reason":    "Slug must be 3-50 characters, lowercase letters, numbers, and hyphens only",
		}, 200)
		return
	}

	ctx := r.Context()
	// deleted_at was not filtered, so a soft-deleted workspace reserved its slug
	// forever and the endpoint reported it as taken.
	var count int
	err := db.Pool.QueryRow(ctx,
		"SELECT COUNT(*) FROM workspaces WHERE slug = $1 AND deleted_at IS NULL", slug).Scan(&count)
	if err != nil {
		errorResponse(w, "Server error", 500)
		return
	}

	jsonResponse(w, map[string]any{"available": count == 0}, 200)
}
