package app

import (
	"strings"
	"testing"
	"time"
)

func TestApplyLinkUTMs(t *testing.T) {
	u := linkUTM{Source: "news", Medium: "email", Campaign: "spring"}
	cases := []struct{ name, in, want string }{
		{"appends to bare url", "https://ex.com/p", "https://ex.com/p?utm_campaign=spring&utm_medium=email&utm_source=news"},
		{"keeps existing query order", "https://ex.com/p?b=2&a=1", "https://ex.com/p?b=2&a=1&utm_campaign=spring&utm_medium=email&utm_source=news"},
		// The link's own value wins over a stale baked-in copy.
		{"link utm replaces baked-in key", "https://ex.com/?utm_source=ads&x=1", "https://ex.com/?x=1&utm_campaign=spring&utm_medium=email&utm_source=news"},
		{"keeps keys the link does not set", "https://ex.com/?utm_term=shoes", "https://ex.com/?utm_term=shoes&utm_campaign=spring&utm_medium=email&utm_source=news"},
		{"non-http untouched", "mailto:a@b.com", "mailto:a@b.com"},
		{"relative untouched", "/path", "/path"},
	}
	for _, c := range cases {
		if got := applyLinkUTMs(c.in, u); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
	if got := applyLinkUTMs("https://ex.com/", linkUTM{}); got != "https://ex.com/" {
		t.Errorf("empty utm changed url: %q", got)
	}
	same := "https://ex.com/?utm_source=news&utm_medium=email&utm_campaign=spring"
	if got := applyLinkUTMs(same, u); got != same {
		t.Errorf("already-matching url changed: %q", got)
	}
	tc := linkUTM{Term: "running shoes", Content: "hero"}
	if got := applyLinkUTMs("https://ex.com/", tc); got != "https://ex.com/?utm_content=hero&utm_term=running+shoes" {
		t.Errorf("term/content not applied: %q", got)
	}
}

func TestIsCampaignInactive(t *testing.T) {
	now := time.Date(2026, 10, 19, 15, 0, 0, 0, time.UTC)
	today := time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC)
	tomorrow := today.AddDate(0, 0, 1)
	if !isCampaignInactive("paused", nil, now) || !isCampaignInactive("ended", nil, now) {
		t.Error("paused/ended must be inactive")
	}
	if isCampaignInactive("active", nil, now) || isCampaignInactive("", nil, now) {
		t.Error("active/none must be active")
	}
	if isCampaignInactive("scheduled", &today, now) {
		t.Error("scheduled starting today must count as running")
	}
	if !isCampaignInactive("scheduled", &tomorrow, now) {
		t.Error("scheduled starting tomorrow must be inactive")
	}
}

func TestFallbackTarget(t *testing.T) {
	now := time.Now()
	c := linkCampaignState{Status: "paused", InactiveBehavior: inactiveFallback, FallbackURL: "https://ex.com/over"}
	if u, ok := c.fallbackTarget(now); !ok || u != "https://ex.com/over" {
		t.Errorf("expected fallback, got %q %v", u, ok)
	}
	keep := c
	keep.InactiveBehavior = inactiveKeep
	if _, ok := keep.fallbackTarget(now); ok {
		t.Error("keep must not divert")
	}
	active := c
	active.Status = "active"
	if _, ok := active.fallbackTarget(now); ok {
		t.Error("active must not divert")
	}
	noURL := c
	noURL.FallbackURL = " "
	if noURL.canDivert() {
		t.Error("blank fallback url must not divert")
	}
}

func TestValidateCampaignDates(t *testing.T) {
	if err := validateCampaignDates("2026-01-10", "2026-01-01"); err == nil {
		t.Error("end before start accepted")
	}
	if err := validateCampaignDates("2026-01-01", "2026-01-01"); err != nil {
		t.Errorf("same day rejected: %v", err)
	}
	if err := validateCampaignDates("", "2026-01-01"); err != nil {
		t.Errorf("open start rejected: %v", err)
	}
	if err := validateCampaignDates("01/02/2026", ""); err == nil {
		t.Error("bad format accepted")
	}
}

// The status worker ends a running campaign after its end date and starts a scheduled
// one on its start date. A status it would undo at the next tick must be refused when
// it is set, with a reason, instead of "succeeding" and quietly reverting.
func TestValidateCampaignSchedule(t *testing.T) {
	today := time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC)
	cases := []struct {
		name, status, start, end string
		ok                       bool
	}{
		{"active, no dates", "active", "", "", true},
		{"active, ends today", "active", "", "2026-12-08", true},
		{"active, ended yesterday", "active", "", "2026-12-07", false},
		{"resume an ended campaign without moving its end date", "active", "2026-11-01", "2026-11-30", false},
		{"ended stays allowed after its end date", "ended", "2026-11-01", "2026-11-30", true},
		{"paused after its end date", "paused", "", "2026-11-30", true},
		{"scheduled for tomorrow", "scheduled", "2026-12-09", "", true},
		{"scheduled for today is already running", "scheduled", "2026-12-08", "", false},
		{"scheduled with no start", "scheduled", "", "", false},
		{"scheduled, but the end date passed", "scheduled", "2026-12-09", "2026-12-01", false},
	}
	for _, c := range cases {
		err := validateCampaignSchedule(c.status, c.start, c.end, today)
		if c.ok && err != nil {
			t.Errorf("%s: refused: %v", c.name, err)
		}
		if !c.ok && err == nil {
			t.Errorf("%s: accepted", c.name)
		}
	}
	// A date late in the UTC day elsewhere must still count as that UTC day.
	ist := time.FixedZone("IST", 5*3600+1800)
	if err := validateCampaignSchedule("active", "", "2026-12-08", time.Date(2026, 12, 9, 2, 0, 0, 0, ist)); err != nil {
		t.Errorf("an end date of today in UTC was refused from another time zone: %v", err)
	}
}

func TestCheckUTMRule(t *testing.T) {
	allow := utmRule{Field: "utm_source", AllowedValues: []string{"Google", "newsletter"}}
	if err := checkUTMRule(allow, "google", true); err != nil {
		t.Errorf("case-insensitive allow failed: %v", err)
	}
	if err := checkUTMRule(allow, "bing", true); err == nil {
		t.Error("value outside allow-list accepted")
	}
	pat := utmRule{Field: "utm_campaign", Pattern: "[a-z0-9-]+"}
	if err := checkUTMRule(pat, "spring-2026", true); err != nil {
		t.Errorf("matching value rejected: %v", err)
	}
	if err := checkUTMRule(pat, "Spring Sale!", true); err == nil {
		t.Error("pattern must be anchored")
	}
	req := utmRule{Field: "utm_medium", Required: true}
	if err := checkUTMRule(req, "", true); err == nil {
		t.Error("required missing accepted")
	}
	if err := checkUTMRule(req, "", false); err != nil {
		t.Errorf("required enforced when not asked: %v", err)
	}
	if _, err := compileUTMPattern(strings.Repeat("a", 201)); err == nil {
		t.Error("long pattern accepted")
	}
}

func TestPrimaryCurrency(t *testing.T) {
	if _, ok := primaryCurrency(nil); ok {
		t.Error("empty must be !ok")
	}
	got, _ := primaryCurrency([]currencyTotal{
		{Currency: "EUR", Amount: 500, Sales: 9},
		{Currency: "USD", Amount: 900, Sales: 1},
		{Currency: "GBP", Amount: 900, Sales: 1},
	})
	if got.Currency != "GBP" {
		t.Errorf("tie-break by code failed: %s", got.Currency)
	}
}

func TestCampaignROI(t *testing.T) {
	all := campaignRange{Days: 0}
	month := campaignRange{Days: 30}
	rev := currencyTotal{Currency: "USD", Amount: 30000}
	if _, ok, reason := campaignROI(rev, 0, "USD", true, all); ok || reason == "" {
		t.Error("no cost must refuse with reason")
	}
	if _, ok, reason := campaignROI(rev, 10000, "EUR", true, all); ok || !strings.Contains(reason, "EUR") {
		t.Errorf("mixed currency must refuse: %q", reason)
	}
	if _, ok, _ := campaignROI(rev, 10000, "USD", true, month); ok {
		t.Error("lifetime budget vs 30-day revenue must refuse")
	}
	roi, ok, _ := campaignROI(rev, 10000, "usd", true, all)
	if !ok || roi != 200 {
		t.Errorf("roi got %v %v want 200", roi, ok)
	}
	if roi, ok, _ := campaignROI(currencyTotal{Currency: "USD", Amount: 5000}, 10000, "USD", false, month); !ok || roi != -50 {
		t.Errorf("negative roi got %v %v", roi, ok)
	}
}

func TestParseCampaignRange(t *testing.T) {
	now := time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC)
	for raw, days := range map[string]int{"7": 7, "90": 90, "365": 365, "all": 0, "0": 0, "": 30, "junk": 30} {
		if got := parseCampaignRange(raw, now); got.Days != days {
			t.Errorf("%q: got %d want %d", raw, got.Days, days)
		}
	}
	if !parseCampaignRange("7", now).Since.Equal(now.AddDate(0, 0, -7)) {
		t.Error("7-day since wrong")
	}
}

func TestDescribeCampaignChanges(t *testing.T) {
	before := campaignState{Name: "A", Status: "active", InactiveBehavior: inactiveKeep}
	after := before
	if got := describeCampaignChanges(before, after); len(got) != 0 {
		t.Errorf("no-op edit produced %v", got)
	}
	after.Name = "B"
	after.Status = "paused"
	after.InactiveBehavior = inactiveFallback
	after.FallbackURL = "https://ex.com"
	got := strings.Join(describeCampaignChanges(before, after), "|")
	for _, want := range []string{"Renamed", "paused", "https://ex.com"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
}
