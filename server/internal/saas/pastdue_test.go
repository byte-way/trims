package saas

import "testing"

// The dunning grace window is the difference between "your bank declined a renewal
// and Paddle is retrying" and "you have lost access to your analytics". Getting the
// default or the env parsing wrong is silent and only shows up as churn, so pin it.

func TestPastDueGraceDays(t *testing.T) {
	cases := []struct {
		name string
		env  string
		set  bool
		want int
	}{
		{name: "unset falls back to the default", set: false, want: DefaultPastDueGraceDays},
		{name: "empty falls back to the default", env: "", set: true, want: DefaultPastDueGraceDays},
		{name: "explicit value is honoured", env: "30", set: true, want: 30},
		{
			// Zero is a real choice, not a mistake: it revokes entitlements the
			// moment a payment fails. It must not become the default.
			name: "zero means no grace at all",
			env:  "0", set: true, want: 0,
		},
		{
			// A negative interval would move the cutoff into the future and grant
			// a paid plan to subscriptions that failed long ago.
			name: "negative is clamped to zero",
			env:  "-5", set: true, want: 0,
		},
		{
			// Better to fall back to a sane window than to interpret junk as zero
			// and cut everyone off.
			name: "garbage falls back to the default",
			env:  "fourteen", set: true, want: DefaultPastDueGraceDays,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.set {
				t.Setenv("BILLING_PAST_DUE_GRACE_DAYS", tc.env)
			}
			if got := PastDueGraceDays(); got != tc.want {
				t.Fatalf("PastDueGraceDays() = %d, want %d", got, tc.want)
			}
		})
	}
}

// The default has to cover Paddle's retry schedule, which runs to roughly two
// weeks; a shorter grace window would cut off anyone whose payment recovers on a
// later attempt.
func TestDefaultPastDueGraceCoversDunningWindow(t *testing.T) {
	if DefaultPastDueGraceDays < 14 {
		t.Fatalf("default grace is %d days, which is shorter than Paddle's dunning window",
			DefaultPastDueGraceDays)
	}
}
