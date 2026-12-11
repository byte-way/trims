package attribution

import (
	"context"
	"errors"
	"time"

	"github.com/byte-way/trims/server/internal/db"
)

// Revenue cohorts and lifetime value.
//
// A customer's cohort is the month of their first sale (any currency), bucketed in the
// report timezone. Customer counts cover every sale; revenue covers the report
// currency only, so a USD+EUR workspace never sees the two added together.

// CohortRow is one acquisition cohort's retention and revenue over time.
type CohortRow struct {
	// Cohort is the acquisition month, "2026-03".
	Cohort string `json:"cohort"`
	// Size is how many customers were acquired that month.
	Size int64 `json:"size"`
	// PayingCustomers is how many of them have revenue in the report currency.
	PayingCustomers int64 `json:"payingCustomers"`
	// Periods are months since acquisition, index 0 being the acquisition month.
	Periods []CohortPeriod `json:"periods"`
	// TotalRevenueMinor is everything this cohort has spent in the report currency.
	TotalRevenueMinor int64 `json:"totalRevenueMinor"`
	// AvgRevenuePerCustomer is TotalRevenueMinor / Size (non-payers count as 0).
	AvgRevenuePerCustomer int64 `json:"avgRevenuePerCustomer"`
	// AvgRevenuePerPayingCustomer is TotalRevenueMinor / PayingCustomers.
	AvgRevenuePerPayingCustomer int64 `json:"avgRevenuePerPayingCustomer"`
}

// CohortPeriod is one month of a cohort's life.
type CohortPeriod struct {
	Offset int `json:"offset"`
	// Active is how many customers of the cohort purchased (any currency) that month.
	Active int64 `json:"active"`
	// Percent of the cohort active.
	Percent float64 `json:"percent"`
	// RevenueMinor earned from this cohort in this month, report currency only.
	RevenueMinor int64 `json:"revenueMinor"`
}

// CohortSince returns the start of the cohort window for `months` (1..24, default 12).
func CohortSince(months int, now time.Time) time.Time {
	if months <= 0 || months > 24 {
		months = 12
	}
	return now.UTC().AddDate(0, -months, 0)
}

// Cohorts builds the revenue-retention grid. q.Since bounds the cohort months (use
// CohortSince); q.Until/q.Type are ignored (cohorts are sale-based by definition).
func Cohorts(ctx context.Context, q Query) ([]CohortRow, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	q = q.normalized()

	rows, err := db.Pool.Query(ctx, `
		WITH sales AS (
			SELECT customer_id,
			       DATE_TRUNC('month', COALESCE(occurred_at, created_at) AT TIME ZONE $4::text)::date AS m,
			       CASE WHEN lower(currency) = $3::text THEN COALESCE(amount_minor, amount) ELSE 0 END AS rev
			  FROM sale_events
			 WHERE workspace_id = $1::uuid AND customer_id IS NOT NULL
		), first_sale AS (
			SELECT customer_id, MIN(m) AS cohort_month, SUM(rev) AS lifetime
			  FROM sales GROUP BY customer_id
		), in_window AS (
			SELECT * FROM first_sale
			 WHERE cohort_month >= DATE_TRUNC('month', $2::timestamptz AT TIME ZONE $4::text)::date
		), sizes AS (
			SELECT cohort_month, COUNT(*) AS size,
			       COUNT(*) FILTER (WHERE lifetime > 0) AS paying
			  FROM in_window GROUP BY cohort_month
		), activity AS (
			SELECT f.cohort_month, s.customer_id, s.m AS active_month, SUM(s.rev) AS revenue
			  FROM in_window f
			  JOIN sales s ON s.customer_id = f.customer_id
			 GROUP BY f.cohort_month, s.customer_id, s.m
		)
		SELECT a.cohort_month::text, z.size, z.paying,
		       ((EXTRACT(YEAR FROM a.active_month) - EXTRACT(YEAR FROM a.cohort_month)) * 12
		         + (EXTRACT(MONTH FROM a.active_month) - EXTRACT(MONTH FROM a.cohort_month)))::int AS offset_months,
		       COUNT(DISTINCT a.customer_id),
		       COALESCE(SUM(a.revenue), 0)::bigint
		  FROM activity a
		  JOIN sizes z ON z.cohort_month = a.cohort_month
		 -- Offset >= 0, as a row filter. The old HAVING repeated the offset without
		 -- its ::int cast, so Postgres rejected the query ("a.active_month must
		 -- appear in the GROUP BY clause") and the cohort grid always failed.
		 WHERE a.active_month >= a.cohort_month
		 GROUP BY a.cohort_month, z.size, z.paying, offset_months
		 ORDER BY a.cohort_month, offset_months
	`, q.WorkspaceID, q.Since, q.Currency, q.Timezone)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byCohort := map[string]*CohortRow{}
	order := []string{}
	for rows.Next() {
		var cohort string
		var size, paying, active, revenue int64
		var offset int
		if err := rows.Scan(&cohort, &size, &paying, &offset, &active, &revenue); err != nil {
			return nil, err
		}
		label := cohort
		if len(label) >= 7 {
			label = label[:7]
		}
		row, ok := byCohort[label]
		if !ok {
			row = &CohortRow{Cohort: label, Size: size, PayingCustomers: paying, Periods: []CohortPeriod{}}
			byCohort[label] = row
			order = append(order, label)
		}
		pct := 0.0
		if size > 0 {
			pct = round2(float64(active) * 100 / float64(size))
		}
		row.Periods = append(row.Periods, CohortPeriod{Offset: offset, Active: active, Percent: pct, RevenueMinor: revenue})
		row.TotalRevenueMinor += revenue
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]CohortRow, 0, len(order))
	for _, label := range order {
		r := byCohort[label]
		r.AvgRevenuePerCustomer, r.AvgRevenuePerPayingCustomer = averages(r.TotalRevenueMinor, r.Size, r.PayingCustomers)
		out = append(out, *r)
	}
	return out, nil
}

// averages returns (total/acquired, total/paying), rounded, 0 for empty denominators.
func averages(total, acquired, paying int64) (int64, int64) {
	var perCustomer, perPaying int64
	if acquired > 0 {
		perCustomer = int64(float64(total)/float64(acquired) + 0.5)
	}
	if paying > 0 {
		perPaying = int64(float64(total)/float64(paying) + 0.5)
	}
	return perCustomer, perPaying
}

// LifetimeValue summarises customer value by acquisition (first-touch) source.
type LifetimeValue struct {
	// Source key; "(unattributed)" for customers with no real touch.
	Source string `json:"source"`
	// Label is the display name ("Unattributed" for the synthetic source).
	Label string `json:"label"`
	// Customers acquired through this source (paying or not).
	Customers int64 `json:"customers"`
	// PayingCustomers have revenue in the report currency.
	PayingCustomers int64 `json:"payingCustomers"`
	// TotalRevenueMinor is their combined lifetime spend, report currency.
	TotalRevenueMinor int64 `json:"totalRevenueMinor"`
	// AvgRevenuePerCustomer = total / customers (non-payers count as 0).
	AvgRevenuePerCustomer int64 `json:"avgRevenuePerCustomer"`
	// AvgRevenuePerPayingCustomer = total / payingCustomers.
	AvgRevenuePerPayingCustomer int64 `json:"avgRevenuePerPayingCustomer"`
	// AvgLifetimeMinor is kept for the existing UI, which labels it "<customers>
	// customers · X each", that is per acquired customer. It equals
	// AvgRevenuePerCustomer.
	AvgLifetimeMinor int64 `json:"avgLifetimeMinor"`
	// RepeatRate is the share of acquired customers with more than one sale, percent.
	RepeatRate float64 `json:"repeatRate"`
}

// LTVBySource computes lifetime value grouped by each customer's first-touch source.
// Acquisition uses touches of q.Type (sale default; all includes leads); revenue is
// all-time sales in q.Currency. q.Since/q.Until are ignored: this is lifetime value.
func LTVBySource(ctx context.Context, q Query, limit int) ([]LifetimeValue, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	q = q.normalized()
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	rows, err := db.Pool.Query(ctx, `
		WITH acquisition AS (
			-- One row per customer: the earliest REAL touch, falling back to the
			-- unattributed marker only when the customer has no real touch.
			SELECT DISTINCT ON (t.customer_id)
			       t.customer_id,
			       CASE WHEN t.is_unattributed THEN '`+UnattributedSource+`' ELSE t.source END AS source
			  FROM attribution_touches t
			 WHERE t.workspace_id = $1::uuid AND t.customer_id IS NOT NULL
			   AND ($2::text = 'all' OR t.conversion_type = $2::text)
			 ORDER BY t.customer_id, t.is_unattributed ASC, t.occurred_at ASC, t.id
		), spend AS (
			SELECT customer_id,
			       SUM(CASE WHEN lower(currency) = $3::text THEN COALESCE(amount_minor, amount) ELSE 0 END) AS revenue,
			       COUNT(*) AS purchases
			  FROM sale_events
			 WHERE workspace_id = $1::uuid AND customer_id IS NOT NULL
			 GROUP BY customer_id
		)
		SELECT a.source,
		       COUNT(*),
		       COUNT(*) FILTER (WHERE COALESCE(s.revenue, 0) > 0),
		       COALESCE(SUM(s.revenue), 0)::bigint,
		       COALESCE(AVG(CASE WHEN s.purchases > 1 THEN 100.0 ELSE 0.0 END), 0)::float8
		  FROM acquisition a
		  LEFT JOIN spend s ON s.customer_id = a.customer_id
		 GROUP BY a.source
		 ORDER BY COALESCE(SUM(s.revenue), 0) DESC, a.source
		 LIMIT $4
	`, q.WorkspaceID, q.Type, q.Currency, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []LifetimeValue{}
	for rows.Next() {
		var v LifetimeValue
		var repeat float64
		if err := rows.Scan(&v.Source, &v.Customers, &v.PayingCustomers, &v.TotalRevenueMinor, &repeat); err != nil {
			return nil, err
		}
		v.Label = v.Source
		if v.Source == UnattributedSource {
			v.Label = "Unattributed"
		}
		v.AvgRevenuePerCustomer, v.AvgRevenuePerPayingCustomer = averages(v.TotalRevenueMinor, v.Customers, v.PayingCustomers)
		v.AvgLifetimeMinor = v.AvgRevenuePerCustomer
		v.RepeatRate = round2(repeat)
		out = append(out, v)
	}
	return out, rows.Err()
}
