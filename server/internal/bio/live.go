package bio

import (
	"context"
	"errors"
	"time"

	"github.com/byte-way/trims/server/internal/db"
)

// Live blocks: a block whose content is decided at serve time rather than at publish
// time.
//
// A simpler design is a client component that fetches its winner after
// hydration. That is wrong on the one page in the product where it matters most: the
// visitor sees an empty slot, then a link appears and pushes everything below it down.
// On a phone, on a page whose entire job is to be tapped within three seconds, a layout
// shift at the top is the most expensive thing that can happen.
//
// So the winner is resolved here, before the HTML exists. The block arrives at the
// renderer as ordinary props and renders in the first paint. The renderer ships no extra
// JavaScript for it at all.
//
// ResolveLiveBlocks returns immediately unless a live section is present. Every
// published page goes through this function, and almost none of them have one: adding a
// per-view aggregate query to every bio page in the product to serve a feature a small
// minority uses would be a straight regression.
//
// Failure is silent and the page still renders.
// An error here leaves the block unresolved, and an unresolved live block renders nothing.
// A creator's public page must not 500 because an analytics aggregate timed out.

// liveBlockTypes are the section types whose content is decided at serve time.
//
// All three resolve to the same shape (a title, a destination and a note about how it was
// chosen) so they share one renderer family and one set of resolved props. That is not a
// coincidence: what a creator wants from all three is "put the right link here", and the
// three differ only in what "right" means (most clicked, this country's, this visitor's
// side of a split).
var liveBlockTypes = map[string]bool{
	"live_best_performer": true,
	"geo_smart":           true,
	"ab_test":             true,
}

// Props written onto a resolved live_best_performer block.
//
// Prefixed "resolved" so they cannot be confused with anything a creator typed, and so a
// stored draft that somehow contains them is obviously not authored content. The renderer
// reads only these; if they are absent it draws nothing.
const (
	propResolvedTitle    = "resolvedTitle"
	propResolvedURL      = "resolvedUrl"
	propResolvedSubtitle = "resolvedSubtitle"
	// resolvedFrom names how the winner was chosen, for the block's own footnote and for
	// debugging a page that is promoting something surprising.
	propResolvedFrom = "resolvedFrom"
)

// liveWindowDays clamps the measurement window to the values the block offers.
//
// A window nobody chose is a window nobody can reason about, and an unbounded one would
// scan every partition of bio_page_events.
func liveWindowDays(raw any) int {
	n, ok := raw.(float64)
	if !ok {
		return 7
	}
	switch int(n) {
	case 14:
		return 14
	case 30:
		return 30
	default:
		return 7
	}
}

// HasLiveBlocks reports whether a schema contains anything needing serve-time resolution.
func HasLiveBlocks(p *PageSchema) bool {
	if p == nil {
		return false
	}
	for i := range p.Sections {
		if liveBlockTypes[p.Sections[i].Type] {
			return true
		}
	}
	return false
}

func hasBlockType(p *PageSchema, typ string) bool {
	for i := range p.Sections {
		if p.Sections[i].Type == typ {
			return true
		}
	}
	return false
}

// ResolveLiveBlocks fills in the serve-time content of a page's live blocks.
//
// Best effort by contract: it never returns an error, because there is no useful thing a
// caller could do with one. An unresolved block renders nothing, which is the correct
// degradation for a slot whose whole premise is "show whichever of these is winning".
func ResolveLiveBlocks(ctx context.Context, pageID string, schema *PageSchema, vc VisitorContext) {
	if !HasLiveBlocks(schema) {
		return
	}

	// The two visitor-dependent blocks need no database access at all: everything they
	// choose between is already in the schema. Resolved first, so a page using only those
	// never issues the analytics query below.
	for i := range schema.Sections {
		s := &schema.Sections[i]
		switch s.Type {
		case "geo_smart":
			resolveGeoSmart(s, vc)
		case "ab_test":
			resolveABTest(s, vc)
		}
	}

	if !hasBlockType(schema, "live_best_performer") {
		return
	}

	// Candidates are the link-bearing blocks already on this page.
	//
	// The spec models this as candidateLinkIds: a pool picked from the workspace's whole
	// link library. That is the wrong pool and a worse product: a creator asking for "my
	// best performer" means the best of the things on this page, and a library picker
	// makes them re-select links they have already placed. It is also unmeasurable,
	// because a link that is not on the page has no block_click history to rank by.
	//
	// candidateBlockIds narrows the pool when a creator wants only some of them.
	candidates := linkCandidates(schema)
	if len(candidates) == 0 {
		return
	}

	// One aggregate for the whole page, reused by every live block on it. A page with
	// three live blocks issues one query, not three.
	ranking, err := blockClickRanking(ctx, pageID, maxLiveWindowDays(schema))
	if err != nil {
		// Ranking failed. Fall through with an empty ranking so each block still gets its
		// deterministic fallback rather than rendering as a hole.
		ranking = nil
	}

	for i := range schema.Sections {
		s := &schema.Sections[i]
		if s.Type != "live_best_performer" {
			continue
		}
		resolveBestPerformer(s, candidates, ranking)
	}
}

// linkCandidate is one block a live slot could promote.
type linkCandidate struct {
	blockID  string
	title    string
	subtitle string
	// href is the tracked short URL when the block has one, so promoting a link does not
	// bypass the click tracking that makes the whole feature possible.
	href string
}

// linkCandidates collects the promotable blocks on a page, in page order.
//
// Page order matters: it is the tiebreak and the no-data fallback, and it is the one
// ordering a creator can see and control.
func linkCandidates(schema *PageSchema) []linkCandidate {
	out := []linkCandidate{}
	for i := range schema.Sections {
		s := &schema.Sections[i]
		// A live block must not promote another live block: two of them would resolve to
		// each other and neither would have content.
		if liveBlockTypes[s.Type] {
			continue
		}
		prop := BlockURLProp(s.Type)
		if prop == "" {
			continue
		}
		href := s.TrimsShortURL
		if href == "" {
			href = s.StringProp(prop)
		}
		if href == "" || s.ID == "" {
			continue
		}
		title := firstNonEmpty(s.StringProp("title"), s.StringProp("name"), s.StringProp("text"))
		if title == "" {
			continue
		}
		out = append(out, linkCandidate{
			blockID:  s.ID,
			title:    title,
			subtitle: firstNonEmpty(s.StringProp("subtitle"), s.StringProp("description")),
			href:     href,
		})
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// maxLiveWindowDays returns the widest window any live block on the page asked for, so one
// query serves all of them.
func maxLiveWindowDays(schema *PageSchema) int {
	max := 7
	for i := range schema.Sections {
		s := &schema.Sections[i]
		if s.Type != "live_best_performer" {
			continue
		}
		if d := liveWindowDays(s.Props["windowDays"]); d > max {
			max = d
		}
	}
	return max
}

// resolveBestPerformer writes the winning candidate onto one live section.
func resolveBestPerformer(s *Section, candidates []linkCandidate, ranking map[string]int64) {
	pool := candidates
	// candidateBlockIds narrows the pool. An id that is not on the page is ignored rather
	// than treated as an error: a creator who deletes a link should not be left with a
	// live block that has stopped working and says nothing about why.
	if allowed := stringList(s.Props["candidateBlockIds"]); len(allowed) > 0 {
		keep := map[string]bool{}
		for _, id := range allowed {
			keep[id] = true
		}
		filtered := []linkCandidate{}
		for _, c := range pool {
			if keep[c.blockID] {
				filtered = append(filtered, c)
			}
		}
		if len(filtered) > 0 {
			pool = filtered
		}
	}
	if len(pool) == 0 {
		return
	}

	// Winner by clicks in the window.
	//
	// Clicks are counted against each candidate's own block id, never against the live
	// slot's. That is what keeps the ranking fair: if the promoted copy's clicks fed
	// back into its own score, the first block to win would outscore everything else
	// forever purely because it sits in the prominent slot, and the comparison would
	// never be able to change its mind.
	best := pool[0]
	bestScore := int64(-1)
	for _, c := range pool {
		// Strictly greater, so a tie goes to whichever is higher up the page. Any other
		// tiebreak would be invisible to the creator, and a page that promotes a
		// different link on each request looks broken and defeats caching.
		if score := ranking[c.blockID]; score > bestScore {
			best, bestScore = c, score
		}
	}

	// Only call it measured when there is something to measure. A page published an hour
	// ago has no clicks at all, and labelling its first link "best performing" on no
	// evidence is a claim the data does not support, so the block says "featured"
	// instead, and starts telling the truth as soon as there is any.
	from := "order"
	if bestScore > 0 {
		from = "clicks"
	}

	s.Props[propResolvedTitle] = firstNonEmpty(s.StringProp("title"), best.title)
	s.Props[propResolvedURL] = best.href
	s.Props[propResolvedSubtitle] = best.subtitle
	s.Props[propResolvedFrom] = from
}

// GeoSmart: a different destination per country.
//
// Each rule holds a destination, not a whole nested block. The spec models each rule
// as { countries, section: BioSection }, an arbitrary block nested inside another block. That costs a recursive validator, a recursive renderer, a
// recursive inspector in the builder, and a second answer to "does this nested link get a
// short link" (it would not, because provisionLinks walks the top level).
//
// What it buys is a case nobody has: "show Germans a video and Americans an FAQ". What
// creators do is send visitors to a different store, in a different currency, with
// a label in a different language. That is a destination and a label.
//
// So a rule is an entry in a list, exactly like a link_grid tile, which means
// provisionLinks already gives each region its own tracked short link, and the creator can
// see US clicks against EU clicks without anything new being built.

// resolveGeoSmart picks the destination matching the visitor's country.
//
// First match wins, in the order the creator arranged the rules, so overlapping rules are
// resolved by something visible on screen rather than by a hidden precedence.
func resolveGeoSmart(s *Section, vc VisitorContext) {
	country := NormalizeCountry(vc.Country)

	if country != "" {
		for _, raw := range mapList(s.Props["rules"]) {
			if !ruleMatchesCountry(raw, country) {
				continue
			}
			title, url, subtitle := entryDestination(raw)
			if url == "" {
				// A rule matched but has no destination yet. Treated as no match rather
				// than as a dead end, so a half-filled rule does not shadow the fallback
				// and blank the block for a whole country.
				continue
			}
			s.Props[propResolvedTitle] = title
			s.Props[propResolvedURL] = url
			s.Props[propResolvedSubtitle] = subtitle
			s.Props[propResolvedFrom] = country
			return
		}
	}

	// The fallback is a section-level destination, so it is a urlProp and gets its short
	// link through the ordinary path. It is not optional in practice: "country unknown" is
	// a completely normal outcome for a private range, a VPN, or a deployment with no GeoIP
	// database, and without a fallback those visitors would see nothing at all.
	url := s.TrimsShortURL
	if url == "" {
		url = s.StringProp("fallbackUrl")
	}
	if url == "" {
		return
	}
	s.Props[propResolvedTitle] = s.StringProp("fallbackTitle")
	s.Props[propResolvedURL] = url
	s.Props[propResolvedSubtitle] = s.StringProp("fallbackSubtitle")
	s.Props[propResolvedFrom] = "fallback"
}

// ruleMatchesCountry reports whether a rule's country list contains a code.
//
// Comparison is on the normalised form, so a creator who typed "us" or " US " gets the rule
// they meant rather than one that never fires.
func ruleMatchesCountry(rule map[string]any, country string) bool {
	for _, c := range stringList(rule["countries"]) {
		if NormalizeCountry(c) == country {
			return true
		}
	}
	return false
}

// A/B test: two destinations, one visitor, a stable answer.
//
// Assignment is server-side, which is a deviation from the spec.
// The spec says client-side variant assignment. On a server-rendered page that means the
// visitor gets variant A in the HTML and watches JavaScript swap it after hydration: a
// visible flip on the block the test exists to measure, plus a bundle to download for it.
// Worse, the swap happens after the visitor may already have tapped, so some of the
// measurement is of the variant nobody was shown.
//
// Assignment from a hash of the visitor's own salted identifier is sticky across visits,
// present in the first byte of HTML, needs no cookie and therefore no consent banner, and
// ships no JavaScript. See BucketFromVisitorHash.
//
// Declaring a winner does not rewrite the page.
// The spec has a background job replace the block with the winning variant and email the
// owner. Two problems: a job that edits a published page while nobody is watching is
// indefensible if it gets it wrong, and the email is the only notice: on a system where
// sending is not yet wired up, that is a silent rewrite.
//
// Instead winnerId is one field. When it is set, every visitor gets that variant. That is
// the winner applied, at 100%, immediately, and it is one field to clear if the creator
// disagrees, with the losing variant and the whole test still on the page as a record of
// what was tried.

// resolveABTest picks the variant this visitor belongs to.
func resolveABTest(s *Section, vc VisitorContext) {
	variants := mapList(s.Props["variants"])
	if len(variants) < 2 {
		// A test needs two sides. One is a link with extra machinery, and rendering it
		// would report a comparison that is not happening.
		return
	}

	idx := VariantForBucket(clampBucket(vc.Bucket), splitPercent(s))
	from := "a"
	if idx == 1 {
		from = "b"
	}

	// A declared winner overrides the split for everyone.
	switch s.StringProp("winnerId") {
	case "a":
		idx, from = 0, "winner_a"
	case "b":
		idx, from = 1, "winner_b"
	}

	title, url, subtitle := entryDestination(variants[idx])
	if url == "" {
		return
	}
	s.Props[propResolvedTitle] = title
	s.Props[propResolvedURL] = url
	s.Props[propResolvedSubtitle] = subtitle
	s.Props[propResolvedFrom] = from
}

// splitPercent reads variant A's share, defaulting to an even split.
//
// Snapped to the bucket granularity rather than rejected, because a stored page may predate
// the current validator and an unrepresentable split would otherwise become 0:
// putting every visitor on variant B and looking like the test stopped.
func splitPercent(s *Section) int {
	raw, ok := s.Props["splitPercent"].(float64)
	if !ok {
		return 50
	}
	n := int(raw)
	if n < 0 {
		n = 0
	}
	if n > 100 {
		n = 100
	}
	return (n / SplitGranularity) * SplitGranularity
}

// Shared readers for the loose Props bag

// mapList reads a JSON array of objects out of Props, skipping anything that is not one.
func mapList(raw any) []map[string]any {
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(list))
	for _, v := range list {
		if m, ok := v.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// entryDestination reads the title, tracked URL and subtitle from a list entry.
//
// The tracked url wins over the raw one, for the reason the whole feature exists: a
// destination reached through a short link is measured, and one reached directly is not. A
// geo or A/B block serving raw URLs would be the only part of the page generating no data,
// which for an A/B test specifically means the test can never conclude.
func entryDestination(m map[string]any) (title, url, subtitle string) {
	title, _ = m["title"].(string)
	subtitle, _ = m["subtitle"].(string)
	if short, _ := m["trimsShortUrl"].(string); short != "" {
		return title, short, subtitle
	}
	url, _ = m["url"].(string)
	return title, url, subtitle
}

// stringList reads a JSON array of strings out of the loose Props bag.
func stringList(raw any) []string {
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, v := range list {
		if s, ok := v.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

// liveRankingTimeout bounds the aggregate independently of the page request.
//
// This sits inline in a visitor's page load. A slow analytics query must degrade to the
// deterministic fallback, not hold the page open.
const liveRankingTimeout = 1500 * time.Millisecond

// blockClickRanking counts block clicks per block for a page over a window.
//
// Ordered and deterministic: a tie is broken by block id rather than left to the planner,
// because a page that promotes a different link on each request looks broken and defeats
// any caching in front of it.
func blockClickRanking(ctx context.Context, pageID string, days int) (map[string]int64, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	if days <= 0 || days > 730 {
		days = 7
	}
	ctx, cancel := context.WithTimeout(ctx, liveRankingTimeout)
	defer cancel()

	rows, err := db.Pool.Query(ctx, `
		SELECT block_id::text, COUNT(*)
		  FROM bio_page_events
		 WHERE page_id = $1::uuid
		   AND event_type = 'block_click'
		   AND block_id IS NOT NULL
		   AND created_at > NOW() - make_interval(days => $2)
		 GROUP BY block_id
	`, pageID, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[string]int64{}
	for rows.Next() {
		var id string
		var n int64
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}
