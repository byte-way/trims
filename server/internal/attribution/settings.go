package attribution

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/byte-way/trims/server/internal/db"
)

// Per-workspace attribution settings (table attribution_settings, migration 077).
//
// A workspace without a row uses the defaults. Reads never fail because of a missing
// row; only real database errors are returned.

const (
	DefaultLookbackDays = 90
	MinLookbackDays     = 1
	MaxLookbackDays     = 365

	DefaultHalfLifeDays = 7
	MinHalfLifeDays     = 1
	MaxHalfLifeDays     = 90
)

// Settings is the workspace's attribution configuration.
type Settings struct {
	LookbackDays int `json:"lookbackDays"`
	HalfLifeDays int `json:"halfLifeDays"`
	// Timezone is the configured IANA zone, "" when unset.
	Timezone string `json:"timezone"`
	// EffectiveTimezone is what reports and the anomaly detector use:
	// the configured zone, else the workspace owner's profile zone, else UTC.
	EffectiveTimezone string     `json:"effectiveTimezone"`
	UpdatedAt         *time.Time `json:"updatedAt"`
}

// DefaultSettings returns the settings used when a workspace has none stored.
func DefaultSettings() Settings {
	return Settings{LookbackDays: DefaultLookbackDays, HalfLifeDays: DefaultHalfLifeDays, EffectiveTimezone: "UTC"}
}

// ValidateSettings checks a proposed configuration. Pure, so it is unit-tested.
func ValidateSettings(lookback, halfLife int, tz string) error {
	if lookback < MinLookbackDays || lookback > MaxLookbackDays {
		return fmt.Errorf("lookbackDays must be between %d and %d", MinLookbackDays, MaxLookbackDays)
	}
	if halfLife < MinHalfLifeDays || halfLife > MaxHalfLifeDays {
		return fmt.Errorf("halfLifeDays must be between %d and %d", MinHalfLifeDays, MaxHalfLifeDays)
	}
	if strings.TrimSpace(tz) != "" {
		if _, ok := LoadTimezone(tz); !ok {
			return errors.New("timezone must be a valid IANA zone name, e.g. Europe/London")
		}
	}
	return nil
}

// GetSettings loads a workspace's settings, falling back to defaults.
func GetSettings(ctx context.Context, workspaceID string) (Settings, error) {
	s := DefaultSettings()
	if db.Pool == nil {
		return s, errors.New("database unavailable")
	}
	var lookback, halfLife *int
	var tz, ownerTZ *string
	var updated *time.Time
	err := db.Pool.QueryRow(ctx, `
		SELECT s.lookback_days, s.half_life_days, s.timezone, s.updated_at, u.timezone
		  FROM workspaces w
		  LEFT JOIN attribution_settings s ON s.workspace_id = w.id
		  LEFT JOIN users u ON u.id = w.owner_id
		 WHERE w.id = $1::uuid
	`, workspaceID).Scan(&lookback, &halfLife, &tz, &updated, &ownerTZ)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return s, err
	}
	if lookback != nil {
		s.LookbackDays = clampInt(*lookback, MinLookbackDays, MaxLookbackDays)
	}
	if halfLife != nil {
		s.HalfLifeDays = clampInt(*halfLife, MinHalfLifeDays, MaxHalfLifeDays)
	}
	s.UpdatedAt = updated
	if tz != nil {
		s.Timezone = strings.TrimSpace(*tz)
	}
	s.EffectiveTimezone = EffectiveTimezone(s.Timezone, deref(ownerTZ))
	return s, nil
}

// EffectiveTimezone picks the first valid zone of (configured, owner), else UTC.
func EffectiveTimezone(configured, owner string) string {
	for _, cand := range []string{configured, owner} {
		if _, ok := LoadTimezone(cand); ok && strings.TrimSpace(cand) != "" {
			return strings.TrimSpace(cand)
		}
	}
	return "UTC"
}

// SaveSettings upserts a workspace's settings after validation.
func SaveSettings(ctx context.Context, workspaceID, userID string, lookback, halfLife int, tz string) (Settings, error) {
	if db.Pool == nil {
		return Settings{}, errors.New("database unavailable")
	}
	if err := ValidateSettings(lookback, halfLife, tz); err != nil {
		return Settings{}, err
	}
	tz = strings.TrimSpace(tz)
	var tzArg any
	if tz != "" {
		tzArg = tz
	}
	var userArg any
	if strings.TrimSpace(userID) != "" {
		userArg = userID
	}
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO attribution_settings (workspace_id, lookback_days, half_life_days, timezone, updated_by, updated_at)
		VALUES ($1::uuid, $2, $3, $4, $5::uuid, NOW())
		ON CONFLICT (workspace_id) DO UPDATE
		   SET lookback_days = EXCLUDED.lookback_days,
		       half_life_days = EXCLUDED.half_life_days,
		       timezone = EXCLUDED.timezone,
		       updated_by = EXCLUDED.updated_by,
		       updated_at = NOW()
	`, workspaceID, lookback, halfLife, tzArg, userArg); err != nil {
		return Settings{}, err
	}
	return GetSettings(ctx, workspaceID)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
