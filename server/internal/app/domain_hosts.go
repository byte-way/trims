package app

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/byte-way/trims/server/internal/db"
)

// shortURLWithDomain builds the display short URL for a link. When the link is
// attached to a verified custom domain, the URL uses that domain
// (https://links.brand.com/abc); otherwise it falls back to the platform base
// URL. An unverified/unknown domain falls back too, since it can't yet resolve.
func shortURLWithDomain(ctx context.Context, domainID, code string) string {
	if strings.TrimSpace(domainID) != "" && db.Pool != nil {
		var host string
		var verified bool
		if err := db.Pool.QueryRow(ctx,
			`SELECT domain, verified FROM domains WHERE id = $1 AND deleted_at IS NULL`,
			domainID).Scan(&host, &verified); err == nil && verified && strings.TrimSpace(host) != "" {
			return fmt.Sprintf("https://%s/%s", host, code)
		}
	}
	return fmt.Sprintf("%s/%s", cfg.BaseURL, code)
}

// verifiedDomainHosts resolves many domain ids to their verified hostnames in a
// single query, so listing links does not run one query per row while holding
// the outer result set's connection.
func verifiedDomainHosts(ctx context.Context, domainIDs []string) (map[string]string, error) {
	out := map[string]string{}
	if len(domainIDs) == 0 || db.Pool == nil {
		return out, nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	rows, err := db.Pool.Query(dbCtx,
		`SELECT id::text, domain FROM domains
		 WHERE id = ANY($1::uuid[]) AND verified = true AND deleted_at IS NULL`, domainIDs)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, host string
		if err := rows.Scan(&id, &host); err != nil {
			return out, err
		}
		if strings.TrimSpace(host) != "" {
			out[id] = host
		}
	}
	return out, rows.Err()
}

// shortURLForHost builds a display short URL from an already-resolved host.
func shortURLForHost(host, code string) string {
	if strings.TrimSpace(host) != "" {
		return fmt.Sprintf("https://%s/%s", host, code)
	}
	return fmt.Sprintf("%s/%s", cfg.BaseURL, code)
}

// basePlatformHost is the lowercased host of the configured BASE_URL, set once
// in validateConfig. Used to distinguish platform traffic from custom domains.
var basePlatformHost string

// stripHostPort lowercases a Host header / domain and drops any ":port" suffix.
func stripHostPort(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	return host
}

// Host -> domain resolution cache
// Redirects are the hot path and every non-platform Host (api.trims.app + all
// custom domains = essentially all production traffic) would otherwise hit
// Postgres on every single request. We memoize the (host -> domain_id) mapping
// in-process with a short TTL. Both positive and negative results are cached so
// unknown/spoofed Hosts can't hammer the DB either. A newly verified domain
// starts resolving within domainCacheTTL.
type domainCacheEntry struct {
	id      string
	host    string
	expires time.Time
}

var (
	domainCacheMu sync.RWMutex
	domainCache   = make(map[string]domainCacheEntry)
)

const (
	domainCacheTTL     = 60 * time.Second
	domainCacheMaxSize = 20000
)

// invalidateDomainCache drops a host's cached resolution (call after a domain is
// verified/unverified/deleted so the change takes effect immediately).
func invalidateDomainCache(host string) {
	host = stripHostPort(host)
	domainCacheMu.Lock()
	delete(domainCache, host)
	domainCacheMu.Unlock()
}

// resolveRedirectDomain maps an incoming request Host to a verified custom
// domain. It returns the domain's id and canonical host. When the Host is the
// platform's own domain (or an unknown / unverified host), it returns ("", ""),
// meaning the default platform namespace where links have domain_id is null.
// domainInUseMessage explains why a domain could not be added.
//
// A bare "already in use" sends people hunting for a problem on the current
// screen, when usually the domain is sitting in another workspace they own. If
// the caller has access to the workspace holding it, say which one. Otherwise
// return the generic message: confirming that a stranger holds a specific domain
// would turn this endpoint into a tenant-enumeration tool.
func domainInUseMessage(ctx context.Context, domain, userID string) string {
	const generic = "This domain is already in use."
	if db.Pool == nil || userID == "" {
		return generic
	}

	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	var wsName string
	err := db.Pool.QueryRow(dbCtx, `
		SELECT COALESCE(NULLIF(w.name, ''), w.slug, 'another workspace')
		  FROM domains d
		  JOIN workspaces w ON w.id = d.workspace_id
		  LEFT JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id = $2
		 WHERE lower(d.domain) = lower($1)
		   AND d.deleted_at IS NULL
		   AND w.deleted_at IS NULL
		   AND (w.owner_id = $2 OR wm.user_id IS NOT NULL)
		 LIMIT 1`, domain, userID).Scan(&wsName)
	if err != nil {
		return generic
	}
	return fmt.Sprintf("%s is already connected to your %q workspace. Remove it there first, or add it from that workspace.", domain, wsName)
}

func resolveRedirectDomain(ctx context.Context, host string) (domainID, domainHost string) {
	host = stripHostPort(host)
	if host == "" || host == basePlatformHost || db.Pool == nil {
		return "", ""
	}
	now := time.Now()
	domainCacheMu.RLock()
	e, ok := domainCache[host]
	domainCacheMu.RUnlock()
	if ok && now.Before(e.expires) {
		return e.id, e.host
	}

	dctx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var id string
	var resID, resHost string
	// ORDER BY: rows that differ only in letter case can exist from before domains
	// were normalised. The oldest verified row wins, so a host's links cannot flip
	// between two workspaces' namespaces.
	if err := db.Pool.QueryRow(dctx,
		`SELECT id::text FROM domains WHERE lower(domain) = $1 AND verified = true AND deleted_at IS NULL
		 ORDER BY created_at, id LIMIT 1`,
		host).Scan(&id); err == nil {
		resID, resHost = id, host
	}

	domainCacheMu.Lock()
	// Guard against unbounded growth from random Host spam.
	if len(domainCache) >= domainCacheMaxSize {
		domainCache = make(map[string]domainCacheEntry, domainCacheMaxSize/2)
	}
	domainCache[host] = domainCacheEntry{id: resID, host: resHost, expires: now.Add(domainCacheTTL)}
	domainCacheMu.Unlock()
	return resID, resHost
}

// domainHostByID returns the verified custom-domain host for a link's domain_id,
// or "" when the link lives on the platform domain / the domain is unverified.
func domainHostByID(ctx context.Context, domainID string) string {
	if strings.TrimSpace(domainID) == "" || db.Pool == nil {
		return ""
	}
	dctx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var host string
	var verified bool
	if err := db.Pool.QueryRow(dctx,
		`SELECT domain, verified FROM domains WHERE id = $1 AND deleted_at IS NULL`,
		domainID).Scan(&host, &verified); err == nil && verified {
		return strings.ToLower(strings.TrimSpace(host))
	}
	return ""
}

// redirectCacheKey builds the domain-namespaced redirect cache key. Platform
// links (no verified custom domain) key on the bare alias for backward
// compatibility with previously-cached entries; custom-domain links key on
// "host/alias" so identical aliases under different domains never collide.
func redirectCacheKey(domainHost, alias string) string {
	if domainHost == "" {
		return alias
	}
	return domainHost + "/" + alias
}

// publicWebOrigin is the origin visitors use, as opposed to BASE_URL which is the
// origin the backend answers on.
//
// In production those differ: BASE_URL is api.trims.app, while short links, bio pages
// and every marketing route are reached on trims.app through the edge. Anything that
// builds a URL a human will see or paste must use this; anything the backend links to
// itself uses BASE_URL. Conflating them produced a dashboard that showed
// api.trims.app/<slug> as a creator's public address.
//
// Falls back to BASE_URL when FRONTEND_URL is unset, which is the single-origin local
// setup where the two are the same thing.
func publicWebOrigin() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("FRONTEND_URL")), "/"); v != "" {
		return v
	}
	return strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
}
