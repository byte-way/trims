package app

import (
	"testing"
	"time"

	"github.com/byte-way/trims/server/internal/cache"
)

// An edit evicts the redirect cache again after in-flight clicks finish, so
// a click that read the old version cannot keep it cached for the full TTL.
func TestEvictRedirectCacheAfterEditEvictsAgain(t *testing.T) {
	prev := redirectCacheReevictDelay
	redirectCacheReevictDelay = 50 * time.Millisecond
	t.Cleanup(func() { redirectCacheReevictDelay = prev })

	key := "s4-r2-reevict-test"
	writeRedirectCache(key, "abc1234", "https://example.com/")
	evictRedirectCacheAfterEdit(key)
	if _, err := cache.GetRedirect(t.Context(), key); err == nil {
		t.Fatal("the first eviction should remove the entry")
	}
	// A click that read the link before the edit writes the old value back.
	writeRedirectCache(key, "abc1234", "https://example.com/")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := cache.GetRedirect(t.Context(), key); err != nil {
			return // evicted again
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the re-written entry survived the second eviction")
}
