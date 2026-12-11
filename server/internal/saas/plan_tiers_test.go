package saas

import (
	"math"
	"testing"
)

// A customer paying more must never get less, so every higher tier has to keep
// every feature and every limit of the tier below it (Business, "intermediate",
// includes white label because Pro does).
func TestHigherPlansIncludeEverythingBelow(t *testing.T) {
	tiers := []string{"free", "pro", "intermediate", "advanced"}

	// For limits where 0 (or less) means unlimited.
	unlimitedIfZero := func(n int) float64 {
		if n <= 0 {
			return math.Inf(1)
		}
		return float64(n)
	}

	for i := 1; i < len(tiers); i++ {
		lower, higher := tiers[i-1], tiers[i]
		lowName, highName := PlanDisplayName(lower), PlanDisplayName(higher)

		lowFeatures, highFeatures := ResolveFeatures(lower), ResolveFeatures(higher)
		for feature, has := range lowFeatures {
			if has && !highFeatures[feature] {
				t.Errorf("%s includes %s but %s does not", lowName, feature, highName)
			}
		}

		lp, hp := planFromName(lower), planFromName(higher)
		limits := []struct {
			name      string
			low, high float64
		}{
			{"MaxLinksPerDay", float64(lp.MaxLinksPerDay), float64(hp.MaxLinksPerDay)},
			{"MaxLinksPerHour", float64(lp.MaxLinksPerHour), float64(hp.MaxLinksPerHour)},
			{"MaxLinksTotal", unlimitedIfZero(lp.MaxLinksTotal), unlimitedIfZero(hp.MaxLinksTotal)},
			{"MaxDomains", unlimitedIfZero(lp.MaxDomains), unlimitedIfZero(hp.MaxDomains)},
			{"MaxWorkspaces", unlimitedIfZero(lp.MaxWorkspaces), unlimitedIfZero(hp.MaxWorkspaces)},
			{"MaxMembers", unlimitedIfZero(lp.MaxMembers), unlimitedIfZero(hp.MaxMembers)},
			{"AnalyticsRetentionDays", float64(lp.AnalyticsRetentionDays), float64(hp.AnalyticsRetentionDays)},
			{"APIRequestsPerMonth", float64(lp.APIRequestsPerMonth), float64(hp.APIRequestsPerMonth)},
			{"APIRatePerMinute", float64(lp.APIRatePerMinute), float64(hp.APIRatePerMinute)},
			{"SessionRatePerMinute", float64(lp.SessionRatePerMinute), float64(hp.SessionRatePerMinute)},
		}
		for _, l := range limits {
			if l.high < l.low {
				t.Errorf("%s: %s allows %v but %s only %v", l.name, lowName, l.low, highName, l.high)
			}
		}
	}
}

// Early access: Pro unlocks every feature, so every plan above it must too.
// This is the exact check that would have caught Business without white label.
func TestEveryPaidPlanHasEveryFeatureDuringEarlyAccess(t *testing.T) {
	for _, plan := range []string{"pro", "intermediate", "advanced"} {
		for feature, has := range ResolveFeatures(plan) {
			if !has {
				t.Errorf("%s is missing %s", PlanDisplayName(plan), feature)
			}
		}
	}
}
