package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"
)

// validPixelTypes mirrors the pixel_type CHECK constraint in migration 012.
// Shared by create and update so the two paths cannot drift apart.
var validPixelTypes = map[string]bool{
	"meta": true, "google_ads": true, "tiktok": true, "linkedin": true, "custom": true,
}

// pixelEventsHandler returns real per-pixel activity for a workspace over a
// period. GET /api/pixels/events?workspace=<id>&period=<7d|30d|90d|all>
//
// "Observed events" are computed from data TRIMS records:
//   - page-view pixels (empty or PageView event) report real clicks + unique
//     visitors for the links they cover;
//   - every other pixel reports the real count/unique/revenue of the conversion
//     event whose name it carries, drawn from all three conversion pipelines:
//     conversion_events (/api/analytics/conversion) plus sale_events and
//     lead_events (/api/track/*). Reading only the first made this page
//     contradict the Conversions page, which reports the others.
//
// ViewContent is not treated as a page view. It is a real Meta standard event,
// and folding it in here made such a pixel report the whole click stream
// instead of its own conversions.
//
// Scoping: when a pixel is attached to specific links via link_pixels, its
// numbers cover only those links; a pixel with no attachments covers the whole
// workspace. Soft-deleted links stay in scope on purpose: excluding them
// rewrote history every time a link was removed.
//
// No fabricated data and no silent zeros: every query failure is a 500 rather
// than an empty-looking success, because "0 fires" is indistinguishable from an
// idle workspace in the UI.
//
// Note: this reports events TRIMS observes for each pixel; it does not transmit
// them to the ad platform (that needs per-platform CAPI).
func pixelEventsHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	workspaceID := r.URL.Query().Get("workspace")
	if workspaceID == "" {
		errorResponse(w, "workspace parameter required", 400)
		return
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}

	days := pixelPeriodDays(r.URL.Query().Get("period"))
	since := time.Now().AddDate(0, 0, -days)

	pixelList, ok := loadPixelList(w, ctx, workspaceID)
	if !ok {
		return
	}

	attach, ok := loadPixelAttachments(w, ctx, workspaceID)
	if !ok {
		return
	}

	scopes := &pixelScopes{workspaceID: workspaceID, since: since, cache: map[string]*pixelScopeTotals{}}

	events := []map[string]any{}

	// Totals must be de-duplicated across pixels.
	//
	// Per row, "fires" is per pixel and repetition is correct: three pixels
	// tracking Purchase really would each fire on the same purchase. A running sum
	// of those rows would count the same conversion once per pixel, and an
	// ordinary setup (Meta + Google Ads + TikTok all tracking Purchase) would turn
	// one $10 sale into "Total fires 3 / Tracked revenue $30".
	//
	// Revenue in particular cannot be summed that way: it is one payment no matter
	// how many ad platforms are told about it. So totals are computed from the
	// distinct underlying activity each pixel points at.
	countedEvents := map[string]bool{} // conversion event keys already totalled
	pageViewCounted := false
	// Union of every link any pixel covers. nil means at least one pixel is
	// workspace-wide, so the totals scope is the whole workspace.
	var unionLinks []string
	unionSeen := map[string]bool{}
	unionAll := false

	for _, p := range pixelList {
		links := attach[p.id]
		if links == nil {
			unionAll = true
		} else {
			for _, l := range links {
				if !unionSeen[l] {
					unionSeen[l] = true
					unionLinks = append(unionLinks, l)
				}
			}
		}

		st, err := scopes.totals(ctx, links)
		if err != nil {
			logger.Error("pixel activity: scope", zap.String("pixel", p.id), zap.Error(err))
			errorResponse(w, "Query failed", 500)
			return
		}

		var fires, uniq int64
		var revenue float64
		// conversion_rate is only meaningful for a conversion pixel: for a
		// page-view pixel fires is the click count, so the ratio was always
		// exactly 100%. Null renders as ": " instead of a fake statistic.
		var convRate *float64
		pageView := isPageViewEvent(p.event)

		if pageView {
			fires, uniq, revenue = st.clicks, st.uniqueClicks, 0
			pageViewCounted = true
		} else if key := strings.ToLower(strings.TrimSpace(p.event)); key != "" {
			if a, ok := st.byEvent[key]; ok {
				fires, uniq, revenue = a.fires, a.unique, a.revenue
				countedEvents[key] = true
			}
			if st.clicks > 0 {
				rate := float64(fires) / float64(st.clicks) * 100
				convRate = &rate
			}
		}

		basis := "sessions"
		if pageView {
			basis = "visitors"
		}
		events = append(events, map[string]any{
			"pixel_id":        p.id,
			"event_name":      p.event,
			"pixel_name":      p.name,
			"pixel_type":      p.ptype,
			"fires":           fires,
			"unique":          uniq,
			"unique_basis":    basis,
			"revenue":         revenue,
			"conversion_rate": convRate,
			"is_page_view":    pageView,
			"scope":           map[string]any{"workspace_wide": links == nil, "link_count": len(links)},
		})
	}

	// The totals count each conversion event once, over every link a pixel covers.
	totalsScope := &pixelScopeTotals{byEvent: map[string]pixelEventAgg{}}
	if len(pixelList) > 0 {
		scope := unionLinks
		if unionAll {
			scope = nil
		}
		st, err := scopes.totals(ctx, scope)
		if err != nil {
			logger.Error("pixel activity: totals scope", zap.Error(err))
			errorResponse(w, "Query failed", 500)
			return
		}
		totalsScope = st
	}

	var totalFires int64
	var totalRevenue float64
	if pageViewCounted {
		// Page-view pixels all observe the same click stream: count it once.
		totalFires += totalsScope.clicks
	}
	for key := range countedEvents {
		a := totalsScope.byEvent[key]
		totalFires += a.fires
		totalRevenue += a.revenue
	}

	// The "Clicks" stat is workspace-wide regardless of how pixels are scoped.
	wsScope, err := scopes.totals(ctx, nil)
	if err != nil {
		logger.Error("pixel activity: workspace clicks", zap.Error(err))
		errorResponse(w, "Query failed", 500)
		return
	}

	jsonResponse(w, map[string]any{
		"events":       events,
		"totalFires":   totalFires,
		"totalRevenue": totalRevenue,
		"clicks":       wsScope.clicks,
		"periodDays":   days,
		// The table sums to more than totalFires whenever several pixels track the
		// same event. Say so in the payload so the UI can explain it rather than
		// looking broken.
		"totalsDeduplicated": true,
	}, 200)
}

// pixelPeriodDays turns the period parameter into a lookback in days.
func pixelPeriodDays(period string) int {
	switch strings.ToLower(strings.TrimSpace(period)) {
	case "7d":
		return 7
	case "90d":
		return 90
	case "all":
		return 3650
	case "24h", "1d":
		return 1
	}
	return 30
}

// pixelEventAgg is the count, distinct actors and revenue of one conversion
// event.
type pixelEventAgg struct {
	fires   int64
	unique  int64
	revenue float64
}

// pixelScopeTotals is the activity over one set of links.
type pixelScopeTotals struct {
	clicks       int64
	uniqueClicks int64
	byEvent      map[string]pixelEventAgg
}

// pixelRow is an active pixel.
type pixelRow struct {
	id, name, ptype, event string
}

// loadPixelScope aggregates real activity over a link scope. linkIDs == nil means
// "every link in the workspace". The link set is resolved inside SQL rather
// than fetched into a Go slice and passed back as any($1), which would
// materialise one row per link on every request, unbounded.
//
// Unique counts use session_id (falling back to ip) on the click side and the
// session/customer on the conversion side, so both sides of the response mean
// "distinct actor" rather than mixing IPs with sessions.
func loadPixelScope(ctx context.Context, workspaceID string, since time.Time, linkIDs []string) (*pixelScopeTotals, error) {
	st := &pixelScopeTotals{byEvent: map[string]pixelEventAgg{}}
	args := []any{workspaceID, since}
	linkCond, saleCond, leadCond := "", "", ""
	if linkIDs != nil {
		if len(linkIDs) == 0 {
			return st, nil
		}
		args = append(args, linkIDs)
		linkCond = ` AND l.id = ANY($3::uuid[])`
		saleCond = ` AND se.link_id = ANY($3::uuid[])`
		leadCond = ` AND le.link_id = ANY($3::uuid[])`
	}

	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*), COUNT(DISTINCT COALESCE(NULLIF(ae.session_id,''), NULLIF(ae.ip,'')))
		   FROM analytics_events ae
		   JOIN links l ON l.short_code = ae.short_code
		  WHERE l.workspace_id = $1 AND ae.created_at >= $2`+linkCond,
		args...).Scan(&st.clicks, &st.uniqueClicks); err != nil {
		return nil, fmt.Errorf("pixel clicks: %w", err)
	}

	rows, err := db.Pool.Query(ctx,
		`SELECT lower(ev), COUNT(*), COUNT(DISTINCT actor), COALESCE(SUM(val),0) FROM (
		   SELECT ce.event_name AS ev, ce.session_id AS actor,
		          ce.event_value::double precision AS val
		     FROM conversion_events ce
		     JOIN links l ON l.short_code = ce.short_code
		    WHERE l.workspace_id = $1 AND ce.occurred_at >= $2`+linkCond+`
		   UNION ALL
		   SELECT se.event_name, se.customer_id::text,
		          (se.amount / 100.0)::double precision
		     FROM sale_events se
		    WHERE se.workspace_id = $1 AND se.created_at >= $2`+saleCond+`
		   UNION ALL
		   SELECT le.event_name, le.customer_id::text, 0::double precision
		     FROM lead_events le
		    WHERE le.workspace_id = $1 AND le.created_at >= $2`+leadCond+`
		 ) x GROUP BY lower(ev)`, args...)
	if err != nil {
		return nil, fmt.Errorf("pixel conversions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var a pixelEventAgg
		if err := rows.Scan(&name, &a.fires, &a.unique, &a.revenue); err != nil {
			return nil, fmt.Errorf("pixel conversions scan: %w", err)
		}
		st.byEvent[name] = a
	}
	// A truncated result set is an error, not a success that under-reports.
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pixel conversions iterate: %w", err)
	}
	return st, nil
}

// pixelScopes reads the activity of link scopes for one workspace and period.
// Scope aggregates are memoised: pixels sharing a link set share one query,
// and the common "no attachments" case is a single workspace-wide query.
type pixelScopes struct {
	workspaceID string
	since       time.Time
	cache       map[string]*pixelScopeTotals // by sorted link ids, "*" for the workspace
}

// totals returns the activity over linkIDs. nil means the whole workspace.
func (s *pixelScopes) totals(ctx context.Context, linkIDs []string) (*pixelScopeTotals, error) {
	key := "*"
	if linkIDs != nil {
		sorted := append([]string(nil), linkIDs...)
		sort.Strings(sorted)
		key = strings.Join(sorted, ",")
	}
	if st, ok := s.cache[key]; ok {
		return st, nil
	}
	st, err := loadPixelScope(ctx, s.workspaceID, s.since, linkIDs)
	if err != nil {
		return nil, err
	}
	s.cache[key] = st
	return st, nil
}

// isPageViewEvent reports whether a pixel event is a page view. ViewContent is
// not one: it is a real conversion event.
func isPageViewEvent(ev string) bool {
	e := strings.ToLower(strings.TrimSpace(ev))
	return e == "" || e == "pageview" || e == "page_view"
}

// loadPixelList reads the active pixels of the workspace, by name. It answers
// the request itself when the read fails.
func loadPixelList(w http.ResponseWriter, ctx context.Context, workspaceID string) (pixelList []pixelRow, ok bool) {
	pixelRows, err := db.Pool.Query(ctx,
		`SELECT id::text, COALESCE(name,''), pixel_type, COALESCE(event_name,'') FROM pixels
		 WHERE workspace_id = $1 AND deleted_at IS NULL ORDER BY name ASC, id ASC`, workspaceID)
	if err != nil {
		logger.Error("pixel activity: list pixels", zap.Error(err))
		errorResponse(w, "Query failed", 500)
		return
	}
	pixelList = []pixelRow{}
	for pixelRows.Next() {
		var p pixelRow
		if err := pixelRows.Scan(&p.id, &p.name, &p.ptype, &p.event); err != nil {
			pixelRows.Close()
			logger.Error("pixel activity: scan pixel", zap.Error(err))
			errorResponse(w, "Query failed", 500)
			return
		}
		pixelList = append(pixelList, p)
	}
	if err := pixelRows.Err(); err != nil {
		pixelRows.Close()
		logger.Error("pixel activity: iterate pixels", zap.Error(err))
		errorResponse(w, "Query failed", 500)
		return
	}
	pixelRows.Close()
	return pixelList, true
}

// loadPixelAttachments reads which links each pixel is attached to through
// link_pixels, so each pixel reports the traffic of its own links rather than
// the whole workspace. It answers the request itself when the read fails.
func loadPixelAttachments(w http.ResponseWriter, ctx context.Context, workspaceID string) (attach map[string][]string, ok bool) {
	attach = map[string][]string{}
	lpRows, err := db.Pool.Query(ctx,
		`SELECT lp.pixel_id::text, lp.link_id::text
		   FROM link_pixels lp
		   JOIN pixels p ON p.id = lp.pixel_id
		  WHERE p.workspace_id = $1 AND p.deleted_at IS NULL`, workspaceID)
	if err != nil {
		logger.Error("pixel activity: link attachments", zap.Error(err))
		errorResponse(w, "Query failed", 500)
		return
	}
	for lpRows.Next() {
		var pid, lid string
		if err := lpRows.Scan(&pid, &lid); err != nil {
			lpRows.Close()
			logger.Error("pixel activity: scan attachment", zap.Error(err))
			errorResponse(w, "Query failed", 500)
			return
		}
		attach[pid] = append(attach[pid], lid)
	}
	if err := lpRows.Err(); err != nil {
		lpRows.Close()
		logger.Error("pixel activity: iterate attachments", zap.Error(err))
		errorResponse(w, "Query failed", 500)
		return
	}
	lpRows.Close()
	return attach, true
}

func pixelsHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	workspaceID := r.URL.Query().Get("workspace")
	if workspaceID == "" {
		errorResponse(w, "workspace parameter required", 400)
		return
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}

	switch r.Method {
	case http.MethodGet:
		// name and event_name are nullable TEXT, so they are COALESCEd as the
		// activity endpoint does, and a scan failure is treated as the error it is. A
		// row with a NULL name must not vanish from this list while the activity
		// report still shows it.
		query := `SELECT id::text, COALESCE(name,''), pixel_type, pixel_id, COALESCE(event_name,''),
			created_at, updated_at,
			(SELECT COUNT(*) FROM link_pixels lp WHERE lp.pixel_id = pixels.id)
			FROM pixels WHERE workspace_id = $1 AND deleted_at IS NULL
			ORDER BY name ASC, id ASC`
		rows, err := db.Pool.Query(ctx, query, workspaceID)
		if err != nil {
			logger.Error("list pixels", zap.Error(err))
			errorResponse(w, "Database error", 500)
			return
		}
		defer rows.Close()

		pixels := []map[string]any{}
		for rows.Next() {
			var id, name, pixelType, pixelID, eventName string
			var createdAt, updatedAt time.Time
			var linkCount int64
			if err := rows.Scan(&id, &name, &pixelType, &pixelID, &eventName, &createdAt, &updatedAt, &linkCount); err != nil {
				logger.Error("scan pixel row", zap.Error(err))
				errorResponse(w, "Database error", 500)
				return
			}
			pixels = append(pixels, map[string]any{
				"id":         id,
				"name":       name,
				"pixel_type": pixelType,
				"pixel_id":   pixelID,
				"event_name": eventName,
				"created_at": createdAt,
				"updated_at": updatedAt,
				"link_count": linkCount,
			})
		}
		if err := rows.Err(); err != nil {
			logger.Error("iterate pixels", zap.Error(err))
			errorResponse(w, "Database error", 500)
			return
		}
		jsonResponse(w, map[string]any{"pixels": pixels}, 200)

	case http.MethodPost:
		var req struct {
			WorkspaceID string `json:"workspace_id"`
			Name        string `json:"name"`
			PixelType   string `json:"pixel_type"`
			PixelID     string `json:"pixel_id"`
			EventName   string `json:"event_name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}

		// The body carries workspace_id but only the query parameter was ever
		// authorized and used, so a mismatched body created the pixel
		// somewhere the caller did not name. Reject the ambiguity instead.
		if bodyWS := strings.TrimSpace(req.WorkspaceID); bodyWS != "" && bodyWS != workspaceID {
			errorResponse(w, "workspace_id in body does not match the workspace query parameter", 400)
			return
		}

		req.Name = strings.TrimSpace(req.Name)
		req.PixelType = strings.TrimSpace(req.PixelType)
		req.PixelID = strings.TrimSpace(req.PixelID)
		// event_name is trimmed like every other field, so " Purchase " is not stored
		// or rendered with its padding. The activity report trims before matching
		// too.
		req.EventName = strings.TrimSpace(req.EventName)

		if req.PixelType == "" {
			errorResponse(w, "pixel_type is required", 400)
			return
		}
		if req.PixelID == "" {
			errorResponse(w, "pixel_id is required", 400)
			return
		}
		// These are unbounded TEXT columns and nothing capped them, so a client
		// could store megabytes per pixel.
		if len(req.PixelID) > 255 {
			errorResponse(w, "pixel_id too long (max 255)", 400)
			return
		}
		if len(req.Name) > 200 {
			errorResponse(w, "name too long (max 200)", 400)
			return
		}
		if len(req.EventName) > 100 {
			errorResponse(w, "event_name too long (max 100)", 400)
			return
		}

		if !validPixelTypes[req.PixelType] {
			errorResponse(w, "Invalid pixel_type", 400)
			return
		}

		var pixelID string
		err := db.Pool.QueryRow(ctx,
			`INSERT INTO pixels (workspace_id, name, pixel_type, pixel_id, event_name, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, NOW(), NOW())
			 RETURNING id::text`,
			workspaceID, req.Name, req.PixelType, req.PixelID, req.EventName).Scan(&pixelID)
		if err != nil {
			// The same platform + pixel id + event cannot be added twice; duplicates
			// render as indistinguishable rows.
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				errorResponse(w, "A pixel with this platform, pixel ID and event already exists in this workspace", 409)
				return
			}
			logger.Error("create pixel", zap.Error(err))
			errorResponse(w, "Failed to create pixel", 500)
			return
		}

		jsonResponse(w, map[string]any{
			"pixel": map[string]any{
				"id":         pixelID,
				"name":       req.Name,
				"pixel_type": req.PixelType,
				"pixel_id":   req.PixelID,
				"event_name": req.EventName,
			},
		}, 201)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

func pixelPatchHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPatch {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requireDB(w) {
		return
	}

	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	// Extract pixel ID from URL: /api/pixels/:id
	pixelID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/pixels/"), "/")
	if pixelID == "" || strings.Contains(pixelID, "/") {
		errorResponse(w, "Not found", 404)
		return
	}

	var req struct {
		Name      *string `json:"name"`
		PixelID   *string `json:"pixel_id"`
		EventName *string `json:"event_name"`
		// pixel_type is patchable, so picking the wrong platform does not mean
		// deleting the pixel and recreating it (losing its link attachments).
		PixelType *string `json:"pixel_type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	// Build dynamic update query
	updates := []string{}
	args := []any{}
	argIdx := 1

	// PATCH applied no validation at all, so it could undo what POST enforces:
	// blanking pixel_id stopped the pixel identifying anything, and the
	// unbounded fields had no cap on this path either.
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if len(name) > 200 {
			errorResponse(w, "name too long (max 200)", 400)
			return
		}
		updates = append(updates, fmt.Sprintf("name = $%d", argIdx))
		args = append(args, name)
		argIdx++
	}
	if req.PixelID != nil {
		pid := strings.TrimSpace(*req.PixelID)
		if pid == "" {
			errorResponse(w, "pixel_id cannot be empty", 400)
			return
		}
		if len(pid) > 255 {
			errorResponse(w, "pixel_id too long (max 255)", 400)
			return
		}
		updates = append(updates, fmt.Sprintf("pixel_id = $%d", argIdx))
		args = append(args, pid)
		argIdx++
	}
	if req.EventName != nil {
		evt := strings.TrimSpace(*req.EventName)
		if len(evt) > 100 {
			errorResponse(w, "event_name too long (max 100)", 400)
			return
		}
		updates = append(updates, fmt.Sprintf("event_name = $%d", argIdx))
		args = append(args, evt)
		argIdx++
	}
	if req.PixelType != nil {
		pt := strings.TrimSpace(*req.PixelType)
		if !validPixelTypes[pt] {
			errorResponse(w, "Invalid pixel_type", 400)
			return
		}
		updates = append(updates, fmt.Sprintf("pixel_type = $%d", argIdx))
		args = append(args, pt)
		argIdx++
	}

	if len(updates) == 0 {
		errorResponse(w, "No fields to update", 400)
		return
	}

	updates = append(updates, "updated_at = NOW()")

	// Role-enforcing authorization. The previous inline subquery was
	// membership-only, so a viewer could repoint a Meta/Google pixel id: a
	// tracking-data exfiltration primitive, not just an integrity issue.
	if !requireResourceAccess(w, r, "pixels", pixelID, userID) {
		return
	}

	args = append(args, pixelID)
	query := fmt.Sprintf(`UPDATE pixels SET %s
		WHERE id::text = $%d AND deleted_at IS NULL
		RETURNING id`, strings.Join(updates, ", "), argIdx)
	var updatedID string
	err := db.Pool.QueryRow(ctx, query, args...).Scan(&updatedID)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Pixel not found", 404)
		return
	}
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			errorResponse(w, "Another pixel in this workspace already uses this platform, pixel ID and event", 409)
			return
		}
		logger.Error("update pixel", zap.Error(err))
		errorResponse(w, "Failed to update pixel", 500)
		return
	}

	jsonResponse(w, map[string]any{"success": true}, 200)
}

func pixelDeleteHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requireDB(w) {
		return
	}

	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	// Extract pixel ID from URL: /api/pixels/:id
	pixelID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/pixels/"), "/")
	if pixelID == "" || strings.Contains(pixelID, "/") {
		errorResponse(w, "Not found", 404)
		return
	}

	// Role-enforcing authorization (see pixelPatchHandler).
	if !requireResourceAccess(w, r, "pixels", pixelID, userID) {
		return
	}

	var deletedID string
	err := db.Pool.QueryRow(ctx,
		`UPDATE pixels SET deleted_at = NOW(), updated_at = NOW()
		 WHERE id::text = $1 AND deleted_at IS NULL
		 RETURNING id`, pixelID).Scan(&deletedID)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Pixel not found", 404)
		return
	}
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}

	jsonResponse(w, map[string]any{"success": true}, 200)
}
