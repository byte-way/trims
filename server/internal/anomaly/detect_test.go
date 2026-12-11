package anomaly

import (
	"math"
	"testing"
)

// The detector's whole justification is that median/MAD resists the masking problem
// that mean/stddev suffers from. These tests assert that property directly, because if
// it does not hold there is no reason to prefer this implementation over the simpler one.

func TestMedianAndMAD(t *testing.T) {
	// Odd count: median is the middle element.
	med, mad := medianAndMAD([]float64{1, 2, 3, 4, 100})
	if med != 3 {
		t.Errorf("median = %v, want 3", med)
	}
	// Deviations from 3: {2,1,0,1,97} -> sorted {0,1,1,2,97} -> median 1.
	if mad != 1 {
		t.Errorf("mad = %v, want 1", mad)
	}

	// Even count: median is the mean of the two middle elements.
	med, _ = medianAndMAD([]float64{10, 20, 30, 40})
	if med != 25 {
		t.Errorf("median = %v, want 25", med)
	}

	// A perfectly flat series has zero deviation.
	med, mad = medianAndMAD([]float64{7, 7, 7, 7})
	if med != 7 || mad != 0 {
		t.Errorf("flat series: median=%v mad=%v, want 7 and 0", med, mad)
	}

	// Empty must not panic.
	if m, d := medianAndMAD(nil); m != 0 || d != 0 {
		t.Errorf("empty = %v/%v, want 0/0", m, d)
	}

	// The input slice must not be reordered: it is the caller's baseline and mutating
	// it would corrupt any later use.
	in := []float64{5, 1, 3}
	_, _ = medianAndMAD(in)
	if in[0] != 5 || in[1] != 1 || in[2] != 3 {
		t.Errorf("input was mutated: %v", in)
	}
}

// The masking test. This is the reason the package does not use mean/stddev.
//
// A baseline containing one huge outlier must still flag a second unusual value. With
// mean/stddev the first spike inflates the deviation so much that the second is judged
// normal: the failure mode that makes naive detectors useless exactly when things are
// going wrong.
func TestRobustScoreResistsMasking(t *testing.T) {
	// 27 quiet days plus one enormous spike already in the window.
	baseline := make([]float64, 0, 28)
	for i := 0; i < 27; i++ {
		baseline = append(baseline, 100)
	}
	baseline = append(baseline, 100000) // contamination

	med, mad := medianAndMAD(baseline)
	// A second unusual day.
	score := robustScore(400, med, mad)
	if score < warningScore {
		t.Fatalf("robust score %v failed to flag a real movement after a contaminated baseline", score)
	}

	// Show the naive approach would have been fooled, so this test is
	// demonstrating a real difference rather than asserting a tautology.
	mean := 0.0
	for _, v := range baseline {
		mean += v
	}
	mean /= float64(len(baseline))
	varsum := 0.0
	for _, v := range baseline {
		varsum += (v - mean) * (v - mean)
	}
	stddev := math.Sqrt(varsum / float64(len(baseline)))
	naive := math.Abs(400-mean) / stddev
	if naive >= warningScore {
		t.Fatalf("premise broken: naive z-score %v also flagged it, so this case does not demonstrate masking", naive)
	}
}

// robustScore's zero-MAD branches are the ones most likely to divide by zero or return
// nonsense, so each is asserted separately.
func TestRobustScoreZeroMAD(t *testing.T) {
	// Flat and unchanged: not an anomaly.
	if s := robustScore(100, 100, 0); s != 0 {
		t.Errorf("unchanged flat series scored %v, want 0", s)
	}
	// Flat then moved: must be flagged, and must be finite.
	s := robustScore(200, 100, 0)
	if s < warningScore {
		t.Errorf("doubling against a flat baseline scored %v, expected >= %v", s, warningScore)
	}
	if math.IsInf(s, 0) || math.IsNaN(s) {
		t.Errorf("score must be finite, got %v", s)
	}
	// Always zero, now non-zero: the strongest signal available.
	if s := robustScore(50, 0, 0); s < criticalScore {
		t.Errorf("first-ever activity scored %v, expected >= %v", s, criticalScore)
	}
	// Zero and still zero: nothing happened.
	if s := robustScore(0, 0, 0); s != 0 {
		t.Errorf("zero to zero scored %v, want 0", s)
	}
	// A drop to zero from a flat baseline must be flagged.
	if s := robustScore(0, 500, 0); s < warningScore {
		t.Errorf("collapse to zero scored %v, expected >= %v", s, warningScore)
	}
}

// A normal fluctuation must not be reported. Without this the other tests could all pass
// with a detector that flags everything.
func TestRobustScoreIgnoresNormalVariation(t *testing.T) {
	baseline := []float64{100, 110, 95, 105, 98, 102, 97, 108, 103, 99,
		101, 104, 96, 107, 100, 102, 98, 105, 99, 103}
	med, mad := medianAndMAD(baseline)
	for _, v := range []float64{100, 105, 95, 110, 92} {
		if s := robustScore(v, med, mad); s >= warningScore {
			t.Errorf("ordinary value %v scored %v — detector is too sensitive", v, s)
		}
	}
	// And a genuine outlier in the same series still trips.
	if s := robustScore(500, med, mad); s < warningScore {
		t.Errorf("genuine outlier scored only %v", s)
	}
}

// Every watched metric needs a floor, or small workspaces get pure noise.
func TestMetricsHaveNoiseFloors(t *testing.T) {
	if len(metrics) == 0 {
		t.Fatal("no metrics registered")
	}
	for _, m := range metrics {
		if m.minAbsolute <= 0 {
			t.Errorf("metric %q has no noise floor, so 1 -> 4 would alert", m.name)
		}
		if m.label == "" {
			t.Errorf("metric %q has no label for the summary", m.name)
		}
		if m.unit != "count" && m.unit != "money" {
			t.Errorf("metric %q has unknown unit %q", m.name, m.unit)
		}
	}
}

// Threshold order matters: critical must be stricter than warning, or every
// warning would also be critical and every alert would notify.
func TestThresholdOrdering(t *testing.T) {
	if criticalScore <= warningScore {
		t.Fatalf("criticalScore (%v) must exceed warningScore (%v)", criticalScore, warningScore)
	}
	if minBaselinePoints > baselineDays {
		t.Fatalf("minBaselinePoints (%d) cannot exceed baselineDays (%d) or nothing is ever evaluated",
			minBaselinePoints, baselineDays)
	}
}
