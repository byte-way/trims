// Package attribution decides which marketing deserves credit for revenue.
//
// Every model reads the same stored facts (attribution_touches) and differs only
// in how it weights them, so comparing models is meaningful. The ledger stores
// position (touch_index, total_touches), recency (days_before) and directness
// (is_direct, is_last_non_direct), and each model is a weight over those
// columns.
package attribution

import (
	"fmt"
	"math"
	"strings"
)

// Model identifiers. Stable strings: they appear in API requests and saved user
// preferences, so they must not change once shipped.
const (
	// ModelLastNonDirect is the default: full credit to the last touch with an
	// identifiable source, so a Facebook ad followed by a direct visit credits
	// Facebook, not "direct".
	ModelLastNonDirect = "last_non_direct"
	// ModelLastTouch gives full credit to the final touch, direct included. Simple and
	// pessimistic about upper-funnel work.
	ModelLastTouch = "last_touch"
	// ModelFirstTouch gives full credit to the touch that started the journey. Answers
	// "what introduced this customer to us".
	ModelFirstTouch = "first_touch"
	// ModelLinear splits credit evenly across every touch. The neutral baseline: it
	// makes no claim about which position matters, which makes it a useful control
	// against the opinionated models.
	ModelLinear = "linear"
	// ModelTimeDecay weights recent touches more, halving every 7 days.
	ModelTimeDecay = "time_decay"
	// ModelPositionBased gives 40% to first, 40% to last, and splits 20% across the
	// middle. The common "U-shaped" compromise between first and last touch.
	ModelPositionBased = "position_based"
)

// timeDecayHalfLifeDays is the half-life for ModelTimeDecay: seven days, the
// default in Google Ads and GA, so numbers match what users see elsewhere.
const timeDecayHalfLifeDays = float64(DefaultHalfLifeDays)

// clampHalfLife bounds a half-life to the allowed settings range, defaulting when unset.
func clampHalfLife(days float64) float64 {
	if days <= 0 || math.IsNaN(days) || math.IsInf(days, 0) {
		return timeDecayHalfLifeDays
	}
	if days < MinHalfLifeDays {
		return MinHalfLifeDays
	}
	if days > MaxHalfLifeDays {
		return MaxHalfLifeDays
	}
	return days
}

// Model describes one attribution model for the API and the UI.
type Model struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Description is written for a marketer deciding which to trust.
	Description string `json:"description"`
	// MultiTouch is false for models that hand all credit to a single touch. The UI
	// uses this to explain why single-touch models show whole numbers and multi-touch
	// ones show fractions.
	MultiTouch bool `json:"multiTouch"`
}

// Models is the ordered catalogue, default first.
func Models() []Model {
	return []Model{
		{ModelLastNonDirect, "Last non-direct click", "Credits the last campaign that brought someone in, ignoring direct visits. The default, and what most analytics tools show.", false},
		{ModelLastTouch, "Last click", "Credits whatever happened immediately before the conversion, including direct visits.", false},
		{ModelFirstTouch, "First click", "Credits whatever introduced the customer to you.", false},
		{ModelLinear, "Even split", "Splits credit equally across every touch in the journey. A neutral baseline to compare the others against.", true},
		{ModelTimeDecay, "Time decay", "Gives more credit to touches closer to the sale, halving every half-life (7 days unless changed in attribution settings).", true},
		{ModelPositionBased, "Position based", "40% to the first touch, 40% to the last, and the rest shared across the middle.", true},
	}
}

// IsModel reports whether id is a known model.
func IsModel(id string) bool {
	for _, m := range Models() {
		if m.ID == id {
			return true
		}
	}
	return false
}

// NormalizeModel returns a valid model id, falling back to the default for an
// unknown one, so a stale bookmark shows the standard report instead of an
// error.
func NormalizeModel(id string) string {
	id = strings.TrimSpace(strings.ToLower(id))
	if IsModel(id) {
		return id
	}
	return ModelLastNonDirect
}

// weightExprHL is weightExpr with an explicit time-decay half-life. The half-life is a
// float clamped to the settings range and formatted as a numeric literal, so it can
// never carry SQL.
func weightExprHL(model string, halfLifeDays float64) string {
	switch model {
	case ModelFirstTouch:
		return `CASE WHEN t.touch_index = 0 THEN 1.0 ELSE 0.0 END`

	case ModelLastTouch:
		return `CASE WHEN t.touch_index = t.total_touches - 1 THEN 1.0 ELSE 0.0 END`

	case ModelLastNonDirect:
		// The flag is precomputed by the builder. A path whose every touch is direct
		// credits its last touch, so no model drops those conversions and every model's
		// total stays the same.
		return `CASE
			WHEN t.is_last_non_direct THEN 1.0
			WHEN NOT EXISTS (
				SELECT 1 FROM attribution_touches d
				 WHERE d.conversion_type = t.conversion_type
				   AND d.conversion_id = t.conversion_id
				   AND d.is_last_non_direct
			) AND t.touch_index = t.total_touches - 1 THEN 1.0
			ELSE 0.0 END`

	case ModelLinear:
		return `1.0 / GREATEST(t.total_touches, 1)`

	case ModelTimeDecay:
		// 2^(-days/half_life). POWER on a numeric is exact enough here and avoids the
		// float rounding that would make a path's weights fail to sum to 1.
		return fmt.Sprintf(`POWER(2.0, -1.0 * (t.days_before / %0.4f))`, clampHalfLife(halfLifeDays))

	case ModelPositionBased:
		// 40/20/40, with the short paths handled explicitly so no revenue is lost:
		//   1 touch   -> it gets everything
		//   2 touches -> 50/50
		return `CASE
			WHEN t.total_touches = 1 THEN 1.0
			WHEN t.total_touches = 2 THEN 0.5
			WHEN t.touch_index = 0 THEN 0.4
			WHEN t.touch_index = t.total_touches - 1 THEN 0.4
			ELSE 0.2 / (t.total_touches - 2)
		END`
	}
	// Unreachable: NormalizeModel guarantees a known id. Defaulting to last-non-direct
	// rather than panicking keeps a future caller that forgets to normalise from
	// taking down a report.
	return weightExprHL(ModelLastNonDirect, halfLifeDays)
}

// normalizedWeightSQLHL is normalizedWeightSQL with an explicit time-decay half-life.
func normalizedWeightSQLHL(model string, halfLifeDays float64) string {
	raw := weightExprHL(model, halfLifeDays)
	return fmt.Sprintf(`
		CASE WHEN SUM(%[1]s) OVER (PARTITION BY t.conversion_type, t.conversion_id) > 0
		     THEN (%[1]s) / SUM(%[1]s) OVER (PARTITION BY t.conversion_type, t.conversion_id)
		     ELSE 0.0 END`, raw)
}
