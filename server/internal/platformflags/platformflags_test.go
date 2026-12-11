package platformflags

import (
	"context"
	"testing"
	"time"
)

// An unknown key must be refused, not stored. Otherwise the settings table
// accumulates flags that look active in the console while no code path consults
// them: an operator would believe a pause was on when nothing was gated.
func TestSetRejectsUnknownKey(t *testing.T) {
	applied, err := Set(context.Background(), "definitely_not_a_flag", Setting{Enabled: true}, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if applied {
		t.Fatal("Set accepted an unknown key")
	}
}

func TestIsKnownKey(t *testing.T) {
	for _, k := range AllKeys {
		if !IsKnownKey(k) {
			t.Errorf("IsKnownKey(%q) = false, want true", k)
		}
	}
	if IsKnownKey("signups_pause") { // near-miss of a real key
		t.Error("IsKnownKey accepted a misspelled key")
	}
	if IsKnownKey("") {
		t.Error("IsKnownKey accepted an empty key")
	}
}

// The important property: when the database cannot be read, the last known
// values are kept. Reading "everything is off" from a transient DB error would
// lift the exact pause that is holding back an abuse wave.
func TestReloadFailureKeepsPreviousValues(t *testing.T) {
	t.Cleanup(resetForTest)
	resetForTest()

	// Seed a cache as though a successful load had happened, then force the next
	// read to attempt a reload. db.Pool is nil under test, which is the same code
	// path as an unreachable database.
	mu.Lock()
	cache = map[string]Setting{KeySignupsPaused: {Enabled: true, Reason: "abuse wave"}}
	loadedAt = time.Now().Add(-time.Hour) // stale, so load() will try to refresh
	mu.Unlock()

	got := Get(context.Background(), KeySignupsPaused)
	if !got.Enabled {
		t.Fatal("a failed reload cleared the flag; it must keep the previous value")
	}
	if got.Reason != "abuse wave" {
		t.Fatalf("reason = %q, want %q", got.Reason, "abuse wave")
	}
}

// All() must return every known key even when nothing is loaded, so the console
// renders the full switchboard rather than an empty page.
func TestAllReturnsEveryKnownKey(t *testing.T) {
	t.Cleanup(resetForTest)
	resetForTest()

	all := All(context.Background())
	if len(all) != len(AllKeys) {
		t.Fatalf("All() returned %d keys, want %d", len(all), len(AllKeys))
	}
	for _, k := range AllKeys {
		if _, ok := all[k]; !ok {
			t.Errorf("All() missing key %q", k)
		}
	}
}

func resetForTest() {
	mu.Lock()
	cache = nil
	loadedAt = time.Time{}
	mu.Unlock()
}
