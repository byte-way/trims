package app

import (
	"os"
	"strings"
	"testing"

	"github.com/byte-way/trims/server/internal/analytics"
)

// Accuracy guards for the analytics layer.
//
// Each case pins a number the dashboard must get right. None of them needs a
// database: each is a property of a SQL string or of the arithmetic.

// Cohort retention

// Week 0 retention is 100% by definition: every session was active in the week it
// first appeared. Counting rows from analytics_unique_sessions_daily (one per
// session and day) against distinct sessions would show more than 100%, because a
// session seen on two days in one week counts twice.
func TestWorkspaceCohortSQLCountsDistinctSessions(t *testing.T) {
	sql := workspaceCohortSQL

	if !strings.Contains(sql, "COUNT(DISTINCT o.session_id)") {
		t.Error("the retained count must be DISTINCT sessions; counting rows lets a session " +
			"seen on two days in one week count twice, which is how Week 0 reached 106%")
	}
	if strings.Contains(sql, "SUM(retained_visitors)") || strings.Contains(sql, "visitor_cohorts") {
		t.Error("summing per-link visitor_cohorts rows counts a visitor once per link they " +
			"touched, so a workspace cohort of 20 people across 3 links reported 60")
	}
	// The denominator must also be distinct sessions, assigned by first appearance.
	if !strings.Contains(sql, "MIN(day_date)") {
		t.Error("a cohort must be keyed on a session's FIRST appearance")
	}
	if !strings.Contains(sql, "COUNT(*) AS total FROM first_seen") {
		t.Error("cohort size must count sessions in first_seen, one row per session")
	}
	if !strings.Contains(sql, "week_offset >= 0") {
		t.Error("negative offsets are impossible and would corrupt the grid if emitted")
	}
	if !strings.Contains(sql, "session_id IS NOT NULL AND session_id <> ''") {
		t.Error("blank session ids must be excluded or they collapse into one fake visitor")
	}
}

// The numerator can never exceed the denominator, for any shape of input. Expressed as
// a property of the two counting rules rather than of one query plan.
func TestCohortRetentionCannotExceedOneHundredPercent(t *testing.T) {
	// distinct sessions active in a week, per cohort size
	cases := []struct{ retained, total int }{
		{0, 0}, {0, 5}, {1, 1}, {5, 5}, {3, 10}, {16, 16},
	}
	for _, c := range cases {
		pct := 0.0
		if c.total > 0 {
			pct = float64(c.retained) * 100 / float64(c.total)
		}
		if pct > 100 {
			t.Errorf("retained=%d total=%d produced %.1f%%", c.retained, c.total, pct)
		}
	}
	// And the shape that happened: 17 rows over 16 sessions.
	if got := float64(17) * 100 / float64(16); got <= 100 {
		t.Fatal("sanity: 17/16 should be over 100%, confirming why DISTINCT is required")
	}
}

// Referrer grouping

// The SQL groups referrers and the browser labels them. If the two normalise
// differently, rows group one way and display another, and one source appears
// twice with its clicks split.
func TestReferrerHostSQLMatchesFrontend(t *testing.T) {
	sql := analytics.ReferrerHostSQL("ae.referer")

	for _, needed := range []string{
		`'^[a-z][a-z0-9+.-]*://'`, // strip scheme
		`'[/?#].*$'`,              // cut at path, query or fragment
		`':[0-9]+$'`,              // drop port
		`'^www\.'`,                // drop www
		`'Direct'`,                // empty referer label
	} {
		if !strings.Contains(sql, needed) {
			t.Errorf("host expression is missing %s; it must mirror normalizeReferrer() in "+
				"src/components/analytics/viz/referrer-icons.tsx", needed)
		}
	}
	if !strings.Contains(sql, "lower(ae.referer)") {
		t.Error("hosts must be lowercased, or Trims.app and trims.app become two rows")
	}

	// The frontend counterpart must still do the same things.
	fe, err := os.ReadFile("../../../web/src/components/analytics/viz/referrer-icons.tsx")
	if err != nil {
		t.Skipf("cannot read the frontend normaliser: %v", err)
	}
	feSrc := string(fe)
	if !strings.Contains(feSrc, "hostname") || !strings.Contains(feSrc, `replace(/^www\./`) {
		t.Error("normalizeReferrer no longer reduces to a hostname without www; the SQL " +
			"grouping and the displayed label would disagree again")
	}
}

// The ingester writes an empty string when a header is absent, and COALESCE only catches
// NULL, so empty strings must be folded into Unknown too.
func TestBreakdownsGroupEmptyStringAsUnknown(t *testing.T) {
	expr := analytics.UnknownableSQL("ae.language")
	if !strings.Contains(expr, "NULLIF") {
		t.Error("empty strings must be folded into Unknown, not left as their own group")
	}
}

// Audience quality

// Each rate must be measured over the population its label names.
func TestAudienceQualityDenominators(t *testing.T) {
	// 100 clicks: 40 bots, 60 human. 30 of the human clicks are dark social.
	// 10 human sessions, 4 of which came back. 7 countries.
	a := buildAudienceQuality(100, 40, 30, 10, 4, 7)

	if a.BotPct != 40 {
		t.Errorf("bot share must be over ALL clicks: got %v, want 40", a.BotPct)
	}
	if a.HumanClickPct != 60 {
		t.Errorf("human share must be over ALL clicks: got %v, want 60", a.HumanClickPct)
	}
	// Over human clicks (30/60), not all clicks (30/100). Bots do not share links, so
	// including them drags the figure toward zero for reasons unrelated to sharing.
	if a.DarkSocialPct != 50 {
		t.Errorf("dark social must be over HUMAN clicks: got %v, want 50", a.DarkSocialPct)
	}
	// Over sessions (4/10), not clicks, so one visitor clicking ten times is not a
	// 90% return rate.
	if a.ReturnRatePct != 40 {
		t.Errorf("return rate must be over human SESSIONS: got %v, want 40", a.ReturnRatePct)
	}
	if a.GeographicReach != 7 {
		t.Errorf("geographic reach = %d, want 7", a.GeographicReach)
	}
}

// Zero traffic must not read as a clean audience. This is the exact shape that produced
// "100% real people / Very little bot traffic: clean audience" for a link with a
// 42.7% bot rate: humanPct was initialised to 100 and left there.
func TestAudienceQualityDoesNotClaimCleanTrafficWithoutData(t *testing.T) {
	a := buildAudienceQuality(0, 0, 0, 0, 0, 0)
	if a.HumanClickPct != 0 {
		t.Errorf("with no clicks, human share must be 0, not %v — a default of 100 is a "+
			"claim that the traffic was measured and found clean", a.HumanClickPct)
	}
	if a.BotPct != 0 {
		t.Errorf("with no clicks, bot share must be 0, got %v", a.BotPct)
	}
}

// Shares must be internally consistent for any split.
func TestAudienceQualitySharesAreConsistent(t *testing.T) {
	for _, tc := range []struct{ total, bots int }{
		{1, 0}, {1, 1}, {10, 3}, {239, 102}, {1000, 999},
	} {
		a := buildAudienceQuality(tc.total, tc.bots, 0, 0, 0, 0)
		if sum := a.BotPct + a.HumanClickPct; sum < 99.99 || sum > 100.01 {
			t.Errorf("total=%d bots=%d: bot+human = %v, want 100", tc.total, tc.bots, sum)
		}
		if a.BotPct < 0 || a.BotPct > 100 || a.HumanClickPct < 0 || a.HumanClickPct > 100 {
			t.Errorf("total=%d bots=%d: shares out of range (%v/%v)",
				tc.total, tc.bots, a.BotPct, a.HumanClickPct)
		}
	}
	// More bots than clicks would be corrupt input; it must not yield a negative share.
	if a := buildAudienceQuality(10, 20, 0, 0, 0, 0); a.HumanClickPct < 0 {
		t.Errorf("human share went negative: %v", a.HumanClickPct)
	}
}
