package cache

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

var rdb *redis.Client
var redisFailureCount atomic.Uint64
var redisCircuitOpenUntil atomic.Int64

const (
	redirectKeyPrefix       = "redirect:"
	legacyRedirectKeyPrefix = "trims:redirect:"
	negativeKeyPrefix       = "trims:neg:"
	redirectTTL             = 7 * 24 * time.Hour
	negativeTTL             = 5 * time.Minute
	defaultOpTimeout        = 2 * time.Second
)

// Client exposes the Redis client for direct use by other packages (e.g. analytics).
var Client *redis.Client

// Degraded-mode in-memory fallback
//
// When the Redis circuit breaker is open, redirect lookups fall back to a
// small in-process LRU cache. This keeps the redirect hot path functional
// during Redis outages without hitting the database on every request.
//
// Capacity: 2,000 entries (covers the most-accessed links during an outage).
// TTL: 60 seconds (short enough to self-heal when Redis recovers).
// This is conservative: it's a degraded fallback, not a
// replacement for Redis.

const (
	fallbackCacheMaxEntries = 2000
	fallbackCacheTTL        = 60 * time.Second
)

type fallbackEntry struct {
	value     string
	expiresAt time.Time
}

type inMemFallback struct {
	mu      sync.Mutex
	items   map[string]fallbackEntry
	order   []string // insertion order for eviction (FIFO approximation)
	maxSize int
}

func newInMemFallback(maxSize int) *inMemFallback {
	return &inMemFallback{
		items:   make(map[string]fallbackEntry, maxSize),
		order:   make([]string, 0, maxSize),
		maxSize: maxSize,
	}
}

func (f *inMemFallback) get(key string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.items[key]
	if !ok || time.Now().After(e.expiresAt) {
		if ok {
			delete(f.items, key)
		}
		return "", false
	}
	return e.value, true
}

func (f *inMemFallback) set(key, value string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	if _, exists := f.items[key]; !exists {
		// Evict oldest entry if at capacity.
		for len(f.items) >= f.maxSize && len(f.order) > 0 {
			oldest := f.order[0]
			f.order = f.order[1:]
			delete(f.items, oldest)
		}
		f.order = append(f.order, key)
	}
	f.items[key] = fallbackEntry{value: value, expiresAt: now.Add(fallbackCacheTTL)}
}

var redirectFallback = newInMemFallback(fallbackCacheMaxEntries)

// redactURLError keeps the reason REDIS_URL failed to parse but never the URL.
// url.Error quotes the whole input, password included ("parse \"redis://:pw@...\"
// ..."), and this line goes to the journal. An escape error would also echo
// three bytes of the password, so it gets a fixed message.
func redactURLError(err error) string {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err.Error()
	}
	var ee url.EscapeError
	if errors.As(ue.Err, &ee) {
		return "invalid %-escape in REDIS_URL (percent-encode special characters in the password)"
	}
	return "invalid REDIS_URL: " + ue.Err.Error()
}

func envInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, defaultOpTimeout)
}

func redisCircuitOpen(now time.Time) bool {
	until := redisCircuitOpenUntil.Load()
	return until > now.UnixNano()
}

func recordRedisFailure() {
	failures := redisFailureCount.Add(1)
	threshold := uint64(envInt("REDIS_CIRCUIT_FAIL_THRESHOLD", 8))
	if failures < threshold {
		return
	}
	openMs := envInt("REDIS_CIRCUIT_OPEN_MS", 15000)
	until := time.Now().Add(time.Duration(openMs) * time.Millisecond).UnixNano()
	redisCircuitOpenUntil.Store(until)
	zap.L().Warn("redis circuit breaker opened; falling back to in-memory cache",
		zap.Uint64("failures", failures))
}

func recordRedisSuccess() {
	prev := redisFailureCount.Swap(0)
	redisCircuitOpenUntil.Store(0)
	if prev > 0 {
		zap.L().Info("redis circuit breaker closed; Redis recovered")
	}
}

// Connect parses REDIS_URL and creates a Redis client.
func Connect(ctx context.Context) {
	redisURL := os.Getenv("REDIS_URL")
	if redisURL == "" {
		zap.L().Warn("REDIS_URL not set; running without Redis cache")
		return
	}

	opt, err := redis.ParseURL(redisURL)
	if err != nil {
		zap.L().Warn("failed to parse REDIS_URL", zap.String("error", redactURLError(err)))
		return
	}
	opt.PoolSize = envInt("REDIS_POOL_SIZE", 50)
	opt.MinIdleConns = envInt("REDIS_MIN_IDLE_CONNS", 5)
	opt.MaxRetries = envInt("REDIS_MAX_RETRIES", 2)
	opt.DialTimeout = time.Duration(envInt("REDIS_DIAL_TIMEOUT_MS", 5000)) * time.Millisecond
	opt.ReadTimeout = time.Duration(envInt("REDIS_READ_TIMEOUT_MS", 2000)) * time.Millisecond
	opt.WriteTimeout = time.Duration(envInt("REDIS_WRITE_TIMEOUT_MS", 2000)) * time.Millisecond
	opt.PoolTimeout = time.Duration(envInt("REDIS_POOL_TIMEOUT_MS", 4000)) * time.Millisecond

	rdb = redis.NewClient(opt)

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	if err := rdb.Ping(pingCtx).Err(); err != nil {
		zap.L().Warn("Redis ping failed; running without cache", zap.Error(err))
		recordRedisFailure()
		rdb.Close()
		rdb = nil
		Client = nil
		return
	}

	Client = rdb
	recordRedisSuccess()
	zap.L().Info("Redis connected successfully")
}

// GetRedirect looks up a cached redirect URL by short code.
// When the Redis circuit is open, falls back to the in-memory degraded cache
// so the redirect hot path stays functional during Redis outages.
func GetRedirect(ctx context.Context, shortCode string) (string, error) {
	now := time.Now()
	key := redirectKeyPrefix + shortCode
	legacyKey := legacyRedirectKeyPrefix + shortCode

	// Circuit open: skip Redis entirely, use in-memory fallback.
	if rdb == nil || redisCircuitOpen(now) {
		if v, ok := redirectFallback.get(key); ok {
			return v, nil
		}
		if v, ok := redirectFallback.get(legacyKey); ok {
			return v, nil
		}
		return "", redis.Nil
	}

	opCtx, cancel := withTimeout(ctx)
	defer cancel()
	v, err := rdb.Get(opCtx, key).Result()
	if errors.Is(err, redis.Nil) {
		v, err = rdb.Get(opCtx, legacyKey).Result()
		if err == nil && v != "" {
			redirectFallback.set(key, v)
			_ = rdb.Set(opCtx, key, v, redirectTTL).Err()
		}
	}
	if err != nil && !errors.Is(err, redis.Nil) {
		recordRedisFailure()
		// On failure, try the in-memory fallback before returning miss.
		if fv, ok := redirectFallback.get(key); ok {
			return fv, nil
		}
		if fv, ok := redirectFallback.get(legacyKey); ok {
			return fv, nil
		}
	} else {
		recordRedisSuccess()
		// Warm the fallback cache on every successful Redis read so it stays
		// populated for when the circuit opens.
		if err == nil && v != "" {
			redirectFallback.set(key, v)
		}
	}
	return v, err
}

// SetRedirect caches a redirect URL with a 7-day TTL.
// Also warms the in-memory fallback cache.
func SetRedirect(ctx context.Context, shortCode, originalURL string) error {
	// Always warm the fallback cache, even when Redis is unavailable.
	redirectFallback.set(redirectKeyPrefix+shortCode, originalURL)

	if rdb == nil || redisCircuitOpen(time.Now()) {
		return nil
	}
	opCtx, cancel := withTimeout(ctx)
	defer cancel()
	_, err := rdb.Pipelined(opCtx, func(p redis.Pipeliner) error {
		p.Set(opCtx, redirectKeyPrefix+shortCode, originalURL, redirectTTL)
		p.Del(opCtx, legacyRedirectKeyPrefix+shortCode)
		return nil
	})
	if err != nil {
		recordRedisFailure()
	} else {
		recordRedisSuccess()
	}
	return err
}

// SetRedirectWithTTL caches a redirect URL with a custom TTL.
// Useful for expiring links where the TTL matches remaining link lifetime.
func SetRedirectWithTTL(ctx context.Context, shortCode, originalURL string, ttl time.Duration) error {
	redirectFallback.set(redirectKeyPrefix+shortCode, originalURL)

	if rdb == nil || redisCircuitOpen(time.Now()) {
		return nil
	}
	opCtx, cancel := withTimeout(ctx)
	defer cancel()
	err := rdb.Set(opCtx, redirectKeyPrefix+shortCode, originalURL, ttl).Err()
	if err != nil {
		recordRedisFailure()
	} else {
		recordRedisSuccess()
	}
	return err
}

// DeleteRedirect removes a cached redirect (call on link delete or update).
func DeleteRedirect(ctx context.Context, shortCode string) error {
	// Remove from fallback cache immediately.
	redirectFallback.mu.Lock()
	delete(redirectFallback.items, redirectKeyPrefix+shortCode)
	delete(redirectFallback.items, legacyRedirectKeyPrefix+shortCode)
	redirectFallback.mu.Unlock()

	if rdb == nil || redisCircuitOpen(time.Now()) {
		return nil
	}
	opCtx, cancel := withTimeout(ctx)
	defer cancel()
	err := rdb.Del(opCtx, redirectKeyPrefix+shortCode, legacyRedirectKeyPrefix+shortCode).Err()
	if err != nil {
		recordRedisFailure()
	} else {
		recordRedisSuccess()
	}
	return err
}

// SetNegative marks a short code as known-missing so repeated 404s skip the DB.
func SetNegative(ctx context.Context, shortCode string) error {
	if rdb == nil || redisCircuitOpen(time.Now()) {
		return nil
	}
	opCtx, cancel := withTimeout(ctx)
	defer cancel()
	err := rdb.SetNX(opCtx, negativeKeyPrefix+shortCode, "1", negativeTTL).Err()
	if err != nil {
		recordRedisFailure()
	} else {
		recordRedisSuccess()
	}
	return err
}

// IsNegativeCached returns true if the short code is in the negative cache.
// When the circuit is open, returns false (fail-open: allow DB lookup rather
// than incorrectly blocking valid redirects).
func IsNegativeCached(ctx context.Context, shortCode string) bool {
	if rdb == nil || redisCircuitOpen(time.Now()) {
		return false // fail-open during outage
	}
	opCtx, cancel := withTimeout(ctx)
	defer cancel()
	val, err := rdb.Exists(opCtx, negativeKeyPrefix+shortCode).Result()
	if err != nil {
		recordRedisFailure()
		return false
	}
	recordRedisSuccess()
	return val > 0
}

// SetRedirectAndClearNegative atomically sets the redirect cache and removes
// any negative-cache entry for the same code in a single pipeline round-trip.
func SetRedirectAndClearNegative(ctx context.Context, shortCode, originalURL string) error {
	// Always warm the fallback cache.
	redirectFallback.set(redirectKeyPrefix+shortCode, originalURL)
	redirectFallback.mu.Lock()
	delete(redirectFallback.items, legacyRedirectKeyPrefix+shortCode)
	redirectFallback.mu.Unlock()

	if rdb == nil || redisCircuitOpen(time.Now()) {
		return nil
	}
	opCtx, cancel := withTimeout(ctx)
	defer cancel()
	_, err := rdb.Pipelined(opCtx, func(p redis.Pipeliner) error {
		p.Set(opCtx, redirectKeyPrefix+shortCode, originalURL, redirectTTL)
		p.Del(opCtx, negativeKeyPrefix+shortCode)
		p.Del(opCtx, legacyRedirectKeyPrefix+shortCode)
		return nil
	})
	if err != nil {
		recordRedisFailure()
		return err
	}
	recordRedisSuccess()
	return nil
}

// DeleteRedirectAndNegative removes both the redirect cache and the negative
// cache entry for a short code in a single pipeline round-trip.
func DeleteRedirectAndNegative(ctx context.Context, shortCode string) error {
	// Remove from fallback cache immediately.
	redirectFallback.mu.Lock()
	delete(redirectFallback.items, redirectKeyPrefix+shortCode)
	delete(redirectFallback.items, legacyRedirectKeyPrefix+shortCode)
	redirectFallback.mu.Unlock()

	if rdb == nil || redisCircuitOpen(time.Now()) {
		return nil
	}
	opCtx, cancel := withTimeout(ctx)
	defer cancel()
	_, err := rdb.Pipelined(opCtx, func(p redis.Pipeliner) error {
		p.Del(opCtx, redirectKeyPrefix+shortCode)
		p.Del(opCtx, legacyRedirectKeyPrefix+shortCode)
		p.Del(opCtx, negativeKeyPrefix+shortCode)
		return nil
	})
	if err != nil {
		recordRedisFailure()
		return err
	}
	recordRedisSuccess()
	return nil
}

// IsAvailable returns true when Redis is connected and the circuit is closed.
func IsAvailable() bool {
	return rdb != nil && !redisCircuitOpen(time.Now())
}

// Generic key/value helpers (used by integrations)
//
// These are small wrappers over redis with a hard timeout and
// fail-open semantics. They are *not* a substitute for the redirect-specific
// circuit-breaker helpers above; integrations need persistence-or-nothing
// semantics for short-lived state (Shopify pixel checkout tokens, Bitly OAuth
// state, ...) and a missing Redis is acceptable.

// SetEx stores a string value at the given key with a TTL. Returns nil on
// success or when Redis is unavailable.
func SetEx(ctx context.Context, key, value string, ttl time.Duration) error {
	if rdb == nil {
		return nil
	}
	c, cancel := withTimeout(ctx)
	defer cancel()
	return rdb.Set(c, key, value, ttl).Err()
}

// GetString reads a string value previously stored with SetEx. Returns the
// zero value plus nil error if the key is missing or Redis is unavailable.
func GetString(ctx context.Context, key string) (string, error) {
	if rdb == nil {
		return "", nil
	}
	c, cancel := withTimeout(ctx)
	defer cancel()
	v, err := rdb.Get(c, key).Result()
	if err == redis.Nil {
		return "", nil
	}
	return v, err
}

// DeleteKey removes a single key. Errors are swallowed; callers shouldn't
// block on cache cleanup.
func DeleteKey(ctx context.Context, key string) error {
	if rdb == nil {
		return nil
	}
	c, cancel := withTimeout(ctx)
	defer cancel()
	return rdb.Del(c, key).Err()
}

// AcquireRateLimit atomically reserves a rate-limit slot for key, returning
// true if the caller is allowed to proceed (slot was free) or false if the
// slot is already held (rate limited). The reservation auto-expires after ttl.
//
// Fails open: when Redis is unavailable the caller is allowed through, so a
// cache outage never blocks a legitimate action.
func AcquireRateLimit(ctx context.Context, key string, ttl time.Duration) bool {
	if rdb == nil {
		return true
	}
	c, cancel := withTimeout(ctx)
	defer cancel()
	ok, err := rdb.SetNX(c, "ratelimit:"+key, "1", ttl).Result()
	if err != nil {
		// On Redis error, fail open rather than blocking the user.
		return true
	}
	return ok
}

// AllowN implements a fixed-window "at most limit events per window" counter for
// key. It returns true while the caller is under the limit, false once exceeded.
// The window is anchored on the first event (TTL set on creation). Fails open
// when Redis is unavailable so an outage never blocks legitimate traffic.
func AllowN(ctx context.Context, key string, limit int, window time.Duration) bool {
	if rdb == nil || limit <= 0 {
		return true
	}
	c, cancel := withTimeout(ctx)
	defer cancel()
	k := "ratelimit:n:" + key
	n, err := rdb.Incr(c, k).Result()
	if err != nil {
		return true // fail open
	}
	if n == 1 {
		// First hit in this window: set the expiry.
		_ = rdb.Expire(c, k, window).Err()
	}
	return n <= int64(limit)
}

// Close shuts down the Redis client.
func Close() {
	if rdb != nil {
		rdb.Close()
		rdb = nil
	}
	Client = nil
}
