package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/byte-way/trims/server/internal/cache"
)

// Per-email rate limiting for outbound auth emails.
//
// The per-IP limiter (strictRateLimitMiddleware) stops one address hammering the
// endpoint. It does nothing about the other abuse shape: an attacker rotating IPs
// to mail-bomb one victim with password-reset or sign-in links. That needs a
// counter keyed on the target email, which is what this is. It is shared by every
// handler that sends these emails, and:
//
//  1. It does not fail open. Without Redis it uses an in-process counter, and a
//     Redis error is not ignored, so the cap is as reliable as the per-IP
//     limiter, which fails closed for these same endpoints.
//
//  2. The expiry is set whenever it is missing, not only on the first hit, so a
//     dropped Expire cannot lock an address out forever.
//
//  3. Exceeding the limit returns a real rate-limit response. A cheerful "if
//     that email exists, a link was sent" that sends nothing would leave a user
//     who clicked "resend" a few times waiting for an email that never arrives.
//
// On the enumeration question: returning a real rate-limit response leaks
// nothing. The counter is incremented on the submitted address before any lookup,
// so it behaves identically for addresses that exist and ones that do not.

// EmailRateLimit describes an allowance for one kind of outbound auth email.
type EmailRateLimit struct {
	Action string // namespace, e.g. "pw_reset"
	Max    int64
	Window time.Duration
}

// The three endpoints that send an email to an address supplied by an anonymous
// caller. Exported so internal/app's 2FA-recovery handler shares the same
// limiter.
var (
	LimitPasswordReset = EmailRateLimit{Action: "pw_reset", Max: 3, Window: 15 * time.Minute}
	LimitMagicLink     = EmailRateLimit{Action: "magic_link", Max: 3, Window: 15 * time.Minute}
	Limit2FARecovery   = EmailRateLimit{Action: "2fa_recover", Max: 3, Window: 15 * time.Minute}
)

// allowEmailAction reports whether another email of this kind may be sent to this
// address, and how long to wait if not.
//
// Redis is preferred so the count is shared across instances. When Redis is
// unavailable it falls back to an in-process counter rather than allowing
// everything: this deployment runs a single instance, so a local counter is very
// nearly as good, and "degrades to no protection" is not an acceptable failure
// mode for an endpoint that sends mail to arbitrary addresses.
func AllowEmailAction(ctx context.Context, lim EmailRateLimit, email string) (bool, time.Duration) {
	key := emailRateKey(lim.Action, email)

	if cache.Client != nil {
		rCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()

		cnt, err := cache.Client.Incr(rCtx, key).Result()
		if err == nil {
			// Set the TTL whenever it is missing, not just on the first hit, so a
			// dropped Expire cannot leave a permanent key that blocks the address for
			// good.
			ttl, tErr := cache.Client.TTL(rCtx, key).Result()
			if tErr != nil || ttl < 0 {
				cache.Client.Expire(rCtx, key, lim.Window)
				ttl = lim.Window
			}
			if cnt > lim.Max {
				return false, ttl
			}
			return true, 0
		}
		// Redis errored: fall through to the local counter rather than allowing.
	}

	return localEmailLimiter.allow(key, lim.Max, lim.Window)
}

func emailRateKey(action, email string) string {
	// Hashed so a Redis dump does not become a list of user email addresses.
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email))))
	return fmt.Sprintf("trims:emailrl:%s:%s", action, hex.EncodeToString(sum[:16]))
}

// In-process fallback

type emailRateBucket struct {
	count     int64
	expiresAt time.Time
}

type inProcEmailLimiter struct {
	mu      sync.Mutex
	buckets map[string]*emailRateBucket
	// Hard cap so a flood of distinct addresses cannot grow this without bound.
	// Well above any legitimate volume for these endpoints.
	maxKeys int
}

var localEmailLimiter = &inProcEmailLimiter{
	buckets: make(map[string]*emailRateBucket, 256),
	maxKeys: 20000,
}

func (l *inProcEmailLimiter) allow(key string, max int64, window time.Duration) (bool, time.Duration) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.buckets) > l.maxKeys {
		for k, b := range l.buckets {
			if now.After(b.expiresAt) {
				delete(l.buckets, k)
			}
		}
		// Still over cap: refuse rather than grow. At this point we are being
		// flooded, and refusing to send more mail is the correct answer.
		if len(l.buckets) > l.maxKeys {
			return false, window
		}
	}

	b, ok := l.buckets[key]
	if !ok || now.After(b.expiresAt) {
		l.buckets[key] = &emailRateBucket{count: 1, expiresAt: now.Add(window)}
		return true, 0
	}
	b.count++
	if b.count > max {
		return false, time.Until(b.expiresAt)
	}
	return true, 0
}

// writeEmailRateLimited emits the response for a throttled email request.
//
// A real 429 with Retry-After, rather than a fake success. The message names no
// account and confirms nothing about existence, so it stays enumeration-safe while
// telling a legitimate user the one thing they need to know: wait, then retry.
func WriteEmailRateLimited(w http.ResponseWriter, retryAfter time.Duration) {
	if retryAfter <= 0 {
		retryAfter = time.Minute
	}
	secs := int(retryAfter.Seconds())
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusTooManyRequests)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":             "Too many requests for this email address. Please wait before trying again.",
		"code":              "email_rate_limited",
		"retryAfterSeconds": secs,
	})
}
