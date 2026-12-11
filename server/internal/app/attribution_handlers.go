package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/anomaly"
	"github.com/byte-way/trims/server/internal/attribution"
	"github.com/byte-way/trims/server/internal/auth"
)

// Multi-touch attribution, cohorts and anomaly endpoints.
//
// Common query params (report endpoints):
//   workspace (required), days (1..365, default 30), tz (IANA; default = workspace
//   effective timezone), type (sale|lead|all, default sale), currency (ISO code;
//   default = the window's largest-revenue currency).
//
// GET   /api/attribution: credit breakdown (model, dimension, limit)
// GET   /api/attribution/models: model + dimension catalogue
// GET   /api/attribution/compare: every model side by side (dimension)
// GET   /api/attribution/journeys: real conversion paths (limit)
// GET   /api/attribution/cohorts: revenue retention (months)
// GET   /api/attribution/ltv: lifetime value by first-touch source (limit)
// GET   /api/attribution/coverage: attribution health + builder state
// GET   /api/attribution/export: credit breakdown as CSV
// GET   /api/attribution/settings: lookback / half-life / timezone
// PUT   /api/attribution/settings: update (workspace admin+)
// GET   /api/anomalies: detected movements + detector status (days, all, limit)
// POST  /api/anomalies/:id/ack, dismiss one (editor+)
//
// Every failure is a JSON error from errorResponse (status + message), never an empty
// success payload.

// attributionScope authenticates and resolves the workspace for every handler here.
// Returns "" when the request has already been answered.
func attributionScope(w http.ResponseWriter, r *http.Request) (string, string) {
	if !requireDB(w) {
		return "", ""
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return "", ""
	}
	workspaceID := strings.TrimSpace(r.URL.Query().Get("workspace"))
	if workspaceID == "" {
		errorResponse(w, "workspace parameter required", 400)
		return "", ""
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return "", ""
	}
	return workspaceID, userID
}

// attributionReq is the parsed common parameter set.
type attributionReq struct {
	query             attribution.Query
	days              int
	tzName            string
	requestedCurrency string
	settings          attribution.Settings
}

// attributionRequestTZ picks ?tz= when valid, else the fallback, else UTC.
func attributionRequestTZ(raw, fallback string) (*time.Location, string) {
	if _, ok := attribution.LoadTimezone(raw); ok {
		return attribution.ParseTimezone(raw)
	}
	return attribution.ParseTimezone(fallback)
}

// parseAttributionReq reads the common params. Settings come from the database, so
// an error here is a 500.
func parseAttributionReq(r *http.Request, workspaceID string) (attributionReq, error) {
	settings, err := attribution.GetSettings(r.Context(), workspaceID)
	if err != nil {
		return attributionReq{}, err
	}
	qs := r.URL.Query()
	days, _ := strconv.Atoi(qs.Get("days"))
	days = attribution.ClampDays(days, 30, 365)
	loc, tzName := attributionRequestTZ(qs.Get("tz"), settings.EffectiveTimezone)
	since, until := attribution.Window(days, loc, time.Now())
	return attributionReq{
		query: attribution.Query{
			WorkspaceID:  workspaceID,
			Since:        since,
			Until:        until,
			Type:         attribution.NormalizeType(qs.Get("type")),
			HalfLifeDays: float64(settings.HalfLifeDays),
			Timezone:     tzName,
		},
		days:              days,
		tzName:            tzName,
		requestedCurrency: attribution.NormalizeCurrency(qs.Get("currency")),
		settings:          settings,
	}, nil
}

// windowFields are echoed on every windowed response.
func (a attributionReq) windowFields(out map[string]any) map[string]any {
	out["type"] = a.query.Type
	out["days"] = a.days
	out["timezone"] = a.tzName
	out["since"] = a.query.Since
	out["until"] = a.query.Until
	return out
}

func currencyFields(out map[string]any, c attribution.CurrencyInfo) map[string]any {
	out["currency"] = c.Currency
	out["currencies"] = c.Currencies
	out["mixedCurrency"] = c.MixedCurrency
	return out
}

func attributionDBError(w http.ResponseWriter, what string, err error) {
	logger.Warn("attribution "+what, zap.Error(err))
	errorResponse(w, "Could not load "+what+": database error", 500)
}

// attributionHandler serves /api/attribution and its sub-paths.
func attributionHandler(w http.ResponseWriter, r *http.Request) {
	tail := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/attribution"), "/")

	// The model catalogue needs no workspace.
	if tail == "models" {
		if r.Method != http.MethodGet {
			errorResponse(w, "Method not allowed", 405)
			return
		}
		if userID, _ := r.Context().Value(auth.UserIDKey).(string); userID == "" {
			errorResponse(w, "Unauthorized", 401)
			return
		}
		jsonResponse(w, map[string]any{
			"models":     attribution.Models(),
			"dimensions": attribution.Dimensions(),
		}, 200)
		return
	}

	switch tail {
	case "", "compare", "journeys", "cohorts", "ltv", "coverage", "export", "settings":
	default:
		errorResponse(w, "Not found", 404)
		return
	}
	if tail == "settings" {
		if r.Method != http.MethodGet && r.Method != http.MethodPut {
			errorResponse(w, "Method not allowed", 405)
			return
		}
	} else if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}

	workspaceID, userID := attributionScope(w, r)
	if workspaceID == "" {
		return
	}
	if tail == "settings" {
		attributionSettingsHandler(w, r, workspaceID, userID)
		return
	}

	ctx := r.Context()
	req, err := parseAttributionReq(r, workspaceID)
	if err != nil {
		attributionDBError(w, "attribution settings", err)
		return
	}
	qs := r.URL.Query()
	dimension := attribution.NormalizeDimension(qs.Get("dimension"))

	resolveCurrency := func(since, until time.Time) (attribution.CurrencyInfo, bool) {
		info, err := attribution.ResolveCurrency(ctx, workspaceID, since, until, req.requestedCurrency)
		if err != nil {
			attributionDBError(w, "currencies", err)
			return info, false
		}
		req.query.Currency = info.Currency
		return info, true
	}

	switch tail {
	case "":
		model := attribution.NormalizeModel(qs.Get("model"))
		limit, _ := strconv.Atoi(qs.Get("limit"))
		if limit <= 0 || limit > 200 {
			limit = 50
		}
		cur, ok := resolveCurrency(req.query.Since, req.query.Until)
		if !ok {
			return
		}
		rows, err := attribution.Credit(ctx, req.query, model, dimension, limit)
		if err != nil {
			attributionDBError(w, "attribution credit", err)
			return
		}
		totals, err := attribution.CreditTotals(ctx, req.query, model)
		if err != nil {
			attributionDBError(w, "attribution totals", err)
			return
		}
		summary, err := attribution.Summarize(ctx, req.query)
		if err != nil {
			attributionDBError(w, "attribution summary", err)
			return
		}
		out := map[string]any{
			"model":        model,
			"dimension":    dimension,
			"halfLifeDays": req.settings.HalfLifeDays,
			"rows":         rows,
			"totals":       totals,
			"summary":      summary,
		}
		jsonResponse(w, currencyFields(req.windowFields(out), cur), 200)

	case "compare":
		cur, ok := resolveCurrency(req.query.Since, req.query.Until)
		if !ok {
			return
		}
		totals, err := attribution.CompareModels(ctx, req.query, dimension)
		if err != nil {
			attributionDBError(w, "model comparison", err)
			return
		}
		out := map[string]any{
			"dimension":    dimension,
			"halfLifeDays": req.settings.HalfLifeDays,
			"models":       totals,
		}
		jsonResponse(w, currencyFields(req.windowFields(out), cur), 200)

	case "journeys":
		limit, _ := strconv.Atoi(qs.Get("limit"))
		// Journeys show each conversion's own currency; ?currency= only filters.
		req.query.Currency = req.requestedCurrency
		journeys, err := attribution.Journeys(ctx, req.query, limit)
		if err != nil {
			attributionDBError(w, "journeys", err)
			return
		}
		out := map[string]any{"journeys": journeys, "currency": req.requestedCurrency}
		jsonResponse(w, req.windowFields(out), 200)

	case "cohorts":
		months, _ := strconv.Atoi(qs.Get("months"))
		if months <= 0 || months > 24 {
			months = 12
		}
		req.query.Since = attribution.CohortSince(months, time.Now())
		cur, ok := resolveCurrency(req.query.Since, time.Now().Add(24*time.Hour))
		if !ok {
			return
		}
		cohorts, err := attribution.Cohorts(ctx, req.query)
		if err != nil {
			attributionDBError(w, "cohorts", err)
			return
		}
		out := map[string]any{
			"cohorts":  cohorts,
			"months":   months,
			"timezone": req.tzName,
			"type":     attribution.TypeSale,
		}
		jsonResponse(w, currencyFields(out, cur), 200)

	case "ltv":
		limit, _ := strconv.Atoi(qs.Get("limit"))
		// Lifetime value is all-time; currency is picked over all history.
		cur, ok := resolveCurrency(time.Unix(0, 0).UTC(), time.Now().Add(24*time.Hour))
		if !ok {
			return
		}
		ltv, err := attribution.LTVBySource(ctx, req.query, limit)
		if err != nil {
			attributionDBError(w, "lifetime value", err)
			return
		}
		out := map[string]any{"sources": ltv, "type": req.query.Type}
		jsonResponse(w, currencyFields(out, cur), 200)

	case "coverage":
		cov, err := attribution.GetCoverage(ctx, req.query)
		if err != nil {
			attributionDBError(w, "attribution coverage", err)
			return
		}
		out := map[string]any{
			"conversions":        cov.Conversions,
			"withPath":           cov.WithPath,
			"multiTouch":         cov.MultiTouch,
			"unattributed":       cov.Unattributed,
			"pending":            cov.Pending,
			"coveragePct":        cov.CoveragePct,
			"trackingScriptSeen": cov.TrackingScriptSeen,
			"identifiedVisitors": cov.IdentifiedVisitors,
			"builder":            cov.Builder,
		}
		jsonResponse(w, req.windowFields(out), 200)

	case "export":
		model := attribution.NormalizeModel(qs.Get("model"))
		if _, ok := resolveCurrency(req.query.Since, req.query.Until); !ok {
			return
		}
		rows, err := attribution.Credit(ctx, req.query, model, dimension, 5000)
		if err != nil {
			attributionDBError(w, "attribution export", err)
			return
		}
		// Render fully before writing headers so a failure can still be a JSON error.
		var buf bytes.Buffer
		if err := attribution.WriteCreditCSV(&buf, model, dimension, req.query.Currency, rows); err != nil {
			logger.Warn("attribution export csv", zap.Error(err))
			errorResponse(w, "Could not render export", 500)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+attributionExportFilename(model, dimension, req.query.Type, time.Now())+`"`)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(200)
		_, _ = w.Write(buf.Bytes())
	}
}

// attributionExportFilename builds a safe download name from normalised (allowlisted)
// values only.
func attributionExportFilename(model, dimension, kind string, now time.Time) string {
	return "attribution-" + model + "-" + dimension + "-" + kind + "-" + now.UTC().Format("2006-01-02") + ".csv"
}

// attributionSettingsBody is the PUT payload; omitted fields keep their current value.
type attributionSettingsBody struct {
	LookbackDays *int    `json:"lookbackDays"`
	HalfLifeDays *int    `json:"halfLifeDays"`
	Timezone     *string `json:"timezone"`
}

func attributionSettingsHandler(w http.ResponseWriter, r *http.Request, workspaceID, userID string) {
	ctx := r.Context()
	current, err := attribution.GetSettings(ctx, workspaceID)
	if err != nil {
		attributionDBError(w, "attribution settings", err)
		return
	}
	if r.Method == http.MethodGet {
		jsonResponse(w, attributionSettingsPayload(current), 200)
		return
	}

	if !requireWorkspaceRoleAtLeast(w, r, workspaceID, userID, "admin") {
		return
	}
	var body attributionSettingsBody
	dec := json.NewDecoder(io.LimitReader(r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	lookback, halfLife, tz := current.LookbackDays, current.HalfLifeDays, current.Timezone
	if body.LookbackDays != nil {
		lookback = *body.LookbackDays
	}
	if body.HalfLifeDays != nil {
		halfLife = *body.HalfLifeDays
	}
	if body.Timezone != nil {
		tz = strings.TrimSpace(*body.Timezone)
	}
	if err := attribution.ValidateSettings(lookback, halfLife, tz); err != nil {
		errorResponse(w, err.Error(), 400)
		return
	}
	saved, err := attribution.SaveSettings(ctx, workspaceID, userID, lookback, halfLife, tz)
	if err != nil {
		attributionDBError(w, "attribution settings", err)
		return
	}
	jsonResponse(w, attributionSettingsPayload(saved), 200)
}

func attributionSettingsPayload(s attribution.Settings) map[string]any {
	return map[string]any{
		"settings": s,
		"limits": map[string]any{
			"lookbackDays": map[string]int{"min": attribution.MinLookbackDays, "max": attribution.MaxLookbackDays, "default": attribution.DefaultLookbackDays},
			"halfLifeDays": map[string]int{"min": attribution.MinHalfLifeDays, "max": attribution.MaxHalfLifeDays, "default": attribution.DefaultHalfLifeDays},
		},
	}
}

// anomaliesHandler serves GET /api/anomalies and POST /api/anomalies/:id/ack.
func anomaliesHandler(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID := attributionScope(w, r)
	if workspaceID == "" {
		return
	}
	ctx := r.Context()
	tail := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/anomalies"), "/")

	if tail == "" {
		if r.Method != http.MethodGet {
			errorResponse(w, "Method not allowed", 405)
			return
		}
		qs := r.URL.Query()
		includeAck := qs.Get("all") == "true"
		limit, _ := strconv.Atoi(qs.Get("limit"))
		days, _ := strconv.Atoi(qs.Get("days"))
		days = attribution.ClampDays(days, 30, 365)
		list, err := anomaly.List(ctx, workspaceID, includeAck, limit, days)
		if err != nil {
			logger.Warn("anomaly list", zap.Error(err))
			errorResponse(w, "Could not load anomalies: database error", 500)
			return
		}
		open, err := anomaly.OpenCount(ctx, workspaceID)
		if err != nil {
			logger.Warn("anomaly open count", zap.Error(err))
			errorResponse(w, "Could not load anomalies: database error", 500)
			return
		}
		st, err := anomaly.Status(ctx, workspaceID, time.Now())
		if err != nil {
			logger.Warn("anomaly status", zap.Error(err))
			errorResponse(w, "Could not load anomaly status: database error", 500)
			return
		}
		jsonResponse(w, map[string]any{
			"anomalies":      list,
			"openCount":      open,
			"status":         st.Status,
			"historyDays":    st.HistoryDays,
			"minHistoryDays": st.MinHistoryDays,
			"lastScannedOn":  st.LastScannedOn,
			"timezone":       st.Timezone,
			"days":           days,
		}, 200)
		return
	}

	parts := strings.Split(tail, "/")
	if len(parts) == 2 && parts[1] == "ack" {
		if r.Method != http.MethodPost {
			errorResponse(w, "Method not allowed", 405)
			return
		}
		// Viewers/clients are read-only: acknowledging changes shared state.
		if !requireWorkspaceRoleAtLeast(w, r, workspaceID, userID, "editor") {
			return
		}
		if err := anomaly.Acknowledge(ctx, workspaceID, parts[0]); err != nil {
			if errors.Is(err, anomaly.ErrNotFound) {
				errorResponse(w, "Anomaly not found or already acknowledged", 404)
				return
			}
			logger.Warn("anomaly ack", zap.Error(err))
			errorResponse(w, "Could not acknowledge anomaly: database error", 500)
			return
		}
		jsonResponse(w, map[string]any{"success": true}, 200)
		return
	}
	errorResponse(w, "Not found", 404)
}
