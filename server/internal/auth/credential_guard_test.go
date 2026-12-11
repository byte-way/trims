package auth

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/byte-way/trims/server/internal/cache"
)

func withMiniredis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	mr := miniredis.RunT(t)
	prev := cache.Client
	cache.Client = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = cache.Client.Close(); cache.Client = prev })
	return mr
}

func withoutRedis(t *testing.T) {
	t.Helper()
	prev := cache.Client
	cache.Client = nil
	t.Cleanup(func() { cache.Client = prev })
}

// The budget holds under parallel requests: exactly CredentialAttemptLimit of
// 50 simultaneous attempts may go on to check a credential.
func checkParallelBudget(t *testing.T, userID string) {
	t.Helper()
	var allowed int64
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ReserveCredentialAttempt(context.Background(), userID, AttemptSignIn2FA) {
				atomic.AddInt64(&allowed, 1)
			}
		}()
	}
	wg.Wait()
	if allowed != CredentialAttemptLimit {
		t.Fatalf("%d of 50 parallel attempts were allowed, want exactly %d", allowed, CredentialAttemptLimit)
	}
}

func TestCredentialBudgetHoldsUnderParallelRequestsWithoutRedis(t *testing.T) {
	withSecret(t)
	withoutRedis(t)
	checkParallelBudget(t, "user-parallel-local")
}

func TestCredentialBudgetHoldsUnderParallelRequestsWithRedis(t *testing.T) {
	withSecret(t)
	withMiniredis(t)
	checkParallelBudget(t, "user-parallel-redis")
}

func TestCredentialBudgetsAreSeparateAndClear(t *testing.T) {
	withSecret(t)
	mr := withMiniredis(t)
	ctx := context.Background()
	uid := "user-budgets"
	for i := 0; i < CredentialAttemptLimit; i++ {
		if !ReserveCredentialAttempt(ctx, uid, AttemptSettings2FA) {
			t.Fatalf("attempt %d refused inside the budget", i+1)
		}
	}
	if ReserveCredentialAttempt(ctx, uid, AttemptSettings2FA) {
		t.Fatal("the attempt after the budget was allowed")
	}
	// Spending the signed-in budget must not lock the owner out of signing in or
	// of changing the password: those are separate.
	if !ReserveCredentialAttempt(ctx, uid, AttemptSignIn2FA) || !ReserveCredentialAttempt(ctx, uid, AttemptPasswordChange) {
		t.Fatal("one spent budget blocked another")
	}
	// The Redis counter expires with the window.
	key := credentialSubject(uid, AttemptSettings2FA).key
	if ttl := mr.TTL(key); ttl <= 0 || ttl > credentialAttemptWindow {
		t.Fatalf("attempt counter TTL = %v, want within %v", ttl, credentialAttemptWindow)
	}
	ClearCredentialAttempts(ctx, uid, AttemptSettings2FA)
	if !ReserveCredentialAttempt(ctx, uid, AttemptSettings2FA) {
		t.Fatal("a correct credential must reset the budget")
	}
}

func TestCredentialBudgetRefusesBlankUser(t *testing.T) {
	withoutRedis(t)
	if ReserveCredentialAttempt(context.Background(), "", AttemptSignIn2FA) {
		t.Fatal("an empty user id must not get a shared budget")
	}
}
