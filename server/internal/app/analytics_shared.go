package app

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/db"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
)

// Shared Analytics Handler (public, no auth required)

func sharedAnalyticsHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}

	token := strings.TrimPrefix(r.URL.Path, "/api/analytics/share/")
	if token == "" {
		errorResponse(w, "token required", 400)
		return
	}

	var linkID string
	var shortCode string
	var expiresAt *time.Time
	err := db.Pool.QueryRow(r.Context(),
		`SELECT link_id, short_code, expires_at FROM analytics_shares WHERE token = $1 AND (expires_at IS NULL OR expires_at > NOW())`,
		token).Scan(&linkID, &shortCode, &expiresAt)
	if err != nil {
		errorResponse(w, "Invalid or expired token", 404)
		return
	}

	ctx := r.Context()

	// Get link details. A deleted link, or a link in a deleted workspace, ends the
	// share: this query had no deleted_at filter, so the share kept showing a link
	// its owner had removed.
	var title, destination string
	var createdAt time.Time
	var hasPassword bool
	if err := db.Pool.QueryRow(ctx,
		`SELECT COALESCE(l.title, ''), COALESCE(l.destination_url, l.original_url, ''), l.created_at,
		        COALESCE(l.password_hash, '') <> ''
		   FROM links l
		   LEFT JOIN workspaces w ON w.id = l.workspace_id
		  WHERE l.id = $1 AND l.deleted_at IS NULL AND w.deleted_at IS NULL`,
		linkID).Scan(&title, &destination, &createdAt, &hasPassword); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "Invalid or expired token", 404)
			return
		}
		logger.Error("shared analytics: fetch link", zap.String("link_id", linkID), zap.Error(err))
		errorResponse(w, "Failed to load shared analytics", 500)
		return
	}
	// A password-protected link's destination is what the password guards, so a
	// public share must not print it.
	if hasPassword {
		destination = ""
	}

	// Get analytics totals
	var totalClicks, uniqueVisitors int64
	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*), COUNT(DISTINCT ip_address) FROM analytics_events WHERE short_code = $1 AND created_at > NOW() - INTERVAL '30 days'`,
		shortCode).Scan(&totalClicks, &uniqueVisitors); err != nil {
		logger.Error("shared analytics: totals", zap.String("code", shortCode), zap.Error(err))
		errorResponse(w, "Failed to load shared analytics", 500)
		return
	}

	// Get daily data
	type dailyRow struct {
		Date   string `json:"date"`
		Clicks int64  `json:"clicks"`
		Unique int64  `json:"uniqueVisitors"`
	}
	dailyData := []dailyRow{}
	rows, err := db.Pool.Query(ctx,
		`SELECT TO_CHAR(DATE(created_at), 'YYYY-MM-DD') as date, COUNT(*) as clicks, COUNT(DISTINCT ip_address) as unique_visitors
		 FROM analytics_events WHERE short_code = $1 AND created_at > NOW() - INTERVAL '30 days'
		 GROUP BY DATE(created_at) ORDER BY DATE(created_at)`,
		shortCode)
	if err != nil {
		logger.Error("shared analytics: daily", zap.String("code", shortCode), zap.Error(err))
		errorResponse(w, "Failed to load shared analytics", 500)
		return
	}
	for rows.Next() {
		var d dailyRow
		if scanErr := rows.Scan(&d.Date, &d.Clicks, &d.Unique); scanErr != nil {
			rows.Close()
			logger.Error("shared analytics: scan daily", zap.Error(scanErr))
			errorResponse(w, "Failed to load shared analytics", 500)
			return
		}
		dailyData = append(dailyData, d)
	}
	rows.Close()

	// Get countries
	type countryRow struct {
		Name   string  `json:"name"`
		Clicks int64   `json:"clicks"`
		Pct    float64 `json:"pct"`
	}
	countries := []countryRow{}
	rows, err = db.Pool.Query(ctx,
		`SELECT country, COUNT(*) as clicks, ROUND(COUNT(*) * 100.0 / NULLIF((SELECT COUNT(*) FROM analytics_events WHERE short_code = $1 AND created_at > NOW() - INTERVAL '30 days'), 0), 1) as pct
		 FROM analytics_events WHERE short_code = $1 AND created_at > NOW() - INTERVAL '30 days' AND country IS NOT NULL
		 GROUP BY country ORDER BY clicks DESC LIMIT 10`,
		shortCode)
	if err != nil {
		logger.Error("shared analytics: countries", zap.String("code", shortCode), zap.Error(err))
		errorResponse(w, "Failed to load shared analytics", 500)
		return
	}
	for rows.Next() {
		var c countryRow
		var pct *float64
		if scanErr := rows.Scan(&c.Name, &c.Clicks, &pct); scanErr != nil {
			rows.Close()
			logger.Error("shared analytics: scan country", zap.Error(scanErr))
			errorResponse(w, "Failed to load shared analytics", 500)
			return
		}
		if pct != nil {
			c.Pct = *pct
		}
		countries = append(countries, c)
	}
	rows.Close()

	// Get referrers
	type referrerRow struct {
		Name   string  `json:"name"`
		Clicks int64   `json:"clicks"`
		Pct    float64 `json:"pct"`
	}
	referrers := []referrerRow{}
	rows, err = db.Pool.Query(ctx,
		`SELECT `+referrerHostSQL("referer")+` as referrer, COUNT(*) as clicks, ROUND(COUNT(*) * 100.0 / NULLIF((SELECT COUNT(*) FROM analytics_events WHERE short_code = $1 AND created_at > NOW() - INTERVAL '30 days'), 0), 1) as pct
		 FROM analytics_events WHERE short_code = $1 AND created_at > NOW() - INTERVAL '30 days'
		 GROUP BY 1 ORDER BY clicks DESC LIMIT 10`,
		shortCode)
	if err != nil {
		logger.Error("shared analytics: referrers", zap.String("code", shortCode), zap.Error(err))
		errorResponse(w, "Failed to load shared analytics", 500)
		return
	}
	for rows.Next() {
		var ref referrerRow
		var pct *float64
		if scanErr := rows.Scan(&ref.Name, &ref.Clicks, &pct); scanErr != nil {
			rows.Close()
			logger.Error("shared analytics: scan referrer", zap.Error(scanErr))
			errorResponse(w, "Failed to load shared analytics", 500)
			return
		}
		if pct != nil {
			ref.Pct = *pct
		}
		referrers = append(referrers, ref)
	}
	rows.Close()

	payload := map[string]any{
		"link": map[string]any{
			"title":       title,
			"shortCode":   shortCode,
			"shortUrl":    fmt.Sprintf("%s/%s", cfg.BaseURL, shortCode),
			"destination": destination,
			"createdAt":   createdAt.Format(time.RFC3339),
		},
		"analytics": map[string]any{
			"totalClicks":    totalClicks,
			"uniqueVisitors": uniqueVisitors,
			"daily":          dailyData,
			"countries":      countries,
			"referrers":      referrers,
		},
	}
	if expiresAt != nil {
		payload["expiresAt"] = expiresAt.UTC().Format(time.RFC3339)
	}
	jsonResponse(w, payload, 200)
}

// Public stats: /api/stats/{shortCode}
// Returns analytics for links that have public_stats = true, no auth required.

// publicStatsDestination is the destination the public stats page may show.
//
// A password protects the destination, not the click counts, so a protected link
// keeps its public stats but never its URL. Returning it here would let anyone
// holding the short code skip the password.
func publicStatsDestination(destination string, hasPassword bool) string {
	if hasPassword {
		return ""
	}
	return destination
}

func publicStatsHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}

	code := strings.TrimPrefix(r.URL.Path, "/api/stats/")
	if code == "" {
		errorResponse(w, "short code required", 400)
		return
	}

	ctx := r.Context()
	var linkID, title, destination string
	var clickCount int64
	var publicStats, hasPassword bool
	var createdAt time.Time
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	err := db.Pool.QueryRow(dbCtx,
		`SELECT id, COALESCE(title,''), COALESCE(destination_url, original_url), click_count, public_stats, created_at,
		        COALESCE(password_hash, '') <> ''
		 FROM links WHERE short_code = $1 AND deleted_at IS NULL`, code).
		Scan(&linkID, &title, &destination, &clickCount, &publicStats, &createdAt, &hasPassword)
	if err != nil {
		errorResponse(w, "Link not found", 404)
		return
	}
	if !publicStats {
		errorResponse(w, "Stats are not public for this link", 403)
		return
	}
	destination = publicStatsDestination(destination, hasPassword)

	// Get daily clicks for last 30 days.
	//
	// The date is formatted in SQL, because a `date` column cannot be scanned into
	// a Go string. Scan errors are surfaced instead of producing plausible-looking
	// empty data.
	dbCtx2, cancel2 := db.WithTimeout(ctx)
	defer cancel2()
	type dailyRow struct {
		Date   string `json:"date"`
		Clicks int64  `json:"clicks"`
		Unique int64  `json:"uniqueVisitors"`
	}
	daily := []dailyRow{}
	rows, err := db.Pool.Query(dbCtx2,
		`SELECT TO_CHAR(DATE(created_at), 'YYYY-MM-DD') as date, COUNT(*) as clicks, COUNT(DISTINCT ip_address) as unique_visitors
		 FROM analytics_events WHERE short_code = $1 AND created_at > NOW() - INTERVAL '30 days'
		 GROUP BY DATE(created_at) ORDER BY DATE(created_at)`, code)
	if err != nil {
		logger.Error("public stats: daily query", zap.String("code", code), zap.Error(err))
		errorResponse(w, "Failed to load stats", 500)
		return
	}
	for rows.Next() {
		var d dailyRow
		if serr := rows.Scan(&d.Date, &d.Clicks, &d.Unique); serr != nil {
			rows.Close()
			logger.Error("public stats: scan daily", zap.Error(serr))
			errorResponse(w, "Failed to load stats", 500)
			return
		}
		daily = append(daily, d)
	}
	rows.Close()

	// Get top countries
	dbCtx3, cancel3 := db.WithTimeout(ctx)
	defer cancel3()
	type countryRow struct {
		Country string `json:"country"`
		Clicks  int64  `json:"clicks"`
	}
	countries := []countryRow{}
	cRows, err := db.Pool.Query(dbCtx3,
		`SELECT country, COUNT(*) as clicks
		 FROM analytics_events WHERE short_code = $1 AND created_at > NOW() - INTERVAL '30 days' AND country IS NOT NULL
		 GROUP BY country ORDER BY clicks DESC LIMIT 10`, code)
	if err != nil {
		logger.Error("public stats: country query", zap.String("code", code), zap.Error(err))
		errorResponse(w, "Failed to load stats", 500)
		return
	}
	for cRows.Next() {
		var c countryRow
		if serr := cRows.Scan(&c.Country, &c.Clicks); serr != nil {
			cRows.Close()
			logger.Error("public stats: scan country", zap.Error(serr))
			errorResponse(w, "Failed to load stats", 500)
			return
		}
		countries = append(countries, c)
	}
	cRows.Close()

	jsonResponse(w, map[string]any{
		"link": map[string]any{
			"shortCode":   code,
			"shortUrl":    fmt.Sprintf("%s/%s", cfg.BaseURL, code),
			"title":       title,
			"destination": destination,
			"clickCount":  clickCount,
			"createdAt":   createdAt.Format(time.RFC3339),
		},
		"daily":     daily,
		"countries": countries,
	}, 200)
}
