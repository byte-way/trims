package app

// Report helpers: section selection (parameters.metrics), the plan history
// clamp, the single-file CSV export, the "open report" URL and the signed
// one-click unsubscribe.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
)

// reportMetricSet returns the selected report sections from
// parameters.metrics. nil means "all" (no selection stored).
func reportMetricSet(params map[string]any) map[string]bool {
	raw, ok := params["metrics"].([]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	set := map[string]bool{}
	for _, v := range raw {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			set[strings.ToLower(strings.TrimSpace(s))] = true
		}
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

// applyReportMetrics blanks the sections the report owner did not select
// (clicks, unique_visitors, geography, devices, referrers, utm), so every
// renderer (HTML, PDF, CSV, email) omits them.
func applyReportMetrics(rd *reportData, metrics map[string]bool) {
	if metrics == nil {
		return
	}
	rd.Hidden = map[string]bool{}
	for _, s := range []string{"clicks", "geography", "devices", "referrers", "utm"} {
		if !metrics[s] {
			rd.Hidden[s] = true
		}
	}
	if !metrics["unique_visitors"] {
		rd.UniqueVisitors = 0
	}
	if !metrics["geography"] {
		rd.Countries, rd.Cities, rd.Languages = nil, nil, nil
		rd.CountriesCount = 0
	}
	if !metrics["devices"] {
		rd.Devices, rd.Browsers, rd.OS = nil, nil, nil
	}
	if !metrics["referrers"] {
		rd.Referrers = nil
		rd.DarkSocial = 0
	}
	if !metrics["utm"] {
		rd.UTMSources, rd.UTMMediums, rd.UTMCampaigns = nil, nil, nil
	}
	if !metrics["clicks"] {
		rd.Daily, rd.HourOfDay, rd.DayOfWeek, rd.Recent = nil, nil, nil, nil
	}
}

// clampReportSince applies the plan history clamp (analyticsHistoryWindow) to
// a report's start, using the report workspace's plan.
func clampReportSince(ctx context.Context, userID, wsID string, since time.Time) (time.Time, bool) {
	days := int(math.Ceil(time.Since(since).Hours() / 24))
	if days < 1 {
		days = 1
	}
	hw := analyticsHistoryWindow(ctx, userID, wsID, days)
	if hw.Limited {
		return hw.clampSince(since), true
	}
	return since, false
}

// renderReportCSV is the report's "csv" format: one CSV file with labelled
// sections (summary, daily rows, top links, then any selected breakdowns).
// Every cell is sanitised against formula injection.
func renderReportCSV(name, rangeLabel string, since time.Time, rd reportData, loc *time.Location) []byte {
	if loc == nil {
		loc = time.UTC
	}
	var buf bytes.Buffer
	buf.WriteString("\ufeff") // Excel: read as UTF-8
	cw := csv.NewWriter(&buf)
	row := func(cells ...string) {
		out := make([]string, len(cells))
		for i, c := range cells {
			out[i] = sanitizeCSVField(c)
		}
		_ = cw.Write(out)
	}
	blank := func() { _ = cw.Write([]string{}) }

	row("Report", name)
	row("Period", rangeLabel)
	row("From", since.In(loc).Format("2006-01-02"))
	row("Generated", time.Now().In(loc).Format(time.RFC3339))
	row("Time zone", loc.String())
	blank()
	row("Section", "Summary")
	row("Metric", "Value")
	row("Human clicks", fmt.Sprint(rd.TotalClicks))
	if rd.UniqueVisitors > 0 {
		row("Unique visitors", fmt.Sprint(rd.UniqueVisitors))
	}
	row("Links", fmt.Sprint(rd.LinkCount))
	row("Bot clicks (excluded)", fmt.Sprint(rd.BotClicks))
	row("Leads", fmt.Sprint(rd.Leads))
	row("Sales", fmt.Sprint(rd.Sales))
	for _, m := range rd.RevenueByCurrency {
		row("Revenue ("+strings.ToUpper(m.Currency)+")", formatMinorPlain(m.Amount, m.Currency))
	}
	section := func(title, col string, rows []reportRow) {
		if len(rows) == 0 {
			return
		}
		blank()
		row("Section", title)
		row(col, "Clicks")
		for _, r := range rows {
			row(r.Label, fmt.Sprint(r.Value))
		}
	}
	section("Daily clicks", "Date", rd.Daily)
	section("Top links", "Link", rd.TopLinks)
	section("Countries", "Country", rd.Countries)
	section("Cities", "City", rd.Cities)
	section("Devices", "Device", rd.Devices)
	section("Browsers", "Browser", rd.Browsers)
	section("Operating systems", "OS", rd.OS)
	section("Referrers", "Referrer", rd.Referrers)
	section("UTM sources", "Source", rd.UTMSources)
	section("UTM mediums", "Medium", rd.UTMMediums)
	section("UTM campaigns", "Campaign", rd.UTMCampaigns)
	cw.Flush()
	return buf.Bytes()
}

// reportOpenURL is the frontend report page the email's "Open full report"
// button points at (the authenticated API download is useless from an inbox).
func reportOpenURL(reportID string) string {
	return publicWebOrigin() + "/reports?open=" + url.QueryEscape(reportID)
}

// One-click unsubscribe

func reportUnsubKey() []byte {
	m := hmac.New(sha256.New, auth.JWTSecret())
	m.Write([]byte("trims/report-unsubscribe/v1"))
	return m.Sum(nil)
}

func reportUnsubMAC(reportID, email string) []byte {
	m := hmac.New(sha256.New, reportUnsubKey())
	m.Write([]byte(reportID + "\x00" + strings.ToLower(strings.TrimSpace(email))))
	return m.Sum(nil)
}

// reportUnsubscribeToken is "<b64(reportID|email)>.<b64(mac)>". It names one
// recipient of one report and never expires (an unsubscribe link must keep
// working in an old email).
func reportUnsubscribeToken(reportID, email string) string {
	payload := base64.RawURLEncoding.EncodeToString([]byte(reportID + "|" + strings.ToLower(strings.TrimSpace(email))))
	return payload + "." + base64.RawURLEncoding.EncodeToString(reportUnsubMAC(reportID, email))
}

func parseReportUnsubscribeToken(tok string) (reportID, email string, ok bool) {
	parts := strings.Split(strings.TrimSpace(tok), ".")
	if len(parts) != 2 {
		return "", "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", "", false
	}
	mac, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", "", false
	}
	i := strings.IndexByte(string(raw), '|')
	if i <= 0 {
		return "", "", false
	}
	reportID, email = string(raw[:i]), string(raw[i+1:])
	if !hmac.Equal(mac, reportUnsubMAC(reportID, email)) {
		return "", "", false
	}
	return reportID, email, true
}

func reportUnsubscribeURL(reportID, email string) string {
	return strings.TrimRight(cfg.BaseURL, "/") + "/reports/unsubscribe?token=" + url.QueryEscape(reportUnsubscribeToken(reportID, email))
}

// removeReportRecipient drops email from a comma/semicolon separated list.
func removeReportRecipient(list, email string) (string, bool) {
	email = strings.ToLower(strings.TrimSpace(email))
	kept := []string{}
	removed := false
	for _, p := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ';' }) {
		if strings.ToLower(strings.TrimSpace(p)) == email {
			removed = true
			continue
		}
		if t := strings.TrimSpace(p); t != "" {
			kept = append(kept, t)
		}
	}
	return strings.Join(kept, ", "), removed
}

// maxReportRecipients caps one report's email list and maxReportEmailsPerHour
// caps a workspace's one-time report sends. Without them any editor could have
// the server mail any number of arbitrary addresses, once on creation and again
// on every schedule tick.
const (
	maxReportRecipients    = 10
	maxReportEmailsPerHour = 20
)

// validReportRecipient accepts one bare address. It parses with net/mail rather
// than the stricter invite regex, so an address that signup accepted (the report
// builder pre-fills the user's own) is not refused, and it rejects display names,
// angle brackets and anything that does not parse, which also keeps CR/LF out of
// mail headers.
func validReportRecipient(addr string) bool {
	if addr == "" || len(addr) > 254 || !strings.Contains(addr, "@") {
		return false
	}
	parsed, err := mail.ParseAddress(addr)
	return err == nil && parsed.Name == "" && strings.EqualFold(parsed.Address, addr)
}

// normalizeReportRecipients validates a comma/semicolon separated recipient list
// and returns it lowercased and de-duplicated.
func normalizeReportRecipients(list string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, p := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ';' }) {
		addr := strings.ToLower(strings.TrimSpace(p))
		if addr == "" || seen[addr] {
			continue
		}
		if !validReportRecipient(addr) {
			return nil, fmt.Errorf("%q is not a valid email address", strings.TrimSpace(p))
		}
		seen[addr] = true
		out = append(out, addr)
	}
	if len(out) > maxReportRecipients {
		return nil, fmt.Errorf("a report can be emailed to at most %d addresses", maxReportRecipients)
	}
	return out, nil
}

// reportRecipientsForSend is the send-time filter for a stored list, which may
// predate normalizeReportRecipients: invalid entries and duplicates are dropped
// and at most maxReportRecipients addresses are returned. skipped counts the
// entries left out (duplicates excluded) so the caller can log it.
func reportRecipientsForSend(list string) (recipients []string, skipped int) {
	recipients = []string{}
	seen := map[string]bool{}
	for _, p := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ';' }) {
		addr := strings.ToLower(strings.TrimSpace(p))
		if addr == "" || seen[addr] {
			continue
		}
		seen[addr] = true
		if !validReportRecipient(addr) || len(recipients) == maxReportRecipients {
			skipped++
			continue
		}
		recipients = append(recipients, addr)
	}
	return recipients, skipped
}

var reportUnsubTmpl = template.Must(template.New("unsub").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow"><title>{{.Title}}</title>
<style>body{font:15px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;background:#fafafa;color:#18181b;display:flex;min-height:100vh;align-items:center;justify-content:center;margin:0}.c{background:#fff;border:1px solid #e4e4e7;border-radius:12px;padding:32px;max-width:420px}</style>
</head><body><div class="c"><h1 style="font-size:20px;margin:0 0 8px">{{.Title}}</h1><p style="margin:0;color:#52525b">{{.Message}}</p></div></body></html>`))

// reportUnsubscribeHandler serves GET /reports/unsubscribe?token=... (public).
// It removes the token's recipient from the report's email list. Idempotent.
func reportUnsubscribeHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	render := func(status int, title, msg string) {
		w.WriteHeader(status)
		_ = reportUnsubTmpl.Execute(w, map[string]string{"Title": title, "Message": msg})
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		render(405, "Not allowed", "Open the unsubscribe link from your email.")
		return
	}
	reportID, email, ok := parseReportUnsubscribeToken(r.URL.Query().Get("token"))
	if !ok || !looksLikeUUID(reportID) {
		render(400, "Invalid link", "This unsubscribe link is invalid. Ask the report's owner to remove you.")
		return
	}
	if db.Pool == nil {
		render(503, "Try again later", "We couldn't process this right now. Please try again in a moment.")
		return
	}
	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	var paramsStr string
	if err := db.Pool.QueryRow(ctx,
		`SELECT COALESCE(parameters,'{}')::text FROM reports WHERE id = $1::uuid`, reportID).Scan(&paramsStr); err != nil {
		render(200, "Unsubscribed", "You will no longer receive this report.")
		return
	}
	var params map[string]any
	if json.Unmarshal([]byte(paramsStr), &params) != nil {
		params = map[string]any{}
	}
	current, _ := params["email"].(string)
	if next, removed := removeReportRecipient(current, email); removed {
		params["email"] = next
		raw, _ := json.Marshal(params)
		if _, err := db.Pool.Exec(ctx,
			`UPDATE reports SET parameters = $2::jsonb, updated_at = NOW() WHERE id = $1::uuid`, reportID, string(raw)); err != nil {
			logger.Warn("report unsubscribe: update", zap.String("report", reportID), zap.Error(err))
			render(500, "Something went wrong", "We couldn't unsubscribe you. Please try again.")
			return
		}
	}
	render(200, "Unsubscribed", "You will no longer receive this report by email.")
}
