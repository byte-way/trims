package app

import (
	"testing"
)

// Analytics helpers

func TestClampHistoryDays(t *testing.T) {
	if d, l := clampHistoryDays(90, 30); d != 30 || !l {
		t.Errorf("90 on a 30-day plan: got %d,%v", d, l)
	}
	if d, l := clampHistoryDays(7, 30); d != 7 || l {
		t.Errorf("7 on a 30-day plan: got %d,%v", d, l)
	}
	if d, l := clampHistoryDays(365, 0); d != 365 || l {
		t.Errorf("unlimited plan must not clamp: got %d,%v", d, l)
	}
}
