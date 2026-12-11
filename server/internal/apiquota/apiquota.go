// Package apiquota enforces the two developer-API limits together: a
// per-minute burst limit and a monthly request quota.
//
// Why two: the monthly quota is the commercial ceiling, but on its own it lets a
// customer spend a whole month's allowance in seconds and take the API down for
// everyone. The per-minute limit bounds instantaneous load; the monthly quota
// bounds total consumption.
//
// Where state lives:
//   - Redis holds both live counters, so the hot path is one round trip and
//     nothing touches Postgres per request.
//   - Postgres (api_usage_monthly) is the durable record. Redis flushes to it
//     periodically, and a cold Redis key reseeds from it, otherwise flushing
//     the cache would hand every customer a fresh allowance.
//
// Keying: both limits are per workspace. A client IP is wrong in both directions
// for an API: customers behind one NAT would share a bucket, while a customer
// rotating IPs (Lambda, CI, mobile) would evade it. A token is wrong too: the
// published limit is per workspace, and a customer with five tokens would get
// five times the advertised burst.
//
// Failure mode: fail open, but not unbounded. If Redis is unreachable we serve
// the request rather than take a paying customer's integration down over our own
// cache outage, yet a plain fail-open means a cache blip lifts every limit at
// once, which is exactly when the origin can least afford it. So a process-local
// token bucket at the plan's rate takes over. It cannot enforce the monthly quota
// (that needs shared state) but it does keep instantaneous load bounded.
package apiquota

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"sync"
	"time"

	"go.uber.org/zap"
	"golang.org/x/time/rate"

	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
)

// Outcome describes why a request was allowed or refused.
type Outcome int

const (
	Allowed Outcome = iota
	// RateExceeded: too many requests this minute. Transient: Retry-After is
	// meaningful and small.
	RateExceeded
	// QuotaExceeded: the monthly allowance is spent. Retry-After would be days,
	// so callers get a distinct code and a reset timestamp instead of being told
	// to retry shortly.
	QuotaExceeded
)

// Limits are the plan's allowances. Zero means "denied", never "unlimited".
type Limits struct {
	RequestsPerMonth int
	RatePerMinute    int
}

// Decision carries everything needed to answer the request and set headers.
type Decision struct {
	Outcome Outcome

	RateLimit     int
	RateRemaining int
	RateResetUnix int64
	RetryAfter    int

	QuotaLimit     int
	QuotaUsed      int
	QuotaRemaining int
	QuotaResetUnix int64

	// QuotaWarnPercent is 80 or 100 once the caller crosses that share of the
	// monthly allowance, else 0. Lets clients act before they are cut off.
	QuotaWarnPercent int
}

// flushEvery controls how often the Redis monthly counter is persisted. Every
// request would be a write per call: the whole reason the counter is in Redis.
const flushEvery = 100

// checkScript runs both limits in one round trip.
//
// Ordering matters. The burst check comes first and returns early, so a request
// rejected for bursting never consumes monthly quota. If the monthly limit is
// exceeded the increment is rolled back, so api_usage_monthly counts requests we
// served rather than attempts.
//
// KEYS[1] burst key   KEYS[2] month key
// ARGV[1] burst window ms   ARGV[2] month key ttl ms
// ARGV[3] rate limit        ARGV[4] monthly limit
// Returns: {outcome, burstCount, burstTTLms, monthCount}
//
//	outcome 0=allowed 1=rate exceeded 2=quota exceeded
const checkScript = `
local rateLimit  = tonumber(ARGV[3])
local monthLimit = tonumber(ARGV[4])

local b = redis.call("INCR", KEYS[1])
if b == 1 then redis.call("PEXPIRE", KEYS[1], ARGV[1]) end
local bttl = redis.call("PTTL", KEYS[1])

if b > rateLimit then
  return {1, b, bttl, tonumber(redis.call("GET", KEYS[2]) or "0")}
end

local m = redis.call("INCR", KEYS[2])
if m == 1 then redis.call("PEXPIRE", KEYS[2], ARGV[2]) end

if m > monthLimit then
  redis.call("DECR", KEYS[2])
  return {2, b, bttl, m - 1}
end

return {0, b, bttl, m}
`

func burstKey(workspaceID string) string {
	return "trims:apiquota:burst:" + workspaceID
}

// Local fallback
//
// Used only when Redis cannot answer. Keyed per workspace, at the plan's rate,
// with a burst of one minute's allowance so a caller that was well inside its
// limit does not start seeing 429s the moment the cache hiccups.

type localBucket struct {
	limiter  *rate.Limiter
	perMin   int
	lastSeen time.Time
}

var (
	localBuckets   = map[string]*localBucket{}
	localBucketsMu sync.Mutex
)

// allowLocal reports whether the request fits the process-local ceiling.
//
// The bucket is rebuilt when the plan's rate changes, otherwise an upgrade would
// not take effect until the entry was evicted.
func allowLocal(workspaceID string, perMinute int) bool {
	if perMinute <= 0 {
		return false
	}
	now := time.Now()

	localBucketsMu.Lock()
	b, ok := localBuckets[workspaceID]
	if !ok || b.perMin != perMinute {
		b = &localBucket{
			limiter: rate.NewLimiter(rate.Limit(float64(perMinute)/60.0), perMinute),
			perMin:  perMinute,
		}
		localBuckets[workspaceID] = b
	}
	b.lastSeen = now
	// Opportunistic eviction: this map is only touched during a cache outage, so
	// sweeping here costs nothing in normal operation and stops the map growing
	// for the lifetime of the process.
	if len(localBuckets) > 4096 {
		for k, v := range localBuckets {
			if now.Sub(v.lastSeen) > 10*time.Minute {
				delete(localBuckets, k)
			}
		}
	}
	limiter := b.limiter
	localBucketsMu.Unlock()

	return limiter.Allow()
}

func monthKey(workspaceID string, now time.Time) string {
	return fmt.Sprintf("trims:apiquota:month:%s:%s", workspaceID, now.UTC().Format("2006-01"))
}

// periodStart is the first instant of the current UTC month.
func periodStart(now time.Time) time.Time {
	u := now.UTC()
	return time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// periodEnd is the first instant of the next UTC month, when the quota resets.
func periodEnd(now time.Time) time.Time {
	return periodStart(now).AddDate(0, 1, 0)
}

// Check applies both limits and reports the decision.
//
// Both are keyed on the workspace, which is what the published limits promise.
//
// A zero RatePerMinute or RequestsPerMonth denies the request: the plan carries
// no API allowance.
func Check(ctx context.Context, workspaceID string, limits Limits) Decision {
	now := time.Now().UTC()
	reset := periodEnd(now)

	d := Decision{
		Outcome:        Allowed,
		RateLimit:      limits.RatePerMinute,
		QuotaLimit:     limits.RequestsPerMonth,
		QuotaResetUnix: reset.Unix(),
		RateResetUnix:  now.Add(time.Minute).Unix(),
	}

	if limits.RatePerMinute <= 0 || limits.RequestsPerMonth <= 0 {
		d.Outcome = QuotaExceeded
		d.RetryAfter = int(time.Until(reset).Seconds())
		return d
	}

	// No Redis: the monthly quota cannot be enforced without shared state, but the
	// burst limit still can be, locally. Bounded degradation rather than none.
	if cache.Client == nil {
		return degrade(d, workspaceID, limits)
	}

	mKey := monthKey(workspaceID, now)

	monthTTL := time.Until(reset) + 48*time.Hour // outlive the period a little

	rctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()

	res, err := cache.Client.Eval(rctx, checkScript,
		[]string{burstKey(workspaceID), mKey},
		int64(time.Minute/time.Millisecond),
		int64(monthTTL/time.Millisecond),
		limits.RatePerMinute,
		limits.RequestsPerMonth,
	).Result()
	if err != nil {
		// Degrade rather than bypass, and say so: a silent lifting of billing
		// limits is worse than a noisy one.
		zap.L().Warn("apiquota: redis check failed, falling back to local limit", zap.Error(err))
		return degrade(d, workspaceID, limits)
	}

	vals, ok := res.([]any)
	if !ok || len(vals) < 4 {
		zap.L().Warn("apiquota: unexpected redis reply, falling back to local limit")
		return degrade(d, workspaceID, limits)
	}

	outcome := toInt(vals[0])
	burst := toInt(vals[1])
	ttlMs := toInt(vals[2])
	month := toInt(vals[3])

	// month == 1 on an allowed request means this INCR created the month key:
	// the first request of the month, or Redis lost the key (restart, failover,
	// eviction). Continue from the persisted total in both cases.
	if outcome == 0 && month == 1 {
		if total, ok := reseedCreatedKey(ctx, mKey, workspaceID, now); ok {
			month = total
			if month > limits.RequestsPerMonth {
				// Already over the allowance (for example after a downgrade): undo
				// this request's unit, exactly as the script does.
				dctx, dcancel := context.WithTimeout(ctx, 200*time.Millisecond)
				cache.Client.Decr(dctx, mKey)
				dcancel()
				month--
				outcome = 2
			}
		}
	}

	d.RateRemaining = max0(limits.RatePerMinute - burst)
	d.QuotaUsed = month
	d.QuotaRemaining = max0(limits.RequestsPerMonth - month)
	if ttlMs > 0 {
		d.RateResetUnix = now.Add(time.Duration(ttlMs) * time.Millisecond).Unix()
	}

	// Warn before cutting off, so an integration can react.
	if limits.RequestsPerMonth > 0 {
		pct := float64(month) / float64(limits.RequestsPerMonth) * 100
		switch {
		case pct >= 100:
			d.QuotaWarnPercent = 100
		case pct >= 80:
			d.QuotaWarnPercent = 80
		}
	}

	switch outcome {
	case 1:
		d.Outcome = RateExceeded
		d.RetryAfter = int(math.Ceil(float64(ttlMs) / 1000.0))
		if d.RetryAfter < 1 {
			d.RetryAfter = 1
		}
	case 2:
		d.Outcome = QuotaExceeded
		d.RetryAfter = int(time.Until(reset).Seconds())
	default:
		d.Outcome = Allowed
		// Persist periodically rather than per request.
		if month%flushEvery == 0 {
			go flush(workspaceID, periodStart(now), month)
		}
	}

	return d
}

// degrade answers a request when Redis could not, applying the process-local
// burst ceiling in place of the shared one.
//
// The monthly quota is reported as untouched because we do not know
// where the caller stands: inventing a number would be worse than admitting it.
func degrade(d Decision, workspaceID string, limits Limits) Decision {
	d.QuotaRemaining = limits.RequestsPerMonth
	if allowLocal(workspaceID, limits.RatePerMinute) {
		d.RateRemaining = limits.RatePerMinute
		return d
	}
	d.Outcome = RateExceeded
	d.RateRemaining = 0
	d.RetryAfter = 1
	return d
}

// AllowEndpoint applies an additional, tighter per-minute limit for a single
// expensive endpoint, on top of the plan's overall burst limit.
//
// This is a separate limit rather than weighting requests into
// "API units": customers can reason about "300 requests/min, exports 5/min",
// whereas a unit currency is hard to explain, hard to forecast and impossible to
// withdraw once published.
// Keyed on the workspace, matching Check, so minting extra tokens does not
// multiply the allowance.
func AllowEndpoint(ctx context.Context, workspaceID, endpoint string, perMinute int) (bool, int) {
	if cache.Client == nil || perMinute <= 0 {
		return true, 0
	}
	key := "trims:apiquota:ep:" + endpoint + ":" + workspaceID
	rctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	res, err := cache.Client.Eval(rctx, `
local c = redis.call("INCR", KEYS[1])
if c == 1 then redis.call("PEXPIRE", KEYS[1], ARGV[1]) end
return {c, redis.call("PTTL", KEYS[1])}
`, []string{key}, int64(time.Minute/time.Millisecond)).Result()
	if err != nil {
		return true, 0 // fail open
	}
	vals, ok := res.([]any)
	if !ok || len(vals) < 2 {
		return true, 0
	}
	if toInt(vals[0]) > perMinute {
		retry := int(math.Ceil(float64(toInt(vals[1])) / 1000.0))
		if retry < 1 {
			retry = 1
		}
		return false, retry
	}
	return true, 0
}

// reseedCreatedKey makes a month counter that the check script has just
// created continue from the persisted total, and returns the new total.
//
// Without this, evicting or restarting Redis would reset every customer's
// monthly usage to zero: a trivially exploitable way to get unlimited requests.
//
// It runs only for the request whose INCR created the key, so exactly one
// request per key creation pays the database lookup and the total is never
// added twice. A process-local "already reseeded" memo would not do: Redis
// losing the key later in the month (a restart or failover) would restart the
// counter at zero, and two processes reseeding the same cold key at once could
// both add the total.
func reseedCreatedKey(ctx context.Context, key, workspaceID string, now time.Time) (int, bool) {
	if db.Pool == nil {
		return 0, false
	}
	dbCtx, dbCancel := db.WithTimeout(ctx)
	defer dbCancel()
	var persisted int64
	if err := db.Pool.QueryRow(dbCtx,
		`SELECT requests FROM api_usage_monthly WHERE workspace_id = $1 AND period_start = $2::date`,
		workspaceID, periodStart(now).Format("2006-01-02"),
	).Scan(&persisted); err != nil || persisted <= 0 {
		return 0, false // no usage recorded yet this month (or the lookup failed)
	}

	rctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	total, err := cache.Client.IncrBy(rctx, key, persisted).Result()
	if err != nil {
		return 0, false
	}
	return int(total), true
}

// flush persists the live counter. Monotonic: GREATEST prevents an out-of-order
// or stale flush from lowering a recorded total.
func flush(workspaceID string, period time.Time, value int) {
	if db.Pool == nil || value <= 0 {
		return
	}
	ctx, cancel := db.WithTimeout(context.Background())
	defer cancel()
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO api_usage_monthly (workspace_id, period_start, requests, updated_at)
		VALUES ($1, $2::date, $3, NOW())
		ON CONFLICT (workspace_id, period_start) DO UPDATE
		   SET requests = GREATEST(api_usage_monthly.requests, EXCLUDED.requests),
		       updated_at = NOW()`,
		workspaceID, period.Format("2006-01-02"), value,
	); err != nil {
		zap.L().Warn("apiquota: usage flush failed", zap.Error(err))
	}
}

// Usage reports the persisted monthly total for display in the dashboard,
// preferring the live Redis counter when present.
func Usage(ctx context.Context, workspaceID string) (int, time.Time) {
	now := time.Now().UTC()
	if cache.Client != nil {
		rctx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		if v, err := cache.Client.Get(rctx, monthKey(workspaceID, now)).Result(); err == nil {
			if n, cerr := strconv.Atoi(v); cerr == nil {
				return n, periodEnd(now)
			}
		}
	}
	if db.Pool == nil {
		return 0, periodEnd(now)
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var persisted int64
	_ = db.Pool.QueryRow(dbCtx,
		`SELECT requests FROM api_usage_monthly WHERE workspace_id = $1 AND period_start = $2::date`,
		workspaceID, periodStart(now).Format("2006-01-02"),
	).Scan(&persisted)
	return int(persisted), periodEnd(now)
}

func toInt(v any) int {
	switch n := v.(type) {
	case int64:
		return int(n)
	case int:
		return n
	case string:
		i, _ := strconv.Atoi(n)
		return i
	}
	return 0
}

func max0(v int) int {
	if v < 0 {
		return 0
	}
	return v
}
