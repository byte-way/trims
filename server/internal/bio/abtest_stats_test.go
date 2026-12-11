package bio

import (
	"math"
	"testing"
)

// A/B significance.
//
// The failure this prevents is a dashboard that declares a winner on noise. With bio-page
// traffic one variant is nearly always a few percent ahead for no reason, so a readout that
// reports the higher number will tell a creator to change their page on 40 views
// against 38, and the first time the lead flips they stop trusting the feature entirely.
//
// So the tests below are mostly about not calling a winner.

func abResultFor(splitPct int, minSample int, viewsPerBucket int64, clicksA, clicksB int64) ABTestResult {
	s := abSection(splitPct, "")
	s.Props["minSampleSize"] = float64(minSample)

	views := map[int]int64{}
	clicks := map[int]int64{}
	for b := 0; b < BucketCount; b++ {
		views[b] = viewsPerBucket
	}
	// Spread each side's clicks evenly over its own buckets, so the fold under test is the
	// bucket-to-variant mapping rather than the arithmetic.
	aBuckets, bBuckets := []int{}, []int{}
	for b := 0; b < BucketCount; b++ {
		if VariantForBucket(b, splitPct) == 0 {
			aBuckets = append(aBuckets, b)
		} else {
			bBuckets = append(bBuckets, b)
		}
	}
	spread := func(buckets []int, total int64) {
		if len(buckets) == 0 {
			return
		}
		per := total / int64(len(buckets))
		rem := total % int64(len(buckets))
		for i, b := range buckets {
			clicks[b] = per
			if int64(i) < rem {
				clicks[b]++
			}
		}
	}
	spread(aBuckets, clicksA)
	spread(bBuckets, clicksB)

	return buildABResult(&s, views, clicks)
}

// A tiny difference on tiny numbers is not a result.
func TestABResultDoesNotDeclareAWinnerOnNoise(t *testing.T) {
	// 21/100 against 19/100 per side. B is behind, but that gap is well inside chance.
	r := abResultFor(50, 100, 20, 21, 19)
	if r.Significant {
		t.Errorf("declared a winner on 21 vs 19 clicks out of 100 each (confidence %.2f); a "+
			"creator would change their page for nothing", r.Confidence)
	}
	if r.Leader != "a" {
		t.Errorf("leader is %q; the raw comparison should still name the higher side", r.Leader)
	}
	if r.Verdict == "" || r.Verdict == r.A.Label+" is winning." {
		t.Errorf("verdict %q names a winner it should not", r.Verdict)
	}
}

// A large, consistent difference is a result.
func TestABResultDeclaresAClearWinner(t *testing.T) {
	// 300/1000 against 100/1000 per side. Not subtle.
	r := abResultFor(50, 100, 200, 300, 100)
	if !r.Significant {
		t.Fatalf("did not declare a winner on 30%% vs 10%% over 1000 views each "+
			"(confidence %.2f, chi2 verdict %q)", r.Confidence, r.Verdict)
	}
	if r.Leader != "a" {
		t.Errorf("leader is %q, want a", r.Leader)
	}
	if r.Confidence < 0.99 {
		t.Errorf("confidence %.2f on an obvious difference", r.Confidence)
	}
	// 30% against 10% is a 200% relative uplift.
	if math.Abs(r.Uplift-200) > 1 {
		t.Errorf("uplift %.1f%%, want about 200%%", r.Uplift)
	}
	if r.Verdict != r.A.Label+" is winning." {
		t.Errorf("verdict %q does not name the winner", r.Verdict)
	}
}

// Both sides must reach the sample floor. A 90/10 split reaches it on A long before B, and
// calling a winner off one full side and one nearly empty one is the exact mistake the floor
// exists to prevent.
func TestABResultRequiresSampleOnBothSides(t *testing.T) {
	// 90/10: nine buckets to A, one to B. 100 views per bucket means A has 900 and B has
	// 100, so a floor of 500 is met on one side only.
	r := abResultFor(90, 500, 100, 270, 10)
	if r.A.Impressions < 500 {
		t.Fatalf("test setup wrong: A has %d impressions", r.A.Impressions)
	}
	if r.B.Impressions >= 500 {
		t.Fatalf("test setup wrong: B has %d impressions, expected below the floor", r.B.Impressions)
	}
	if r.Significant {
		t.Error("declared a winner while one side was below the sample floor")
	}
	if r.Verdict == "" {
		t.Error("no verdict explaining why there is no result yet")
	}
}

// A paused test is not an unresolved test, and must not read as one.
func TestABResultReportsAPausedTest(t *testing.T) {
	for _, split := range []int{0, 100} {
		r := abResultFor(split, 10, 100, 50, 50)
		if r.Significant {
			t.Errorf("split %d: declared a winner on a paused test", split)
		}
		if r.Verdict == "" || r.Verdict[:6] != "Paused" {
			t.Errorf("split %d: verdict %q does not say the test is paused", split, r.Verdict)
		}
	}
}

// Impressions must be attributed through the same mapping the serving path uses, or the
// report describes a split that was never served.
func TestABResultAttributesImpressionsByTheServedSplit(t *testing.T) {
	r := abResultFor(70, 0, 100, 0, 0)
	// 70% of ten buckets is seven, at 100 views each.
	if r.A.Impressions != 700 || r.B.Impressions != 300 {
		t.Errorf("a 70/30 split attributed %d/%d impressions, want 700/300",
			r.A.Impressions, r.B.Impressions)
	}
}

// Empty or degenerate tables must not produce a confidence number.
func TestChiSquaredRefusesUntestableTables(t *testing.T) {
	cases := map[string][4]int64{
		"no views on A":          {0, 0, 5, 100},
		"no views on B":          {5, 100, 0, 0},
		"no clicks at all":       {0, 100, 0, 100},
		"everybody clicked":      {100, 100, 100, 100},
		"more clicks than views": {200, 100, 5, 100},
	}
	for name, c := range cases {
		if got := chiSquared2x2(c[0], c[1], c[2], c[3]); got != 0 {
			t.Errorf("%s: chi2 = %.3f, want 0 so it reads as not significant", name, got)
		}
	}
	// A testable table must produce a non-zero statistic, or the assertions above
	// would pass on a function that always returned 0.
	if got := chiSquared2x2(300, 1000, 100, 1000); got <= chi2p99 {
		t.Fatalf("CONTROL FAILED: an obvious difference gave chi2 = %.3f, so the refusals "+
			"above prove nothing", got)
	}
}

// Identical rates are not a lead in either direction.
func TestCompareVariantsWithEqualRates(t *testing.T) {
	a := ABVariantStat{Impressions: 500, Clicks: 50, CTR: 10}
	b := ABVariantStat{Impressions: 500, Clicks: 50, CTR: 10}
	leader, conf, uplift := compareVariants(a, b)
	if leader != "" || conf != 0 || uplift != 0 {
		t.Errorf("equal rates reported leader=%q confidence=%.2f uplift=%.1f", leader, conf, uplift)
	}
}

// A zero-CTR loser must not produce an infinite uplift. Dividing by it is the obvious bug
// and it renders as "Infinity% better" on a dashboard.
func TestUpliftAgainstAZeroBaselineIsFinite(t *testing.T) {
	a := ABVariantStat{Impressions: 500, Clicks: 50, CTR: 10}
	b := ABVariantStat{Impressions: 500, Clicks: 0, CTR: 0}
	_, _, uplift := compareVariants(a, b)
	if math.IsInf(uplift, 0) || math.IsNaN(uplift) {
		t.Errorf("uplift against a zero baseline is %v", uplift)
	}
}
