package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/analytics"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/ipintel"
	"github.com/byte-way/trims/server/internal/saas"
	"go.uber.org/zap"
)

// queryAnalyticsSummaryClickHouse queries ClickHouse for analytics summary
func queryAnalyticsSummaryClickHouse(ctx context.Context, codes []string, days int) (total, uniq int64, err error) {
	if chConn == nil {
		return 0, 0, errors.New("ClickHouse not connected")
	}

	query := `
		SELECT
			sum(clicks) as total_clicks,
			sum(unique_clicks) as unique_clicks
		FROM trims.click_events_daily_mv
		WHERE short_code IN ?
		AND date >= today() - ?
	`

	err = chConn.QueryRow(ctx, query, codes, days).Scan(&total, &uniq)
	return total, uniq, err
}

// analyticsSummaryHandler returns the full analytics summary matching the frontend AnalyticsSummary type.
func analyticsSummaryHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	// The plan of the workspace being read decides the depth below. This was the
	// caller's best plan anywhere, so a viewer of any paid workspace got the paid
	// breakdowns, UTM and campaign data and ML insights for a free one, and so did
	// an API key bound to a free workspace.
	plan, err := analyticsRequestPlan(ctx, r, userID, "")
	if err != nil {
		logger.Error("resolve plan for analytics", zap.Error(err))
		errorResponse(w, "Failed to validate subscription plan", 500)
		return
	}

	codes, err := resolveUserCodes(ctx, userID, r)
	if handleResolveError(w, err) {
		return
	}
	if !respondEmptySummary(w, codes) {
		return
	}

	// Enforce the plan's analytics history (shared clamp; workspace plan when the
	// request is workspace-scoped). maxDays <= 0 means unlimited.
	_ = plan
	hw := analyticsWindowFromRequest(ctx, r, userID)
	days, since := hw.Days, hw.Since

	// Check the Redis cache. The key covers every query parameter, filters
	// included, so a filtered view never serves unfiltered numbers or the reverse.
	// Daily series and heatmap are bucketed in the user's zone (users.timezone,
	// the same helper PDF reports use), so the zone is part of the key.
	tzName := userTimeZone(ctx, userID).String()
	cacheKey := analyticsCacheKey("analytics:summary:v2", userID, codes, r, days, tzName)
	if cache.Client != nil {
		if cached, err := cache.Client.Get(ctx, cacheKey).Result(); err == nil {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Cache", "HIT")
			fmt.Fprint(w, cached)
			return
		}
	}

	scope := buildAnalyticsScope(codes, since, r)

	analyticsCtx, analyticsCancel := context.WithTimeout(ctx, 15*time.Second)
	defer analyticsCancel()

	cur, ok := loadSummaryCounts(w, analyticsCtx, r, scope, codes, days)
	if !ok {
		return
	}

	traffic := loadSummaryTraffic(analyticsCtx, scope)

	prev := loadSummaryPrevious(analyticsCtx, r, codes, since, days)

	// tzArgs = scope args + the user's IANA zone as the last parameter.
	tzArgs := append(append([]any{}, scope.Args...), tzName)
	tzP := fmt.Sprintf("$%d", len(tzArgs))
	dailyClicks := []DailyClick{}
	loadDailyClicks(analyticsCtx, tzP, scope, tzArgs, &dailyClicks)

	devices := queryBreakdownScope(analyticsCtx, scope, cur.total, unknownableSQL("ae.device"), "name", 20, "")
	browsers := queryBreakdownScope(analyticsCtx, scope, cur.total, unknownableSQL("ae.browser"), "name", 20, "")
	oses := queryBreakdownScope(analyticsCtx, scope, cur.total, unknownableSQL("ae.os"), "name", 20, "")
	countries := queryBreakdownScope(analyticsCtx, scope, cur.total, unknownableSQL("ae.country"), "country", 20, "COALESCE(ae.country, '') != ''")
	// Grouped by host, not by raw URL. Before this the same source produced one row
	// per distinct path: the live "All sources" panel listed trims.app twice, with
	// its clicks split 7/1 across the two rows.
	referrers := queryBreakdownScope(analyticsCtx, scope, cur.total, referrerHostSQL("ae.referer"), "source", 20, "")

	hourly := make([][]int, 7)
	for day := 0; day < 7; day++ {
		hourly[day] = make([]int, 24)
	}
	// Weekday x hour matrix in the user's time zone.
	loadHourlyHeatmap(analyticsCtx, hourlyHeatmapSQL(tzP, scope), tzArgs, hourly)

	var mlInsights map[string]any
	alias := r.URL.Query().Get("alias")
	if alias != "" && len(codes) == 1 {
		if precomp, err := analytics.GetLatestMLFeatures(analyticsCtx, codes[0]); err == nil {
			mlInsights = precomp
		}
	}
	if mlInsights == nil {
		mlInsights = computeMLInsights(dailyClicks, devices, countries)
	}
	// Attach a measured audience block whenever one is missing.
	//
	// The fallback shape carried no audience data, and the frontend normaliser
	// substituted bot_pct 0 / human_click_pct 100 for the absence, so the panel
	// asserted a clean audience for a link whose Performance card, on the same screen,
	// read 42.7% bots. These counts come from one indexed query over the scope already
	// resolved for this request, and the denominators match
	// internal/analytics/jobs.go so the two paths cannot report different rates.
	addAudienceInsight(mlInsights, analyticsCtx, scope)

	var linkMeta any
	loadSummaryLinkMeta(alias, codes, analyticsCtx, &linkMeta)

	// Payload depth by plan.
	//
	// This endpoint is gated at "basic", so a free workspace reaches it. Free gets
	// a real but shallow view: top rows only, no cross-dimensional analysis. The
	// full breakdowns, all referrers and the `secondary` block (UTM sources and
	// mediums, campaign comparison with conversion counts, referrer categories)
	// are what the paid plans sell, and the discrete advanced routes (ml, funnels,
	// cohorts, retention, export) are gated the same way.
	deepAnalytics := saas.HasFeature(plan, saas.FeatureAdvancedAnalytics)
	secondary := map[string]any{}
	if deepAnalytics {
		secondary = analyticsSecondaryData(analyticsCtx, scope, codes, since, cur.total)
	} else {
		const freeBreakdownRows = 5
		devices = limitBreakdownRows(devices, freeBreakdownRows)
		browsers = limitBreakdownRows(browsers, freeBreakdownRows)
		oses = limitBreakdownRows(oses, freeBreakdownRows)
		countries = limitBreakdownRows(countries, freeBreakdownRows)
		referrers = limitBreakdownRows(referrers, freeBreakdownRows)
		// ML is a paid capability; it only ever populated for a single alias, but
		// nothing stopped a free caller passing one.
		mlInsights = nil
	}

	resp := map[string]any{
		"summary":             summaryBlock(cur, traffic, prev, len(codes), hw, tzName),
		"trends":              map[string]any{"daily_clicks": dailyClicks},
		"demographics":        map[string]any{"devices": devices, "browsers": browsers, "os": oses, "countries": countries},
		"referrers":           referrers,
		"hourly_distribution": hourly,
		"secondary":           secondary,
		"ml_insights":         mlInsights,
		"timestamp":           time.Now().UTC().Format(time.RFC3339),
	}
	if linkMeta != nil {
		resp["link"] = linkMeta
	}

	// Cache the response, but never cache an empty (zero-click) result. A freshly
	// created link whose clicks haven't been ingested yet would otherwise pin a
	// stale "0" for the whole TTL, so the range keeps showing 0 even after clicks
	// land (switching range dodged it because each range is a separate cache key).
	if cache.Client != nil && cur.total > 0 {
		responseJSON, _ := json.Marshal(resp)
		cache.Client.Set(ctx, cacheKey, string(responseJSON), 60*time.Second)
	}

	jsonResponse(w, resp, 200)
}

// summaryCounts are the headline counts of the requested period.
type summaryCounts struct {
	total, uniq              int64
	activeDays               int
	avgPerDay, avgPerVisitor float64
}

// loadSummaryCounts reads the clicks, unique visitors and active days in
// scope. It answers the request itself when the click count fails.
func loadSummaryCounts(w http.ResponseWriter, ctx context.Context, r *http.Request, scope analyticsScope, codes []string, days int) (c summaryCounts, ok bool) {
	var err error
	// The primary total/unique query is the backbone of this response, so its
	// error fails the request. Otherwise a DB failure would answer 200 with
	// total_clicks: 0, and because only totals above zero are cached, the user
	// would see a hard zero on every refresh. Use ClickHouse if available for
	// faster queries.
	summarySQL := fmt.Sprintf(`SELECT COUNT(DISTINCT ae.id), COUNT(DISTINCT ae.ip) FROM %s WHERE %s`, scope.From, scope.Where)
	// The ClickHouse daily MV is unfiltered and counts bots, so it is only used
	// when the request has no filters; otherwise Postgres applies them.
	if chConn != nil && !analyticsHasFilters(r) {
		c.total, c.uniq, err = queryAnalyticsSummaryClickHouse(ctx, codes, days)
		if err != nil {
			logger.Warn("ClickHouse analytics summary query failed, falling back to PostgreSQL", zap.Error(err))
			// Fallback to PostgreSQL
			if err := db.Pool.QueryRow(ctx, summarySQL, scope.Args...).Scan(&c.total, &c.uniq); err != nil {
				logger.Error("analytics summary query", zap.Error(err))
				errorResponse(w, "Failed to load analytics", 500)
				return
			}
		}
	} else {
		if err := db.Pool.QueryRow(ctx, summarySQL, scope.Args...).Scan(&c.total, &c.uniq); err != nil {
			logger.Error("analytics summary query", zap.Error(err))
			errorResponse(w, "Failed to load analytics", 500)
			return
		}
	}

	if err := db.Pool.QueryRow(ctx,
		fmt.Sprintf(`SELECT COUNT(DISTINCT DATE(ae.created_at)) FROM %s WHERE %s`, scope.From, scope.Where),
		scope.Args...).Scan(&c.activeDays); err != nil {
		logger.Warn("activeDays query failed", zap.Error(err))
	}

	if c.activeDays > 0 {
		c.avgPerDay = round2(float64(c.total) / float64(c.activeDays))
	}
	if c.uniq > 0 {
		c.avgPerVisitor = round2(float64(c.total) / float64(c.uniq))
	}
	return c, true
}

// summaryTraffic is the bot and VPN make-up of the clicks in scope.
type summaryTraffic struct {
	humanClicks, botClicks, detectedBots int64
	vpnClicks, proxyClicks               int64
	classifiedClicks, unknownClicks      int64 // VPN status known, unknown
	unfilteredBots                       int64
	botPct, botDetectedPct               float64
	vpnPct, vpnCoverage                  float64
}

// loadSummaryTraffic reads how much of the traffic in scope is bots, VPNs and
// proxies.
func loadSummaryTraffic(ctx context.Context, scope analyticsScope) (t summaryTraffic) {
	// VPN/proxy counts ride along with the bot query rather than adding a round
	// trip.
	//
	// Coverage matters as much as the rate. vpn_status distinguishes "classified
	// and clean" from "never classified", so the percentage is computed over
	// classified traffic and the coverage figure is published next to it. Dividing
	// by all clicks would understate the rate by however much traffic is still
	// unresolved.
	if err := db.Pool.QueryRow(ctx,
		fmt.Sprintf(`SELECT
			COUNT(DISTINCT CASE WHEN ae.is_bot = false OR ae.is_bot IS NULL THEN ae.id END),
			COUNT(DISTINCT CASE WHEN ae.is_bot = true THEN ae.id END),
			COUNT(DISTINCT CASE WHEN ae.bot_detected = true THEN ae.id END),
			COUNT(DISTINCT CASE WHEN ae.vpn_status IN ('vpn','proxy','tor','hosting') THEN ae.id END),
			COUNT(DISTINCT CASE WHEN ae.vpn_status = 'proxy' OR ae.is_proxy = true THEN ae.id END),
			COUNT(DISTINCT CASE WHEN ae.vpn_status <> 'unknown' THEN ae.id END),
			COUNT(DISTINCT CASE WHEN ae.vpn_status = 'unknown' THEN ae.id END)
		 FROM %s WHERE %s`, scope.From, strings.Replace(scope.Where, " AND ae.is_bot = false", "", 1)),
		scope.Args...).Scan(&t.humanClicks, &t.botClicks, &t.detectedBots, &t.vpnClicks, &t.proxyClicks,
		&t.classifiedClicks, &t.unknownClicks); err != nil {
		logger.Warn("analytics traffic quality query failed", zap.Error(err))
	}
	// Two bot counts, because they answer two different questions
	//
	// botClicks reads is_bot, which records whether a click was excluded from
	// analytics. detectedBots reads bot_detected, which records whether the user
	// agent was a bot. They are equal on a link with bot filtering on, and differ by
	// the entire bot volume on a link with it off: see migration 074.
	//
	// MAX, not the raw count: bot_detected is false for rows written before 074, and
	// its backfill can only recover what the device and browser labels preserved. A
	// filtered bot is a detected bot by definition, so is_bot is the floor.
	if t.botClicks > t.detectedBots {
		t.detectedBots = t.botClicks
	}
	totalClassifiable := t.humanClicks + t.botClicks

	// bot_percentage keeps its original meaning: the filtered share. The detected
	// share is a different measurement under its own name.
	//
	// Existing readers depend on this meaning: the traffic-quality strip, the insight
	// pills ("N% bot traffic filtered") and the public dashboard at /d/[id], which
	// derives its human share from it. A field's meaning is part of its contract even
	// when only our own UI reads it, and a backend and frontend deploy never land at
	// the same moment.
	if totalClassifiable > 0 {
		t.botPct = round2(float64(t.botClicks) * 100 / float64(totalClassifiable))
	}
	// The share over bots detected rather than removed. This is what the
	// traffic-quality panel needs: computed over is_bot it was structurally incapable
	// of being wrong, because a link with filtering off has botClicks = 0.
	if totalClassifiable > 0 {
		t.botDetectedPct = round2(float64(t.detectedBots) * 100 / float64(totalClassifiable))
	}
	// Bots the workspace is choosing to keep in its numbers. Reported so the UI can
	// say "detected, none filtered" rather than having to infer it.
	t.unfilteredBots = t.detectedBots - t.botClicks
	if t.unfilteredBots < 0 {
		t.unfilteredBots = 0
	}
	// Rate among classified traffic only.
	if t.classifiedClicks > 0 {
		t.vpnPct = round2(float64(t.vpnClicks) * 100 / float64(t.classifiedClicks))
	}
	if total := t.classifiedClicks + t.unknownClicks; total > 0 {
		t.vpnCoverage = round2(float64(t.classifiedClicks) * 100 / float64(total))
	}
	return t
}

// summaryPrevious is the period before the requested one, which the deltas
// compare against.
type summaryPrevious struct {
	total, uniq              int64
	activeDays               int
	avgPerDay, avgPerVisitor float64
	humanClicks, botClicks   int64
	botPct                   float64
}

// loadSummaryPrevious reads the counts of the period of the same length just
// before since.
func loadSummaryPrevious(ctx context.Context, r *http.Request, codes []string, since time.Time, days int) (p summaryPrevious) {
	prevScope := buildAnalyticsScope(codes, since.AddDate(0, 0, -days), r)
	prevScope.Args = append(prevScope.Args, since)
	prevScope.Where = fmt.Sprintf("%s AND ae.created_at < $%d", prevScope.Where, len(prevScope.Args))

	if err := db.Pool.QueryRow(ctx,
		fmt.Sprintf(`SELECT COUNT(DISTINCT ae.id), COUNT(DISTINCT ae.ip) FROM %s WHERE %s`, prevScope.From, prevScope.Where),
		prevScope.Args...).Scan(&p.total, &p.uniq); err != nil {
		logger.Warn("previous analytics summary query failed", zap.Error(err))
	}

	if err := db.Pool.QueryRow(ctx,
		fmt.Sprintf(`SELECT COUNT(DISTINCT DATE(ae.created_at)) FROM %s WHERE %s`, prevScope.From, prevScope.Where),
		prevScope.Args...).Scan(&p.activeDays); err != nil {
		logger.Warn("previous activeDays query failed", zap.Error(err))
	}

	if p.activeDays > 0 {
		p.avgPerDay = round2(float64(p.total) / float64(p.activeDays))
	}
	if p.uniq > 0 {
		p.avgPerVisitor = round2(float64(p.total) / float64(p.uniq))
	}

	if err := db.Pool.QueryRow(ctx,
		fmt.Sprintf(`SELECT
			COUNT(DISTINCT CASE WHEN ae.is_bot = false OR ae.is_bot IS NULL THEN ae.id END),
			COUNT(DISTINCT CASE WHEN ae.is_bot = true THEN ae.id END)
		 FROM %s WHERE %s`, prevScope.From, strings.Replace(prevScope.Where, " AND ae.is_bot = false", "", 1)),
		prevScope.Args...).Scan(&p.humanClicks, &p.botClicks); err != nil {
		logger.Warn("previous analytics traffic quality query failed", zap.Error(err))
	}
	if p.humanClicks+p.botClicks > 0 {
		p.botPct = round2(float64(p.botClicks) * 100 / float64(p.humanClicks+p.botClicks))
	}
	return p
}

// summaryBlock is the summary object of the response. activeLinks is how
// many links are in scope.
func summaryBlock(c summaryCounts, t summaryTraffic, p summaryPrevious, activeLinks int, hw historyWindow, tzName string) map[string]any {
	// Compute deltas between current and previous period
	deltaTotalClicks := int(0)
	deltaUniqueVisitors := int(0)
	if p.total > 0 {
		deltaTotalClicks = int(float64(c.total-p.total) / float64(p.total) * 100)
	}
	if p.uniq > 0 {
		deltaUniqueVisitors = int(float64(c.uniq-p.uniq) / float64(p.uniq) * 100)
	}
	return map[string]any{
		"total_clicks":           c.total,
		"unique_visitors":        c.uniq,
		"active_links":           activeLinks,
		"active_days":            c.activeDays,
		"period_days":            hw.Days,
		"history_limited":        hw.Limited,
		"timezone":               tzName,
		"avg_clicks_per_day":     c.avgPerDay,
		"avg_clicks_per_visitor": c.avgPerVisitor,
		"human_clicks":           t.humanClicks,
		// Kept as-is: bots that were filtered out. Existing clients read
		// this and mean "filtered".
		"bot_clicks": t.botClicks,
		// New fields, all additive. bot_percentage above is unchanged.
		"bots_detected":            t.detectedBots,
		"bots_unfiltered":          t.unfilteredBots,
		"bots_detected_percentage": t.botDetectedPct,
		"vpn_clicks":               t.vpnClicks,
		"proxy_clicks":             t.proxyClicks,
		// Share of classified traffic that is anonymized.
		"vpn_percentage": t.vpnPct,
		// How much of the traffic has been classified at all. A 3.5% VPN rate at
		// 98% coverage is a finding; the same rate at 5% coverage is noise, and
		// the UI needs to be able to tell them apart.
		"vpn_classified_clicks": t.classifiedClicks,
		"vpn_unknown_clicks":    t.unknownClicks,
		"vpn_coverage":          t.vpnCoverage,
		// Surfaces whether the numbers above can be trusted: with detection off
		// they are structurally 0, which is very different from "no VPN traffic".
		"vpn_detection_enabled": ipintel.Default().Enabled(),
		"bot_percentage":        t.botPct,
		"prev_period": map[string]any{
			"total_clicks":           p.total,
			"unique_visitors":        p.uniq,
			"active_links":           activeLinks,
			"active_days":            p.activeDays,
			"avg_clicks_per_day":     p.avgPerDay,
			"avg_clicks_per_visitor": p.avgPerVisitor,
			"human_clicks":           p.humanClicks,
			"bot_clicks":             p.botClicks,
			"bot_percentage":         p.botPct,
		},
		"delta": map[string]any{
			"total_clicks":    deltaTotalClicks,
			"unique_visitors": deltaUniqueVisitors,
		},
	}
}

// respondEmptySummary answers when the scope has no links.
func respondEmptySummary(w http.ResponseWriter, codes []string) (proceed bool) {
	if len(codes) == 0 {
		// No links yet: return empty summary
		jsonResponse(w, map[string]any{
			"summary": map[string]any{
				"total_clicks": 0, "unique_visitors": 0, "active_links": 0,
				"active_days": 0, "period_days": 30, "avg_clicks_per_day": 0, "avg_clicks_per_visitor": 0,
				"human_clicks": 0, "bot_clicks": 0, "bot_percentage": 0,
				"vpn_clicks": 0, "proxy_clicks": 0, "vpn_percentage": 0,
				"vpn_classified_clicks": 0, "vpn_unknown_clicks": 0, "vpn_coverage": 0,
				"vpn_detection_enabled": ipintel.Default().Enabled(),
				"prev_period": map[string]any{
					"total_clicks": 0, "unique_visitors": 0, "active_links": 0,
					"active_days": 0, "avg_clicks_per_day": 0, "avg_clicks_per_visitor": 0,
					"human_clicks": 0, "bot_clicks": 0, "bot_percentage": 0,
				},
			},
			"trends":              map[string]any{"daily_clicks": []any{}},
			"demographics":        map[string]any{"devices": []any{}, "countries": []any{}},
			"referrers":           []any{},
			"hourly_distribution": []any{},
			"ml_insights":         map[string]any{},
			"timestamp":           time.Now().UTC().Format(time.RFC3339),
		}, 200)
		return
	}
	return true
}

// loadDailyClicks reads clicks per day in the user's time zone.
func loadDailyClicks(analyticsCtx context.Context, tzP string, scope analyticsScope, tzArgs []any, dailyClicks *[]DailyClick) {
	if rows, err := db.Pool.Query(analyticsCtx,
		fmt.Sprintf(`SELECT DATE(ae.created_at AT TIME ZONE %s)::text, COUNT(DISTINCT ae.id), COUNT(DISTINCT ae.ip)
		 FROM %s WHERE %s GROUP BY 1 ORDER BY 1`, tzP, scope.From, scope.Where),
		tzArgs...); err == nil {
		defer rows.Close()
		for rows.Next() {
			var d DailyClick
			if rows.Scan(&d.Date, &d.Clicks, &d.Unique) == nil {
				(*dailyClicks) = append((*dailyClicks), d)
			}
		}
	}
}

// loadHourlyHeatmap reads clicks per weekday and hour.
// hourlyHeatmapSQL counts clicks per weekday (Monday = 0) and hour in the time
// zone passed as tzP. PostgreSQL refuses GROUP BY on the output aliases here,
// so it groups by ordinal, which also keeps the grouping in step with the
// projection.
func hourlyHeatmapSQL(tzP string, scope analyticsScope) string {
	return fmt.Sprintf(`SELECT ((EXTRACT(DOW FROM (ae.created_at AT TIME ZONE %s))::int + 6) %% 7) AS weekday,
			EXTRACT(HOUR FROM (ae.created_at AT TIME ZONE %s))::int AS hour_of_day,
			COUNT(DISTINCT ae.id)
		 FROM %s WHERE %s
		 GROUP BY 1, 2
		 ORDER BY 1, 2`, tzP, tzP, scope.From, scope.Where)
}

func loadHourlyHeatmap(analyticsCtx context.Context, hourlySQL string, tzArgs []any, hourly [][]int) {
	if rows, err := db.Pool.Query(analyticsCtx, hourlySQL, tzArgs...); err == nil {
		defer rows.Close()
		for rows.Next() {
			var weekday, hourOfDay, cnt int
			if scanErr := rows.Scan(&weekday, &hourOfDay, &cnt); scanErr != nil {
				logger.Warn("hourly heatmap scan failed", zap.Error(scanErr))
				continue
			}
			if weekday >= 0 && weekday < 7 && hourOfDay >= 0 && hourOfDay < 24 {
				hourly[weekday][hourOfDay] = cnt
			}
		}
		// Surfaced rather than ignored: a silent failure here is exactly what let
		// the broken grouping survive unnoticed.
		if rowsErr := rows.Err(); rowsErr != nil {
			logger.Warn("hourly heatmap iteration failed", zap.Error(rowsErr))
		}
	} else {
		logger.Warn("hourly heatmap query failed", zap.Error(err))
	}
}

// addAudienceInsight fills the audience block when ML has none.
func addAudienceInsight(mlInsights map[string]any, analyticsCtx context.Context, scope analyticsScope) {
	if _, present := mlInsights["audience"]; !present {
		var aTotal, aBots, aDark, aSessions, aReturn, aGeo int
		if err := db.Pool.QueryRow(analyticsCtx, fmt.Sprintf(`SELECT COUNT(*),
			        COUNT(*) FILTER (WHERE COALESCE(ae.is_bot,false)),
			        COUNT(*) FILTER (WHERE COALESCE(ae.dark_social,false) AND NOT COALESCE(ae.is_bot,false)),
			        COUNT(DISTINCT ae.session_id) FILTER (
			            WHERE NOT COALESCE(ae.is_bot,false) AND COALESCE(ae.session_id,'') <> ''),
			        COUNT(DISTINCT ae.session_id) FILTER (
			            WHERE NOT COALESCE(ae.is_bot,false) AND COALESCE(ae.session_id,'') <> ''
			              AND COALESCE(ae.is_return_visitor,false)),
			        COUNT(DISTINCT ae.country) FILTER (WHERE COALESCE(ae.country,'') <> '')
			 FROM %s WHERE %s`,
			scope.From, strings.Replace(scope.Where, " AND ae.is_bot = false", "", 1)),
			scope.Args...).Scan(&aTotal, &aBots, &aDark, &aSessions, &aReturn, &aGeo); err != nil {
			logger.Warn("audience quality query failed", zap.Error(err))
		} else if aTotal > 0 {
			mlInsights["audience"] = buildAudienceQuality(aTotal, aBots, aDark, aSessions, aReturn, aGeo)
		}
	}
}

// loadSummaryLinkMeta reads the link details for a one-link summary.
func loadSummaryLinkMeta(alias string, codes []string, analyticsCtx context.Context, linkMeta *any) {
	if alias != "" && len(codes) == 1 {
		var origURL, title *string
		var createdAt time.Time
		if err := db.Pool.QueryRow(analyticsCtx,
			`SELECT original_url, title, created_at FROM links WHERE short_code=$1`, alias).
			Scan(&origURL, &title, &createdAt); err == nil {
			meta := map[string]any{
				"alias":     alias,
				"shortUrl":  fmt.Sprintf("%s/%s", cfg.BaseURL, alias),
				"createdAt": createdAt.UTC().Format(time.RFC3339),
			}
			if origURL != nil {
				meta["targetUrl"] = *origURL
			}
			if title != nil {
				meta["title"] = *title
			}
			(*linkMeta) = meta
		}
	}
}

func analyticsTopLinksHandler(w http.ResponseWriter, r *http.Request) {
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
	if len(codes) == 0 {
		jsonResponse(w, map[string]any{"links": []any{}}, 200)
		return
	}

	// Plan history clamp, plus the same filters and bot exclusion as the summary
	// (buildAnalyticsScope).
	hw := analyticsWindowFromRequest(ctx, r, userID)
	limit := 10
	if l := r.URL.Query().Get("limit"); l != "" {
		if v, e := strconv.Atoi(l); e == nil && v > 0 && v <= 100 {
			limit = v
		}
	}

	scope := buildAnalyticsScope(codes, hw.Since, r)
	args := append(append([]any{}, scope.Args...), limit)
	rows, err := db.Pool.Query(ctx, fmt.Sprintf(
		`SELECT l.short_code, COALESCE(l.title, '') as title, COALESCE(l.original_url, ''), l.created_at,
		   COALESCE(c.clicks, 0), COALESCE(c.uniq, 0), COALESCE(l.alias, l.short_code)
		 FROM links l
		 LEFT JOIN (
		   SELECT ae.short_code, COUNT(DISTINCT ae.id) AS clicks, COUNT(DISTINCT ae.ip) AS uniq
		     FROM %s WHERE %s GROUP BY ae.short_code
		 ) c ON c.short_code = l.short_code
		 WHERE l.short_code = ANY($1) AND l.deleted_at IS NULL
		 ORDER BY 5 DESC, l.created_at DESC
		 LIMIT $%d`, scope.From, scope.Where, len(args)), args...)
	if err != nil {
		logger.Error("top links query failed", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()

	links := []map[string]any{}
	for rows.Next() {
		var sc, title, url, slug string
		var createdAt time.Time
		var clicks, uniq int
		if rows.Scan(&sc, &title, &url, &createdAt, &clicks, &uniq, &slug) == nil {
			links = append(links, map[string]any{
				// "alias" stays the short_code: the analytics pages pass it back as
				// ?alias= which is keyed on short_code. "slug" is the user-facing alias.
				"alias":         sc,
				"shortCode":     sc,
				"slug":          slug,
				"title":         title,
				"original_url":  url,
				"clicks":        clicks,
				"unique_clicks": uniq,
				"created_at":    createdAt.UTC().Format(time.RFC3339),
			})
		}
	}
	resp := map[string]any{"links": links}
	for k, v := range hw.meta() {
		resp[k] = v
	}
	jsonResponse(w, resp, 200)
}

// Thin aliases so this file reads naturally; the definitions and the reasoning behind
// them live in internal/analytics/sql.go, shared with internal/dashboards.
func referrerHostSQL(col string) string { return analytics.ReferrerHostSQL(col) }
func unknownableSQL(col string) string  { return analytics.UnknownableSQL(col) }

// limitBreakdownRows truncates a breakdown to its top n rows.
//
// Used to give the free plan a genuine but shallow view: the leading countries,
// devices and referrers, without the long tail that makes the data analysable.
// Rows arrive already sorted by clicks DESC from queryBreakdownScope, so taking
// a prefix keeps the most useful ones. Percentages are left untouched: they are
// shares of the true total, and rewriting them to sum to 100% across a truncated
// list would misstate the data.
func limitBreakdownRows(rows []map[string]any, n int) []map[string]any {
	if n <= 0 || len(rows) <= n {
		return rows
	}
	return rows[:n]
}

func queryBreakdownScope(ctx context.Context, scope analyticsScope, total int64, expression, keyName string, limit int, extraWhere string) []map[string]any {
	out := []map[string]any{}
	where := scope.Where
	if strings.TrimSpace(extraWhere) != "" {
		where += " AND " + extraWhere
	}
	query := fmt.Sprintf(`SELECT %s, COUNT(DISTINCT ae.id), COUNT(DISTINCT ae.ip)
		FROM %s WHERE %s GROUP BY 1 ORDER BY COUNT(DISTINCT ae.id) DESC LIMIT %d`,
		expression, scope.From, where, limit)
	rows, err := db.Pool.Query(ctx, query, scope.Args...)
	if err != nil {
		logger.Warn("queryBreakdownScope failed", zap.String("key", keyName), zap.Error(err))
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var cnt, uniqN int
		if rows.Scan(&name, &cnt, &uniqN) == nil {
			pct := float64(0)
			if total > 0 {
				pct = round2(float64(cnt) * 100 / float64(total))
			}
			out = append(out, map[string]any{
				keyName:           name,
				"count":           cnt,
				"clicks":          cnt,
				"unique_visitors": uniqN,
				"percentage":      pct,
				"pct":             pct,
			})
		}
	}
	return out
}

func analyticsSecondaryData(ctx context.Context, scope analyticsScope, codes []string, since time.Time, total int64) map[string]any {
	return map[string]any{
		"languages":           queryBreakdownScope(ctx, scope, total, unknownableSQL("ae.language"), "language", 20, ""),
		"social_referrers":    queryBreakdownScope(ctx, scope, total, referrerHostSQL("ae.referer"), "source", 20, analytics.SocialReferrerSQL("ae.referer")),
		"search_referrers":    queryBreakdownScope(ctx, scope, total, referrerHostSQL("ae.referer"), "source", 20, "(ae.referer ILIKE '%google.%' OR ae.referer ILIKE '%bing.%' OR ae.referer ILIKE '%duckduckgo.%' OR ae.referer ILIKE '%yahoo.%')"),
		"utm_sources":         queryBreakdownScope(ctx, scope, total, "COALESCE(NULLIF(l.utm_source,''),'Unattributed')", "source", 20, "COALESCE(l.utm_source, '') != ''"),
		"utm_mediums":         queryBreakdownScope(ctx, scope, total, "COALESCE(NULLIF(l.utm_medium,''),'Unattributed')", "medium", 20, "COALESCE(l.utm_medium, '') != ''"),
		"campaigns":           analyticsCampaignComparison(ctx, scope, since),
		"conversion_events":   analyticsConversionEvents(ctx, codes, since),
		"referrer_categories": analyticsReferrerCategories(ctx, scope, total),
	}
}

func analyticsCampaignComparison(ctx context.Context, scope analyticsScope, since time.Time) []map[string]any {
	query := fmt.Sprintf(`SELECT COALESCE(NULLIF(c.name,''), NULLIF(l.utm_campaign,''), 'Unattributed') AS campaign,
		COALESCE(MAX(c.status), 'active') AS status,
		COUNT(DISTINCT ae.id) AS clicks,
		COUNT(DISTINCT ae.ip) AS unique_visitors,
		COUNT(DISTINCT ce.id) AS conversions
		FROM %s
		LEFT JOIN conversion_events ce ON ce.short_code = ae.short_code AND ce.occurred_at >= $%d
		WHERE %s AND (c.id IS NOT NULL OR COALESCE(l.utm_campaign, '') != '')
		GROUP BY campaign
		ORDER BY clicks DESC LIMIT 50`, scope.From, len(scope.Args)+1, scope.Where)
	args := append(append([]any{}, scope.Args...), since)
	rows, err := db.Pool.Query(ctx, query, args...)
	if err != nil {
		logger.Warn("campaign comparison query failed", zap.Error(err))
		return []map[string]any{}
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var name, status string
		var clicks, uniqueVisitors, conversions int
		if rows.Scan(&name, &status, &clicks, &uniqueVisitors, &conversions) == nil {
			convRate := float64(0)
			if clicks > 0 {
				convRate = round2(float64(conversions) * 100 / float64(clicks))
			}
			out = append(out, map[string]any{
				"name":            name,
				"status":          status,
				"clicks":          clicks,
				"unique_visitors": uniqueVisitors,
				"conversions":     conversions,
				"conversion_rate": convRate,
			})
		}
	}
	return out
}

func analyticsConversionEvents(ctx context.Context, codes []string, since time.Time) []map[string]any {
	rows, err := db.Pool.Query(ctx,
		`SELECT event_name, COUNT(*), COUNT(DISTINCT session_id), COALESCE(SUM(event_value), 0)
		 FROM conversion_events
		 WHERE short_code = ANY($1) AND occurred_at >= $2
		 GROUP BY event_name
		 ORDER BY COUNT(*) DESC LIMIT 50`, codes, since)
	if err != nil {
		logger.Warn("conversion events query failed", zap.Error(err))
		return []map[string]any{}
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var eventName string
		var fires, uniqueSessions int
		var value float64
		if rows.Scan(&eventName, &fires, &uniqueSessions, &value) == nil {
			out = append(out, map[string]any{
				"event":           eventName,
				"fires":           fires,
				"unique":          uniqueSessions,
				"revenue":         round2(value),
				"conversion_rate": 0,
			})
		}
	}
	return out
}

func analyticsReferrerCategories(ctx context.Context, scope analyticsScope, total int64) []map[string]any {
	cases := []struct {
		label string
		sql   string
	}{
		{"Social", analytics.SocialReferrerSQL("ae.referer")},
		{"Search", "(ae.referer ILIKE '%google.%' OR ae.referer ILIKE '%bing.%' OR ae.referer ILIKE '%duckduckgo.%' OR ae.referer ILIKE '%yahoo.%')"},
		{"Direct", "COALESCE(ae.referer, '') = ''"},
		{"Email", "(ae.referer ILIKE '%mail%' OR l.utm_medium ILIKE 'email')"},
	}
	out := []map[string]any{}
	for _, category := range cases {
		var clicks int
		query := fmt.Sprintf(`SELECT COUNT(DISTINCT ae.id) FROM %s WHERE %s AND %s`, scope.From, scope.Where, category.sql)
		if err := db.Pool.QueryRow(ctx, query, scope.Args...).Scan(&clicks); err != nil {
			logger.Warn("referrer category query failed", zap.String("category", category.label), zap.Error(err))
			continue
		}
		pct := float64(0)
		if total > 0 {
			pct = round2(float64(clicks) * 100 / float64(total))
		}
		out = append(out, map[string]any{"label": category.label, "clicks": clicks, "pct": pct})
	}
	return out
}

// audienceQuality is the measured composition of a link's traffic.
//
// It exists so the fallback ML path can report real numbers. computeMLInsights had no
// audience block at all, and the frontend normaliser filled the gap with literals:
// bot_pct 0 and human_click_pct 100, then the Smart-insights panel read those and
// announced "100% real people / Very little bot traffic: clean audience". On the live
// link that ran alongside a 42.7% bot rate on the Performance card and an active Bot
// surge alert, all on the same screen. Absent data must look absent, and where the
// numbers are cheap to compute we should just compute them.
type audienceQuality struct {
	BotPct          float64 `json:"bot_pct"`
	HumanClickPct   float64 `json:"human_click_pct"`
	DarkSocialPct   float64 `json:"dark_social_pct"`
	ReturnRatePct   float64 `json:"return_visitor_rate"`
	GeographicReach int     `json:"geographic_reach"`
}

// buildAudienceQuality derives the audience block from counts the caller already has.
// Denominators match internal/analytics/jobs.go exactly: bot share over all clicks,
// dark social over human clicks, return rate over human sessions.
func buildAudienceQuality(totalClicks, botClicks, darkSocialClicks, humanSessions, returnSessions, geoReach int) audienceQuality {
	a := audienceQuality{GeographicReach: geoReach}
	humanClicks := totalClicks - botClicks
	if humanClicks < 0 {
		humanClicks = 0
	}
	if totalClicks > 0 {
		a.BotPct = round2(float64(botClicks) * 100 / float64(totalClicks))
		a.HumanClickPct = round2(float64(humanClicks) * 100 / float64(totalClicks))
	}
	if humanClicks > 0 {
		a.DarkSocialPct = round2(float64(darkSocialClicks) * 100 / float64(humanClicks))
	}
	if humanSessions > 0 {
		a.ReturnRatePct = round2(float64(returnSessions) * 100 / float64(humanSessions))
	}
	return a
}
