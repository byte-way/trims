package bio

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
)

// CRUD + versioning against real Postgres.
//
// These exist because the first version of the schema-save call passed
// (workspaceID, userID, pageID) where (workspaceID, pageID, userID) was expected. All
// three are strings, so it compiled and vetted cleanly and would have failed only in
// production, as an ownership check that matched nothing. Compiling is not verification.
//
// Run: set TRIMS_TEST_DATABASE_URL to a LOCAL Postgres DSN.

type harness struct {
	pool    *pgxpool.Pool
	restore *pgxpool.Pool
	ws      string
	user    string
	other   string // a second workspace, for isolation checks
}

func setup(t *testing.T) *harness {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TRIMS_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TRIMS_TEST_DATABASE_URL unset — bio CRUD is UNVERIFIED in this run")
	}
	ctx := context.Background()
	schema := fmt.Sprintf("bio_svc_test_%d", time.Now().UnixNano())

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

	stubs := `
		CREATE TABLE workspaces (id UUID PRIMARY KEY, deleted_at TIMESTAMPTZ);
		CREATE TABLE users (id UUID PRIMARY KEY);
		CREATE TABLE links (id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			alias TEXT, domain_id UUID, deleted_at TIMESTAMPTZ);
		-- Custom domains are verified once, for short links, and bio pages reuse that
		-- record rather than adding a second ownership check. Only the columns the bio
		-- ownership subquery reads.
		CREATE TABLE domains (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID,
			domain TEXT NOT NULL,
			verified BOOLEAN NOT NULL DEFAULT FALSE,
			deleted_at TIMESTAMPTZ);
	`
	if _, err := ddl.Exec(ctx, stubs); err != nil {
		t.Fatalf("stubs: %v", err)
	}
	// 070 adds the enrolment and send-ledger tables the email engine cannot run without.
	// Applied here rather than in a separate harness so every test sees one consistent schema.
	for _, f := range []string{
		"066_bio_pages.sql", "067_bio_slug_namespace.sql", "070_bio_email_engine.sql",
	} {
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

	h := &harness{pool: pool, restore: db.Pool}
	db.Pool = pool

	h.ws = "11111111-1111-1111-1111-111111111111"
	h.other = "22222222-2222-2222-2222-222222222222"
	h.user = "33333333-3333-3333-3333-333333333333"
	for _, id := range []string{h.ws, h.other} {
		pool.Exec(ctx, "INSERT INTO workspaces (id) VALUES ($1::uuid)", id)
	}
	pool.Exec(ctx, "INSERT INTO users (id) VALUES ($1::uuid)", h.user)

	// Real config, and the reserved-word checker the service depends on.
	Configure(Config{Enabled: true, PublicOrigin: "https://trims.app"})
	SetReservedAliasChecker(func(s string) bool {
		return s == "login" || s == "bio" || s == "pricing"
	})

	// Plan resolution is stubbed to Pro.
	//
	// The stub schema above has no workspaces.owner_id and no subscriptions table (those
	// belong to billing, not to this package) so real resolution falls back to Free and
	// every test that creates a second page fails on the page quota. Pro is the tier these
	// tests are exercising the product at.
	//
	// The quota logic itself is covered without a database in entitlements_test.go, so
	// stubbing it here removes noise rather than coverage.
	SetPlanResolver(func(context.Context, string) saas.Plan { return saas.PlanForName("pro") })

	t.Cleanup(func() {
		SetPlanResolver(nil)
		db.Pool = h.restore
		pool.Close()
		c, err := pgx.ConnectConfig(context.Background(), ddlCfg)
		if err == nil {
			c.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
			c.Close(context.Background())
		}
	})
	return h
}

// The full happy path, which is also what proves the argument order is right: a save
// followed by a read must return what was saved, for the page it was saved to.
func TestPGCreateSaveAndPublish(t *testing.T) {
	h := setup(t)
	ctx := context.Background()

	page, err := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "MyPage", Title: "My Page",
	})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	// Slugs are stored lowercase: trims.app/MyPage and /mypage are the same path.
	if page.Slug != "mypage" {
		t.Errorf("slug = %q, want lowercased 'mypage'", page.Slug)
	}
	if page.Status != "draft" {
		t.Errorf("new page status = %q, want draft — publishing must be deliberate", page.Status)
	}
	if page.PublicURL != "https://trims.app/mypage" {
		t.Errorf("publicUrl = %q", page.PublicURL)
	}
	if page.CurrentVersionID == "" {
		t.Error("a new page must point at its first version")
	}
	if page.HasUnpublishedChanges {
		t.Error("a freshly created page has no pending changes")
	}

	// The default schema must be valid and start with a profile block.
	schema, _, err := GetSchema(ctx, h.ws, page.ID)
	if err != nil {
		t.Fatalf("GetSchema: %v", err)
	}
	if len(schema.Sections) == 0 || schema.Sections[0].Type != "profile" {
		t.Errorf("default schema should lead with a profile block, got %+v", schema.Sections)
	}
	// Defaults must be the TRIMS palette, so an untouched page looks like TRIMS.
	if schema.Theme.Background != "#08080A" {
		t.Errorf("default background = %q, want the TRIMS --bg-base", schema.Theme.Background)
	}

	// Save an edit.
	schema.Sections = append(schema.Sections, Section{
		Type: "link", Visible: true,
		Props: map[string]any{"title": "My site", "url": "https://example.com"},
	})
	vID, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user,
		Schema: schema, Source: "manual", Summary: "added a link",
	})
	if err != nil {
		t.Fatalf("SaveSchema: %v", err)
	}
	if vID == "" {
		t.Fatal("SaveSchema returned no version id")
	}

	// Read back: the edit must be there, on this page.
	after, _, err := GetSchema(ctx, h.ws, page.ID)
	if err != nil {
		t.Fatalf("GetSchema after save: %v", err)
	}
	if len(after.Sections) != 2 {
		t.Fatalf("expected 2 sections after save, got %d", len(after.Sections))
	}
	if after.Sections[1].StringProp("url") != "https://example.com" {
		t.Errorf("saved link url missing: %+v", after.Sections[1].Props)
	}
	// Validation must have assigned an id to the section that lacked one, or every
	// later edit operation (which addresses sections by id) would fail.
	if after.Sections[1].ID == "" {
		t.Error("section without an id should have been assigned one")
	}

	// Publish.
	if err := Publish(ctx, h.ws, page.ID); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	pub, err := GetPage(ctx, h.ws, page.ID)
	if err != nil {
		t.Fatalf("GetPage: %v", err)
	}
	if pub.Status != "published" || pub.PublishedAt == nil {
		t.Errorf("page not published: status=%q publishedAt=%v", pub.Status, pub.PublishedAt)
	}

	// The public read must now find it.
	if _, err := GetPublicPage(ctx, "mypage", VisitorContext{}); err != nil {
		t.Errorf("published page should be publicly readable: %v", err)
	}
}

// A draft must never be publicly reachable. This is the check that stops someone's
// half-built page being indexed.
func TestPGDraftIsNotPublic(t *testing.T) {
	h := setup(t)
	ctx := context.Background()

	page, err := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "draftpage", Title: "Draft",
	})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	if _, err := GetPublicPage(ctx, "draftpage", VisitorContext{}); err == nil {
		t.Fatal("an unpublished page was publicly readable")
	}

	// After publishing it must be readable, proving the test is not just
	// failing for an unrelated reason.
	if err := Publish(ctx, h.ws, page.ID); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if _, err := GetPublicPage(ctx, "draftpage", VisitorContext{}); err != nil {
		t.Errorf("published page not readable: %v", err)
	}

	// Unpublishing must take it back offline.
	if err := Unpublish(ctx, h.ws, page.ID); err != nil {
		t.Fatalf("Unpublish: %v", err)
	}
	if _, err := GetPublicPage(ctx, "draftpage", VisitorContext{}); err == nil {
		t.Error("unpublished page is still publicly readable")
	}
}

// One workspace must never see or touch another's pages.
func TestPGWorkspaceIsolation(t *testing.T) {
	h := setup(t)
	ctx := context.Background()

	page, err := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "mine", Title: "Mine",
	})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}

	if _, err := GetPage(ctx, h.other, page.ID); err == nil {
		t.Error("another workspace could read the page")
	}
	if _, _, err := GetSchema(ctx, h.other, page.ID); err == nil {
		t.Error("another workspace could read the schema")
	}
	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.other, PageID: page.ID, UserID: h.user,
		Schema: ptrSchema(DefaultSchema("hijack")),
	}); err == nil {
		t.Error("another workspace could overwrite the schema")
	}
	if err := DeletePage(ctx, h.other, page.ID); err == nil {
		t.Error("another workspace could delete the page")
	}
	if err := Publish(ctx, h.other, page.ID); err == nil {
		t.Error("another workspace could publish the page")
	}

	// The owner still can.
	if err := Publish(ctx, h.ws, page.ID); err != nil {
		t.Errorf("owner could not publish: %v", err)
	}
	list, err := ListPages(ctx, h.other)
	if err != nil {
		t.Fatalf("ListPages: %v", err)
	}
	if len(list) != 0 {
		t.Errorf("other workspace sees %d pages, want 0", len(list))
	}
}

// Versions are append-only, and a revert copies forward rather than rewinding, so
// history stays answerable after a revert.
func TestPGVersioningAndRevert(t *testing.T) {
	h := setup(t)
	ctx := context.Background()

	page, err := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "versioned", Title: "V",
	})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	v1 := page.CurrentVersionID

	s, _, _ := GetSchema(ctx, h.ws, page.ID)
	s.Meta.Title = "Second"
	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user, Schema: s,
	}); err != nil {
		t.Fatalf("save v2: %v", err)
	}

	versions, err := ListVersions(ctx, h.ws, page.ID, 50)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 2 {
		t.Fatalf("expected 2 versions, got %d", len(versions))
	}
	// Newest first, and exactly one marked current.
	if versions[0].VersionNumber != 2 || versions[1].VersionNumber != 1 {
		t.Errorf("versions not newest-first: %d then %d",
			versions[0].VersionNumber, versions[1].VersionNumber)
	}
	currents := 0
	for _, v := range versions {
		if v.IsCurrent {
			currents++
		}
	}
	if currents != 1 {
		t.Errorf("exactly one version must be current, got %d", currents)
	}

	// Revert to v1 must create v3, not move back to v1.
	if _, err := Revert(ctx, h.ws, page.ID, v1, h.user); err != nil {
		t.Fatalf("Revert: %v", err)
	}
	versions, _ = ListVersions(ctx, h.ws, page.ID, 50)
	if len(versions) != 3 {
		t.Fatalf("revert should append a version, got %d total", len(versions))
	}
	if versions[0].VersionNumber != 3 {
		t.Errorf("newest version = %d, want 3", versions[0].VersionNumber)
	}
	// And the content must be v1's.
	after, _, _ := GetSchema(ctx, h.ws, page.ID)
	if after.Meta.Title == "Second" {
		t.Error("revert did not restore the earlier schema")
	}
}

// Slug rules and both namespaces.
func TestPGSlugRulesAndAvailability(t *testing.T) {
	h := setup(t)
	ctx := context.Background()

	// Reserved words are refused.
	if _, err := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "login",
	}); err == nil {
		t.Error("a reserved word was accepted as a slug")
	}
	// Too short / bad charset.
	for _, bad := range []string{"ab", "has space", "has.dot", strings.Repeat("x", 51)} {
		if _, err := CreatePage(ctx, CreatePageInput{
			WorkspaceID: h.ws, UserID: h.user, Slug: bad,
		}); err == nil {
			t.Errorf("invalid slug %q was accepted", bad)
		}
	}

	// A slug colliding with a live platform link must be refused by the DB trigger and
	// surface as ErrSlugTaken, not a 500.
	h.pool.Exec(ctx, "INSERT INTO links (alias, domain_id) VALUES ('takenbylink', NULL)")
	_, err := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "takenbylink",
	})
	if err == nil {
		t.Fatal("slug colliding with a short link was accepted")
	}
	if !strings.Contains(err.Error(), "already in use") {
		t.Errorf("collision should report ErrSlugTaken, got: %v", err)
	}

	// SlugAvailable must agree, and explain which surface holds it.
	ok, reason, err := SlugAvailable(ctx, "takenbylink")
	if err != nil {
		t.Fatalf("SlugAvailable: %v", err)
	}
	if ok || !strings.Contains(reason, "short link") {
		t.Errorf("expected unavailable-due-to-link, got ok=%v reason=%q", ok, reason)
	}

	// A clean slug is available and usable.
	ok, _, _ = SlugAvailable(ctx, "definitely-free")
	if !ok {
		t.Error("a clean slug should be available")
	}
	if _, err := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "definitely-free",
	}); err != nil {
		t.Errorf("clean slug rejected: %v", err)
	}

	// Deleting frees the address again.
	p, _ := CreatePage(ctx, CreatePageInput{WorkspaceID: h.ws, UserID: h.user, Slug: "recycle-me"})
	if err := DeletePage(ctx, h.ws, p.ID); err != nil {
		t.Fatalf("DeletePage: %v", err)
	}
	if ok, _, _ := SlugAvailable(ctx, "recycle-me"); !ok {
		t.Error("a deleted page must free its address")
	}
}

// HasUnpublishedChanges drives the Publish button, so it must be accurate.
//
// Saves move only the draft pointer and publishing moves the public one (migration 066),
// so after a save the flag must be true until the page is published again.
func TestPGHasUnpublishedChanges(t *testing.T) {
	h := setup(t)
	ctx := context.Background()

	page, _ := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "pending", Title: "P",
	})
	if page.HasUnpublishedChanges {
		t.Error("a page that has never been published has nothing pending")
	}

	if err := Publish(ctx, h.ws, page.ID); err != nil {
		t.Fatalf("publish: %v", err)
	}
	live, _ := GetPage(ctx, h.ws, page.ID)
	if live.HasUnpublishedChanges {
		t.Error("immediately after publishing, the editor and the public are in step")
	}
	if live.PublishedVersionID == "" || live.PublishedVersionID != live.CurrentVersionID {
		t.Fatalf("publish must point published_version_id at the current version "+
			"(current=%q published=%q)", live.CurrentVersionID, live.PublishedVersionID)
	}

	s, _, _ := GetSchema(ctx, h.ws, page.ID)
	s.Meta.Description = "changed"
	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user, Schema: s,
	}); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, _ := GetPage(ctx, h.ws, page.ID)
	if !got.HasUnpublishedChanges {
		t.Error("an edit to a live page is pending until it is published")
	}
	if got.CurrentVersionID == got.PublishedVersionID {
		t.Error("a save moved the published pointer; only Publish may do that")
	}
}

// The reason the two pointers exist: a draft edit to a live page must not reach visitors.
func TestPGDraftEditsAreNotPublicUntilPublished(t *testing.T) {
	h := setup(t)
	ctx := context.Background()

	page, _ := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "in-progress", Title: "Original",
	})
	if err := Publish(ctx, h.ws, page.ID); err != nil {
		t.Fatalf("publish: %v", err)
	}

	// The published page is readable and says what was published.
	before, err := GetPublicPage(ctx, "in-progress", VisitorContext{})
	if err != nil {
		t.Fatalf("CONTROL FAILED: published page is not publicly readable: %v", err)
	}
	if before.Schema.Meta.Title != "Original" {
		t.Fatalf("CONTROL FAILED: published title = %q, want Original", before.Schema.Meta.Title)
	}

	s, _, _ := GetSchema(ctx, h.ws, page.ID)
	s.Meta.Title = "Half-finished draft"
	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user, Schema: s, Source: "autosave",
	}); err != nil {
		t.Fatalf("save: %v", err)
	}

	during, err := GetPublicPage(ctx, "in-progress", VisitorContext{})
	if err != nil {
		t.Fatalf("public read after a draft save: %v", err)
	}
	if during.Schema.Meta.Title != "Original" {
		t.Fatalf("the public page changed to %q on a draft save. Editing a live page "+
			"would happen in front of an audience, mid-sentence.", during.Schema.Meta.Title)
	}

	if err := Publish(ctx, h.ws, page.ID); err != nil {
		t.Fatalf("republish: %v", err)
	}
	after, _ := GetPublicPage(ctx, "in-progress", VisitorContext{})
	if after.Schema.Meta.Title != "Half-finished draft" {
		t.Fatalf("after publishing, the public page is still %q; publish did not move the pointer",
			after.Schema.Meta.Title)
	}
}

// Autosaves fold into one another. Explicit saves do not.
func TestPGAutosaveCoalescesButManualSavesDoNot(t *testing.T) {
	h := setup(t)
	ctx := context.Background()

	page, _ := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "typing", Title: "T",
	})
	base, _ := ListVersions(ctx, h.ws, page.ID, 100)
	startCount := len(base)

	// Five autosaves, as continuous editing produces.
	for i := 0; i < 5; i++ {
		s, _, _ := GetSchema(ctx, h.ws, page.ID)
		s.Meta.Description = fmt.Sprintf("keystroke %d", i)
		if _, err := SaveSchema(ctx, SaveSchemaInput{
			WorkspaceID: h.ws, PageID: page.ID, UserID: h.user,
			Schema: s, Source: "autosave", Coalesce: true,
		}); err != nil {
			t.Fatalf("autosave %d: %v", i, err)
		}
	}

	vs, _ := ListVersions(ctx, h.ws, page.ID, 100)
	if got := len(vs) - startCount; got != 1 {
		t.Errorf("five autosaves produced %d new versions, want 1. An unreadable history "+
			"is the same as no history.", got)
	}
	// Coalescing must not lose the newest content.
	cur, _, _ := GetSchema(ctx, h.ws, page.ID)
	if cur.Meta.Description != "keystroke 4" {
		t.Errorf("current schema description = %q, want the last autosave", cur.Meta.Description)
	}

	// An explicit save is a checkpoint and gets its own row.
	s, _, _ := GetSchema(ctx, h.ws, page.ID)
	s.Meta.Description = "explicit"
	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user, Schema: s, Source: "manual",
	}); err != nil {
		t.Fatalf("manual save: %v", err)
	}
	vs2, _ := ListVersions(ctx, h.ws, page.ID, 100)
	if len(vs2) != len(vs)+1 {
		t.Errorf("a manual save added %d versions, want 1", len(vs2)-len(vs))
	}

	// And an autosave after a checkpoint must not overwrite the checkpoint.
	s2, _, _ := GetSchema(ctx, h.ws, page.ID)
	s2.Meta.Description = "after checkpoint"
	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user,
		Schema: s2, Source: "autosave", Coalesce: true,
	}); err != nil {
		t.Fatalf("autosave after checkpoint: %v", err)
	}
	vs3, _ := ListVersions(ctx, h.ws, page.ID, 100)
	if len(vs3) != len(vs2)+1 {
		t.Errorf("an autosave following a manual save added %d versions, want 1 - it "+
			"overwrote a checkpoint somebody deliberately created", len(vs3)-len(vs2))
	}
}

// A published version is never rewritten, even by a coalescing autosave. This is the one
// case where coalescing would be visible to the public.
func TestPGCoalesceNeverRewritesThePublishedVersion(t *testing.T) {
	h := setup(t)
	ctx := context.Background()

	page, _ := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "guarded", Title: "Live",
	})
	// Make the current version an autosave, then publish it. Now the version that would
	// be eligible for coalescing is also the one being served.
	s, _, _ := GetSchema(ctx, h.ws, page.ID)
	s.Meta.Title = "Live"
	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user,
		Schema: s, Source: "autosave", Coalesce: true,
	}); err != nil {
		t.Fatalf("seed autosave: %v", err)
	}
	if err := Publish(ctx, h.ws, page.ID); err != nil {
		t.Fatalf("publish: %v", err)
	}
	beforeVersions, _ := ListVersions(ctx, h.ws, page.ID, 100)

	s2, _, _ := GetSchema(ctx, h.ws, page.ID)
	s2.Meta.Title = "Draft edit"
	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user,
		Schema: s2, Source: "autosave", Coalesce: true,
	}); err != nil {
		t.Fatalf("autosave over published: %v", err)
	}

	afterVersions, _ := ListVersions(ctx, h.ws, page.ID, 100)
	if len(afterVersions) != len(beforeVersions)+1 {
		t.Errorf("an autosave coalesced into the PUBLISHED version (versions %d -> %d); "+
			"the live page would have changed mid-edit", len(beforeVersions), len(afterVersions))
	}
	pub, err := GetPublicPage(ctx, "guarded", VisitorContext{})
	if err != nil {
		t.Fatalf("public read: %v", err)
	}
	if pub.Schema.Meta.Title != "Live" {
		t.Errorf("public page title = %q, want Live - the published version was rewritten", pub.Schema.Meta.Title)
	}
}

// Invalid schema must be refused with actionable detail, never stored.
func TestPGInvalidSchemaRejected(t *testing.T) {
	h := setup(t)
	ctx := context.Background()

	page, _ := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "validate-me", Title: "V",
	})

	bad := DefaultSchema("V")
	bad.Sections = append(bad.Sections, Section{
		Type: "link", Visible: true,
		// javascript: in an href executes. This must never be stored.
		Props: map[string]any{"title": "x", "url": "javascript:alert(1)"},
	})
	_, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user, Schema: &bad,
	})
	if err == nil {
		t.Fatal("a javascript: url was accepted into a link block")
	}
	var invalid *ErrInvalidSchema
	if !asInvalid(err, &invalid) {
		t.Fatalf("expected a schema validation error, got %T: %v", err, err)
	}
	if len(invalid.Errors) == 0 || !strings.Contains(invalid.Errors[0].Path, "sections[") {
		t.Errorf("error should point at the offending section, got %+v", invalid.Errors)
	}

	// An unknown block type is refused too.
	bad2 := DefaultSchema("V")
	bad2.Sections = append(bad2.Sections, Section{Type: "not_a_real_block", Visible: true})
	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user, Schema: &bad2,
	}); err == nil {
		t.Error("an unknown block type was accepted")
	}

	// A later-phase block is refused while its renderer does not exist.
	bad3 := DefaultSchema("V")
	bad3.Sections = append(bad3.Sections, Section{Type: "ab_test", Visible: true})
	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user, Schema: &bad3,
	}); err == nil {
		t.Error("a Phase 5 block was accepted in a Phase 1 build")
	}

	// The stored schema must be untouched by all of that.
	after, _, _ := GetSchema(ctx, h.ws, page.ID)
	if len(after.Sections) != 1 {
		t.Errorf("rejected saves must not modify the stored page, got %d sections", len(after.Sections))
	}
}

func ptrSchema(s PageSchema) *PageSchema { return &s }

func asInvalid(err error, target **ErrInvalidSchema) bool {
	for err != nil {
		if v, ok := err.(*ErrInvalidSchema); ok {
			*target = v
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// Automatic TRIMS short links for bio destinations.
//
// This is the feature that makes building link-in-bio inside TRIMS worth doing, so the
// tests cover the properties that make it useful rather than just "a link was created":
//
//   * every destination gets its own link, including entries inside grids and icon rows
//   * an unchanged URL does no database work, because the editor autosaves constantly
//   * changing a destination retargets the existing link instead of minting a new code,
//     since the old short URL may already be printed somewhere
//   * a provisioning failure never fails the save

// fakeProvisioner records what it was asked for.
type fakeProvisioner struct {
	calls  []EnsureLinkInput
	nextID int
	fail   bool
}

func (f *fakeProvisioner) install(t *testing.T) {
	t.Helper()
	SetLinkProvisioner(func(_ context.Context, in EnsureLinkInput) (EnsureLinkResult, error) {
		f.calls = append(f.calls, in)
		if f.fail {
			return EnsureLinkResult{}, errors.New("link service unavailable")
		}
		// Retarget keeps the id, matching the real implementation's contract.
		if in.ExistingLinkID != "" {
			return EnsureLinkResult{
				LinkID:   in.ExistingLinkID,
				ShortURL: "https://trims.app/keep" + in.ExistingLinkID,
			}, nil
		}
		f.nextID++
		id := fmt.Sprintf("link-%d", f.nextID)
		return EnsureLinkResult{LinkID: id, ShortURL: "https://trims.app/s" + id}, nil
	})
	t.Cleanup(func() { SetLinkProvisioner(nil) })
}

func TestPGLinkBlocksGetShortLinks(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	f := &fakeProvisioner{}
	f.install(t)

	page, _ := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "instrumented", Title: "I",
	})

	s, _, _ := GetSchema(ctx, h.ws, page.ID)
	s.Sections = append(s.Sections,
		Section{Type: "link", Visible: true, Props: map[string]any{
			"title": "My shop", "url": "https://example.com/shop",
		}},
		// mailto: is a valid destination but must not be shortened: a redirect hop loses
		// the one-tap behaviour a phone gives that scheme and measures nothing.
		Section{Type: "link", Visible: true, Props: map[string]any{
			"title": "Email me", "url": "mailto:hi@example.com",
		}},
		Section{Type: "link_grid", Visible: true, Props: map[string]any{
			"links": []any{
				map[string]any{"title": "A", "url": "https://example.com/a"},
				map[string]any{"title": "B", "url": "https://example.com/b"},
			},
		}},
	)
	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user, Schema: s,
	}); err != nil {
		t.Fatalf("save: %v", err)
	}

	// Three http destinations, one mailto that must be skipped.
	if len(f.calls) != 3 {
		t.Fatalf("provisioner called %d times, want 3 (two grid tiles plus one link, and "+
			"NOT the mailto)", len(f.calls))
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c.URL, "mailto:") {
			t.Error("a mailto: destination was sent for shortening")
		}
		if c.WorkspaceID != h.ws {
			t.Errorf("provisioned into workspace %q, want %q", c.WorkspaceID, h.ws)
		}
		if c.PageSlug != "instrumented" {
			t.Errorf("page slug = %q, want the page's slug so the Links list is readable", c.PageSlug)
		}
	}

	stored, _, err := GetSchema(ctx, h.ws, page.ID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	link := findSection(stored, "link")
	if link == nil || link.TrimsShortURL == "" {
		t.Fatal("the link block was stored without a TRIMS short URL, so the page is not instrumented")
	}
	if link.TrimsLinkURL != "https://example.com/shop" {
		t.Errorf("trimsLinkUrl = %q, want the destination it was shortened from - without it "+
			"every autosave re-provisions", link.TrimsLinkURL)
	}

	// Each grid tile carries its own link, so a six-tile grid reports six numbers.
	grid := findSection(stored, "link_grid")
	if grid == nil {
		t.Fatal("grid block missing after save")
	}
	tiles, _ := grid.Props["links"].([]any)
	if len(tiles) != 2 {
		t.Fatalf("grid has %d tiles after save, want 2", len(tiles))
	}
	seen := map[string]bool{}
	for i, raw := range tiles {
		m, _ := raw.(map[string]any)
		su, _ := m["trimsShortUrl"].(string)
		if su == "" {
			t.Errorf("grid tile %d has no short URL; its clicks would be untracked", i)
		}
		if seen[su] {
			t.Errorf("grid tiles share the short URL %q, so their clicks merge into one number", su)
		}
		seen[su] = true
	}
}

// An unchanged URL must cost nothing. The editor autosaves on a 1.2s pause, so a page with
// twenty links would otherwise write twenty rows every time the user stopped typing.
func TestPGUnchangedUrlsAreNotReprovisioned(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	f := &fakeProvisioner{}
	f.install(t)

	page, _ := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "quiet", Title: "Q",
	})
	s, _, _ := GetSchema(ctx, h.ws, page.ID)
	s.Sections = append(s.Sections, Section{
		Type: "link", Visible: true,
		Props: map[string]any{"title": "Shop", "url": "https://example.com/x"},
	})
	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user, Schema: s,
	}); err != nil {
		t.Fatalf("first save: %v", err)
	}
	if len(f.calls) != 1 {
		t.Fatalf("CONTROL FAILED: first save made %d provisioning calls, want 1", len(f.calls))
	}

	// Save again, changing something unrelated.
	s2, _, _ := GetSchema(ctx, h.ws, page.ID)
	s2.Meta.Description = "edited elsewhere"
	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user, Schema: s2,
	}); err != nil {
		t.Fatalf("second save: %v", err)
	}
	if len(f.calls) != 1 {
		t.Errorf("an unrelated edit re-provisioned links (%d calls total). Autosave would "+
			"issue a write per link on every pause.", len(f.calls))
	}
}

// Changing a destination must retarget, not replace. The short URL may be printed on
// something, and its click history is the reason it exists.
func TestPGChangingDestinationRetargetsTheSameLink(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	f := &fakeProvisioner{}
	f.install(t)

	page, _ := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "retarget", Title: "R",
	})
	s, _, _ := GetSchema(ctx, h.ws, page.ID)
	s.Sections = append(s.Sections, Section{
		Type: "link", Visible: true,
		Props: map[string]any{"title": "Latest", "url": "https://example.com/one"},
	})
	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user, Schema: s,
	}); err != nil {
		t.Fatalf("first save: %v", err)
	}
	first, _, _ := GetSchema(ctx, h.ws, page.ID)
	original := findSection(first, "link")
	if original == nil || original.TrimsLinkID == "" {
		t.Fatal("CONTROL FAILED: no link id was assigned on the first save")
	}
	originalID := original.TrimsLinkID

	// Point it somewhere else.
	second, _, _ := GetSchema(ctx, h.ws, page.ID)
	for i := range second.Sections {
		if second.Sections[i].Type == "link" {
			second.Sections[i].Props["url"] = "https://example.com/two"
		}
	}
	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user, Schema: second,
	}); err != nil {
		t.Fatalf("second save: %v", err)
	}

	if len(f.calls) != 2 {
		t.Fatalf("provisioner called %d times, want 2", len(f.calls))
	}
	if f.calls[1].ExistingLinkID != originalID {
		t.Errorf("the retarget did not pass the existing link id (got %q, want %q); a new "+
			"short code would orphan the printed URL and its click history",
			f.calls[1].ExistingLinkID, originalID)
	}
	after, _, _ := GetSchema(ctx, h.ws, page.ID)
	updated := findSection(after, "link")
	if updated == nil || updated.TrimsLinkID != originalID {
		t.Errorf("stored link id changed on a destination edit (%q -> %q)",
			originalID, updated.TrimsLinkID)
	}
	if updated.TrimsLinkURL != "https://example.com/two" {
		t.Errorf("trimsLinkUrl = %q, want the new destination", updated.TrimsLinkURL)
	}
}

// A provisioning failure must never block a save. The user came here to publish a page,
// not to generate analytics, and blockHref falls back to the raw URL so the block works.
func TestPGProvisioningFailureDoesNotBlockSave(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	f := &fakeProvisioner{fail: true}
	f.install(t)

	page, _ := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "degraded", Title: "D",
	})
	s, _, _ := GetSchema(ctx, h.ws, page.ID)
	s.Sections = append(s.Sections, Section{
		Type: "link", Visible: true,
		Props: map[string]any{"title": "Shop", "url": "https://example.com/z"},
	})
	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user, Schema: s,
	}); err != nil {
		t.Fatalf("a link-provisioning failure blocked the save: %v", err)
	}
	if len(f.calls) == 0 {
		t.Fatal("CONTROL FAILED: the provisioner was never called, so this proves nothing")
	}

	stored, _, _ := GetSchema(ctx, h.ws, page.ID)
	link := findSection(stored, "link")
	if link == nil {
		t.Fatal("the block was dropped")
	}
	if link.TrimsShortURL != "" {
		t.Error("a short URL was recorded despite provisioning failing")
	}
	if link.StringProp("url") != "https://example.com/z" {
		t.Error("the raw destination was lost, so the block would render as a dead control")
	}
}

// With no provisioner installed at all, a deployment where the feature is not wired,
// saving must still work and leave the raw URLs alone.
func TestPGNoProvisionerIsHarmless(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	SetLinkProvisioner(nil)

	page, _ := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "unwired", Title: "U",
	})
	s, _, _ := GetSchema(ctx, h.ws, page.ID)
	s.Sections = append(s.Sections, Section{
		Type: "link", Visible: true,
		Props: map[string]any{"title": "Shop", "url": "https://example.com/u"},
	})
	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user, Schema: s,
	}); err != nil {
		t.Fatalf("save without a provisioner: %v", err)
	}
	stored, _, _ := GetSchema(ctx, h.ws, page.ID)
	if link := findSection(stored, "link"); link == nil || link.StringProp("url") != "https://example.com/u" {
		t.Error("the destination did not survive a save with no provisioner")
	}
}

func findSection(s *PageSchema, blockType string) *Section {
	for i := range s.Sections {
		if s.Sections[i].Type == blockType {
			return &s.Sections[i]
		}
	}
	return nil
}
