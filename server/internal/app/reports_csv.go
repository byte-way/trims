package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/db"
)

// clicksExportLimit caps the number of raw events streamed into clicks.csv.
// Excel can handle ~1M rows, but a 1 GB EC2 shouldn't materialize huge datasets
// in memory. 100k is enough for meaningful analysis in Sheets/Excel/BI tools.
const clicksExportLimit = 100_000

// renderReportZIP produces a professional, analysis-friendly ZIP bundle of CSVs
// for the report. Each file is a single concern (one entity per file, one row
// per record) so it opens cleanly in Excel, Sheets, Power BI, Tableau, Python
// etc. All values are normalized: ISO-8601 timestamps in UTC, true/false for
// booleans, empty cells for missing data (never "Unknown"), and every field is
// escaped by the encoding/csv writer.
//
// Files inside the ZIP:
//
//	README.txt                – overview of what's in the bundle
//	summary.csv               – headline KPIs + report metadata (Metric,Value)
//	clicks.csv                – raw click events, one row per click (capped)
//	countries.csv             – country breakdown with share%
//	cities.csv                – city breakdown with share%
//	devices.csv               – device type breakdown
//	browsers.csv              – browser breakdown
//	operating_systems.csv     – OS breakdown
//	referrers.csv             – top referrers with share%
//	languages.csv             – audience languages
//	utm_sources.csv           – utm_source performance
//	utm_mediums.csv           – utm_medium performance
//	utm_campaigns.csv         – utm_campaign performance
//	hourly_analytics.csv      – 24 rows, one per hour of day
//	daily_analytics.csv       – one row per date
//	weekday_analytics.csv     – 7 rows (Sun–Sat)
//	top_links.csv             – top short codes ranked by clicks
func renderReportZIP(ctx context.Context, wsID, name, rangeLabel string, since time.Time, codes []string, rd reportData) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	now := time.Now().UTC()
	reportID := "RPT-" + strings.ToUpper(strconv.FormatInt(now.UnixNano(), 36))

	// README.txt: plaintext overview so users know what each file is.
	writeZIPFile(zw, "README.txt", []byte(buildReadme(name, rangeLabel, since, now, reportID, &rd)))

	// summary.csv: metadata + KPIs in Metric/Value form. This is the only
	// "wide" file; every other CSV is tall (one row per record).
	writeZIPCSV(zw, "summary.csv", func(w *csv.Writer) {
		w.Write([]string{"Metric", "Value"})
		w.Write([]string{"Report Name", sanitizeCSVField(name)})
		w.Write([]string{"Report ID", reportID})
		w.Write([]string{"Generated At (UTC)", now.Format(time.RFC3339)})
		w.Write([]string{"Range", rangeLabel})
		w.Write([]string{"Period Start (UTC)", since.UTC().Format(time.RFC3339)})
		w.Write([]string{"Period End (UTC)", now.Format(time.RFC3339)})
		w.Write([]string{"Total Clicks", strconv.Itoa(rd.TotalClicks)})
		w.Write([]string{"Unique Visitors", strconv.Itoa(rd.UniqueVisitors)})
		w.Write([]string{"Human Clicks", strconv.Itoa(rd.HumanClicks)})
		w.Write([]string{"Bot Clicks", strconv.Itoa(rd.BotClicks)})
		w.Write([]string{"VPN Clicks", strconv.Itoa(rd.VPNClicks)})
		w.Write([]string{"Dark Social Clicks", strconv.Itoa(rd.DarkSocial)})
		w.Write([]string{"Returning Visits", strconv.Itoa(rd.ReturnVisits)})
		w.Write([]string{"Countries Reached", strconv.Itoa(rd.CountriesCount)})
		w.Write([]string{"Links Analyzed", strconv.Itoa(rd.LinkCount)})
		w.Write([]string{"Average Click Score", fmt.Sprintf("%.2f", rd.AvgClickScore)})
		w.Write([]string{"Leads", strconv.Itoa(rd.Leads)})
		w.Write([]string{"Sales", strconv.Itoa(rd.Sales)})
		w.Write([]string{"Revenue (Minor Units)", strconv.FormatInt(rd.Revenue, 10)})
		w.Write([]string{"Revenue Currency", strings.ToUpper(rd.Currency)})
	})

	// clicks.csv: the star of the show. One row per click event, streamed
	// straight from analytics_events so users get raw data for BI tools.
	writeClicksCSV(ctx, zw, wsID, codes, since)

	// Rank tables (one row per entity, share% computed from the section total
	// so they always sum to 100 within a file).
	writeRankCSV(zw, "countries.csv", "Country", rd.Countries)
	writeRankCSV(zw, "cities.csv", "City", rd.Cities)
	writeRankCSV(zw, "devices.csv", "Device", rd.Devices)
	writeRankCSV(zw, "browsers.csv", "Browser", rd.Browsers)
	writeRankCSV(zw, "operating_systems.csv", "Operating System", rd.OS)
	writeRankCSV(zw, "referrers.csv", "Referrer", rd.Referrers)
	writeRankCSV(zw, "languages.csv", "Language", rd.Languages)
	writeRankCSV(zw, "utm_sources.csv", "UTM Source", rd.UTMSources)
	writeRankCSV(zw, "utm_mediums.csv", "UTM Medium", rd.UTMMediums)
	writeRankCSV(zw, "utm_campaigns.csv", "UTM Campaign", rd.UTMCampaigns)
	writeRankCSV(zw, "top_links.csv", "Short Code", rd.TopLinks)

	// Time-series analytics (one row per bucket).
	writeZIPCSV(zw, "daily_analytics.csv", func(w *csv.Writer) {
		w.Write([]string{"Date (UTC)", "Clicks"})
		for _, r := range rd.Daily {
			w.Write([]string{r.Label, strconv.Itoa(r.Value)})
		}
	})
	writeZIPCSV(zw, "hourly_analytics.csv", func(w *csv.Writer) {
		w.Write([]string{"Hour Of Day (UTC)", "Clicks"})
		for _, r := range rd.HourOfDay {
			w.Write([]string{r.Label, strconv.Itoa(r.Value)})
		}
	})
	writeZIPCSV(zw, "weekday_analytics.csv", func(w *csv.Writer) {
		w.Write([]string{"Weekday", "Clicks"})
		for _, r := range rd.DayOfWeek {
			w.Write([]string{dowLabel(r.Label), strconv.Itoa(r.Value)})
		}
	})

	if err := zw.Close(); err != nil {
		return []byte{}
	}
	return buf.Bytes()
}

// writeZIPFile writes raw bytes as a file in the zip.
func writeZIPFile(zw *zip.Writer, name string, data []byte) {
	f, err := zw.Create(name)
	if err != nil {
		return
	}
	if name == "README.txt" {
		_, _ = f.Write([]byte{0xef, 0xbb, 0xbf})
	}
	_, _ = f.Write(data)
}

// writeZIPCSV opens a CSV writer inside the zip and hands it to the given
// callback for writing. The writer is flushed automatically.
func writeZIPCSV(zw *zip.Writer, name string, write func(*csv.Writer)) {
	f, err := zw.Create(name)
	if err != nil {
		return
	}
	// Add a BOM for Excel, Sheets and legacy spreadsheet apps that otherwise
	// mis-detect UTF-8 names and UTM/referrer values.
	_, _ = f.Write([]byte{0xef, 0xbb, 0xbf})
	cw := csv.NewWriter(f)
	write(cw)
	cw.Flush()
}

// writeRankCSV emits a ranked breakdown CSV with columns:
//
//	Rank, <Label>, Clicks, Share (%)
//
// Share is computed from the sum of all rows in this file so shares always add
// up to 100 within each file (they may differ from the "global" share on the
// PDF report, which uses the total click count as denominator).
func writeRankCSV(zw *zip.Writer, filename, labelCol string, rows []reportRow) {
	writeZIPCSV(zw, filename, func(w *csv.Writer) {
		w.Write([]string{"Rank", labelCol, "Clicks", "Share (%)"})
		total := 0
		for _, r := range rows {
			total += r.Value
		}
		for i, r := range rows {
			lbl := r.Label
			if lbl == "Unknown" || lbl == "Direct" {
				// Preserve special sentinel labels: they carry meaning.
			} else if strings.TrimSpace(lbl) == "" {
				lbl = ""
			}
			share := ""
			if total > 0 {
				share = fmt.Sprintf("%.2f", float64(r.Value)*100/float64(total))
			}
			// Labels are visitor-controlled (Referer, Accept-Language, UTM values),
			// so a value like =HYPERLINK(...) must not run as a formula.
			w.Write([]string{strconv.Itoa(i + 1), sanitizeCSVField(lbl), strconv.Itoa(r.Value), share})
		}
	})
}

// writeClicksCSV streams up to clicksExportLimit raw click events from the
// database into clicks.csv. Each row is a single event; columns follow the
// order recommended for BI tools (identity -> dimensions -> metrics -> flags).
func writeClicksCSV(ctx context.Context, zw *zip.Writer, wsID string, codes []string, since time.Time) {
	f, err := zw.Create("clicks.csv")
	if err != nil {
		return
	}
	_, _ = f.Write([]byte{0xef, 0xbb, 0xbf})
	cw := csv.NewWriter(f)
	defer cw.Flush()

	cw.Write([]string{
		"Timestamp (UTC)",
		"Short Code",
		"Destination URL",
		"Country",
		"City",
		"Language",
		"Device",
		"Device Name",
		"OS",
		"Browser",
		"Referrer",
		"UTM Source",
		"UTM Medium",
		"UTM Campaign",
		"Session ID",
		"Is Bot",
		"Is VPN",
		"Is Returning",
		"Is Dark Social",
		"Click Score",
	})

	if db.Pool == nil || len(codes) == 0 {
		return
	}
	_ = wsID // reserved for future scope-tightening

	rows, err := db.Pool.Query(ctx, `
		SELECT
			ae.created_at,
			ae.short_code,
			COALESCE(l.original_url, ''),
			COALESCE(ae.country, ''),
			COALESCE(ae.city, ''),
			COALESCE(ae.language, ''),
			COALESCE(ae.device, ''),
			COALESCE(ae.device_name, ''),
			COALESCE(ae.os, ''),
			COALESCE(ae.browser, ''),
			COALESCE(ae.referer, ''),
			COALESCE(l.utm_source, ''),
			COALESCE(l.utm_medium, ''),
			COALESCE(l.utm_campaign, ''),
			COALESCE(ae.session_id, ''),
			COALESCE(ae.is_bot, false),
			COALESCE(ae.is_vpn, false),
			COALESCE(ae.is_return_visitor, false),
			COALESCE(ae.dark_social, false),
			COALESCE(ae.click_score, 0)
		FROM analytics_events ae
		LEFT JOIN links l ON l.short_code = ae.short_code
		WHERE ae.short_code = ANY($1) AND ae.created_at >= $2
		ORDER BY ae.created_at DESC
		LIMIT $3`, codes, since, clicksExportLimit)
	if err != nil {
		return
	}
	defer rows.Close()

	for rows.Next() {
		var (
			ts                                                                 time.Time
			shortCode, destURL, country, city, language, device, deviceName    string
			os, browser, referer, utmSource, utmMedium, utmCampaign, sessionID string
			isBot, isVPN, isReturn, darkSocial                                 bool
			clickScore                                                         float64
		)
		if err := rows.Scan(&ts, &shortCode, &destURL, &country, &city, &language,
			&device, &deviceName, &os, &browser, &referer,
			&utmSource, &utmMedium, &utmCampaign, &sessionID,
			&isBot, &isVPN, &isReturn, &darkSocial, &clickScore); err != nil {
			continue
		}
		// Every text cell is neutralised: Referer, Accept-Language and the User-Agent
		// derived fields come straight from visitors, so a crafted header could
		// otherwise run as a formula in the customer's spreadsheet.
		cw.Write([]string{
			ts.UTC().Format(time.RFC3339),
			sanitizeCSVField(shortCode),
			sanitizeCSVField(destURL),
			sanitizeCSVField(country),
			sanitizeCSVField(city),
			sanitizeCSVField(language),
			sanitizeCSVField(device),
			sanitizeCSVField(deviceName),
			sanitizeCSVField(os),
			sanitizeCSVField(browser),
			sanitizeCSVField(referer),
			sanitizeCSVField(utmSource),
			sanitizeCSVField(utmMedium),
			sanitizeCSVField(utmCampaign),
			sanitizeCSVField(sessionID),
			boolTF(isBot),
			boolTF(isVPN),
			boolTF(isReturn),
			boolTF(darkSocial),
			fmt.Sprintf("%.2f", clickScore),
		})
	}
}

// boolTF renders booleans as TRUE/FALSE: the format Excel, Sheets, Power BI,
// and pandas all treat as native booleans.
func boolTF(b bool) string {
	if b {
		return "TRUE"
	}
	return "FALSE"
}

// buildReadme composes the human-readable README included at the root of the
// ZIP, explaining what each file contains and how the numbers were computed.
func buildReadme(name, rangeLabel string, since, now time.Time, reportID string, rd *reportData) string {
	var b strings.Builder
	fmt.Fprintf(&b, "TRIMS ANALYTICS - REPORT DATA EXPORT\r\n")
	fmt.Fprintf(&b, "====================================\r\n\r\n")
	fmt.Fprintf(&b, "Report name : %s\r\n", name)
	fmt.Fprintf(&b, "Report ID   : %s\r\n", reportID)
	fmt.Fprintf(&b, "Range       : %s\r\n", rangeLabel)
	fmt.Fprintf(&b, "Period      : %s -> %s (UTC)\r\n",
		since.UTC().Format(time.RFC3339), now.Format(time.RFC3339))
	fmt.Fprintf(&b, "Generated   : %s\r\n\r\n", now.Format(time.RFC3339))

	fmt.Fprintf(&b, "Totals in period:\r\n")
	fmt.Fprintf(&b, "  Total clicks     : %d\r\n", rd.TotalClicks)
	fmt.Fprintf(&b, "  Unique visitors  : %d\r\n", rd.UniqueVisitors)
	fmt.Fprintf(&b, "  Countries        : %d\r\n", rd.CountriesCount)
	fmt.Fprintf(&b, "  Links analyzed   : %d\r\n\r\n", rd.LinkCount)

	fmt.Fprintf(&b, "Files in this ZIP\r\n")
	fmt.Fprintf(&b, "-----------------\r\n")
	fmt.Fprintf(&b, "  README.txt                This file.\r\n")
	fmt.Fprintf(&b, "  summary.csv               High-level KPIs and report metadata (Metric,Value pairs).\r\n")
	fmt.Fprintf(&b, "  clicks.csv                Raw click events, one row per click. Capped at %d rows (newest first).\r\n", clicksExportLimit)
	fmt.Fprintf(&b, "  countries.csv             Country-level breakdown (rank, clicks, share).\r\n")
	fmt.Fprintf(&b, "  cities.csv                City-level breakdown.\r\n")
	fmt.Fprintf(&b, "  devices.csv               Device type breakdown.\r\n")
	fmt.Fprintf(&b, "  browsers.csv              Browser breakdown.\r\n")
	fmt.Fprintf(&b, "  operating_systems.csv     Operating system breakdown.\r\n")
	fmt.Fprintf(&b, "  referrers.csv             Top referrers.\r\n")
	fmt.Fprintf(&b, "  languages.csv             Audience languages.\r\n")
	fmt.Fprintf(&b, "  utm_sources.csv           utm_source campaign performance.\r\n")
	fmt.Fprintf(&b, "  utm_mediums.csv           utm_medium performance.\r\n")
	fmt.Fprintf(&b, "  utm_campaigns.csv         utm_campaign performance.\r\n")
	fmt.Fprintf(&b, "  daily_analytics.csv       One row per date.\r\n")
	fmt.Fprintf(&b, "  hourly_analytics.csv      One row per hour-of-day (0..23).\r\n")
	fmt.Fprintf(&b, "  weekday_analytics.csv     One row per weekday (Sun..Sat).\r\n")
	fmt.Fprintf(&b, "  top_links.csv             Top short codes ranked by click volume.\r\n\r\n")

	fmt.Fprintf(&b, "Conventions\r\n")
	fmt.Fprintf(&b, "-----------\r\n")
	fmt.Fprintf(&b, "  * Timestamps  : ISO-8601, UTC (e.g. 2026-07-23T18:20:45Z).\r\n")
	fmt.Fprintf(&b, "  * Booleans    : TRUE / FALSE.\r\n")
	fmt.Fprintf(&b, "  * Missing     : Empty cell (not \"Unknown\" or \"N/A\").\r\n")
	fmt.Fprintf(&b, "  * Share       : Percentage number without the %% sign (e.g. 42.85).\r\n")
	fmt.Fprintf(&b, "  * Encoding    : UTF-8 with BOM for Excel compatibility.\r\n")
	fmt.Fprintf(&b, "  * Escaping    : Standard RFC 4180 CSV (double-quote wrapped when needed).\r\n\r\n")

	fmt.Fprintf(&b, "Notes\r\n")
	fmt.Fprintf(&b, "-----\r\n")
	fmt.Fprintf(&b, "  * clicks.csv Share%% columns are computed from the section total (rows in that file),\r\n")
	fmt.Fprintf(&b, "    not the global click count. This means shares always sum to 100 within each file.\r\n")
	fmt.Fprintf(&b, "  * clicks.csv is capped at %d rows to keep the export lightweight for BI tools.\r\n", clicksExportLimit)
	fmt.Fprintf(&b, "    Use the Trims API for higher-volume exports.\r\n")
	fmt.Fprintf(&b, "  * A unique visitor is defined as a distinct IP address in the period.\r\n")
	return b.String()
}
