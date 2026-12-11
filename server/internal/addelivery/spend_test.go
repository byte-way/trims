package addelivery

import "testing"

// spendToMinor is the money conversion that decides whether ROI is right. A wrong
// factor here over- or under-states every campaign's cost, so the control
// cases (whole numbers, >2 decimals, negatives, junk) are all asserted, not just
// the happy path.
func TestSpendToMinor(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"12.34", 1234},
		{"0.99", 99},
		{"100", 10000},   // whole dollars, no decimal point
		{"5.5", 550},     // single decimal place padded to two
		{"12.345", 1234}, // >2 places truncated, not rounded
		{"12.349", 1234}, // truncation, so .349 does not become 35
		{"", 0},
		{"  7.00  ", 700}, // surrounding whitespace tolerated
		{"-3.50", -350},   // a refund/adjustment can be negative
		{"abc", 0},        // junk -> 0, never a panic
	}
	for _, c := range cases {
		if got := spendToMinor(c.in); got != c.want {
			t.Errorf("spendToMinor(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestNormalizeAdAccount(t *testing.T) {
	cases := []struct{ in, want string }{
		{"act_123", "act_123"},
		{"123", "act_123"},
		{"  456  ", "act_456"},
		{"", ""},
	}
	for _, c := range cases {
		if got := normalizeAdAccount(c.in); got != c.want {
			t.Errorf("normalizeAdAccount(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// parseMetaInsights must pull out exactly the campaign/spend/day rows and the next
// page URL, and must drop rows missing the fields the upsert keys on rather than
// writing a spend row with no campaign or no date.
func TestParseMetaInsights(t *testing.T) {
	body := []byte(`{
		"data": [
			{"campaign_id":"c1","campaign_name":"Summer Sale","spend":"12.34","account_currency":"USD","date_start":"2026-08-17","date_stop":"2026-08-17"},
			{"campaign_id":"c2","campaign_name":"Retargeting","spend":"8.00","account_currency":"EUR","date_start":"2026-08-17","date_stop":"2026-08-17"},
			{"campaign_id":"","campaign_name":"No ID","spend":"5.00","date_start":"2026-08-17"},
			{"campaign_id":"c3","campaign_name":"No Date","spend":"1.00"}
		],
		"paging": {"next":"https://graph.facebook.com/v19.0/act_1/insights?after=XYZ"}
	}`)

	rows, next, err := parseMetaInsights(body)
	if err != nil {
		t.Fatalf("parseMetaInsights: %v", err)
	}
	// The two malformed rows (no id, no date) must be dropped.
	if len(rows) != 2 {
		t.Fatalf("expected 2 valid rows, got %d: %+v", len(rows), rows)
	}
	if rows[0].CampaignID != "c1" || rows[0].CampaignName != "Summer Sale" ||
		rows[0].SpendMinor != 1234 || rows[0].Currency != "usd" || rows[0].Date != "2026-08-17" {
		t.Errorf("row 0 mismatch: %+v", rows[0])
	}
	if rows[1].Currency != "eur" || rows[1].SpendMinor != 800 {
		t.Errorf("row 1 mismatch: %+v", rows[1])
	}
	if next != "https://graph.facebook.com/v19.0/act_1/insights?after=XYZ" {
		t.Errorf("next page URL not extracted: %q", next)
	}
}

// A response with no paging block must terminate the fetch loop, not loop forever.
func TestParseMetaInsightsNoPaging(t *testing.T) {
	rows, next, err := parseMetaInsights([]byte(`{"data":[]}`))
	if err != nil {
		t.Fatalf("parseMetaInsights: %v", err)
	}
	if len(rows) != 0 {
		t.Errorf("expected 0 rows, got %d", len(rows))
	}
	if next != "" {
		t.Errorf("expected empty next, got %q", next)
	}
}
