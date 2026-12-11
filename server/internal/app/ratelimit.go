package app

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/observability"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/redis/go-redis/v9"
	"golang.org/x/time/rate"
)

type rateLimiterEntry struct {
	limiter    *rate.Limiter
	lastAccess time.Time
}

type IPRateLimiter struct {
	mu       sync.RWMutex
	limiters map[string]*rateLimiterEntry
	r        rate.Limit
	burst    int
	stopCh   chan struct{}
	stopped  atomic.Bool

	// planScaled makes the PER-USER budget come from the caller's plan instead of
	// this limiter's fixed rate. Set on the limiter guarding /api/*: the app's own
	// authenticated API.
	//
	// Why it exists: /api/* exposes the same capabilities as the priced developer
	// API, so a flat budget here made the whole tier ladder bypassable by
	// scripting the cookie endpoints. It was 30 req/s, i.e. 1,800/min, which is
	// more than any paid API tier. The IP budget stays fixed, because an
	// unauthenticated caller has no plan.
	planScaled bool
}

var redisRateLimitScript = `
local current = redis.call("INCR", KEYS[1])
if current == 1 then
  redis.call("PEXPIRE", KEYS[1], ARGV[1])
end
local ttl = redis.call("PTTL", KEYS[1])
return {current, ttl}
`

// redisRateLimit implements sliding window rate limiting using Redis
func redisRateLimit(ctx context.Context, key string, limit int, window time.Duration) bool {
	if cache.Client == nil {
		// Allow on Redis failure (fallback to allow)
		return true
	}

	now := time.Now().UnixMilli()
	windowStart := now - window.Milliseconds()

	pipe := cache.Client.Pipeline()
	pipe.ZRemRangeByScore(ctx, key, "0", fmt.Sprintf("%d", windowStart))
	pipe.ZAdd(ctx, key, redis.Z{Score: float64(now), Member: now})
	pipe.ZCard(ctx, key)
	pipe.Expire(ctx, key, window)

	results, err := pipe.Exec(ctx)
	if err != nil {
		// Allow on Redis failure
		return true
	}

	count := results[2].(*redis.IntCmd).Val()
	return count <= int64(limit)
}

func newIPRateLimiter(r rate.Limit, b int) *IPRateLimiter {
	rl := &IPRateLimiter{
		limiters: make(map[string]*rateLimiterEntry),
		r:        r,
		burst:    b,
		stopCh:   make(chan struct{}),
	}
	go rl.cleanupLoop()
	return rl
}

func (rl *IPRateLimiter) cleanupLoop() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-rl.stopCh:
			return
		case <-ticker.C:
			rl.cleanup()
		}
	}
}

func (rl *IPRateLimiter) cleanup() {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	staleThreshold := 10 * time.Minute

	for ip, entry := range rl.limiters {
		if now.Sub(entry.lastAccess) > staleThreshold &&
			entry.limiter.TokensAt(now) >= float64(rl.burst) {
			delete(rl.limiters, ip)
		}
	}
}

func (rl *IPRateLimiter) Stop() {
	if rl.stopped.CompareAndSwap(false, true) {
		close(rl.stopCh)
	}
}

func (rl *IPRateLimiter) getLimiter(ip string) *rate.Limiter {
	return rl.getLimiterAt(ip, rl.r, rl.burst)
}

// getLimiterAt is getLimiter with an explicit budget, for per-user buckets whose
// size comes from the caller's plan rather than from this limiter.
//
// An existing bucket is rebuilt when its budget no longer matches, so an upgrade
// or downgrade takes effect on the next request instead of waiting for the
// cleanup sweep to evict the entry.
func (rl *IPRateLimiter) getLimiterAt(key string, r rate.Limit, burst int) *rate.Limiter {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	entry, ok := rl.limiters[key]
	if !ok || entry.limiter.Limit() != r || entry.limiter.Burst() != burst {
		entry = &rateLimiterEntry{
			limiter:    rate.NewLimiter(r, burst),
			lastAccess: time.Now(),
		}
		rl.limiters[key] = entry
		return entry.limiter
	}
	entry.lastAccess = time.Now()
	return entry.limiter
}

// redisUnavailableRetryAfter is the Retry-After we advertise when a fail-closed
// limiter rejects because Redis is unreachable. its just a comment
const redisUnavailableRetryAfter = 5

// distributedAllow applies the Redis-backed limiter, failing open on error.
// Use this for ordinary traffic where availability outranks strict enforcement.
func distributedAllow(scope, subject string, limit int, window time.Duration) (bool, int) {
	return distributedAllowMode(scope, subject, limit, window, false)
}

// distributedAllowStrict applies the Redis-backed limiter, failing closed when
// Redis is configured but unavailable or returns something unexpected.
//
// Credential endpoints use this. Failing open there meant a Redis outage
// simultaneously removed distributed rate limiting and (because the login
// lockout counter also lives in Redis) account lockout, leaving only a
// per-process limiter between an attacker and unlimited password guessing.
func distributedAllowStrict(scope, subject string, limit int, window time.Duration) (bool, int) {
	return distributedAllowMode(scope, subject, limit, window, true)
}

func distributedAllowMode(scope, subject string, limit int, window time.Duration, failClosed bool) (bool, int) {
	// No Redis configured at all (e.g. single-node dev): there is nothing to
	// fail closed against, so defer to the in-process limiter.
	if cache.Client == nil || limit <= 0 || window <= 0 {
		return true, 0
	}
	onError := func() (bool, int) {
		if failClosed {
			return false, redisUnavailableRetryAfter
		}
		return true, 0
	}
	key := fmt.Sprintf("trims:ratelimit:%s:%s", scope, subject)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	res, err := cache.Client.Eval(ctx, redisRateLimitScript, []string{key}, int(window/time.Millisecond)).Result()
	if err != nil {
		return onError()
	}
	vals, ok := res.([]any)
	if !ok || len(vals) < 2 {
		return onError()
	}
	current, okCurrent := vals[0].(int64)
	ttlMs, okTTL := vals[1].(int64)
	if !okCurrent || !okTTL {
		return onError()
	}
	if int(current) > limit {
		retryAfter := int(math.Ceil(float64(ttlMs) / 1000.0))
		if retryAfter < 1 {
			retryAfter = 1
		}
		return false, retryAfter
	}
	return true, 0
}

var (
	apiLimiter      *IPRateLimiter
	authLimiter     *IPRateLimiter
	shortenLimiter  *IPRateLimiter
	redirectLimiter *IPRateLimiter
	oauthLimiter    *IPRateLimiter
	botLimiter      *IPRateLimiter
)

func initRateLimiters() {
	// The IP budget stays at 30/s for unauthenticated callers, but authenticated
	// traffic is measured against the caller's plan (see planScaled). A flat
	// budget would give a signed-in user 1,800 requests a minute, more than any
	// paid developer-API tier, and make the API price ladder bypassable with a
	// session cookie.
	apiLimiter = newIPRateLimiter(30, 60)
	apiLimiter.planScaled = true
	// Credential endpoints get their own, far tighter budget. apiLimiter allows
	// 30 req/s (burst 60), which is a reasonable ceiling for a dashboard but
	// wildly permissive for login/registration/password-reset: it left password
	// spraying effectively unthrottled. 10/min with a burst of 10 matches the
	// shape already used for the OAuth routes.
	authLimiter = newIPRateLimiter(rate.Limit(10.0/60.0), 10)
	shortenLimiter = newIPRateLimiter(5, 10)
	redirectLimiter = newIPRateLimiter(50, 100)
	oauthLimiter = newIPRateLimiter(rate.Limit(10.0/60.0), 10)
	botLimiter = newIPRateLimiter(2, 5)
}

func stopRateLimiters() {
	if apiLimiter != nil {
		apiLimiter.Stop()
	}
	if authLimiter != nil {
		authLimiter.Stop()
	}
	if shortenLimiter != nil {
		shortenLimiter.Stop()
	}
	if redirectLimiter != nil {
		redirectLimiter.Stop()
	}
	if oauthLimiter != nil {
		oauthLimiter.Stop()
	}
	if botLimiter != nil {
		botLimiter.Stop()
	}
}

// sessionRateFloor is the per-minute budget used when the caller's plan cannot be
// resolved. Generous enough that a dashboard session never trips it, small enough
// that it is not a bypass: a plan-lookup failure must not become unmetered access,
// and must not lock a paying customer out of their own dashboard either.
const sessionRateFloor = 240

// sessionRatePerMinute is the plan's allowance for the app's own authenticated
// API. Served from the sharded plan cache, so this is not a query per request.
func sessionRatePerMinute(ctx context.Context, userID string) int {
	plan, err := saas.GetUserPlan(ctx, userID)
	if err != nil {
		return sessionRateFloor
	}
	if plan.SessionRatePerMinute > 0 {
		return plan.SessionRatePerMinute
	}
	// A plan predating this field would otherwise resolve to zero and lock the
	// user out of the dashboard entirely. Zero means "unset" here, not "denied":
	// the opposite of the developer-API limits, because this surface is the
	// product itself rather than a metered add-on.
	return sessionRateFloor
}

// rateLimitMiddleware applies the standard fail-open limiter.
func rateLimitMiddleware(limiter *IPRateLimiter) func(http.Handler) http.Handler {
	return rateLimitMiddlewareMode(limiter, false)
}

// strictRateLimitMiddleware applies a fail-closed limiter. Use it for
// credential endpoints (login, registration, password reset, 2FA, magic link).
func strictRateLimitMiddleware(limiter *IPRateLimiter) func(http.Handler) http.Handler {
	return rateLimitMiddlewareMode(limiter, true)
}

func rateLimitMiddlewareMode(limiter *IPRateLimiter, failClosed bool) func(http.Handler) http.Handler {
	distributed := distributedAllow
	if failClosed {
		distributed = distributedAllowStrict
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			scope := endpointRateScope(r)
			ipKey := "ip:" + requestRateLimitKey(r) + ":" + scope
			redisLimit := int(math.Ceil(float64(limiter.r)*60)) + limiter.burst
			if ok, retryAfter := distributed("ip:"+scope, requestRateLimitKey(r), redisLimit, time.Minute); !ok {
				observability.IncRateLimited("ip:" + scope)
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				errorResponse(w, "Rate limit exceeded", http.StatusTooManyRequests)
				return
			}
			if !limiter.getLimiter(ipKey).Allow() {
				observability.IncRateLimited("ip:" + scope)
				w.Header().Set("Retry-After", "10")
				errorResponse(w, "Rate limit exceeded", http.StatusTooManyRequests)
				return
			}
			if uid := auth.PeekUserID(r); uid != "" {
				userLimit := redisLimit
				userRate, userBurst := limiter.r, limiter.burst
				if limiter.planScaled {
					// Plan-scaled: the app's own API must stay comfortable for a person
					// driving a browser while being useless for bulk automation, so the
					// budget follows the subscription rather than a flat ceiling that
					// happened to be more generous than every paid API tier.
					//
					// Note the budget is per endpoint GROUP, not global: scope is the
					// first two path segments. That is deliberate and predates this: a
					// dashboard page load fans out across several groups, so a single
					// global bucket would throttle ordinary browsing. It also means the
					// figure below is not a total cap. It binds the case that matters,
					// which is one client hammering one endpoint.
					perMinute := sessionRatePerMinute(r.Context(), uid)
					userLimit = perMinute
					userRate = rate.Limit(float64(perMinute) / 60.0)
					userBurst = perMinute
				}
				if ok, retryAfter := distributed("user:"+scope, uid, userLimit, time.Minute); !ok {
					observability.IncRateLimited("user:" + scope)
					w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
					errorResponse(w, "Rate limit exceeded", http.StatusTooManyRequests)
					return
				}
				userKey := "user:" + uid + ":" + scope
				if !limiter.getLimiterAt(userKey, userRate, userBurst).Allow() {
					observability.IncRateLimited("user:" + scope)
					w.Header().Set("Retry-After", "10")
					errorResponse(w, "Rate limit exceeded", http.StatusTooManyRequests)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
