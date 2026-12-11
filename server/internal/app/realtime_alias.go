package app

import (
	"context"
	"sync"
	"time"

	"github.com/byte-way/trims/server/internal/db"
)

// realtimeAliasCache maps short_code -> alias for realtime click events, so a
// burst of clicks on one link costs one query, not one per click.
var realtimeAliasCache = struct {
	sync.Mutex
	m map[string]realtimeAliasEntry
}{m: map[string]realtimeAliasEntry{}}

type realtimeAliasEntry struct {
	alias string
	exp   time.Time
}

const (
	realtimeAliasTTL     = 10 * time.Minute
	realtimeAliasMaxSize = 5000
)

// realtimeAliasFor returns the user-facing alias of a link (falls back to the
// short code when unknown or on error).
func realtimeAliasFor(shortCode string) string {
	if shortCode == "" {
		return ""
	}
	now := time.Now()
	realtimeAliasCache.Lock()
	if e, ok := realtimeAliasCache.m[shortCode]; ok && now.Before(e.exp) {
		realtimeAliasCache.Unlock()
		return e.alias
	}
	realtimeAliasCache.Unlock()

	alias := shortCode
	if db.Pool != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		var a string
		if err := db.Pool.QueryRow(ctx,
			`SELECT COALESCE(NULLIF(alias,''), short_code) FROM links WHERE short_code = $1`, shortCode).Scan(&a); err == nil && a != "" {
			alias = a
		}
		cancel()
	}

	realtimeAliasCache.Lock()
	if len(realtimeAliasCache.m) >= realtimeAliasMaxSize {
		realtimeAliasCache.m = map[string]realtimeAliasEntry{}
	}
	realtimeAliasCache.m[shortCode] = realtimeAliasEntry{alias: alias, exp: now.Add(realtimeAliasTTL)}
	realtimeAliasCache.Unlock()
	return alias
}
