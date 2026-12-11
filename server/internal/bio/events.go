package bio

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/byte-way/trims/server/internal/db"
)

// Page-level events.
//
// Every destination on a bio page is a TRIMS short link, so clicks already flow through
// the existing analytics pipeline with geo, device and referrer. What that pipeline
// cannot see is the page: how many people arrived and did nothing.
//
// That number is the denominator. Click-through rate per block (the one figure that
// tells a creator which blocks are working, and the thing no other link-in-bio tool
// reports) is uncomputable without it. So this table exists to count views, not to
// re-count clicks.
//
// Nothing here trusts the client.
// The endpoint that writes these rows is public and unauthenticated. So:
//
//   * the workspace is read from the page row, never from the request. Otherwise a
//     visitor could file events against somebody else's workspace.
//   * revenue is never accepted. Money is written only by a provider webhook. Revenue a
//     visitor can post is revenue an attacker can invent.
//   * event_type is checked against an allowlist here rather than left to the database
//     CHECK constraint, because a rejected insert would surface as a 500 on a public
//     endpoint and tell an attacker they found something.
//   * block_id must be a UUID or absent. A malformed one would abort the insert.
//   * visitor identity is a salted hash, matching the convention the click pipeline
//     already uses. A raw address is never stored.

// eventTypes is the allowlist, mirroring the CHECK constraint in migration 066.
//
// A map rather than a database round trip: this runs on every public page view, and the
// cost of being wrong is a 500 rather than a 400.
var eventTypes = map[string]bool{
	"page_view":         true,
	"block_click":       true,
	"product_view":      true,
	"checkout_start":    true,
	"checkout_complete": true,
	"email_capture":     true,
	"video_play":        true,
	"video_complete":    true,
	"scroll_50":         true,
	"scroll_100":        true,
}

// clientWritableEvents is the narrower set a browser may report.
//
// checkout_complete is absent. It means money changed hands, and the only
// acceptable source for that is a signed provider webhook. Accepting it from a page would
// let anyone with the endpoint URL manufacture revenue in someone else's dashboard.
var clientWritableEvents = map[string]bool{
	"page_view":      true,
	"block_click":    true,
	"product_view":   true,
	"checkout_start": true,
	"email_capture":  true,
	"video_play":     true,
	"video_complete": true,
	"scroll_50":      true,
	"scroll_100":     true,
}

// ErrEventNotAllowed reports an event type a client may not report.
var ErrEventNotAllowed = errors.New("event type is not accepted from a client")

// EventInput is one tracked interaction.
type EventInput struct {
	PageID    string
	EventType string

	// BlockID and BlockType identify what was interacted with. Empty for page-level
	// events.
	BlockID   string
	BlockType string

	// Derived server-side. A caller in internal/app fills these from the request; the
	// browser cannot set them.
	VisitorHash string
	SessionID   string
	GeoCountry  string
	DeviceType  string
	Browser     string
	Referrer    string

	// ABBucket is the visitor's A/B decile, or nil when unknown.
	//
	// A pointer, because bucket 0 is a real bucket. With a plain int, every caller that
	// does not set the field (the email-capture path, any future server-side event) would
	// file its events against variant A and skew every test on the page.
	//
	// Reported by the page rather than re-derived here, because the browser is the only
	// party that knows which bucket the HTML it received was built for. Re-deriving it on
	// this endpoint would use the address as seen by this request, and a visitor whose
	// address changed between the page load and the beacon would have their click counted
	// against the variant they were never shown.
	//
	// Untrusted, and it does not need to be trusted: the only thing it can do is misfile
	// one visitor's own event between two public variants of a page they are looking at.
	// It is range-checked so it cannot violate the column constraint and turn a public
	// write into a 500.
	ABBucket *int

	UTMSource   string
	UTMMedium   string
	UTMCampaign string
}

// RecordClientEvent writes an event reported by a browser.
//
// Resolves the workspace from the page, so a forged page id matches nothing rather
// than writing into another tenant. Returns ErrNotFound for an unknown or unpublished
// page: events for a draft are meaningless, and accepting them would let someone warm a
// page's numbers before anybody could see it.
func RecordClientEvent(ctx context.Context, in EventInput) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	evt := strings.TrimSpace(in.EventType)
	if !clientWritableEvents[evt] {
		return ErrEventNotAllowed
	}
	if !eventTypes[evt] {
		// A second check: clientWritableEvents must stay a subset of the database's
		// CHECK constraint, and a mismatch here would be a 500 rather than a 400.
		return ErrEventNotAllowed
	}

	// One statement. The workspace is a subquery against bio_pages rather than a value
	// from the caller, and the WHERE clause restricts it to published pages, so an
	// unknown or draft page inserts nothing at all.
	// Out of range becomes NULL rather than an error. A malformed bucket must not turn a
	// public write into a 500, and an unattributable event is still a real page view.
	var bucket *int16
	if in.ABBucket != nil && *in.ABBucket >= 0 && *in.ABBucket < BucketCount {
		b := int16(*in.ABBucket)
		bucket = &b
	}

	tag, err := db.Pool.Exec(ctx, `
		INSERT INTO bio_page_events (
			page_id, workspace_id, event_type, block_id, block_type,
			visitor_hash, session_id, geo_country, device_type, browser, referrer,
			utm_source, utm_medium, utm_campaign, ab_bucket
		)
		SELECT p.id, p.workspace_id, $2, NULLIF($3,'')::uuid, NULLIF($4,''),
		       NULLIF($5,''), NULLIF($6,''), NULLIF($7,''), NULLIF($8,''), NULLIF($9,''), NULLIF($10,''),
		       NULLIF($11,''), NULLIF($12,''), NULLIF($13,''), $14
		  FROM bio_pages p
		 WHERE p.id = $1::uuid
		   AND p.status = 'published'
		   AND p.deleted_at IS NULL
	`,
		in.PageID, evt, in.BlockID, in.BlockType,
		in.VisitorHash, in.SessionID, in.GeoCountry, in.DeviceType, in.Browser, truncate(in.Referrer, 500),
		truncate(in.UTMSource, 100), truncate(in.UTMMedium, 100), truncate(in.UTMCampaign, 200), bucket,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func truncate(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max]
}

// Reporting

// PageStats is the headline row for one page.
type PageStats struct {
	Views          int64 `json:"views"`
	UniqueVisitors int64 `json:"uniqueVisitors"`
	BlockClicks    int64 `json:"blockClicks"`
	// CTR is clicks divided by views, as a percentage. Computed server-side so the
	// dashboard cannot pick a different denominator than the one reported here.
	CTR float64 `json:"ctr"`
}

// BlockStat is one block's performance.
type BlockStat struct {
	BlockID   string  `json:"blockId"`
	BlockType string  `json:"blockType"`
	Clicks    int64   `json:"clicks"`
	CTR       float64 `json:"ctr"`
}

// PageAnalytics is what the dashboard renders.
type PageAnalytics struct {
	Stats  PageStats   `json:"stats"`
	Blocks []BlockStat `json:"blocks"`
}

// BlockAnalytics returns per-block click-through rates for a page.
//
// Workspace-scoped through a join on bio_pages, so a page id from another tenant returns
// nothing rather than relying on the caller to check.
//
// The window is a day count rather than a date range because every caller wants "the last
// N days" and accepting two timestamps invites a range that spans no partitions and
// reports zero.
func BlockAnalytics(ctx context.Context, workspaceID, pageID string, days int) (*PageAnalytics, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	if days <= 0 || days > 730 {
		days = 30
	}

	out := &PageAnalytics{Blocks: []BlockStat{}}

	// Headline counts in one pass. COUNT(DISTINCT visitor_hash) is the unique figure;
	// total rows are views, because a returning visitor is a real second view.
	err := db.Pool.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE e.event_type = 'page_view'),
			COUNT(DISTINCT e.visitor_hash) FILTER (WHERE e.event_type = 'page_view'),
			COUNT(*) FILTER (WHERE e.event_type = 'block_click')
		  FROM bio_page_events e
		  JOIN bio_pages p ON p.id = e.page_id
		 WHERE e.page_id = $1::uuid
		   AND p.workspace_id = $2::uuid
		   AND p.deleted_at IS NULL
		   AND e.created_at > NOW() - make_interval(days => $3)
	`, pageID, workspaceID, days).Scan(&out.Stats.Views, &out.Stats.UniqueVisitors, &out.Stats.BlockClicks)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return out, nil
		}
		return nil, err
	}
	out.Stats.CTR = ratePercent(out.Stats.BlockClicks, out.Stats.Views)

	rows, err := db.Pool.Query(ctx, `
		SELECT e.block_id::text, COALESCE(e.block_type,''), COUNT(*)
		  FROM bio_page_events e
		  JOIN bio_pages p ON p.id = e.page_id
		 WHERE e.page_id = $1::uuid
		   AND p.workspace_id = $2::uuid
		   AND p.deleted_at IS NULL
		   AND e.event_type = 'block_click'
		   AND e.block_id IS NOT NULL
		   AND e.created_at > NOW() - make_interval(days => $3)
		 GROUP BY e.block_id, e.block_type
		 ORDER BY COUNT(*) DESC
		 LIMIT 100
	`, pageID, workspaceID, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var b BlockStat
		if err := rows.Scan(&b.BlockID, &b.BlockType, &b.Clicks); err != nil {
			return nil, err
		}
		// Every block's rate uses the same denominator, page views, so the bars are
		// comparable with each other. Per-block impressions would be a different and
		// more flattering number, and mixing the two in one chart is how a report goes
		// wrong.
		b.CTR = ratePercent(b.Clicks, out.Stats.Views)
		out.Blocks = append(out.Blocks, b)
	}
	return out, rows.Err()
}

// ratePercent divides safely.
//
// Zero views with clicks recorded is possible (a click can be reported by a client whose
// page_view beacon was dropped), and returning 0 rather than +Inf keeps the chart readable
// instead of showing one bar of infinite width.
func ratePercent(part, whole int64) float64 {
	if whole <= 0 {
		return 0
	}
	return (float64(part) / float64(whole)) * 100
}

// WorkspaceEventTotals is the cross-page summary for the bio analytics dashboard.
type WorkspaceEventTotals struct {
	Views          int64 `json:"views"`
	UniqueVisitors int64 `json:"uniqueVisitors"`
	BlockClicks    int64 `json:"blockClicks"`
	PublishedPages int64 `json:"publishedPages"`
}

// NamedCount is one row of a breakdown.
type NamedCount struct {
	// ID is present for rows that address something, e.g. a page. Empty otherwise.
	ID    string `json:"id,omitempty"`
	Label string `json:"label"`
	Count int64  `json:"count"`
	// Share is the percentage of the breakdown's total, computed server-side so two
	// clients cannot disagree about it.
	Share float64 `json:"share"`
}

// DailyPoint is one day of the bio traffic series.
//
// Date is a UTC calendar date as YYYY-MM-DD, not a timestamp. The chart plots one point per
// day and a timezone-bearing value would let two clients disagree about which bucket an
// event near midnight belongs to.
type DailyPoint struct {
	Date           string `json:"date"`
	Views          int64  `json:"views"`
	UniqueVisitors int64  `json:"uniqueVisitors"`
	BlockClicks    int64  `json:"blockClicks"`
}

// WorkspaceBreakdown is the cross-page detail for the analytics dashboard.
type WorkspaceBreakdown struct {
	Totals WorkspaceEventTotals `json:"totals"`
	// PrevPeriod is the same length of window immediately before this one, which is what
	// makes the deltas on the headline tiles possible. Without it the bio dashboard could
	// only show levels, while the links dashboard next to it shows direction, and a
	// creator cannot tell whether 400 views is good without knowing last month's number.
	PrevPeriod WorkspaceEventTotals `json:"prevPeriod"`
	// Daily is gap-filled: every date in the window is present, zero-valued where nothing
	// happened. A sparse series draws a line straight across a quiet week, which reads as
	// steady traffic rather than none.
	Daily     []DailyPoint `json:"daily"`
	TopPages  []NamedCount `json:"topPages"`
	Countries []NamedCount `json:"countries"`
	Devices   []NamedCount `json:"devices"`
	Referrers []NamedCount `json:"referrers"`
	Browsers  []NamedCount `json:"browsers"`
}

// Breakdown returns the whole analytics payload in one round trip.
//
// One call rather than four endpoints because every tile on the page is drawn from the
// same window and the same rows. Four calls would let the tiles disagree: a view recorded
// between two requests appears in one total and not another, and a percentage that does
// not add up is the kind of thing that destroys trust in a dashboard permanently.
func Breakdown(ctx context.Context, workspaceID string, days int) (*WorkspaceBreakdown, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	if days <= 0 || days > 730 {
		days = 30
	}

	totals, err := WorkspaceTotals(ctx, workspaceID, days)
	if err != nil {
		return nil, err
	}
	out := &WorkspaceBreakdown{
		Totals:    *totals,
		Daily:     []DailyPoint{},
		TopPages:  []NamedCount{},
		Countries: []NamedCount{},
		Devices:   []NamedCount{},
		Referrers: []NamedCount{},
		Browsers:  []NamedCount{},
	}

	// Previous window, for the deltas on the headline tiles.
	prev, err := windowTotals(ctx, workspaceID, days*2, days)
	if err != nil {
		return nil, err
	}
	// PublishedPages is a current-state count, not a windowed one, so carrying the live
	// value forward keeps a "published pages" delta at zero rather than inventing a
	// change from an unknowable historical count.
	prev.PublishedPages = totals.PublishedPages
	out.PrevPeriod = *prev

	out.Daily, err = dailySeries(ctx, workspaceID, days)
	if err != nil {
		return nil, err
	}

	// Top pages by clicks, not views. Views measure how much traffic a creator sent
	// somewhere; clicks measure whether the page did its job, which is the question the
	// list is being read to answer.
	rows, err := db.Pool.Query(ctx, `
		SELECT p.id::text, p.slug, COUNT(*)
		  FROM bio_page_events e
		  JOIN bio_pages p ON p.id = e.page_id
		 WHERE e.workspace_id = $1::uuid
		   AND e.event_type = 'block_click'
		   AND p.deleted_at IS NULL
		   AND e.created_at > NOW() - make_interval(days => $2)
		 GROUP BY p.id, p.slug
		 ORDER BY COUNT(*) DESC
		 LIMIT 10
	`, workspaceID, days)
	if err != nil {
		return nil, err
	}
	out.TopPages, err = scanNamed(rows, totals.BlockClicks)
	if err != nil {
		return nil, err
	}

	// Country and device come off the event rows themselves. Only page_view is counted,
	// so the shares describe the audience that arrived rather than being weighted by how
	// many blocks each visitor happened to tap.
	for _, spec := range []struct {
		column string
		target *[]NamedCount
		// emptyLabel names the absent case. It is not always "Unknown": an empty referrer
		// is not missing data, it is a direct visit, and labelling it Unknown would hide
		// the single largest and most meaningful bucket on a bio page behind a word that
		// reads like a bug.
		emptyLabel string
	}{
		{"geo_country", &out.Countries, "Unknown"},
		{"device_type", &out.Devices, "Unknown"},
		// Referrer matters more here than on a short link. A bio page is reached from an
		// Instagram profile, a TikTok bio and a QR code at once, and the creator's whole
		// question is which of those is sending people.
		{"referrer", &out.Referrers, "Direct"},
		{"browser", &out.Browsers, "Unknown"},
	} {
		// The column name is interpolated from this fixed local list and never from a
		// request, so there is no injection surface. Parameters cannot name a column.
		r, err := db.Pool.Query(ctx, `
			SELECT '', COALESCE(NULLIF(`+spec.column+`, ''), $3), COUNT(*)
			  FROM bio_page_events
			 WHERE workspace_id = $1::uuid
			   AND event_type = 'page_view'
			   AND created_at > NOW() - make_interval(days => $2)
			 GROUP BY 2
			 ORDER BY COUNT(*) DESC
			 LIMIT 20
		`, workspaceID, days, spec.emptyLabel)
		if err != nil {
			return nil, err
		}
		vals, err := scanNamed(r, totals.Views)
		if err != nil {
			return nil, err
		}
		*spec.target = vals
	}

	return out, nil
}

func scanNamed(rows pgx.Rows, total int64) ([]NamedCount, error) {
	defer rows.Close()
	out := []NamedCount{}
	for rows.Next() {
		var n NamedCount
		if err := rows.Scan(&n.ID, &n.Label, &n.Count); err != nil {
			return nil, err
		}
		n.Share = ratePercent(n.Count, total)
		out = append(out, n)
	}
	return out, rows.Err()
}

// dailySeries returns one row per calendar day in the window, gap-filled.
//
// The gap fill is the point. A GROUP BY over the events alone omits days with no traffic,
// and a line chart given a sparse series joins the surrounding points with a straight
// segment, so a week where nobody visited renders as a smooth trend rather than a flat
// zero. generate_series makes the absent days explicit instead.
//
// Dates are bucketed in UTC to match every other timestamp the platform reports.
func dailySeries(ctx context.Context, workspaceID string, days int) ([]DailyPoint, error) {
	rows, err := db.Pool.Query(ctx, `
		WITH cal AS (
			SELECT generate_series(
				(NOW() AT TIME ZONE 'UTC')::date - make_interval(days => $2 - 1),
				(NOW() AT TIME ZONE 'UTC')::date,
				interval '1 day'
			)::date AS d
		),
		ev AS (
			SELECT (created_at AT TIME ZONE 'UTC')::date AS d,
			       COUNT(*) FILTER (WHERE event_type = 'page_view') AS views,
			       COUNT(DISTINCT visitor_hash) FILTER (WHERE event_type = 'page_view') AS uniq,
			       COUNT(*) FILTER (WHERE event_type = 'block_click') AS clicks
			  FROM bio_page_events
			 WHERE workspace_id = $1::uuid
			   AND created_at > NOW() - make_interval(days => $2)
			 GROUP BY 1
		)
		SELECT to_char(cal.d, 'YYYY-MM-DD'),
		       COALESCE(ev.views, 0),
		       COALESCE(ev.uniq, 0),
		       COALESCE(ev.clicks, 0)
		  FROM cal
		  LEFT JOIN ev ON ev.d = cal.d
		 ORDER BY cal.d
	`, workspaceID, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []DailyPoint{}
	for rows.Next() {
		var p DailyPoint
		if err := rows.Scan(&p.Date, &p.Views, &p.UniqueVisitors, &p.BlockClicks); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// windowTotals counts events in the window [now-fromDays, now-toDays).
//
// Used for the previous period, where fromDays is twice the window and toDays is the window
// itself. Kept separate from WorkspaceTotals rather than adding an offset parameter to it,
// because WorkspaceTotals also reports PublishedPages, which is current state and has no
// meaningful historical value to report.
func windowTotals(ctx context.Context, workspaceID string, fromDays, toDays int) (*WorkspaceEventTotals, error) {
	out := &WorkspaceEventTotals{}
	err := db.Pool.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE event_type = 'page_view'),
			COUNT(DISTINCT visitor_hash) FILTER (WHERE event_type = 'page_view'),
			COUNT(*) FILTER (WHERE event_type = 'block_click')
		  FROM bio_page_events
		 WHERE workspace_id = $1::uuid
		   AND created_at > NOW() - make_interval(days => $2)
		   AND created_at <= NOW() - make_interval(days => $3)
	`, workspaceID, fromDays, toDays).Scan(&out.Views, &out.UniqueVisitors, &out.BlockClicks)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	return out, nil
}

// WorkspaceTotals summarises every page in a workspace.
func WorkspaceTotals(ctx context.Context, workspaceID string, days int) (*WorkspaceEventTotals, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	if days <= 0 || days > 730 {
		days = 30
	}
	out := &WorkspaceEventTotals{}
	err := db.Pool.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE e.event_type = 'page_view'),
			COUNT(DISTINCT e.visitor_hash) FILTER (WHERE e.event_type = 'page_view'),
			COUNT(*) FILTER (WHERE e.event_type = 'block_click')
		  FROM bio_page_events e
		 WHERE e.workspace_id = $1::uuid
		   AND e.created_at > NOW() - make_interval(days => $2)
	`, workspaceID, days).Scan(&out.Views, &out.UniqueVisitors, &out.BlockClicks)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if err := db.Pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM bio_pages
		 WHERE workspace_id = $1::uuid AND status = 'published' AND deleted_at IS NULL
	`, workspaceID).Scan(&out.PublishedPages); err != nil {
		return nil, err
	}
	return out, nil
}
