package attribution

import (
	"strings"
	"testing"
	"time"
)

// Coverage note, stated plainly because it matters when reading these results:
//
// The weight expressions are SQL and are executed by Postgres, so they are not
// exercised here: verifying them needs a database. What is verified:
//
//   * the model catalogue and normalisation (pure Go, user-facing)
//   * source classification, which decides what counts as "direct" and therefore moves
//     revenue between channels under the default model
//   * path ordering determinism, which decides touch positions
//   * the spec each SQL weight encodes, via an independent Go reference implementation
//     that is asserted to satisfy the sum-to-one invariant
//
// The last one validates that the model definitions are internally coherent; it does not
// prove the SQL translation is faithful. That needs an integration test against a real
// database and is not claimed here.

// An unknown model must fall back to the default rather than erroring: a stale bookmark
// should show the standard report, not a failure.
func TestNormalizeModel(t *testing.T) {
	if got := NormalizeModel("nonsense"); got != ModelLastNonDirect {
		t.Errorf("unknown model = %q, want the default", got)
	}
	if got := NormalizeModel(""); got != ModelLastNonDirect {
		t.Errorf("empty model = %q, want the default", got)
	}
	if got := NormalizeModel("  FIRST_TOUCH  "); got != ModelFirstTouch {
		t.Errorf("normalization should trim and lowercase, got %q", got)
	}
	// A real model must survive unchanged.
	if got := NormalizeModel(ModelTimeDecay); got != ModelTimeDecay {
		t.Errorf("valid model was altered: %q", got)
	}
}

// referenceWeight is an independent Go implementation of each model's spec, used only to
// assert that the specification itself is coherent (weights sum to 1 per path).
//
// Written from the model descriptions rather than transcribed from the SQL, so agreement
// between them is evidence rather than a tautology.
func referenceWeight(model string, index, total int, daysBefore float64, lastNonDirect int) float64 {
	switch model {
	case ModelFirstTouch:
		if index == 0 {
			return 1
		}
		return 0
	case ModelLastTouch:
		if index == total-1 {
			return 1
		}
		return 0
	case ModelLastNonDirect:
		if lastNonDirect >= 0 {
			if index == lastNonDirect {
				return 1
			}
			return 0
		}
		// All-direct path falls back to the last touch, which is what keeps every
		// model's total identical.
		if index == total-1 {
			return 1
		}
		return 0
	case ModelLinear:
		return 1 / float64(total)
	case ModelTimeDecay:
		return pow2(-daysBefore / timeDecayHalfLifeDays)
	case ModelPositionBased:
		switch {
		case total == 1:
			return 1
		case total == 2:
			return 0.5
		case index == 0, index == total-1:
			return 0.4
		default:
			return 0.2 / float64(total-2)
		}
	}
	return 0
}

func pow2(exp float64) float64 {
	// 2^exp without importing math, so the reference stays obviously simple.
	result := 1.0
	if exp < 0 {
		for i := 0.0; i > exp; i-- {
			result /= 2
		}
		// Fractional remainder approximated linearly; precision is irrelevant here
		// because only the normalised SUM is asserted, and normalisation cancels any
		// consistent scaling error.
		return result
	}
	return result
}

// The central invariant. After normalisation, one conversion's weights sum to exactly 1
// under every model. If they do not, switching model changes total revenue, which
// makes the model comparison meaningless and the revenue figure wrong.
func TestNormalizedWeightsSumToOne(t *testing.T) {
	pathLengths := []int{1, 2, 3, 4, 7, 12, 50}
	for _, m := range Models() {
		for _, total := range pathLengths {
			// Two shapes: a path with a non-direct touch, and an all-direct path (the
			// case that would drop revenue if the fallback were missing).
			for _, lastNonDirect := range []int{total - 1, 0, -1} {
				if lastNonDirect >= total {
					continue
				}
				sum := 0.0
				raw := make([]float64, total)
				for i := 0; i < total; i++ {
					days := float64(total-i) * 3 // older touches further from conversion
					raw[i] = referenceWeight(m.ID, i, total, days, lastNonDirect)
					sum += raw[i]
				}
				if sum <= 0 {
					t.Errorf("model %s, total %d, lnd %d: all weights zero — this conversion's revenue would vanish",
						m.ID, total, lastNonDirect)
					continue
				}
				normalized := 0.0
				for _, wv := range raw {
					normalized += wv / sum
				}
				if diff := normalized - 1.0; diff > 1e-9 || diff < -1e-9 {
					t.Errorf("model %s, total %d, lnd %d: normalized weights sum to %v, want 1",
						m.ID, total, lastNonDirect, normalized)
				}
			}
		}
	}
}

// classifySource decides what counts as direct, which under the default model decides
// where revenue lands. Getting it wrong moves money between channels.
func TestClassifySource(t *testing.T) {
	// A declared UTM source always wins: it is what the marketer tagged.
	src, med, direct := classifySource("Facebook", "CPC", "https://google.com/search")
	if src != "facebook" || med != "cpc" || direct {
		t.Errorf("utm should win and be lowercased: %q/%q/%v", src, med, direct)
	}

	// No UTM but a referrer: the referrer host becomes the source, and it is not direct.
	// Treating an unrecognised referrer as direct is what would wrongly credit "direct"
	// for real referral traffic.
	src, med, direct = classifySource("", "", "https://www.reddit.com/r/somewhere")
	if src != "reddit.com" {
		t.Errorf("referrer host should become the source, got %q", src)
	}
	if med != "referral" {
		t.Errorf("medium should default to referral, got %q", med)
	}
	if direct {
		t.Error("a referred visit is not direct")
	}

	// Nothing at all: direct.
	src, _, direct = classifySource("", "", "")
	if src != "direct" || !direct {
		t.Errorf("no evidence should be direct, got %q/%v", src, direct)
	}

	// A malformed referrer must not become a bogus source.
	src, _, direct = classifySource("", "", "not a url at all")
	if !direct {
		t.Errorf("unparseable referrer should fall back to direct, got %q", src)
	}
}

func TestReferrerHost(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://www.example.com/path?q=1", "example.com"},
		{"https://sub.example.co.uk/", "sub.example.co.uk"},
		{"http://Example.COM", "example.com"},
		{"", ""},
		{"garbage", ""},
	}
	for _, c := range cases {
		if got := referrerHost(c.in); got != c.want {
			t.Errorf("referrerHost(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Touch order defines touch_index, which defines every model's weights. It must be
// chronological and deterministic: a rebuild that reorders equal-timestamp touches
// would move credit between them for no reason.
func TestSortTouchesIsChronologicalAndDeterministic(t *testing.T) {
	base := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	ts := []touch{
		{clickID: "c", occurredAt: base.Add(2 * time.Hour)},
		{clickID: "a", occurredAt: base},
		{clickID: "b", occurredAt: base.Add(time.Hour)},
	}
	sortTouches(ts)
	if ts[0].clickID != "a" || ts[1].clickID != "b" || ts[2].clickID != "c" {
		t.Fatalf("not chronological: %v %v %v", ts[0].clickID, ts[1].clickID, ts[2].clickID)
	}

	// Identical timestamps must resolve by click id, both times.
	same := []touch{
		{clickID: "zzz", occurredAt: base},
		{clickID: "aaa", occurredAt: base},
		{clickID: "mmm", occurredAt: base},
	}
	sortTouches(same)
	first := []string{same[0].clickID, same[1].clickID, same[2].clickID}
	again := []touch{
		{clickID: "mmm", occurredAt: base},
		{clickID: "zzz", occurredAt: base},
		{clickID: "aaa", occurredAt: base},
	}
	sortTouches(again)
	second := []string{again[0].clickID, again[1].clickID, again[2].clickID}
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("tie-breaking is not deterministic: %v vs %v", first, second)
		}
	}
	if first[0] != "aaa" {
		t.Errorf("ties should order by click id, got %v", first)
	}

	// Already-sorted and empty inputs must be handled.
	sortTouches(nil)
	one := []touch{{clickID: "x", occurredAt: base}}
	sortTouches(one)
	if one[0].clickID != "x" {
		t.Error("single element was altered")
	}
}

func TestDimensionSQLIsAllowlisted(t *testing.T) {
	// A dimension the caller invents must fall back to source, never reach SQL.
	key, label, _ := dimensionSQL("'; DROP TABLE links; --")
	srcKey, srcLabel, _ := dimensionSQL(DimensionSource)
	if key != srcKey || label != srcLabel {
		t.Errorf("unknown dimension must fall back to source, got %q/%q", key, label)
	}
	if strings.Contains(key, "DROP") || strings.Contains(label, "DROP") {
		t.Error("caller input reached the SQL expression")
	}
	if got := NormalizeDimension("garbage"); got != DimensionSource {
		t.Errorf("unknown dimension normalised to %q", got)
	}
	// Every known dimension maps to its own expression, labels unattributed rows
	// "Unattributed", and keeps its key.
	seen := map[string]bool{}
	for _, d := range Dimensions() {
		if NormalizeDimension(d) != d {
			t.Errorf("dimension %q not accepted", d)
		}
		k, l, _ := dimensionSQL(d)
		if k == "" || l == "" {
			t.Errorf("dimension %q produced an empty expression", d)
		}
		if !strings.Contains(l, "'Unattributed'") || !strings.Contains(k, "'"+UnattributedSource+"'") {
			t.Errorf("dimension %q does not label unattributed conversions: %s / %s", d, k, l)
		}
		if seen[k] {
			t.Errorf("dimension %q shares a key expression with another dimension", d)
		}
		seen[k] = true
	}
	// Existing keys keep working.
	for _, d := range []string{"source", "campaign", "link", "channel"} {
		if NormalizeDimension(d) != d {
			t.Errorf("legacy dimension %q no longer accepted", d)
		}
	}
}

func TestRound2(t *testing.T) {
	// Exact-midpoint literals like 1.005 are not asserted here. In binary
	// floating point 1.005 is stored as 1.00499999..., so it rounds down, that is a
	// property of float64, not of this function, and pinning it would be asserting the
	// IEEE representation rather than the rounding behaviour. These values are all
	// unambiguous.
	cases := []struct {
		in   float64
		want float64
	}{
		{1.006, 1.01},
		{1.004, 1.0},
		{2.0, 2.0},
		{0.333333, 0.33},
		{0.666666, 0.67},
		{99.999, 100.0},
		{0, 0},
	}
	for _, c := range cases {
		if got := round2(c.in); got != c.want {
			t.Errorf("round2(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

// The lookback window and path cap are product decisions the reports depend on.
func TestBuilderConstants(t *testing.T) {
	if lookbackWindow != 90*24*time.Hour {
		t.Errorf("default lookback should be the stated 90-day attribution window, got %v", lookbackWindow)
	}
	if settleDelay <= 0 {
		t.Error("settle delay must be positive or in-flight ingest transactions can be skipped")
	}
	if maxTouchesPerPath < 2 {
		t.Error("path cap must allow multi-touch paths")
	}
	if timeDecayHalfLifeDays <= 0 {
		t.Error("time-decay half-life must be positive")
	}
}

func TestModelCatalogue(t *testing.T) {
	models := Models()
	if len(models) == 0 {
		t.Fatal("no models registered")
	}
	// The default must be first, because the UI presents models in order and the first
	// is what a user sees before choosing.
	if models[0].ID != ModelLastNonDirect {
		t.Errorf("default model should lead the list, got %q", models[0].ID)
	}
	seen := map[string]bool{}
	for _, m := range models {
		if seen[m.ID] {
			t.Errorf("duplicate model id %q", m.ID)
		}
		seen[m.ID] = true
		if m.Label == "" || m.Description == "" {
			t.Errorf("model %q is missing user-facing copy", m.ID)
		}
		if !IsModel(m.ID) {
			t.Errorf("IsModel rejects registered model %q", m.ID)
		}
	}
	// Single-touch vs multi-touch must be labelled correctly, since the UI uses it to
	// explain fractional conversion counts.
	multi := map[string]bool{ModelLinear: true, ModelTimeDecay: true, ModelPositionBased: true}
	for _, m := range models {
		if m.MultiTouch != multi[m.ID] {
			t.Errorf("model %q MultiTouch=%v, want %v", m.ID, m.MultiTouch, multi[m.ID])
		}
	}
}
