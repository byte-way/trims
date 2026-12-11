package app

import (
	"os"
	"testing"
	"time"
)

// TestRenderReportPDFSmoke is a smoke test: given a minimal fake dataset, the
// renderer must produce non-empty valid-looking PDF bytes. If TRIMS_PDF_OUT is
// set to a filesystem path, the PDF is written there for manual inspection.
func TestRenderReportPDFSmoke(t *testing.T) {
	rd := reportData{
		TotalClicks:    12483,
		UniqueVisitors: 8712,
		LinkCount:      42,
		BotClicks:      312,
		HumanClicks:    12171,
		ReturnVisits:   2911,
		CountriesCount: 34,
		DarkSocial:     740,
		VPNClicks:      201,
		AvgClickScore:  74,
		PrevClicks:     9200,
		Leads:          128,
		Sales:          21,
		Revenue:        419900,
		Currency:       "usd",
		Daily: []reportRow{
			{Label: "2026-07-14", Value: 620},
			{Label: "2026-07-15", Value: 812},
			{Label: "2026-07-16", Value: 940},
			{Label: "2026-07-17", Value: 1105},
			{Label: "2026-07-18", Value: 890},
			{Label: "2026-07-19", Value: 704},
			{Label: "2026-07-20", Value: 1220},
			{Label: "2026-07-21", Value: 1408},
			{Label: "2026-07-22", Value: 1611},
			{Label: "2026-07-23", Value: 1773},
		},
		HourOfDay: makeHours(),
		DayOfWeek: []reportRow{
			{Label: "0", Value: 1240},
			{Label: "1", Value: 1811},
			{Label: "2", Value: 1902},
			{Label: "3", Value: 2110},
			{Label: "4", Value: 2201},
			{Label: "5", Value: 1998},
			{Label: "6", Value: 1221},
		},
		Countries: []reportRow{
			{Label: "India", Value: 4210}, {Label: "United States", Value: 3120},
			{Label: "Germany", Value: 1240}, {Label: "Brazil", Value: 990},
			{Label: "Indonesia", Value: 812}, {Label: "United Kingdom", Value: 704},
			{Label: "Netherlands", Value: 411}, {Label: "Australia", Value: 380},
		},
		Cities: []reportRow{
			{Label: "Mumbai", Value: 1240}, {Label: "New York", Value: 981},
			{Label: "Berlin", Value: 611}, {Label: "São Paulo", Value: 522},
			{Label: "London", Value: 502},
		},
		Devices: []reportRow{
			{Label: "Mobile", Value: 8210}, {Label: "Desktop", Value: 3512},
			{Label: "Tablet", Value: 561}, {Label: "Bot", Value: 200},
		},
		Browsers: []reportRow{
			{Label: "Chrome", Value: 6110}, {Label: "Safari", Value: 3311},
			{Label: "Firefox", Value: 1120}, {Label: "Edge", Value: 812},
			{Label: "Opera", Value: 220},
		},
		OS: []reportRow{
			{Label: "Android", Value: 5220}, {Label: "iOS", Value: 2811},
			{Label: "Windows", Value: 2411}, {Label: "macOS", Value: 1102},
			{Label: "Linux", Value: 401},
		},
		Referrers: []reportRow{
			{Label: "google.com", Value: 4100}, {Label: "twitter.com", Value: 2811},
			{Label: "facebook.com", Value: 1720}, {Label: "linkedin.com", Value: 911},
			{Label: "reddit.com", Value: 611}, {Label: "Direct", Value: 2100},
		},
		Languages: []reportRow{
			{Label: "en-US", Value: 5211}, {Label: "hi-IN", Value: 2811},
			{Label: "de-DE", Value: 1211}, {Label: "pt-BR", Value: 902},
		},
		UTMSources:   []reportRow{{Label: "twitter", Value: 2811}, {Label: "newsletter", Value: 1120}},
		UTMMediums:   []reportRow{{Label: "social", Value: 4211}, {Label: "email", Value: 1120}},
		UTMCampaigns: []reportRow{{Label: "summer-launch-2026", Value: 3120}, {Label: "webinar-invite", Value: 811}},
		TopLinks: []reportRow{
			{Label: "abc123", Value: 3210}, {Label: "xyz789", Value: 2811},
			{Label: "launch-1", Value: 1211},
		},
		Recent: []recentClick{
			{Time: time.Now().Add(-2 * time.Hour), Country: "India", City: "Mumbai", Device: "Mobile", Browser: "Chrome", Referer: "twitter.com"},
			{Time: time.Now().Add(-3 * time.Hour), Country: "United States", City: "New York", Device: "Desktop", Browser: "Safari", Referer: "google.com"},
			{Time: time.Now().Add(-4 * time.Hour), Country: "Germany", City: "Berlin", Device: "Mobile", Browser: "Firefox", Referer: ""},
		},
	}

	pdf := renderReportPDF("Summer launch campaign", "Last 30 days", time.Now().AddDate(0, 0, -30), rd, nil)
	if len(pdf) < 4000 {
		t.Fatalf("PDF too small: %d bytes", len(pdf))
	}
	if string(pdf[:5]) != "%PDF-" {
		t.Fatalf("Not a PDF: header=%q", string(pdf[:8]))
	}
	if out := os.Getenv("TRIMS_PDF_OUT"); out != "" {
		if err := os.WriteFile(out, pdf, 0644); err != nil {
			t.Fatalf("write %s: %v", out, err)
		}
		t.Logf("wrote %d bytes to %s", len(pdf), out)
	}
}

func makeHours() []reportRow {
	out := make([]reportRow, 0, 24)
	pattern := []int{40, 20, 12, 8, 6, 8, 18, 42, 88, 140, 180, 210, 250, 260, 280, 300, 320, 340, 380, 410, 380, 300, 210, 120}
	for i := 0; i < 24; i++ {
		out = append(out, reportRow{Label: intToStr(i), Value: pattern[i]})
	}
	return out
}

func intToStr(i int) string {
	if i < 10 {
		return "0" + string(rune('0'+i))
	}
	return string(rune('0'+i/10)) + string(rune('0'+i%10))
}

// A nil location must not panic: it is the fallback whenever the requester has no
// saved zone, which is the majority of accounts.
func TestRenderReportPDF_NilLocationFallsBackToUTC(t *testing.T) {
	rd := reportData{Recent: []recentClick{{Time: time.Now(), Country: "India"}}}
	pdf := renderReportPDF("Report", "Last 7 days", time.Now().AddDate(0, 0, -7), rd, nil)
	if len(pdf) < 1000 {
		t.Fatalf("nil location produced only %d bytes", len(pdf))
	}
	if string(pdf[:5]) != "%PDF-" {
		t.Fatalf("not a PDF: %q", string(pdf[:5]))
	}
}

// Rendering in a real zone must succeed and must differ from the UTC rendering,
// which is what proves the zone reaches the page rather than being accepted and
// ignored. Kolkata is chosen: its +5:30 offset shifts the clock and
// the date for part of the day, so a zone-blind renderer cannot coincidentally
// produce the same bytes.
func TestRenderReportPDF_HonoursTheRequestersZone(t *testing.T) {
	kolkata, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Skipf("tzdata unavailable: %v", err)
	}
	rd := reportData{Recent: []recentClick{
		{Time: time.Date(2026, 8, 4, 21, 30, 0, 0, time.UTC), Country: "India", City: "Mumbai"},
	}}
	since := time.Date(2026, 7, 28, 0, 0, 0, 0, time.UTC)

	utc := renderReportPDF("Report", "Last 7 days", since, rd, time.UTC)
	ist := renderReportPDF("Report", "Last 7 days", since, rd, kolkata)

	if len(utc) == 0 || len(ist) == 0 {
		t.Fatal("empty PDF")
	}
	// 21:30 UTC is 03:00 the next day in Kolkata, so the recent-clicks table and
	// the timezone label both have to change.
	if string(utc) == string(ist) {
		t.Fatal("UTC and Asia/Kolkata renders are byte-identical; the zone is being ignored")
	}
}
