package app

import (
	"testing"

	"golang.org/x/time/rate"

	"github.com/byte-way/trims/server/internal/saas"
)

// The app's own authenticated API (/api/*) exposes the same capabilities as the
// priced developer API, so the per-user budget follows the plan. A flat 1,800
// requests a minute for every signed-in user would exceed every paid API tier.

// Every plan must carry a session budget. A zero would be read as "unset" and
// fall back to the floor, which un-tiers the limit.
func TestPlans_AllDefineASessionBudget(t *testing.T) {
	for _, name := range []string{"free", "pro", "intermediate", "advanced", "nonexistent-plan"} {
		p := saas.PlanForName(name)
		if p.SessionRatePerMinute <= 0 {
			t.Fatalf("plan %q has no SessionRatePerMinute", name)
		}
	}
}

// The session budget must stay well below what the old flat ceiling allowed,
// otherwise the bypass is still open.
func TestPlans_SessionBudgetIsBelowTheOldFlatCeiling(t *testing.T) {
	const oldFlatPerMinute = 1800
	for _, name := range []string{"free", "pro", "intermediate", "advanced"} {
		p := saas.PlanForName(name)
		if p.SessionRatePerMinute >= oldFlatPerMinute {
			t.Fatalf("plan %q allows %d/min, which is no tighter than the %d/min it replaced",
				name, p.SessionRatePerMinute, oldFlatPerMinute)
		}
	}
}

// Paid plans get more headroom than free, and the ordering must be monotonic:
// an upgrade that lowered a limit would be a billing bug.
func TestPlans_SessionBudgetRisesWithTier(t *testing.T) {
	tiers := []string{"free", "pro", "intermediate", "advanced"}
	prev := 0
	for _, name := range tiers {
		got := saas.PlanForName(name).SessionRatePerMinute
		if got < prev {
			t.Fatalf("plan %q allows %d/min, less than the tier below it (%d/min)", name, got, prev)
		}
		prev = got
	}
}

// Even the free budget has to be comfortable for a person driving a browser. A
// heavy dashboard page issues on the order of 10-30 requests, so anything under a
// few hundred per minute risks throttling ordinary use.
func TestPlans_FreeSessionBudgetFitsRealDashboardUse(t *testing.T) {
	const heaviestPageLoad = 30
	got := saas.PlanForName("free").SessionRatePerMinute
	if got < heaviestPageLoad*4 {
		t.Fatalf("free allows %d/min, under four of the heaviest page loads (%d requests each)",
			got, heaviestPageLoad)
	}
}

// A plan-lookup failure must neither become unmetered access nor lock a paying
// customer out of their own dashboard.
func TestSessionRateFloor_IsBoundedButUsable(t *testing.T) {
	if sessionRateFloor <= 0 {
		t.Fatal("the floor must permit traffic; a failed lookup should not lock users out")
	}
	if sessionRateFloor >= 1800 {
		t.Fatalf("floor %d/min is as permissive as the ceiling it replaced", sessionRateFloor)
	}
	if free := saas.PlanForName("free").SessionRatePerMinute; sessionRateFloor > free*4 {
		t.Fatalf("floor %d/min is far above the free budget %d/min; inducing lookup "+
			"failures would then be an upgrade", sessionRateFloor, free)
	}
}

// A per-user bucket has to be rebuilt when the plan's budget changes, or an
// upgrade would not take effect until the cleanup sweep evicted the entry.
func TestGetLimiterAt_RebuildsWhenTheBudgetChanges(t *testing.T) {
	rl := newIPRateLimiter(1, 1)
	t.Cleanup(rl.Stop)

	small := rl.getLimiterAt("user:u1:scope", rate.Limit(1), 1)
	// Spend it, so a stale bucket would refuse the next call.
	if !small.Allow() {
		t.Fatal("a fresh bucket should allow its first request")
	}
	if small.Allow() {
		t.Fatal("a burst-1 bucket should refuse the second request")
	}

	large := rl.getLimiterAt("user:u1:scope", rate.Limit(10), 600)
	if large == small {
		t.Fatal("bucket was reused despite a different budget")
	}
	if !large.Allow() {
		t.Fatal("the rebuilt bucket should allow traffic at the new budget")
	}
}

// The same key and budget must reuse the bucket, otherwise every request gets a
// full allowance and nothing is limited at all.
func TestGetLimiterAt_ReusesBucketForTheSameBudget(t *testing.T) {
	rl := newIPRateLimiter(1, 1)
	t.Cleanup(rl.Stop)

	a := rl.getLimiterAt("user:u1:scope", rate.Limit(1), 1)
	b := rl.getLimiterAt("user:u1:scope", rate.Limit(1), 1)
	if a != b {
		t.Fatal("same key and budget produced two buckets; the limit would never bind")
	}
	if !a.Allow() {
		t.Fatal("first request should be allowed")
	}
	if b.Allow() {
		t.Fatal("second request through the same bucket should be refused")
	}
}

// Only the limiter guarding /api/* is plan-scaled. Applying it to the credential
// limiters would make login throttling depend on a database lookup.
func TestOnlyTheAPILimiterIsPlanScaled(t *testing.T) {
	initRateLimiters()
	t.Cleanup(func() {
		apiLimiter.Stop()
		authLimiter.Stop()
		shortenLimiter.Stop()
		redirectLimiter.Stop()
		oauthLimiter.Stop()
	})

	if !apiLimiter.planScaled {
		t.Fatal("apiLimiter is not plan-scaled; the cookie API bypass is still open")
	}
	for name, l := range map[string]*IPRateLimiter{
		"authLimiter":     authLimiter,
		"shortenLimiter":  shortenLimiter,
		"redirectLimiter": redirectLimiter,
		"oauthLimiter":    oauthLimiter,
	} {
		if l.planScaled {
			t.Fatalf("%s is plan-scaled; it would need a plan lookup on an "+
				"unauthenticated path", name)
		}
	}
}
