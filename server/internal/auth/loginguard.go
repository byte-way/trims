package auth

// loginguard.go implements failed-login accounting for HandleLogin.
//
// The counter's primary home is Redis so that it is shared across every app
// instance. A per-process fallback keeps lockout working during a Redis outage.
// It only protects the node serving the request, so it is weaker than the Redis
// counter, but a Redis outage then means partial lockout rather than none.
//
// Two independent subjects are tracked:
//   - email: stops repeated guessing against one account.
//   - client IP: stops password spraying, i.e. one guess each against many
//     accounts, which never trips a per-email counter. The IP threshold is
//     much higher so shared NATs and offices aren't locked out by
//     ordinary typos.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"github.com/byte-way/trims/server/internal/cache"
)

const (
	// loginFailureWindow is how long a failure streak is remembered.
	loginFailureWindow = 15 * time.Minute
	// loginEmailFailureLimit locks a single account after this many failures.
	loginEmailFailureLimit = 10
	// loginIPFailureLimit throttles one source IP failing against many accounts.
	loginIPFailureLimit = 50
)

type loginFailureEntry struct {
	count     int
	expiresAt time.Time
}

var (
	loginFailureMu    sync.Mutex
	loginFailureLocal = map[string]*loginFailureEntry{}
	lastFailureSweep  time.Time
)

// sweepLocalFailuresLocked drops expired entries. Caller must hold the mutex.
// Called opportunistically on write so the map can't grow without bound.
func sweepLocalFailuresLocked(now time.Time) {
	if now.Sub(lastFailureSweep) < loginFailureWindow {
		return
	}
	lastFailureSweep = now
	for k, e := range loginFailureLocal {
		if now.After(e.expiresAt) {
			delete(loginFailureLocal, k)
		}
	}
}

func localFailureCount(key string) int {
	now := time.Now()
	loginFailureMu.Lock()
	defer loginFailureMu.Unlock()
	e, ok := loginFailureLocal[key]
	if !ok {
		return 0
	}
	if now.After(e.expiresAt) {
		// Drop expired entries on read too, so the map can't retain a full
		// window's worth of stale keys between the periodic sweeps.
		delete(loginFailureLocal, key)
		return 0
	}
	return e.count
}

// localRecordFailure counts one failure for key and returns the new count,
// read under the same lock so concurrent callers each see their own number.
func localRecordFailure(key string, window time.Duration) int {
	now := time.Now()
	loginFailureMu.Lock()
	defer loginFailureMu.Unlock()
	sweepLocalFailuresLocked(now)
	e, ok := loginFailureLocal[key]
	if !ok || now.After(e.expiresAt) {
		loginFailureLocal[key] = &loginFailureEntry{count: 1, expiresAt: now.Add(window)}
		return 1
	}
	e.count++
	return e.count
}

func localClearFailures(key string) {
	loginFailureMu.Lock()
	defer loginFailureMu.Unlock()
	delete(loginFailureLocal, key)
}

// loginFailureSubject identifies a thing we count failures against.
type loginFailureSubject struct {
	key   string
	limit int
	// window is how long a failure streak is remembered; zero means
	// loginFailureWindow.
	window time.Duration
}

func (s loginFailureSubject) ttl() time.Duration {
	if s.window > 0 {
		return s.window
	}
	return loginFailureWindow
}

// hashSubject derives a stable, non-reversible token for a failure subject.
// HMAC-SHA256 keyed on the app's signing secret so:
//   - it is identical across every replica and process restart (a per-process
//     random salt would break the shared Redis counter and the operator reset
//     tool), and
//   - low-entropy PII like an email address can't be recovered from a Redis key
//     dump / MONITOR / slow-log (a plain sha256 would be dictionary-reversible).
func hashSubject(v string) string {
	mac := hmac.New(sha256.New, JWTSecret())
	mac.Write([]byte("login-failure-subject|" + v))
	return hex.EncodeToString(mac.Sum(nil))
}

// A zero loginFailureSubject (empty key) is inert: the loops below skip it.
// This is what keeps an empty identifier from collapsing into a shared bucket.
func emailFailureSubject(email string) loginFailureSubject {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return loginFailureSubject{}
	}
	return loginFailureSubject{key: "trims:login_failures:email:" + hashSubject(email), limit: loginEmailFailureLimit}
}

func ipFailureSubject(ip string) loginFailureSubject {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		// Don't count IP-less requests against a single global "…:ip:" bucket,
		// that would let unrelated clients lock each other out.
		return loginFailureSubject{}
	}
	return loginFailureSubject{key: "trims:login_failures:ip:" + ip, limit: loginIPFailureLimit}
}

// loginLockedOut reports whether any subject has exceeded its threshold.
// The Redis counter and the local counter are both consulted and the higher
// value wins, so a Redis outage degrades to local-only rather than to nothing.
func loginLockedOut(ctx context.Context, subjects ...loginFailureSubject) bool {
	for _, s := range subjects {
		if s.key == "" {
			continue
		}
		count := localFailureCount(s.key)
		if cache.Client != nil {
			if remote, err := cache.Client.Get(ctx, s.key).Int64(); err == nil && int(remote) > count {
				count = int(remote)
			}
		}
		if count >= s.limit {
			return true
		}
	}
	return false
}

// recordLoginFailure increments every subject in both stores.
func recordLoginFailure(ctx context.Context, subjects ...loginFailureSubject) {
	for _, s := range subjects {
		if s.key == "" {
			continue
		}
		localRecordFailure(s.key, s.ttl())
		if cache.Client == nil {
			continue
		}
		if _, err := cache.Client.Incr(ctx, s.key).Result(); err != nil {
			continue
		}
		// Guarantee a TTL exists. ExpireNX sets the TTL whenever the key lacks one,
		// so a single failed Expire cannot leave a key with no expiry (a permanent
		// lockout), while the window stays anchored on the first failure in the
		// normal case.
		cache.Client.ExpireNX(ctx, s.key, s.ttl())
	}
}

// clearLoginFailures resets every subject after a successful authentication.
func clearLoginFailures(ctx context.Context, subjects ...loginFailureSubject) {
	for _, s := range subjects {
		if s.key == "" {
			continue
		}
		localClearFailures(s.key)
		if cache.Client != nil {
			cache.Client.Del(ctx, s.key)
		}
	}
}

// ResetLoginFailuresForEmail clears an account's failed-login lockout.
//
// Exported for the operator console's "reset login attempts" support tool, so
// the tool keeps working whatever the key scheme is (per-subject keys plus an
// in-process fallback).
//
// Returns true when a lockout was cleared in either store.
func ResetLoginFailuresForEmail(ctx context.Context, email string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return false
	}
	subject := emailFailureSubject(email)

	cleared := localFailureCount(subject.key) > 0
	localClearFailures(subject.key)

	if cache.Client != nil {
		if n, err := cache.Client.Del(ctx, subject.key).Result(); err == nil && n > 0 {
			cleared = true
		}
	}
	return cleared
}

// ResetLoginFailuresForIP clears a source IP's failed-login counter. Offered
// alongside the email reset because password spraying trips the IP subject, and
// an operator unblocking a customer behind a shared NAT needs both.
func ResetLoginFailuresForIP(ctx context.Context, ip string) bool {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return false
	}
	subject := ipFailureSubject(ip)

	cleared := localFailureCount(subject.key) > 0
	localClearFailures(subject.key)

	if cache.Client != nil {
		if n, err := cache.Client.Del(ctx, subject.key).Result(); err == nil && n > 0 {
			cleared = true
		}
	}
	return cleared
}
