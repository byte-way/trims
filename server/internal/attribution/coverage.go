package attribution

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/db"
)

// Attribution health (coverage) and CSV export.

// BuilderStatus is the touch-ledger builder's state for the requested type(s).
type BuilderStatus struct {
	LastRunAt      *time.Time `json:"lastRunAt"`
	LastError      *string    `json:"lastError"`
	CursorAt       *time.Time `json:"cursorAt"`
	ProcessedTotal int64      `json:"processedTotal"`
}

// Coverage answers "how much of my revenue can attribution explain".
type Coverage struct {
	// Conversions recorded in the window (source tables, not the ledger).
	Conversions int64 `json:"conversions"`
	// WithPath have at least one real touch in the ledger.
	WithPath int64 `json:"withPath"`
	// MultiTouch have more than one real touch.
	MultiTouch int64 `json:"multiTouch"`
	// Unattributed were built with no identifiable touch.
	Unattributed int64 `json:"unattributed"`
	// Pending are recorded but not built into the ledger yet.
	Pending int64 `json:"pending"`
	// CoveragePct = WithPath / Conversions * 100 (0 when there are no conversions).
	CoveragePct float64 `json:"coveragePct"`
	// TrackingScriptSeen is true when any click in the window carries a visitor id.
	TrackingScriptSeen bool `json:"trackingScriptSeen"`
	// IdentifiedVisitors seen in the window that are linked to a customer.
	IdentifiedVisitors int64         `json:"identifiedVisitors"`
	Builder            BuilderStatus `json:"builder"`
}

// coveragePct is pure for testing.
func coveragePct(withPath, conversions int64) float64 {
	if conversions <= 0 {
		return 0
	}
	return round2(float64(withPath) * 100 / float64(conversions))
}

// GetCoverage computes the coverage/health numbers for a window.
func GetCoverage(ctx context.Context, q Query) (Coverage, error) {
	var c Coverage
	if db.Pool == nil {
		return c, errors.New("database unavailable")
	}
	q = q.normalized()

	err := db.Pool.QueryRow(ctx, `
		SELECT
		  (CASE WHEN $4::text IN ('sale','all') THEN
		     (SELECT COUNT(*) FROM sale_events
		       WHERE workspace_id = $1::uuid
		         AND COALESCE(occurred_at, created_at) >= $2 AND COALESCE(occurred_at, created_at) < $3)
		   ELSE 0 END)
		  +
		  (CASE WHEN $4::text IN ('lead','all') THEN
		     (SELECT COUNT(*) FROM lead_events
		       WHERE workspace_id = $1::uuid
		         AND COALESCE(occurred_at, created_at) >= $2 AND COALESCE(occurred_at, created_at) < $3)
		   ELSE 0 END)
	`, q.WorkspaceID, q.Since, q.Until, q.Type).Scan(&c.Conversions)
	if err != nil {
		return c, err
	}

	var built int64
	err = db.Pool.QueryRow(ctx, `
		WITH per_conversion AS (
			SELECT BOOL_OR(t.is_unattributed) AS unattributed, MAX(t.total_touches) AS touches
			  FROM attribution_touches t
			 WHERE `+touchFilter+`
			 GROUP BY t.conversion_type, t.conversion_id
		)
		SELECT COUNT(*),
		       COUNT(*) FILTER (WHERE NOT unattributed),
		       COUNT(*) FILTER (WHERE NOT unattributed AND touches > 1),
		       COUNT(*) FILTER (WHERE unattributed)
		  FROM per_conversion
	`, q.WorkspaceID, q.Since, q.Until, q.Type).Scan(&built, &c.WithPath, &c.MultiTouch, &c.Unattributed)
	if err != nil {
		return c, err
	}
	if c.Conversions > built {
		c.Pending = c.Conversions - built
	}
	c.CoveragePct = coveragePct(c.WithPath, c.Conversions)

	err = db.Pool.QueryRow(ctx, `
		SELECT
		  EXISTS (
		    SELECT 1 FROM analytics_events ae
		     WHERE ae.workspace_id = $1::uuid AND ae.visitor_id IS NOT NULL
		       AND ae.created_at >= $2 AND ae.created_at < $3
		  ) OR EXISTS (
		    SELECT 1 FROM analytics_events ae
		      JOIN links l ON l.short_code = ae.short_code
		     WHERE l.workspace_id = $1::uuid AND ae.workspace_id IS NULL
		       AND ae.visitor_id IS NOT NULL
		       AND ae.created_at >= $2 AND ae.created_at < $3
		  ),
		  (SELECT COUNT(*) FROM visitors v
		    WHERE v.workspace_id = $1::uuid AND v.customer_id IS NOT NULL
		      AND v.last_seen_at >= $2 AND v.first_seen_at < $3)
	`, q.WorkspaceID, q.Since, q.Until).Scan(&c.TrackingScriptSeen, &c.IdentifiedVisitors)
	if err != nil {
		return c, err
	}

	err = db.Pool.QueryRow(ctx, `
		SELECT MAX(last_run_at), MIN(cursor_at), COALESCE(SUM(processed_total), 0)::bigint,
		       STRING_AGG(conversion_type || ': ' || last_error, '; ' ORDER BY conversion_type)
		  FROM attribution_build_state
		 WHERE workspace_id = $1::uuid
		   AND ($2::text = 'all' OR conversion_type = $2::text)
	`, q.WorkspaceID, q.Type).Scan(&c.Builder.LastRunAt, &c.Builder.CursorAt,
		&c.Builder.ProcessedTotal, &c.Builder.LastError)
	if err != nil {
		return c, err
	}
	return c, nil
}

// CSVSafe neutralises spreadsheet formula injection: a cell starting with = + - @ tab
// or carriage return is prefixed with a single quote so Excel/Sheets treat it as text.
// It also looks past leading whitespace, which a spreadsheet may strip on import
// before reading the formula after it. Quoting of commas/quotes/newlines is left to
// encoding/csv.
func CSVSafe(s string) string {
	if s == "" {
		return s
	}
	if t := strings.TrimLeft(s, " \t\r\n"); t != "" {
		switch t[0] {
		case '=', '+', '-', '@':
			return "'" + s
		}
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

// WriteCreditCSV writes credit rows as CSV. Revenue is given in minor units and as a
// decimal amount (2 decimals; zero-decimal currencies are still divided by 100: the
// minor-unit column is authoritative).
func WriteCreditCSV(w io.Writer, model, dimension, currency string, rows []CreditRow) error {
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{"model", "dimension", "key", "label", "conversions", "revenue_minor", "revenue", "currency", "touches"}); err != nil {
		return err
	}
	cur := strings.ToUpper(currency)
	for _, r := range rows {
		rec := []string{
			CSVSafe(model), CSVSafe(dimension), CSVSafe(r.Key), CSVSafe(r.Label),
			strconv.FormatFloat(r.Conversions, 'f', 2, 64),
			strconv.FormatInt(r.RevenueMinor, 10),
			strconv.FormatFloat(float64(r.RevenueMinor)/100, 'f', 2, 64),
			CSVSafe(cur),
			strconv.FormatInt(r.Touches, 10),
		}
		if err := cw.Write(rec); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}
