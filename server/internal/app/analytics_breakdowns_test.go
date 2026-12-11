package app

import (
	"regexp"
	"strings"
	"testing"
)

func TestCitiesBreakdownSQL(t *testing.T) {
	all := citiesBreakdownSQL(false)
	if strings.Contains(all, "$3") {
		t.Error("without a country the query must not filter on one")
	}
	byCountry := citiesBreakdownSQL(true)
	if !strings.Contains(byCountry, "LOWER($3)") {
		t.Error("with a country the query must filter on $3")
	}
	for _, q := range []string{all, byCountry} {
		for _, want := range []string{
			"ae.is_bot = false",    // matches the bot-filtered country totals
			"l.workspace_id = $1",  // one workspace only
			"l.deleted_at IS NULL", // live links only
			"ae.created_at >= $2",  // the requested window
		} {
			if !strings.Contains(q, want) {
				t.Errorf("cities query is missing %q", want)
			}
		}
	}
}

func TestHourlyHeatmapSQL(t *testing.T) {
	q := hourlyHeatmapSQL("$3", analyticsScope{From: "analytics_events ae", Where: "ae.short_code = $1"})

	// PostgreSQL refuses GROUP BY on the output aliases here, because
	// ae.created_at is then neither grouped nor aggregated.
	if regexp.MustCompile(`GROUP BY\s+weekday`).MatchString(q) {
		t.Error("the heatmap must not group by the weekday alias")
	}
	if !regexp.MustCompile(`GROUP BY\s+1,\s*2`).MatchString(q) {
		t.Error("the heatmap must group by ordinal")
	}
	for _, want := range []string{
		"EXTRACT(DOW FROM (ae.created_at AT TIME ZONE $3)",
		"EXTRACT(HOUR FROM (ae.created_at AT TIME ZONE $3)",
		"+ 6) % 7", // Monday first, to match the rows the UI labels Mon..Sun
		"FROM analytics_events ae WHERE ae.short_code = $1",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("heatmap query is missing %q", want)
		}
	}
}
