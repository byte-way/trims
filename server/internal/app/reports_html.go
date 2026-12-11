package app

import (
	"fmt"
	htmlpkg "html"
	"math"
	"strconv"
	"strings"
	"time"
)

// reportDonutPalette is grey on purpose: clients forward these reports to
// their own clients, and grey steps stay apart in print and greyscale without
// clashing with anyone's brand.
var reportDonutPalette = []string{"#09090B", "#3F3F46", "#71717A", "#A1A1AA", "#D4D4D8", "#E9E9EC"}

// renderReportHTMLv2 renders a clean, monochrome, print-ready analytics
// report. The layout is Bitly/Linear/Vercel-style: neutral
// dark surface, one accent color, real SVG charts (line + donut), and only
// sections backed by real data: no fabricated scores or generated prose.
// loc renders every timestamp in the requester's zone, matching the PDF. Passing
// nil means UTC. The zone is printed on the cover so a forwarded report is still
// self-describing.
func renderReportHTMLv2(name, rangeLabel, dateRange string, since time.Time, rd reportData, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	_ = dateRange
	start := time.Now()
	esc := htmlpkg.EscapeString
	page := &reportHTML{}

	total := rd.TotalClicks
	now := time.Now().In(loc)
	since = since.In(loc)
	tzLabel := loc.String()
	if abbr := now.Format("MST"); abbr != "" && abbr != tzLabel {
		tzLabel = abbr + " (" + tzLabel + ")"
	}

	// Derived metrics (all from real data)
	s := summarizeReport(total, rd, now, since)

	page.b.WriteString(`<!doctype html><html lang="en"><head><meta charset="utf-8">`)
	page.b.WriteString(`<meta name="viewport" content="width=device-width, initial-scale=1">`)
	page.b.WriteString(`<title>` + esc(name) + ` - Trims Report</title>`)
	writeReportStyles(&page.b)

	// Repeating print-only footer.
	page.b.WriteString(`<div class="pfoot"><span>Trims Analytics</span><span>` + esc(s.reportID) + `</span></div>`)

	// Toolbar. Both actions are plain <a> links so they work under a strict
	// CSP with no inline scripts. Each preserves any existing query string
	// (e.g. auth token) and just appends the format param.
	page.b.WriteString(`<div class="toolbar">`)
	page.b.WriteString(`<a class="btn ghost" href="?format=csv" title="Download raw data as a ZIP of CSVs (Excel / Sheets / BI-ready)">Download data (ZIP)</a>`)
	page.b.WriteString(`<a class="btn" href="?format=pdf">Save as PDF</a>`)
	page.b.WriteString(`</div>`)

	// Cover
	page.b.WriteString(`<div class="cover">`)
	page.b.WriteString(`<div class="topbar">`)
	// The actual brand mark: three descending bars, the same geometry as
	// components/brand/logo.tsx and public/icon.svg (widths 36/24/13 on a 48 grid).
	//
	// This was a violet rounded rectangle with two lines through it, not a recolour
	// of the logo but a different glyph altogether, on the cover page of the document
	// customers forward to their own clients.
	page.b.WriteString(`<div class="wordmark"><svg viewBox="0 0 48 48" fill="none"><rect x="6" y="9" width="36" height="7" rx="3.5" fill="#09090B"/><rect x="6" y="20.5" width="24" height="7" rx="3.5" fill="#09090B"/><rect x="6" y="32" width="13" height="7" rx="3.5" fill="#09090B"/></svg> TRIMS</div>`)
	page.b.WriteString(`<div>Analytics report</div>`)
	page.b.WriteString(`</div>`)

	page.b.WriteString(`<div class="cover-main">`)
	page.b.WriteString(`<div class="cover-eyebrow">` + esc(rangeLabel) + `</div>`)
	page.b.WriteString(`<h1>` + esc(name) + `</h1>`)
	page.b.WriteString(`<p class="cover-sub">A detailed breakdown of link performance, audience geography, traffic sources, and click quality across the reporting window.</p>`)

	page.b.WriteString(`<div class="cover-hero"><div class="n">` + formatThousands(total) + `</div><div class="cap">Total clicks<br>in period</div></div>`)

	page.b.WriteString(`<div class="cover-grid">`)
	page.b.WriteString(`<div class="cg"><div class="k">Reporting period</div><div class="v">` + esc(s.periodStart) + ` - ` + esc(s.periodEnd) + `</div></div>`)
	page.b.WriteString(`<div class="cg"><div class="k">Unique visitors</div><div class="v">` + formatThousands(rd.UniqueVisitors) + `</div></div>`)
	page.b.WriteString(`<div class="cg"><div class="k">Countries</div><div class="v">` + formatThousands(rd.CountriesCount) + `</div></div>`)
	page.b.WriteString(`<div class="cg"><div class="k">Report ID</div><div class="v">` + esc(s.reportID) + `</div></div>`)
	page.b.WriteString(`</div>`)
	page.b.WriteString(`</div>`)

	page.b.WriteString(`<div class="cover-foot"><span>Generated ` + esc(now.Format("2 January 2006 · 15:04")+" "+tzLabel) + `</span><span>trims.app</span></div>`)
	page.b.WriteString(`</div>`)

	// 01 · Overview
	page.b.WriteString(`<section class="first"><div class="section-num">01 - Overview</div>`)
	page.b.WriteString(`<h2>Key metrics</h2>`)
	page.b.WriteString(`<p class="lead">A snapshot of the numbers that matter most this period.</p>`)
	page.b.WriteString(`<div class="kpis">`)
	page.kpi("Total clicks", formatThousands(total), "period total")
	page.kpi("Unique visitors", formatThousands(rd.UniqueVisitors), fmt.Sprintf("%.0f%% of clicks", s.uniqRate))
	page.kpi("Countries", formatThousands(rd.CountriesCount), "geographic reach")
	page.kpi("Growth", s.growthBadge, "vs previous period")
	page.kpi("Human traffic", fmt.Sprintf("%.1f%%", s.humanPct), formatThousands(rd.HumanClicks)+" clicks")
	page.kpi("Bot / filtered", fmt.Sprintf("%.1f%%", s.botPct), formatThousands(rd.BotClicks)+" clicks")
	page.kpi("Peak hour", esc(s.peakHourLabel), fmt.Sprintf("%s clicks", formatThousands(s.peakHourVal)))
	page.kpi("Returning", fmt.Sprintf("%.0f%%", s.retRatio), formatThousands(rd.ReturnVisits)+" repeat clicks")
	page.b.WriteString(`</div></section>`)

	// 02 · clicks over time   (02-06 are skipped when deselected)
	page.clicksSection(rd, total, s)

	// 04 · Geography
	if !rd.Hidden["geography"] {
		page.b.WriteString(`<section><div class="section-num">04 - Geography</div>`)
		page.b.WriteString(`<h2>Where your audience is</h2>`)
		page.b.WriteString(`<p class="lead">Top countries and cities by click volume. ` + esc(s.topCountry) + ` is currently leading.</p>`)
		page.b.WriteString(`<div class="grid2">`)
		page.b.WriteString(`<div><div class="sub">Top countries</div>`)
		page.rankTable("Country", rd.Countries, 10)
		page.b.WriteString(`</div><div><div class="sub">Top cities</div>`)
		page.rankTable("City", rd.Cities, 10)
		page.b.WriteString(`</div></div></section>`)
	}

	// 05 · Devices & tech
	if !rd.Hidden["devices"] {
		page.b.WriteString(`<section><div class="section-num">05 - Devices & technology</div>`)
		page.b.WriteString(`<h2>What visitors are using</h2>`)
		page.b.WriteString(`<p class="lead">The mix of devices, browsers, and operating systems visiting your links.</p>`)
		page.b.WriteString(`<div class="sub">Device breakdown</div>`)
		page.donutChart(formatThousands(total), "clicks", rd.Devices, 6)
		page.b.WriteString(`<div class="grid2" style="margin-top:20px">`)
		page.b.WriteString(`<div><div class="sub">Browsers</div>`)
		page.rankTable("Browser", rd.Browsers, 10)
		page.b.WriteString(`</div><div><div class="sub">Operating systems</div>`)
		page.rankTable("OS", rd.OS, 10)
		page.b.WriteString(`</div></div></section>`)
	}

	// 06 · Traffic sources
	if !rd.Hidden["referrers"] {
		page.b.WriteString(`<section><div class="section-num">06 - Traffic sources</div>`)
		page.b.WriteString(`<h2>Where clicks come from</h2>`)
		page.b.WriteString(`<p class="lead">Referrers grouped into channels, plus the raw top sources sending traffic.</p>`)
		if len(s.channels) > 0 {
			page.b.WriteString(`<div class="sub">By channel</div>`)
			page.donutChart(formatThousands(reportRowsSum(s.channels)), "clicks", s.channels, 6)
		}
		page.b.WriteString(`<div class="sub" style="margin-top:22px">Top referrers</div>`)
		page.rankTable("Referrer", rd.Referrers, 15)
		page.b.WriteString(`</section>`)
	}

	// 07 · Utm attribution
	page.utmSection(rd)

	// 08 · Languages
	if len(rd.Languages) > 0 {
		page.b.WriteString(`<section><div class="section-num">08 - Languages</div>`)
		page.b.WriteString(`<h2>Audience languages</h2>`)
		page.b.WriteString(`<p class="lead">The browser languages your visitors are set to.</p>`)
		page.rankTable("Language", rd.Languages, 12)
		page.b.WriteString(`</section>`)
	}

	// 09 · Traffic quality
	page.b.WriteString(`<section><div class="section-num">09 - Traffic quality</div>`)
	page.b.WriteString(`<h2>Human vs automated traffic</h2>`)
	page.b.WriteString(`<p class="lead">A breakdown of legitimate clicks versus bots, VPN/proxy traffic, and dark-social visits.</p>`)
	qRows := []reportRow{
		{Label: "Human", Value: rd.HumanClicks},
		{Label: "Bot / filtered", Value: rd.BotClicks},
	}
	page.donutChart(fmt.Sprintf("%.1f%%", s.humanPct), "human", qRows, 2)
	page.b.WriteString(`<div class="kpis c3" style="margin-top:20px">`)
	page.kpi("Bot / filtered", fmt.Sprintf("%.1f%%", s.botPct), formatThousands(rd.BotClicks)+" clicks")
	page.kpi("VPN / proxy", fmt.Sprintf("%.1f%%", s.vpnPct), formatThousands(rd.VPNClicks)+" clicks")
	page.kpi("Dark social", fmt.Sprintf("%.1f%%", s.darkPct), formatThousands(rd.DarkSocial)+" clicks")
	page.b.WriteString(`</div></section>`)

	// 10 · CONVERSIONS (only if any real data)
	page.conversionsSection(rd, total)

	// 11 · Top links
	if len(rd.TopLinks) > 0 {
		page.b.WriteString(`<section><div class="section-num">11 - Top links</div>`)
		page.b.WriteString(`<h2>Best performing links</h2>`)
		page.b.WriteString(`<p class="lead">The ` + strconv.Itoa(minInt(len(rd.TopLinks), 25)) + ` links driving the most clicks this period.</p>`)
		page.rankTable("Short code", rd.TopLinks, 25)
		page.b.WriteString(`</section>`)
	}

	// 12 · Recent activity
	page.recentSection(rd)

	// 13 · Appendix
	page.b.WriteString(`<section><div class="section-num">13 - Appendix</div>`)
	page.b.WriteString(`<h2>Definitions & methodology</h2>`)
	page.b.WriteString(`<div class="sub">Definitions</div>`)
	page.b.WriteString(`<div class="card" style="padding:22px 24px"><div class="defs">`)
	defs := [][2]string{
		{"Total clicks", "All redirect events recorded for the link(s) in the period."},
		{"Unique visitor", "A distinct IP address seen in the period."},
		{"Returning visitor", "An IP that clicked more than once in the period."},
		{"Human click", "A click not flagged by bot-detection heuristics."},
		{"Bot / filtered", "Traffic identified as automated or non-human."},
		{"VPN / proxy", "Clicks routed through anonymizing networks."},
		{"Dark social", "Direct traffic with no measurable referrer (e.g. DMs)."},
		{"Referrer channel", "Bucketing of referrer hosts into Search, Social, Direct, etc."},
		{"UTM", "Campaign tags (source, medium, campaign) attached to the link."},
		{"Growth", "Change in total clicks vs the previous equal-length period."},
	}
	for _, d := range defs {
		page.b.WriteString(`<div class="d"><b>` + esc(d[0]) + `</b>` + esc(d[1]) + `</div>`)
	}
	page.b.WriteString(`</div></div>`)

	page.b.WriteString(`<div class="sub" style="margin-top:26px">Report metadata</div>`)
	page.b.WriteString(`<div class="card"><table class="metatable"><tbody>`)
	meta := [][2]string{
		{"Generated at", now.Format("2 January 2006 · 15:04:05 UTC")},
		{"Report ID", s.reportID},
		{"Timezone", "UTC"},
		{"Range", rangeLabel},
		{"Date range", s.periodStart + " - " + s.periodEnd},
		{"Links analyzed", formatThousands(rd.LinkCount)},
		{"Clicks scanned", formatThousands(total)},
		{"Processing time", fmt.Sprintf("%d ms", time.Since(start).Milliseconds())},
	}
	for _, m := range meta {
		page.b.WriteString(`<tr><td>` + esc(m[0]) + `</td><td>` + esc(m[1]) + `</td></tr>`)
	}
	page.b.WriteString(`</tbody></table></div></section>`)

	// Footer
	page.b.WriteString(`<div class="foot"><span>Generated by Trims</span><span>trims.app · &copy; ` + now.Format("2006") + `</span></div>`)

	page.b.WriteString(`</div>`)
	// Toolbar buttons are plain <a> links now (no scripts required).
	page.b.WriteString(`</body></html>`)
	return page.b.String()
}

// reportSummary holds the headline numbers a report shows.
type reportSummary struct {
	botPct, humanPct, vpnPct, darkPct, retRatio, uniqRate float64
	avgD, medD, maxD, minD                                int
	peakHourLabel, bestDay, topCountry                    string
	peakHourVal, bestDayVal                               int
	channels                                              []reportRow
	reportID, growthBadge, periodStart, periodEnd         string
}

// summarizeReport works out the headline numbers a report shows.
func summarizeReport(total int, rd reportData, now, since time.Time) (s reportSummary) {
	pctOf := func(v int) float64 {
		if total <= 0 {
			return 0
		}
		return float64(v) * 100 / float64(total)
	}
	// total is human-only (bots are excluded from report counts); the bot share
	// is over human + bot clicks.
	s.botPct = 0.0
	if all := rd.HumanClicks + rd.BotClicks; all > 0 {
		s.botPct = float64(rd.BotClicks) * 100 / float64(all)
	}
	s.humanPct = 100 - s.botPct
	if total == 0 && rd.BotClicks == 0 {
		s.humanPct = 0
	}
	s.vpnPct = pctOf(rd.VPNClicks)
	s.darkPct = pctOf(rd.DarkSocial)
	s.retRatio = pctOf(rd.ReturnVisits)
	s.uniqRate = pctOf(rd.UniqueVisitors)
	growth, growthKnown := 0.0, rd.PrevClicks > 0
	if growthKnown {
		growth = float64(total-rd.PrevClicks) / float64(rd.PrevClicks) * 100
	}
	s.avgD, s.medD, s.maxD, s.minD = dailyStatsReport(rd.Daily)

	// Peak-hour + best-weekday summary chips (real data only).
	s.peakHourLabel, s.peakHourVal = "—", 0
	for _, r := range rd.HourOfDay {
		if r.Value > s.peakHourVal {
			s.peakHourVal = r.Value
			s.peakHourLabel = hourLabel(r.Label)
		}
	}
	s.bestDay, s.bestDayVal = "—", -1
	for _, r := range rd.DayOfWeek {
		if s.bestDayVal < 0 || r.Value > s.bestDayVal {
			s.bestDayVal = r.Value
			s.bestDay = dowLabel(r.Label)
		}
	}
	s.topCountry = "—"
	if len(rd.Countries) > 0 {
		s.topCountry = rd.Countries[0].Label
	}

	// Referrer channel categories (Search / Social / Direct / etc.).
	cat := map[string]int{}
	for _, r := range rd.Referrers {
		cat[classifyReferrer(r.Label)] += r.Value
	}
	catOrder := []string{"Search", "Social", "Direct", "Referral", "Messaging", "Email"}
	s.channels = []reportRow{}
	for _, k := range catOrder {
		if cat[k] > 0 {
			s.channels = append(s.channels, reportRow{Label: k, Value: cat[k]})
		}
	}

	s.reportID = "RPT-" + strings.ToUpper(strconv.FormatInt(now.UnixNano(), 36))

	// Growth badge (inline HTML: safe, values are numeric).
	s.growthBadge = "&mdash;"
	if growthKnown {
		if growth >= 0 {
			s.growthBadge = `<span class="up">&uarr; ` + fmt.Sprintf("%.0f%%", growth) + `</span>`
		} else {
			s.growthBadge = `<span class="down">&darr; ` + fmt.Sprintf("%.0f%%", -growth) + `</span>`
		}
	}

	s.periodStart = since.Format("2 Jan 2006")
	s.periodEnd = now.Format("2 Jan 2006")

	return s
}

// reportHTML collects the HTML of one report.
type reportHTML struct {
	b strings.Builder
}

// reportRowsSum adds up the values of rows.
func reportRowsSum(rows []reportRow) int {
	t := 0
	for _, r := range rows {
		t += r.Value
	}
	if t == 0 {
		return 1
	}
	return t
}

// reportRowsMax returns the largest value in rows, at least 1.
func reportRowsMax(rows []reportRow) int {
	m := 0
	for _, r := range rows {
		if r.Value > m {
			m = r.Value
		}
	}
	if m == 0 {
		return 1
	}
	return m
}

// reportPct formats v as a share of total with one decimal.
func reportPct(v, total int) string {
	if total <= 0 {
		return "0.0%"
	}
	return fmt.Sprintf("%.1f%%", float64(v)*100/float64(total))
}

// lineChart draws an SVG line chart with an area fill.
func (p *reportHTML) lineChart(rows []reportRow, labelFn func(string) string) {
	if len(rows) == 0 {
		p.b.WriteString(`<div class="card"><div class="empty">No data for this period.</div></div>`)
		return
	}
	n := len(rows)
	m := reportRowsMax(rows)
	vbW, vbH := 900.0, 220.0
	padL, padR, padT, padB := 44.0, 16.0, 16.0, 32.0
	plotW := vbW - padL - padR
	plotH := vbH - padT - padB
	xOf := func(i int) float64 {
		if n == 1 {
			return padL + plotW/2
		}
		return padL + float64(i)*plotW/float64(n-1)
	}
	yOf := func(v int) float64 {
		return padT + plotH - float64(v)/float64(m)*plotH
	}
	var line, area strings.Builder
	for i, r := range rows {
		x, y := xOf(i), yOf(r.Value)
		sep := " L"
		if i == 0 {
			sep = "M"
		}
		line.WriteString(fmt.Sprintf("%s%.1f,%.1f", sep, x, y))
	}
	area.WriteString(line.String())
	area.WriteString(fmt.Sprintf(" L%.1f,%.1f L%.1f,%.1f Z", xOf(n-1), padT+plotH, xOf(0), padT+plotH))

	p.b.WriteString(`<div class="card chartcard"><svg viewBox="0 0 900 220" preserveAspectRatio="none" width="100%" height="220">`)
	// Defs: area gradient.
	//
	// SVG cannot read the CSS custom properties above, so every colour in these
	// charts is a literal and has to be changed by hand alongside :root. That is
	// how the whole report stayed dark and violet after the product went light
	// and monochrome. scripts/check-report-theme.mjs fails the build if a
	// dark-theme literal reappears anywhere in this file.
	p.b.WriteString(`<defs><linearGradient id="lg" x1="0" x2="0" y1="0" y2="1"><stop offset="0%" stop-color="#09090B" stop-opacity="0.14"/><stop offset="100%" stop-color="#09090B" stop-opacity="0"/></linearGradient></defs>`)
	// Grid lines + Y labels (4 divisions).
	for g := 0; g <= 4; g++ {
		y := padT + float64(g)*plotH/4
		p.b.WriteString(fmt.Sprintf(`<line x1="%.1f" x2="%.1f" y1="%.1f" y2="%.1f" stroke="rgba(0,0,0,.08)" stroke-width="1"/>`, padL, vbW-padR, y, y))
		val := m * (4 - g) / 4
		p.b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" fill="#5F5F5F" font-size="10" text-anchor="end" font-family="Inter,sans-serif">%s</text>`, padL-8, y+3, formatThousands(val)))
	}
	// Area + line.
	p.b.WriteString(`<path d="` + area.String() + `" fill="url(#lg)"/>`)
	p.b.WriteString(`<path d="` + line.String() + `" fill="none" stroke="#09090B" stroke-width="2" stroke-linejoin="round" stroke-linecap="round"/>`)
	// Points.
	for i, r := range rows {
		x, y := xOf(i), yOf(r.Value)
		p.b.WriteString(fmt.Sprintf(`<circle cx="%.1f" cy="%.1f" r="2.5" fill="#09090B"/>`, x, y))
		_ = i
	}
	// X labels (every Nth).
	labelEvery := 1
	if n > 12 {
		labelEvery = (n + 7) / 8
	}
	for i, r := range rows {
		if i%labelEvery != 0 && i != n-1 {
			continue
		}
		x := xOf(i)
		p.b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" fill="#5F5F5F" font-size="10" text-anchor="middle" font-family="Inter,sans-serif">%s</text>`, x, vbH-10, htmlpkg.EscapeString(labelFn(r.Label))))
	}
	p.b.WriteString(`</svg></div>`)
}

// barChart draws an evenly spaced SVG bar chart.
func (p *reportHTML) barChart(rows []reportRow, labelFn func(string) string) {
	if len(rows) == 0 {
		p.b.WriteString(`<div class="card"><div class="empty">No data for this period.</div></div>`)
		return
	}
	n := len(rows)
	m := reportRowsMax(rows)
	vbW, vbH := 900.0, 200.0
	padL, padR, padT, padB := 44.0, 16.0, 16.0, 32.0
	plotW := vbW - padL - padR
	plotH := vbH - padT - padB
	barW := plotW / float64(n) * 0.62
	gap := plotW / float64(n) * 0.38
	p.b.WriteString(`<div class="card chartcard"><svg viewBox="0 0 900 200" preserveAspectRatio="none" width="100%" height="200">`)
	// Grid.
	for g := 0; g <= 4; g++ {
		y := padT + float64(g)*plotH/4
		p.b.WriteString(fmt.Sprintf(`<line x1="%.1f" x2="%.1f" y1="%.1f" y2="%.1f" stroke="rgba(0,0,0,.08)" stroke-width="1"/>`, padL, vbW-padR, y, y))
		val := m * (4 - g) / 4
		p.b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" fill="#5F5F5F" font-size="10" text-anchor="end" font-family="Inter,sans-serif">%s</text>`, padL-8, y+3, formatThousands(val)))
	}
	labelEvery := 1
	if n > 14 {
		labelEvery = (n + 9) / 10
	}
	for i, r := range rows {
		h := float64(r.Value) / float64(m) * plotH
		if h < 1 && r.Value > 0 {
			h = 1
		}
		x := padL + float64(i)*(barW+gap) + gap/2
		y := padT + plotH - h
		p.b.WriteString(fmt.Sprintf(`<rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="2" fill="#09090B" opacity="0.88"/>`, x, y, barW, h))
		if i%labelEvery == 0 {
			p.b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%.1f" fill="#5F5F5F" font-size="10" text-anchor="middle" font-family="Inter,sans-serif">%s</text>`, x+barW/2, vbH-10, htmlpkg.EscapeString(labelFn(r.Label))))
		}
	}
	p.b.WriteString(`</svg></div>`)
}

// donutChart draws an SVG donut chart with a legend.
func (p *reportHTML) donutChart(centerLabel, centerSub string, rows []reportRow, limit int) {
	if len(rows) == 0 {
		p.b.WriteString(`<div class="card"><div class="empty">No data for this period.</div></div>`)
		return
	}
	tot := reportRowsSum(rows)
	// Geometry: r=52, cx/cy=70 -> C = 2πr ~326.73
	C := 2 * math.Pi * 52
	p.b.WriteString(`<div class="card donutcard"><div class="donutwrap"><svg viewBox="0 0 140 140" width="160" height="160">`)
	// Track ring.
	p.b.WriteString(`<circle cx="70" cy="70" r="52" fill="none" stroke="rgba(0,0,0,.07)" stroke-width="18"/>`)
	offset := 0.0
	for i, r := range rows {
		if limit > 0 && i >= limit {
			break
		}
		frac := float64(r.Value) / float64(tot)
		if frac <= 0 {
			continue
		}
		segLen := frac * C
		color := reportDonutPalette[i%len(reportDonutPalette)]
		p.b.WriteString(fmt.Sprintf(`<circle cx="70" cy="70" r="52" fill="none" stroke="%s" stroke-width="18" stroke-dasharray="%.3f %.3f" stroke-dashoffset="%.3f" transform="rotate(-90 70 70)"/>`, color, segLen, C-segLen, -offset))
		offset += segLen
	}
	// Center text (real number, no fake claims).
	p.b.WriteString(`<text x="70" y="66" text-anchor="middle" fill="#141414" font-size="18" font-weight="600" font-family="Inter,sans-serif">` + htmlpkg.EscapeString(centerLabel) + `</text>`)
	p.b.WriteString(`<text x="70" y="82" text-anchor="middle" fill="#5F5F5F" font-size="9" font-family="Inter,sans-serif" letter-spacing="0.5">` + htmlpkg.EscapeString(centerSub) + `</text>`)
	p.b.WriteString(`</svg><div class="donutlegend">`)
	for i, r := range rows {
		if limit > 0 && i >= limit {
			break
		}
		lbl := r.Label
		if strings.TrimSpace(lbl) == "" {
			lbl = "Unknown"
		}
		color := reportDonutPalette[i%len(reportDonutPalette)]
		p.b.WriteString(`<div class="ll"><span class="lsw" style="background:` + color + `"></span><span class="lname">` + htmlpkg.EscapeString(lbl) + `</span><span class="lpct">` + reportPct(r.Value, tot) + `</span></div>`)
	}
	p.b.WriteString(`</div></div></div>`)
}

// rankTable writes a ranked table with a share bar per row.
func (p *reportHTML) rankTable(col string, rows []reportRow, limit int) {
	if len(rows) == 0 {
		p.b.WriteString(`<div class="card"><div class="empty">No data for this period.</div></div>`)
		return
	}
	tot := reportRowsSum(rows)
	m := reportRowsMax(rows)
	p.b.WriteString(`<div class="card"><table><thead><tr><th class="rank">#</th><th>` + htmlpkg.EscapeString(col) + `</th><th class="num">Clicks</th><th style="width:32%"></th><th class="num">Share</th></tr></thead><tbody>`)
	for i, r := range rows {
		if limit > 0 && i >= limit {
			break
		}
		w := r.Value * 100 / m
		lbl := r.Label
		if strings.TrimSpace(lbl) == "" {
			lbl = "Unknown"
		}
		p.b.WriteString(`<tr><td class="rank">` + strconv.Itoa(i+1) + `</td>`)
		p.b.WriteString(`<td>` + htmlpkg.EscapeString(lbl) + `</td>`)
		p.b.WriteString(`<td class="num">` + formatThousands(r.Value) + `</td>`)
		p.b.WriteString(`<td><div class="track"><span style="width:` + strconv.Itoa(w) + `%"></span></div></td>`)
		p.b.WriteString(`<td class="share">` + reportPct(r.Value, tot) + `</td></tr>`)
	}
	p.b.WriteString(`</tbody></table></div>`)
}

// kpi writes one headline number card.
func (p *reportHTML) kpi(label, value, hint string) {
	p.b.WriteString(`<div class="kpi"><div class="klabel">` + htmlpkg.EscapeString(label) + `</div><div class="kvalue">` + value + `</div>`)
	if hint != "" {
		p.b.WriteString(`<div class="khint">` + hint + `</div>`)
	}
	p.b.WriteString(`</div>`)
}

// writeReportStyles writes the report's CSS.
func writeReportStyles(b *strings.Builder) {
	b.WriteString(`<style>
/* Light monochrome, matching the product.
   These are the light-theme values from src/app/globals.css, not an approximation:
   the report is the artefact a customer forwards to their own client, so it being
   the only dark, purple-accented surface in the product read as a different tool.
   The ladder INVERTS from the dark original -- panel is BRIGHTER than the page,
   which is where the depth comes from, exactly as globals.css documents.
   --accent was a violet. There is no violet left in the product; charts and the
   mark are ink now. The retired values are listed in scripts/check-report-theme.mjs,
   which fails the build if any of them come back -- naming them here instead would
   trip that check on its own explanation. */
:root{
  --bg:#F7F8FA;--panel:#FFFFFF;--panel2:#F1F3F6;
  --hair:rgba(0,0,0,.10);--hair2:rgba(0,0,0,.06);
  --fg:#141414;--fg2:#383838;--fg3:#5F5F5F;
  --accent:#09090B;
}
*{box-sizing:border-box}
html,body{margin:0;padding:0}
body{font-family:'Inter','Geist',-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;color:var(--fg);background:var(--bg);-webkit-font-smoothing:antialiased;line-height:1.55;font-variant-numeric:tabular-nums;font-feature-settings:"cv02","cv03","cv04";}
.wrap{max-width:920px;margin:0 auto;padding:0 28px 80px;}
/* Toolbar */
.toolbar{position:sticky;top:0;z-index:20;display:flex;justify-content:flex-end;gap:8px;padding:14px 0;background:linear-gradient(to bottom,var(--bg) 70%,rgba(247,248,250,0));}
/* Primary button is ink with white text, the same inversion the app uses for
   --brand / --brand-ink. */
.btn{display:inline-flex;align-items:center;gap:6px;font-size:13px;font-weight:500;border-radius:6px;padding:7px 14px;cursor:pointer;border:1px solid var(--accent);background:var(--accent);color:#FFFFFF;transition:opacity .15s;}
.btn:hover{opacity:.85;}
.btn.ghost{background:var(--panel);color:var(--fg);border:1px solid var(--hair);}
.btn.ghost:hover{background:var(--panel2);}
/* Cover */
.cover{min-height:88vh;display:flex;flex-direction:column;justify-content:space-between;padding:70px 0 30px;}
.cover .topbar{display:flex;align-items:center;justify-content:space-between;font-size:12px;letter-spacing:.06em;color:var(--fg3);text-transform:uppercase;font-weight:500;}
.wordmark{display:flex;align-items:center;gap:8px;font-size:13px;font-weight:600;letter-spacing:.02em;color:var(--fg);text-transform:none;}
.wordmark svg{width:16px;height:16px;}
.cover-main{flex:1;display:flex;flex-direction:column;justify-content:center;max-width:720px;}
.cover-eyebrow{font-size:11px;letter-spacing:.12em;text-transform:uppercase;color:var(--accent);font-weight:600;margin-bottom:22px;display:inline-flex;align-items:center;gap:8px;}
.cover-eyebrow:before{content:"";width:6px;height:6px;background:var(--accent);border-radius:50%;}
.cover h1{font-size:48px;font-weight:600;letter-spacing:-.028em;margin:0 0 12px;color:var(--fg);line-height:1.08;}
.cover-sub{font-size:16px;color:var(--fg2);margin-bottom:56px;max-width:520px;line-height:1.55;}
.cover-hero{display:flex;align-items:baseline;gap:14px;margin-bottom:56px;}
.cover-hero .n{font-size:76px;font-weight:600;letter-spacing:-.035em;line-height:1;color:var(--fg);}
.cover-hero .cap{font-size:12px;letter-spacing:.08em;text-transform:uppercase;color:var(--fg3);font-weight:500;}
.cover-grid{display:grid;grid-template-columns:repeat(4,1fr);gap:0;border-top:1px solid var(--hair);padding-top:22px;}
.cover-grid .cg{padding-right:14px;}
.cover-grid .cg+.cg{border-left:1px solid var(--hair);padding-left:18px;}
.cover-grid .k{font-size:10.5px;letter-spacing:.07em;text-transform:uppercase;color:var(--fg3);font-weight:500;margin-bottom:6px;}
.cover-grid .v{font-size:13.5px;color:var(--fg);font-weight:500;line-height:1.35;}
.cover-foot{font-size:11.5px;color:var(--fg3);display:flex;justify-content:space-between;padding-top:24px;border-top:1px solid var(--hair);}
/* Sections */
section{padding:38px 0;border-top:1px solid var(--hair);}
section.first{border-top:none;padding-top:20px;}
.section-num{font-size:10.5px;letter-spacing:.11em;text-transform:uppercase;color:var(--fg3);font-weight:500;margin-bottom:6px;}
h2{font-size:22px;font-weight:600;letter-spacing:-.018em;margin:0 0 6px;color:var(--fg);}
.lead{color:var(--fg2);font-size:13.5px;margin:0 0 22px;max-width:640px;line-height:1.6;}
.sub{font-size:11px;text-transform:uppercase;letter-spacing:.06em;color:var(--fg3);font-weight:500;margin:22px 0 10px;}
.sub:first-child{margin-top:0;}
/* KPI cards — monochrome, uniform */
.kpis{display:grid;grid-template-columns:repeat(4,1fr);gap:1px;background:var(--hair);border:1px solid var(--hair);border-radius:10px;overflow:hidden;}
.kpis.c3{grid-template-columns:repeat(3,1fr);}
.kpis.c2{grid-template-columns:repeat(2,1fr);}
.kpi{background:var(--panel);padding:18px 20px;}
.klabel{font-size:11px;text-transform:uppercase;letter-spacing:.05em;color:var(--fg3);font-weight:500;}
.kvalue{font-size:28px;font-weight:600;letter-spacing:-.02em;margin-top:8px;line-height:1;color:var(--fg);}
.khint{font-size:11.5px;color:var(--fg2);margin-top:7px;}
.up{color:#22c55e;font-weight:500;}
.down{color:#ef4444;font-weight:500;}
/* Cards */
.card{background:var(--panel);border:1px solid var(--hair);border-radius:10px;overflow:hidden;}
.chartcard{padding:14px 6px 4px;}
.donutcard{padding:20px;}
.donutwrap{display:flex;align-items:center;gap:36px;flex-wrap:wrap;}
.donutlegend{flex:1;min-width:180px;display:flex;flex-direction:column;gap:9px;}
.donutlegend .ll{display:grid;grid-template-columns:12px 1fr auto;align-items:center;gap:10px;font-size:13px;}
.donutlegend .lsw{width:10px;height:10px;border-radius:2px;}
.donutlegend .lname{color:var(--fg);font-weight:500;}
.donutlegend .lpct{color:var(--fg2);font-variant-numeric:tabular-nums;}
.grid2{display:grid;grid-template-columns:1fr 1fr;gap:16px;}
.grid2>div{min-width:0;}
/* Tables */
table{width:100%;border-collapse:collapse;font-size:13px;}
th,td{text-align:left;padding:11px 16px;border-bottom:1px solid var(--hair2);vertical-align:middle;}
th{font-size:10.5px;text-transform:uppercase;letter-spacing:.05em;color:var(--fg3);font-weight:500;background:transparent;}
td{color:var(--fg);}
td.num,th.num{text-align:right;font-variant-numeric:tabular-nums;}
td.rank{color:var(--fg3);width:28px;font-variant-numeric:tabular-nums;font-size:12px;}
tr:last-child td{border-bottom:none;}
.track{position:relative;height:5px;background:var(--panel2);border-radius:3px;overflow:hidden;min-width:70px;}
.track>span{position:absolute;left:0;top:0;bottom:0;background:var(--accent);border-radius:3px;opacity:.85;}
.share{font-size:12.5px;color:var(--fg2);width:52px;text-align:right;font-variant-numeric:tabular-nums;}
.empty{color:var(--fg3);font-size:13px;padding:36px 20px;text-align:center;}
/* Chips */
.chips{display:grid;grid-template-columns:repeat(4,1fr);gap:1px;background:var(--hair);border:1px solid var(--hair);border-radius:10px;overflow:hidden;margin-top:16px;}
.chip{background:var(--panel);padding:14px 16px;}
.chip .k{font-size:10.5px;text-transform:uppercase;letter-spacing:.05em;color:var(--fg3);font-weight:500;}
.chip .v{font-size:18px;font-weight:600;color:var(--fg);margin-top:6px;letter-spacing:-.01em;}
/* Appendix */
.defs{display:grid;grid-template-columns:1fr 1fr;gap:14px 32px;}
.defs .d{font-size:12.5px;color:var(--fg2);line-height:1.5;}
.defs .d b{color:var(--fg);font-weight:600;display:block;margin-bottom:2px;font-size:13px;}
.metatable td:first-child{color:var(--fg3);width:220px;font-size:12.5px;}
.metatable td:last-child{font-variant-numeric:tabular-nums;}
.foot{margin-top:0;padding:26px 0 6px;color:var(--fg3);font-size:11.5px;display:flex;justify-content:space-between;flex-wrap:wrap;gap:8px;border-top:1px solid var(--hair);}
.pfoot{display:none;}
@page{margin:14mm;}
@media(max-width:700px){
  .wrap{width:100%;padding:0 16px 48px}
  .toolbar{position:sticky;top:0;justify-content:stretch;gap:6px;padding:10px 0}
  .toolbar .btn{flex:1;justify-content:center;padding:9px 10px;font-size:12px;text-align:center}
  .cover{min-height:auto;padding:28px 0 24px}
  .cover h1{font-size:36px}
  .cover-sub{font-size:14px;margin-bottom:32px}
  .cover-hero{margin-bottom:32px}
  .cover-hero .n{font-size:56px}
  .cover-grid{grid-template-columns:repeat(2,1fr);gap:16px 0}
  .cover-grid .cg:nth-child(3){border-left:none;padding-left:0}
  .cover-grid .cg:nth-child(n+3){padding-top:12px;border-top:1px solid var(--hair)}
  .cover-foot{gap:12px}
  section{padding:28px 0}
  h2{font-size:20px}
  .kpis,.kpis.c3,.kpis.c2{grid-template-columns:repeat(2,1fr)}
  .kpi{padding:15px 12px}
  .kvalue{font-size:24px}
  .grid2{grid-template-columns:1fr}
  .chips{grid-template-columns:repeat(2,1fr)!important}
  .chip{padding:12px}
  .donutwrap{gap:16px}
  .donutwrap svg{width:132px;height:132px}
  .donutlegend{min-width:150px}
  table{display:block;width:100%;overflow-x:auto;white-space:nowrap}
  th,td{padding:9px 10px}
  .defs{grid-template-columns:1fr}
  .foot{display:flex}
  .chartcard svg{height:180px}
}
@media(max-width:420px){
  .cover h1{font-size:32px}
  .cover-hero .n{font-size:48px}
  .cover-grid{grid-template-columns:1fr}
  .cover-grid .cg+.cg{border-left:none;padding-left:0;border-top:1px solid var(--hair);padding-top:12px}
  .kpis,.kpis.c3,.kpis.c2{grid-template-columns:1fr}
  .chips{grid-template-columns:1fr!important}
}
@media print{
  .toolbar{display:none!important}
  .wrap{padding:0;max-width:none}
  /* White on paper, not the page grey. print-color-adjust:exact below forces
     backgrounds to print, and a full-bleed #F7F8FA wash costs ink for nothing --
     the card borders already carry the structure. */
  body{background:#FFFFFF;}
  .cover{min-height:auto;break-after:page;padding:20px 0;}
  section{break-before:page;border-top:none;padding-top:6px;}
  section.first{break-before:auto;}
  .kpi,.card,.chip,.donutcard,.chartcard{break-inside:avoid;}
  h2{break-after:avoid;}
  .pfoot{display:flex;position:fixed;bottom:6mm;left:0;right:0;justify-content:space-between;font-size:9px;color:var(--fg3);padding:0 14mm;}
  *{-webkit-print-color-adjust:exact!important;print-color-adjust:exact!important}
}
</style></head><body><div class="wrap">`)
}

// clicksSection writes the clicks-over-time and time-pattern sections.
func (p *reportHTML) clicksSection(rd reportData, total int, s reportSummary) {
	esc := htmlpkg.EscapeString
	if !rd.Hidden["clicks"] {
		p.b.WriteString(`<section><div class="section-num">02 - Clicks over time</div>`)
		p.b.WriteString(`<h2>Daily trend</h2>`)
		p.b.WriteString(`<p class="lead">Click volume day by day. Peaks and dips help identify when your audience is active.</p>`)
		p.lineChart(rd.Daily, shortDayLabel)
		p.b.WriteString(`<div class="chips">`)
		p.b.WriteString(`<div class="chip"><div class="k">Total</div><div class="v">` + formatThousands(total) + `</div></div>`)
		p.b.WriteString(`<div class="chip"><div class="k">Avg / day</div><div class="v">` + formatThousands(s.avgD) + `</div></div>`)
		p.b.WriteString(`<div class="chip"><div class="k">Median</div><div class="v">` + formatThousands(s.medD) + `</div></div>`)
		p.b.WriteString(`<div class="chip"><div class="k">Peak day</div><div class="v">` + formatThousands(s.maxD) + `</div></div>`)
		p.b.WriteString(`<div class="chip"><div class="k">Quietest</div><div class="v">` + formatThousands(s.minD) + `</div></div>`)
		p.b.WriteString(`<div class="chip"><div class="k">Growth</div><div class="v">` + s.growthBadge + `</div></div>`)
		p.b.WriteString(`<div class="chip"><div class="k">Unique</div><div class="v">` + formatThousands(rd.UniqueVisitors) + `</div></div>`)
		p.b.WriteString(`<div class="chip"><div class="k">Returning</div><div class="v">` + fmt.Sprintf("%.0f%%", s.retRatio) + `</div></div>`)
		p.b.WriteString(`</div></section>`)

		// 03 · Time patterns
		p.b.WriteString(`<section><div class="section-num">03 - Time patterns</div>`)
		p.b.WriteString(`<h2>When people click</h2>`)
		p.b.WriteString(`<p class="lead">Traffic distribution by hour of day and day of week (UTC).</p>`)
		p.b.WriteString(`<div class="sub">By hour of day</div>`)
		p.barChart(rd.HourOfDay, hourLabel)
		p.b.WriteString(`<div class="sub">By day of week</div>`)
		p.barChart(rd.DayOfWeek, dowLabel)
		if s.peakHourVal > 0 || s.bestDayVal > 0 {
			p.b.WriteString(`<div class="chips" style="grid-template-columns:repeat(2,1fr)">`)
			p.b.WriteString(`<div class="chip"><div class="k">Peak hour</div><div class="v">` + esc(s.peakHourLabel) + `</div></div>`)
			p.b.WriteString(`<div class="chip"><div class="k">Best day</div><div class="v">` + esc(s.bestDay) + `</div></div>`)
			p.b.WriteString(`</div>`)
		}
		p.b.WriteString(`</section>`)
	}
}

// utmSection writes the UTM attribution section.
func (p *reportHTML) utmSection(rd reportData) {
	if len(rd.UTMSources) > 0 || len(rd.UTMMediums) > 0 || len(rd.UTMCampaigns) > 0 {
		p.b.WriteString(`<section><div class="section-num">07 - UTM attribution</div>`)
		p.b.WriteString(`<h2>Campaign performance</h2>`)
		p.b.WriteString(`<p class="lead">Traffic broken down by the UTM parameters attached to your links.</p>`)
		p.b.WriteString(`<div class="grid2">`)
		p.b.WriteString(`<div><div class="sub">utm_source</div>`)
		p.rankTable("Source", rd.UTMSources, 10)
		p.b.WriteString(`</div><div><div class="sub">utm_medium</div>`)
		p.rankTable("Medium", rd.UTMMediums, 10)
		p.b.WriteString(`</div></div>`)
		p.b.WriteString(`<div class="sub" style="margin-top:22px">utm_campaign</div>`)
		p.rankTable("Campaign", rd.UTMCampaigns, 15)
		p.b.WriteString(`</section>`)
	}
}

// conversionsSection writes the leads and sales section.
func (p *reportHTML) conversionsSection(rd reportData, total int) {
	if rd.Leads > 0 || rd.Sales > 0 || rd.Revenue > 0 {
		convRate := "&mdash;"
		if total > 0 {
			convRate = reportPct(rd.Leads, total) + " click&rarr;lead"
		}
		p.b.WriteString(`<section><div class="section-num">10 - Conversions</div>`)
		p.b.WriteString(`<h2>Revenue & conversions</h2>`)
		p.b.WriteString(`<p class="lead">Leads and sales attributed to tracked links in this period.</p>`)
		p.b.WriteString(`<div class="kpis c3">`)
		p.kpi("Leads", formatThousands(rd.Leads), convRate)
		p.kpi("Sales", formatThousands(rd.Sales), "completed")
		p.kpi("Revenue", formatMoney(rd.Revenue, rd.Currency), "tracked in period")
		p.b.WriteString(`</div></section>`)
	}
}

// recentSection writes the recent activity table.
func (p *reportHTML) recentSection(rd reportData) {
	esc := htmlpkg.EscapeString
	if len(rd.Recent) > 0 {
		p.b.WriteString(`<section><div class="section-num">12 - Recent activity</div>`)
		p.b.WriteString(`<h2>Latest clicks</h2>`)
		p.b.WriteString(`<p class="lead">The most recent ` + strconv.Itoa(len(rd.Recent)) + ` clicks with device and location context.</p>`)
		p.b.WriteString(`<div class="card"><table><thead><tr><th>Time (UTC)</th><th>Location</th><th>Device</th><th>Browser</th><th>Source</th></tr></thead><tbody>`)
		for _, rc := range rd.Recent {
			loc := rc.Country
			if rc.City != "" && rc.City != "Unknown" {
				if loc != "" {
					loc = rc.City + ", " + rc.Country
				} else {
					loc = rc.City
				}
			}
			if loc == "" {
				loc = "Unknown"
			}
			src := rc.Referer
			if strings.TrimSpace(src) == "" {
				src = "Direct"
			}
			devHTML := esc(rc.Device)
			if rc.Device == "" {
				devHTML = "&mdash;"
			}
			if rc.Bot {
				devHTML += ` <span style="color:#ef4444;font-size:10px">bot</span>`
			}
			brw := rc.Browser
			if brw == "" {
				brw = "—"
			}
			p.b.WriteString(`<tr><td>` + esc(rc.Time.UTC().Format("Jan 2, 15:04")) + `</td><td>` + esc(loc) + `</td><td>` + devHTML + `</td><td>` + esc(brw) + `</td><td>` + esc(truncStr(src, 42)) + `</td></tr>`)
		}
		p.b.WriteString(`</tbody></table></div></section>`)
	}
}

// hourLabel turns "9" into "09:00".
func hourLabel(s string) string {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return fmt.Sprintf("%02d:00", n)
	}
	return s
}

// dowLabel turns "0".."6" into Sun..Sat (0 = Sunday).
func dowLabel(s string) string {
	names := []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && n >= 0 && n < 7 {
		return names[n]
	}
	return s
}

// formatMoney renders integer cents as a currency amount (e.g. 4900 -> "$49.00").
func formatMoney(cents int64, currency string) string {
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cur == "" {
		cur = "USD"
	}
	var amt string
	if currencyDecimals(cur) == 0 {
		// Zero-decimal currency: the stored amount is already whole units.
		amt = formatThousands(int(cents))
	} else {
		whole := cents / 100
		frac := cents % 100
		if frac < 0 {
			frac = -frac
		}
		amt = formatThousands(int(whole)) + fmt.Sprintf(".%02d", frac)
	}
	sym := map[string]string{"USD": "$", "EUR": "\u20ac", "GBP": "\u00a3", "INR": "\u20b9", "JPY": "\u00a5"}[cur]
	if sym != "" {
		return sym + amt
	}
	return cur + " " + amt
}

// truncStr shortens s to n runes with an ellipsis.
func truncStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n < 1 {
		return ""
	}
	return s[:n-1] + "\u2026"
}

// shortDayLabel turns "2026-07-23" into "Jul 23" for compact chart axes.
func shortDayLabel(iso string) string {
	if t, err := time.Parse("2006-01-02", iso); err == nil {
		return t.Format("Jan 2")
	}
	if len(iso) >= 10 {
		return iso[5:10]
	}
	return iso
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// formatThousands renders an int with comma group separators (e.g. 12345 -> "12,345").
func formatThousands(n int) string {
	s := strconv.Itoa(n)
	neg := false
	if strings.HasPrefix(s, "-") {
		neg = true
		s = s[1:]
	}
	var out strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			out.WriteByte(',')
		}
		out.WriteRune(c)
	}
	if neg {
		return "-" + out.String()
	}
	return out.String()
}
