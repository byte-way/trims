package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/analytics"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
)

// errReportCampaignGone means a report names a campaign that is deleted or belongs to
// another workspace. Reporting on the whole workspace instead would hand a client a
// report about links it was never meant to see, so callers refuse.
var errReportCampaignGone = errors.New("report campaign not found in workspace")

// reportShortCodes returns the short codes a report covers: its campaign's links when
// parameters.campaign_id is set, otherwise the whole workspace, so one workspace can
// hold a report per client.
func reportShortCodes(ctx context.Context, workspaceID string, params map[string]any) ([]string, error) {
	campaignID, _ := params["campaign_id"].(string)
	campaignID = strings.TrimSpace(campaignID)
	if campaignID == "" {
		return workspaceShortCodes(ctx, workspaceID)
	}
	if !looksLikeUUID(campaignID) {
		return nil, errReportCampaignGone
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var ok bool
	if err := db.Pool.QueryRow(dbCtx,
		`SELECT EXISTS(SELECT 1 FROM campaigns WHERE id = $1 AND workspace_id = $2 AND deleted_at IS NULL)`,
		campaignID, workspaceID).Scan(&ok); err != nil {
		return nil, err
	}
	if !ok {
		return nil, errReportCampaignGone
	}
	rows, err := db.Pool.Query(dbCtx, `
		SELECT DISTINCT l.short_code FROM campaign_links cl
		  JOIN links l ON l.id = cl.link_id AND l.deleted_at IS NULL AND l.workspace_id = $2
		 WHERE cl.campaign_id = $1 LIMIT $3`, campaignID, workspaceID, maxWorkspaceShortCodes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	codes := []string{}
	for rows.Next() {
		var sc string
		if err := rows.Scan(&sc); err != nil {
			return nil, err
		}
		codes = append(codes, sc)
	}
	return codes, rows.Err()
}

func reportsHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	workspaceID := r.URL.Query().Get("workspace")
	if workspaceID == "" && r.Method == http.MethodPost {
		var req struct {
			WorkspaceID string         `json:"workspace_id"`
			Name        string         `json:"name"`
			ReportType  string         `json:"report_type"`
			Format      string         `json:"format"`
			Parameters  map[string]any `json:"parameters"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		if req.WorkspaceID == "" {
			errorResponse(w, "workspace_id required", 400)
			return
		}
		if !requireWorkspaceAccess(w, r, req.WorkspaceID, userID) {
			return
		}
		// Reports are a paid analytics feature: free users get an upgrade prompt
		// (surfaced as the global upgrade modal on the client) instead of a report.
		// The gate is the report workspace's plan. It read the caller's best plan
		// anywhere, so a member of any paid workspace could make reports in a free
		// one.
		if plan, _ := saas.GetWorkspacePlan(ctx, req.WorkspaceID); !saas.HasFeature(plan, saas.FeatureAdvancedAnalytics) {
			saas.WriteUpgradeRequired(w, saas.FeatureAdvancedAnalytics, "Reports are available on the Pro plan.")
			return
		}
		// Recipients are validated and capped. Any editor could store an unlimited
		// list of arbitrary addresses, and the server mailed each one now and again
		// on every schedule tick.
		if raw, present := req.Parameters["email"]; present && raw != nil {
			em, isString := raw.(string)
			if !isString {
				errorResponse(w, "parameters.email must be a comma-separated list of email addresses", 400)
				return
			}
			recipients, rerr := normalizeReportRecipients(em)
			if rerr != nil {
				errorResponse(w, rerr.Error(), 400)
				return
			}
			req.Parameters["email"] = strings.Join(recipients, ", ")
		}
		// A one-time report with recipients is mailed as soon as it is created, so
		// each create call sends mail. Those sends get an hourly per-workspace
		// budget (checked after the insert below).
		oneTimeEmail := ""
		if em, _ := req.Parameters["email"].(string); strings.TrimSpace(em) != "" {
			if sched, _ := req.Parameters["schedule"].(string); sched == "" || sched == "one-time" {
				oneTimeEmail = em
			}
		}
		if req.Name == "" {
			req.Name = "Analytics report"
		}
		// report_type and format are constrained by CHECK constraints: normalise
		// any unexpected value (e.g. a UI sending "scheduled") to a safe default
		// so a bad value can never 500. Cadence lives in parameters.schedule.
		switch req.ReportType {
		case "performance", "analytics_export", "campaign", "client", "custom":
		default:
			req.ReportType = "performance"
		}
		switch req.Format {
		case "pdf", "csv", "json", "zip":
		default:
			req.Format = "pdf"
		}
		// A campaign scope must be a live campaign of this workspace. Checked here so
		// a bad id fails when the report is made, not on every send.
		if cid, _ := req.Parameters["campaign_id"].(string); strings.TrimSpace(cid) != "" {
			if _, err := reportShortCodes(ctx, req.WorkspaceID, req.Parameters); err != nil {
				errorResponse(w, "Campaign not found in this workspace", 400)
				return
			}
			req.ReportType = "campaign"
		}
		params, _ := json.Marshal(req.Parameters)
		var id string
		err := db.Pool.QueryRow(ctx,
			`INSERT INTO reports (workspace_id, created_by, name, report_type, format, status, parameters, generated_at, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, 'ready', $6, NOW(), NOW(), NOW()) RETURNING id::text`,
			req.WorkspaceID, userID, req.Name, req.ReportType, req.Format, params).Scan(&id)
		if err != nil {
			errorResponse(w, "Failed to create report", 500)
			return
		}
		// Reports are rendered on-demand at download time, so they're immediately
		// available: link the download URL straight away.
		_, _ = db.Pool.Exec(ctx, `UPDATE reports SET file_url = '/api/reports/' || $1 || '/download' WHERE id = $1::uuid`, id)

		// One-time report with a recipient -> email it now. Recurring reports are
		// left to scheduledReportsWorker, which sends them on their cadence.
		// Over the hourly budget the report is still created; only the email is
		// skipped, and the reply says so. (Refusing the create blocked the feature,
		// because the builder pre-fills the user's own address.) cache.AllowN fails
		// open without Redis.
		created := map[string]any{"id": id, "name": req.Name, "status": "ready", "format": req.Format}
		if oneTimeEmail != "" {
			if cache.AllowN(ctx, "report-email:"+req.WorkspaceID, maxReportEmailsPerHour, time.Hour) {
				dr, _ := req.Parameters["date_range"].(string)
				go emailReportTo(id, req.WorkspaceID, req.Name, dr, oneTimeEmail)
			} else {
				logger.Warn("report email skipped: workspace hourly budget used",
					zap.String("workspace", req.WorkspaceID), zap.String("report", id))
				created["email_skipped"] = true
				created["email_skipped_reason"] = "This workspace has emailed too many reports in the last hour, so this one was not sent. Download it from Reports."
			}
		}

		jsonResponse(w, map[string]any{"report": created}, 201)
		return
	}
	if workspaceID == "" {
		errorResponse(w, "workspace parameter required", 400)
		return
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	rows, err := db.Pool.Query(ctx,
		`SELECT id::text, name, report_type, format, status, COALESCE(file_url,''), COALESCE(file_size,0), COALESCE(parameters,'{}')::text, created_at, generated_at
		 FROM reports WHERE workspace_id = $1 AND deleted_at IS NULL ORDER BY created_at DESC LIMIT 100`, workspaceID)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()
	reports := []map[string]any{}
	for rows.Next() {
		var id, name, reportType, format, status, fileURL, paramsStr string
		var fileSize int64
		var createdAt time.Time
		var generatedAt sql.NullTime
		if rows.Scan(&id, &name, &reportType, &format, &status, &fileURL, &fileSize, &paramsStr, &createdAt, &generatedAt) == nil {
			var params map[string]any
			if json.Unmarshal([]byte(paramsStr), &params) != nil {
				params = map[string]any{}
			}
			entry := map[string]any{"id": id, "name": name, "report_type": reportType, "format": format, "status": status, "file_url": fileURL, "file_size": fileSize, "parameters": params, "created_at": createdAt}
			if generatedAt.Valid {
				entry["generated_at"] = generatedAt.Time
			} else {
				entry["generated_at"] = nil
			}
			reports = append(reports, entry)
		}
	}
	jsonResponse(w, map[string]any{"reports": reports}, 200)
}

// reportDownloadHandler handles GET /api/reports/:id/download
// Generates a CSV export of the workspace analytics for the report.
func reportDownloadHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost && r.Method != http.MethodDelete {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)

	// Extract report ID from path: /api/reports/:id/download or /api/reports/:id/regenerate
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/reports/"), "/")
	reportID := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}

	if reportID == "" {
		errorResponse(w, "report ID required", 400)
		return
	}

	// Analytics for report shares is available only to the report creator or
	// workspace owner/admin. Anyone with a valid signed-in account can open the
	// report itself, even if they are in a different workspace.
	if !serveReportViews(w, r, ctx, action, reportID, userID) {
		return
	}

	// Authorization for all actions below is by workspace membership (not just
	// the creator), so any member can open/regenerate/delete a report that shows
	// up in their workspace's list. Unknown or foreign ids surface a 404.
	const reportScope = ` AND workspace_id IN (
		SELECT w.id FROM workspaces w
		LEFT JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id = $2
		WHERE w.deleted_at IS NULL AND (w.owner_id = $2 OR wm.user_id IS NOT NULL))`

	// reportScope (above) authorizes by workspace membership, which is the right
	// rule for the read/download path below. The two state-changing actions here
	// also need the editor+ rule, so they go through the standard choke point
	// first and a viewer cannot delete or regenerate reports.
	if r.Method == http.MethodDelete || (r.Method == http.MethodPost && action == "regenerate") {
		if !requireResourceAccess(w, r, "reports", reportID, userID) {
			return
		}
	}

	// Handle DELETE /api/reports/:id
	if r.Method == http.MethodDelete {
		var deletedID string
		err := db.Pool.QueryRow(ctx,
			`UPDATE reports SET deleted_at = NOW() WHERE id = $1 AND deleted_at IS NULL`+reportScope+` RETURNING id`,
			reportID, userID).Scan(&deletedID)
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "Report not found", 404)
			return
		}
		if err != nil {
			errorResponse(w, "Failed to delete report", 500)
			return
		}
		jsonResponse(w, map[string]any{"success": true}, 200)
		return
	}

	// Handle POST /api/reports/:id/regenerate, reports render on-demand, so
	// regeneration just refreshes the generated timestamp and marks it ready.
	if r.Method == http.MethodPost && action == "regenerate" {
		var regenID string
		err := db.Pool.QueryRow(ctx,
			`UPDATE reports SET status = 'ready', generated_at = NOW(), updated_at = NOW() WHERE id = $1 AND deleted_at IS NULL`+reportScope+` RETURNING id`,
			reportID, userID).Scan(&regenID)
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "Report not found", 404)
			return
		}
		if err != nil {
			errorResponse(w, "Failed to regenerate report", 500)
			return
		}
		jsonResponse(w, map[string]any{"success": true}, 200)
		return
	}

	// Get report metadata (incl. parameters so we honour the chosen date range).
	var wsID, name, format, paramsStr string
	var reportCreatedAt time.Time
	err := db.Pool.QueryRow(ctx,
		`SELECT workspace_id::text, name, format, COALESCE(parameters,'{}')::text, created_at
		   FROM reports
		  WHERE id = $1::uuid AND deleted_at IS NULL`,
		reportID).Scan(&wsID, &name, &format, &paramsStr, &reportCreatedAt)
	if err != nil {
		errorResponse(w, "Report not found", 404)
		return
	}
	// reportScope is membership SQL of its own; an API key bound to another
	// workspace must not open this report (credentialAllowsWorkspace).
	if !credentialAllowsWorkspace(ctx, wsID) {
		errorResponse(w, "Report not found", 404)
		return
	}

	// Record an authenticated report view. Dedupe refreshes within five minutes
	// so opening/PDF downloads do not spam the view analytics for one person.
	qFmt := strings.ToLower(r.URL.Query().Get("format"))
	viewFormat := qFmt
	if viewFormat == "" {
		viewFormat = strings.ToLower(format)
	}
	if viewFormat != "pdf" && viewFormat != "csv" && viewFormat != "zip" && viewFormat != "html" {
		viewFormat = "html"
	}
	ipAddress := getClientIP(r)
	userAgent := strings.TrimSpace(r.UserAgent())
	if len(userAgent) > 500 {
		userAgent = userAgent[:500]
	}
	if ipAddress == "" {
		ipAddress = ""
	}
	_, _ = db.Pool.Exec(ctx, `
		INSERT INTO report_views (report_id, viewer_user_id, format, ip_address, user_agent)
		SELECT $1::uuid, $2::uuid, $3, NULLIF($4,''), NULLIF($5,'')
		WHERE NOT EXISTS (
			SELECT 1 FROM report_views
			 WHERE report_id = $1::uuid
			   AND viewer_user_id = $2::uuid
			   AND viewed_at >= NOW() - INTERVAL '5 minutes'
		)`, reportID, userID, viewFormat, ipAddress, userAgent)

	var params map[string]any
	if json.Unmarshal([]byte(paramsStr), &params) != nil {
		params = map[string]any{}
	}
	dateRange, _ := params["date_range"].(string)
	since, rangeLabel := reportRangeToSince(dateRange)

	// Scope the report strictly to the report's own workspace links, never the
	// downloader's personal links (which may span other workspaces). A failure
	// here is surfaced, because a report full of zeros would look like "no
	// traffic". The LIMIT bounds the in-memory slice for very large workspaces.
	codes, codesErr := reportShortCodes(ctx, wsID, params)
	if errors.Is(codesErr, errReportCampaignGone) {
		errorResponse(w, "This report's campaign was deleted or moved. Edit the report to choose another campaign.", 404)
		return
	}
	if codesErr != nil {
		logger.Error("report: load workspace short codes", zap.String("workspace", wsID), zap.Error(codesErr))
		errorResponse(w, "Failed to generate report", 500)
		return
	}

	// Plan history clamp (same rule as every analytics screen), then the
	// owner's section selection (parameters.metrics).
	since, historyLimited := clampReportSince(ctx, userID, wsID, since)
	if historyLimited {
		w.Header().Set("X-Trims-History-Limited", "1")
	}
	report := buildReportData(ctx, wsID, codes, since)
	applyReportMetrics(&report, reportMetricSet(params))

	// Format override via query string:
	//   ?format=csv            -> one CSV file (summary, daily rows, top links, breakdowns)
	//   ?format=zip            -> ZIP bundle of per-entity CSVs for BI tools
	//   ?format=pdf            -> native PDF download (attachment, real .pdf file)
	//   ?format=html (default) -> interactive HTML report page
	switch qFmt {
	case "csv":
		format = "csv"
	case "zip":
		format = "zip"
	case "pdf":
		format = "pdf"
	case "html":
		format = "html"
	default:
		// Stored format: if the report was created with format=pdf we still
		// show the HTML view by default (user clicks the button to download).
		format = "html"
	}

	// PDF format -> generate a real, self-contained PDF file and stream it as
	// an attachment. No browser print-to-PDF needed.
	if strings.EqualFold(format, "pdf") {
		pdfBytes := renderReportPDF(name, rangeLabel, since, report, userTimeZone(ctx, userID))
		filename := sanitizeFilename(name) + ".pdf"
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", filename))
		w.Header().Set("Cache-Control", "private, max-age=0")
		w.Header().Set("Content-Length", strconv.Itoa(len(pdfBytes)))
		w.WriteHeader(200)
		w.Write(pdfBytes)
		return
	}

	// Default: the interactive HTML report page. Its "Save as PDF" button is an <a
	// href="?format=pdf"> link to the PDF branch above, so the page needs no
	// inline scripts or CSP relaxation.
	if strings.EqualFold(format, "html") {
		html := renderReportHTMLv2(name, rangeLabel, dateRange, since, report, userTimeZone(ctx, userID))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(200)
		w.Write([]byte(html))
		return
	}

	// CSV format: one real .csv file.
	if strings.EqualFold(format, "csv") {
		csvBytes := renderReportCSV(name, rangeLabel, since, report, userTimeZone(ctx, userID))
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s.csv\"", sanitizeFilename(name)))
		w.Header().Set("Content-Length", strconv.Itoa(len(csvBytes)))
		w.WriteHeader(200)
		w.Write(csvBytes)
		return
	}

	// ZIP format -> a bundle of analysis-ready CSVs (one file per entity, one row
	// per record) for BI tools: see report_csv.go for the file layout.
	zipBytes := renderReportZIP(ctx, wsID, name, rangeLabel, since, codes, report)
	filename := sanitizeFilename(name) + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", filename))
	w.Header().Set("Content-Length", strconv.Itoa(len(zipBytes)))
	w.WriteHeader(200)
	w.Write(zipBytes)
}

// serveReportViews lists who opened a shared report.
func serveReportViews(w http.ResponseWriter, r *http.Request, ctx context.Context, action string, reportID string, userID string) (proceed bool) {
	if r.Method == http.MethodGet && action == "views" {
		var reportExists bool
		err := db.Pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1
				  FROM reports r
				  LEFT JOIN workspaces w ON w.id = r.workspace_id
				  LEFT JOIN workspace_members wm
				    ON wm.workspace_id = r.workspace_id
				   AND wm.user_id = $2
				   AND wm.role IN ('admin','owner')
				 WHERE r.id = $1::uuid
				   AND r.deleted_at IS NULL
				   AND (r.created_by = $2 OR w.owner_id = $2 OR wm.id IS NOT NULL)
			)`, reportID, userID).Scan(&reportExists)
		if err != nil {
			errorResponse(w, "Failed to load report analytics", 500)
			return
		}
		if !reportExists {
			errorResponse(w, "Report not found", 404)
			return
		}

		type reportViewRow struct {
			ID        string
			Name      string
			Email     string
			Format    string
			IPAddress string
			UserAgent string
			ViewedAt  time.Time
		}
		rows, err := db.Pool.Query(ctx, `
			SELECT rv.id::text,
			       COALESCE(u.name,''),
			       COALESCE(u.email,''),
			       rv.format,
			       COALESCE(rv.ip_address,''),
			       COALESCE(rv.user_agent,''),
			       rv.viewed_at
			  FROM report_views rv
			  JOIN users u ON u.id = rv.viewer_user_id
			 WHERE rv.report_id = $1::uuid
			 ORDER BY rv.viewed_at DESC
			 LIMIT 500`, reportID)
		if err != nil {
			errorResponse(w, "Failed to load report views", 500)
			return
		}
		defer rows.Close()

		views := []reportViewRow{}
		for rows.Next() {
			var v reportViewRow
			if err := rows.Scan(&v.ID, &v.Name, &v.Email, &v.Format, &v.IPAddress, &v.UserAgent, &v.ViewedAt); err == nil {
				views = append(views, v)
			}
		}

		var total, uniqueViewers int
		var lastViewedAt *time.Time
		_ = db.Pool.QueryRow(ctx, `
			SELECT COUNT(*),
			       COUNT(DISTINCT viewer_user_id),
			       MAX(viewed_at)
			  FROM report_views
			 WHERE report_id = $1::uuid`, reportID).Scan(&total, &uniqueViewers, &lastViewedAt)

		out := make([]map[string]any, 0, len(views))
		for _, v := range views {
			out = append(out, map[string]any{
				"id": v.ID, "viewerName": v.Name, "viewerEmail": v.Email,
				"format": v.Format, "ipAddress": v.IPAddress,
				"userAgent": v.UserAgent, "viewedAt": v.ViewedAt,
			})
		}
		jsonResponse(w, map[string]any{
			"views": out, "total": total, "uniqueViewers": uniqueViewers,
			"lastViewedAt": lastViewedAt,
		}, 200)
		return
	}
	return true
}

// Report generation helpers

type reportRow struct {
	Key   string
	Label string
	Value int
}

type recentClick struct {
	Time    time.Time
	Country string
	City    string
	Device  string
	Browser string
	Referer string
	Bot     bool
}

type reportData struct {
	// Hidden lists sections the report owner deselected (clicks, geography,
	// devices, referrers, utm). Renderers skip them entirely instead of drawing
	// an empty card. nil = show everything.
	Hidden map[string]bool

	TotalClicks    int
	UniqueVisitors int
	LinkCount      int
	BotClicks      int
	HumanClicks    int
	ReturnVisits   int
	CountriesCount int
	DarkSocial     int
	VPNClicks      int
	AvgClickScore  float64
	PrevClicks     int // clicks in the previous equal-length period (for growth)
	// Conversions
	Leads    int
	Sales    int
	Revenue  int64  // headline: the currency with the most revenue
	Currency string // headline currency
	// RevenueByCurrency lists every currency separately; amounts in different
	// currencies are never added together.
	RevenueByCurrency []currencyTotal
	TopLinks          []reportRow
	Daily             []reportRow
	Countries         []reportRow
	Cities            []reportRow
	Devices           []reportRow
	Browsers          []reportRow
	OS                []reportRow
	Referrers         []reportRow
	Languages         []reportRow
	UTMSources        []reportRow
	UTMMediums        []reportRow
	UTMCampaigns      []reportRow
	HourOfDay         []reportRow
	DayOfWeek         []reportRow
	Recent            []recentClick
}

func reportRangeToSince(dateRange string) (time.Time, string) {
	now := time.Now().UTC()
	switch dateRange {
	case "7d":
		return now.AddDate(0, 0, -7), "Last 7 days"
	case "90d":
		return now.AddDate(0, 0, -90), "Last 90 days"
	case "ytd":
		return time.Date(now.Year(), 1, 1, 0, 0, 0, 0, time.UTC), "Year to date"
	case "all":
		return time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), "All time"
	default:
		return now.AddDate(0, 0, -30), "Last 30 days"
	}
}

func sanitizeFilename(name string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		s = "report"
	}
	repl := func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '_'
	}
	return strings.Map(repl, s)
}

// buildReportData computes a full analytics snapshot for the given link codes.
func buildReportData(ctx context.Context, wsID string, codes []string, since time.Time) reportData {
	rd := reportData{LinkCount: len(codes)}

	// Conversions are workspace-scoped (independent of link codes), always fetch.
	_ = db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM lead_events WHERE workspace_id = $1::uuid AND created_at >= $2`,
		wsID, since).Scan(&rd.Leads)
	// Revenue per currency (like campaigns): summing JPY with USD and labelling
	// it with the most common code was meaningless. Headline = the currency
	// with the most revenue (primaryCurrency).
	if rows, err := db.Pool.Query(ctx,
		`SELECT LOWER(COALESCE(NULLIF(currency,''),'usd')), COALESCE(SUM(amount),0), COUNT(*)
		   FROM sale_events WHERE workspace_id = $1::uuid AND created_at >= $2
		  GROUP BY 1`, wsID, since); err == nil {
		for rows.Next() {
			var t currencyTotal
			if rows.Scan(&t.Currency, &t.Amount, &t.Sales) == nil {
				rd.RevenueByCurrency = append(rd.RevenueByCurrency, t)
				rd.Sales += int(t.Sales)
			}
		}
		rows.Close()
	}
	rd.Currency = "usd"
	if p, ok := primaryCurrency(rd.RevenueByCurrency); ok {
		rd.Revenue, rd.Currency = p.Amount, p.Currency
	}

	if len(codes) == 0 {
		return rd
	}

	// Bots are excluded from every count below except the traffic-quality split,
	// which reports them separately.
	_ = db.Pool.QueryRow(ctx,
		`SELECT COUNT(*), COUNT(DISTINCT ip) FROM analytics_events
		  WHERE short_code = ANY($1) AND created_at >= $2 AND NOT COALESCE(is_bot,false)`,
		codes, since).Scan(&rd.TotalClicks, &rd.UniqueVisitors)

	collect := func(query string) []reportRow {
		out := []reportRow{}
		rows, err := db.Pool.Query(ctx, query, codes, since)
		if err != nil {
			return out
		}
		defer rows.Close()
		for rows.Next() {
			var label string
			var value int
			if rows.Scan(&label, &value) == nil {
				out = append(out, reportRow{Label: label, Value: value})
			}
		}
		return out
	}

	// Traffic quality + engagement scalars.
	_ = db.Pool.QueryRow(ctx,
		`SELECT
		   COUNT(*) FILTER (WHERE is_bot = true),
		   COUNT(*) FILTER (WHERE is_bot = false OR is_bot IS NULL),
		   COUNT(*) FILTER (WHERE is_return_visitor = true AND NOT COALESCE(is_bot,false)),
		   COUNT(DISTINCT NULLIF(country,'')) FILTER (WHERE NOT COALESCE(is_bot,false)),
		   COUNT(*) FILTER (WHERE dark_social = true AND NOT COALESCE(is_bot,false)),
		   COUNT(*) FILTER (WHERE is_vpn = true AND NOT COALESCE(is_bot,false)),
		   COALESCE(AVG(click_score) FILTER (WHERE NOT COALESCE(is_bot,false)),0)
		 FROM analytics_events WHERE short_code = ANY($1) AND created_at >= $2`,
		codes, since).Scan(&rd.BotClicks, &rd.HumanClicks, &rd.ReturnVisits, &rd.CountriesCount, &rd.DarkSocial, &rd.VPNClicks, &rd.AvgClickScore)

	// Previous equal-length period, for period-over-period growth.
	if windowLen := time.Since(since); windowLen > 0 {
		prevSince := since.Add(-windowLen)
		_ = db.Pool.QueryRow(ctx,
			`SELECT COUNT(*) FROM analytics_events WHERE short_code = ANY($1) AND created_at >= $2 AND created_at < $3 AND NOT COALESCE(is_bot,false)`,
			codes, prevSince, since).Scan(&rd.PrevClicks)
	}

	// hb = human-only predicate appended to every breakdown below.
	const hb = ` AND NOT COALESCE(is_bot,false)`
	// Time-of-day and day-of-week patterns.
	rd.HourOfDay = collect(`SELECT hour_of_day::text, COUNT(*) FROM analytics_events WHERE short_code = ANY($1) AND created_at >= $2` + hb + ` AND hour_of_day IS NOT NULL GROUP BY hour_of_day ORDER BY hour_of_day ASC`)
	rd.DayOfWeek = collect(`SELECT day_of_week::text, COUNT(*) FROM analytics_events WHERE short_code = ANY($1) AND created_at >= $2` + hb + ` AND day_of_week IS NOT NULL GROUP BY day_of_week ORDER BY day_of_week ASC`)

	// Recent activity sample (latest human clicks with context).
	if rrows, rerr := db.Pool.Query(ctx,
		`SELECT created_at, COALESCE(country,''), COALESCE(city,''), COALESCE(device,''), COALESCE(browser,''), COALESCE(referer,''), COALESCE(is_bot,false)
		 FROM analytics_events WHERE short_code = ANY($1) AND created_at >= $2`+hb+` ORDER BY created_at DESC LIMIT 15`,
		codes, since); rerr == nil {
		for rrows.Next() {
			var rc recentClick
			if rrows.Scan(&rc.Time, &rc.Country, &rc.City, &rc.Device, &rc.Browser, &rc.Referer, &rc.Bot) == nil {
				rd.Recent = append(rd.Recent, rc)
			}
		}
		rrows.Close()
	}

	// Top links are labelled with the user-facing alias, not the short_code.
	rd.TopLinks = collect(`SELECT COALESCE(MAX(NULLIF(l.alias,'')), ae.short_code), COUNT(*) FROM analytics_events ae LEFT JOIN links l ON l.short_code = ae.short_code WHERE ae.short_code = ANY($1) AND ae.created_at >= $2 AND NOT COALESCE(ae.is_bot,false) GROUP BY ae.short_code ORDER BY COUNT(*) DESC LIMIT 25`)
	rd.Daily = collect(`SELECT DATE(created_at)::text, COUNT(*) FROM analytics_events WHERE short_code = ANY($1) AND created_at >= $2` + hb + ` GROUP BY DATE(created_at) ORDER BY DATE(created_at) ASC LIMIT 120`)
	rd.Countries = collect(`SELECT COALESCE(NULLIF(country,''),'Unknown'), COUNT(*) FROM analytics_events WHERE short_code = ANY($1) AND created_at >= $2` + hb + ` GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT 15`)
	rd.Cities = collect(`SELECT COALESCE(NULLIF(city,''),'Unknown'), COUNT(*) FROM analytics_events WHERE short_code = ANY($1) AND created_at >= $2` + hb + ` GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT 12`)
	rd.Devices = collect(`SELECT COALESCE(NULLIF(device,''),'Unknown'), COUNT(*) FROM analytics_events WHERE short_code = ANY($1) AND created_at >= $2` + hb + ` GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT 10`)
	rd.Browsers = collect(`SELECT COALESCE(NULLIF(browser,''),'Unknown'), COUNT(*) FROM analytics_events WHERE short_code = ANY($1) AND created_at >= $2` + hb + ` GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT 10`)
	rd.OS = collect(`SELECT COALESCE(NULLIF(os,''),'Unknown'), COUNT(*) FROM analytics_events WHERE short_code = ANY($1) AND created_at >= $2` + hb + ` GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT 10`)
	rd.Referrers = collect(`SELECT COALESCE(NULLIF(referer,''),'Direct'), COUNT(*) FROM analytics_events WHERE short_code = ANY($1) AND created_at >= $2` + hb + ` GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT 15`)
	rd.Languages = collect(`SELECT COALESCE(NULLIF(language,''),'Unknown'), COUNT(*) FROM analytics_events WHERE short_code = ANY($1) AND created_at >= $2` + hb + ` GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT 12`)

	// UTM attribution lives on the link, so join links -> group by the UTM field.
	rd.UTMSources = collect(`SELECT COALESCE(NULLIF(l.utm_source,''),'Unattributed'), COUNT(*) FROM analytics_events ae JOIN links l ON l.short_code = ae.short_code WHERE ae.short_code = ANY($1) AND ae.created_at >= $2 AND NOT COALESCE(ae.is_bot,false) AND COALESCE(l.utm_source,'') <> '' GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT 15`)
	rd.UTMMediums = collect(`SELECT COALESCE(NULLIF(l.utm_medium,''),'Unattributed'), COUNT(*) FROM analytics_events ae JOIN links l ON l.short_code = ae.short_code WHERE ae.short_code = ANY($1) AND ae.created_at >= $2 AND NOT COALESCE(ae.is_bot,false) AND COALESCE(l.utm_medium,'') <> '' GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT 15`)
	rd.UTMCampaigns = collect(`SELECT COALESCE(NULLIF(l.utm_campaign,''),'Unattributed'), COUNT(*) FROM analytics_events ae JOIN links l ON l.short_code = ae.short_code WHERE ae.short_code = ANY($1) AND ae.created_at >= $2 AND NOT COALESCE(ae.is_bot,false) AND COALESCE(l.utm_campaign,'') <> '' GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT 15`)
	return rd
}

// CSV rendering was moved to report_csv.go. Reports now export a ZIP bundle of
// per-entity CSVs (see renderReportZIP) rather than a single wide CSV, so BI
// tools can consume the data directly.

// Enterprise report renderer (v2)

// classifyReferrer buckets a referrer host into a marketing channel.
func classifyReferrer(ref string) string {
	r := strings.ToLower(strings.TrimSpace(ref))
	switch {
	case r == "" || r == "direct" || strings.Contains(r, "(direct)"):
		return "Direct"
	// Exact host / subdomain match against the shared list the "Social"
	// analytics filter uses (analytics.SocialReferrerHosts). Substring matching
	// put microsoft.com ("t.co") and fedex.com ("x.com") under Social.
	case analytics.IsSocialReferrer(r):
		return "Social"
	case strings.Contains(r, "google.") || strings.Contains(r, "bing.") || strings.Contains(r, "duckduckgo") || strings.Contains(r, "yahoo") || strings.Contains(r, "baidu") || strings.Contains(r, "yandex") || strings.Contains(r, "ecosia"):
		return "Search"
	case strings.Contains(r, "discord") || strings.Contains(r, "t.me") || strings.Contains(r, "telegram") || strings.Contains(r, "whatsapp") || strings.Contains(r, "slack"):
		return "Messaging"
	case strings.Contains(r, "mail") || strings.Contains(r, "outlook") || strings.Contains(r, "gmail"):
		return "Email"
	default:
		return "Referral"
	}
}

// dailyStatsReport returns avg, median, max, min over daily click counts.
func dailyStatsReport(daily []reportRow) (avg, median, max, min int) {
	if len(daily) == 0 {
		return 0, 0, 0, 0
	}
	vals := make([]int, len(daily))
	sum := 0
	for i, r := range daily {
		vals[i] = r.Value
		sum += r.Value
	}
	// insertion sort (daily windows are small, <=120)
	for i := 1; i < len(vals); i++ {
		k := vals[i]
		j := i - 1
		for j >= 0 && vals[j] > k {
			vals[j+1] = vals[j]
			j--
		}
		vals[j+1] = k
	}
	avg = sum / len(vals)
	median = vals[len(vals)/2]
	return avg, median, vals[len(vals)-1], vals[0]
}
