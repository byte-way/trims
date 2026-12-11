package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/byte-way/trims/server/internal/auth/authtest"
)

func withMiniredis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	mr := miniredis.RunT(t)
	withCacheClient(t, redis.NewClient(&redis.Options{Addr: mr.Addr()}))
	return mr
}

// The step-up cap holds under parallel requests.
func TestStepUpAttemptBudgetHoldsUnderParallelRequests(t *testing.T) {
	withMiniredis(t)
	var allowed int64
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, err := reserveStepUpAttempt(context.Background(), "op-parallel"); err == nil && ok {
				atomic.AddInt64(&allowed, 1)
			}
		}()
	}
	wg.Wait()
	if allowed != stepUpMaxAttempts {
		t.Fatalf("%d of 40 parallel step-up attempts were allowed, want exactly %d", allowed, stepUpMaxAttempts)
	}
	clearStepUpFailures(context.Background(), "op-parallel")
	if ok, _ := reserveStepUpAttempt(context.Background(), "op-parallel"); !ok {
		t.Fatal("a successful step-up must reset the attempt budget")
	}
}

func TestReserveStepUpAttemptFailsClosedWithoutRedis(t *testing.T) {
	withCacheClient(t, nil)
	if ok, err := reserveStepUpAttempt(context.Background(), "op"); ok || err == nil {
		t.Fatalf("reserve without Redis = %v, %v; want refused with an error", ok, err)
	}
}

// A failure counter left without a TTL (a dropped Expire) must not lock the
// operator out of step-up for good: the next failure repairs it.
func TestStepUpFailureCounterAlwaysExpires(t *testing.T) {
	mr := withMiniredis(t)
	key := stepUpFailKey("op-ttl")
	if err := mr.Set(key, "3"); err != nil {
		t.Fatal(err)
	}
	if mr.TTL(key) != 0 {
		t.Fatal("setup: key should start without a TTL")
	}
	recordStepUpFailure(context.Background(), "op-ttl")
	if ttl := mr.TTL(key); ttl <= 0 || ttl > stepUpLockoutWindow {
		t.Fatalf("TTL after a failure = %v, want within %v", ttl, stepUpLockoutWindow)
	}
}

func operator(t *testing.T, email, role string) string {
	t.Helper()
	uid := authtest.User(t, email, true)
	authtest.Exec(t, `UPDATE users SET platform_role = $2, totp_enabled = true WHERE id = $1`, uid, role)
	return uid
}

func resetLoginAttempts(t *testing.T, actorID, body string) (int, string) {
	t.Helper()
	r := signedIn(httptest.NewRequest(http.MethodPost, "/api/admin/reset-login-attempts", strings.NewReader(body)), actorID)
	rec := httptest.NewRecorder()
	adminResetLoginAttemptsHandler(rec, r)
	return rec.Code, rec.Body.String()
}

// Clearing a lockout needs a fresh step-up, and support cannot unlock an
// operator account or a whole IP.
func TestResetLoginAttemptsNeedsStepUpAndRank(t *testing.T) {
	authtest.PG(t)
	quietLogger(t)
	t.Setenv("JWT_SECRET", strings.Repeat("t3st-secret-", 6))
	mr := withMiniredis(t)
	support := operator(t, "support@example.test", "support")
	super := operator(t, "super@example.test", "superadmin")
	operator(t, "other-op@example.test", "support")
	authtest.User(t, "customer@example.test", true)

	code, body := resetLoginAttempts(t, support, `{"email":"customer@example.test"}`)
	if code != http.StatusForbidden || !strings.Contains(body, "step_up_required") {
		t.Fatalf("without step-up: %d %s, want 403 step_up_required", code, body)
	}

	// Open a step-up window for both operators (no refresh cookie, so the key
	// falls back to the access token's JTI, empty here).
	for _, uid := range []string{support, super} {
		if err := mr.Set(stepUpKey(uid)+":j:", "1"); err != nil {
			t.Fatal(err)
		}
		mr.SetTTL(stepUpKey(uid)+":j:", time.Minute)
	}
	if code, body := resetLoginAttempts(t, support, `{"email":"customer@example.test"}`); code != http.StatusOK {
		t.Fatalf("support unlocking a customer: %d %s, want 200", code, body)
	}
	if code, _ := resetLoginAttempts(t, support, `{"email":"other-op@example.test"}`); code != http.StatusForbidden {
		t.Fatalf("support unlocking an operator: %d, want 403", code)
	}
	if code, _ := resetLoginAttempts(t, support, `{"email":"customer@example.test","ip":"203.0.113.9"}`); code != http.StatusForbidden {
		t.Fatalf("support clearing an IP: %d, want 403", code)
	}
	code, body = resetLoginAttempts(t, super, `{"email":"other-op@example.test","ip":"203.0.113.9"}`)
	if code != http.StatusOK {
		t.Fatalf("superadmin: %d %s, want 200", code, body)
	}
	var resp map[string]any
	if err := json.Unmarshal([]byte(body), &resp); err != nil || resp["success"] != true {
		t.Fatalf("unexpected response %s", body)
	}
}
