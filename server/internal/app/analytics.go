package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
)

func uniqueSessionsCountSince(ctx context.Context, shortCode string, since time.Time) (int, error) {
	var uniq int
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	err := db.Pool.QueryRow(dbCtx,
		`SELECT COUNT(*)
		 FROM analytics_unique_sessions_daily
		 WHERE short_code = $1 AND day_date >= $2::date`,
		shortCode, since.UTC()).Scan(&uniq)
	return uniq, err
}

type DailyClick struct {
	Date   string `json:"date"`
	Clicks int    `json:"clicks"`
	Unique int    `json:"unique_visitors"`
}

// analyticsRouter dispatches /api/analytics/* to sub-handlers (all require auth).
func analyticsRouter(w http.ResponseWriter, r *http.Request) {
	sub := strings.TrimPrefix(r.URL.Path, "/api/analytics")
	sub = strings.TrimPrefix(sub, "/")

	// Split sub into route segment and remainder (e.g. "ml/abc123" -> "ml", "abc123")
	routeSeg, routeParam := sub, ""
	if i := strings.IndexByte(sub, '/'); i >= 0 {
		routeSeg = sub[:i]
		routeParam = sub[i+1:]
	}

	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	// The plan of the workspace the request is about (analyticsRequestPlan): the
	// one link's workspace for a per-link route or ?alias=, else the named
	// workspace (member only), else the caller's best plan. GetUserPlan alone let
	// a member of any paid workspace open advanced analytics for a free
	// ?workspace=, and ?workspace= alone did the same for one free link.
	// "cities" is a route, not a link code.
	linkCode := routeParam
	if routeSeg == "geographic" && routeParam == "cities" {
		linkCode = ""
	}
	plan, err := analyticsRequestPlan(ctx, r, userID, linkCode)
	if err != nil {
		logger.Error("resolve plan for analytics", zap.Error(err))
		errorResponse(w, "Failed to validate subscription plan", 500)
		return
	}
	advancedRoutes := map[string]struct{}{
		"export":      {},
		"ml":          {},
		"forecast":    {},
		"cohorts":     {},
		"funnels":     {},
		"retention":   {},
		"geographic":  {},
		"referrers":   {},
		"devices":     {},
		"dark-social": {},
		"performance": {},
		"funnel":      {},
		"alerts":      {},
		"conversion":  {},
	}
	// Per-link handlers clamp history by the request; pin it to the link's
	// workspace so ?workspace= cannot lend them another plan's history.
	if ws := analyticsLinkWorkspace(ctx, r, userID, linkCode); ws != "" {
		r = withAnalyticsWorkspace(r, ws)
	}
	if _, isAdvanced := advancedRoutes[routeSeg]; isAdvanced {
		if !saas.HasFeature(plan, saas.FeatureAdvancedAnalytics) {
			saas.WriteUpgradeRequired(w, saas.FeatureAdvancedAnalytics, "Advanced analytics are available on the Pro plan.")
			return
		}
	}

	// Routes that accept multiple methods
	switch routeSeg {
	case "alerts":
		analyticsAlertsHandler(w, r)
		return
	case "conversion":
		analyticsConversionHandler(w, r)
		return
	}

	// GET-only routes
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}

	switch routeSeg {
	case "summary", "":
		analyticsSummaryHandler(w, r)
	case "link":
		analyticsByCodeHandler(w, r, routeParam)
	case "recent-clicks":
		analyticsRecentClicksHandler(w, r)
	case "top-links":
		analyticsTopLinksHandler(w, r)
	case "export":
		analyticsExportHandler(w, r)
	case "ml":
		analyticsMLHandler(w, r, routeParam)
	case "forecast":
		analyticsForecastHandler(w, r, routeParam)
	case "cohorts":
		if routeParam == "" {
			analyticsCohortsAggregateHandler(w, r)
		} else {
			analyticsCohortsHandler(w, r, routeParam)
		}
	case "funnels":
		analyticsFunnelsAggregateHandler(w, r)
	case "retention":
		analyticsRetentionHandler(w, r)
	case "geographic":
		analyticsGeographicHandler(w, r, routeParam)
	case "referrers":
		analyticsReferrersHandler(w, r, routeParam)
	case "devices":
		analyticsDevicesHandler(w, r, routeParam)
	case "dark-social":
		analyticsDarkSocialHandler(w, r, routeParam)
	case "performance":
		analyticsPerformanceHandler(w, r, routeParam)
	case "funnel":
		analyticsFunnelHandler(w, r, routeParam)
	default:
		// Legacy: treat remaining path as a short code lookup
		analyticsByCodeHandler(w, r, sub)
	}
}

// resolveUserCodes returns all short codes owned by the authenticated user.
// If ?alias=X is specified, returns only that code after verifying ownership.
func resolveUserCodes(ctx context.Context, userID string, r *http.Request) ([]string, error) {
	alias := r.URL.Query().Get("alias")
	// Every key the plan gate and the history clamp read, so ?workspace_id= sets
	// the scope as well as the plan and the history.
	workspaceID := analyticsWorkspaceParam(r)
	if alias != "" {
		exists, allowed := userCanAccessLink(ctx, userID, alias)
		// 404 for both missing and not-yours, so link existence is never disclosed.
		if !exists || !allowed {
			return nil, fmt.Errorf("not_found")
		}
		return []string{alias}, nil
	}
	// No alias: return the caller's codes.
	//
	// When ?workspace= is supplied it must be validated, not merely appended as an
	// extra filter: these codes feed every analytics endpoint (and the Redis cache
	// key built from them), so an unchecked workspace id here would become a
	// cross-tenant read the moment the user_id predicate is ever relaxed.
	if workspaceID != "" {
		authorized, aErr := workspaceAuthorized(ctx, workspaceID, userID)
		if aErr != nil {
			return nil, aErr
		}
		if !authorized {
			return nil, fmt.Errorf("not_found")
		}
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	// Bounded, because the codes are loaded into memory and passed as an array
	// parameter to every downstream query.
	//
	// With a (membership-checked) workspace, the scope is every live link in that
	// workspace: any member can open any workspace link (userCanAccessLink), so
	// limiting analytics to links.user_id = me hid teammates' links from the
	// workspace totals. Without a workspace it stays "links I created".
	//
	// "Links I created" means the ones the caller can still access: personal
	// links, and links in workspaces they still belong to. A member who left or
	// was removed cannot read (or export) the click data of links they made there,
	// and an API key bound to one workspace gets only that workspace's links. Same
	// rule as userCanAccessLink and /api/user/export.
	query := `SELECT short_code FROM links l
		WHERE l.user_id = $1 AND l.deleted_at IS NULL
		  AND (l.workspace_id IS NULL OR l.workspace_id IN (
		        SELECT w.id FROM workspaces w
		        LEFT JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id = $1
		        WHERE w.deleted_at IS NULL AND (w.owner_id = $1 OR wm.user_id IS NOT NULL)))
		  AND ($2 = '' OR l.workspace_id IS NULL OR l.workspace_id::text = $2)`
	args := []any{userID, boundWorkspace(ctx)}
	if workspaceID != "" {
		query = `SELECT short_code FROM links WHERE workspace_id::text=$1 AND deleted_at IS NULL`
		args = []any{workspaceID}
	}
	query += fmt.Sprintf(` ORDER BY created_at DESC LIMIT %d`, maxWorkspaceShortCodes)
	rows, err := db.Pool.Query(dbCtx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	codes := []string{}
	for rows.Next() {
		var sc string
		// A scan error must not drop a link from the scope of every analytics
		// endpoint.
		if err := rows.Scan(&sc); err != nil {
			return nil, err
		}
		codes = append(codes, sc)
	}
	return codes, rows.Err()
}

func handleResolveError(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	switch err.Error() {
	case "not_found":
		errorResponse(w, "Link not found", 404)
	case "forbidden":
		errorResponse(w, "Unauthorized", 403)
	default:
		errorResponse(w, "Database error", 500)
	}
	return true
}

func parseDays(r *http.Request) (int, time.Time) {
	days := 30
	if d := r.URL.Query().Get("days"); d != "" {
		if v, e := strconv.Atoi(d); e == nil && v > 0 && v <= 365 {
			days = v
		}
	} else {
		switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("period"))) {
		case "today", "24h", "1d":
			days = 1
		case "7d":
			days = 7
		case "30d", "":
			days = 30
		case "90d":
			days = 90
		case "12m", "365d":
			days = 365
		}
	}
	return days, time.Now().UTC().AddDate(0, 0, -days)
}

// analyticsRecentClicksHandler returns recent click events.
func analyticsRecentClicksHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	codes, err := resolveUserCodes(ctx, userID, r)
	if handleResolveError(w, err) {
		return
	}
	limit := 20
	if l := r.URL.Query().Get("limit"); l != "" {
		if v, e := strconv.Atoi(l); e == nil && v > 0 && v <= 100 {
			limit = v
		}
	}

	// Honour ?period=/?days= (clamped to the plan's history) and exclude bots.
	hw := analyticsWindowFromRequest(ctx, r, userID)
	rows, err := db.Pool.Query(ctx,
		`SELECT ae.short_code, COALESCE(ae.country,''), COALESCE(ae.city,''),
		 COALESCE(ae.device,''), COALESCE(ae.device_name,''), COALESCE(ae.browser,''), COALESCE(ae.os,''),
		 COALESCE(ae.referer,''), ae.created_at, COALESCE(l.alias, ae.short_code)
		 FROM analytics_events ae
		 LEFT JOIN links l ON l.short_code = ae.short_code
		 WHERE ae.short_code = ANY($1) AND ae.created_at >= $2 AND NOT COALESCE(ae.is_bot, false)
		 ORDER BY ae.created_at DESC LIMIT $3`, codes, hw.Since, limit)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()

	clicks := []map[string]any{}
	for rows.Next() {
		var sc, country, city, device, deviceName, browser, osType, ref, slug string
		var ts time.Time
		if rows.Scan(&sc, &country, &city, &device, &deviceName, &browser, &osType, &ref, &ts, &slug) == nil {
			clicks = append(clicks, map[string]any{
				"time": ts.UTC().Format(time.RFC3339), "url": sc, "alias": slug,
				"country": country, "city": city, "device": device, "device_name": deviceName,
				"browser": browser, "os": osType, "referer": ref,
			})
		}
	}
	resp := map[string]any{"clicks": clicks, "total": len(clicks)}
	for k, v := range hw.meta() {
		resp[k] = v
	}
	jsonResponse(w, resp, 200)
}

// analyticsByCodeHandler handles the legacy /api/analytics/{shortCode} path.
func analyticsByCodeHandler(w http.ResponseWriter, r *http.Request, sc string) {
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	exists, allowed := userCanAccessLink(ctx, userID, sc)
	// 404 for both missing and not-yours, so link existence is never disclosed.
	if !exists || !allowed {
		errorResponse(w, "Link not found", 404)
		return
	}

	// Redirect to summary with alias param: clone request to avoid mutation
	r2 := r.Clone(r.Context())
	q := r2.URL.Query()
	q.Set("alias", sc)
	r2.URL.RawQuery = q.Encode()
	analyticsSummaryHandler(w, r2)
}

// requireWorkspaceMember was removed. It was unused, and it queried
// workspace_members alone, so it did not recognise the workspace owner, the same
// defect that affected listLinksHandler and getLinkDetailHandler. Use
// workspaceAuthorized, effectiveWorkspaceRole, requireWorkspaceAccess or
// requireWorkspaceRoleAtLeast instead; they all share one definition of access.

// userCanAccessLink reports whether a user may view a link's data. A user has
// access when they personally own the link (links.user_id) or they belong to
// the link's workspace, either as the workspace owner (workspaces.owner_id) or
// as a member (workspace_members). This is the correct authorization model:
// links created in a workspace context can have a NULL user_id, so a user_id-only
// check would both leak nothing to outsiders and wrongly lock out the real owner.
//
// Returns (exists, allowed): exists=false -> link not found (404); exists=true &&
// allowed=false -> forbidden (403).
func userCanAccessLink(ctx context.Context, userID, shortCode string) (exists, allowed bool) {
	if db.Pool == nil || strings.TrimSpace(userID) == "" || strings.TrimSpace(shortCode) == "" {
		return false, false
	}
	var linkUser, linkWs string
	err := db.Pool.QueryRow(ctx,
		`SELECT COALESCE(user_id::text, ''), COALESCE(workspace_id::text, '')
		 FROM links WHERE short_code=$1 AND deleted_at IS NULL`, shortCode).Scan(&linkUser, &linkWs)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false
	}
	if err != nil {
		return false, false
	}
	// An API key bound to one workspace must not read links of the creator's
	// other workspaces (see credentialAllowsWorkspace).
	if linkWs != "" && !credentialAllowsWorkspace(ctx, linkWs) {
		return true, false
	}
	// The creator shortcut covers personal links only. For a workspace link,
	// membership decides: a member who left or was removed kept reading the
	// analytics of every link they had created there. linksWritableByUser
	// (links_bulk.go) already applies this rule.
	if linkUser != "" && linkUser == userID && linkWs == "" {
		return true, true
	}
	if linkWs != "" {
		var n int
		// The member branch requires a live workspace, like the owner branch, so a
		// member row of a deleted workspace does not keep its link analytics
		// readable.
		_ = db.Pool.QueryRow(ctx,
			`SELECT COUNT(*) FROM (
				SELECT 1 FROM workspaces WHERE id=$1 AND owner_id::text=$2 AND deleted_at IS NULL
				UNION ALL
				SELECT 1 FROM workspace_members wm
				  JOIN workspaces w ON w.id = wm.workspace_id AND w.deleted_at IS NULL
				 WHERE wm.workspace_id=$1 AND wm.user_id::text=$2
			 ) t`, linkWs, userID).Scan(&n)
		if n > 0 {
			return true, true
		}
	}
	return true, false
}

// verifyOwnership checks auth and access for a single short code.
// Returns the userID or writes an error and returns "".
func verifyOwnership(w http.ResponseWriter, r *http.Request, shortCode string) string {
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return ""
	}
	exists, allowed := userCanAccessLink(ctx, userID, shortCode)
	// Return 404 for both "doesn't exist" and "not yours" so we never disclose
	// that a link exists to someone who can't access it (prevents code enumeration).
	if !exists || !allowed {
		errorResponse(w, "Link not found", 404)
		return ""
	}
	return userID
}
