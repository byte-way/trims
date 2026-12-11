package embed

import (
	"testing"
	"time"
)

func TestEmbedTokenExpiryDefaultsToOneYear(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	got, err := embedTokenExpiry(now, "", nil)
	if err != nil || !got.Equal(now.Add(365*24*time.Hour)) {
		t.Fatalf("default expiry = %v, %v; want one year", got, err)
	}
	d := 7
	if got, _ := embedTokenExpiry(now, "", &d); !got.Equal(now.AddDate(0, 0, 7)) {
		t.Errorf("expiresInDays=7 gave %v", got)
	}
	if _, err := embedTokenExpiry(now, "2025-01-01T00:00:00Z", nil); err == nil {
		t.Error("a past expiresAt must be rejected")
	}
	if got, err := embedTokenExpiry(now, "2026-06-01T00:00:00Z", &d); err != nil || got.Month() != time.June {
		t.Error("expiresAt must win over expiresInDays")
	}
}
