package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/analytics"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
)

// citiesBreakdownSQL counts human clicks per city on a workspace's live links
// ($1) since $2, and inside the country in $3 when byCountry is set. Bots are
// left out, as in the country list it drills into, so a country's cities add up
// to the country.
func citiesBreakdownSQL(byCountry bool) string {
	countryFilter := ""
	if byCountry {
		countryFilter = " AND LOWER(COALESCE(ae.country, '')) = LOWER($3)"
	}
	return `SELECT ` + unknownableSQL("ae.country") + `, ` + unknownableSQL("ae.city") + `, COUNT(DISTINCT ae.id), COUNT(DISTINCT ae.ip)
		 FROM analytics_events ae
		 JOIN links l ON l.short_code = ae.short_code
		 WHERE l.workspace_id = $1
		   AND l.deleted_at IS NULL
		   AND ae.created_at >= $2
		   AND ae.is_bot = false` + countryFilter + `
		 GROUP BY 1, 2
		 ORDER BY COUNT(DISTINCT ae.id) DESC LIMIT 100`
}

func analyticsGeographicHandler(w http.ResponseWriter, r *http.Request, shortCode string) {
	if shortCode == "cities" {
		ctx := r.Context()
		userID, ok := ctx.Value(auth.UserIDKey).(string)
		if !ok || userID == "" {
			errorResponse(w, "Unauthorized", 401)
			return
		}
		workspaceID := r.URL.Query().Get("workspace")
		country := strings.TrimSpace(r.URL.Query().Get("country"))
		if workspaceID == "" {
			errorResponse(w, "workspace parameter required", 400)
			return
		}
		if !requireWorkspaceAccess(w, r, workspaceID, userID) {
			return
		}
		_, since := parseDays(r)

		// country is optional: without it the panel shows the top cities overall.
		args := []any{workspaceID, since}
		if country != "" {
			args = append(args, country)
		}
		rows, err := db.Pool.Query(ctx, citiesBreakdownSQL(country != ""), args...)
		if err != nil {
			logger.Warn("city breakdown query failed", zap.String("country", country), zap.Error(err))
			errorResponse(w, "Database error", 500)
			return
		}
		defer rows.Close()
		type geoEntry struct {
			Country string `json:"country"`
			City    string `json:"city"`
			Clicks  int    `json:"clicks"`
			Unique  int    `json:"unique_visitors"`
		}
		entries := []geoEntry{}
		for rows.Next() {
			var entry geoEntry
			if rows.Scan(&entry.Country, &entry.City, &entry.Clicks, &entry.Unique) == nil {
				entries = append(entries, entry)
			}
		}
		jsonResponse(w, map[string]any{"locations": entries}, 200)
		return
	}

	if verifyOwnership(w, r, shortCode) == "" {
		return
	}
	ctx := r.Context()
	_, since := parseDays(r)

	rows, err := db.Pool.Query(ctx,
		`SELECT COALESCE(country,'Unknown'), COALESCE(city,'Unknown'), COUNT(*)
		 FROM analytics_events
		 WHERE short_code = $1 AND created_at >= $2 AND country != ''
		 GROUP BY country, city
		 ORDER BY COUNT(*) DESC LIMIT 100`, shortCode, since)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()

	type geoEntry struct {
		Country string `json:"country"`
		City    string `json:"city"`
		Clicks  int    `json:"clicks"`
		Unique  int    `json:"unique_visitors"`
	}
	uniqueByGeo := map[string]int{}
	uniqRows, uniqErr := db.Pool.Query(ctx,
		`SELECT COALESCE(country,'Unknown'), COALESCE(city,'Unknown'), COUNT(*)
		 FROM analytics_unique_sessions_daily
		 WHERE short_code = $1 AND day_date >= $2::date AND COALESCE(country, '') != ''
		 GROUP BY country, city`, shortCode, since)
	if uniqErr == nil {
		defer uniqRows.Close()
		for uniqRows.Next() {
			var country, city string
			var count int
			if uniqRows.Scan(&country, &city, &count) == nil {
				uniqueByGeo[country+"|"+city] = count
			}
		}
	}
	var entries []geoEntry
	countrySet := map[string]struct{}{}
	for rows.Next() {
		var e geoEntry
		if rows.Scan(&e.Country, &e.City, &e.Clicks) == nil {
			e.Unique = uniqueByGeo[e.Country+"|"+e.City]
			entries = append(entries, e)
			countrySet[e.Country] = struct{}{}
		}
	}

	diversity := analytics.ClassifyGeoDiversity(len(countrySet))
	jsonResponse(w, map[string]any{
		"locations":       entries,
		"total_countries": len(countrySet),
		"diversity":       diversity,
	}, 200)
}

func analyticsReferrersHandler(w http.ResponseWriter, r *http.Request, shortCode string) {
	if verifyOwnership(w, r, shortCode) == "" {
		return
	}
	ctx := r.Context()
	_, since := parseDays(r)

	rows, err := db.Pool.Query(ctx,
		`SELECT `+referrerHostSQL("referer")+`, COUNT(*)
		 FROM analytics_events
		 WHERE short_code = $1 AND created_at >= $2
		 GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT 50`, shortCode, since)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()

	var total int
	uniqueByReferer := map[string]int{}
	uniqRows, uniqErr := db.Pool.Query(ctx,
		`SELECT `+referrerHostSQL("referer")+`, COUNT(*)
		 FROM analytics_unique_sessions_daily
		 WHERE short_code = $1 AND day_date >= $2::date
		 GROUP BY 1`, shortCode, since)
	if uniqErr == nil {
		defer uniqRows.Close()
		for uniqRows.Next() {
			var source string
			var count int
			if uniqRows.Scan(&source, &count) == nil {
				uniqueByReferer[source] = count
			}
		}
	}
	type refEntry struct {
		Source string `json:"source"`
		Clicks int    `json:"clicks"`
		Unique int    `json:"unique_visitors"`
	}
	var refs []refEntry
	for rows.Next() {
		var e refEntry
		if rows.Scan(&e.Source, &e.Clicks) == nil {
			e.Unique = uniqueByReferer[e.Source]
			total += e.Clicks
			refs = append(refs, e)
		}
	}

	// Add percentages
	type refOutput struct {
		Source string  `json:"source"`
		Clicks int     `json:"clicks"`
		Unique int     `json:"unique_visitors"`
		Pct    float64 `json:"percentage"`
	}
	out := make([]refOutput, len(refs))
	for i, ref := range refs {
		pct := 0.0
		if total > 0 {
			pct = round2(float64(ref.Clicks) * 100 / float64(total))
		}
		out[i] = refOutput{Source: ref.Source, Clicks: ref.Clicks, Unique: ref.Unique, Pct: pct}
	}

	jsonResponse(w, map[string]any{"referrers": out, "total": total}, 200)
}

func analyticsDevicesHandler(w http.ResponseWriter, r *http.Request, shortCode string) {
	if verifyOwnership(w, r, shortCode) == "" {
		return
	}
	ctx := r.Context()
	_, since := parseDays(r)

	type breakdownEntry struct {
		Name  string  `json:"name"`
		Count int     `json:"count"`
		Pct   float64 `json:"percentage"`
	}

	queryBreakdownSingle := func(query string) []breakdownEntry {
		rows, err := db.Pool.Query(ctx, query, shortCode, since)
		if err != nil {
			return nil
		}
		defer rows.Close()
		var entries []breakdownEntry
		var total int
		for rows.Next() {
			var e breakdownEntry
			if rows.Scan(&e.Name, &e.Count) == nil {
				total += e.Count
				entries = append(entries, e)
			}
		}
		for i := range entries {
			if total > 0 {
				entries[i].Pct = round2(float64(entries[i].Count) * 100 / float64(total))
			}
		}
		return entries
	}

	devices := queryBreakdownSingle(
		`SELECT COALESCE(device,'Unknown'), COUNT(*)
		 FROM analytics_events WHERE short_code=$1 AND created_at>=$2 AND is_bot = false
		 GROUP BY device ORDER BY COUNT(*) DESC`)

	browsers := queryBreakdownSingle(
		`SELECT COALESCE(browser,'Unknown'), COUNT(*)
		 FROM analytics_events WHERE short_code=$1 AND created_at>=$2 AND is_bot = false
		 GROUP BY browser ORDER BY COUNT(*) DESC`)

	oses := queryBreakdownSingle(
		`SELECT COALESCE(os,'Unknown'), COUNT(*)
		 FROM analytics_events WHERE short_code=$1 AND created_at>=$2 AND is_bot = false
		 GROUP BY os ORDER BY COUNT(*) DESC`)

	jsonResponse(w, map[string]any{
		"devices":  devices,
		"browsers": browsers,
		"os":       oses,
	}, 200)
}

func analyticsDarkSocialHandler(w http.ResponseWriter, r *http.Request, shortCode string) {
	if verifyOwnership(w, r, shortCode) == "" {
		return
	}
	ctx := r.Context()
	_, since := parseDays(r)

	// Both counts exclude bots, and they must agree on that.
	//
	// The denominator counted every click while the flag is only ever set for
	// plausible human sharing, so the reported share was diluted by whatever
	// proportion of traffic happened to be automated. Dark social describes how people pass a link around; bots do not pass
	// links around, so they belong in neither half of the fraction.
	var total, darkTotal int
	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*),
			        COUNT(*) FILTER (WHERE COALESCE(dark_social,false))
			 FROM analytics_events
			 WHERE short_code=$1 AND created_at>=$2 AND NOT COALESCE(is_bot,false)`,
		shortCode, since).Scan(&total, &darkTotal); err != nil {
		logger.Warn("dark social totals query failed", zap.Error(err))
	}

	// Break down by dark social source (classify from UA, limited to prevent memory issues)
	rows, err := db.Pool.Query(ctx,
		`SELECT user_agent FROM analytics_events
			WHERE short_code=$1 AND created_at>=$2 AND COALESCE(dark_social,false)
			  AND NOT COALESCE(is_bot,false)
			ORDER BY created_at DESC LIMIT 10000`, shortCode, since)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()

	var uas []string
	for rows.Next() {
		var ua string
		if rows.Scan(&ua) == nil {
			uas = append(uas, ua)
		}
	}
	breakdown := analytics.ClassifyDarkSocialSources(uas)

	darkPct := 0.0
	if total > 0 {
		darkPct = round2(float64(darkTotal) * 100 / float64(total))
	}

	jsonResponse(w, map[string]any{
		"total_clicks":       total,
		"dark_social_clicks": darkTotal,
		"dark_social_pct":    darkPct,
		"sources":            breakdown.Breakdown,
	}, 200)
}

func analyticsPerformanceHandler(w http.ResponseWriter, r *http.Request, shortCode string) {
	if verifyOwnership(w, r, shortCode) == "" {
		return
	}
	ctx := r.Context()

	// This endpoint ignored the period entirely and reported all-time figures while
	// every card beside it honoured the selector, so one page could show a 30-day
	// click total next to an all-time bot rate and invite a comparison between
	// them. Clicks, bot share and average score now share the requested window.
	_, since := parseDays(r)

	var totalClicks, humanClicks int64
	var avgScore, botPct float64

	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*),
			        COUNT(*) FILTER (WHERE NOT COALESCE(is_bot,false)),
			        COALESCE(AVG(click_score),0)
			 FROM analytics_events WHERE short_code=$1 AND created_at>=$2`,
		shortCode, since).Scan(&totalClicks, &humanClicks, &avgScore); err != nil {
		logger.Warn("performance totals query failed", zap.Error(err))
	}
	if totalClicks > 0 {
		botPct = round2(float64(totalClicks-humanClicks) * 100 / float64(totalClicks))
	}

	// Unique sessions, over the same window as everything above.
	var uniqueSessions int
	if v, err := uniqueSessionsCountSince(ctx, shortCode, since); err != nil {
		logger.Warn("performance uniqueSessions query failed", zap.Error(err))
	} else {
		uniqueSessions = v
	}

	// Percentile ranking against the other links in the link's own workspace,
	// computed arithmetically from two indexed counts. A PERCENT_RANK() window
	// would scan every link on the platform on every request, and ranking against
	// other tenants' links is both a weak cross-tenant signal and not what the
	// user wants.
	//
	// peer_count travels with the percentile because the percentile alone is not
	// interpretable. In a workspace with two links that have traffic the busier
	// one is the "100th percentile": technically true, and meaningless. The caller
	// needs the population size to say "1st of 2" rather than imply a ranking
	// against a large field.
	percentile := 0.0
	peerCount := 0
	if err := db.Pool.QueryRow(ctx,
		`WITH target AS (
				SELECT click_count, workspace_id FROM links
				WHERE short_code = $1 AND deleted_at IS NULL
			)
			SELECT CASE WHEN peers.total <= 1 THEN 0
						ELSE (peers.below::float / (peers.total - 1)) * 100 END,
				peers.total
			FROM target,
				LATERAL (
					SELECT COUNT(*) AS total,
						COUNT(*) FILTER (WHERE l.click_count < target.click_count) AS below
					FROM links l
					WHERE l.deleted_at IS NULL AND l.click_count > 0
					AND l.workspace_id IS NOT DISTINCT FROM target.workspace_id
				) peers`, shortCode).Scan(&percentile, &peerCount); err != nil {
		logger.Warn("performance percentile query failed", zap.Error(err))
	}
	percentile = round2(percentile)

	jsonResponse(w, map[string]any{
		"total_clicks":    totalClicks,
		"human_clicks":    humanClicks,
		"bot_percentage":  botPct,
		"avg_click_score": round2(avgScore),
		"unique_sessions": uniqueSessions,
		"percentile_rank": percentile,
		"peer_count":      peerCount,
	}, 200)
}

func analyticsConversionHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	shortCode := strings.TrimPrefix(r.URL.Path, "/api/analytics/conversion/")
	if shortCode == "" {
		errorResponse(w, "Short code required", 400)
		return
	}
	if verifyOwnership(w, r, shortCode) == "" {
		return
	}

	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}

	// verifyOwnership admits any member, including the read-only viewer and client
	// roles. Recording a conversion writes the link's funnel and conversion
	// numbers, so it needs the editor+ rule every other link write uses.
	var convLinkID string
	if err := db.Pool.QueryRow(ctx,
		`SELECT id::text FROM links WHERE short_code = $1 AND deleted_at IS NULL`, shortCode).Scan(&convLinkID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "Link not found", 404)
			return
		}
		errorResponse(w, "Database error", 500)
		return
	}
	if !authorizeLinkWrite(w, r, convLinkID, userID) {
		return
	}

	var req struct {
		EventName string  `json:"event_name"`
		Value     float64 `json:"value"`
		SessionID string  `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	if req.EventName == "" {
		errorResponse(w, "event_name is required", 400)
		return
	}
	if len(req.EventName) > 100 {
		errorResponse(w, "event_name too long", 400)
		return
	}

	sessionID := req.SessionID
	if sessionID == "" {
		// Auto-generate a session ID from request context when not provided
		sessionID = fmt.Sprintf("auto_%d", time.Now().UnixNano())
	}

	_, err := db.Pool.Exec(ctx,
		`INSERT INTO conversion_events (short_code, user_id, event_name, event_value, session_id)
		 VALUES ($1, $2, $3, $4, $5)`,
		shortCode, userID, req.EventName, req.Value, sessionID)
	if err != nil {
		errorResponse(w, "Failed to record conversion", 500)
		return
	}
	jsonResponse(w, map[string]any{"success": true}, 201)
}
