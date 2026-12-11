// Package anomaly finds unusual movements in a workspace's own metrics and explains
// them in plain language.
//
// Why median/MAD and not mean/stddev. A spike inside a mean/stddev baseline inflates
// the deviation and masks the next spike. The median and the median absolute deviation
// are robust: up to half the window can be contaminated without moving them much.
//
// What this does not do: explain why a metric moved, or predict it.
//
// Days are local days. Every daily bucket is computed in the workspace's timezone
// (attribution_settings.timezone, else the owner's users.timezone, else UTC) with an
// explicit `at time zone`, so results never depend on the database session timezone.
package anomaly

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/attribution"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/notifprefs"
)

const (
	// baselineDays is the trailing window a day is judged against: four of every
	// weekday.
	baselineDays = 28

	// minBaselinePoints is the fewest baseline days required for the overall baseline.
	minBaselinePoints = 14

	// minHistoryDays: the workspace's first click or sale must be at least this many
	// days before the target day. Checked against real first activity, because the
	// series is zero-filled and would otherwise always look long enough.
	minHistoryDays = 14

	// minWeekdayPoints: compare against same-weekday days only when at least this many
	// exist in the baseline (weekly seasonality); otherwise use every day.
	minWeekdayPoints = 4

	// maxBackfillDays bounds how many missed days one run scans after downtime.
	maxBackfillDays = 7

	warningScore  = 3.5
	criticalScore = 6.0
	madScale      = 1.4826

	minAbsoluteClicks      = 25
	minAbsoluteConversions = 5
	// Revenue is in minor units, so this is 50.00 of the primary currency.
	minAbsoluteRevenue = 5000
)

// Baseline kinds, returned by selectBaseline.
const (
	baselineWeekday = "weekday"
	baselineOverall = "overall"
)

type metric struct {
	name        string
	minAbsolute float64
	label       string
	unit        string
}

var metrics = []metric{
	{"clicks", minAbsoluteClicks, "Clicks", "count"},
	{"conversions", minAbsoluteConversions, "Conversions", "count"},
	{"revenue", minAbsoluteRevenue, "Revenue", "money"},
}

const dayLayout = "2006-01-02"

// civil returns the calendar date of t in loc, as midnight UTC (a pure date value).
func civil(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
}

// localMidnight converts a civil date to the instant it starts in loc.
func localMidnight(day time.Time, loc *time.Location) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
}

// historyDays is the number of whole days between the first-activity date and the
// target date. Negative when activity starts after the target.
func historyDays(firstActivityDay, target time.Time) int {
	return int(math.Round(target.Sub(firstActivityDay).Hours() / 24))
}

// hasMinHistory reports whether the target day may be judged at all.
func hasMinHistory(firstActivityDay, target time.Time) bool {
	return historyDays(firstActivityDay, target) >= minHistoryDays
}

// selectBaseline returns the baseline values for target: the baselineDays before it,
// excluding days before first activity (those are not "quiet days", the workspace did
// not exist yet), zero-filled otherwise. Same-weekday values are used when at least
// minWeekdayPoints exist. Pure.
func selectBaseline(points map[string]float64, target, firstActivityDay time.Time) ([]float64, string) {
	var all, weekday []float64
	for i := 1; i <= baselineDays; i++ {
		day := target.AddDate(0, 0, -i)
		if day.Before(firstActivityDay) {
			continue
		}
		v := points[day.Format(dayLayout)]
		all = append(all, v)
		if day.Weekday() == target.Weekday() {
			weekday = append(weekday, v)
		}
	}
	if len(weekday) >= minWeekdayPoints {
		return weekday, baselineWeekday
	}
	return all, baselineOverall
}

// daysToScan lists the days to evaluate: every day after lastScanned up to and
// including yesterday, at most maxBackfillDays (the most recent ones). Pure.
func daysToScan(lastScanned *time.Time, yesterday time.Time) []time.Time {
	start := yesterday.AddDate(0, 0, -(maxBackfillDays - 1))
	if lastScanned != nil {
		next := lastScanned.AddDate(0, 0, 1)
		if next.After(start) {
			start = next
		}
	}
	var out []time.Time
	for d := start; !d.After(yesterday); d = d.AddDate(0, 0, 1) {
		out = append(out, d)
	}
	return out
}

// workspaceLocation resolves the workspace's effective timezone.
func workspaceLocation(ctx context.Context, workspaceID string) (*time.Location, string) {
	s, err := attribution.GetSettings(ctx, workspaceID)
	if err != nil {
		return time.UTC, "UTC"
	}
	return attribution.ParseTimezone(s.EffectiveTimezone)
}

// RunOnce scans every active workspace for anomalies in the complete days since its
// last scan (up to maxBackfillDays), so a worker outage does not lose days.
func RunOnce(ctx context.Context, logger *zap.Logger) error {
	if logger == nil {
		logger = zap.NewNop()
	}
	if db.Pool == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	rows, err := db.Pool.Query(ctx, `
		SELECT id::text FROM workspaces
		 WHERE deleted_at IS NULL
		   AND EXISTS (
		       SELECT 1 FROM links l
		        WHERE l.workspace_id = workspaces.id AND l.deleted_at IS NULL
		   )
	`)
	if err != nil {
		return fmt.Errorf("anomaly: list workspaces: %w", err)
	}
	var workspaces []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("anomaly: scan workspace: %w", err)
		}
		workspaces = append(workspaces, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("anomaly: list workspaces: %w", err)
	}

	for _, ws := range workspaces {
		if ctx.Err() != nil {
			break
		}
		if err := scanWorkspace(ctx, logger, ws, time.Now()); err != nil {
			logger.Warn("anomaly: scan", zap.String("workspace", ws), zap.Error(err))
		}
	}
	return nil
}

type scanState struct {
	lastScanned   *time.Time
	firstActivity *time.Time
}

func loadState(ctx context.Context, workspaceID string) (scanState, error) {
	var s scanState
	err := db.Pool.QueryRow(ctx,
		`SELECT last_scanned_day, first_activity_at FROM anomaly_scan_state WHERE workspace_id = $1::uuid`,
		workspaceID).Scan(&s.lastScanned, &s.firstActivity)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return s, err
	}
	return s, nil
}

// firstActivity returns the workspace's first human click or sale, caching it.
func firstActivity(ctx context.Context, workspaceID string, cached *time.Time) (*time.Time, error) {
	if cached != nil {
		return cached, nil
	}
	var first *time.Time
	err := db.Pool.QueryRow(ctx, `
		SELECT LEAST(
		  (SELECT MIN(ae.created_at)
		     FROM analytics_events ae
		     JOIN links l ON l.short_code = ae.short_code
		    WHERE l.workspace_id = $1::uuid AND COALESCE(ae.is_bot, FALSE) = FALSE),
		  (SELECT MIN(COALESCE(occurred_at, created_at)) FROM sale_events WHERE workspace_id = $1::uuid)
		)
	`, workspaceID).Scan(&first)
	if err != nil {
		return nil, err
	}
	if first != nil {
		_, err = db.Pool.Exec(ctx, `
			INSERT INTO anomaly_scan_state (workspace_id, first_activity_at, updated_at)
			VALUES ($1::uuid, $2, NOW())
			ON CONFLICT (workspace_id) DO UPDATE SET first_activity_at = EXCLUDED.first_activity_at, updated_at = NOW()
		`, workspaceID, *first)
		if err != nil {
			return first, err
		}
	}
	return first, nil
}

// scanWorkspace evaluates every pending day for one workspace.
func scanWorkspace(ctx context.Context, logger *zap.Logger, workspaceID string, now time.Time) error {
	loc, tzName := workspaceLocation(ctx, workspaceID)
	yesterday := civil(now, loc).AddDate(0, 0, -1)

	state, err := loadState(ctx, workspaceID)
	if err != nil {
		return err
	}
	first, err := firstActivity(ctx, workspaceID, state.firstActivity)
	if err != nil {
		return err
	}
	days := daysToScan(state.lastScanned, yesterday)
	if len(days) == 0 {
		return nil
	}
	if first == nil {
		return markScanned(ctx, workspaceID, yesterday)
	}
	firstDay := civil(*first, loc)

	from := days[0].AddDate(0, 0, -baselineDays)
	if from.Before(firstDay) {
		from = firstDay
	}
	currency, err := primaryCurrency(ctx, workspaceID, localMidnight(from, loc), localMidnight(yesterday, loc).AddDate(0, 0, 1))
	if err != nil {
		return err
	}
	series, err := loadSeries(ctx, workspaceID, from, yesterday, loc, tzName, currency)
	if err != nil {
		return err
	}

	for _, target := range days {
		if !hasMinHistory(firstDay, target) {
			continue
		}
		for _, m := range metrics {
			points := series[m.name]
			actual := points[target.Format(dayLayout)]
			baseline, kind := selectBaseline(points, target, firstDay)
			if kind == baselineOverall && len(baseline) < minBaselinePoints {
				continue
			}
			med, mad := medianAndMAD(baseline)
			score := robustScore(actual, med, mad)
			if score < warningScore {
				continue
			}
			if math.Max(actual, med) < m.minAbsolute {
				continue
			}
			direction := "spike"
			if actual < med {
				direction = "drop"
			}
			severity := "warning"
			if score >= criticalScore {
				severity = "critical"
			}
			cur := ""
			if m.unit == "money" {
				cur = currency
			}
			summary := describeCurrency(m, direction, actual, med, cur)
			if err := record(ctx, workspaceID, m.name, target, direction, actual, med, score, severity, summary, cur); err != nil {
				logger.Warn("anomaly: record", zap.Error(err))
				continue
			}
			// Notify only for fresh, severe ones, not for days replayed by a backfill.
			if severity == "critical" && !target.Before(yesterday.AddDate(0, 0, -1)) {
				go notifprefs.NotifyWorkspace(context.Background(), workspaceID,
					"anomalyDetected", "anomaly_detected",
					m.label+" "+direction, summary, "/analytics")
			}
		}
	}
	return markScanned(ctx, workspaceID, yesterday)
}

func markScanned(ctx context.Context, workspaceID string, day time.Time) error {
	_, err := db.Pool.Exec(ctx, `
		INSERT INTO anomaly_scan_state (workspace_id, last_scanned_day, updated_at)
		VALUES ($1::uuid, $2::date, NOW())
		ON CONFLICT (workspace_id) DO UPDATE SET last_scanned_day = EXCLUDED.last_scanned_day, updated_at = NOW()
	`, workspaceID, day.Format(dayLayout))
	return err
}

// primaryCurrency is the currency with the largest revenue in [from, to).
func primaryCurrency(ctx context.Context, workspaceID string, from, to time.Time) (string, error) {
	var cur *string
	err := db.Pool.QueryRow(ctx, `
		SELECT lower(currency)
		  FROM sale_events
		 WHERE workspace_id = $1::uuid
		   AND COALESCE(occurred_at, created_at) >= $2
		   AND COALESCE(occurred_at, created_at) < $3
		 GROUP BY 1
		 ORDER BY SUM(COALESCE(amount_minor, amount)) DESC, 1
		 LIMIT 1
	`, workspaceID, from, to).Scan(&cur)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if cur == nil {
		return "", nil
	}
	return *cur, nil
}

// loadSeries returns daily values per metric for civil days [from, to] in loc, keyed by
// YYYY-MM-DD. Days on/after `from` with no rows are zero-filled (callers pass a `from`
// no earlier than first activity). Revenue covers `currency` only; conversions count
// every sale.
func loadSeries(ctx context.Context, workspaceID string, from, to time.Time, loc *time.Location, tzName, currency string) (map[string]map[string]float64, error) {
	out := map[string]map[string]float64{"clicks": {}, "conversions": {}, "revenue": {}}
	start := localMidnight(from, loc)
	end := localMidnight(to, loc).AddDate(0, 0, 1)

	clickRows, err := db.Pool.Query(ctx, `
		SELECT DATE(ae.created_at AT TIME ZONE $4::text)::text, COUNT(*)::float8
		  FROM analytics_events ae
		  JOIN links l ON l.short_code = ae.short_code AND l.deleted_at IS NULL
		 WHERE l.workspace_id = $1::uuid
		   AND ae.created_at >= $2 AND ae.created_at < $3
		   AND COALESCE(ae.is_bot, FALSE) = FALSE
		 GROUP BY 1
	`, workspaceID, start, end, tzName)
	if err != nil {
		return nil, err
	}
	for clickRows.Next() {
		var day string
		var v float64
		if err := clickRows.Scan(&day, &v); err != nil {
			clickRows.Close()
			return nil, err
		}
		out["clicks"][day] = v
	}
	clickRows.Close()
	if err := clickRows.Err(); err != nil {
		return nil, err
	}

	convRows, err := db.Pool.Query(ctx, `
		SELECT DATE(COALESCE(occurred_at, created_at) AT TIME ZONE $4::text)::text,
		       COUNT(*)::float8,
		       COALESCE(SUM(CASE WHEN lower(currency) = $5::text THEN COALESCE(amount_minor, amount) ELSE 0 END), 0)::float8
		  FROM sale_events
		 WHERE workspace_id = $1::uuid
		   AND COALESCE(occurred_at, created_at) >= $2
		   AND COALESCE(occurred_at, created_at) < $3
		 GROUP BY 1
	`, workspaceID, start, end, tzName, currency)
	if err != nil {
		return nil, err
	}
	for convRows.Next() {
		var day string
		var c, rev float64
		if err := convRows.Scan(&day, &c, &rev); err != nil {
			convRows.Close()
			return nil, err
		}
		out["conversions"][day] = c
		out["revenue"][day] = rev
	}
	convRows.Close()
	if err := convRows.Err(); err != nil {
		return nil, err
	}

	for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
		key := day.Format(dayLayout)
		for _, m := range metrics {
			if _, ok := out[m.name][key]; !ok {
				out[m.name][key] = 0
			}
		}
	}
	return out, nil
}

// medianAndMAD returns the median and the median absolute deviation of a sample.
func medianAndMAD(values []float64) (float64, float64) {
	if len(values) == 0 {
		return 0, 0
	}
	sorted := make([]float64, len(values))
	copy(sorted, values)
	sort.Float64s(sorted)
	med := medianSorted(sorted)

	devs := make([]float64, len(sorted))
	for i, v := range sorted {
		devs[i] = math.Abs(v - med)
	}
	sort.Float64s(devs)
	return med, medianSorted(devs)
}

func medianSorted(sorted []float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

// robustScore is the MAD-based equivalent of a z-score, with explicit zero-MAD cases.
func robustScore(actual, median, mad float64) float64 {
	if mad > 0 {
		return math.Abs(actual-median) / (madScale * mad)
	}
	if actual == median {
		return 0
	}
	if median != 0 {
		return math.Abs(actual-median) / math.Abs(median) * warningScore
	}
	return criticalScore
}

// describeCurrency is describe with the revenue currency appended to money amounts.
func describeCurrency(m metric, direction string, actual, expected float64, currency string) string {
	pct := 0.0
	if expected != 0 {
		pct = math.Abs(actual-expected) / math.Abs(expected) * 100
	}
	verb := "rose"
	rel := "above"
	if direction == "drop" {
		verb, rel = "fell", "below"
	}
	if m.unit == "money" {
		return fmt.Sprintf("%s %s to %s on this day, %.0f%% %s the usual %s.",
			m.label, verb, money(actual, currency), pct, rel, money(expected, currency))
	}
	return fmt.Sprintf("%s %s to %.0f on this day, %.0f%% %s the usual %.0f.",
		m.label, verb, actual, pct, rel, expected)
}

// money renders minor units as an amount, with the currency code when known.
func money(minor float64, currency string) string {
	s := fmt.Sprintf("%.2f", minor/100)
	if c := strings.ToUpper(strings.TrimSpace(currency)); c != "" {
		s += " " + c
	}
	return s
}

// record upserts the anomaly; acknowledgement is preserved on update.
func record(ctx context.Context, workspaceID, metricName string, day time.Time,
	direction string, actual, expected, score float64, severity, summary, currency string) error {
	var cur any
	if currency != "" {
		cur = currency
	}
	_, err := db.Pool.Exec(ctx, `
		INSERT INTO anomalies
			(workspace_id, metric, observed_on, direction, actual, expected, score, severity, summary, currency)
		VALUES ($1::uuid, $2, $3::date, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (workspace_id, metric, observed_on)
		DO UPDATE SET direction = EXCLUDED.direction,
		              actual    = EXCLUDED.actual,
		              expected  = EXCLUDED.expected,
		              score     = EXCLUDED.score,
		              severity  = EXCLUDED.severity,
		              summary   = EXCLUDED.summary,
		              currency  = EXCLUDED.currency
	`, workspaceID, metricName, day.Format(dayLayout), direction, actual, expected, score, severity, summary, cur)
	return err
}
