package analytics

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/byte-way/trims/server/internal/db"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
)

// ErrMLFeaturesNotComputed indicates the link has no computed ML row yet.
var ErrMLFeaturesNotComputed = errors.New("ml features not computed")

// MLJob periodically computes ML features for all active links.
type MLJob struct {
	Logger           *zap.Logger
	Interval         time.Duration
	stop             chan struct{}
	stopOnce         sync.Once
	workers          int
	OnAlertBroadcast func(shortCode, alertType string, value float64)
}

// NewMLJob creates a new hourly ML computation job.
func NewMLJob(logger *zap.Logger) *MLJob {
	workers := 4
	if v := strings.TrimSpace(os.Getenv("ML_JOB_WORKERS")); v != "" {
		if parsed, err := strconv.Atoi(v); err == nil && parsed > 0 && parsed <= 32 {
			workers = parsed
		}
	}
	return &MLJob{
		Logger:   logger,
		Interval: 1 * time.Hour,
		stop:     make(chan struct{}),
		workers:  workers,
	}
}

// Start runs the ML job loop. Call in a goroutine.
func (j *MLJob) Start() {
	j.Logger.Info("ML job started", zap.Duration("interval", j.Interval))
	j.run() // run immediately on startup
	ticker := time.NewTicker(j.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			j.run()
		case <-j.stop:
			j.Logger.Info("ML job stopped")
			return
		}
	}
}

// Stop signals the ML job to terminate.
func (j *MLJob) Stop() {
	j.stopOnce.Do(func() { close(j.stop) })
}

func (j *MLJob) run() {
	// Derive a cancellable context from the stop channel so that all DB
	// queries inside this run are cancelled if Stop() is called mid-run.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// Also cancel if the job is stopped externally.
	go func() {
		select {
		case <-j.stop:
			cancel()
		case <-ctx.Done():
		}
	}()

	j.Logger.Info("[MLJob] Starting ML feature computation")
	start := time.Now()

	// Fetch active short codes from the pre-aggregated rollup table instead
	// of scanning analytics_events directly.
	//
	// analytics_rollups_daily is maintained incrementally by the ingestion
	// pipeline (one upsert per batch per day per short_code). Reading from it
	// is an index scan on (day_date, short_code) rather than a full table scan
	// on analytics_events, which can have hundreds of millions of rows.
	//
	// Criteria: at least 10 human clicks in the last 90 days.
	rows, err := db.Pool.Query(ctx, `
		SELECT short_code
		FROM analytics_rollups_daily
		WHERE day_date >= (NOW() - INTERVAL '90 days')::date
		GROUP BY short_code
		HAVING SUM(human_clicks) > 10
	`)
	if err != nil {
		j.Logger.Error("[MLJob] failed to fetch active codes", zap.Error(err))
		return
	}
	defer rows.Close()

	var codes []string
	for rows.Next() {
		var sc string
		if rows.Scan(&sc) == nil {
			codes = append(codes, sc)
		}
	}

	computed := j.computeCodesConcurrently(ctx, codes)

	j.Logger.Info("[MLJob] ML feature computation complete",
		zap.Int("links", computed),
		zap.Duration("elapsed", time.Since(start)))

	// Rebuild cohort data
	cohortJob := &CohortJob{Logger: j.Logger, Workers: j.workers}
	cohortJob.RunCohortRefresh(ctx)
}

func (j *MLJob) computeCodesConcurrently(ctx context.Context, codes []string) int {
	if len(codes) == 0 {
		return 0
	}
	workers := j.workers
	if workers <= 0 {
		workers = 1
	}
	if workers > len(codes) {
		workers = len(codes)
	}
	jobs := make(chan string, len(codes))
	for _, c := range codes {
		jobs <- c
	}
	close(jobs)
	var wg sync.WaitGroup
	var mu sync.Mutex
	computed := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for code := range jobs {
				linkCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
				err := j.computeForLink(linkCtx, code)
				cancel()
				if err != nil {
					j.Logger.Error("[MLJob] compute failed", zap.Int("worker", workerID), zap.String("code", code), zap.Error(err))
					continue
				}
				mu.Lock()
				computed++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	return computed
}

func (j *MLJob) computeForLink(ctx context.Context, shortCode string) error {
	if db.Pool == nil {
		return fmt.Errorf("database unavailable")
	}
	since := time.Now().AddDate(0, 0, -90)

	// 1. Build daily click series (90 days, filling gaps with 0)
	dailySeries, seriesStart := j.buildDailySeries(ctx, shortCode, since)
	if len(dailySeries) < 3 {
		return nil // not enough data
	}

	floatSeries := make([]float64, len(dailySeries))
	for i, v := range dailySeries {
		floatSeries[i] = float64(v)
	}

	// 2. Run all ML models
	trend := LinearRegression(floatSeries)
	anomaly := DetectAnomalies(floatSeries, 2.5)
	forecast := Forecast(floatSeries, 7)
	decay := ComputeDecay(floatSeries)

	// Confidence scaling: smooth ramp instead of a binary cutoff.
	// - sampleFactor: ramps from 0 at n=5 to 1 at n=60 (linear).
	// - varianceFactor: penalises high-variance series.
	// - dataFactor: additional penalty for very short series (< 14 days)
	//   using a smooth curve rather than a hard zero, so borderline datasets
	//   get partial confidence rather than none.
	n := float64(len(floatSeries))
	sampleFactor := mathMin(1, (n-5)/55.0) // 0 at n=5, 1 at n=60
	if sampleFactor < 0 {
		sampleFactor = 0
	}
	varianceFactor := seriesStabilityFactor(floatSeries)
	// Smooth data-length penalty: 0 at n<=5, 0.5 at n=14, 1 at n>=30.
	dataFactor := mathMin(1, mathMax(0, (n-5)/25.0))
	forecast.Confidence = roundN(forecast.Confidence*sampleFactor*varianceFactor*dataFactor, 4)

	// 3. Get hourly and day-of-week distributions.
	// Use a single query with conditional aggregation instead of two separate
	// queries to halve the number of DB round-trips.
	var hourCounts [24]int
	var dayCounts [7]int
	queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	hourRows, err := db.Pool.Query(queryCtx,
		`SELECT hour_of_day, day_of_week, COUNT(*)
		 FROM analytics_events
		 WHERE short_code=$1 AND created_at>=$2 AND is_bot=false
		 GROUP BY hour_of_day, day_of_week`, shortCode, since)
	cancel()
	if err == nil {
		for hourRows.Next() {
			var h, d, c int
			if hourRows.Scan(&h, &d, &c) == nil {
				if h >= 0 && h < 24 {
					hourCounts[h] += c
				}
				if d >= 0 && d < 7 {
					dayCounts[d] += c
				}
			}
		}
		hourRows.Close()
	}
	pattern := ComputePatterns(hourCounts, dayCounts)

	// 4. Visitor segmentation
	segments := j.computeSegments(ctx, shortCode, since)

	// 5. Audience intelligence
	//
	// Each rate is measured over the population its label names:
	//
	//   bot / human       share of all clicks, bots included in the denominator,
	//                     that is what a bot rate means.
	//   dark social       share of human clicks. Bots have no sharing behaviour, so
	//                     counting them dilutes the figure toward zero.
	//   returned          share of human sessions that came back, not of clicks, so
	//                     one visitor clicking ten times is not a 90% return rate.
	//                     The card is labelled "Visitors who came back", and this
	//                     matches the funnel's "Return visitors", which also counts
	//                     distinct sessions.
	var totalClicks, botClicks, darkSocialClicks, geoReach int
	var humanSessions, returnSessions int
	queryCtx, cancel = context.WithTimeout(ctx, 5*time.Second)
	err = db.Pool.QueryRow(queryCtx,
		`SELECT COUNT(*),
		        COUNT(*) FILTER (WHERE COALESCE(is_bot,false)),
		        COUNT(*) FILTER (WHERE COALESCE(dark_social,false) AND NOT COALESCE(is_bot,false)),
		        COUNT(DISTINCT country) FILTER (WHERE COALESCE(country,'') <> ''),
		        COUNT(DISTINCT session_id) FILTER (
		            WHERE NOT COALESCE(is_bot,false) AND COALESCE(session_id,'') <> ''),
		        COUNT(DISTINCT session_id) FILTER (
		            WHERE NOT COALESCE(is_bot,false) AND COALESCE(session_id,'') <> ''
		              AND COALESCE(is_return_visitor,false))
		 FROM analytics_events WHERE short_code=$1 AND created_at>=$2`,
		shortCode, since).Scan(&totalClicks, &botClicks, &darkSocialClicks, &geoReach,
		&humanSessions, &returnSessions)
	cancel()
	if err != nil {
		return fmt.Errorf("audience query failed: %w", err)
	}

	humanClicks := totalClicks - botClicks
	botPct := 0.0
	humanPct := 0.0
	darkPct := 0.0
	returnRate := 0.0
	if totalClicks > 0 {
		botPct = roundN(float64(botClicks)/float64(totalClicks)*100, 2)
		humanPct = roundN(float64(humanClicks)/float64(totalClicks)*100, 2)
	}
	if humanClicks > 0 {
		darkPct = roundN(float64(darkSocialClicks)/float64(humanClicks)*100, 2)
	}
	if humanSessions > 0 {
		returnRate = roundN(float64(returnSessions)/float64(humanSessions)*100, 2)
	}

	// 6. Anomaly dates
	anomalyDates := AnomalyDates(anomaly.AnomalyIdx, seriesStart)

	// 7. Convert forecast to int arrays
	forecast7d := make([]int, len(forecast.Predicted))
	forecastUpper := make([]int, len(forecast.Upper))
	forecastLower := make([]int, len(forecast.Lower))
	for i := range forecast.Predicted {
		forecast7d[i] = int(forecast.Predicted[i])
		forecastUpper[i] = int(forecast.Upper[i])
		forecastLower[i] = int(forecast.Lower[i])
	}

	// 8. Hourly distribution as float array
	hourlyDist := make([]float64, 24)
	for i := 0; i < 24; i++ {
		hourlyDist[i] = pattern.HourlyDist[i]
	}

	// 9. Upsert into ml_features
	queryCtx, cancel = context.WithTimeout(ctx, 3*time.Second)
	_, err = db.Pool.Exec(queryCtx, `
		INSERT INTO ml_features (
			short_code, computed_at,
			daily_clicks, hourly_dist,
			trend_slope, trend_r2, trend_direction, growth_rate_pct, trend_p_value,
			anomaly_score, anomaly_dates, anomaly_count, anomaly_rate,
			forecast_7d, forecast_upper, forecast_lower, forecast_confidence,
			segment_power_user_count, segment_casual_count, segment_bot_risk_count,
			segment_power_user_pct, segment_casual_pct, segment_bot_risk_pct,
			peak_hour, best_day_of_week, worst_day_of_week, weekend_boost_pct,
			link_half_life_days, decay_rate,
			return_visitor_rate, dark_social_pct, bot_pct, human_click_pct,
			geographic_reach, geographic_diversity
		) VALUES (
			$1, NOW(),
			$2, $3,
			$4, $5, $6, $7, $8,
			$9, $10, $11, $12,
			$13, $14, $15, $16,
			$17, $18, $19, $20, $21, $22,
			$23, $24, $25, $26,
			$27, $28,
			$29, $30, $31, $32,
			$33, $34
		)
		ON CONFLICT (short_code) DO UPDATE SET
			computed_at = NOW(),
			updated_at = NOW(),
			daily_clicks = EXCLUDED.daily_clicks,
			hourly_dist = EXCLUDED.hourly_dist,
			trend_slope = EXCLUDED.trend_slope,
			trend_r2 = EXCLUDED.trend_r2,
			trend_direction = EXCLUDED.trend_direction,
			growth_rate_pct = EXCLUDED.growth_rate_pct,
			trend_p_value = EXCLUDED.trend_p_value,
			anomaly_score = EXCLUDED.anomaly_score,
			anomaly_dates = EXCLUDED.anomaly_dates,
			anomaly_count = EXCLUDED.anomaly_count,
			anomaly_rate = EXCLUDED.anomaly_rate,
			forecast_7d = EXCLUDED.forecast_7d,
			forecast_upper = EXCLUDED.forecast_upper,
			forecast_lower = EXCLUDED.forecast_lower,
			forecast_confidence = EXCLUDED.forecast_confidence,
			segment_power_user_count = EXCLUDED.segment_power_user_count,
			segment_casual_count = EXCLUDED.segment_casual_count,
			segment_bot_risk_count = EXCLUDED.segment_bot_risk_count,
			segment_power_user_pct = EXCLUDED.segment_power_user_pct,
			segment_casual_pct = EXCLUDED.segment_casual_pct,
			segment_bot_risk_pct = EXCLUDED.segment_bot_risk_pct,
			peak_hour = EXCLUDED.peak_hour,
			best_day_of_week = EXCLUDED.best_day_of_week,
			worst_day_of_week = EXCLUDED.worst_day_of_week,
			weekend_boost_pct = EXCLUDED.weekend_boost_pct,
			link_half_life_days = EXCLUDED.link_half_life_days,
			decay_rate = EXCLUDED.decay_rate,
			return_visitor_rate = EXCLUDED.return_visitor_rate,
			dark_social_pct = EXCLUDED.dark_social_pct,
			bot_pct = EXCLUDED.bot_pct,
			human_click_pct = EXCLUDED.human_click_pct,
			geographic_reach = EXCLUDED.geographic_reach,
			geographic_diversity = EXCLUDED.geographic_diversity
	`,
		shortCode,
		dailySeries, hourlyDist,
		trend.Slope, trend.R2, trend.Direction, trend.GrowthPct, trend.PValue,
		anomaly.Score, anomalyDates, anomaly.Count, anomaly.Rate,
		forecast7d, forecastUpper, forecastLower, forecast.Confidence,
		segments.powerUser, segments.casual, segments.botRisk,
		segments.powerUserPct, segments.casualPct, segments.botRiskPct,
		pattern.PeakHour, pattern.BestDayOfWeek, pattern.WorstDayOfWeek, pattern.WeekendBoostPct,
		decay.HalfLifeDays, decay.DecayRate,
		returnRate, darkPct, botPct, humanPct,
		geoReach, ClassifyGeoDiversity(geoReach),
	)
	cancel()
	if err != nil {
		return fmt.Errorf("upsert ml_features: %w", err)
	}

	// 10. Check alert conditions
	j.checkAlerts(ctx, shortCode, trend, anomaly, floatSeries)

	return nil
}

func seriesStabilityFactor(series []float64) float64 {
	if len(series) < 2 {
		return 0
	}
	mean := 0.0
	for _, v := range series {
		mean += v
	}
	mean /= float64(len(series))
	if mean <= 0 {
		return 0.1
	}
	var variance float64
	for _, v := range series {
		d := v - mean
		variance += d * d
	}
	stddev := mathSqrt(variance / float64(len(series)))
	cv := stddev / mean // coefficient of variation
	// High variance should significantly reduce confidence.
	switch {
	case cv <= 0.25:
		return 1.0
	case cv <= 0.50:
		return 0.8
	case cv <= 0.75:
		return 0.6
	case cv <= 1.00:
		return 0.4
	default:
		return 0.2
	}
}

func mathMin(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func mathMax(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func mathSqrt(v float64) float64 {
	// local helper avoids broad import churn for a tiny operation in hot code path
	if v <= 0 {
		return 0
	}
	x := v
	for i := 0; i < 8; i++ {
		x = 0.5 * (x + v/x)
	}
	return x
}

func (j *MLJob) buildDailySeries(ctx context.Context, shortCode string, since time.Time) ([]int, time.Time) {
	// Read from the pre-aggregated rollup table instead of scanning
	// analytics_events. analytics_rollups_daily has one row per (day, code)
	// and is maintained by the ingestion pipeline, so this query is an index
	// scan rather than a full table scan.
	queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	rows, err := db.Pool.Query(queryCtx,
		`SELECT day_date::text, human_clicks
		 FROM analytics_rollups_daily
		 WHERE short_code = $1 AND day_date >= $2::date
		 ORDER BY day_date`, shortCode, since.Format("2006-01-02"))
	cancel()
	if err != nil {
		return nil, since
	}
	defer rows.Close()

	dayCounts := map[string]int{}
	var minDate, maxDate time.Time
	first := true
	for rows.Next() {
		var dateStr string
		var cnt int
		if rows.Scan(&dateStr, &cnt) == nil {
			dayCounts[dateStr] = cnt
			t, _ := time.Parse("2006-01-02", dateStr)
			if first || t.Before(minDate) {
				minDate = t
			}
			if first || t.After(maxDate) {
				maxDate = t
			}
			first = false
		}
	}
	if first {
		return nil, since
	}

	days := int(maxDate.Sub(minDate).Hours()/24) + 1
	series := make([]int, days)
	for i := 0; i < days; i++ {
		dateStr := minDate.AddDate(0, 0, i).Format("2006-01-02")
		series[i] = dayCounts[dateStr]
	}
	return series, minDate
}

type segmentCounts struct {
	powerUser    int
	casual       int
	botRisk      int
	powerUserPct float64
	casualPct    float64
	botRiskPct   float64
}

func (j *MLJob) computeSegments(ctx context.Context, shortCode string, since time.Time) segmentCounts {
	// Build feature vectors per session: [clickFreq, hourEntropy, recency]
	queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	rows, err := db.Pool.Query(queryCtx,
		`SELECT session_id,
		        COUNT(*) as clicks,
		        COUNT(DISTINCT hour_of_day) as distinct_hours,
		        MAX(created_at) as last_click
		 FROM analytics_events
		 WHERE short_code=$1 AND created_at>=$2 AND session_id IS NOT NULL AND session_id != ''
		 GROUP BY session_id`, shortCode, since)
	cancel()
	if err != nil {
		return segmentCounts{}
	}
	defer rows.Close()

	var points [][3]float64
	now := time.Now()
	var maxClicks float64
	type rawPoint struct {
		clicks        int
		distinctHrs   int
		daysSinceLast float64
	}
	var raw []rawPoint
	for rows.Next() {
		var sid string
		var clicks, distinctHrs int
		var lastClick time.Time
		if rows.Scan(&sid, &clicks, &distinctHrs, &lastClick) == nil {
			daysSince := now.Sub(lastClick).Hours() / 24
			raw = append(raw, rawPoint{clicks, distinctHrs, daysSince})
			if float64(clicks) > maxClicks {
				maxClicks = float64(clicks)
			}
		}
	}

	if len(raw) < 3 {
		return segmentCounts{}
	}

	// Normalize features to [0,1]
	maxDays := 90.0
	for _, r := range raw {
		freq := 0.0
		if maxClicks > 0 {
			freq = float64(r.clicks) / maxClicks
		}
		hourVariance := float64(r.distinctHrs) / 24.0
		recency := 1.0 - (r.daysSinceLast / maxDays)
		if recency < 0 {
			recency = 0
		}
		points = append(points, [3]float64{freq, hourVariance, recency})
	}

	result := KMeansSegment(points)
	sc := segmentCounts{}
	for _, seg := range result.Segments {
		switch seg.Label {
		case "power_user":
			sc.powerUser = seg.Count
			sc.powerUserPct = seg.Pct
		case "casual":
			sc.casual = seg.Count
			sc.casualPct = seg.Pct
		case "bot_risk":
			sc.botRisk = seg.Count
			sc.botRiskPct = seg.Pct
		}
	}
	return sc
}

func (j *MLJob) checkAlerts(ctx context.Context, code string, trend TrendResult, anomaly AnomalyResult, series []float64) {
	// Spike alert: latest day is strongly anomalous
	if anomaly.Score > 3.0 {
		j.insertAlert(ctx, code, "spike", anomaly.Score, 3.0)
	}
	// Decay alert: strong downward trend with high R²
	if trend.Direction == "falling" && trend.R2 > 0.7 {
		j.insertAlert(ctx, code, "decay", trend.Slope, -0.5)
	}
	// Bot surge alert: check recent bot percentage
	var recentBotPct float64
	queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	_ = db.Pool.QueryRow(queryCtx,
		`SELECT COALESCE(
			COUNT(*) FILTER (WHERE is_bot)::float / NULLIF(COUNT(*), 0) * 100,
			0
		) FROM analytics_events
		WHERE short_code=$1 AND created_at > NOW() - INTERVAL '1 hour'`,
		code).Scan(&recentBotPct)
	cancel()
	if recentBotPct > 50 {
		j.insertAlert(ctx, code, "bot_surge", recentBotPct, 50.0)
	}

	// Milestone alerts: check total click milestones
	var totalClicks int64
	queryCtx, cancel = context.WithTimeout(ctx, 3*time.Second)
	_ = db.Pool.QueryRow(queryCtx,
		`SELECT click_count FROM links WHERE short_code=$1`, code).Scan(&totalClicks)
	cancel()
	milestones := []int64{100, 500, 1000, 5000, 10000, 50000, 100000}
	for _, m := range milestones {
		if totalClicks >= m && totalClicks < m+m/10 {
			// Check if we already sent this milestone alert
			var exists bool
			queryCtx, cancel = context.WithTimeout(ctx, 3*time.Second)
			_ = db.Pool.QueryRow(queryCtx,
				`SELECT EXISTS(SELECT 1 FROM click_alerts WHERE short_code=$1 AND alert_type='milestone' AND threshold=$2)`,
				code, float64(m)).Scan(&exists)
			cancel()
			if !exists {
				j.insertAlert(ctx, code, "milestone", float64(totalClicks), float64(m))
			}
			break
		}
	}
}

func (j *MLJob) insertAlert(ctx context.Context, code, alertType string, value, threshold float64) {
	// Get user_id for this link
	var userID *string
	queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	_ = db.Pool.QueryRow(queryCtx, `SELECT user_id FROM links WHERE short_code=$1`, code).Scan(&userID)
	cancel()
	if userID == nil {
		return
	}

	queryCtx, cancel = context.WithTimeout(ctx, 3*time.Second)
	_, err := db.Pool.Exec(queryCtx,
		`INSERT INTO click_alerts (short_code, user_id, alert_type, threshold, triggered_at, value)
		 VALUES ($1, $2, $3, $4, NOW(), $5)`,
		code, *userID, alertType, threshold, value)
	cancel()
	if err != nil {
		j.Logger.Error("insert alert failed", zap.Error(err), zap.String("code", code))
	}

	// Broadcast spike alerts via WebSocket
	if alertType == "spike" && j.OnAlertBroadcast != nil {
		j.OnAlertBroadcast(code, alertType, value)
	}
}

// GetLatestMLFeatures retrieves the most recent ML features for a short code.
func GetLatestMLFeatures(ctx context.Context, shortCode string) (map[string]any, error) {
	var (
		computedAt                                  time.Time
		trendSlope, trendR2, growthPct, trendPValue float64
		trendDirection                              string
		anomalyScore, anomalyRate                   float64
		anomalyCount                                int
		anomalyDates                                []string
		forecastConfidence                          float64
		forecast7d, forecastUpper, forecastLower    []int
		segPowerCount, segCasualCount, segBotCount  int
		segPowerPct, segCasualPct, segBotPct        float64
		peakHour, bestDOW, worstDOW                 int
		weekendBoost                                float64
		halfLife, decayRate                         float64
		returnRate, darkPct, botPct, humanPct       float64
		geoReach                                    int
		geoDiversity                                string
	)

	err := db.Pool.QueryRow(ctx, `
		SELECT computed_at,
		       trend_slope, trend_r2, trend_direction, growth_rate_pct, trend_p_value,
		       anomaly_score, anomaly_dates, anomaly_count, anomaly_rate,
		       forecast_7d, forecast_upper, forecast_lower, forecast_confidence,
		       segment_power_user_count, segment_casual_count, segment_bot_risk_count,
		       segment_power_user_pct, segment_casual_pct, segment_bot_risk_pct,
		       peak_hour, best_day_of_week, worst_day_of_week, weekend_boost_pct,
		       link_half_life_days, decay_rate,
		       return_visitor_rate, dark_social_pct, bot_pct, human_click_pct,
		       geographic_reach, geographic_diversity
		FROM ml_features
		WHERE short_code = $1
		ORDER BY computed_at DESC
		LIMIT 1
	`, shortCode).Scan(
		&computedAt,
		&trendSlope, &trendR2, &trendDirection, &growthPct, &trendPValue,
		&anomalyScore, &anomalyDates, &anomalyCount, &anomalyRate,
		&forecast7d, &forecastUpper, &forecastLower, &forecastConfidence,
		&segPowerCount, &segCasualCount, &segBotCount,
		&segPowerPct, &segCasualPct, &segBotPct,
		&peakHour, &bestDOW, &worstDOW, &weekendBoost,
		&halfLife, &decayRate,
		&returnRate, &darkPct, &botPct, &humanPct,
		&geoReach, &geoDiversity,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrMLFeaturesNotComputed
	}
	if err != nil {
		return nil, fmt.Errorf("db_error: %w", err)
	}

	return map[string]any{
		"trend": map[string]any{
			"slope":           trendSlope,
			"r2":              trendR2,
			"p_value":         trendPValue,
			"direction":       trendDirection,
			"growth_rate_pct": growthPct,
		},
		"anomaly": map[string]any{
			"count":        anomalyCount,
			"dates":        anomalyDates,
			"latest_score": anomalyScore,
			"rate":         anomalyRate,
		},
		"forecast": map[string]any{
			"next_7_days": forecast7d,
			"upper":       forecastUpper,
			"lower":       forecastLower,
			"confidence":  forecastConfidence,
		},
		"segments": []map[string]any{
			{"label": "power_user", "count": segPowerCount, "pct": segPowerPct},
			{"label": "casual", "count": segCasualCount, "pct": segCasualPct},
			{"label": "bot_risk", "count": segBotCount, "pct": segBotPct},
		},
		"decay": map[string]any{
			"half_life_days": halfLife,
			"decay_rate":     decayRate,
		},
		"pattern": map[string]any{
			"peak_hour":         peakHour,
			"best_day_of_week":  bestDOW,
			"worst_day_of_week": worstDOW,
			"weekend_boost_pct": weekendBoost,
		},
		"audience": map[string]any{
			"return_visitor_rate":  returnRate,
			"dark_social_pct":      darkPct,
			"bot_pct":              botPct,
			"human_click_pct":      humanPct,
			"geographic_reach":     geoReach,
			"geographic_diversity": geoDiversity,
		},
		"computed_at": computedAt.UTC().Format(time.RFC3339),
	}, nil
}
