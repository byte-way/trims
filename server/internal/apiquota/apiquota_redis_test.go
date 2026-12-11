package apiquota

// These tests execute checkScript for real against an in-process Redis
// (miniredis), which runs the same Lua. Everything else in this package's tests
// only exercises the fail-open paths, with cache.Client nil the script never
// runs, so the enforcement logic itself was untested: the burst-before-quota
// ordering, the DECR rollback and the counter arithmetic were all assumptions.

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/byte-way/trims/server/internal/cache"
)

// withRedis points cache.Client at a fresh in-process Redis for one test and
// restores the previous state afterwards.
func withRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()

	mr := miniredis.RunT(t)
	prev := cache.Client
	cache.Client = redis.NewClient(&redis.Options{Addr: mr.Addr()})

	t.Cleanup(func() {
		_ = cache.Client.Close()
		cache.Client = prev
	})
	return mr
}

// The per-minute limit must refuse the request past the ceiling, and
// X-RateLimit-Remaining must count down to zero on the way there.
func TestCheck_BurstLimitEnforced(t *testing.T) {
	withRedis(t)
	lim := Limits{RequestsPerMonth: 1000, RatePerMinute: 3}

	wantRemaining := []int{2, 1, 0}
	for i, want := range wantRemaining {
		d := Check(context.Background(), "ws", lim)
		if d.Outcome != Allowed {
			t.Fatalf("request %d: got %v, want Allowed", i+1, d.Outcome)
		}
		if d.RateRemaining != want {
			t.Fatalf("request %d: RateRemaining=%d, want %d", i+1, d.RateRemaining, want)
		}
	}

	d := Check(context.Background(), "ws", lim)
	if d.Outcome != RateExceeded {
		t.Fatalf("4th request: got %v, want RateExceeded", d.Outcome)
	}
	if d.RetryAfter < 1 || d.RetryAfter > 60 {
		t.Fatalf("Retry-After=%d, want a sane sub-minute value", d.RetryAfter)
	}
	if d.RateRemaining != 0 {
		t.Fatalf("RateRemaining=%d, want 0 once over the limit", d.RateRemaining)
	}
}

// The ordering claim: a request refused for bursting must not consume monthly
// quota. Otherwise a client hammering the API would burn its paid allowance on
// requests it was never served, and api_usage_monthly would bill for 429s.
func TestCheck_BurstRejectionDoesNotConsumeQuota(t *testing.T) {
	mr := withRedis(t)
	lim := Limits{RequestsPerMonth: 1000, RatePerMinute: 2}

	Check(context.Background(), "ws", lim)
	Check(context.Background(), "ws", lim)

	mKey := monthKey("ws", time.Now())
	before, err := mr.Get(mKey)
	if err != nil {
		t.Fatalf("month key missing after 2 allowed requests: %v", err)
	}
	if before != "2" {
		t.Fatalf("month counter = %s after 2 served requests, want 2", before)
	}

	// Five rejected bursts.
	for i := 0; i < 5; i++ {
		if d := Check(context.Background(), "ws", lim); d.Outcome != RateExceeded {
			t.Fatalf("burst %d: got %v, want RateExceeded", i+1, d.Outcome)
		}
	}

	after, _ := mr.Get(mKey)
	if after != before {
		t.Fatalf("month counter moved from %s to %s across 5 burst rejections; "+
			"rate-limited requests must not consume quota", before, after)
	}
}

// The monthly quota must refuse past the ceiling, and the rollback must leave the
// persisted counter at exactly the limit, not limit+N. The Lua INCRs before it
// can compare, so without the DECR every rejected attempt would inflate the
// number we later flush to api_usage_monthly and show the customer.
func TestCheck_QuotaExceededRollsBackCounter(t *testing.T) {
	mr := withRedis(t)
	lim := Limits{RequestsPerMonth: 3, RatePerMinute: 100}

	for i := 0; i < 3; i++ {
		if d := Check(context.Background(), "ws", lim); d.Outcome != Allowed {
			t.Fatalf("request %d: got %v, want Allowed", i+1, d.Outcome)
		}
	}

	for i := 0; i < 4; i++ {
		d := Check(context.Background(), "ws", lim)
		if d.Outcome != QuotaExceeded {
			t.Fatalf("over-quota request %d: got %v, want QuotaExceeded", i+1, d.Outcome)
		}
		if d.QuotaUsed != 3 {
			t.Fatalf("over-quota request %d: QuotaUsed=%d, want 3 (rollback failed)", i+1, d.QuotaUsed)
		}
		if d.QuotaRemaining != 0 {
			t.Fatalf("over-quota request %d: QuotaRemaining=%d, want 0", i+1, d.QuotaRemaining)
		}
		// Days away, not seconds: this is a billing ceiling, not a burst.
		if d.RetryAfter <= 60 {
			t.Fatalf("over-quota Retry-After=%d, want time until the month resets", d.RetryAfter)
		}
	}

	got, _ := mr.Get(monthKey("ws", time.Now()))
	if got != "3" {
		t.Fatalf("month counter = %s after 4 refused attempts, want 3", got)
	}
}

// Quota is a workspace-level commercial limit, so two tokens in one workspace
// draw from one pot. Issuing a second key must not double the allowance.
func TestCheck_QuotaIsSharedAcrossTokensInWorkspace(t *testing.T) {
	withRedis(t)
	lim := Limits{RequestsPerMonth: 2, RatePerMinute: 100}

	if d := Check(context.Background(), "ws", lim); d.Outcome != Allowed {
		t.Fatalf("tokA first: got %v", d.Outcome)
	}
	if d := Check(context.Background(), "ws", lim); d.Outcome != Allowed {
		t.Fatalf("tokB first: got %v", d.Outcome)
	}
	if d := Check(context.Background(), "ws", lim); d.Outcome != QuotaExceeded {
		t.Fatalf("tokB second: got %v, want QuotaExceeded — a second token must "+
			"not grant a second allowance", d.Outcome)
	}
}

// Burst is per workspace, matching the published limit: tokens in one workspace
// share the bucket, so minting five keys does not give five times the advertised
// burst.
func TestCheck_BurstIsSharedAcrossTokensInWorkspace(t *testing.T) {
	withRedis(t)
	lim := Limits{RequestsPerMonth: 1000, RatePerMinute: 1}

	if d := Check(context.Background(), "ws", lim); d.Outcome != Allowed {
		t.Fatalf("first: got %v", d.Outcome)
	}
	if d := Check(context.Background(), "ws", lim); d.Outcome != RateExceeded {
		t.Fatalf("second: got %v, want RateExceeded", d.Outcome)
	}
	// A sibling token in the same workspace draws from the same bucket, so it is
	// refused too rather than getting a fresh allowance.
	if d := Check(context.Background(), "ws", lim); d.Outcome != RateExceeded {
		t.Fatalf("sibling token: got %v, want RateExceeded — minting another key "+
			"must not multiply the burst allowance", d.Outcome)
	}
	// A different workspace is unaffected.
	if d := Check(context.Background(), "other-ws", lim); d.Outcome != Allowed {
		t.Fatalf("other workspace: got %v, want Allowed", d.Outcome)
	}
}

// Different workspaces must never share a quota pot.
func TestCheck_QuotaIsolatedBetweenWorkspaces(t *testing.T) {
	withRedis(t)
	lim := Limits{RequestsPerMonth: 1, RatePerMinute: 100}

	if d := Check(context.Background(), "ws1", lim); d.Outcome != Allowed {
		t.Fatalf("ws1: got %v", d.Outcome)
	}
	if d := Check(context.Background(), "ws1", lim); d.Outcome != QuotaExceeded {
		t.Fatalf("ws1 second: got %v, want QuotaExceeded", d.Outcome)
	}
	if d := Check(context.Background(), "ws2", lim); d.Outcome != Allowed {
		t.Fatalf("ws2: got %v, want Allowed", d.Outcome)
	}
}

// Clients get a heads-up at 80% so an integration can slow down before it is cut
// off, and 100% once the allowance is gone.
func TestCheck_QuotaWarningThresholds(t *testing.T) {
	withRedis(t)
	lim := Limits{RequestsPerMonth: 10, RatePerMinute: 100}

	// Requests 1-7 are under 80%.
	for i := 1; i <= 7; i++ {
		d := Check(context.Background(), "ws", lim)
		if d.QuotaWarnPercent != 0 {
			t.Fatalf("request %d (%d%%): warning=%d, want 0", i, i*10, d.QuotaWarnPercent)
		}
	}
	// 8, 9 cross 80%.
	for i := 8; i <= 9; i++ {
		d := Check(context.Background(), "ws", lim)
		if d.QuotaWarnPercent != 80 {
			t.Fatalf("request %d (%d%%): warning=%d, want 80", i, i*10, d.QuotaWarnPercent)
		}
	}
	// The 10th consumes the last unit and is still served.
	d := Check(context.Background(), "ws", lim)
	if d.Outcome != Allowed {
		t.Fatalf("10th request: got %v, want Allowed — the last unit is usable", d.Outcome)
	}
	if d.QuotaWarnPercent != 100 {
		t.Fatalf("10th request: warning=%d, want 100", d.QuotaWarnPercent)
	}
}

// Both counters must carry a TTL. A month key without one would outlive its
// period and permanently deny the workspace; a burst key without one would never
// refill.
func TestCheck_KeysExpire(t *testing.T) {
	mr := withRedis(t)
	Check(context.Background(), "ws", Limits{RequestsPerMonth: 100, RatePerMinute: 10})

	bTTL := mr.TTL(burstKey("ws"))
	if bTTL <= 0 || bTTL > time.Minute {
		t.Fatalf("burst TTL = %v, want (0, 1m]", bTTL)
	}
	mTTL := mr.TTL(monthKey("ws", time.Now()))
	if mTTL <= 0 {
		t.Fatalf("month key has no TTL (%v); it would outlive its period", mTTL)
	}
	if mTTL <= time.Until(periodEnd(time.Now())) {
		t.Fatalf("month TTL %v expires before the period ends", mTTL)
	}
}

// Once the burst window lapses the allowance returns, rather than the caller
// being stuck until the month rolls over.
func TestCheck_BurstWindowRefills(t *testing.T) {
	mr := withRedis(t)
	lim := Limits{RequestsPerMonth: 100, RatePerMinute: 1}

	Check(context.Background(), "ws", lim)
	if d := Check(context.Background(), "ws", lim); d.Outcome != RateExceeded {
		t.Fatalf("got %v, want RateExceeded", d.Outcome)
	}

	mr.FastForward(61 * time.Second) // expire the burst key

	if d := Check(context.Background(), "ws", lim); d.Outcome != Allowed {
		t.Fatalf("after the window lapsed: got %v, want Allowed", d.Outcome)
	}
}

// The extra per-endpoint ceiling has to count and refuse for real; it is what
// stands in for weighted "API units" on expensive routes.
func TestAllowEndpoint_Enforced(t *testing.T) {
	withRedis(t)

	for i := 1; i <= 3; i++ {
		ok, _ := AllowEndpoint(context.Background(), "ws", "analytics", 3)
		if !ok {
			t.Fatalf("call %d refused, want allowed", i)
		}
	}
	ok, retry := AllowEndpoint(context.Background(), "ws", "analytics", 3)
	if ok {
		t.Fatal("4th call allowed, want refused")
	}
	if retry < 1 || retry > 60 {
		t.Fatalf("retry=%d, want a sane sub-minute value", retry)
	}

	// A different endpoint has its own bucket...
	if ok, _ := AllowEndpoint(context.Background(), "ws", "qr", 3); !ok {
		t.Fatal("a separate endpoint must not share the analytics bucket")
	}
	// ...and so does a different workspace.
	if ok, _ := AllowEndpoint(context.Background(), "ws2", "analytics", 3); !ok {
		t.Fatal("a separate workspace must not share the endpoint bucket")
	}
}

// Usage backs the dashboard's "requests this month" figure, so it must read the
// live counter rather than only the periodically-flushed DB total.
func TestUsage_ReadsLiveCounter(t *testing.T) {
	withRedis(t)
	lim := Limits{RequestsPerMonth: 100, RatePerMinute: 100}

	for i := 0; i < 4; i++ {
		Check(context.Background(), "ws", lim)
	}

	n, reset := Usage(context.Background(), "ws")
	if n != 4 {
		t.Fatalf("Usage = %d, want 4", n)
	}
	if !reset.Equal(periodEnd(time.Now())) {
		t.Fatalf("reset = %v, want the next UTC month boundary %v", reset, periodEnd(time.Now()))
	}

	// An untouched workspace reports zero, not another workspace's total.
	if n, _ := Usage(context.Background(), "other-ws"); n != 0 {
		t.Fatalf("Usage for an unused workspace = %d, want 0", n)
	}
}

// With no database there is nothing to reseed from: a key created by the
// script is just counted from one, and the check neither panics nor blocks.
// (The reseed itself is covered against PostgreSQL in apiquota_pg_test.go.)
func TestCheck_CreatedKeyWithoutDatabaseCountsFromOne(t *testing.T) {
	mr := withRedis(t)
	lim := Limits{RequestsPerMonth: 100, RatePerMinute: 100}

	if d := Check(context.Background(), "ws", lim); d.Outcome != Allowed || d.QuotaUsed != 1 {
		t.Fatalf("first request: %+v", d)
	}
	mr.Del(monthKey("ws", time.Now())) // Redis lost the key
	if d := Check(context.Background(), "ws", lim); d.Outcome != Allowed || d.QuotaUsed != 1 {
		t.Fatalf("after the key was lost: %+v", d)
	}
}
