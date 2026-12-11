package app

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/byte-way/trims/server/internal/analytics"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"go.uber.org/zap"
)

type aggregateCohortRow struct {
	Label  string
	Offset int
	Total  int
	Pct    float64
}

// workspaceCohortSQL computes weekly retention across a SET of links, counting each
// visitor once.
//
// It replaced `SUM(retained_visitors), SUM(total_in_cohort) FROM visitor_cohorts`.
// visitor_cohorts is built per link, so summing it across a workspace counts a
// visitor once per link they touched: a cohort of 20 people who each clicked three
// links reported a size of 60. It also inherited the per-link numerator, so a single
// session seen on two days in one week was counted twice and Week 0 could exceed
// 100%: the live data produced "106%".
//
// Computing from analytics_unique_sessions_daily directly fixes both. A session is
// assigned to the week of its first click on any link in the set, and each week counts
// DISTINCT sessions, so Week 0 is exactly 100% by construction.
const workspaceCohortSQL = `
WITH visits AS (
	SELECT session_id, day_date
	FROM analytics_unique_sessions_daily
	WHERE short_code = ANY($1)
	  AND day_date >= $2::date
	  AND session_id IS NOT NULL AND session_id <> ''
), first_seen AS (
	SELECT session_id, DATE_TRUNC('week', MIN(day_date)::timestamp)::date AS cohort_week
	FROM visits GROUP BY session_id
), sizes AS (
	SELECT cohort_week, COUNT(*) AS total FROM first_seen GROUP BY cohort_week
), offsets AS (
	SELECT f.cohort_week,
	       (DATE_TRUNC('week', v.day_date::timestamp)::date - f.cohort_week) / 7 AS week_offset,
	       v.session_id
	FROM visits v
	JOIN first_seen f ON f.session_id = v.session_id
)
SELECT o.cohort_week::text,
       o.week_offset,
       COUNT(DISTINCT o.session_id),
       s.total
FROM offsets o
JOIN sizes s ON s.cohort_week = o.cohort_week
WHERE o.week_offset >= 0
GROUP BY o.cohort_week, o.week_offset, s.total
ORDER BY o.cohort_week, o.week_offset`

func analyticsAggregateCohortRows(ctx context.Context, codes []string, since time.Time) ([]aggregateCohortRow, []string, error) {
	rows, err := db.Pool.Query(ctx, workspaceCohortSQL, codes, since)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	cohortTotals := map[string]int{}
	values := map[string]map[int]float64{}
	maxOffset := 0
	for rows.Next() {
		var label string
		var offset, retained, total int
		if rows.Scan(&label, &offset, &retained, &total) != nil {
			continue
		}
		if _, ok := values[label]; !ok {
			values[label] = map[int]float64{}
		}
		pct := 0.0
		if total > 0 {
			pct = round2(float64(retained) * 100 / float64(total))
		}
		// Clamp defensively. The maths above cannot exceed 100 now, but a retention
		// figure over 100% is nonsense a user should never be shown, and
		// capping it is better than rendering "106%" if a future change reintroduces
		// a duplicate row. TestWorkspaceCohortSQLCountsDistinctSessions guards the
		// real invariant.
		if pct > 100 {
			logger.Warn("cohort retention exceeded 100%, clamping",
				zap.String("cohort", label), zap.Int("offset", offset),
				zap.Int("retained", retained), zap.Int("total", total))
			pct = 100
		}
		values[label][offset] = pct
		if offset == 0 || cohortTotals[label] == 0 {
			cohortTotals[label] = total
		}
		if offset > maxOffset {
			maxOffset = offset
		}
	}

	periodLabels := make([]string, maxOffset+1)
	for i := range periodLabels {
		periodLabels[i] = fmt.Sprintf("Week %d", i)
	}
	out := []aggregateCohortRow{}
	for label, byOffset := range values {
		for offset, pct := range byOffset {
			out = append(out, aggregateCohortRow{Label: label, Offset: offset, Total: cohortTotals[label], Pct: pct})
		}
	}
	return out, periodLabels, nil
}

func analyticsCohortsAggregateHandler(w http.ResponseWriter, r *http.Request) {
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
		jsonResponse(w, map[string]any{"cohorts": []any{}}, 200)
		return
	}

	_, since := parseDays(r)
	rows, periodLabels, err := analyticsAggregateCohortRows(ctx, codes, since)
	if err != nil {
		logger.Warn("aggregate cohorts query failed", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}

	byLabel := map[string]map[string]any{}
	for _, row := range rows {
		entry, ok := byLabel[row.Label]
		if !ok {
			retention := make([]float64, len(periodLabels))
			entry = map[string]any{
				"cohortLabel":     row.Label,
				"cohortSize":      row.Total,
				"retentionValues": retention,
				"periodLabels":    periodLabels,
			}
			byLabel[row.Label] = entry
		}
		retention := entry["retentionValues"].([]float64)
		if row.Offset >= 0 && row.Offset < len(retention) {
			retention[row.Offset] = row.Pct
		}
	}

	cohorts := []map[string]any{}
	for _, entry := range byLabel {
		cohorts = append(cohorts, entry)
	}
	jsonResponse(w, map[string]any{"cohorts": cohorts}, 200)
}

func analyticsRetentionHandler(w http.ResponseWriter, r *http.Request) {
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
		jsonResponse(w, map[string]any{"series": []any{}, "periodLabels": []any{}}, 200)
		return
	}

	_, since := parseDays(r)
	rows, periodLabels, err := analyticsAggregateCohortRows(ctx, codes, since)
	if err != nil {
		logger.Warn("retention query failed", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}

	byLabel := map[string][]float64{}
	for _, row := range rows {
		if _, ok := byLabel[row.Label]; !ok {
			byLabel[row.Label] = make([]float64, len(periodLabels))
		}
		if row.Offset >= 0 && row.Offset < len(byLabel[row.Label]) {
			byLabel[row.Label][row.Offset] = row.Pct
		}
	}
	series := []map[string]any{}
	for label, data := range byLabel {
		series = append(series, map[string]any{"name": label, "data": data})
	}
	jsonResponse(w, map[string]any{"series": series, "periodLabels": periodLabels}, 200)
}

func analyticsCohortsHandler(w http.ResponseWriter, r *http.Request, shortCode string) {
	if verifyOwnership(w, r, shortCode) == "" {
		return
	}
	cohorts, err := analytics.GetCohorts(r.Context(), shortCode)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	if cohorts == nil {
		cohorts = []map[string]any{}
	}
	jsonResponse(w, map[string]any{"cohorts": cohorts}, 200)
}
