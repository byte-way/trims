package app

import (
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
	"go.uber.org/zap"
)

// analyticsExportHandler exports analytics data as CSV or JSON.
func analyticsExportHandler(w http.ResponseWriter, r *http.Request) {
	// requireDB: a nil pool returns 503 instead of panicking.
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	format := r.URL.Query().Get("format")
	if format != "csv" {
		format = "json"
	}
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	// Scope: ?alias= (or legacy ?shortCode=) exports one link; without it the
	// export covers every link the caller can access in ?workspace= (or their
	// own links when no workspace is given). resolveUserCodes performs the
	// creator-or-workspace-member authorization used by every analytics route.
	q := r.URL.Query()
	if q.Get("alias") == "" && q.Get("shortCode") != "" {
		r = r.Clone(ctx)
		q.Set("alias", q.Get("shortCode"))
		r.URL.RawQuery = q.Encode()
	}
	codes, err := resolveUserCodes(ctx, userID, r)
	if err != nil {
		if err.Error() == "not_found" {
			errorResponse(w, "Link not found or unauthorized", 404)
			return
		}
		logger.Error("analytics export: resolve scope", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	// /api/analytics-export is gated on ?workspace=; an exported link of another
	// workspace must pay for the export itself.
	if plan, pErr := analyticsRequestPlan(ctx, r, userID, ""); pErr != nil || !saas.HasFeature(plan, saas.FeatureAdvancedAnalytics) {
		saas.WriteUpgradeRequired(w, saas.FeatureAdvancedAnalytics, "Advanced analytics are available on the Pro plan.")
		return
	}

	// Same plan history clamp, filters and bot exclusion as the summary.
	hw := analyticsWindowFromRequest(ctx, r, userID)
	w.Header().Set("X-Trims-Period-Days", strconv.Itoa(hw.Days))
	if hw.Limited {
		w.Header().Set("X-Trims-History-Limited", "1")
	}

	type CE struct {
		Ts, SC, Alias, Country, City, Device, Browser, OS, Ref string
	}
	list := []CE{}
	truncated := false
	if len(codes) > 0 {
		scope := buildAnalyticsScope(codes, hw.Since, r)
		args := append(append([]any{}, scope.Args...), maxExportAnalyticsRows+1)
		exportCtx, cancel := context.WithTimeout(ctx, userExportTimeout)
		defer cancel()
		// Distinct on (ae.id): the scope joins tags/campaigns, which can repeat
		// an event row.
		rows, qErr := db.Pool.Query(exportCtx, fmt.Sprintf(
			`SELECT ts, sc, slug, country, city, device, browser, os, ref FROM (
			   SELECT DISTINCT ON (ae.id) ae.created_at AS ts, ae.short_code AS sc,
			          COALESCE(l.alias, ae.short_code) AS slug,
			          COALESCE(ae.country,'') AS country, COALESCE(ae.city,'') AS city,
			          COALESCE(ae.device,'') AS device, COALESCE(ae.browser,'') AS browser,
			          COALESCE(ae.os,'') AS os, COALESCE(ae.referer,'') AS ref
			     FROM %s WHERE %s
			 ) e ORDER BY ts DESC LIMIT $%d`, scope.From, scope.Where, len(args)), args...)
		if qErr != nil {
			logger.Error("analytics export query", zap.Error(qErr))
			errorResponse(w, "Database error", 500)
			return
		}
		for rows.Next() {
			var c CE
			var ts time.Time
			if rows.Scan(&ts, &c.SC, &c.Alias, &c.Country, &c.City, &c.Device, &c.Browser, &c.OS, &c.Ref) == nil {
				c.Ts = ts.UTC().Format(time.RFC3339)
				list = append(list, c)
			}
		}
		rows.Close()
		if len(list) > maxExportAnalyticsRows {
			list = list[:maxExportAnalyticsRows]
			truncated = true
		}
	}
	if truncated {
		w.Header().Set("X-Trims-Truncated", "1")
	}

	if format == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=analytics.csv")
		cw := csv.NewWriter(w)
		cw.Write([]string{"Timestamp", "ShortCode", "Country", "City", "Device", "Browser", "OS", "Referer", "Alias"})
		for _, c := range list {
			cw.Write([]string{
				sanitizeCSVField(c.Ts), sanitizeCSVField(c.SC),
				sanitizeCSVField(c.Country), sanitizeCSVField(c.City),
				sanitizeCSVField(c.Device), sanitizeCSVField(c.Browser),
				sanitizeCSVField(c.OS), sanitizeCSVField(c.Ref), sanitizeCSVField(c.Alias),
			})
		}
		if truncated {
			cw.Write([]string{fmt.Sprintf("# Truncated: only the most recent %d clicks are included. Narrow the date range or filters to export the rest.", maxExportAnalyticsRows)})
		}
		cw.Flush()
		return
	}

	jList := make([]map[string]string, len(list))
	for i, c := range list {
		jList[i] = map[string]string{
			"timestamp": c.Ts, "shortCode": c.SC, "alias": c.Alias, "country": c.Country,
			"city": c.City, "device": c.Device, "browser": c.Browser,
			"os": c.OS, "referer": c.Ref,
		}
	}
	resp := map[string]any{"clicks": jList, "total": len(jList), "truncated": truncated}
	for k, v := range hw.meta() {
		resp[k] = v
	}
	jsonResponse(w, resp, 200)
}
