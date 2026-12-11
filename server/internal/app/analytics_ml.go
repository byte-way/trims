package app

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/analytics"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
)

// computeMLInsights produces trend + pattern + device + geo insights from raw data.
func computeMLInsights(daily []DailyClick, devices []map[string]any, countries []map[string]any) map[string]any {
	insights := map[string]any{}

	// Trend analysis using simple linear regression on daily clicks
	if len(daily) >= 3 {
		n := float64(len(daily))
		var sumX, sumY, sumXY, sumX2 float64
		for i, d := range daily {
			x := float64(i)
			y := float64(d.Clicks)
			sumX += x
			sumY += y
			sumXY += x * y
			sumX2 += x * x
		}
		denom := n*sumX2 - sumX*sumX
		if denom != 0 {
			slope := (n*sumXY - sumX*sumY) / denom
			meanY := sumY / n
			direction := "increasing"
			if slope < 0 {
				direction = "decreasing"
			}
			growthRate := float64(0)
			if meanY > 0 {
				growthRate = round2(slope / meanY * 100)
			}
			// R-squared
			intercept := (sumY - slope*sumX) / n
			var ssRes, ssTot float64
			for i, d := range daily {
				predicted := slope*float64(i) + intercept
				ssRes += (float64(d.Clicks) - predicted) * (float64(d.Clicks) - predicted)
				ssTot += (float64(d.Clicks) - meanY) * (float64(d.Clicks) - meanY)
			}
			rSquared := float64(0)
			if ssTot > 0 {
				rSquared = round2(1 - ssRes/ssTot)
			}
			significance := "low"
			if math.Abs(rSquared) > 0.7 {
				significance = "high"
			} else if math.Abs(rSquared) > 0.4 {
				significance = "medium"
			}
			insights["trend"] = map[string]any{
				"direction":              direction,
				"slope":                  round2(slope),
				"growth_rate_percentage": growthRate,
				"r_squared":              rSquared,
				"significance":           significance,
			}
		}
	}

	// Day-of-week patterns
	if len(daily) >= 7 {
		daySums := make(map[string]float64)
		dayCounts := make(map[string]int)
		dayNames := []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
		for _, d := range daily {
			if t, err := time.Parse("2006-01-02", d.Date); err == nil {
				dn := dayNames[t.Weekday()]
				daySums[dn] += float64(d.Clicks)
				dayCounts[dn]++
			}
		}
		dayAvgs := map[string]float64{}
		bestDay, worstDay := "", ""
		var bestAvg, worstAvg float64
		first := true
		var weekdayTotal, weekendTotal float64
		var weekdayCount, weekendCount int
		for _, dn := range dayNames {
			if dayCounts[dn] > 0 {
				avg := round2(daySums[dn] / float64(dayCounts[dn]))
				dayAvgs[dn] = avg
				if first || avg > bestAvg {
					bestDay = dn
					bestAvg = avg
				}
				if first || avg < worstAvg {
					worstDay = dn
					worstAvg = avg
				}
				first = false
				if dn == "Saturday" || dn == "Sunday" {
					weekendTotal += daySums[dn]
					weekendCount += dayCounts[dn]
				} else {
					weekdayTotal += daySums[dn]
					weekdayCount += dayCounts[dn]
				}
			}
		}
		weekdayAvg := float64(0)
		if weekdayCount > 0 {
			weekdayAvg = round2(weekdayTotal / float64(weekdayCount))
		}
		weekendAvg := float64(0)
		if weekendCount > 0 {
			weekendAvg = round2(weekendTotal / float64(weekendCount))
		}
		weekendBoost := float64(0)
		if weekdayAvg > 0 {
			weekendBoost = round2((weekendAvg - weekdayAvg) / weekdayAvg * 100)
		}
		insights["patterns"] = map[string]any{
			"best_day": bestDay, "worst_day": worstDay,
			"day_averages": dayAvgs,
			"weekday_vs_weekend": map[string]any{
				"weekday_avg":   weekdayAvg,
				"weekend_avg":   weekendAvg,
				"weekend_boost": weekendBoost,
			},
		}
	}

	// Device insights
	if len(devices) > 0 {
		dominant := ""
		var mobileCount, totalCount int
		for _, d := range devices {
			cnt := toInt(d["count"])
			totalCount += cnt
			name := fmt.Sprintf("%v", d["name"])
			if dominant == "" {
				dominant = name
			}
			if strings.EqualFold(name, "mobile") {
				mobileCount = cnt
			}
		}
		mobilePct := float64(0)
		if totalCount > 0 {
			mobilePct = round2(float64(mobileCount) * 100 / float64(totalCount))
		}
		diversity := round2(1 - 1/float64(len(devices)+1))
		insights["device_insights"] = map[string]any{
			"dominant_device":   dominant,
			"diversity_score":   diversity,
			"device_count":      len(devices),
			"mobile_percentage": mobilePct,
		}
	}

	// Geographic insights
	if len(countries) > 0 {
		topCountry := fmt.Sprintf("%v", countries[0]["country"])
		var top3Sum, grandTotal float64
		for i, c := range countries {
			cnt := float64(toInt(c["count"]))
			grandTotal += cnt
			if i < 3 {
				top3Sum += cnt
			}
		}
		top3Conc := float64(0)
		if grandTotal > 0 {
			top3Conc = round2(top3Sum / grandTotal * 100)
		}
		diversity := "low"
		if len(countries) > 10 {
			diversity = "high"
		} else if len(countries) > 5 {
			diversity = "medium"
		}
		insights["geographic_insights"] = map[string]any{
			"total_countries":      len(countries),
			"top_country":          topCountry,
			"top_3_concentration":  top3Conc,
			"geographic_diversity": diversity,
		}
	}

	return insights
}

func analyticsMLHandler(w http.ResponseWriter, r *http.Request, shortCode string) {
	if verifyOwnership(w, r, shortCode) == "" {
		return
	}
	ctx := r.Context()
	features, err := analytics.GetLatestMLFeatures(ctx, shortCode)
	if err != nil {
		if errors.Is(err, analytics.ErrMLFeaturesNotComputed) {
			// Check the actual click count to give a helpful message. The error is
			// checked, so a failed count does not report "this link has 0 clicks so
			// far".
			var humanClicks int
			if cErr := db.Pool.QueryRow(ctx,
				`SELECT COUNT(*) FROM analytics_events WHERE short_code=$1 AND is_bot=false`, shortCode).Scan(&humanClicks); cErr != nil {
				logger.Error("ml insights: human click count", zap.String("code", shortCode), zap.Error(cErr))
				errorResponse(w, "Failed to load insights", 500)
				return
			}

			if humanClicks < 3 {
				jsonResponse(w, map[string]any{
					"status":          "insufficient_data",
					"message":         fmt.Sprintf("ML features require at least 3 human clicks. This link has %d so far.", humanClicks),
					"current_clicks":  humanClicks,
					"required_clicks": 3,
				}, 200)
			} else {
				jsonResponse(w, map[string]any{
					"status":  "pending",
					"message": "ML features are being computed. Check back in a few minutes.",
				}, 200)
			}
			return
		}
		errorResponse(w, "Database error", 500)
		return
	}
	jsonResponse(w, features, 200)
}

func analyticsForecastHandler(w http.ResponseWriter, r *http.Request, shortCode string) {
	if verifyOwnership(w, r, shortCode) == "" {
		return
	}
	ctx := r.Context()

	forecastDays := 7
	if d := r.URL.Query().Get("days"); d != "" {
		if v, e := strconv.Atoi(d); e == nil && v > 0 && v <= 30 {
			forecastDays = v
		}
	}

	// Build daily series from last 90 days
	rows, err := db.Pool.Query(ctx,
		`SELECT DATE(created_at)::text, COUNT(*)
		 FROM analytics_events
		 WHERE short_code = $1 AND created_at >= NOW() - INTERVAL '90 days'
		 GROUP BY DATE(created_at) ORDER BY DATE(created_at)`, shortCode)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()

	var series []float64
	for rows.Next() {
		var d string
		var cnt int
		if rows.Scan(&d, &cnt) == nil {
			series = append(series, float64(cnt))
		}
	}

	forecast := analytics.Forecast(series, forecastDays)
	trend := analytics.LinearRegression(series)

	jsonResponse(w, map[string]any{
		"forecast":      forecast,
		"trend":         trend,
		"series_length": len(series),
	}, 200)
}

// Alerts Handler (GET/POST/PATCH)

func analyticsAlertsHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	sub := strings.TrimPrefix(r.URL.Path, "/api/analytics/alerts")
	sub = strings.TrimPrefix(sub, "/")

	switch r.Method {
	case http.MethodGet:
		// GET /api/analytics/alerts/:shortCode
		if sub == "" {
			errorResponse(w, "Short code required", 400)
			return
		}
		if verifyOwnership(w, r, sub) == "" {
			return
		}
		rows, err := db.Pool.Query(ctx,
			`SELECT id, alert_type, message, is_read, severity, created_at
			 FROM click_alerts WHERE short_code=$1
			 ORDER BY created_at DESC LIMIT 50`, sub)
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
		defer rows.Close()
		alerts := []map[string]any{}
		for rows.Next() {
			var id, alertType, message string
			var isRead bool
			var severity *string
			var createdAt time.Time
			if rows.Scan(&id, &alertType, &message, &isRead, &severity, &createdAt) == nil {
				a := map[string]any{
					"id": id, "alert_type": alertType, "message": message,
					"is_read": isRead, "created_at": createdAt.UTC().Format(time.RFC3339),
				}
				if severity != nil {
					a["severity"] = *severity
				}
				alerts = append(alerts, a)
			}
		}
		jsonResponse(w, map[string]any{"alerts": alerts}, 200)

	case http.MethodPatch:
		// PATCH /api/analytics/alerts/:id, mark as read
		if sub == "" {
			errorResponse(w, "Alert ID required", 400)
			return
		}
		// Verify the alert belongs to a link owned by this user
		var owner string
		err := db.Pool.QueryRow(ctx,
			`SELECT COALESCE(l.user_id::text, '') FROM click_alerts a
			 JOIN links l ON l.short_code = a.short_code
			 WHERE a.id = $1`, sub).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "Alert not found", 404)
			return
		}
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
		if owner != userID {
			errorResponse(w, "Unauthorized", 403)
			return
		}
		_, err = db.Pool.Exec(ctx, `UPDATE click_alerts SET is_read = TRUE, updated_at = NOW() WHERE id = $1`, sub)
		if err != nil {
			errorResponse(w, "Failed to update alert", 500)
			return
		}
		jsonResponse(w, map[string]any{"success": true}, 200)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}
