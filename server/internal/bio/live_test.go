package bio

import (
	"context"
	"testing"
)

// The live "best performer" slot.
//
// These tests exercise the resolution logic without a database, by passing a ranking map
// directly. The database part is one GROUP BY and is covered by the integration suite; the
// part worth testing in isolation is the decision, which candidate wins, what happens
// with no data at all, and the two properties that stop the feature from showing wrong data:
//
//   * a slot with no evidence must not claim to be showing the best performer
//   * a slot must never rank a candidate by clicks the slot itself generated, or the first
//     winner is the permanent winner and the comparison is decorative

func linkSection(id, title, url, short string) Section {
	s := Section{
		ID: id, Type: "link", Visible: true,
		Props: map[string]any{"title": title, "url": url},
	}
	s.TrimsShortURL = short
	return s
}

func liveSection(id string, props map[string]any) Section {
	if props == nil {
		props = map[string]any{}
	}
	return Section{ID: id, Type: "live_best_performer", Visible: true, Props: props}
}

func resolveWith(schema *PageSchema, ranking map[string]int64) {
	candidates := linkCandidates(schema)
	for i := range schema.Sections {
		if schema.Sections[i].Type == "live_best_performer" {
			resolveBestPerformer(&schema.Sections[i], candidates, ranking)
		}
	}
}

func TestLiveBestPerformerPicksTheMostClickedLink(t *testing.T) {
	schema := &PageSchema{Sections: []Section{
		liveSection("live", nil),
		linkSection("a", "Book a call", "https://cal.example/x", "https://trims.app/aaa"),
		linkSection("b", "Read the newsletter", "https://news.example", "https://trims.app/bbb"),
		linkSection("c", "Buy the course", "https://shop.example", "https://trims.app/ccc"),
	}}
	resolveWith(schema, map[string]int64{"a": 12, "b": 40, "c": 3})

	live := schema.Sections[0]
	if got := live.StringProp(propResolvedTitle); got != "Read the newsletter" {
		t.Errorf("promoted %q, expected the most-clicked link", got)
	}
	// The tracked url, not the raw destination. Promoting the bare URL would make the one
	// slot designed around click data the only block that generates none.
	if got := live.StringProp(propResolvedURL); got != "https://trims.app/bbb" {
		t.Errorf("promoted url %q, expected the tracked short link", got)
	}
	if got := live.StringProp(propResolvedFrom); got != "clicks" {
		t.Errorf("resolvedFrom is %q, expected clicks; the badge would understate real data", got)
	}
}

// With no clicks recorded, the slot must fall back to page order and must stop claiming the
// result is the best performer. A page published an hour ago has no evidence for that.
func TestLiveBestPerformerWithNoDataDoesNotClaimEvidence(t *testing.T) {
	schema := &PageSchema{Sections: []Section{
		liveSection("live", nil),
		linkSection("a", "First link", "https://a.example", "https://trims.app/aaa"),
		linkSection("b", "Second link", "https://b.example", "https://trims.app/bbb"),
	}}
	resolveWith(schema, map[string]int64{})

	live := schema.Sections[0]
	if got := live.StringProp(propResolvedTitle); got != "First link" {
		t.Errorf("fell back to %q, expected the first link in page order", got)
	}
	if got := live.StringProp(propResolvedFrom); got != "order" {
		t.Errorf("resolvedFrom is %q with zero clicks recorded; the page would badge an "+
			"arbitrary link as its top performer", got)
	}
}

// A tie must resolve the same way on every request. A slot that promotes a different link
// each time looks broken to the creator and defeats any caching in front of the page.
func TestLiveBestPerformerIsDeterministicOnATie(t *testing.T) {
	build := func() *PageSchema {
		return &PageSchema{Sections: []Section{
			liveSection("live", nil),
			linkSection("a", "Alpha", "https://a.example", "https://trims.app/aaa"),
			linkSection("b", "Beta", "https://b.example", "https://trims.app/bbb"),
			linkSection("c", "Gamma", "https://c.example", "https://trims.app/ccc"),
		}}
	}
	ranking := map[string]int64{"a": 9, "b": 9, "c": 9}

	first := ""
	for i := 0; i < 50; i++ {
		s := build()
		resolveWith(s, ranking)
		got := s.Sections[0].StringProp(propResolvedTitle)
		if i == 0 {
			first = got
			continue
		}
		if got != first {
			t.Fatalf("a tie resolved to %q on iteration %d after %q on the first; Go "+
				"randomises map iteration, so the winner must not be read out of a map order", got, i, first)
		}
	}
	if first != "Alpha" {
		t.Errorf("a tie went to %q; it should go to whichever is higher up the page, which is "+
			"the only ordering the creator can see and control", first)
	}
}

func TestLiveBestPerformerRespectsCandidateRestriction(t *testing.T) {
	schema := &PageSchema{Sections: []Section{
		liveSection("live", map[string]any{
			"candidateBlockIds": []any{"a", "c"},
		}),
		linkSection("a", "Alpha", "https://a.example", "https://trims.app/aaa"),
		linkSection("b", "Beta", "https://b.example", "https://trims.app/bbb"),
		linkSection("c", "Gamma", "https://c.example", "https://trims.app/ccc"),
	}}
	// b is the most clicked overall but is not in the pool.
	resolveWith(schema, map[string]int64{"a": 5, "b": 900, "c": 20})

	if got := schema.Sections[0].StringProp(propResolvedTitle); got != "Gamma" {
		t.Errorf("promoted %q; the restriction to [a, c] was not applied", got)
	}
}

// An id in candidateBlockIds that no longer exists must not break the block. A creator who
// deletes a link should not be left with a dead slot.
func TestLiveBestPerformerIgnoresStaleCandidateIds(t *testing.T) {
	schema := &PageSchema{Sections: []Section{
		liveSection("live", map[string]any{
			"candidateBlockIds": []any{"deleted-long-ago"},
		}),
		linkSection("a", "Alpha", "https://a.example", "https://trims.app/aaa"),
	}}
	resolveWith(schema, map[string]int64{"a": 4})

	if got := schema.Sections[0].StringProp(propResolvedTitle); got != "Alpha" {
		t.Errorf("a stale candidate id left the block unresolved (%q); it should fall back to "+
			"the links that do exist", got)
	}
}

// Nothing to promote means nothing rendered, not a half-filled slot.
func TestLiveBestPerformerWithNoLinksResolvesToNothing(t *testing.T) {
	schema := &PageSchema{Sections: []Section{
		liveSection("live", nil),
		{ID: "t", Type: "text", Visible: true, Props: map[string]any{"content": "hello"}},
	}}
	resolveWith(schema, map[string]int64{})

	if got := schema.Sections[0].StringProp(propResolvedURL); got != "" {
		t.Errorf("resolved to %q on a page with no links", got)
	}
}

// Two live blocks must not resolve to each other.
func TestLiveBlocksAreNotCandidatesForEachOther(t *testing.T) {
	schema := &PageSchema{Sections: []Section{
		liveSection("live1", nil),
		liveSection("live2", nil),
		linkSection("a", "Alpha", "https://a.example", "https://trims.app/aaa"),
	}}
	resolveWith(schema, map[string]int64{"a": 1})

	for _, i := range []int{0, 1} {
		if got := schema.Sections[i].StringProp(propResolvedTitle); got != "Alpha" {
			t.Errorf("live block %d resolved to %q; a live block must only ever promote a real link", i, got)
		}
	}
}

// The candidate pool is built from urlProp, so every URL-bearing block type is eligible,
// not just "link". A creator whose only destination is a product block must still get a
// working slot.
func TestLiveBestPerformerConsidersEveryURLBearingBlock(t *testing.T) {
	product := Section{
		ID: "p", Type: "product", Visible: true,
		Props: map[string]any{"name": "The course", "checkoutUrl": "https://shop.example/c"},
	}
	product.TrimsShortURL = "https://trims.app/ppp"

	schema := &PageSchema{Sections: []Section{liveSection("live", nil), product}}
	resolveWith(schema, map[string]int64{"p": 3})

	if got := schema.Sections[0].StringProp(propResolvedTitle); got != "The course" {
		t.Errorf("a product block was not eligible: resolved to %q", got)
	}
}

// A title on the block overrides the winning link's own label, per the spec.
func TestLiveBestPerformerTitleOverride(t *testing.T) {
	schema := &PageSchema{Sections: []Section{
		liveSection("live", map[string]any{"title": "Most popular right now"}),
		linkSection("a", "Book a call", "https://a.example", "https://trims.app/aaa"),
	}}
	resolveWith(schema, map[string]int64{"a": 7})

	if got := schema.Sections[0].StringProp(propResolvedTitle); got != "Most popular right now" {
		t.Errorf("the block's own title did not override the link's label: %q", got)
	}
}

// Validation and cost

func TestLivePerformerValidation(t *testing.T) {
	ok := DefaultSchema("Test")
	ok.Sections = append(ok.Sections,
		linkSection("a", "Alpha", "https://a.example", ""),
		liveSection("live", map[string]any{"metric": "clicks", "windowDays": float64(30)}),
	)
	if err := ok.Validate(currentPhase); err != nil {
		t.Fatalf("a valid live block was rejected: %v", err)
	}

	bad := map[string]map[string]any{
		// Offered by the spec, refused here: see validateLivePerformer. A block ranking by
		// a metric that is zero for every candidate falls back to page order and still
		// calls the result "best performing".
		"revenue metric":      {"metric": "revenue"},
		"conversions metric":  {"metric": "conversions"},
		"invented metric":     {"metric": "vibes"},
		"window off the list": {"windowDays": float64(90)},
		"window not a number": {"windowDays": "seven"},
	}
	for name, props := range bad {
		p := DefaultSchema("Test")
		p.Sections = append(p.Sections, liveSection("live", props))
		if err := p.Validate(currentPhase); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Resolved props are server-derived. A stored page must never be able to supply its own,
// because they are what the renderer puts in an href.
func TestValidateStripsServerResolvedProps(t *testing.T) {
	p := DefaultSchema("Test")
	p.Sections = append(p.Sections, liveSection("live", map[string]any{
		propResolvedURL:   "javascript:alert(1)",
		propResolvedTitle: "Injected",
		propResolvedFrom:  "clicks",
	}))
	if err := p.Validate(currentPhase); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	for _, k := range []string{propResolvedURL, propResolvedTitle, propResolvedFrom} {
		if v, present := p.Sections[1].Props[k]; present {
			t.Errorf("%s survived validation as %v; a hand-crafted schema could put its own "+
				"value in the slot's href", k, v)
		}
	}
}

// The overwhelming majority of pages have no live block, and every published page passes
// through the resolver. It must cost nothing when there is nothing to do, otherwise this
// feature adds an aggregate query to every bio page view in the product.
func TestResolveLiveBlocksIsFreeOnOrdinaryPages(t *testing.T) {
	plain := DefaultSchema("Test")
	plain.Sections = append(plain.Sections, linkSection("a", "Alpha", "https://a.example", ""))
	if HasLiveBlocks(&plain) {
		t.Fatal("HasLiveBlocks reported true for a page with no live block")
	}
	// db.Pool is nil in unit tests, so reaching the query would surface as an error rather
	// than a hang. Nothing happens at all, which is the point.
	ResolveLiveBlocks(context.Background(), "00000000-0000-0000-0000-000000000000", &plain, VisitorContext{})

	withLive := DefaultSchema("Test")
	withLive.Sections = append(withLive.Sections, liveSection("live", nil))
	if !HasLiveBlocks(&withLive) {
		t.Error("HasLiveBlocks did not detect a live block, so resolution would be skipped " +
			"and the slot would always render empty")
	}
}

// A live block must not be given a short link of its own: its href comes from a block that
// already has one, and minting a second would split that destination's clicks across two
// rows and make every report on it wrong.
func TestLiveBlockIsNotShortened(t *testing.T) {
	if got := BlockURLProp("live_best_performer"); got != "" {
		t.Errorf("live_best_performer registers urlProp %q", got)
	}
	if BlockURLProp("link") == "" {
		t.Fatal("BlockURLProp is broken, so the assertion above proves nothing")
	}
}
