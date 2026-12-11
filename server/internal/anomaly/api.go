package anomaly

import (
	"context"
	"errors"
	"time"

	"github.com/byte-way/trims/server/internal/db"
)

// Anomaly is one detected movement, as served to the dashboard.
type Anomaly struct {
	ID           string    `json:"id"`
	Metric       string    `json:"metric"`
	ObservedOn   string    `json:"observedOn"`
	Direction    string    `json:"direction"`
	Actual       float64   `json:"actual"`
	Expected     float64   `json:"expected"`
	Score        float64   `json:"score"`
	Severity     string    `json:"severity"`
	Summary      string    `json:"summary"`
	Currency     string    `json:"currency,omitempty"`
	Acknowledged bool      `json:"acknowledged"`
	CreatedAt    time.Time `json:"createdAt"`
}

// Detector status values for the list endpoint.
const (
	StatusOK               = "ok"
	StatusInsufficientData = "insufficient_data"
	StatusNoData           = "no_data"
)

// DetectorStatus tells the UI whether "no anomalies" means anything.
type DetectorStatus struct {
	// Status is ok | insufficient_data | no_data.
	Status string `json:"status"`
	// HistoryDays is days from the first click/sale to yesterday (workspace timezone);
	// 0 when there is no data.
	HistoryDays int `json:"historyDays"`
	// MinHistoryDays is the threshold for "ok".
	MinHistoryDays int `json:"minHistoryDays"`
	// LastScannedOn is the last day the detector evaluated, YYYY-MM-DD, or "".
	LastScannedOn string `json:"lastScannedOn"`
	// Timezone used for daily buckets.
	Timezone string `json:"timezone"`
}

// statusFor is pure for testing.
func statusFor(hasData bool, history int) string {
	if !hasData {
		return StatusNoData
	}
	if history < minHistoryDays {
		return StatusInsufficientData
	}
	return StatusOK
}

// Status computes the detector status for a workspace.
func Status(ctx context.Context, workspaceID string, now time.Time) (DetectorStatus, error) {
	st := DetectorStatus{Status: StatusNoData, MinHistoryDays: minHistoryDays}
	if db.Pool == nil {
		return st, errors.New("database unavailable")
	}
	loc, tzName := workspaceLocation(ctx, workspaceID)
	st.Timezone = tzName
	state, err := loadState(ctx, workspaceID)
	if err != nil {
		return st, err
	}
	if state.lastScanned != nil {
		st.LastScannedOn = state.lastScanned.Format(dayLayout)
	}
	first, err := firstActivity(ctx, workspaceID, state.firstActivity)
	if err != nil {
		return st, err
	}
	if first != nil {
		yesterday := civil(now, loc).AddDate(0, 0, -1)
		st.HistoryDays = historyDays(civil(*first, loc), yesterday)
		if st.HistoryDays < 0 {
			st.HistoryDays = 0
		}
	}
	st.Status = statusFor(first != nil, st.HistoryDays)
	return st, nil
}

// ListCutoff returns the earliest observed_on date (YYYY-MM-DD) included for a
// `days` window ending today in loc. Pure.
func ListCutoff(now time.Time, loc *time.Location, days int) string {
	if loc == nil {
		loc = time.UTC
	}
	return civil(now, loc).AddDate(0, 0, -days).Format(dayLayout)
}

// List returns a workspace's anomalies observed within the last `days` days
// (workspace timezone; default 30, max 365), unacknowledged first, newest first.
func List(ctx context.Context, workspaceID string, includeAcknowledged bool, limit, days int) ([]Anomaly, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if days <= 0 {
		days = 30
	}
	if days > 365 {
		days = 365
	}
	loc, _ := workspaceLocation(ctx, workspaceID)
	cutoff := ListCutoff(time.Now(), loc, days)

	q := `
		SELECT id::text, metric, observed_on::text, direction,
		       actual::float8, expected::float8, score::float8,
		       severity, summary, COALESCE(currency, ''), acknowledged_at IS NOT NULL, created_at
		  FROM anomalies
		 WHERE workspace_id = $1::uuid
		   AND observed_on >= $3::date`
	if !includeAcknowledged {
		q += ` AND acknowledged_at IS NULL`
	}
	q += ` ORDER BY (acknowledged_at IS NOT NULL), observed_on DESC,
	        CASE severity WHEN 'critical' THEN 0 WHEN 'warning' THEN 1 ELSE 2 END
	        LIMIT $2`

	rows, err := db.Pool.Query(ctx, q, workspaceID, limit, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Anomaly{}
	for rows.Next() {
		var a Anomaly
		if err := rows.Scan(&a.ID, &a.Metric, &a.ObservedOn, &a.Direction,
			&a.Actual, &a.Expected, &a.Score, &a.Severity, &a.Summary, &a.Currency,
			&a.Acknowledged, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ErrNotFound is returned by Acknowledge when no open anomaly matches.
var ErrNotFound = errors.New("anomaly not found")

// Acknowledge dismisses one anomaly, scoped to the workspace in the WHERE clause.
func Acknowledge(ctx context.Context, workspaceID, id string) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	tag, err := db.Pool.Exec(ctx,
		`UPDATE anomalies SET acknowledged_at = NOW()
		  WHERE id::text = $1 AND workspace_id = $2::uuid AND acknowledged_at IS NULL`,
		id, workspaceID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// OpenCount is the badge number for the dashboard (unacknowledged, all time).
func OpenCount(ctx context.Context, workspaceID string) (int64, error) {
	if db.Pool == nil {
		return 0, errors.New("database unavailable")
	}
	var n int64
	err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM anomalies WHERE workspace_id = $1::uuid AND acknowledged_at IS NULL`,
		workspaceID).Scan(&n)
	return n, err
}
