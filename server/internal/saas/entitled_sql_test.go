package saas

import (
	"strings"
	"testing"
)

// The SQL itself runs against Postgres only in production and in the pg tests;
// these pin the parts that decide what counts as entitled, so the admin screens
// cannot drift from GetWorkspacePlan's rules without a test noticing.
func TestEntitledSubscriptionSQL(t *testing.T) {
	t.Setenv("BILLING_PAST_DUE_GRACE_DAYS", "14")
	got := EntitledSubscriptionSQL("s")
	for _, want := range []string{
		// provider-backed: status only
		"s.status IN ('active','trialing') AND COALESCE(s.stripe_subscription_id,'') <> ''",
		// granted: until current_period_end
		"COALESCE(s.stripe_subscription_id,'') = ''",
		"s.current_period_end IS NULL OR s.current_period_end > NOW()",
		// past_due: inside the grace window
		"s.status = 'past_due' AND 14 > 0",
		"make_interval(days => 14)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("EntitledSubscriptionSQL is missing %q\n%s", want, got)
		}
	}
	// A LEFT JOIN with no row must read as not entitled, not NULL.
	if !strings.HasPrefix(got, "COALESCE((") || !strings.HasSuffix(got, "), false)") {
		t.Errorf("EntitledSubscriptionSQL must be NULL-safe:\n%s", got)
	}
	if strings.Contains(got, "%!") {
		t.Errorf("format error in EntitledSubscriptionSQL:\n%s", got)
	}

	t.Setenv("BILLING_PAST_DUE_GRACE_DAYS", "0")
	if !strings.Contains(EntitledSubscriptionSQL("s"), "s.status = 'past_due' AND 0 > 0") {
		t.Error("grace 0 must make past_due never entitled")
	}
}

func TestEffectivePlanSQL(t *testing.T) {
	got := EffectivePlanSQL("sub")
	if !strings.Contains(got, "sub.status IN ('active','trialing')") {
		t.Errorf("EffectivePlanSQL does not use the alias:\n%s", got)
	}
	if !strings.Contains(got, "THEN COALESCE(NULLIF(sub.plan,'basic'),'free') ELSE 'free' END") {
		t.Errorf("EffectivePlanSQL must report basic and ended plans as free:\n%s", got)
	}
	if strings.Contains(got, "%!") {
		t.Errorf("format error in EffectivePlanSQL:\n%s", got)
	}
}
