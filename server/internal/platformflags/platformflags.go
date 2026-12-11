// Package platformflags holds the operator kill switches and status banner.
//
// Three properties drive the design.
//
//  1. Reads happen on hot paths (every signup, every link creation), so they must
//     not be a database round trip. Values are cached in-process for a few
//     seconds. The staleness window is short: a pause that takes ten
//     seconds to take hold is fine, one that takes five minutes is not.
//
//  2. A read must never fail the request it is guarding. If the database is
//     unreachable the last known value is reused, and if there has never been a
//     value the flag reads as off. In other words the product keeps working when
//     this package cannot answer: the alternative is a cache problem taking
//     signups down.
//
//  3. A write takes effect immediately on the writing instance and within the
//     cache window everywhere else. Nothing here coordinates instances, and the
//     console says so.
//
// These switches gate creation only. Redirects are never gated: the rule for
// this product is stop recording, never stop serving, and a paused platform that
// breaks existing short links would take customers' traffic down with it.
package platformflags

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/byte-way/trims/server/internal/db"

	"go.uber.org/zap"
)

// Keys. Kept as constants so a typo cannot create a second flag that
// nothing reads: an INSERT with a misspelled key would otherwise look fine.
const (
	KeySignupsPaused       = "signups_paused"
	KeyLinkCreationPaused  = "link_creation_paused"
	KeyAnonymousShortenOff = "anonymous_shorten_off"
	KeyStatusBanner        = "status_banner"
)

// AllKeys is the set the console renders and the only set writes are accepted
// for. An unknown key is rejected rather than stored, so the table cannot fill
// with flags no code path consults.
var AllKeys = []string{
	KeySignupsPaused,
	KeyLinkCreationPaused,
	KeyAnonymousShortenOff,
	KeyStatusBanner,
}

// Setting is one flag's value.
type Setting struct {
	Enabled bool   `json:"enabled"`
	Reason  string `json:"reason,omitempty"`
	// Banner-only.
	Message string `json:"message,omitempty"`
	Level   string `json:"level,omitempty"`
}

const cacheTTL = 10 * time.Second

var (
	mu       sync.RWMutex
	cache    map[string]Setting
	loadedAt time.Time
	logOnce  sync.Once
	logger   *zap.Logger
)

func log() *zap.Logger {
	if logger == nil {
		logOnce.Do(func() { logger = zap.NewNop() })
	}
	return logger
}

// load refreshes the cache if it is older than cacheTTL.
//
// On error the previous map is kept. That is the important line in this file: a
// transient database problem must not read as "every flag is off", because the
// flags that matter are the ones holding back an abuse wave.
func load(ctx context.Context) map[string]Setting {
	mu.RLock()
	fresh := cache != nil && time.Since(loadedAt) < cacheTTL
	current := cache
	mu.RUnlock()
	if fresh {
		return current
	}

	if db.Pool == nil {
		return current
	}

	dbCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rows, err := db.Pool.Query(dbCtx, `SELECT key, value FROM platform_settings`)
	if err != nil {
		log().Warn("platformflags: reload failed, keeping previous values", zap.Error(err))
		return current
	}
	defer rows.Close()

	next := map[string]Setting{}
	for rows.Next() {
		var key string
		var raw []byte
		if err := rows.Scan(&key, &raw); err != nil {
			log().Warn("platformflags: scan failed, keeping previous values", zap.Error(err))
			return current
		}
		var s Setting
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &s); err != nil {
				// A malformed row must not take the whole set down with it.
				log().Warn("platformflags: bad value json", zap.String("key", key), zap.Error(err))
				continue
			}
		}
		next[key] = s
	}
	if err := rows.Err(); err != nil {
		log().Warn("platformflags: iterate failed, keeping previous values", zap.Error(err))
		return current
	}

	mu.Lock()
	cache = next
	loadedAt = time.Now()
	mu.Unlock()
	return next
}

// Get returns one setting. A missing key is the zero value (disabled).
func Get(ctx context.Context, key string) Setting {
	m := load(ctx)
	if m == nil {
		return Setting{}
	}
	return m[key]
}

// All returns every known key, filling in defaults for rows that do not exist so
// the console always renders the full switchboard.
func All(ctx context.Context) map[string]Setting {
	m := load(ctx)
	out := map[string]Setting{}
	for _, k := range AllKeys {
		if m != nil {
			out[k] = m[k]
		} else {
			out[k] = Setting{}
		}
	}
	return out
}

// Set writes a flag and refreshes this instance's cache immediately.
//
// Returns false for an unknown key rather than inserting it.
func Set(ctx context.Context, key string, s Setting, actorUserID string) (bool, error) {
	if !IsKnownKey(key) {
		return false, nil
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return false, err
	}
	dbCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := db.Pool.Exec(dbCtx, `
		INSERT INTO platform_settings (key, value, updated_by, updated_at)
		VALUES ($1, $2::jsonb, NULLIF($3,'')::uuid, NOW())
		ON CONFLICT (key) DO UPDATE
		  SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = NOW()`,
		key, string(raw), actorUserID); err != nil {
		return false, err
	}
	// Expire the cache rather than patching it, so the next read comes from the
	// database. Patching would diverge from the stored row if the write raced
	// another operator's.
	mu.Lock()
	loadedAt = time.Time{}
	mu.Unlock()
	return true, nil
}

// IsKnownKey reports whether key is one this build consults.
func IsKnownKey(key string) bool {
	key = strings.TrimSpace(key)
	for _, k := range AllKeys {
		if k == key {
			return true
		}
	}
	return false
}
