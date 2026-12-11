package app

import (
	"net/http"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"go.uber.org/zap"
)

func analyticsFunnelsAggregateHandler(w http.ResponseWriter, r *http.Request) {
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
		jsonResponse(w, map[string]any{"steps": []any{}}, 200)
		return
	}

	_, since := parseDays(r)
	var clicks, uniqueSessions, returningVisitors, conversions int
	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM analytics_events WHERE short_code = ANY($1) AND created_at >= $2 AND is_bot = false`,
		codes, since).Scan(&clicks); err != nil {
		logger.Warn("funnels clicks query failed", zap.Error(err))
	}
	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(DISTINCT session_id) FROM analytics_events
		 WHERE short_code = ANY($1) AND created_at >= $2 AND is_bot = false
		 AND session_id IS NOT NULL AND session_id != ''`,
		codes, since).Scan(&uniqueSessions); err != nil {
		logger.Warn("funnels unique sessions query failed", zap.Error(err))
	}
	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(DISTINCT session_id) FROM analytics_events
		 WHERE short_code = ANY($1) AND created_at >= $2 AND is_bot = false
		 AND is_return_visitor = true AND session_id IS NOT NULL AND session_id != ''`,
		codes, since).Scan(&returningVisitors); err != nil {
		logger.Warn("funnels returning visitors query failed", zap.Error(err))
	}
	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM conversion_events WHERE short_code = ANY($1) AND occurred_at >= $2`,
		codes, since).Scan(&conversions); err != nil {
		logger.Warn("funnels conversions query failed", zap.Error(err))
	}

	jsonResponse(w, map[string]any{
		"steps": []map[string]any{
			{"name": "Human clicks", "value": clicks},
			{"name": "Unique sessions", "value": uniqueSessions},
			{"name": "Return visitors", "value": returningVisitors},
			{"name": "Conversions", "value": conversions},
		},
	}, 200)
}

func analyticsFunnelHandler(w http.ResponseWriter, r *http.Request, shortCode string) {
	if verifyOwnership(w, r, shortCode) == "" {
		return
	}
	ctx := r.Context()
	_, since := parseDays(r)

	// Funnel: clicks -> unique sessions -> conversions -> conversion value
	var totalClicks, uniqueSessions, conversions int
	var totalValue float64

	db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM analytics_events
		 WHERE short_code=$1 AND created_at>=$2`, shortCode, since).Scan(&totalClicks)
	if v, err := uniqueSessionsCountSince(ctx, shortCode, since); err == nil {
		uniqueSessions = v
	}
	db.Pool.QueryRow(ctx,
		`SELECT COUNT(*), COALESCE(SUM(event_value),0) FROM conversion_events
		 WHERE short_code=$1 AND occurred_at>=$2`, shortCode, since).Scan(&conversions, &totalValue)

	convRate := 0.0
	if uniqueSessions > 0 {
		convRate = round2(float64(conversions) * 100 / float64(uniqueSessions))
	}

	// Conversion breakdown by event name
	rows, err := db.Pool.Query(ctx,
		`SELECT event_name, COUNT(*), COALESCE(SUM(event_value),0)
		 FROM conversion_events
		 WHERE short_code=$1 AND occurred_at>=$2
		 GROUP BY event_name ORDER BY COUNT(*) DESC`, shortCode, since)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()

	type eventBreakdown struct {
		EventName  string  `json:"event_name"`
		Count      int     `json:"count"`
		TotalValue float64 `json:"total_value"`
	}
	var events []eventBreakdown
	for rows.Next() {
		var e eventBreakdown
		if rows.Scan(&e.EventName, &e.Count, &e.TotalValue) == nil {
			events = append(events, e)
		}
	}

	jsonResponse(w, map[string]any{
		"funnel": map[string]any{
			"total_clicks":    totalClicks,
			"unique_sessions": uniqueSessions,
			"conversions":     conversions,
			"conversion_rate": convRate,
			"total_value":     round2(totalValue),
		},
		"events": events,
	}, 200)
}
