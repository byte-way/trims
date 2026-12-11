package app

import (
	"bytes"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/go-pdf/fpdf"
)

// renderReportPDF generates a native PDF byte stream for a report. It mirrors
// the layout of the HTML report (cover + numbered analytics sections) but is a
// real PDF file, not a print-preview HTML page.
//
// Colours match the site aesthetic: dark background, monochrome text, single
// purple accent for chart fills. All geometry is manual (mm on A4 portrait).
// Uses Helvetica (a built-in Type1 font): no external font files needed.
// loc is the time zone every timestamp in the report is rendered in: the
// requester's saved preference, or UTC when they have none.
//
// Rendering in the reader's zone keeps the report's peak hour in line with their
// dashboard. The zone is printed, so a report remains self-describing when it is
// forwarded to someone else.
func renderReportPDF(name, rangeLabel string, since time.Time, rd reportData, loc *time.Location) []byte {
	if loc == nil {
		loc = time.UTC
	}
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.SetAutoPageBreak(false, 0) // manual page management for exact layout
	pdf.SetMargins(0, 0, 0)

	r := &pdfReport{
		pdf:        pdf,
		name:       name,
		rangeLabel: rangeLabel,
		since:      since.In(loc),
		rd:         rd,
		loc:        loc,
		now:        time.Now().In(loc),
		pageWidth:  210,
		pageHeight: 297,
		margin:     18,
		contentTop: 18,
		// Light monochrome, matching the HTML report and the product
		//
		// This table is a second copy of the report palette: the HTML version lives in
		// renderReportHTMLv2 (internal/app/reports_html.go) CSS. Both were dark with a violet accent long
		// after the product went light and monochrome, and they have to be edited
		// together: there is no shared source, because one emits CSS and this one
		// takes RGB triples for fpdf.
		//
		// Values are the light-theme tokens from src/app/globals.css.
		// scripts/check-report-theme.mjs fails the build if either copy drifts back.
		colBG:     [3]int{255, 255, 255}, // paper: white, not the app's page grey
		colPanel:  [3]int{247, 248, 250}, // #F7F8FA, a recessed card ON white
		colHair:   [3]int{224, 224, 227}, // ~rgba(0,0,0,.12) over white
		colHair2:  [3]int{237, 237, 240}, // ~rgba(0,0,0,.07) over white
		colFg:     [3]int{20, 20, 20},    // #141414  --text-100
		colFg2:    [3]int{56, 56, 56},    // #383838  --text-200
		colFg3:    [3]int{95, 95, 95},    // #5F5F5F  --text-400
		colAccent: [3]int{9, 9, 11},      // #09090B  --brand
		colGreen:  [3]int{22, 163, 74},   // #16A34A, darkened for white paper
		colRed:    [3]int{220, 38, 38},   // #DC2626, darkened for white paper
		// Grey steps, darkest first. Stays readable in greyscale and in print, which
		// a ramp of one hue does not.
		donutRamp: [][3]int{{9, 9, 11}, {63, 63, 70}, {113, 113, 122}, {161, 161, 170}, {212, 212, 216}, {233, 233, 236}},
	}
	r.reportID = "RPT-" + strings.ToUpper(strconv.FormatInt(r.now.UnixNano(), 36))
	// Abbreviation plus zone name, e.g. "IST (Asia/Kolkata)". The abbreviation
	// alone is ambiguous (IST is India, Ireland and Israel) and the IANA name
	// alone is unfamiliar to most readers, so print both.
	if abbr := r.now.Format("MST"); abbr != "" && abbr != loc.String() {
		r.tzLabel = abbr + " (" + loc.String() + ")"
	} else {
		r.tzLabel = loc.String()
	}
	r.deriveMetrics()

	// Cover.
	r.drawCover()

	// Numbered analytics sections. Each section calls newSection() which
	// starts a new page and prints the section header + lead paragraph.
	r.drawOverview()
	// Deselected sections are skipped, not drawn empty.
	if !r.rd.Hidden["clicks"] {
		r.drawTrend()
		r.drawTimePatterns()
	}
	if !r.rd.Hidden["geography"] {
		r.drawGeography()
	}
	if !r.rd.Hidden["devices"] {
		r.drawDevices()
	}
	if !r.rd.Hidden["referrers"] {
		r.drawSources()
	}
	r.drawUTM()
	r.drawLanguages()
	r.drawQuality()
	r.drawConversions()
	r.drawTopLinks()
	r.drawRecent()
	r.drawAppendix()

	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		return []byte{}
	}
	return buf.Bytes()
}

//  Renderer

type pdfReport struct {
	pdf        *fpdf.Fpdf
	name       string
	rangeLabel string
	since      time.Time
	rd         reportData
	now        time.Time
	// loc is the zone all timestamps render in. Never nil: renderReportPDF
	// substitutes UTC, so callers can format without a guard.
	loc        *time.Location
	tzLabel    string
	reportID   string
	pageWidth  float64
	pageHeight float64
	margin     float64
	contentTop float64

	// Colours (RGB 0-255).
	colBG, colPanel, colHair, colHair2 [3]int
	colFg, colFg2, colFg3              [3]int
	colAccent, colGreen, colRed        [3]int
	donutRamp                          [][3]int
	sectionCount                       int

	// Derived metrics (populated by deriveMetrics).
	total                             int
	botPct, humanPct, vpnPct, darkPct float64
	retRatio, uniqRate                float64
	growth                            float64
	growthKnown                       bool
	avgD, medD, maxD, minD            int
	peakHourLabel, bestDay            string
	peakHourVal, bestDayVal           int
	topCountry                        string
	channels                          []reportRow
}

// deriveMetrics populates the report's derived-metric fields from the raw
// reportData. All values are real (no fabricated scores).
func (r *pdfReport) deriveMetrics() {
	r.total = r.rd.TotalClicks
	pctOf := func(v int) float64 {
		if r.total <= 0 {
			return 0
		}
		return float64(v) * 100 / float64(r.total)
	}
	// TotalClicks is human-only (bots are excluded from every report count), so
	// the bot share is over human + bot clicks.
	if all := r.rd.HumanClicks + r.rd.BotClicks; all > 0 {
		r.botPct = float64(r.rd.BotClicks) * 100 / float64(all)
	}
	r.humanPct = 100 - r.botPct
	if r.total == 0 && r.rd.BotClicks == 0 {
		r.humanPct = 0
	}
	r.vpnPct = pctOf(r.rd.VPNClicks)
	r.darkPct = pctOf(r.rd.DarkSocial)
	r.retRatio = pctOf(r.rd.ReturnVisits)
	r.uniqRate = pctOf(r.rd.UniqueVisitors)
	if r.rd.PrevClicks > 0 {
		r.growthKnown = true
		r.growth = float64(r.total-r.rd.PrevClicks) / float64(r.rd.PrevClicks) * 100
	}
	r.avgD, r.medD, r.maxD, r.minD = dailyStatsReport(r.rd.Daily)
	r.peakHourLabel = "-"
	for _, row := range r.rd.HourOfDay {
		if row.Value > r.peakHourVal {
			r.peakHourVal = row.Value
			r.peakHourLabel = hourLabel(row.Label)
		}
	}
	r.bestDay = "-"
	r.bestDayVal = -1
	for _, row := range r.rd.DayOfWeek {
		if r.bestDayVal < 0 || row.Value > r.bestDayVal {
			r.bestDayVal = row.Value
			r.bestDay = dowLabel(row.Label)
		}
	}
	r.topCountry = "-"
	if len(r.rd.Countries) > 0 {
		r.topCountry = r.rd.Countries[0].Label
	}
	cat := map[string]int{}
	for _, row := range r.rd.Referrers {
		cat[classifyReferrer(row.Label)] += row.Value
	}
	for _, k := range []string{"Search", "Social", "Direct", "Referral", "Messaging", "Email"} {
		if cat[k] > 0 {
			r.channels = append(r.channels, reportRow{Label: k, Value: cat[k]})
		}
	}
}

//  Low-level helpers

func (r *pdfReport) setFill(c [3]int)  { r.pdf.SetFillColor(c[0], c[1], c[2]) }
func (r *pdfReport) setDraw(c [3]int)  { r.pdf.SetDrawColor(c[0], c[1], c[2]) }
func (r *pdfReport) setText(c [3]int)  { r.pdf.SetTextColor(c[0], c[1], c[2]) }
func (r *pdfReport) contentW() float64 { return r.pageWidth - 2*r.margin }
func (r *pdfReport) growthText() (string, [3]int) {
	if !r.growthKnown {
		return "—", r.colFg2
	}
	if r.growth >= 0 {
		return fmt.Sprintf("+%.0f%%", r.growth), r.colGreen
	}
	return fmt.Sprintf("%.0f%%", r.growth), r.colRed
}

// paintPage fills the current page with the dark background.
func (r *pdfReport) paintPage() {
	r.setFill(r.colBG)
	r.pdf.Rect(0, 0, r.pageWidth, r.pageHeight, "F")
}

// text draws single-line text at (x,y) with given font/size/colour.
// Font style: "" regular, "B" bold, "I" italic, "BI" bold-italic.
func (r *pdfReport) text(x, y float64, s string, style string, size float64, c [3]int) {
	r.pdf.SetFont("Helvetica", style, size)
	r.setText(c)
	r.pdf.SetXY(x, y)
	r.pdf.CellFormat(0, size*0.42, s, "", 0, "L", false, 0, "")
}

// textR draws right-aligned single-line text within [x, x+w).
func (r *pdfReport) textR(x, y, w float64, s string, style string, size float64, c [3]int) {
	r.pdf.SetFont("Helvetica", style, size)
	r.setText(c)
	r.pdf.SetXY(x, y)
	r.pdf.CellFormat(w, size*0.42, s, "", 0, "R", false, 0, "")
}

// textC draws centre-aligned single-line text within [x, x+w).
func (r *pdfReport) textC(x, y, w float64, s string, style string, size float64, c [3]int) {
	r.pdf.SetFont("Helvetica", style, size)
	r.setText(c)
	r.pdf.SetXY(x, y)
	r.pdf.CellFormat(w, size*0.42, s, "", 0, "C", false, 0, "")
}

// wrapText draws multi-line text within a bounded width, returning the total
// vertical height used. Line height ~= 1.35x font size.
func (r *pdfReport) wrapText(x, y, w float64, s string, style string, size float64, c [3]int) float64 {
	r.pdf.SetFont("Helvetica", style, size)
	r.setText(c)
	r.pdf.SetXY(x, y)
	r.pdf.MultiCell(w, size*0.5, s, "", "L", false)
	return r.pdf.GetY() - y
}

// panel draws a rounded rectangle in panel colour with a hairline border.
func (r *pdfReport) panel(x, y, w, h float64) {
	r.setFill(r.colPanel)
	r.setDraw(r.colHair)
	r.pdf.SetLineWidth(0.15)
	r.pdf.RoundedRect(x, y, w, h, 2, "1234", "DF")
}

// hairline draws a thin horizontal separator.
func (r *pdfReport) hairline(x, y, w float64) {
	r.setDraw(r.colHair)
	r.pdf.SetLineWidth(0.12)
	r.pdf.Line(x, y, x+w, y)
}

// newSection starts a new page for a numbered section and returns the y-cursor
// after drawing the header (section number + h2 + lead paragraph).
func (r *pdfReport) newSection(title, lead string) float64 {
	r.sectionCount++
	r.pdf.AddPage()
	r.paintPage()
	y := r.contentTop
	// Top wordmark strip.
	r.drawHeaderStrip(y)
	y += 18

	// Section number.
	r.text(r.margin, y, fmt.Sprintf("%02d - %s", r.sectionCount, strings.ToUpper(title)), "", 8.2, r.colFg3)
	y += 6
	// H2.
	r.text(r.margin, y, title, "B", 18, r.colFg)
	y += 8
	// Lead paragraph.
	if lead != "" {
		h := r.wrapText(r.margin, y, r.contentW()*0.75, lead, "", 9.5, r.colFg2)
		y += h + 3
	}
	return y + 3
}

// drawHeaderStrip draws the tiny top strip on non-cover pages: wordmark left,
// report id right, hairline underneath.
func (r *pdfReport) drawHeaderStrip(top float64) {
	r.text(r.margin, top, "Trims", "B", 9, r.colFg)
	r.textR(r.margin, top, r.contentW(), r.reportID+"  ·  "+r.rangeLabel, "", 7.5, r.colFg3)
	r.hairline(r.margin, top+7, r.contentW())
}

// drawFooter draws page number + attribution at the bottom of the current page.
func (r *pdfReport) drawFooter() {
	y := r.pageHeight - 12
	r.hairline(r.margin, y-3, r.contentW())
	r.text(r.margin, y, "trims.app · Confidential", "", 7, r.colFg3)
	r.textR(r.margin, y, r.contentW(), fmt.Sprintf("Page %d", r.pdf.PageNo()), "", 7, r.colFg3)
}

//  Cover page

func (r *pdfReport) drawCover() {
	r.pdf.AddPage()
	r.paintPage()

	// Top strip (wordmark left, tiny label right).
	y := 20.0
	r.text(r.margin, y, "Trims", "B", 12, r.colFg)
	r.textR(r.margin, y, r.contentW(), "ANALYTICS REPORT", "", 8, r.colFg3)
	r.hairline(r.margin, y+8, r.contentW())

	// Eyebrow + title.
	y = 80
	r.setFill(r.colAccent)
	r.pdf.Circle(r.margin+1.5, y+1.5, 1.2, "F")
	r.text(r.margin+5, y, strings.ToUpper(r.rangeLabel), "B", 8.5, r.colAccent)
	y += 12
	// H1: allow wrap for very long report names.
	h := r.wrapText(r.margin, y, r.contentW()*0.85, r.name, "B", 32, r.colFg)
	y += h + 3
	// Sub description.
	desc := "A detailed breakdown of link performance, audience geography, traffic sources, and click quality across the reporting window."
	h = r.wrapText(r.margin, y, r.contentW()*0.7, desc, "", 11, r.colFg2)
	y += h + 20

	// Hero: total clicks (huge number + caption).
	r.text(r.margin, y, formatThousands(r.total), "B", 54, r.colFg)
	r.text(r.margin+float64(len(formatThousands(r.total)))*10+8, y+15, "Total clicks", "", 9, r.colFg3)
	r.text(r.margin+float64(len(formatThousands(r.total)))*10+8, y+20, "in period", "", 9, r.colFg3)

	// 4-cell horizontal grid at bottom.
	y = 220
	r.hairline(r.margin, y-6, r.contentW())
	cw := r.contentW() / 4
	cells := [][2]string{
		{"Reporting period", r.since.Format("2 Jan 2006") + " - " + r.now.Format("2 Jan 2006")},
		{"Unique visitors", formatThousands(r.rd.UniqueVisitors)},
		{"Countries", formatThousands(r.rd.CountriesCount)},
		{"Report ID", r.reportID},
	}
	for i, c := range cells {
		x := r.margin + float64(i)*cw
		if i > 0 {
			r.setDraw(r.colHair)
			r.pdf.SetLineWidth(0.15)
			r.pdf.Line(x-1.5, y-2, x-1.5, y+14)
		}
		r.text(x, y, strings.ToUpper(c[0]), "", 7.5, r.colFg3)
		// Wrap long values (period + report id).
		r.pdf.SetFont("Helvetica", "", 9.5)
		r.setText(r.colFg)
		r.pdf.SetXY(x, y+6)
		r.pdf.MultiCell(cw-3, 4.5, c[1], "", "L", false)
	}

	// Cover footer.
	y = r.pageHeight - 16
	r.hairline(r.margin, y-2, r.contentW())
	r.text(r.margin, y, "Generated "+r.now.Format("2 January 2006 · 15:04")+" "+r.tzLabel, "", 8, r.colFg3)
	r.textR(r.margin, y, r.contentW(), "trims.app", "", 8, r.colFg3)
}

//  KPI grid

type kpiCell struct {
	label  string
	value  string
	valueC [3]int // override for value colour (e.g. growth up/down)
	hint   string
}

// drawKPIs renders a KPI grid inside a bordered card. cols = number of columns.
// Returns the y-cursor after the grid.
func (r *pdfReport) drawKPIs(y float64, cells []kpiCell, cols int) float64 {
	if len(cells) == 0 {
		return y
	}
	rows := (len(cells) + cols - 1) / cols
	rowH := 20.0
	cardH := float64(rows) * rowH
	// Outer panel.
	r.panel(r.margin, y, r.contentW(), cardH)
	cw := r.contentW() / float64(cols)
	for i, c := range cells {
		row := i / cols
		col := i % cols
		x := r.margin + float64(col)*cw
		cy := y + float64(row)*rowH
		// Hairlines between cells.
		if col > 0 {
			r.setDraw(r.colHair)
			r.pdf.SetLineWidth(0.15)
			r.pdf.Line(x, cy+2, x, cy+rowH-2)
		}
		if row > 0 {
			r.setDraw(r.colHair)
			r.pdf.SetLineWidth(0.15)
			r.pdf.Line(x+2, cy, x+cw-2, cy)
		}
		// Label (small, uppercase, muted).
		r.text(x+5, cy+3, strings.ToUpper(c.label), "", 7, r.colFg3)
		// Value (big, bold).
		vc := c.valueC
		if vc == [3]int{0, 0, 0} {
			vc = r.colFg
		}
		r.text(x+5, cy+8, c.value, "B", 14, vc)
		// Hint (small, muted).
		if c.hint != "" {
			r.text(x+5, cy+15, c.hint, "", 7.5, r.colFg2)
		}
	}
	return y + cardH + 5
}

//  Line chart (daily trend)

func (r *pdfReport) drawLineChart(y, height float64, rows []reportRow, labelFn func(string) string) float64 {
	w := r.contentW()
	r.panel(r.margin, y, w, height)
	if len(rows) == 0 {
		r.textC(r.margin, y+height/2-2, w, "No data for this period.", "", 9, r.colFg3)
		return y + height + 5
	}
	padL, padR, padT, padB := 15.0, 6.0, 6.0, 12.0
	plotX := r.margin + padL
	plotY := y + padT
	plotW := w - padL - padR
	plotH := height - padT - padB

	// Max.
	m := 0
	for _, row := range rows {
		if row.Value > m {
			m = row.Value
		}
	}
	if m == 0 {
		m = 1
	}
	n := len(rows)

	// Grid + Y labels (4 divisions).
	r.setDraw(r.colHair2)
	r.pdf.SetLineWidth(0.1)
	for g := 0; g <= 4; g++ {
		gy := plotY + float64(g)*plotH/4
		r.pdf.Line(plotX, gy, plotX+plotW, gy)
		val := m * (4 - g) / 4
		r.textR(r.margin, gy-1.5, padL-2, formatThousands(val), "", 6.5, r.colFg3)
	}

	xOf := func(i int) float64 {
		if n == 1 {
			return plotX + plotW/2
		}
		return plotX + float64(i)*plotW/float64(n-1)
	}
	yOf := func(v int) float64 {
		return plotY + plotH - float64(v)/float64(m)*plotH
	}

	// Area fill (translucent purple).
	pts := []fpdf.PointType{}
	pts = append(pts, fpdf.PointType{X: xOf(0), Y: plotY + plotH})
	for i, row := range rows {
		pts = append(pts, fpdf.PointType{X: xOf(i), Y: yOf(row.Value)})
	}
	pts = append(pts, fpdf.PointType{X: xOf(n - 1), Y: plotY + plotH})
	r.pdf.SetAlpha(0.16, "Normal")
	r.setFill(r.colAccent)
	r.pdf.Polygon(pts, "F")
	r.pdf.SetAlpha(1.0, "Normal")

	// Line.
	r.setDraw(r.colAccent)
	r.pdf.SetLineWidth(0.55)
	for i := 1; i < n; i++ {
		r.pdf.Line(xOf(i-1), yOf(rows[i-1].Value), xOf(i), yOf(rows[i].Value))
	}
	// Data points.
	r.setFill(r.colAccent)
	for i, row := range rows {
		r.pdf.Circle(xOf(i), yOf(row.Value), 0.7, "F")
		_ = i
	}

	// X labels.
	labelEvery := 1
	if n > 12 {
		labelEvery = (n + 7) / 8
	}
	for i, row := range rows {
		if i%labelEvery != 0 && i != n-1 {
			continue
		}
		lbl := labelFn(row.Label)
		r.textC(xOf(i)-8, y+height-6, 16, lbl, "", 6.5, r.colFg3)
	}
	return y + height + 5
}

//  Bar chart

func (r *pdfReport) drawBarChart(y, height float64, rows []reportRow, labelFn func(string) string) float64 {
	w := r.contentW()
	r.panel(r.margin, y, w, height)
	if len(rows) == 0 {
		r.textC(r.margin, y+height/2-2, w, "No data for this period.", "", 9, r.colFg3)
		return y + height + 5
	}
	padL, padR, padT, padB := 15.0, 6.0, 6.0, 12.0
	plotX := r.margin + padL
	plotY := y + padT
	plotW := w - padL - padR
	plotH := height - padT - padB
	n := len(rows)

	m := 0
	for _, row := range rows {
		if row.Value > m {
			m = row.Value
		}
	}
	if m == 0 {
		m = 1
	}

	// Grid.
	r.setDraw(r.colHair2)
	r.pdf.SetLineWidth(0.1)
	for g := 0; g <= 4; g++ {
		gy := plotY + float64(g)*plotH/4
		r.pdf.Line(plotX, gy, plotX+plotW, gy)
		val := m * (4 - g) / 4
		r.textR(r.margin, gy-1.5, padL-2, formatThousands(val), "", 6.5, r.colFg3)
	}

	slot := plotW / float64(n)
	barW := slot * 0.62
	labelEvery := 1
	if n > 14 {
		labelEvery = (n + 9) / 10
	}
	r.setFill(r.colAccent)
	r.pdf.SetAlpha(0.9, "Normal")
	for i, row := range rows {
		h := float64(row.Value) / float64(m) * plotH
		if h < 0.3 && row.Value > 0 {
			h = 0.3
		}
		bx := plotX + float64(i)*slot + (slot-barW)/2
		by := plotY + plotH - h
		r.pdf.RoundedRect(bx, by, barW, h, 0.6, "12", "F")
		if i%labelEvery == 0 {
			r.textC(bx+barW/2-8, y+height-6, 16, labelFn(row.Label), "", 6.5, r.colFg3)
		}
	}
	r.pdf.SetAlpha(1.0, "Normal")
	return y + height + 5
}

//  Donut chart (thick ring with side legend)

// drawDonut renders a donut at (cx, cy) with the given rows and a legend to
// the right. Returns y-cursor after the block. limit caps slices; extras are
// aggregated into "Other".
func (r *pdfReport) drawDonut(y float64, rows []reportRow, limit int, centerBig, centerSub string) float64 {
	w := r.contentW()
	blockH := 60.0
	r.panel(r.margin, y, w, blockH)
	if len(rows) == 0 {
		r.textC(r.margin, y+blockH/2-2, w, "No data for this period.", "", 9, r.colFg3)
		return y + blockH + 5
	}

	// Slice compaction: collapse trailing rows into "Other" so the legend
	// stays readable and the palette doesn't repeat.
	slices := rows
	if limit > 0 && len(rows) > limit {
		other := 0
		for _, row := range rows[limit-1:] {
			other += row.Value
		}
		slices = append([]reportRow{}, rows[:limit-1]...)
		slices = append(slices, reportRow{Label: "Other", Value: other})
	}

	total := 0
	for _, s := range slices {
		total += s.Value
	}
	if total == 0 {
		total = 1
	}

	// Geometry: donut on the left, legend on the right.
	cx := r.margin + 32
	cy := y + blockH/2
	outerR := 22.0
	innerR := 14.5

	// Pie sectors approximated as polygons; overlaid inner circle punches the
	// hole (bg colour). This is more robust than stroked arcs across drivers.
	startAng := math.Pi / 2 // 12 o'clock
	for i, s := range slices {
		frac := float64(s.Value) / float64(total)
		if frac <= 0 {
			continue
		}
		endAng := startAng - frac*2*math.Pi
		steps := int(math.Max(6, frac*60))
		pts := []fpdf.PointType{{X: cx, Y: cy}}
		for k := 0; k <= steps; k++ {
			t := startAng + (endAng-startAng)*float64(k)/float64(steps)
			pts = append(pts, fpdf.PointType{
				X: cx + math.Cos(t)*outerR,
				Y: cy - math.Sin(t)*outerR,
			})
		}
		c := r.donutRamp[i%len(r.donutRamp)]
		r.setFill(c)
		r.pdf.Polygon(pts, "F")
		startAng = endAng
	}
	// Inner hole.
	r.setFill(r.colPanel)
	r.pdf.Circle(cx, cy, innerR, "F")
	// Track ring underneath (for very small totals: makes it feel finished).
	r.setDraw(r.colHair)
	r.pdf.SetLineWidth(0.3)
	r.pdf.Circle(cx, cy, outerR, "D")

	// Centre text.
	r.textC(cx-16, cy-3.5, 32, centerBig, "B", 12, r.colFg)
	r.textC(cx-16, cy+3, 32, strings.ToUpper(centerSub), "", 6.8, r.colFg3)

	// Legend on right.
	lx := cx + outerR + 12
	ly := y + 8
	if len(slices) > 5 {
		ly = y + 5
	}
	rowH := 5.5
	for i, s := range slices {
		c := r.donutRamp[i%len(r.donutRamp)]
		r.setFill(c)
		r.pdf.Rect(lx, ly+float64(i)*rowH+1.5, 2, 2, "F")
		r.text(lx+4, ly+float64(i)*rowH, s.Label, "", 8.5, r.colFg)
		pct := float64(s.Value) * 100 / float64(total)
		r.textR(r.margin, ly+float64(i)*rowH, r.contentW()-8, fmt.Sprintf("%.1f%%", pct), "", 8.5, r.colFg2)
	}
	return y + blockH + 5
}

//  Ranked table (rank · label · clicks · progress bar · share%)

// drawRankTable renders a ranked table. If xOverride > 0 / wOverride > 0 the
// table is placed at that x/width (for side-by-side layouts); otherwise it
// uses the full content width.
func (r *pdfReport) drawRankTable(y float64, col string, rows []reportRow, limit int, xOverride, wOverride float64) float64 {
	x := r.margin
	w := r.contentW()
	if xOverride > 0 {
		x = xOverride
	}
	if wOverride > 0 {
		w = wOverride
	}
	rowH := 5.8
	headerH := 6.5
	// Cap rows.
	shown := len(rows)
	if limit > 0 && shown > limit {
		shown = limit
	}
	if shown == 0 {
		r.panel(x, y, w, 16)
		r.textC(x, y+5.5, w, "No data for this period.", "", 9, r.colFg3)
		return y + 16 + 5
	}
	total := 0
	m := 0
	for _, row := range rows[:shown] {
		total += row.Value
		if row.Value > m {
			m = row.Value
		}
	}
	if total == 0 {
		total = 1
	}
	if m == 0 {
		m = 1
	}
	// Header row also counts for panel height.
	h := headerH + float64(shown)*rowH + 3
	r.panel(x, y, w, h)

	// Column widths (relative). Layout: # | col | clicks | bar | share
	cRank := 7.0
	cShare := 12.0
	cClicks := 15.0
	cBar := 0.30 * w
	cLabel := w - cRank - cClicks - cBar - cShare - 8

	// Header.
	r.text(x+3, y+1.5, "#", "", 6.8, r.colFg3)
	r.text(x+3+cRank, y+1.5, strings.ToUpper(col), "", 6.8, r.colFg3)
	r.textR(x, y+1.5, x+3+cRank+cLabel+cClicks-x, "CLICKS", "", 6.8, r.colFg3)
	r.textR(x, y+1.5, w-3, "SHARE", "", 6.8, r.colFg3)

	// Header underline.
	r.setDraw(r.colHair2)
	r.pdf.SetLineWidth(0.1)
	r.pdf.Line(x+2, y+headerH-0.5, x+w-2, y+headerH-0.5)

	for i, row := range rows[:shown] {
		ry := y + headerH + float64(i)*rowH
		// Rank.
		r.text(x+3, ry+0.5, strconv.Itoa(i+1), "", 7.5, r.colFg3)
		// Label.
		lbl := row.Label
		if strings.TrimSpace(lbl) == "" {
			lbl = "Unknown"
		}
		lbl = truncStr(lbl, 26)
		r.text(x+3+cRank, ry+0.5, lbl, "", 8, r.colFg)
		// Clicks (right-aligned within label+clicks column).
		r.textR(x, ry+0.5, x+3+cRank+cLabel+cClicks-x-2, formatThousands(row.Value), "", 8, r.colFg)
		// Progress bar.
		barX := x + 3 + cRank + cLabel + cClicks + 2
		barW := cBar
		r.setFill(r.colHair)
		r.pdf.RoundedRect(barX, ry+1.5, barW, 1.6, 0.8, "1234", "F")
		fillW := barW * float64(row.Value) / float64(m)
		r.setFill(r.colAccent)
		r.pdf.SetAlpha(0.85, "Normal")
		r.pdf.RoundedRect(barX, ry+1.5, fillW, 1.6, 0.8, "1234", "F")
		r.pdf.SetAlpha(1, "Normal")
		// Share%.
		pct := float64(row.Value) * 100 / float64(total)
		r.textR(x, ry+0.5, w-3, fmt.Sprintf("%.1f%%", pct), "", 8, r.colFg2)
		// Row separator.
		if i < shown-1 {
			r.setDraw(r.colHair2)
			r.pdf.SetLineWidth(0.08)
			r.pdf.Line(x+2, ry+rowH-0.3, x+w-2, ry+rowH-0.3)
		}
	}
	return y + h + 5
}

// drawSectionTitle draws a small "SUB: heading" label between sub-blocks.
func (r *pdfReport) drawSubHead(x, y float64, s string) float64 {
	r.text(x, y, strings.ToUpper(s), "", 7.5, r.colFg3)
	return y + 5
}

// chip draws a small rounded value chip.
func (r *pdfReport) chip(x, y, w float64, k, v string) {
	r.panel(x, y, w, 14)
	r.text(x+3, y+2, strings.ToUpper(k), "", 6.8, r.colFg3)
	r.text(x+3, y+7, v, "B", 11, r.colFg)
}

//  Sections

func (r *pdfReport) drawOverview() {
	y := r.newSection("Overview", "A snapshot of the numbers that matter most this period.")
	growthText, growthColor := r.growthText()
	cells := []kpiCell{
		{label: "Total clicks", value: formatThousands(r.total), hint: "period total"},
		{label: "Unique visitors", value: formatThousands(r.rd.UniqueVisitors), hint: fmt.Sprintf("%.0f%% of clicks", r.uniqRate)},
		{label: "Countries", value: formatThousands(r.rd.CountriesCount), hint: "geographic reach"},
		{label: "Growth", value: growthText, valueC: growthColor, hint: "vs previous period"},
		{label: "Human traffic", value: fmt.Sprintf("%.1f%%", r.humanPct), hint: formatThousands(r.rd.HumanClicks) + " clicks"},
		{label: "Bot / filtered", value: fmt.Sprintf("%.1f%%", r.botPct), hint: formatThousands(r.rd.BotClicks) + " clicks"},
		{label: "Peak hour", value: r.peakHourLabel, hint: fmt.Sprintf("%s clicks", formatThousands(r.peakHourVal))},
		{label: "Returning", value: fmt.Sprintf("%.0f%%", r.retRatio), hint: formatThousands(r.rd.ReturnVisits) + " repeat"},
	}
	r.drawKPIs(y, cells, 4)
	r.drawFooter()
}

func (r *pdfReport) drawTrend() {
	y := r.newSection("Clicks over time", "Click volume day by day. Peaks and dips help identify when your audience is active.")
	y = r.drawLineChart(y, 68, r.rd.Daily, shortDayLabel)

	// Chips (real numbers).
	growthText, _ := r.growthText()
	chips := [][2]string{
		{"Total", formatThousands(r.total)},
		{"Avg / day", formatThousands(r.avgD)},
		{"Median", formatThousands(r.medD)},
		{"Peak day", formatThousands(r.maxD)},
		{"Quietest", formatThousands(r.minD)},
		{"Growth", growthText},
		{"Unique", formatThousands(r.rd.UniqueVisitors)},
		{"Returning", fmt.Sprintf("%.0f%%", r.retRatio)},
	}
	cw := (r.contentW() - 3*4) / 4
	for i, c := range chips {
		row := i / 4
		col := i % 4
		x := r.margin + float64(col)*(cw+4)
		cy := y + float64(row)*16
		r.chip(x, cy, cw, c[0], c[1])
	}
	r.drawFooter()
}

func (r *pdfReport) drawTimePatterns() {
	y := r.newSection("Time patterns", "Traffic distribution by hour of day and day of week ("+r.tzLabel+").")
	r.drawSubHead(r.margin, y, "By hour of day")
	y += 5
	y = r.drawBarChart(y, 55, r.rd.HourOfDay, hourLabel)
	r.drawSubHead(r.margin, y, "By day of week")
	y += 5
	y = r.drawBarChart(y, 45, r.rd.DayOfWeek, dowLabel)
	// Peak chips.
	if r.peakHourVal > 0 || r.bestDayVal > 0 {
		cw := (r.contentW() - 4) / 2
		r.chip(r.margin, y, cw, "Peak hour", r.peakHourLabel)
		r.chip(r.margin+cw+4, y, cw, "Best day", r.bestDay)
	}
	r.drawFooter()
}

func (r *pdfReport) drawGeography() {
	lead := "Top countries and cities by click volume."
	if r.topCountry != "-" {
		lead += " " + r.topCountry + " is currently leading."
	}
	y := r.newSection("Geography", lead)
	// Side by side.
	cw := (r.contentW() - 5) / 2
	// Left: countries.
	r.drawSubHead(r.margin, y, "Top countries")
	yL := r.drawRankTable(y+5, "Country", r.rd.Countries, 10, r.margin, cw)
	// Right: cities.
	r.drawSubHead(r.margin+cw+5, y, "Top cities")
	yR := r.drawRankTable(y+5, "City", r.rd.Cities, 10, r.margin+cw+5, cw)
	// Continue at max of the two.
	_ = yL
	_ = yR
	r.drawFooter()
}

func (r *pdfReport) drawDevices() {
	y := r.newSection("Devices & technology", "The mix of devices, browsers, and operating systems visiting your links.")
	// Device donut.
	r.drawSubHead(r.margin, y, "Device breakdown")
	y += 5
	y = r.drawDonut(y, r.rd.Devices, 5, formatThousands(r.total), "clicks")
	// Browsers + OS side by side.
	cw := (r.contentW() - 5) / 2
	r.drawSubHead(r.margin, y, "Browsers")
	r.drawSubHead(r.margin+cw+5, y, "Operating systems")
	y += 5
	r.drawRankTable(y, "Browser", r.rd.Browsers, 8, r.margin, cw)
	r.drawRankTable(y, "OS", r.rd.OS, 8, r.margin+cw+5, cw)
	r.drawFooter()
}

func (r *pdfReport) drawSources() {
	y := r.newSection("Traffic sources", "Referrers grouped into channels, plus the raw top sources sending traffic.")
	if len(r.channels) > 0 {
		r.drawSubHead(r.margin, y, "By channel")
		y += 5
		chTotal := 0
		for _, c := range r.channels {
			chTotal += c.Value
		}
		y = r.drawDonut(y, r.channels, 6, formatThousands(chTotal), "clicks")
	}
	r.drawSubHead(r.margin, y, "Top referrers")
	y += 5
	r.drawRankTable(y, "Referrer", r.rd.Referrers, 12, 0, 0)
	r.drawFooter()
}

func (r *pdfReport) drawUTM() {
	if len(r.rd.UTMSources) == 0 && len(r.rd.UTMMediums) == 0 && len(r.rd.UTMCampaigns) == 0 {
		return
	}
	y := r.newSection("UTM attribution", "Traffic broken down by the UTM parameters attached to your links.")
	cw := (r.contentW() - 5) / 2
	r.drawSubHead(r.margin, y, "utm_source")
	r.drawSubHead(r.margin+cw+5, y, "utm_medium")
	y += 5
	r.drawRankTable(y, "Source", r.rd.UTMSources, 8, r.margin, cw)
	yEnd := r.drawRankTable(y, "Medium", r.rd.UTMMediums, 8, r.margin+cw+5, cw)
	y = yEnd + 3
	r.drawSubHead(r.margin, y, "utm_campaign")
	y += 5
	r.drawRankTable(y, "Campaign", r.rd.UTMCampaigns, 10, 0, 0)
	r.drawFooter()
}

func (r *pdfReport) drawLanguages() {
	if len(r.rd.Languages) == 0 {
		return
	}
	y := r.newSection("Languages", "The browser languages your visitors are set to.")
	r.drawRankTable(y, "Language", r.rd.Languages, 12, 0, 0)
	r.drawFooter()
}

func (r *pdfReport) drawQuality() {
	y := r.newSection("Traffic quality", "A breakdown of legitimate clicks versus bots, VPN/proxy traffic, and dark-social visits.")
	qRows := []reportRow{
		{Label: "Human", Value: r.rd.HumanClicks},
		{Label: "Bot / filtered", Value: r.rd.BotClicks},
	}
	y = r.drawDonut(y, qRows, 2, fmt.Sprintf("%.1f%%", r.humanPct), "human")
	cells := []kpiCell{
		{label: "Bot / filtered", value: fmt.Sprintf("%.1f%%", r.botPct), hint: formatThousands(r.rd.BotClicks) + " clicks"},
		{label: "VPN / proxy", value: fmt.Sprintf("%.1f%%", r.vpnPct), hint: formatThousands(r.rd.VPNClicks) + " clicks"},
		{label: "Dark social", value: fmt.Sprintf("%.1f%%", r.darkPct), hint: formatThousands(r.rd.DarkSocial) + " clicks"},
	}
	r.drawKPIs(y, cells, 3)
	r.drawFooter()
}

func (r *pdfReport) drawConversions() {
	if r.rd.Leads == 0 && r.rd.Sales == 0 && r.rd.Revenue == 0 {
		return
	}
	y := r.newSection("Conversions", "Leads and sales attributed to tracked links in this period.")
	convRate := "-"
	if r.total > 0 {
		convRate = fmt.Sprintf("%.1f%% click to lead", float64(r.rd.Leads)*100/float64(r.total))
	}
	cells := []kpiCell{
		{label: "Leads", value: formatThousands(r.rd.Leads), hint: convRate},
		{label: "Sales", value: formatThousands(r.rd.Sales), hint: "completed"},
		{label: "Revenue", value: formatMoney(r.rd.Revenue, r.rd.Currency), hint: "tracked in period"},
	}
	r.drawKPIs(y, cells, 3)
	r.drawFooter()
}

func (r *pdfReport) drawTopLinks() {
	if len(r.rd.TopLinks) == 0 {
		return
	}
	y := r.newSection("Top links", "The links driving the most clicks this period.")
	r.drawRankTable(y, "Short code", r.rd.TopLinks, 20, 0, 0)
	r.drawFooter()
}

func (r *pdfReport) drawRecent() {
	if len(r.rd.Recent) == 0 {
		return
	}
	y := r.newSection("Recent activity", fmt.Sprintf("The most recent %d clicks with device and location context.", len(r.rd.Recent)))

	// Custom mini-table.
	w := r.contentW()
	rowH := 5.5
	headerH := 6.0
	h := headerH + float64(len(r.rd.Recent))*rowH + 3
	r.panel(r.margin, y, w, h)

	// Columns.
	cTime := 25.0
	cLoc := 45.0
	cDev := 25.0
	cBrw := 25.0
	// remaining -> source
	// Header.
	x := r.margin + 3
	r.text(x, y+1.5, "TIME", "", 6.8, r.colFg3)
	r.text(x+cTime, y+1.5, "LOCATION", "", 6.8, r.colFg3)
	r.text(x+cTime+cLoc, y+1.5, "DEVICE", "", 6.8, r.colFg3)
	r.text(x+cTime+cLoc+cDev, y+1.5, "BROWSER", "", 6.8, r.colFg3)
	r.text(x+cTime+cLoc+cDev+cBrw, y+1.5, "SOURCE", "", 6.8, r.colFg3)
	r.setDraw(r.colHair2)
	r.pdf.SetLineWidth(0.1)
	r.pdf.Line(r.margin+2, y+headerH-0.5, r.margin+w-2, y+headerH-0.5)

	for i, rc := range r.rd.Recent {
		ry := y + headerH + float64(i)*rowH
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
		dev := rc.Device
		if dev == "" {
			dev = "-"
		}
		if rc.Bot {
			dev += " (bot)"
		}
		brw := rc.Browser
		if brw == "" {
			brw = "-"
		}
		r.text(x, ry+0.5, rc.Time.In(r.loc).Format("Jan 2, 15:04"), "", 7.5, r.colFg)
		r.text(x+cTime, ry+0.5, truncStr(loc, 20), "", 7.5, r.colFg)
		devColor := r.colFg
		if rc.Bot {
			devColor = r.colRed
		}
		r.text(x+cTime+cLoc, ry+0.5, truncStr(dev, 11), "", 7.5, devColor)
		r.text(x+cTime+cLoc+cDev, ry+0.5, truncStr(brw, 11), "", 7.5, r.colFg)
		r.text(x+cTime+cLoc+cDev+cBrw, ry+0.5, truncStr(src, 30), "", 7.5, r.colFg2)
		if i < len(r.rd.Recent)-1 {
			r.pdf.Line(r.margin+2, ry+rowH-0.3, r.margin+w-2, ry+rowH-0.3)
		}
	}
	r.drawFooter()
}

func (r *pdfReport) drawAppendix() {
	y := r.newSection("Appendix", "Definitions and technical metadata for this report.")
	r.drawSubHead(r.margin, y, "Definitions")
	y += 5
	defs := [][2]string{
		{"Total clicks", "All redirect events recorded for the link(s) in the period."},
		{"Unique visitor", "A distinct IP address seen in the period."},
		{"Returning visitor", "An IP that clicked more than once in the period."},
		{"Human click", "A click not flagged by bot-detection heuristics."},
		{"Bot / filtered", "Traffic identified as automated or non-human."},
		{"VPN / proxy", "Clicks routed through anonymizing networks."},
		{"Dark social", "Direct traffic with no measurable referrer (e.g. DMs)."},
		{"Referrer channel", "Bucketing of referrer hosts into Search, Social, etc."},
		{"UTM", "Campaign tags (source, medium, campaign) attached to the link."},
		{"Growth", "Change in total clicks vs the previous equal-length period."},
	}
	cw := (r.contentW() - 6) / 2
	panelH := float64((len(defs)+1)/2)*12 + 6
	r.panel(r.margin, y, r.contentW(), panelH)
	for i, d := range defs {
		row := i / 2
		col := i % 2
		dx := r.margin + 4 + float64(col)*(cw+3)
		dy := y + 3 + float64(row)*12
		r.text(dx, dy, d[0], "B", 8, r.colFg)
		r.wrapText(dx, dy+4, cw-6, d[1], "", 7.5, r.colFg2)
	}
	y += panelH + 5

	// Metadata table.
	r.drawSubHead(r.margin, y, "Report metadata")
	y += 5
	meta := [][2]string{
		{"Generated at", r.now.Format("2 January 2006 · 15:04:05")},
		{"Report ID", r.reportID},
		{"Timezone", r.tzLabel},
		{"Range", r.rangeLabel},
		{"Date range", r.since.Format("2 Jan 2006") + " - " + r.now.Format("2 Jan 2006")},
		{"Links analyzed", formatThousands(r.rd.LinkCount)},
		{"Clicks scanned", formatThousands(r.total)},
	}
	rowH := 6.5
	h := float64(len(meta))*rowH + 3
	r.panel(r.margin, y, r.contentW(), h)
	for i, m := range meta {
		my := y + 2 + float64(i)*rowH
		r.text(r.margin+4, my, m[0], "", 8, r.colFg3)
		r.text(r.margin+55, my, m[1], "", 8, r.colFg)
		if i < len(meta)-1 {
			r.setDraw(r.colHair2)
			r.pdf.SetLineWidth(0.08)
			r.pdf.Line(r.margin+2, my+rowH-1, r.margin+r.contentW()-2, my+rowH-1)
		}
	}
	r.drawFooter()
}
