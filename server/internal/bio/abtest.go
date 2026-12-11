package bio

import (
	"context"
	"errors"
	"math"

	"github.com/byte-way/trims/server/internal/db"
)

// A/B test results.
//
// Clicks per variant are free: each variant has its own TRIMS short link, so they are two
// separate click counts in a pipeline that already exists. What is not free is impressions,
// because "this visitor saw variant B" is not an event anybody generates: the only row
// that knows somebody saw the page is the page_view.
//
// So every event carries the visitor's A/B bucket, and the variant is computed from it at
// read time using the split the block is running. One SMALLINT column makes impressions per
// variant computable for every test on the page, and for tests added later.
//
// Why a chi-squared test and not "b is higher"
// With bio-page traffic, one variant is almost always ahead by a few percent for reasons
// that are pure noise. A creator told "B is winning" on 40 views against 38 will change
// their page for nothing and, worse, will stop trusting the feature the first time the
// answer flips. So the difference has to clear a significance bar before it is reported as
// a result, and until it does the answer is "not yet".
//
// The 2x2 chi-squared statistic is the right tool and is four multiplications. A t-test on
// proportions or a Bayesian posterior would give the same verdict at these sample sizes
// while being far harder to explain in a tooltip.

// ABVariantStat is one side of a test.
type ABVariantStat struct {
	// Variant is "a" or "b".
	Variant string `json:"variant"`
	Label   string `json:"label"`
	// Impressions is page views by visitors this variant was shown to.
	Impressions int64 `json:"impressions"`
	Clicks      int64 `json:"clicks"`
	// CTR is clicks over impressions, as a percentage.
	CTR float64 `json:"ctr"`
}

// ABTestResult is the readout for one split test.
type ABTestResult struct {
	BlockID      string        `json:"blockId"`
	SplitPercent int           `json:"splitPercent"`
	A            ABVariantStat `json:"a"`
	B            ABVariantStat `json:"b"`

	// Leader is "a", "b" or "" and is the raw comparison, with no significance attached.
	Leader string `json:"leader"`
	// Significant reports whether the difference clears the confidence bar and both sides
	// have reached the configured sample size. Only then is Leader worth acting on.
	Significant bool `json:"significant"`
	// Confidence is 0, 0.90, 0.95 or 0.99: the highest level the difference clears.
	Confidence float64 `json:"confidence"`
	// Uplift is the leader's CTR advantage over the other side, as a percentage of it.
	Uplift float64 `json:"uplift"`
	// Verdict is a plain-language summary. Written server-side so two clients cannot
	// describe the same numbers differently, and so the wording that says "not yet" rather
	// than naming a leader is decided in one place.
	Verdict string `json:"verdict"`
	// WinnerID is what the creator has declared, if anything.
	WinnerID string `json:"winnerId,omitempty"`
}

// chi-squared critical values for one degree of freedom.
//
// A 2x2 table has one degree of freedom, so three constants replace a distribution
// function. Hard-coding them is not laziness: pulling in a statistics dependency for three
// numbers that have not changed since Pearson is worse.
const (
	chi2p90 = 2.706
	chi2p95 = 3.841
	chi2p99 = 6.635
)

// ABTestResults computes the readout for every split test on a page.
//
// Workspace-scoped through a join on bio_pages, so a page id from another tenant returns
// nothing rather than relying on the caller to check.
//
// The schema read is the current version, not the published one: the creator is looking at
// their own editor, and the splits and labels they see there are the ones the numbers should
// be described with.
func ABTestResults(ctx context.Context, workspaceID, pageID string, days int) ([]ABTestResult, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	if days <= 0 || days > 730 {
		days = 30
	}

	// The current schema, not the published one: the creator is reading this in their own
	// editor, so the splits and labels the numbers are described with should be the ones
	// they are looking at.
	schema, _, err := GetSchema(ctx, workspaceID, pageID)
	if err != nil {
		return nil, err
	}
	// No test on the page means no query. This is called from the editor's stats tab on
	// every page, and most pages have no split test.
	tests := []*Section{}
	for i := range schema.Sections {
		if schema.Sections[i].Type == "ab_test" {
			tests = append(tests, &schema.Sections[i])
		}
	}
	if len(tests) == 0 {
		return []ABTestResult{}, nil
	}

	views, clicks, err := bucketCounts(ctx, workspaceID, pageID, days)
	if err != nil {
		return nil, err
	}

	out := make([]ABTestResult, 0, len(tests))
	for _, s := range tests {
		out = append(out, buildABResult(s, views, clicks[s.ID]))
	}
	return out, nil
}

// bucketCounts returns page views and per-block clicks, both broken down by A/B bucket.
//
// One query, two maps. Views are page-level so they key on bucket alone; clicks key on
// block and bucket, because a page can hold several tests and a click belongs to one of
// them.
//
// Rows with a NULL bucket are excluded from both. They are visitors who could not be
// identified, so they cannot be attributed to a side: counting them would inflate one
// variant's denominator with views that belong to neither.
func bucketCounts(ctx context.Context, workspaceID, pageID string, days int) (map[int]int64, map[string]map[int]int64, error) {
	views := map[int]int64{}
	clicks := map[string]map[int]int64{}

	rows, err := db.Pool.Query(ctx, `
		SELECT e.event_type,
		       COALESCE(e.block_id::text, ''),
		       e.ab_bucket,
		       COUNT(*)
		  FROM bio_page_events e
		  JOIN bio_pages p ON p.id = e.page_id
		 WHERE e.page_id = $1::uuid
		   AND p.workspace_id = $2::uuid
		   AND p.deleted_at IS NULL
		   AND e.ab_bucket IS NOT NULL
		   AND e.event_type IN ('page_view', 'block_click')
		   AND e.created_at > NOW() - make_interval(days => $3)
		 GROUP BY 1, 2, 3
	`, pageID, workspaceID, days)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var evt, blockID string
		var bucket int16
		var n int64
		if err := rows.Scan(&evt, &blockID, &bucket, &n); err != nil {
			return nil, nil, err
		}
		b := int(bucket)
		switch evt {
		case "page_view":
			views[b] += n
		case "block_click":
			if blockID == "" {
				continue
			}
			if clicks[blockID] == nil {
				clicks[blockID] = map[int]int64{}
			}
			clicks[blockID][b] += n
		}
	}
	return views, clicks, rows.Err()
}

// buildABResult folds bucket counts into a two-sided result for one test block.
func buildABResult(s *Section, views map[int]int64, blockClicks map[int]int64) ABTestResult {
	split := splitPercent(s)
	res := ABTestResult{
		BlockID:      s.ID,
		SplitPercent: split,
		A:            ABVariantStat{Variant: "a", Label: variantLabel(s, 0, "Variant A")},
		B:            ABVariantStat{Variant: "b", Label: variantLabel(s, 1, "Variant B")},
		WinnerID:     s.StringProp("winnerId"),
	}

	// Every bucket is mapped through the same function the serving path uses, so the
	// reported attribution cannot disagree with what visitors were shown.
	for b := 0; b < BucketCount; b++ {
		side := &res.A
		if VariantForBucket(b, split) == 1 {
			side = &res.B
		}
		side.Impressions += views[b]
		side.Clicks += blockClicks[b]
	}
	res.A.CTR = ratePercent(res.A.Clicks, res.A.Impressions)
	res.B.CTR = ratePercent(res.B.Clicks, res.B.Impressions)

	res.Leader, res.Confidence, res.Uplift = compareVariants(res.A, res.B)

	// A paused test (0 or 100) is not a comparison. Reported as such rather than as an
	// unresolved test, because otherwise it looks like it is still gathering data.
	if split <= 0 || split >= 100 {
		res.Verdict = "Paused, every visitor is being shown one variant."
		res.Significant = false
		return res
	}

	minSample := int64(100)
	if raw, ok := s.Props["minSampleSize"].(float64); ok && raw >= 0 {
		minSample = int64(raw)
	}
	// Both sides must reach the floor. A 90/10 split reaches it on A long before B, and
	// calling a winner off one well-populated side and one nearly empty one is exactly the
	// mistake the floor exists to prevent.
	enoughData := res.A.Impressions >= minSample && res.B.Impressions >= minSample

	switch {
	case res.Leader == "":
		res.Verdict = "No difference yet, both variants are performing the same."
	case !enoughData:
		res.Verdict = "Still collecting. Not enough views on both variants to tell them apart yet."
	case res.Confidence < 0.95:
		// Not "B is ahead". It is, but saying so invites acting on noise, and
		// the first time the lead flips the creator stops trusting the number.
		res.Verdict = "Still collecting. The difference so far is within what chance would produce."
	default:
		res.Significant = true
		lead := res.A
		if res.Leader == "b" {
			lead = res.B
		}
		res.Verdict = lead.Label + " is winning."
	}
	return res
}

func variantLabel(s *Section, i int, fallback string) string {
	variants := mapList(s.Props["variants"])
	if i < len(variants) {
		if t, _ := variants[i]["title"].(string); t != "" {
			return t
		}
	}
	return fallback
}

// compareVariants returns the leader, the highest confidence level the difference clears,
// and the leader's relative uplift.
//
// Confidence is 0 when the numbers cannot support a test at all: an empty side, or two
// identical rates. Returning a made-up level for those cases is how a dashboard ends up
// claiming 95% confidence on four data points.
func compareVariants(a, b ABVariantStat) (leader string, confidence, uplift float64) {
	if a.Impressions <= 0 || b.Impressions <= 0 {
		return "", 0, 0
	}
	if a.CTR == b.CTR {
		return "", 0, 0
	}
	if a.CTR > b.CTR {
		leader = "a"
		if b.CTR > 0 {
			uplift = ((a.CTR - b.CTR) / b.CTR) * 100
		}
	} else {
		leader = "b"
		if a.CTR > 0 {
			uplift = ((b.CTR - a.CTR) / a.CTR) * 100
		}
	}
	return leader, confidenceFor(chiSquared2x2(a.Clicks, a.Impressions, b.Clicks, b.Impressions)), uplift
}

// chiSquared2x2 computes Pearson's statistic for clicked/not-clicked by variant.
//
// The table is
//
//	          clicked   not clicked
//	variant A   ca        na - ca
//	variant B   cb        nb - cb
//
// Yates' continuity correction is applied, because these are small counts on a bio page and
// without it the statistic is optimistic exactly where a creator is most likely to be misled.
//
// Returns 0 for any table that cannot be tested: a zero margin makes the expected counts
// zero and the statistic undefined, and returning 0 means "not significant", which is the
// safe direction.
func chiSquared2x2(ca, na, cb, nb int64) float64 {
	if na <= 0 || nb <= 0 {
		return 0
	}
	a := float64(ca)
	b := float64(na - ca)
	c := float64(cb)
	d := float64(nb - cb)
	if b < 0 || d < 0 {
		// More clicks than views. Possible when a click beacon arrives and the page_view
		// one was dropped, which happens. Not testable, so not significant.
		return 0
	}
	n := a + b + c + d
	rowA := a + b
	rowB := c + d
	colC := a + c
	colN := b + d
	if rowA == 0 || rowB == 0 || colC == 0 || colN == 0 {
		return 0
	}
	num := math.Abs(a*d-b*c) - n/2
	if num < 0 {
		// Yates' correction can overshoot on tiny tables. Clamped rather than squared into
		// a spuriously large statistic.
		return 0
	}
	return (n * num * num) / (rowA * rowB * colC * colN)
}

func confidenceFor(chi2 float64) float64 {
	switch {
	case chi2 >= chi2p99:
		return 0.99
	case chi2 >= chi2p95:
		return 0.95
	case chi2 >= chi2p90:
		return 0.90
	default:
		return 0
	}
}
