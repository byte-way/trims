package app

import (
	"strings"
	"testing"
	"time"
)

// Reports

func TestReportUnsubscribeToken(t *testing.T) {
	t.Setenv("JWT_SECRET", strings.Repeat("unit-test-secret-", 4))
	tok := reportUnsubscribeToken("3f1c2d4e-0000-4000-8000-000000000001", "Ann@Example.com")
	id, email, ok := parseReportUnsubscribeToken(tok)
	if !ok || id != "3f1c2d4e-0000-4000-8000-000000000001" || email != "ann@example.com" {
		t.Fatalf("round trip failed: %v %q %q", ok, id, email)
	}
	if _, _, ok := parseReportUnsubscribeToken(tok + "x"); ok {
		t.Error("tampered token must be rejected")
	}
	next, removed := removeReportRecipient("a@x.com, ann@example.com;b@y.com", "ANN@example.com")
	if !removed || next != "a@x.com, b@y.com" {
		t.Errorf("removeReportRecipient = %q,%v", next, removed)
	}
}

func TestApplyReportMetrics(t *testing.T) {
	rd := reportData{UniqueVisitors: 5, Countries: []reportRow{{Label: "US"}}, Devices: []reportRow{{Label: "x"}},
		Referrers: []reportRow{{Label: "r"}}, UTMSources: []reportRow{{Label: "u"}}, Daily: []reportRow{{Label: "d"}}}
	applyReportMetrics(&rd, map[string]bool{"clicks": true, "devices": true})
	if rd.UniqueVisitors != 0 || rd.Countries != nil || rd.Referrers != nil || rd.UTMSources != nil {
		t.Error("unselected sections must be omitted")
	}
	if rd.Devices == nil || rd.Daily == nil {
		t.Error("selected sections must be kept")
	}
	all := reportData{Countries: []reportRow{{Label: "US"}}}
	applyReportMetrics(&all, nil)
	if all.Countries == nil {
		t.Error("no selection means all sections")
	}
}

func TestRenderReportCSVIsSingleSanitisedCSV(t *testing.T) {
	rd := reportData{TotalClicks: 3, Daily: []reportRow{{Label: "2026-01-01", Value: 3}},
		TopLinks:          []reportRow{{Label: "=cmd()", Value: 3}},
		RevenueByCurrency: []currencyTotal{{Currency: "jpy", Amount: 1000}}}
	out := string(renderReportCSV("R", "Last 7 days", time.Now().AddDate(0, 0, -7), rd, time.UTC))
	if strings.HasPrefix(out, "PK") {
		t.Fatal("csv format must not be a ZIP")
	}
	for _, want := range []string{"Daily clicks", "Top links", "Revenue (JPY),1000"} {
		if !strings.Contains(out, want) {
			t.Errorf("CSV missing %q", want)
		}
	}
	if strings.Contains(out, "\n=cmd()") || strings.Contains(out, ",=cmd()") {
		t.Error("formula cells must be sanitised")
	}
}
