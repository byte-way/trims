package conversions

import (
	"strings"
	"testing"
	"time"
)

// A derived key must be stable across calls, or every retry produces a new key and
// the deduplication does nothing at all.
func TestDeriveEventIDIsStable(t *testing.T) {
	at := time.Date(2026, 8, 17, 10, 30, 0, 0, time.UTC)
	a := DeriveEventID("ws1", EventTypeSale, "cus_42", 10000, at)
	b := DeriveEventID("ws1", EventTypeSale, "cus_42", 10000, at)
	if a != b {
		t.Fatalf("same event must derive the same key: %s vs %s", a, b)
	}
	if !strings.HasPrefix(a, "auto_") {
		t.Errorf("derived keys should be distinguishable from caller-supplied ones, got %q", a)
	}
}

// The retry case: the same charge redelivered later the
// same day must collapse onto one key.
func TestDeriveEventIDCollapsesSameDayRetry(t *testing.T) {
	morning := time.Date(2026, 8, 17, 9, 0, 0, 0, time.UTC)
	evening := time.Date(2026, 8, 17, 23, 45, 0, 0, time.UTC)
	if DeriveEventID("ws1", EventTypeSale, "cus_42", 10000, morning) !=
		DeriveEventID("ws1", EventTypeSale, "cus_42", 10000, evening) {
		t.Fatal("a retry later the same day must derive the same key, or duplicates get through")
	}
	nextDay := morning.AddDate(0, 0, 1)
	if DeriveEventID("ws1", EventTypeSale, "cus_42", 10000, morning) ==
		DeriveEventID("ws1", EventTypeSale, "cus_42", 10000, nextDay) {
		t.Fatal("a genuine purchase the next day must NOT be treated as a duplicate")
	}
}

// Every component must participate. If any of these did not change the key,
// two different events would share one: the second would be discarded as a duplicate
// and that revenue would vanish, which is worse than double-counting because nothing
// anywhere records that it happened.
func TestDeriveEventIDDistinguishesEveryField(t *testing.T) {
	at := time.Date(2026, 8, 17, 10, 0, 0, 0, time.UTC)
	base := DeriveEventID("ws1", EventTypeSale, "cus_42", 10000, at)

	cases := map[string]string{
		"workspace": DeriveEventID("ws2", EventTypeSale, "cus_42", 10000, at),
		"type":      DeriveEventID("ws1", EventTypeLead, "cus_42", 10000, at),
		"customer":  DeriveEventID("ws1", EventTypeSale, "cus_43", 10000, at),
		"amount":    DeriveEventID("ws1", EventTypeSale, "cus_42", 10001, at),
	}
	for field, other := range cases {
		if other == base {
			t.Errorf("changing %s must change the derived key", field)
		}
	}
}

// Length-prefixing guards a real collision class: with plain concatenation
// ("ab","c") and ("a","bc") hash identically, so a customer id ending in a digit
// could collide with an amount and one of two genuine sales would be dropped.
func TestDeriveEventIDIsNotAmbiguousAcrossFieldBoundaries(t *testing.T) {
	at := time.Date(2026, 8, 17, 10, 0, 0, 0, time.UTC)
	if DeriveEventID("ws", EventTypeSale, "cus_1", 2345, at) ==
		DeriveEventID("ws", EventTypeSale, "cus_12", 345, at) {
		t.Fatal("field boundaries must be unambiguous, otherwise distinct sales collide and one is silently lost")
	}
}

// A caller-supplied key lands in a TEXT primary key, so it has to be bounded,
// while a long-but-legitimate key must keep working rather than being rejected.
func TestNormalizeEventID(t *testing.T) {
	if got := NormalizeEventID("  stripe_in_123  "); got != "stripe_in_123" {
		t.Errorf("expected trimmed key, got %q", got)
	}
	if got := NormalizeEventID("   "); got != "" {
		t.Errorf("a blank key must be empty so the caller falls back to derivation, got %q", got)
	}
	long := strings.Repeat("x", 5000)
	got := NormalizeEventID(long)
	if len(got) > 200 {
		t.Errorf("an oversized key must be bounded, got %d chars", len(got))
	}
	if got == "" {
		t.Error("an oversized key must still produce a usable key, not be dropped")
	}
	if NormalizeEventID(long) != got {
		t.Error("bounding must be deterministic, or a retry with the same long key would not dedupe")
	}
	if NormalizeEventID(long) == NormalizeEventID(strings.Repeat("y", 5000)) {
		t.Error("two different oversized keys must not collapse onto one")
	}
}

// The event source labels the pipeline for Attribution Health. Free text would
// fragment the breakdown into typos, so unknown values normalise rather than pass
// through.
func TestSourceOrDefault(t *testing.T) {
	for _, known := range []string{"sdk", "api", "stripe", "shopify", "hubspot", "manual", "postback", "script"} {
		if got := sourceOrDefault(known); got != known {
			t.Errorf("known source %q must be preserved, got %q", known, got)
		}
	}
	if got := sourceOrDefault("  STRIPE "); got != "stripe" {
		t.Errorf("source should normalise case and whitespace, got %q", got)
	}
	for _, unknown := range []string{"", "   ", "whatever", "'; DROP TABLE"} {
		if got := sourceOrDefault(unknown); got != "api" {
			t.Errorf("unknown source %q must fall back to api, got %q", unknown, got)
		}
	}
}

// ErrDuplicate has to carry the original result, because that is what lets a retry be
// answered with the first call's response instead of a conflict the caller has to
// handle.
func TestErrDuplicateCarriesTheOriginalResult(t *testing.T) {
	err := ErrDuplicate{EventID: "stripe_in_1", ResultID: "sale_abc"}
	if err.ResultID != "sale_abc" {
		t.Error("the original result id must survive, otherwise a retry cannot be answered idempotently")
	}
	if !strings.Contains(err.Error(), "stripe_in_1") {
		t.Errorf("the message should name the event for diagnosis, got %q", err.Error())
	}
}
