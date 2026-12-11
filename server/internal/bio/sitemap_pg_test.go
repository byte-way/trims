package bio

import (
	"context"
	"testing"

	"github.com/byte-way/trims/server/internal/saas"
)

// The sitemap feed.
//
// Backs an unauthenticated route, so what it must not return matters more than what it
// does: a draft slug in a sitemap invites a crawler to index a page nobody has finished,
// and a deleted one produces a 404 in Search Console that the creator cannot explain.

func TestPGPublishedSlugsOnlyIncludesReachablePages(t *testing.T) {
	h := setup(t)
	ctx := context.Background()

	// Published, and therefore reachable.
	live := publishPageForEvents(t, h, "livepage")

	// A draft.
	if _, err := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "draftpage", Title: "Draft",
	}); err != nil {
		t.Fatalf("CreatePage draft: %v", err)
	}

	// Published then soft-deleted. This is the case that produces a 404 in a crawler's
	// report if it leaks, because the slug was live at some point.
	gone := publishPageForEvents(t, h, "gonepage")
	if err := DeletePage(ctx, h.ws, gone); err != nil {
		t.Fatalf("DeletePage: %v", err)
	}

	// Published then taken offline again.
	off := publishPageForEvents(t, h, "offpage")
	if err := Unpublish(ctx, h.ws, off); err != nil {
		t.Fatalf("Unpublish: %v", err)
	}

	entries, err := PublishedSlugs(ctx, 0)
	if err != nil {
		t.Fatalf("PublishedSlugs: %v", err)
	}

	got := map[string]bool{}
	for _, e := range entries {
		got[e.Slug] = true
		if e.LastModified.IsZero() {
			t.Errorf("%s has a zero lastModified, which serialises as a useless <lastmod>", e.Slug)
		}
	}

	// The one reachable page is present, so the exclusions below are
	// meaningful rather than a broken query returning nothing.
	if !got["livepage"] {
		t.Fatalf("CONTROL FAILED: the published page is missing, got %v", got)
	}
	_ = live

	for _, excluded := range []string{"draftpage", "gonepage", "offpage"} {
		if got[excluded] {
			t.Errorf("%q is in the sitemap but is not publicly reachable", excluded)
		}
	}
	if len(entries) != 1 {
		t.Errorf("sitemap has %d entries, want exactly the 1 reachable page", len(entries))
	}
}

// A page whose published pointer is missing renders nothing, so listing it would ask a
// crawler to index an error.
func TestPGPublishedSlugsRequiresAVersionPointer(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := publishPageForEvents(t, h, "pointerless")

	// Control.
	if entries, _ := PublishedSlugs(ctx, 0); len(entries) != 1 {
		t.Fatalf("CONTROL FAILED: expected the page to be listed first, got %d", len(entries))
	}

	// status stays 'published' while the pointer goes, which is the inconsistent state
	// the query has to defend against.
	if _, err := h.pool.Exec(ctx,
		`UPDATE bio_pages SET published_version_id = NULL WHERE id = $1::uuid`, pageID); err != nil {
		t.Fatalf("clear pointer: %v", err)
	}

	entries, err := PublishedSlugs(ctx, 0)
	if err != nil {
		t.Fatalf("PublishedSlugs: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("a page with no published version is in the sitemap: %v", entries)
	}
}

// The limit is honoured and clamped, because this route has no auth and an unbounded scan
// is the failure mode.
func TestPGPublishedSlugsClampsLimit(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	// Four pages exceeds Pro's page quota, which the harness installs by default. The
	// sitemap's limit clamping has nothing to do with billing, so the plan is lifted for
	// this test rather than the assertion being weakened to fit the quota.
	SetPlanResolver(func(context.Context, string) saas.Plan { return saas.PlanForName("advanced") })
	for i := 0; i < 4; i++ {
		publishPageForEvents(t, h, "clamp"+string(rune('a'+i)))
	}

	two, err := PublishedSlugs(ctx, 2)
	if err != nil {
		t.Fatalf("PublishedSlugs(2): %v", err)
	}
	if len(two) != 2 {
		t.Errorf("limit 2 returned %d entries", len(two))
	}

	// Zero and negative mean "the default cap", not "no rows".
	for _, l := range []int{0, -1, 999999} {
		all, err := PublishedSlugs(ctx, l)
		if err != nil {
			t.Fatalf("PublishedSlugs(%d): %v", l, err)
		}
		if len(all) != 4 {
			t.Errorf("limit %d returned %d entries, want all 4", l, len(all))
		}
	}
}
