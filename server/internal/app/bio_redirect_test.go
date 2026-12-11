package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/byte-way/trims/server/internal/bio"
	"github.com/byte-way/trims/server/internal/db"
)

// The bio-page fallback on the redirect path.
//
// It edits the hottest and least forgiving handler in the product, so these tests answer six
// questions, five of them about not breaking something:
//
//   1. A short link still wins its own path, and no bio work happens on that request.
//   2. A published bio page is served when the link lookup misses.
//   3. The second request still works (see below).
//   4. With the flag off, behaviour is identical to the handler without bio pages.
//   5. A custom domain's not_found_url is untouched.
//   6. A page that exists but cannot be rendered is never negative-cached.
//
// The second request. The redirect handler negative-caches a miss so repeated 404s skip the
// database, and it checks that cache above everything else. A bio lookup added only at the "no link
// found" branch would work exactly once: the first request serves the page, but the miss is
// recorded, so for the next five minutes every request short-circuits at the negative-cache check
// and 404s. Then it heals by itself, which no single manual test would show.
//
// Why the cache is faked. The negative cache is Redis-only and has no in-memory fallback, so with
// no Redis running cache.SetNegative does nothing and cache.IsNegativeCached always says false. A
// "call the handler twice and expect 200 twice" test would therefore pass whatever the handler did.
// So these tests substitute a real, observable cache through the isNegativeCached /
// cacheNegativeMiss seams, and TestBioFallbackNegativeCacheIsLive is the control: it proves the
// fake cache short-circuits the handler. If that control fails, every other assertion here is
// worthless and the suite says so instead of going green.
//
// Run: set TRIMS_TEST_DATABASE_URL to a local Postgres DSN.

// Observable negative cache

type fakeNegCache struct {
	mu     sync.Mutex
	keys   map[string]bool
	reads  int64
	writes int64
}

func (f *fakeNegCache) has(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.keys[key]
}

func (f *fakeNegCache) install(t testing.TB) {
	t.Helper()
	f.keys = map[string]bool{}
	prevRead, prevWrite := isNegativeCached, cacheNegativeMiss

	isNegativeCached = func(_ context.Context, key string) bool {
		atomic.AddInt64(&f.reads, 1)
		return f.has(key)
	}
	// Synchronous, unlike production's background queue. The real one is async only to
	// keep Redis latency off the 404 path; a test that had to wait for a worker would
	// be racy for no benefit.
	cacheNegativeMiss = func(key string) {
		atomic.AddInt64(&f.writes, 1)
		f.mu.Lock()
		f.keys[key] = true
		f.mu.Unlock()
	}

	t.Cleanup(func() { isNegativeCached, cacheNegativeMiss = prevRead, prevWrite })
}

// Fake frontend render origin

type fakeRenderer struct {
	srv      *httptest.Server
	requests int64
	// paths records what was asked for, so a test can assert the slug (and
	// not, say, the raw request path) reached the frontend.
	paths []string
	mu    sync.Mutex
	// fail makes every render return 502, simulating a frontend that is down.
	fail atomic.Bool
	// sawRenderHeader records whether the internal marker arrived. The Next route
	// refuses requests without it, so if the backend stopped sending it every bio page
	// would 404, and the fake would happily serve HTML, hiding it.
	sawRenderHeader atomic.Bool
	lastVisitorIP   atomic.Value
}

func newFakeRenderer(t testing.TB) *fakeRenderer {
	t.Helper()
	f := &fakeRenderer{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&f.requests, 1)
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.Path)
		f.mu.Unlock()
		if r.Header.Get("X-Trims-Bio-Render") == "1" {
			f.sawRenderHeader.Store(true)
		}
		f.lastVisitorIP.Store(r.Header.Get("X-Trims-Visitor-IP"))
		if f.fail.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, "<!DOCTYPE html><html><body>BIO:%s</body></html>", r.URL.Path)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeRenderer) count() int64 { return atomic.LoadInt64(&f.requests) }

func (f *fakeRenderer) lastPath() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.paths) == 0 {
		return ""
	}
	return f.paths[len(f.paths)-1]
}

// Database harness

type bioRedirectHarness struct {
	pool *pgxpool.Pool
	ws   string
	user string
	neg  *fakeNegCache
	rend *fakeRenderer
}

// testing.TB rather than *testing.T so the benchmarks at the bottom share this exact
// harness. A fabricated &testing.T{} would accept the calls and then never run its
// Cleanup functions, leaking a Postgres schema per benchmark run.
func setupBioRedirect(t testing.TB) *bioRedirectHarness {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TRIMS_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TRIMS_TEST_DATABASE_URL unset - the bio redirect fallback is UNVERIFIED in this run")
	}
	// Refuse anything that is not local. These tests create and drop a schema.
	if !isLocalDSN(dsn) {
		t.Fatalf("TRIMS_TEST_DATABASE_URL must point at a LOCAL database; this harness creates and drops schemas")
	}

	ctx := context.Background()
	schema := fmt.Sprintf("bio_redirect_test_%d", time.Now().UnixNano())

	ddlCfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	ddlCfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	ddl, err := pgx.ConnectConfig(ctx, ddlCfg)
	if err != nil {
		t.Skipf("cannot connect: %v", err)
	}
	defer ddl.Close(ctx)

	if _, err := ddl.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	ddl.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pgcrypto")
	ddl.Exec(ctx, "SET search_path TO "+schema)

	// Only the columns the redirect handler reads. A full copy of the links table would
	// be a second schema definition free to drift from the migrations.
	stubs := `
		CREATE TABLE workspaces (id UUID PRIMARY KEY, deleted_at TIMESTAMPTZ);
		CREATE TABLE users (id UUID PRIMARY KEY);
		CREATE TABLE domains (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			domain TEXT NOT NULL, verified BOOLEAN NOT NULL DEFAULT FALSE,
			not_found_url TEXT, expired_url TEXT, deleted_at TIMESTAMPTZ);
		CREATE TABLE links (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			short_code TEXT NOT NULL, alias TEXT NOT NULL,
			original_url TEXT NOT NULL, destination_url TEXT,
			domain_id UUID, expires_at TIMESTAMPTZ, password_hash TEXT,
			android_redirect TEXT, ios_redirect TEXT, macos_redirect TEXT,
			windows_redirect TEXT, linux_redirect TEXT,
			ab_enabled BOOLEAN NOT NULL DEFAULT FALSE,
			rotation_enabled BOOLEAN NOT NULL DEFAULT FALSE,
			expired_url TEXT,
			malware_scan_enabled BOOLEAN NOT NULL DEFAULT TRUE,
			bot_filter_enabled BOOLEAN NOT NULL DEFAULT TRUE,
			deleted_at TIMESTAMPTZ);
		-- Copied from migration 043 because its case-sensitivity is the thing under test:
		-- UNIQUE on (alias) with no lower(), so /Summer and /summer are two links. Without
		-- this index here, TestCaseVariantLinksStayIndependent would insert both rows even
		-- if production could not hold them.
		CREATE UNIQUE INDEX idx_links_platform_alias_active
			ON links(alias) WHERE domain_id IS NULL AND deleted_at IS NULL;
	`
	if _, err := ddl.Exec(ctx, stubs); err != nil {
		t.Fatalf("stubs: %v", err)
	}
	for _, f := range []string{"066_bio_pages.sql", "067_bio_slug_namespace.sql", "068_bio_namespace_mode.sql"} {
		b, err := os.ReadFile("../../migrations/" + f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		if _, err := ddl.Exec(ctx, string(b)); err != nil {
			t.Fatalf("apply %s: %v", f, err)
		}
	}

	poolCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("pool cfg: %v", err)
	}
	if poolCfg.ConnConfig.RuntimeParams == nil {
		poolCfg.ConnConfig.RuntimeParams = map[string]string{}
	}
	poolCfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}

	prevPool := db.Pool
	db.Pool = pool

	h := &bioRedirectHarness{
		pool: pool,
		ws:   "11111111-1111-1111-1111-111111111111",
		user: "33333333-3333-3333-3333-333333333333",
	}
	pool.Exec(ctx, "INSERT INTO workspaces (id) VALUES ($1::uuid)", h.ws)
	pool.Exec(ctx, "INSERT INTO users (id) VALUES ($1::uuid)", h.user)

	h.neg = &fakeNegCache{}
	h.neg.install(t)
	h.rend = newFakeRenderer(t)

	bio.Configure(bio.Config{
		Enabled:         true,
		PublicOrigin:    "https://trims.app",
		ShortLinkOrigin: "https://trims.app",
	})
	bio.SetReservedAliasChecker(func(s string) bool { _, taken := reservedAliases[s]; return taken })
	bio.ConfigureFallback(bio.FallbackConfig{
		Enabled:      true,
		RenderOrigin: h.rend.srv.URL,
		RenderPath:   "/bio-render",
	})

	// serveLinkNotFound answers platform 404s in place rather than redirecting to the
	// frontend's dead-link page, so FRONTEND_URL does not change what a miss looks
	// like. It is still pinned: leaving a real value in the environment would let an
	// unrelated code path in this suite reach outside the test.
	prevFrontend := os.Getenv("FRONTEND_URL")
	os.Setenv("FRONTEND_URL", "https://frontend.test")

	// The domain cache is process-global and would carry a verdict from one subtest into
	// the next, since every test here uses the same hostnames.
	clearDomainCache()

	t.Cleanup(func() {
		os.Setenv("FRONTEND_URL", prevFrontend)
		bio.ConfigureFallback(bio.FallbackConfig{})
		db.Pool = prevPool
		pool.Close()
		clearDomainCache()
		c, err := pgx.ConnectConfig(context.Background(), ddlCfg)
		if err == nil {
			c.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
			c.Close(context.Background())
		}
	})
	return h
}

func isLocalDSN(dsn string) bool {
	l := strings.ToLower(dsn)
	return strings.Contains(l, "@localhost") || strings.Contains(l, "@127.0.0.1") ||
		strings.Contains(l, "host=localhost") || strings.Contains(l, "host=127.0.0.1")
}

func clearDomainCache() {
	domainCacheMu.Lock()
	domainCache = map[string]domainCacheEntry{}
	domainCacheMu.Unlock()
}

// publishPage inserts a published bio page directly.
//
// Direct SQL rather than the service API on purpose: this suite is testing the redirect
// path, and going through CreatePage/Publish would make a redirect assertion fail
// whenever something unrelated in CRUD broke.
func (h *bioRedirectHarness) publishPage(t testing.TB, slug string) {
	t.Helper()
	ctx := context.Background()
	var pageID string
	err := h.pool.QueryRow(ctx, `
		INSERT INTO bio_pages (workspace_id, created_by, slug, title, internal_name, status, published_at)
		VALUES ($1::uuid, $2::uuid, $3, $3, $3, 'published', NOW())
		RETURNING id::text`, h.ws, h.user, slug).Scan(&pageID)
	if err != nil {
		t.Fatalf("insert bio page %q: %v", slug, err)
	}
	var versionID string
	err = h.pool.QueryRow(ctx, `
		INSERT INTO bio_page_versions (page_id, schema_json, created_by, source, version_number)
		VALUES ($1::uuid, $2, $3::uuid, 'manual', 1) RETURNING id::text`,
		// One real section, because Publish refuses an empty page - publishing nothing
		// produces a live URL that looks broken to whoever it was shared with.
		pageID, `{"version":"1","theme":{},"meta":{},"footer":{},
			"sections":[{"id":"s1","type":"text","visible":true,"text":"hello"}]}`,
		h.user).Scan(&versionID)
	if err != nil {
		t.Fatalf("insert version: %v", err)
	}
	// Both pointers. published_version_id is what the public read and ResolveSlug join
	// on; status='published' alone is not enough, and the first version of this helper
	// set only current_version_id, which the two-pointer change immediately caught.
	if _, err := h.pool.Exec(ctx,
		`UPDATE bio_pages SET current_version_id = $2::uuid, published_version_id = $2::uuid
		  WHERE id = $1::uuid`, pageID, versionID); err != nil {
		t.Fatalf("point at version: %v", err)
	}
}

func (h *bioRedirectHarness) insertLink(t testing.TB, alias, dest string, domainID any) {
	t.Helper()
	if _, err := h.pool.Exec(context.Background(),
		`INSERT INTO links (short_code, alias, original_url, domain_id) VALUES ($1,$1,$2,$3::uuid)`,
		alias, dest, domainID); err != nil {
		t.Fatalf("insert link %q: %v", alias, err)
	}
}

// get drives redirectHandler directly. Not through the mux, so a routing change cannot
// make these tests exercise a different handler.
func (h *bioRedirectHarness) get(path, host string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "http://"+host+path, nil)
	r.Host = host
	r.RemoteAddr = "203.0.113.9:44321"
	w := httptest.NewRecorder()
	redirectHandler(w, r)
	return w
}

const platformHost = "api.trims.example"

// 0. Control. Everything else depends on the fake negative cache
//    short-circuiting the handler. If it does not, the repeat-request tests below
//    would pass whatever the handler did.

func TestBioFallbackNegativeCacheIsLive(t *testing.T) {
	h := setupBioRedirect(t)

	// Nothing owns this path: no link, no bio page.
	w1 := h.get("/nothing-here", platformHost)
	// 404 exactly, not "404 or a redirect": a miss is answered in place, and
	// accepting a 3xx here would let a redirect back in.
	if w1.Code != http.StatusNotFound {
		t.Fatalf("first request for an unowned path: status %d, want 404", w1.Code)
	}
	if !h.neg.has("nothing-here") {
		t.Fatal("CONTROL FAILED: an unowned path was not negative-cached, so the negative " +
			"cache is not wired into this test run and every repeat-request assertion " +
			"in this file would pass whether or not the bug existed")
	}

	// And the cached miss must short-circuit: the bio lookup must not run.
	before := h.rend.count()
	h.get("/nothing-here", platformHost)
	if h.rend.count() != before {
		t.Error("CONTROL FAILED: a negative-cached path still reached the bio fallback, " +
			"so the short-circuit this suite is guarding against is not in effect")
	}
}

// 1. A short link wins its own path, and pays nothing for the bio feature.

func TestBioFallbackShortLinkWins(t *testing.T) {
	h := setupBioRedirect(t)

	// A link and a bio page on the same path. Migration 067/068's triggers normally
	// make this impossible, which is the point, but a collision could still arrive
	// from a backfill or from the namespace mode having been off, and the redirect
	// handler must have a defined winner either way.
	h.pool.Exec(context.Background(), "UPDATE bio_config SET shared_namespace = FALSE")
	h.publishPage(t, "clash")
	h.insertLink(t, "clash", "https://example.com/real-destination", nil)
	h.pool.Exec(context.Background(), "UPDATE bio_config SET shared_namespace = TRUE")

	w := h.get("/clash", platformHost)
	if w.Code != http.StatusMovedPermanently && w.Code != http.StatusFound {
		t.Fatalf("status = %d, want a redirect; body: %s", w.Code, w.Body.String())
	}
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "real-destination") {
		t.Errorf("Location = %q, want the short link's destination - the link must win", loc)
	}
	if w.Header().Get("X-Trims-Bio") != "" {
		t.Error("a short link was served as a bio page")
	}
	// The performance guarantee: a successful redirect must not touch the bio path.
	if n := h.rend.count(); n != 0 {
		t.Errorf("render origin was called %d times on a successful short link; the bio "+
			"lookup must happen only AFTER a link miss", n)
	}
}

// 2. A published bio page is served when the link lookup misses.

func TestBioFallbackServesPublishedPage(t *testing.T) {
	h := setupBioRedirect(t)
	h.publishPage(t, "creator")

	w := h.get("/creator", platformHost)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", w.Code, w.Body.String())
	}
	if w.Header().Get("X-Trims-Bio") != "1" {
		t.Error("missing X-Trims-Bio marker; production verification depends on it")
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("Content-Type = %q, want HTML", ct)
	}
	if !strings.Contains(w.Body.String(), "BIO:") {
		t.Errorf("body did not come from the render origin: %q", w.Body.String())
	}
	if got := h.rend.lastPath(); got != "/bio-render/creator" {
		t.Errorf("render path = %q, want /bio-render/creator", got)
	}
	if !h.rend.sawRenderHeader.Load() {
		t.Error("the internal marker header was not sent; the Next route refuses requests " +
			"without it, so every bio page would 404 in production")
	}
	if ip, _ := h.rend.lastVisitorIP.Load().(string); ip == "" {
		t.Error("visitor IP was not forwarded; every bio page view would be attributed to the server")
	}
	// This is why the request is proxied rather than redirected.
	if loc := w.Header().Get("Location"); loc != "" {
		t.Errorf("bio page issued a redirect to %q; the URL a creator pastes into Instagram must not change", loc)
	}
}

// A draft page is not public. Same table, same slug, different status.
func TestBioFallbackIgnoresDraft(t *testing.T) {
	h := setupBioRedirect(t)
	h.publishPage(t, "wip")
	h.pool.Exec(context.Background(), "UPDATE bio_pages SET status = 'draft' WHERE slug = 'wip'")

	w := h.get("/wip", platformHost)
	if w.Code == http.StatusOK {
		t.Fatal("a draft page was served publicly")
	}
	// Nothing owns the path, so caching the miss is correct here.
	if !h.neg.has("wip") {
		t.Error("a genuinely unowned path was not negative-cached; the 404 fast path is lost")
	}
}

// 3. The second request must work too.

func TestBioFallbackSecondRequestStillWorks(t *testing.T) {
	h := setupBioRedirect(t)
	h.publishPage(t, "repeat")

	if w := h.get("/repeat", platformHost); w.Code != http.StatusOK {
		t.Fatalf("first request: status %d, want 200", w.Code)
	}
	// The mechanism, asserted directly rather than only through its symptom.
	if h.neg.has("repeat") {
		t.Fatal("serving a bio page wrote the slug into the negative cache; every later " +
			"request will short-circuit above the bio lookup and 404 until the TTL expires")
	}

	for i := 2; i <= 4; i++ {
		w := h.get("/repeat", platformHost)
		if w.Code != http.StatusOK {
			t.Fatalf("request %d: status %d, want 200 - the page works once then breaks", i, w.Code)
		}
		if w.Header().Get("X-Trims-Bio") != "1" {
			t.Fatalf("request %d was not served as a bio page", i)
		}
	}
}

// The same trap, arrived at from the other direction: the slug was already a known miss
// before the page existed. Publishing must evict it, or the page is invisible for the
// TTL immediately after the one action meant to make it visible.
func TestBioFallbackPublishEvictsNegativeCache(t *testing.T) {
	h := setupBioRedirect(t)

	// Someone opens the URL before the page exists - the creator checking their own
	// address, or a crawler following the link they just posted.
	h.get("/soon", platformHost)
	if !h.neg.has("soon") {
		t.Fatal("CONTROL FAILED: the pre-publish miss was not cached, so this test cannot " +
			"prove eviction works")
	}

	prevHook := bio.ClearNegativeCacheFor
	bio.ClearNegativeCacheFor = func(_ context.Context, slug string) {
		h.neg.mu.Lock()
		delete(h.neg.keys, redirectCacheKey("", slug))
		h.neg.mu.Unlock()
	}
	t.Cleanup(func() { bio.ClearNegativeCacheFor = prevHook })

	h.publishPage(t, "soon")
	if err := bio.Publish(context.Background(), h.ws, h.pageID(t, "soon")); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if h.neg.has("soon") {
		t.Fatal("publishing did not evict the negative cache; the new page stays invisible for the TTL")
	}
	if w := h.get("/soon", platformHost); w.Code != http.StatusOK {
		t.Fatalf("status %d after publish, want 200", w.Code)
	}
}

func (h *bioRedirectHarness) pageID(t testing.TB, slug string) string {
	t.Helper()
	var id string
	if err := h.pool.QueryRow(context.Background(),
		`SELECT id::text FROM bio_pages WHERE slug = $1`, slug).Scan(&id); err != nil {
		t.Fatalf("page id for %q: %v", slug, err)
	}
	return id
}

// 6. A page that exists but cannot be rendered must not be negative-cached.
//
//    This is the failure the three-way FallbackOutcome exists for. A boolean
//    "served / not served" would take the not-served branch here and cache the miss,
//    so a five-second frontend hiccup would take the page down for five minutes and
//    then heal on its own.

func TestBioFallbackRenderFailureDoesNotPoisonCache(t *testing.T) {
	h := setupBioRedirect(t)
	h.publishPage(t, "fragile")
	h.rend.fail.Store(true)

	w := h.get("/fragile", platformHost)
	if w.Code == http.StatusOK {
		t.Fatal("a failing render produced a 200; a broken frontend must not be relayed as a page")
	}
	if h.neg.has("fragile") {
		t.Fatal("a render failure was negative-cached; a momentary frontend problem would " +
			"hide a live page for the whole TTL and then fix itself, which is unreproducible")
	}

	// Recovery must be immediate, not TTL-delayed.
	h.rend.fail.Store(false)
	if w := h.get("/fragile", platformHost); w.Code != http.StatusOK {
		t.Fatalf("status %d after the frontend recovered, want 200", w.Code)
	}
}

// 4. Flag off: byte-identical to life before this feature.

func TestBioFallbackKillSwitch(t *testing.T) {
	h := setupBioRedirect(t)
	h.publishPage(t, "flagged")

	// Baseline with the fallback on, so the comparison is against real behaviour rather
	// than an assumption about it.
	on := h.get("/flagged", platformHost)
	if on.Code != http.StatusOK {
		t.Fatalf("CONTROL FAILED: page not served with the flag ON (status %d), so switching "+
			"it off proves nothing", on.Code)
	}

	bio.ConfigureFallback(bio.FallbackConfig{Enabled: false, RenderOrigin: h.rend.srv.URL})
	if bio.FallbackEnabled() {
		t.Fatal("FallbackEnabled() still true with Enabled=false")
	}
	before := h.rend.count()

	off := h.get("/flagged", platformHost)
	if off.Code == http.StatusOK {
		t.Fatalf("page still served with the kill switch off (status %d)", off.Code)
	}
	if off.Header().Get("X-Trims-Bio") != "" {
		t.Error("bio marker present with the fallback disabled")
	}
	if h.rend.count() != before {
		t.Error("the render origin was called with the fallback disabled")
	}
	// With the feature off, a bio slug is just an unknown alias - including the negative
	// caching that makes repeated 404s cheap.
	if !h.neg.has("flagged") {
		t.Error("with the fallback off the miss was not negative-cached, so behaviour is NOT " +
			"identical to before the feature existed")
	}
}

// A flag set without a render origin must count as off. Enabling the flag alone would
// stop the handler negative-caching misses while still having nothing to serve, which is
// strictly worse than being switched off.
func TestBioFallbackRequiresRenderOrigin(t *testing.T) {
	setupBioRedirect(t)
	bio.ConfigureFallback(bio.FallbackConfig{Enabled: true, RenderOrigin: "   "})
	if bio.FallbackEnabled() {
		t.Fatal("fallback reported enabled with no render origin")
	}
}

// 5. Custom domains are untouched.

func TestBioFallbackCustomDomainUnaffected(t *testing.T) {
	h := setupBioRedirect(t)
	ctx := context.Background()

	const customHost = "brand.example"
	if _, err := h.pool.Exec(ctx,
		`INSERT INTO domains (domain, verified, not_found_url) VALUES ($1, TRUE, $2)`,
		customHost, "https://brand.example/oops"); err != nil {
		t.Fatalf("insert domain: %v", err)
	}
	clearDomainCache()

	// A bio page owning the same path on the platform domain.
	h.publishPage(t, "shared-name")

	w := h.get("/shared-name", customHost)
	if loc := w.Header().Get("Location"); loc != "https://brand.example/oops" {
		t.Errorf("Location = %q, want the customer's not_found_url; a custom domain must keep "+
			"its own 404 behaviour", loc)
	}
	if w.Header().Get("X-Trims-Bio") != "" {
		t.Error("a bio page was served on a customer's domain")
	}
	if n := h.rend.count(); n != 0 {
		t.Errorf("render origin called %d times for a custom-domain request; the bio fallback "+
			"is platform-only", n)
	}
}

// Two links differing only in case are two different links, so their cache entries must
// not be shared in either direction.
//
// Sits alongside TestNegativeCacheDoesNotBreakCaseSensitiveLinks below, which covers the
// negative cache. This one covers the positive cache: both share one key space, so
// folding case anywhere on the redirect path would make one of these links answer for
// the other with somebody else's destination.
func TestBioCaseVariantLinksStayIndependent(t *testing.T) {
	h := setupBioRedirect(t)
	h.insertLink(t, "promo", "https://example.com/lower", nil)
	h.insertLink(t, "PROMO", "https://example.com/upper", nil)

	for path, want := range map[string]string{"/promo": "lower", "/PROMO": "upper"} {
		w := h.get(path, platformHost)
		if loc := w.Header().Get("Location"); !strings.Contains(loc, want) {
			t.Errorf("%s -> %q, want the /%s destination; case-folding anywhere on the "+
				"redirect path would cross these two links", path, loc, want)
		}
	}
}

// A bio page on its own domain.
//
// brand.example/ is resolved by host, because the root path carries no alias to look up.
// The three cases that must stay distinct:
//
//   * a customer domain WITH a bio page          -> the page
//   * a customer domain without one              -> their 404, never TRIMS marketing
//   * the platform host                          -> the marketing site, untouched
//
// The middle case is a deliberate behaviour change: today the root of a verified customer
// domain renders the TRIMS homepage, which puts our branding on a hostname they own. The
// same reasoning already governs serveLinkNotFound for unmatched aliases.

// attachDomain marks a host as a verified domain for the workspace and attaches a page.
func (h *bioRedirectHarness) attachDomain(t *testing.T, host, slug string, notFoundURL any) {
	t.Helper()
	ctx := context.Background()
	if _, err := h.pool.Exec(ctx,
		`INSERT INTO domains (domain, verified, not_found_url) VALUES ($1, TRUE, $2)`,
		host, notFoundURL); err != nil {
		t.Fatalf("insert domain %s: %v", host, err)
	}
	if slug != "" {
		if _, err := h.pool.Exec(ctx,
			`UPDATE bio_pages SET custom_domain = $2 WHERE slug = $1`, slug, host); err != nil {
			t.Fatalf("attach domain: %v", err)
		}
	}
	clearDomainCache()
}

func TestBioCustomDomainRootServesThePage(t *testing.T) {
	h := setupBioRedirect(t)
	// The platform host, so the branch can tell "ours" from "theirs".
	prev := basePlatformHost
	basePlatformHost = platformHost
	t.Cleanup(func() { basePlatformHost = prev })

	h.publishPage(t, "ondomain")
	h.attachDomain(t, "brandpage.example", "ondomain", nil)

	w := h.get("/", "brandpage.example")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", w.Code, w.Body.String())
	}
	if w.Header().Get("X-Trims-Bio") != "1" {
		t.Error("the root of a custom domain was not served as a bio page")
	}
	if got := h.rend.lastPath(); got != "/bio-render/ondomain" {
		t.Errorf("render path = %q, want the attached page's slug", got)
	}
}

// A verified customer domain with no bio page must not get our marketing site.
func TestBioCustomDomainRootWithoutPageDoesNotServeTrimsMarketing(t *testing.T) {
	h := setupBioRedirect(t)
	prev := basePlatformHost
	basePlatformHost = platformHost
	t.Cleanup(func() { basePlatformHost = prev })

	h.attachDomain(t, "bare.example", "", "https://bare.example/welcome")

	w := h.get("/", "bare.example")
	// Their own not_found_url wins, exactly as it does for an unmatched alias.
	if loc := w.Header().Get("Location"); loc != "https://bare.example/welcome" {
		t.Errorf("Location = %q, want the customer's own not_found_url", loc)
	}
	if h.rend.count() != 0 {
		t.Error("the render origin was called for a domain with no bio page")
	}
}

// With no not_found_url configured, a neutral response rather than a TRIMS-branded one.
func TestBioCustomDomainRootNeutralWithoutNotFoundURL(t *testing.T) {
	h := setupBioRedirect(t)
	prev := basePlatformHost
	basePlatformHost = platformHost
	t.Cleanup(func() { basePlatformHost = prev })

	h.attachDomain(t, "plain.example", "", nil)

	w := h.get("/", "plain.example")
	if w.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404 on a customer domain with nothing attached", w.Code)
	}
	if strings.Contains(strings.ToLower(w.Body.String()), "trims") &&
		!strings.Contains(w.Body.String(), "Link not found") {
		t.Errorf("the response looks TRIMS-branded on a customer's own domain: %s", w.Body.String())
	}
}

// The platform host is untouched: its root still serves the app shell.
func TestPlatformRootIsUnaffectedByCustomDomainHandling(t *testing.T) {
	h := setupBioRedirect(t)
	prev := basePlatformHost
	basePlatformHost = platformHost
	t.Cleanup(func() { basePlatformHost = prev })

	h.publishPage(t, "ondomain2")
	h.attachDomain(t, "other.example", "ondomain2", nil)

	w := h.get("/", platformHost)
	if w.Header().Get("X-Trims-Bio") != "" {
		t.Error("the platform root was served as a bio page")
	}
	if w.Code != http.StatusOK {
		t.Errorf("platform root status = %d, want 200 from the app shell", w.Code)
	}
	if h.rend.count() != 0 {
		t.Error("the render origin was called for the platform root")
	}
}

// An unrecognised host is left alone entirely. Somebody pointing DNS at us without adding
// the domain must keep getting today's behaviour rather than a 404.
func TestUnknownHostRootFallsThroughToTheAppShell(t *testing.T) {
	h := setupBioRedirect(t)
	prev := basePlatformHost
	basePlatformHost = platformHost
	t.Cleanup(func() { basePlatformHost = prev })

	w := h.get("/", "never-registered.example")
	if w.Code != http.StatusOK {
		t.Errorf("status = %d for an unregistered host, want the app shell", w.Code)
	}
	if h.rend.count() != 0 {
		t.Error("the render origin was called for an unregistered host")
	}
}

// With the kill switch off, a custom domain root behaves as it did before this feature.
func TestBioCustomDomainRootRespectsTheKillSwitch(t *testing.T) {
	h := setupBioRedirect(t)
	prev := basePlatformHost
	basePlatformHost = platformHost
	t.Cleanup(func() { basePlatformHost = prev })

	h.publishPage(t, "switched")
	h.attachDomain(t, "switch.example", "switched", nil)

	// It serves with the flag on.
	if w := h.get("/", "switch.example"); w.Header().Get("X-Trims-Bio") != "1" {
		t.Fatalf("CONTROL FAILED: the page was not served with the fallback on (status %d)", w.Code)
	}

	bio.ConfigureFallback(bio.FallbackConfig{Enabled: false, RenderOrigin: h.rend.srv.URL})
	before := h.rend.count()

	w := h.get("/", "switch.example")
	if w.Header().Get("X-Trims-Bio") != "" {
		t.Error("a bio page was served with the fallback disabled")
	}
	if h.rend.count() != before {
		t.Error("the render origin was called with the fallback disabled")
	}
}

// Slug shapes that must never reach the database.
//
// This branch runs on every 404 of a single-segment path, which on a public host means
// a continuous stream of bot probes.

func TestBioFallbackRejectsUnslugLikePathsWithoutQuerying(t *testing.T) {
	setupBioRedirect(t)
	// Shape rejections only. Mixed case is not one of them: a page stored as "john"
	// answers /John, and app.negativeCacheable is what keeps that from
	// poisoning the negative cache.
	for _, s := range []string{"", "   ", strings.Repeat("a", bio.SlugMaxLen+1)} {
		if _, err := bio.ResolveSlug(context.Background(), s); err == nil {
			t.Errorf("ResolveSlug(%q) returned a page", s)
		} else if !strings.Contains(err.Error(), "no published bio page") {
			t.Errorf("ResolveSlug(%q) error = %v, want ErrNoBioPage so the caller still caches the miss", s, err)
		}
	}
}

// Short-link latency.
//
// Recorded, not asserted. A wall-clock threshold in a test suite is flaky by
// construction, it fails on a loaded laptop and passes on a fast one, and a flaky
// performance test gets deleted or skipped within a month, at which point there is no
// check at all.
//
// The real guarantee is structural and is asserted elsewhere:
// TestBioFallbackShortLinkWins proves the render origin is called zero times on a
// successful redirect, and the fallback is invoked only inside the pgx.ErrNoRows branch,
// so a resolved link executes none of this code. These benchmarks exist to produce a
// number for the deploy record:
//
//   go test . -run XXX -bench BenchmarkRedirect -benchtime 200x
//
// Run both and compare. Any difference beyond noise means the fallback leaked out of the
// miss branch.

func BenchmarkRedirectHitFallbackOn(b *testing.B)  { benchRedirectHit(b, true) }
func BenchmarkRedirectHitFallbackOff(b *testing.B) { benchRedirectHit(b, false) }

func benchRedirectHit(b *testing.B, fallbackOn bool) {
	h := setupBioRedirect(b)
	h.insertLink(b, "bench", "https://example.com/dest", nil)
	bio.ConfigureFallback(bio.FallbackConfig{Enabled: fallbackOn, RenderOrigin: h.rend.srv.URL, RenderPath: "/bio-render"})

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.get("/bench", platformHost)
	}
}

// Case sensitivity between the two namespaces.
//
// Short-link aliases are case-sensitive (mixed-case charset, `WHERE alias = $1`). Bio
// slugs are case-insensitive (stored lower, `lower(slug) = $1`). The negative cache sits
// between them keyed on the case-exact alias, and the disagreement is what made
// trims.app/John 404 for the cache TTL after trims.app/john went live.
//
// Lower-casing the cache key would be a worse bug, and
// TestNegativeCacheDoesNotBreakCaseSensitiveLinks is the test that would catch it. It is
// written to fail loudly against that implementation rather than only documenting why it
// was rejected.

// A page published at "john" must answer /John, on the first and every later request,
// with no five-minute hole.
func TestBioFallbackMixedCaseSlugResolvesRepeatedly(t *testing.T) {
	h := setupBioRedirect(t)

	// A pre-publish probe in mixed case, the spelling publish-time eviction cannot
	// predict, must not poison the cache.
	if w := h.get("/John", platformHost); w.Code == http.StatusOK {
		t.Fatal("CONTROL FAILED: /John served a page before one existed")
	}
	if h.neg.has("John") {
		t.Fatal("a mixed-case alias that could name a bio page was negative-cached; " +
			"publishing evicts only the lower-case spelling, so /John would 404 until the TTL expired")
	}

	h.publishPage(t, "john")

	for i := 1; i <= 3; i++ {
		w := h.get("/John", platformHost)
		if w.Code != http.StatusOK {
			t.Fatalf("request %d for /John: status %d, want 200 - the page is live at /john "+
				"and the address people actually print is capitalised", i, w.Code)
		}
		if w.Header().Get("X-Trims-Bio") != "1" {
			t.Fatalf("request %d for /John was not served as a bio page", i)
		}
	}
	// And the canonical spelling still works.
	if w := h.get("/john", platformHost); w.Code != http.StatusOK {
		t.Fatalf("/john: status %d, want 200", w.Code)
	}
}

// The control for the rejected fix. A live, lower-case link must survive any number of
// mixed-case probes at its path.
//
// Lower-casing the negative-cache key would make this fail: the probe of /ABC writes a
// miss under "abc" and the real link at /abc then 404s for the whole TTL. A visitor
// typing the wrong case, or any bot, could take down someone's link.
func TestNegativeCacheDoesNotBreakCaseSensitiveLinks(t *testing.T) {
	h := setupBioRedirect(t)
	h.insertLink(t, "abc", "https://example.com/live-link", nil)

	// Prove the link works before anything is probed, so a later failure cannot be
	// blamed on the fixture.
	if w := h.get("/abc", platformHost); w.Header().Get("Location") == "" {
		t.Fatalf("CONTROL FAILED: /abc did not redirect before the probe (status %d)", w.Code)
	}

	// Somebody, or something, asks for the wrong case. This is a genuine 404: the
	// alias lookup is exact.
	if w := h.get("/ABC", platformHost); w.Code == http.StatusMovedPermanently {
		t.Fatal("/ABC redirected; alias lookup is case-sensitive and must not match 'abc'")
	}

	// The live link must be untouched.
	w := h.get("/abc", platformHost)
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "live-link") {
		t.Fatalf("/abc no longer redirects to its destination after /ABC was probed "+
			"(Location=%q, status=%d). The negative cache has been keyed case-insensitively, "+
			"which lets one mistyped request take a working link offline for the whole TTL.",
			loc, w.Code)
	}
	if h.neg.has("abc") {
		t.Error("a miss on /ABC was recorded against the key for /abc; those are different paths")
	}
}

// The narrowness of the exemption matters as much as the exemption. A lower-case miss
// (the overwhelming majority of 404 traffic, and every spelling publish can evict) must
// still be cached, or the 404 fast path is gone.
func TestNegativeCacheStillCachesLowercaseMisses(t *testing.T) {
	h := setupBioRedirect(t)

	h.get("/definitely-not-a-page", platformHost)
	if !h.neg.has("definitely-not-a-page") {
		t.Error("a lower-case miss was not negative-cached; the exemption is too broad and " +
			"every repeated 404 now costs a database lookup")
	}

	// Not slug-shaped, so no bio page could ever answer it. Cached even though it is
	// mixed case, because there is nothing to hide.
	h.get("/Not.A.Slug", platformHost)
	if !h.neg.has("Not.A.Slug") {
		t.Error("a mixed-case alias that cannot name a bio page was not cached; the " +
			"exemption should only cover paths a bio page could legitimately claim")
	}
}

// Unit-level table for the same decision, so a future change to the rule is legible
// without reading through HTTP plumbing.
func TestNegativeCacheableRule(t *testing.T) {
	setupBioRedirect(t) // installs the fallback config (enabled, platform origin)

	cases := []struct {
		name       string
		domainHost string
		domainID   string
		alias      string
		wantOK     bool
	}{
		{"lower-case platform alias", "", "", "creator", true},
		{"mixed-case slug-shaped platform alias", "", "", "Creator", false},
		{"mixed-case but too short to be a slug", "", "", "Ab", true},
		{"mixed-case but not slug-shaped", "", "", "Wp.Admin", true},
		// A custom domain has its own namespace and no bio pages in it, so nothing can
		// be hidden and the fast path is kept in full.
		{"mixed-case on a custom domain", "brand.example", "d1", "Creator", true},
	}
	for _, c := range cases {
		key, ok := negativeCacheable(c.domainHost, c.domainID, c.alias)
		if ok != c.wantOK {
			t.Errorf("%s: cacheable = %v, want %v", c.name, ok, c.wantOK)
		}
		if ok && key != redirectCacheKey(c.domainHost, c.alias) {
			t.Errorf("%s: key = %q, want the case-exact key %q - the positive and negative "+
				"caches share this key space and must agree",
				c.name, key, redirectCacheKey(c.domainHost, c.alias))
		}
	}

	// With the fallback off, nothing is exempt: behaviour is identical to before the bio
	// feature existed.
	bio.ConfigureFallback(bio.FallbackConfig{})
	if _, ok := negativeCacheable("", "", "Creator"); !ok {
		t.Error("with the bio fallback disabled every miss must be cacheable, including mixed case")
	}
}
