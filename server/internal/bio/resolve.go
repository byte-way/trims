package bio

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/byte-way/trims/server/internal/db"
)

// The short-link fallback.
//
// A bio page lives at trims.app/<slug>, the same namespace as short links. The
// redirect handler tries the link first and the bio page only when no link
// matched, so short links never pay for this feature. On a bio hit the backend
// fetches the page from Next's internal render route and streams it back, so the
// address bar keeps trims.app/<slug>: a link-in-bio URL is pasted into profiles
// and cannot be changed later.

// FallbackConfig holds the settings for the redirect fallback.
type FallbackConfig struct {
	// Enabled is the kill switch. When false, ResolveSlug always reports "no bio page"
	// and the redirect handler behaves exactly as it did before this feature existed.
	Enabled bool
	// RenderOrigin is where Next serves the internal bio render route, e.g.
	// https://trims.app. Absent disables the fallback: without somewhere to fetch HTML
	// from there is nothing to serve.
	RenderOrigin string
	// RenderPath is the internal route template. The slug is appended.
	RenderPath string
}

var (
	fbMu sync.RWMutex
	fb   FallbackConfig
)

// ConfigureFallback installs the fallback settings. Called at startup.
func ConfigureFallback(c FallbackConfig) {
	fbMu.Lock()
	fb = c
	fbMu.Unlock()
}

func fallback() FallbackConfig {
	fbMu.RLock()
	defer fbMu.RUnlock()
	return fb
}

// FallbackEnabled reports whether the redirect fallback is active. It needs both
// the flag and a render origin; the flag alone would stop negative caching of
// misses with nothing to serve.
func FallbackEnabled() bool {
	c := fallback()
	return c.Enabled && strings.TrimSpace(c.RenderOrigin) != ""
}

// ErrNoBioPage reports that a slug does not name a published bio page.
var ErrNoBioPage = errors.New("no published bio page for that slug")

// ResolvedPage is a published page found by the fallback.
type ResolvedPage struct {
	ID   string
	Slug string
}

// ResolveSlug reports whether a path names a published bio page. It runs only
// after the links lookup missed, as one lookup on idx_bio_pages_slug_lower.
//
// It returns ErrNoBioPage when there is nothing to serve. Only then may the
// caller negative-cache the miss; caching after a real error would hide a live
// page for the cache's TTL.
//
// # Case is not significant
//
// A page stored as "john" answers /john, /John and /JOHN, because a link-in-bio
// address is printed, read aloud and typed from memory. Link aliases are
// case-sensitive, so app.negativeCacheable declines to cache a miss for a
// mixed-case, slug-shaped alias on the platform domain. Lower-casing the cache
// key instead would let a probe of /ABC take the real /abc link down for the TTL.
func ResolveSlug(ctx context.Context, slug string) (*ResolvedPage, error) {
	if !FallbackEnabled() {
		return nil, ErrNoBioPage
	}
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	// Cheap shape check before touching the database. This runs on every 404 of a
	// single-segment path, which on a public host is a continuous stream of bot probes.
	s := NormalizeSlug(slug)
	if s == "" || len(s) > SlugMaxLen {
		return nil, ErrNoBioPage
	}

	var p ResolvedPage
	// published_version_id must be present, not just status='published'. A page with
	// no version pointer has nothing to render, and reporting it as a hit would
	// re-query the database on every request for that slug.
	err := db.Pool.QueryRow(ctx, `
		SELECT id::text, slug
		  FROM bio_pages
		 WHERE lower(slug) = $1
		   AND status = 'published'
		   AND published_version_id IS NOT NULL
		   AND deleted_at IS NULL
		 LIMIT 1
	`, s).Scan(&p.ID, &p.Slug)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNoBioPage
		}
		return nil, err
	}
	return &p, nil
}

// renderClient fetches HTML from the Next render route, with a short timeout: a
// hung frontend must fall back to the not-found page instead of holding the
// visitor's connection.
var renderClient = &http.Client{
	Timeout: 5 * time.Second,
	// Redirects are not followed. The render route should return HTML directly; a
	// redirect from it would mean a misconfigured origin, and following one blindly
	// could turn this into a proxy for arbitrary URLs.
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// maxRenderBytes bounds the HTML the backend buffers from Next. Pages target well
// under 50KB; 2MB stops a pathological response.
const maxRenderBytes = 2 << 20

// RenderedPage is HTML fetched from the frontend.
type RenderedPage struct {
	HTML        []byte
	ContentType string
	StatusCode  int
}

// FetchRenderedPage asks Next to render a published bio page and returns the
// HTML. The request carries the visitor's IP, user agent and language, so the
// page and its analytics see the real visitor rather than the backend.
func FetchRenderedPage(ctx context.Context, slug string, visitorIP, userAgent, acceptLang string, vc VisitorContext) (*RenderedPage, error) {
	c := fallback()
	origin := strings.TrimRight(strings.TrimSpace(c.RenderOrigin), "/")
	if origin == "" {
		return nil, errors.New("no bio render origin configured")
	}
	path := strings.TrimSpace(c.RenderPath)
	if path == "" {
		path = "/_bio-render"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	// The slug reaching here came from a bio_pages row, so it is already normalised and
	// slug-shaped. Re-checked rather than re-normalised, because rewriting it
	// would mean fetching a different page than the one that was resolved.
	seg := strings.TrimSpace(slug)
	if seg == "" || seg != NormalizeSlug(seg) || !slugRegex.MatchString(seg) || len(seg) > SlugMaxLen {
		return nil, errors.New("refusing to render a slug that is not slug-shaped")
	}
	// Appended as a single path segment. It cannot contain a slash, a dot or a scheme,
	// so it cannot redirect this fetch at another host.
	target := origin + path + "/" + seg

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/html")
	// Marks the request as an internal render so the route can refuse direct public
	// access and so it never appears in visitor-facing analytics twice.
	req.Header.Set("X-Trims-Bio-Render", "1")
	if visitorIP != "" {
		req.Header.Set("X-Trims-Visitor-IP", visitorIP)
	}
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	if acceptLang != "" {
		req.Header.Set("Accept-Language", acceptLang)
	}
	// The visitor context. This hop is the last place the real visitor is visible (the
	// render route and the public API are both talking to us, not to them) so anything a
	// page's content depends on has to be carried explicitly from here. See visitor.go.
	if vc.Country != "" {
		req.Header.Set("X-Trims-Country", vc.Country)
	}
	req.Header.Set("X-Trims-Bucket", strconv.Itoa(clampBucket(vc.Bucket)))

	resp, err := renderClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// Only a 200 is usable. Anything else means the frontend could not render the page,
	// and the caller falls back to the ordinary not-found response rather than relaying
	// a frontend error page onto a short-link URL.
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("bio render returned status " + resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRenderBytes))
	if err != nil {
		return nil, err
	}
	if len(body) == 0 {
		return nil, errors.New("bio render returned an empty body")
	}

	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "text/html; charset=utf-8"
	}
	return &RenderedPage{HTML: body, ContentType: ct, StatusCode: http.StatusOK}, nil
}

// The redirect-handler entry point.

// FallbackOutcome tells the redirect handler what to do next.
//
// There are three values, not two, because the redirect handler negative-caches
// misses. A page that exists but could not be rendered (frontend restarting, a
// timeout) must not be cached as a miss, or it would 404 for the whole cache TTL
// after the frontend recovered. Only "nothing here" permits negative caching.
type FallbackOutcome int

const (
	// FallbackNoPage means no published bio page owns this slug. The caller proceeds
	// exactly as it did before this feature existed, including negative-caching.
	FallbackNoPage FallbackOutcome = iota
	// FallbackServed means the HTML has been written to the response. The caller must
	// return immediately and must not touch the ResponseWriter again.
	FallbackServed
	// FallbackUnavailable means a page was found but could not be served. The caller
	// serves its ordinary not-found response and must not negative-cache.
	FallbackUnavailable
)

// renderTimeout bounds the internal render fetch independently of the visitor's request
// context, so a slow frontend degrades to the not-found page instead of holding the
// redirect worker open.
const renderTimeout = 5 * time.Second

// TryServe attempts to serve a bio page for a slug whose short-link lookup
// already missed. It runs on the platform domain only; custom domains keep their
// own not_found_url behaviour.
//
// visitorContext is a function, not a value, because this path sees every
// unmatched single-segment path, mostly bot probes. The GeoIP lookup and the hash
// run only after a page is found.
func TryServe(w http.ResponseWriter, r *http.Request, slug, visitorIP string, visitorContext func() VisitorContext) FallbackOutcome {
	if !FallbackEnabled() {
		return FallbackNoPage
	}

	page, err := ResolveSlug(r.Context(), slug)
	if err != nil {
		if errors.Is(err, ErrNoBioPage) {
			return FallbackNoPage
		}
		// A database error is not evidence that the slug is free. Reporting "no page"
		// here would let the caller cache the miss and hide a real page.
		return FallbackUnavailable
	}

	vc := VisitorContext{}
	if visitorContext != nil {
		vc = visitorContext()
	}
	if !ServeResolved(w, r, page.Slug, visitorIP, vc) {
		return FallbackUnavailable
	}
	return FallbackServed
}

// ServeResolved fetches an already-identified page and writes it to the response.
// A page is found by slug on the platform origin or at a custom domain's root,
// and both share this serving half, so cache headers and render failures behave
// the same. It reports whether anything was written; false means the caller
// still owns the response.
func ServeResolved(w http.ResponseWriter, r *http.Request, slug, visitorIP string, vc VisitorContext) bool {
	ctx, cancel := context.WithTimeout(r.Context(), renderTimeout)
	defer cancel()

	rendered, err := FetchRenderedPage(ctx, slug, visitorIP, r.UserAgent(), r.Header.Get("Accept-Language"), vc)
	if err != nil {
		return false
	}

	w.Header().Set("Content-Type", rendered.ContentType)
	// Not shared-cacheable: geo and A/B blocks make the HTML differ per visitor, so a
	// shared cache would hand one visitor's variant to the next. The frontend's
	// 60-second fetch, keyed on country and bucket, absorbs traffic spikes.
	w.Header().Set("Cache-Control", "private, no-store")
	// A verifiable marker. Production checks and the tests both assert on this rather
	// than sniffing the body, and it makes "was this a link or a bio page?" answerable
	// from a single curl.
	w.Header().Set("X-Trims-Bio", "1")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(rendered.HTML)
	return true
}

// ClearNegativeCacheFor is the hook the publish path uses, so a slug that was
// 404ing before publishing is live at once instead of after the negative cache
// TTL. It is a function variable because internal/cache is wired up by main.
var ClearNegativeCacheFor func(ctx context.Context, slug string)

// clearNegative evicts the cached miss for the page's stored slug. Mixed-case
// variants are never negative-cached (see app.negativeCacheable), so that one key
// is enough.
func clearNegative(ctx context.Context, slug string) {
	if ClearNegativeCacheFor != nil {
		ClearNegativeCacheFor(ctx, NormalizeSlug(slug))
	}
}
