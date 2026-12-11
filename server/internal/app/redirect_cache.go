package app

import (
	"context"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/bio"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"go.uber.org/zap"
)

func enqueueCacheJob(name string, fn func(context.Context) error) {
	if cacheWriteQueue == nil {
		return
	}
	if err := cacheWriteQueue.Enqueue(func(ctx context.Context) error {
		return fn(ctx)
	}); err != nil && logger != nil {
		logger.Warn("dropping cache background job", zap.String("job", name), zap.Error(err), zap.Uint64("dropped_total", cacheWriteQueue.Dropped()))
	}
}

// The redirect handler's two negative-cache operations, held as variables so
// tests can observe them. The negative cache is Redis-only, with no in-memory
// fallback, so without this seam a test of "does a published bio page still
// resolve on the second request?" would pass whatever the code did. Production
// assigns nothing here.

// isNegativeCached reports whether an alias is a known miss.
var isNegativeCached = cache.IsNegativeCached

// cacheNegativeMiss records that an alias resolved to nothing, so repeated 404s
// skip the database. Call it only when the alias truly owns nothing; after a
// failed lookup it would hide a live path for the whole TTL (see
// bio.FallbackOutcome).
var cacheNegativeMiss = func(cacheKey string) {
	enqueueCacheJob("cache-negative", func(ctx context.Context) error {
		return cache.SetNegative(ctx, cacheKey)
	})
}

// negativeCacheable reports whether a miss on this alias may be negative-cached,
// and under which key.
//
// Short-link aliases are case-sensitive (`WHERE alias = $1`), while bio slugs are
// not (`lower(slug) = $1`). The negative cache is keyed on the exact alias, so a
// visit to /John before a page named "john" is published would cache a miss that
// publishing cannot evict. Lower-casing the key is not an option: then a probe of
// /ABC would take down a live link at /abc for the whole TTL.
//
// So the ambiguous case is not cached at all. A miss is skipped only when the bio
// fallback is live, the request is on the platform domain, the alias is
// slug-shaped and it is not already lower-case. Everything else keeps the fast
// 404 path; those few mixed-case misses cost one indexed lookup each.
func negativeCacheable(domainHost, domainID, alias string) (string, bool) {
	key := redirectCacheKey(domainHost, alias)
	if domainID != "" || !bio.FallbackEnabled() {
		return key, true
	}
	if alias == strings.ToLower(alias) {
		// Publishing evicts exactly this spelling, so caching it is safe.
		return key, true
	}
	if len(alias) < bio.SlugMinLen || len(alias) > bio.SlugMaxLen || !bioSlugShaped(alias) {
		// Cannot name a bio page, so no bio page can be hidden by caching it.
		return key, true
	}
	return "", false
}

// bioSlugShaped reports whether an alias could name a bio page, using the same charset
// as bio.ValidateSlug. Inlined as a character scan rather than a regexp because this
// runs on the 404 path.
func bioSlugShaped(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return len(s) > 0
}

// writeRedirectCache stores a redirect under its domain-namespaced cacheKey. The
// value carries the internal shortCode so the fast path can attribute analytics
// to the stable internal id.
func writeRedirectCache(cacheKey, shortCode, originalURL string) {
	cacheCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := cache.SetRedirectAndClearNegative(cacheCtx, cacheKey, encodeRedirectValue(shortCode, originalURL)); err != nil && logger != nil {
		logger.Warn("redirect cache write failed", zap.String("key", cacheKey), zap.Error(err))
	}
}

func writeRedirectCacheWithTTL(cacheKey, shortCode, originalURL string, ttl time.Duration) {
	cacheCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := cache.SetRedirectWithTTL(cacheCtx, cacheKey, encodeRedirectValue(shortCode, originalURL), ttl); err != nil && logger != nil {
		logger.Warn("redirect cache write (TTL) failed", zap.String("key", cacheKey), zap.Error(err))
	}
}

// redirectCacheReevictDelay is how long after an edit a link's redirect cache entry
// is evicted a second time. It comfortably exceeds the redirect path's DB work. A
// variable only so tests can shorten it.
var redirectCacheReevictDelay = 15 * time.Second

// evictRedirectCacheAfterEdit evicts a link's redirect cache entry now and again
// shortly after, because a click that read the link just before the edit can
// write the old version back after the first eviction, for the 7-day TTL. Use it
// for edits only, never on the redirect hot path.
func evictRedirectCacheAfterEdit(cacheKey string) {
	evictRedirectCache(cacheKey)
	time.AfterFunc(redirectCacheReevictDelay, func() { evictRedirectCache(cacheKey) })
}

// evictRedirectCache removes a redirect entry by its domain-namespaced cacheKey.
func evictRedirectCache(cacheKey string) {
	cacheCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := cache.DeleteRedirectAndNegative(cacheCtx, cacheKey); err != nil && logger != nil {
		logger.Warn("redirect cache evict failed", zap.String("key", cacheKey), zap.Error(err))
	}
}

func warmRedirectCache(ctx context.Context, limit int) {
	if limit <= 0 || db.Pool == nil {
		return
	}
	warmCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rows, err := db.Pool.Query(warmCtx,
		`SELECT l.short_code, l.alias, COALESCE(d.domain, ''), COALESCE(l.destination_url, l.original_url)
		 FROM links l
		 LEFT JOIN domains d ON d.id = l.domain_id AND d.verified = true AND d.deleted_at IS NULL
		 WHERE l.deleted_at IS NULL
		   AND l.expires_at IS NULL
		   AND (l.password_hash IS NULL OR l.password_hash = '')
		   AND (l.domain_id IS NULL OR d.domain IS NOT NULL)
		 ORDER BY l.click_count DESC, l.updated_at DESC
		 LIMIT $1`, limit)
	if err != nil {
		logger.Warn("redirect cache warm query failed", zap.Error(err))
		return
	}
	defer rows.Close()

	warmed := 0
	for rows.Next() {
		var shortCode, alias, domainHost, originalURL string
		if err := rows.Scan(&shortCode, &alias, &domainHost, &originalURL); err != nil {
			logger.Warn("redirect cache warm scan failed", zap.Error(err))
			continue
		}
		cacheKey := redirectCacheKey(strings.ToLower(domainHost), alias)
		if err := cache.SetRedirectAndClearNegative(warmCtx, cacheKey, encodeRedirectValue(shortCode, originalURL)); err != nil {
			logger.Warn("redirect cache warm write failed", zap.String("key", cacheKey), zap.Error(err))
			continue
		}
		warmed++
	}
	if err := rows.Err(); err != nil {
		logger.Warn("redirect cache warm rows failed", zap.Error(err))
	}
	logger.Info("redirect cache warmed", zap.Int("count", warmed), zap.Int("limit", limit))
}

// redirectValueSep separates the internal short_code from the destination URL
// inside a cached redirect value. It is a control character (unit separator)
// that never appears in a short_code (alnum) or a URL.
const redirectValueSep = "\x1f"

// encodeRedirectValue packs the internal short_code and destination URL into a
// single cache value so the fast path can record analytics under the stable
// internal id without a DB lookup.
func encodeRedirectValue(shortCode, url string) string {
	return shortCode + redirectValueSep + url
}

// decodeRedirectValue splits a cached redirect value back into (shortCode, url).
// Legacy entries (URL only, no separator) fall back to fallbackCode as the
// analytics key: correct for platform links where alias == short_code.
func decodeRedirectValue(v, fallbackCode string) (shortCode, url string) {
	if i := strings.Index(v, redirectValueSep); i >= 0 {
		return v[:i], v[i+len(redirectValueSep):]
	}
	return fallbackCode, v
}

// evictRedirectCacheForLink clears the cached redirect for a link, resolving the
// domain-namespaced cache key the redirect handler uses.
func evictRedirectCacheForLink(ctx context.Context, linkID string) {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var alias, domainHost string
	if err := db.Pool.QueryRow(dbCtx, `
		SELECT l.alias, COALESCE(d.domain, '')
		FROM links l
		LEFT JOIN domains d ON d.id = l.domain_id AND d.verified = true AND d.deleted_at IS NULL
		WHERE l.id::text = $1`, linkID).Scan(&alias, &domainHost); err != nil {
		logger.Warn("evict redirect cache: resolve alias", zap.String("link_id", linkID), zap.Error(err))
		return
	}
	evictRedirectCacheAfterEdit(redirectCacheKey(strings.ToLower(domainHost), alias))
}
