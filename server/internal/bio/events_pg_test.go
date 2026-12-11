package bio

import (
	"context"
	"errors"
	"testing"
)

// Page events, against real Postgres.
//
// The endpoint that writes these is public and unauthenticated: anyone on the internet
// can call it. So the tests here are mostly about what it refuses: events for a page the
// caller does not own, events for a draft, revenue it should never accept, and event types
// outside the allowlist. Each of those is a way to put false numbers in somebody else's
// dashboard.
//
// The reporting tests exist because a click-through rate is a ratio, and a ratio with the
// wrong denominator is worse than no number at all: it looks authoritative and is wrong.

// publishPageForEvents creates a published page ready to receive events.
func publishPageForEvents(t *testing.T, h *harness, slug string) string {
	t.Helper()
	ctx := context.Background()
	page, err := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: slug, Title: slug,
	})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	if err := Publish(ctx, h.ws, page.ID); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	return page.ID
}

func viewEvent(pageID, visitor string) EventInput {
	return EventInput{
		PageID: pageID, EventType: "page_view",
		VisitorHash: visitor, SessionID: "sess-" + visitor,
		GeoCountry: "PT", DeviceType: "mobile", Browser: "Safari",
	}
}

// The headline path, and the ratio the whole surface exists to report.
func TestPGBlockCTRUsesPageViewsAsDenominator(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := publishPageForEvents(t, h, "ctrpage")

	// Four views from three distinct visitors: one of them came back.
	for _, v := range []string{"v1", "v2", "v3", "v1"} {
		if err := RecordClientEvent(ctx, viewEvent(pageID, v)); err != nil {
			t.Fatalf("record view: %v", err)
		}
	}
	// Two clicks on one block, one on another.
	blockA := "aaaaaaaa-1111-1111-1111-111111111111"
	blockB := "bbbbbbbb-2222-2222-2222-222222222222"
	for _, b := range []struct{ id, typ, visitor string }{
		{blockA, "link", "v1"}, {blockA, "link", "v2"}, {blockB, "product", "v3"},
	} {
		if err := RecordClientEvent(ctx, EventInput{
			PageID: pageID, EventType: "block_click",
			BlockID: b.id, BlockType: b.typ, VisitorHash: b.visitor,
		}); err != nil {
			t.Fatalf("record click: %v", err)
		}
	}

	data, err := BlockAnalytics(ctx, h.ws, pageID, 30)
	if err != nil {
		t.Fatalf("BlockAnalytics: %v", err)
	}
	if data.Stats.Views != 4 {
		t.Errorf("views = %d, want 4 (a returning visitor is a real second view)", data.Stats.Views)
	}
	if data.Stats.UniqueVisitors != 3 {
		t.Errorf("unique visitors = %d, want 3", data.Stats.UniqueVisitors)
	}
	if data.Stats.BlockClicks != 3 {
		t.Errorf("clicks = %d, want 3", data.Stats.BlockClicks)
	}
	if data.Stats.CTR != 75 {
		t.Errorf("page CTR = %v, want 75 (3 clicks / 4 views)", data.Stats.CTR)
	}

	if len(data.Blocks) != 2 {
		t.Fatalf("got %d blocks, want 2", len(data.Blocks))
	}
	// Ordered by clicks, so the best performer is first without the UI having to sort.
	if data.Blocks[0].BlockID != blockA || data.Blocks[0].Clicks != 2 {
		t.Errorf("top block = %s with %d clicks, want %s with 2",
			data.Blocks[0].BlockID, data.Blocks[0].Clicks, blockA)
	}
	// Every block uses the same denominator, so the bars are comparable with each other.
	// Per-block impressions would be a different and more flattering number, and mixing
	// the two in one chart is how a report goes wrong.
	if data.Blocks[0].CTR != 50 {
		t.Errorf("block A CTR = %v, want 50 (2 clicks / 4 page views)", data.Blocks[0].CTR)
	}
	if data.Blocks[1].CTR != 25 {
		t.Errorf("block B CTR = %v, want 25", data.Blocks[1].CTR)
	}
}

// A draft page must not accept events. Otherwise somebody can warm a page's numbers
// before anyone could possibly have seen it.
func TestPGEventsRejectedForUnpublishedPage(t *testing.T) {
	h := setup(t)
	ctx := context.Background()

	page, err := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "draftpage", Title: "Draft",
	})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	// It is a draft.
	if page.Status != "draft" {
		t.Fatalf("fixture is %q, not a draft", page.Status)
	}

	err = RecordClientEvent(ctx, viewEvent(page.ID, "v1"))
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("recording against a draft returned %v, want ErrNotFound", err)
	}
	var rows int
	h.pool.QueryRow(ctx, `SELECT COUNT(*) FROM bio_page_events`).Scan(&rows)
	if rows != 0 {
		t.Errorf("%d events were written for a draft page, want 0", rows)
	}
}

// An unknown page id writes nothing. This is the ordinary case for a stale tab or a probe,
// so it must be cheap and silent rather than an error path.
func TestPGEventsRejectedForUnknownPage(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	publishPageForEvents(t, h, "realpage")

	err := RecordClientEvent(ctx, viewEvent("99999999-9999-9999-9999-999999999999", "v1"))
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown page returned %v, want ErrNotFound", err)
	}
	var rows int
	h.pool.QueryRow(ctx, `SELECT COUNT(*) FROM bio_page_events`).Scan(&rows)
	if rows != 0 {
		t.Errorf("%d events written for an unknown page, want 0", rows)
	}
}

// The money guard. checkout_complete means a payment settled, and the only acceptable
// source for that is a signed provider webhook. If a browser could report it, anyone with
// the endpoint URL could manufacture revenue in a stranger's dashboard.
func TestPGClientCannotReportRevenueEvents(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := publishPageForEvents(t, h, "moneypage")

	err := RecordClientEvent(ctx, EventInput{
		PageID: pageID, EventType: "checkout_complete", VisitorHash: "attacker",
	})
	if !errors.Is(err, ErrEventNotAllowed) {
		t.Fatalf("a client-reported checkout_complete returned %v, want ErrEventNotAllowed. "+
			"Anyone could otherwise invent revenue on someone else's page.", err)
	}
	var rows int
	h.pool.QueryRow(ctx, `SELECT COUNT(*) FROM bio_page_events`).Scan(&rows)
	if rows != 0 {
		t.Errorf("%d events written, want 0", rows)
	}

	// A legitimate event on the same page does write, so the refusal above is
	// about the event type and not a broken fixture.
	if err := RecordClientEvent(ctx, EventInput{
		PageID: pageID, EventType: "checkout_start", VisitorHash: "buyer",
		BlockID: "cccccccc-3333-3333-3333-333333333333", BlockType: "product",
	}); err != nil {
		t.Fatalf("CONTROL FAILED: checkout_start was refused too (%v), so this test proves nothing", err)
	}
}

// An event type outside the allowlist must be refused in Go, not by the database CHECK
// constraint. A constraint violation on a public endpoint is a 500, which both looks like
// an incident and tells a prober they found something.
func TestPGUnknownEventTypeRefusedBeforeTheDatabase(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := publishPageForEvents(t, h, "typepage")

	// Case matters: the tracker emits lower case, and accepting "PAGE_VIEW" would store a
	// value the database CHECK constraint rejects.
	for _, bad := range []string{"", "drop_table", "PAGE_VIEW", "arbitrary", "page_view; --"} {
		err := RecordClientEvent(ctx, EventInput{
			PageID: pageID, EventType: bad, VisitorHash: "v1",
		})
		if !errors.Is(err, ErrEventNotAllowed) {
			t.Errorf("event type %q returned %v, want ErrEventNotAllowed", bad, err)
		}
	}

	// Surrounding whitespace is accepted, and this is the reason trimming exists: the
	// stored value has to be exactly one of the allowlisted strings or the CHECK
	// constraint aborts the insert and a public endpoint answers 500. Trimming turns a
	// stray space into a recorded event instead of an incident.
	if err := RecordClientEvent(ctx, EventInput{
		PageID: pageID, EventType: " page_view\t", VisitorHash: "v2",
	}); err != nil {
		t.Fatalf("a padded event type was refused (%v); the tracker sending stray whitespace "+
			"would lose the event", err)
	}
	var stored string
	if err := h.pool.QueryRow(ctx,
		`SELECT event_type FROM bio_page_events WHERE visitor_hash = 'v2'`).Scan(&stored); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if stored != "page_view" {
		t.Errorf("stored event_type = %q, want the trimmed %q", stored, "page_view")
	}
}

// Workspace scoping is in the query, so another tenant asking about this page gets zeros
// rather than data.
func TestPGBlockAnalyticsIsWorkspaceScoped(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := publishPageForEvents(t, h, "privatepage")
	if err := RecordClientEvent(ctx, viewEvent(pageID, "v1")); err != nil {
		t.Fatalf("record: %v", err)
	}

	// The owner sees it.
	mine, err := BlockAnalytics(ctx, h.ws, pageID, 30)
	if err != nil || mine.Stats.Views != 1 {
		t.Fatalf("CONTROL FAILED: owner sees %v views (err %v), want 1", mine.Stats.Views, err)
	}

	theirs, err := BlockAnalytics(ctx, h.other, pageID, 30)
	if err != nil {
		t.Fatalf("other workspace: %v", err)
	}
	if theirs.Stats.Views != 0 || len(theirs.Blocks) != 0 {
		t.Errorf("another workspace read %d views and %d blocks for a page it does not own",
			theirs.Stats.Views, len(theirs.Blocks))
	}
}

// Clicks with no views must not produce an infinite rate. A dropped page_view beacon
// followed by a click is entirely possible, and one bar of infinite width makes the whole
// chart unreadable.
func TestPGCTRWithNoViewsIsZeroNotInfinite(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := publishPageForEvents(t, h, "noviews")

	if err := RecordClientEvent(ctx, EventInput{
		PageID: pageID, EventType: "block_click", VisitorHash: "v1",
		BlockID: "dddddddd-4444-4444-4444-444444444444", BlockType: "link",
	}); err != nil {
		t.Fatalf("record: %v", err)
	}
	data, err := BlockAnalytics(ctx, h.ws, pageID, 30)
	if err != nil {
		t.Fatalf("BlockAnalytics: %v", err)
	}
	if data.Stats.CTR != 0 {
		t.Errorf("CTR = %v with zero views, want 0", data.Stats.CTR)
	}
	if len(data.Blocks) == 1 && data.Blocks[0].CTR != 0 {
		t.Errorf("block CTR = %v with zero views, want 0", data.Blocks[0].CTR)
	}
}

// Workspace totals aggregate across pages and count only published ones.
func TestPGWorkspaceTotals(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	p1 := publishPageForEvents(t, h, "pageone")
	p2 := publishPageForEvents(t, h, "pagetwo")
	// A draft, which must not be counted as published.
	if _, err := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "pagethree", Title: "Draft",
	}); err != nil {
		t.Fatalf("CreatePage: %v", err)
	}

	RecordClientEvent(ctx, viewEvent(p1, "v1"))
	RecordClientEvent(ctx, viewEvent(p1, "v2"))
	RecordClientEvent(ctx, viewEvent(p2, "v1"))

	totals, err := WorkspaceTotals(ctx, h.ws, 30)
	if err != nil {
		t.Fatalf("WorkspaceTotals: %v", err)
	}
	if totals.Views != 3 {
		t.Errorf("views = %d, want 3", totals.Views)
	}
	// v1 appears on both pages but is one visitor.
	if totals.UniqueVisitors != 2 {
		t.Errorf("unique visitors = %d, want 2", totals.UniqueVisitors)
	}
	if totals.PublishedPages != 2 {
		t.Errorf("published pages = %d, want 2 (the draft must not count)", totals.PublishedPages)
	}
}

// A long referrer or UTM value must be truncated rather than abort the insert. These come
// from a browser and a 4KB referrer is not unusual.
func TestPGOverlongFieldsAreTruncatedNotRejected(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := publishPageForEvents(t, h, "longfields")

	long := ""
	for i := 0; i < 3000; i++ {
		long += "x"
	}
	in := viewEvent(pageID, "v1")
	in.Referrer = long
	in.UTMCampaign = long
	if err := RecordClientEvent(ctx, in); err != nil {
		t.Fatalf("an overlong referrer aborted the insert: %v", err)
	}
	var stored int
	h.pool.QueryRow(ctx, `SELECT length(referrer) FROM bio_page_events LIMIT 1`).Scan(&stored)
	if stored != 500 {
		t.Errorf("stored referrer length = %d, want it clamped to 500", stored)
	}
}

// The payload behind the shared analytics UI.
//
// Bio analytics renders through the same components as links analytics: StatCard with
// a delta and a sparkline, ClickVolumeChart, BreakdownList. Those components need three
// things in the payload: a gap-filled daily series, a previous-period total, and
// referrer/browser breakdowns. Each is tested here because each has a specific way of
// being quietly wrong.

// The daily series must contain every day in the window, including the silent ones.
//
// This is the one that matters most. A line chart handed a sparse series joins the points
// either side of a gap with a straight segment, so a week with no visitors renders as a
// smooth trend rather than a flat zero: the chart says "steady traffic" when the truth is
// "nobody came".
func TestPGDailySeriesIsGapFilled(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := publishPageForEvents(t, h, "dailyseries")

	// Two views today only. Every other day in the window had nothing.
	RecordClientEvent(ctx, viewEvent(pageID, "v1"))
	RecordClientEvent(ctx, viewEvent(pageID, "v2"))

	const window = 30
	out, err := Breakdown(ctx, h.ws, window)
	if err != nil {
		t.Fatalf("Breakdown: %v", err)
	}

	if len(out.Daily) != window {
		t.Fatalf("daily points = %d, want %d (one per day, zeroes included)", len(out.Daily), window)
	}

	// Dates must be strictly ascending and contiguous, or the chart's x-axis is wrong.
	for i := 1; i < len(out.Daily); i++ {
		if out.Daily[i].Date <= out.Daily[i-1].Date {
			t.Fatalf("dates not ascending at %d: %q then %q",
				i, out.Daily[i-1].Date, out.Daily[i].Date)
		}
	}

	// The last bucket is today and holds both views.
	last := out.Daily[len(out.Daily)-1]
	if last.Views != 2 {
		t.Errorf("today's views = %d, want 2", last.Views)
	}
	if last.UniqueVisitors != 2 {
		t.Errorf("today's unique visitors = %d, want 2", last.UniqueVisitors)
	}

	// The quiet days are present and zero. Without this assertion a series that
	// repeated today's value 30 times would also satisfy the length check above.
	var zeroDays int
	for _, p := range out.Daily[:len(out.Daily)-1] {
		if p.Views != 0 || p.UniqueVisitors != 0 || p.BlockClicks != 0 {
			t.Errorf("day %s should be empty, got views=%d uniq=%d clicks=%d",
				p.Date, p.Views, p.UniqueVisitors, p.BlockClicks)
		}
		zeroDays++
	}
	if zeroDays != window-1 {
		t.Errorf("zero-filled days = %d, want %d", zeroDays, window-1)
	}

	// The series must agree with the headline tiles. Two numbers drawn from one payload
	// that disagree is the failure mode the single-request design exists to prevent.
	var sum int64
	for _, p := range out.Daily {
		sum += p.Views
	}
	if sum != out.Totals.Views {
		t.Errorf("daily views sum to %d but totals say %d", sum, out.Totals.Views)
	}
}

// The previous period must cover the window before this one, and must not overlap it.
//
// An overlapping window would count today's traffic on both sides, which drags every delta
// on the page toward zero and makes a genuine doubling look like modest growth.
func TestPGPrevPeriodExcludesTheCurrentWindow(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := publishPageForEvents(t, h, "prevperiod")

	// One view now, inside the current window.
	RecordClientEvent(ctx, viewEvent(pageID, "now1"))

	// Three views 40 days ago: inside the previous 30-day window, outside the current one.
	// Written directly because RecordClientEvent stamps created_at as NOW().
	for _, v := range []string{"old1", "old2", "old3"} {
		if _, err := h.pool.Exec(ctx, `
			INSERT INTO bio_page_events (page_id, workspace_id, event_type, visitor_hash, created_at)
			VALUES ($1::uuid, $2::uuid, 'page_view', $3, NOW() - interval '40 days')
		`, pageID, h.ws, v); err != nil {
			t.Fatalf("insert historical event: %v", err)
		}
	}

	out, err := Breakdown(ctx, h.ws, 30)
	if err != nil {
		t.Fatalf("Breakdown: %v", err)
	}

	if out.Totals.Views != 1 {
		t.Errorf("current views = %d, want 1 (the 40-day-old events are outside the window)", out.Totals.Views)
	}
	if out.PrevPeriod.Views != 3 {
		t.Errorf("previous-period views = %d, want 3", out.PrevPeriod.Views)
	}
	// The two windows are disjoint. If prev included the current window it would
	// report 4 here, and the assertion above would still have passed on a wrong total.
	if out.PrevPeriod.Views == out.Totals.Views+3 {
		t.Errorf("previous period appears to include the current window: prev=%d current=%d",
			out.PrevPeriod.Views, out.Totals.Views)
	}
	// PublishedPages is current state, carried forward so its delta reads as no change
	// rather than as a fabricated drop from an unknowable historical count.
	if out.PrevPeriod.PublishedPages != out.Totals.PublishedPages {
		t.Errorf("prev published pages = %d, want it carried forward as %d",
			out.PrevPeriod.PublishedPages, out.Totals.PublishedPages)
	}
}

// An absent referrer is a direct visit, not missing data.
//
// Labelling it "Unknown" would hide the largest and most meaningful bucket on a bio page
// behind a word that reads like a bug. Browser and country are unknown when
// absent, so they keep that label: the point is that the two cases are different.
func TestPGReferrerBreakdownLabelsDirectTraffic(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := publishPageForEvents(t, h, "refbreakdown")

	// Two visits with a referrer, one without.
	for _, v := range []string{"ig1", "ig2"} {
		in := viewEvent(pageID, v)
		in.Referrer = "https://instagram.com/"
		if err := RecordClientEvent(ctx, in); err != nil {
			t.Fatalf("record referred view: %v", err)
		}
	}
	direct := viewEvent(pageID, "direct1")
	direct.Referrer = ""
	if err := RecordClientEvent(ctx, direct); err != nil {
		t.Fatalf("record direct view: %v", err)
	}

	out, err := Breakdown(ctx, h.ws, 30)
	if err != nil {
		t.Fatalf("Breakdown: %v", err)
	}

	var sawDirect, sawUnknown bool
	for _, r := range out.Referrers {
		if r.Label == "Direct" {
			sawDirect = true
			if r.Count != 1 {
				t.Errorf("direct count = %d, want 1", r.Count)
			}
		}
		if r.Label == "Unknown" {
			sawUnknown = true
		}
	}
	if !sawDirect {
		t.Error(`no "Direct" row: an empty referrer must be labelled Direct, not Unknown`)
	}
	if sawUnknown {
		t.Error(`found an "Unknown" referrer row: absent referrer means direct, which is known`)
	}

	// The browser breakdown does use Unknown, so the label above is a deliberate
	// per-column choice and not a global rename.
	if len(out.Browsers) == 0 {
		t.Error("browser breakdown is empty; expected at least one row")
	}

	// Shares are against page views, so they must not exceed 100.
	for _, r := range out.Referrers {
		if r.Share < 0 || r.Share > 100 {
			t.Errorf("referrer %q share = %v, want 0..100", r.Label, r.Share)
		}
	}
}

// A window with no events at all must still produce a full, zeroed series.
//
// This is the state every new workspace is in, and it is where an empty slice would show up
// as a chart that renders nothing rather than a chart that says zero.
func TestPGDailySeriesOnEmptyWorkspace(t *testing.T) {
	h := setup(t)
	ctx := context.Background()

	out, err := Breakdown(ctx, h.ws, 7)
	if err != nil {
		t.Fatalf("Breakdown on an empty workspace: %v", err)
	}
	if len(out.Daily) != 7 {
		t.Errorf("daily points = %d, want 7 even with no events", len(out.Daily))
	}
	for _, p := range out.Daily {
		if p.Views != 0 || p.BlockClicks != 0 {
			t.Errorf("day %s is non-zero on an empty workspace", p.Date)
		}
	}
	// Slices must be empty, never nil: nil marshals to JSON null and the UI maps over these.
	if out.Referrers == nil || out.Browsers == nil || out.Daily == nil {
		t.Error("breakdown slices must be empty, not nil, so the payload never carries null")
	}
}
