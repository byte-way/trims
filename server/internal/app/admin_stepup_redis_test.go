package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/byte-way/trims/server/internal/cache"
)

// Step-up is the only control between a hijacked operator session and
// impersonate / ban / plan-override / kill switches. Its two Redis-backed
// helpers must therefore fail closed (refuse) when Redis cannot answer.
//
// These tests drive the real functions with a client pointed at a closed port
// rather than pausing the shared production Redis. That is deliberate: the
// credential rate limiter fails closed by design, so a live pause would block
// real sign-ins for the duration. A dead-endpoint client exercises the same
// branch deterministically and repeatably.

// deadRedis returns a client whose every command fails fast: port 1 is reserved
// and refuses connections immediately, so there is no multi-second stall.
func deadRedis(t *testing.T) *redis.Client {
	t.Helper()
	return redis.NewClient(&redis.Options{
		Addr:         "127.0.0.1:1",
		DialTimeout:  200 * time.Millisecond,
		ReadTimeout:  200 * time.Millisecond,
		WriteTimeout: 200 * time.Millisecond,
		MaxRetries:   -1, // no retries: this must fail, not persevere
	})
}

func withCacheClient(t *testing.T, c *redis.Client) {
	t.Helper()
	prev := cache.Client
	cache.Client = c
	t.Cleanup(func() { cache.Client = prev })
}

// A Redis outage must not read as "this operator has attempts remaining".
// Returning false here would hand an attacker an unlimited TOTP guessing budget
// exactly when the counter that bounds it is unavailable.
func TestStepUpLockedOutFailsClosedOnRedisError(t *testing.T) {
	withCacheClient(t, deadRedis(t))

	locked, err := stepUpLockedOut(context.Background(), "11111111-1111-1111-1111-111111111111")
	if err == nil {
		t.Fatal("expected an error when Redis is unreachable")
	}
	if !locked {
		t.Fatal("stepUpLockedOut returned false on a Redis error; it must fail CLOSED")
	}
}

// Same requirement when Redis was never configured at all.
func TestStepUpLockedOutFailsClosedWithNilClient(t *testing.T) {
	withCacheClient(t, nil)

	locked, err := stepUpLockedOut(context.Background(), "11111111-1111-1111-1111-111111111111")
	if err == nil {
		t.Fatal("expected an error with no Redis client")
	}
	if !locked {
		t.Fatal("stepUpLockedOut returned false with a nil client; it must fail CLOSED")
	}
}

// requireStepUp gates every mutating admin action. With no Redis it must refuse
// and say so, rather than letting the action through.
func TestRequireStepUpRefusesWithNilClient(t *testing.T) {
	withCacheClient(t, nil)

	rr := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/admin/links/takedown", nil)

	if requireStepUp(rr, r, "11111111-1111-1111-1111-111111111111") {
		t.Fatal("requireStepUp allowed the action with no Redis client")
	}
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rr.Code, http.StatusServiceUnavailable)
	}
}

// With Redis present but unreachable, requireStepUp must also refuse. It answers
// step_up_required, which is the correct outcome for the caller: the window
// cannot be confirmed, so the action does not proceed.
func TestRequireStepUpRefusesOnRedisError(t *testing.T) {
	withCacheClient(t, deadRedis(t))

	rr := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/admin/links/takedown", nil)

	if requireStepUp(rr, r, "11111111-1111-1111-1111-111111111111") {
		t.Fatal("requireStepUp allowed the action while Redis was unreachable")
	}
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", rr.Code, http.StatusForbidden)
	}
	var body struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("response was not JSON: %v (%s)", err, rr.Body.String())
	}
	// The machine-readable code is what the frontend interceptor keys on to raise
	// the 2FA prompt; without it the operator would see a bare error.
	if body.Code != "step_up_required" {
		t.Fatalf("code = %q, want %q", body.Code, "step_up_required")
	}
}

// recordStepUpFailure must not panic or block when Redis is unreachable: it runs
// inside the request path of a failed verification.
func TestRecordStepUpFailureSurvivesRedisOutage(t *testing.T) {
	withCacheClient(t, deadRedis(t))

	done := make(chan struct{})
	go func() {
		defer close(done)
		recordStepUpFailure(context.Background(), "11111111-1111-1111-1111-111111111111")
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("recordStepUpFailure blocked on an unreachable Redis")
	}
}

// The lockout constants and key namespacing are already pinned by
// TestStepUpLockoutConstantsAreSane and TestStepUpKeysAreDistinct in
// admin_fixes_test.go; not duplicated here.
//
// One relationship those do not cover: the per-operator lockout window must
// outlast the granted step-up window, or an attacker could wait out the lockout
// inside a single still-valid session window.
func TestLockoutOutlastsGrantedWindow(t *testing.T) {
	if stepUpLockoutWindow <= stepUpTTL {
		t.Fatalf("lockout window (%v) must be longer than the step-up TTL (%v)",
			stepUpLockoutWindow, stepUpTTL)
	}
}
