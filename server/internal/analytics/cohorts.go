package analytics

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/byte-way/trims/server/internal/db"

	"go.uber.org/zap"
)

// BuildCohorts computes weekly retention cohorts for a link. Cohort = week of
// first click. Retention = still clicking N weeks later.
//
// Each cohort's size comes from a pre-aggregated CTE (cohort_sizes) computed
// once and joined. A correlated subquery would run once per (cohort_week,
// week_offset) group.
//
// The timeout is 10 s plus 1 s per estimated 1 000 sessions, capped at 60 s, so
// large cohort builds can finish while runaway queries stay bounded.
func BuildCohorts(ctx context.Context, shortCode string) error {
	// Estimate session count to set a proportional timeout.
	timeout := cohortTimeout(ctx, shortCode)
	queryCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	_, err := db.Pool.Exec(queryCtx, `
		INSERT INTO visitor_cohorts (short_code, cohort_date, week_offset, retained_visitors, total_in_cohort)
		WITH first_clicks AS (
			-- One row per session: the week of their first click.
			SELECT session_id,
			       DATE_TRUNC('week', MIN(day_date::timestamp))::DATE AS cohort_week
			FROM analytics_unique_sessions_daily
			WHERE short_code = $1
			  AND day_date >= (NOW() - INTERVAL '365 days')::date
			  AND session_id IS NOT NULL AND session_id != ''
			GROUP BY session_id
		),
		cohort_sizes AS (
			-- Pre-aggregate cohort totals ONCE instead of via correlated subquery.
			SELECT cohort_week, COUNT(*) AS total
			FROM first_clicks
			GROUP BY cohort_week
		),
		subsequent AS (
			SELECT c.session_id,
			       f.cohort_week,
			       EXTRACT(DAYS FROM DATE_TRUNC('week', c.day_date::timestamp) - f.cohort_week::TIMESTAMP)::INT / 7 AS week_offset
			FROM analytics_unique_sessions_daily c
			JOIN first_clicks f ON c.session_id = f.session_id
			WHERE c.short_code = $1
			  AND c.day_date >= (NOW() - INTERVAL '365 days')::date
		)
		SELECT $1,
		       s.cohort_week,
		       s.week_offset,
		       -- DISTINCT is what makes this a retention rate rather than a click count.
		       --
		       -- analytics_unique_sessions_daily holds one row per (session, DAY), so a
		       -- session seen on two days inside the same week produced two rows here and
		       -- COUNT(*) counted it twice. The denominator is distinct sessions, so the
		       -- ratio could exceed 1: the live table showed a cohort of 16 sessions with
		       -- retained=17, rendered as "106%" in the UI. Week 0 is 100% by definition:
		       -- every session was active in its own first week, so anything above that
		       -- was arithmetically impossible on its face.
		       COUNT(DISTINCT s.session_id),
		       cs.total          -- join instead of correlated subquery
		FROM subsequent s
		JOIN cohort_sizes cs ON cs.cohort_week = s.cohort_week
		WHERE s.week_offset >= 0
		GROUP BY s.cohort_week, s.week_offset, cs.total
		ON CONFLICT (short_code, cohort_date, week_offset)
		DO UPDATE SET retained_visitors = EXCLUDED.retained_visitors,
		              total_in_cohort   = EXCLUDED.total_in_cohort,
		              updated_at        = NOW()
	`, shortCode)
	return err
}

// cohortTimeout returns a proportional timeout for BuildCohorts.
// It does a fast COUNT query (index-only scan on session_id) to estimate
// dataset size, then scales: 10 s base + 1 s per 1 000 sessions, max 60 s.
// Falls back to 15 s if the count query itself times out.
func cohortTimeout(ctx context.Context, shortCode string) time.Duration {
	const base = 10 * time.Second
	const max = 60 * time.Second
	const perThousand = time.Second

	countCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var n int64
	_ = db.Pool.QueryRow(countCtx,
		`SELECT COUNT(DISTINCT session_id)
		 FROM analytics_unique_sessions_daily
		 WHERE short_code = $1
		   AND day_date >= (NOW() - INTERVAL '365 days')::date
		   AND session_id IS NOT NULL AND session_id != ''`,
		shortCode).Scan(&n)

	t := base + time.Duration(n/1000)*perThousand
	if t > max {
		t = max
	}
	return t
}

// GetCohorts retrieves the cohort retention data for a link.
func GetCohorts(ctx context.Context, shortCode string) ([]map[string]any, error) {
	queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	rows, err := db.Pool.Query(queryCtx,
		`SELECT cohort_date, week_offset, retained_visitors, total_in_cohort
		 FROM visitor_cohorts
		 WHERE short_code = $1
		 ORDER BY cohort_date, week_offset`, shortCode)
	cancel()
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var cohorts []map[string]any
	for rows.Next() {
		var cohortDate time.Time
		var weekOffset, retained, total int
		if rows.Scan(&cohortDate, &weekOffset, &retained, &total) == nil {
			retentionPct := 0.0
			if total > 0 {
				retentionPct = roundN(float64(retained)/float64(total)*100, 1)
			}
			cohorts = append(cohorts, map[string]any{
				"cohort_date":   cohortDate.Format("2006-01-02"),
				"week_offset":   weekOffset,
				"retained":      retained,
				"total":         total,
				"retention_pct": retentionPct,
			})
		}
	}
	return cohorts, nil
}

// CohortJob periodically rebuilds cohort data for active links.
type CohortJob struct {
	Logger  *zap.Logger
	Workers int
}

// RunCohortRefresh rebuilds cohorts for all active links. Called by MLJob.
func (j *CohortJob) RunCohortRefresh(ctx context.Context) {
	workers := j.Workers
	if workers <= 0 {
		workers = 4
	}
	if raw := strings.TrimSpace(os.Getenv("COHORT_JOB_WORKERS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 32 {
			workers = n
		}
	}
	lookback := "24 hours"
	if raw := strings.TrimSpace(os.Getenv("COHORT_REFRESH_LOOKBACK")); raw != "" {
		lookback = raw
	}

	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	rows, err := db.Pool.Query(queryCtx,
		`SELECT short_code
		 FROM analytics_unique_sessions_daily
		 WHERE day_date > (NOW() - CAST($1 AS interval))::date
		 GROUP BY short_code HAVING COUNT(*) >= 5`, lookback)
	cancel()
	if err != nil {
		j.Logger.Error("cohort refresh query failed", zap.Error(err))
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
	if len(codes) == 0 {
		return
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
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for sc := range jobs {
				// Each link gets its own proportional timeout via BuildCohorts.
				if err := BuildCohorts(ctx, sc); err != nil {
					j.Logger.Error("cohort build failed",
						zap.Int("worker", worker),
						zap.String("code", sc),
						zap.Error(err))
				}
			}
		}(i)
	}
	wg.Wait()
}
