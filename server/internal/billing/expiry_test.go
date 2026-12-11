package billing

import (
	"testing"
	"time"
)

func TestOverdueAction(t *testing.T) {
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name        string
		answered    bool
		status      string
		cancelAtEnd bool
		periodEnd   time.Time
		want        string
	}{
		{"paddle says canceled", true, "canceled", true, now.Add(-2 * time.Hour), "cancel"},
		{"paddle says paused", true, "paused", false, now.Add(-48 * time.Hour), "cancel"},
		{"paddle says renewed", true, "active", false, now.Add(-48 * time.Hour), "update"},
		{"paddle says past_due", true, "past_due", false, now.Add(-48 * time.Hour), "update"},
		{"paddle says something new", true, "mystery", false, now.Add(-48 * time.Hour), "skip"},
		// No answer from Paddle: only a scheduled cancellation, a day past its date, ends locally.
		{"scheduled cancel, a day past, no api", false, "", true, now.Add(-25 * time.Hour), "local-cancel"},
		{"scheduled cancel, an hour past, no api", false, "", true, now.Add(-2 * time.Hour), "skip"},
		{"missed renewal, no api", false, "", false, now.Add(-30 * 24 * time.Hour), "skip"},
		{"no period end, no api", false, "", true, time.Time{}, "skip"},
	}
	for _, c := range cases {
		if got := overdueAction(c.answered, c.status, c.cancelAtEnd, c.periodEnd, now); got != c.want {
			t.Errorf("%s: overdueAction = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestPaddleStoredStatus(t *testing.T) {
	cases := map[string]string{
		"":         "active",
		"active":   "active",
		"trialing": "trialing",
		"past_due": "past_due",
		"canceled": "canceled",
		// The CHECK constraint has no 'paused'; a paused subscription grants nothing.
		"paused": "canceled",
	}
	for in, want := range cases {
		if got := paddleStoredStatus(in); got != want {
			t.Errorf("paddleStoredStatus(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWorkspacePlanFollowsEntitlement(t *testing.T) {
	t.Setenv("BILLING_PAST_DUE_GRACE_DAYS", "14")
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-3 * 24 * time.Hour)
	old := now.Add(-20 * 24 * time.Hour)
	cases := []struct {
		name      string
		plan      string
		status    string
		periodEnd *time.Time
		want      string
	}{
		{"active keeps the plan", "pro", "active", &recent, "pro"},
		{"trialing keeps the plan", "intermediate", "trialing", nil, "intermediate"},
		{"unknown price on a live row keeps the stored plan", "", "active", nil, ""},
		// subscription.updated with status canceled must not write "pro" back.
		{"canceled is free", "pro", "canceled", nil, "basic"},
		{"expired is free", "pro", "expired", nil, "basic"},
		{"past_due inside grace keeps the plan", "pro", "past_due", &recent, "pro"},
		{"past_due without a period end is in grace", "pro", "past_due", nil, "pro"},
		{"past_due beyond grace is free", "pro", "past_due", &old, "basic"},
	}
	for _, c := range cases {
		if got := workspacePlanForStatus(c.plan, c.status, c.periodEnd, now); got != c.want {
			t.Errorf("%s: workspacePlanForStatus = %q, want %q", c.name, got, c.want)
		}
	}

	t.Setenv("BILLING_PAST_DUE_GRACE_DAYS", "0")
	if got := workspacePlanForStatus("pro", "past_due", &recent, now); got != "basic" {
		t.Errorf("with no grace, past_due = %q, want basic", got)
	}
}
