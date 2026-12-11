package apiquota

import (
	"context"
	"testing"
	"time"
)

// A plan with no API allowance must be refused outright. Zero has to mean
// "denied", never "unlimited", otherwise a defaulted or missing value
// becomes unmetered access.
func TestCheck_ZeroAllowanceIsDenied(t *testing.T) {
	for _, lim := range []Limits{
		{RequestsPerMonth: 0, RatePerMinute: 30},
		{RequestsPerMonth: 50000, RatePerMinute: 0},
		{},
	} {
		d := Check(context.Background(), "ws", lim)
		if d.Outcome != QuotaExceeded {
			t.Fatalf("limits %+v: got outcome %v, want QuotaExceeded", lim, d.Outcome)
		}
		if d.RetryAfter <= 0 {
			t.Fatalf("limits %+v: expected a positive Retry-After, got %d", lim, d.RetryAfter)
		}
	}
}

// resetLocal clears the process-local fallback buckets between tests, which
// otherwise leak state across cases in the same package.
func resetLocal(t *testing.T) {
	t.Helper()
	localBucketsMu.Lock()
	localBuckets = map[string]*localBucket{}
	localBucketsMu.Unlock()
}

// With no Redis configured a request must still be served: an API should not go
// down because its cache is absent, and the reported allowance should look
// untouched, because we do not know where the caller stands.
func TestCheck_ServesTrafficWithoutRedis(t *testing.T) {
	resetLocal(t)
	lim := Limits{RequestsPerMonth: 50000, RatePerMinute: 30}
	d := Check(context.Background(), "ws", lim)
	if d.Outcome != Allowed {
		t.Fatalf("got %v, want Allowed when Redis is absent", d.Outcome)
	}
	if d.RateRemaining != 30 || d.QuotaRemaining != 50000 {
		t.Fatalf("got rate=%d quota=%d, want 30/50000", d.RateRemaining, d.QuotaRemaining)
	}
	if d.RateLimit != 30 || d.QuotaLimit != 50000 {
		t.Fatalf("limits not echoed: %+v", d)
	}
}

// Failing open must not mean unlimited. A plain bypass lifts every customer's
// limit at the exact moment the origin can least afford it, so a process-local
// bucket at the plan's rate takes over. The monthly quota cannot be enforced
// without shared state, but instantaneous load still can be.
func TestCheck_WithoutRedisStillBoundsBurst(t *testing.T) {
	resetLocal(t)
	lim := Limits{RequestsPerMonth: 1000000, RatePerMinute: 5}

	// The bucket is created full, so one minute's worth is immediately available.
	for i := 1; i <= 5; i++ {
		if d := Check(context.Background(), "ws", lim); d.Outcome != Allowed {
			t.Fatalf("request %d: got %v, want Allowed within the local burst", i, d.Outcome)
		}
	}
	d := Check(context.Background(), "ws", lim)
	if d.Outcome != RateExceeded {
		t.Fatalf("got %v, want RateExceeded — a cache outage must not lift the limit", d.Outcome)
	}
	if d.RetryAfter < 1 {
		t.Fatalf("RetryAfter=%d, want at least 1s so a client backs off", d.RetryAfter)
	}
}

// One workspace exhausting the local fallback must not refuse another's traffic.
func TestCheck_LocalFallbackIsPerWorkspace(t *testing.T) {
	resetLocal(t)
	lim := Limits{RequestsPerMonth: 1000000, RatePerMinute: 1}

	if d := Check(context.Background(), "ws1", lim); d.Outcome != Allowed {
		t.Fatalf("ws1 first: got %v", d.Outcome)
	}
	if d := Check(context.Background(), "ws1", lim); d.Outcome != RateExceeded {
		t.Fatalf("ws1 second: got %v, want RateExceeded", d.Outcome)
	}
	if d := Check(context.Background(), "ws2", lim); d.Outcome != Allowed {
		t.Fatalf("ws2: got %v, want Allowed — one workspace must not exhaust another", d.Outcome)
	}
}

// An upgrade has to take effect immediately, not once the cached bucket happens
// to be evicted.
func TestCheck_LocalFallbackFollowsPlanChanges(t *testing.T) {
	resetLocal(t)
	small := Limits{RequestsPerMonth: 1000000, RatePerMinute: 1}
	large := Limits{RequestsPerMonth: 1000000, RatePerMinute: 60}

	Check(context.Background(), "ws", small)
	if d := Check(context.Background(), "ws", small); d.Outcome != RateExceeded {
		t.Fatalf("expected the small allowance to be spent, got %v", d.Outcome)
	}
	if d := Check(context.Background(), "ws", large); d.Outcome != Allowed {
		t.Fatalf("after an upgrade: got %v, want Allowed", d.Outcome)
	}
}

// The quota resets at the start of the next UTC month, and that is what clients
// are told via X-RateLimit-Quota-Reset.
func TestPeriodBoundaries(t *testing.T) {
	cases := []struct {
		now       string
		wantStart string
		wantEnd   string
	}{
		{"2026-08-01T00:00:00Z", "2026-08-01T00:00:00Z", "2026-09-01T00:00:00Z"},
		{"2026-08-15T13:45:12Z", "2026-08-01T00:00:00Z", "2026-09-01T00:00:00Z"},
		{"2026-12-31T23:59:59Z", "2026-12-01T00:00:00Z", "2027-01-01T00:00:00Z"},
		// Leap year February.
		{"2028-02-29T12:00:00Z", "2028-02-01T00:00:00Z", "2028-03-01T00:00:00Z"},
	}
	for _, c := range cases {
		now, err := time.Parse(time.RFC3339, c.now)
		if err != nil {
			t.Fatal(err)
		}
		if got := periodStart(now).Format(time.RFC3339); got != c.wantStart {
			t.Errorf("periodStart(%s) = %s, want %s", c.now, got, c.wantStart)
		}
		if got := periodEnd(now).Format(time.RFC3339); got != c.wantEnd {
			t.Errorf("periodEnd(%s) = %s, want %s", c.now, got, c.wantEnd)
		}
	}
}

// Usage is bucketed per workspace per UTC month, so keys must not collide across
// either dimension, otherwise one workspace would spend another's allowance.
func TestMonthKey_IsolatesWorkspaceAndMonth(t *testing.T) {
	aug, _ := time.Parse(time.RFC3339, "2026-08-15T00:00:00Z")
	sep, _ := time.Parse(time.RFC3339, "2026-09-01T00:00:00Z")

	if monthKey("ws1", aug) == monthKey("ws2", aug) {
		t.Fatal("different workspaces share a monthly key")
	}
	if monthKey("ws1", aug) == monthKey("ws1", sep) {
		t.Fatal("different months share a key")
	}
	if a, b := monthKey("ws1", aug), monthKey("ws1", aug); a != b {
		t.Fatal("key is not stable for the same inputs")
	}
}

// The burst limit is per workspace, matching the published limit, and isolated
// between workspaces so one customer cannot spend another's allowance.
func TestBurstKey_IsPerWorkspace(t *testing.T) {
	if burstKey("ws1") == burstKey("ws2") {
		t.Fatal("different workspaces share a burst key")
	}
	if a, b := burstKey("ws1"), burstKey("ws1"); a != b {
		t.Fatal("key is not stable for the same workspace")
	}
	// Burst and quota must not collide in the same keyspace, or one would clobber
	// the other's counter.
	if burstKey("ws1") == monthKey("ws1", time.Now()) {
		t.Fatal("burst and month keys collide")
	}
}

// A local timezone must not shift the billing period. The server could run
// anywhere; the period is defined in UTC.
func TestPeriod_IsUTCRegardlessOfLocalZone(t *testing.T) {
	// 2026-08-01T00:30:00+05:30 is still 2026-07-31 in UTC, so it belongs to July.
	zone := time.FixedZone("IST", 5*3600+1800)
	local := time.Date(2026, 8, 1, 0, 30, 0, 0, zone)
	if got := periodStart(local).Format("2006-01"); got != "2026-07" {
		t.Fatalf("periodStart honoured local zone: got %s, want 2026-07", got)
	}
}

// AllowEndpoint must fail open when Redis is unavailable, and treat a
// non-positive limit as "no extra ceiling".
func TestAllowEndpoint_FailsOpen(t *testing.T) {
	ok, retry := AllowEndpoint(context.Background(), "ws", "analytics", 10)
	if !ok || retry != 0 {
		t.Fatalf("got ok=%v retry=%d, want true/0 without Redis", ok, retry)
	}
	if ok, _ := AllowEndpoint(context.Background(), "ws", "analytics", 0); !ok {
		t.Fatal("a zero endpoint limit should impose no ceiling")
	}
}

func TestLogRetentionDays_Default(t *testing.T) {
	t.Setenv("API_LOG_RETENTION_DAYS", "")
	if got := LogRetentionDays(); got != DefaultLogRetentionDays {
		t.Fatalf("got %d, want %d", got, DefaultLogRetentionDays)
	}
	t.Setenv("API_LOG_RETENTION_DAYS", "7")
	if got := LogRetentionDays(); got != 7 {
		t.Fatalf("got %d, want 7", got)
	}
	// Garbage must not disable retention.
	t.Setenv("API_LOG_RETENTION_DAYS", "not-a-number")
	if got := LogRetentionDays(); got != DefaultLogRetentionDays {
		t.Fatalf("got %d, want the default for unparseable input", got)
	}
}
