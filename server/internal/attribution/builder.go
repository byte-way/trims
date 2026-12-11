package attribution

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/analytics"
	"github.com/byte-way/trims/server/internal/db"
)

// The touch-ledger builder.
//
// Walks conversions that have not been processed yet, reconstructs each one's click
// path, and writes it to attribution_touches.
//
// This worker is non-critical by design. If it stops, conversions still record,
// revenue totals and single-touch attribution still work; only the multi-touch reports
// go stale. Nothing in the ingestion path waits on it.
//
// Cursor design (migration 077). The builder walks each workspace's conversions by
// ingest time with a keyset cursor (created_at, id), strictly forward:
//
//	WHERE (created_at, id) > (cursor_at, cursor_id) ORDER BY created_at, id LIMIT n
//
// Why ingest time and not occurred_at: a late webhook (a sale that happened yesterday,
// recorded today) has an old occurred_at but a new created_at, so the same forward pass
// picks it up. No overlap window is needed, and the cursor cannot re-read the same
// rows, because the (created_at, id) key is unique and every batch starts strictly
// after the previous one.
//
// created_at is NOW() at insert, i.e. transaction start time, so a long-running
// ingest transaction can commit a row whose created_at is slightly behind rows already
// visible. Rows younger than settleDelay are therefore not read yet.
//
// Failures stop the batch at the failing conversion: the cursor is saved just before it
// and the error goes to attribution_build_state.last_error (shown by the coverage
// endpoint). The next run retries from there.
//
// Unchanged paths are not rewritten. Each path carries a hash of its inputs (the
// conversion's fields, the lookback setting and the collected touches). A revisit that
// produces the same hash skips the delete+insert.
//
// Known limitation: a visitor who identifies after their conversion was built does not
// retroactively extend that path, because the cursor does not revisit old conversions.

const (
	// lookbackWindow is the DEFAULT lookback; workspaces can override it (1..365 days)
	// in attribution_settings.
	lookbackWindow = DefaultLookbackDays * 24 * time.Hour

	// settleDelay keeps the forward pass behind in-flight ingest transactions.
	settleDelay = 2 * time.Minute

	// batchSize bounds one query; maxBatchesPerRun bounds one workspace's work per run.
	batchSize        = 500
	maxBatchesPerRun = 20

	// maxTouchesPerPath caps a single path. The most recent touches are kept, since
	// those are closest to the conversion and carry the attribution signal.
	maxTouchesPerPath = 50

	// pathHashVersion changes whenever what goes into a path changes, forcing rebuilds.
	pathHashVersion = "v2"

	// UnattributedSource is the source written on the synthetic touch of a conversion
	// with no identifiable click, so totals still match real conversions.
	UnattributedSource = "(unattributed)"
)

var zeroUUID = "00000000-0000-0000-0000-000000000000"

// RunOnce builds pending touch paths for every workspace that has conversions.
//
// Per-workspace failures are recorded on that workspace's build state and do not stop
// the others.
func RunOnce(ctx context.Context, logger *zap.Logger) error {
	if logger == nil {
		logger = zap.NewNop()
	}
	if db.Pool == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	rows, err := db.Pool.Query(ctx, `
		SELECT DISTINCT workspace_id::text FROM (
			SELECT workspace_id FROM sale_events
			 WHERE created_at >= NOW() - INTERVAL '180 days'
			UNION
			SELECT workspace_id FROM lead_events
			 WHERE created_at >= NOW() - INTERVAL '180 days'
		) x
	`)
	if err != nil {
		return fmt.Errorf("attribution: list workspaces: %w", err)
	}
	var workspaces []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("attribution: scan workspace: %w", err)
		}
		workspaces = append(workspaces, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("attribution: list workspaces: %w", err)
	}

	for _, ws := range workspaces {
		if ctx.Err() != nil {
			break
		}
		lookback := lookbackWindow
		if s, err := GetSettings(ctx, ws); err == nil {
			lookback = time.Duration(s.LookbackDays) * 24 * time.Hour
		}
		for _, kind := range []string{TypeSale, TypeLead} {
			if err := buildWorkspace(ctx, ws, kind, lookback); err != nil {
				logger.Warn("attribution: build",
					zap.String("workspace", ws), zap.String("type", kind), zap.Error(err))
			}
		}
	}
	return nil
}

// cursorKey is the builder's keyset position: (created_at, id).
type cursorKey struct {
	At time.Time
	ID string
}

// after reports whether k sorts strictly after o in (created_at, id) order. uuid text
// in canonical lowercase form sorts the same as Postgres' bytewise uuid order.
func (k cursorKey) after(o cursorKey) bool {
	if k.At.After(o.At) {
		return true
	}
	if k.At.Before(o.At) {
		return false
	}
	return strings.ToLower(k.ID) > strings.ToLower(o.ID)
}

// advanceCursor returns the new cursor after `done` rows of an ordered batch were
// processed successfully. It never moves backwards, and stops before the first failure.
func advanceCursor(cur cursorKey, batch []cursorKey, done int) cursorKey {
	if done <= 0 || len(batch) == 0 {
		return cur
	}
	if done > len(batch) {
		done = len(batch)
	}
	last := batch[done-1]
	if last.after(cur) {
		return last
	}
	return cur
}

// conversionRow is one conversion awaiting a path.
type conversionRow struct {
	id          string
	customerID  *string
	clickID     *string
	amountMinor int64
	currency    string
	occurredAt  time.Time
	createdAt   time.Time
}

func (c conversionRow) key() cursorKey { return cursorKey{At: c.createdAt, ID: c.id} }

// buildWorkspace processes one workspace's pending conversions of one type.
func buildWorkspace(ctx context.Context, workspaceID, kind string, lookback time.Duration) error {
	cur := cursorKey{At: time.Unix(0, 0).UTC(), ID: zeroUUID}
	err := db.Pool.QueryRow(ctx,
		`SELECT cursor_at, cursor_id::text FROM attribution_build_state
		  WHERE workspace_id = $1::uuid AND conversion_type = $2`,
		workspaceID, kind).Scan(&cur.At, &cur.ID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return saveState(ctx, workspaceID, kind, cur, 0, err)
	}

	table := "sale_events"
	amountSelect := "COALESCE(e.amount_minor, e.amount), lower(COALESCE(e.currency,'usd'))"
	if kind == TypeLead {
		table = "lead_events"
		amountSelect = "0::bigint, ''::text"
	}

	processed := 0
	for batchNo := 0; batchNo < maxBatchesPerRun; batchNo++ {
		pending, err := loadPending(ctx, table, amountSelect, workspaceID, cur)
		if err != nil {
			return saveState(ctx, workspaceID, kind, cur, processed, err)
		}
		if len(pending) == 0 {
			break
		}
		keys := make([]cursorKey, len(pending))
		for i, c := range pending {
			keys[i] = c.key()
		}
		done := 0
		var buildErr error
		for _, c := range pending {
			if _, err := buildPath(ctx, workspaceID, kind, c, lookback); err != nil {
				buildErr = fmt.Errorf("conversion %s: %w", c.id, err)
				break
			}
			done++
		}
		processed += done
		cur = advanceCursor(cur, keys, done)
		if buildErr != nil {
			return saveState(ctx, workspaceID, kind, cur, processed, buildErr)
		}
		if len(pending) < batchSize {
			break
		}
	}
	return saveState(ctx, workspaceID, kind, cur, processed, nil)
}

func loadPending(ctx context.Context, table, amountSelect, workspaceID string, cur cursorKey) ([]conversionRow, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT e.id::text, e.customer_id::text, e.click_id, `+amountSelect+`,
		       COALESCE(e.occurred_at, e.created_at), e.created_at
		  FROM `+table+` e
		 WHERE e.workspace_id = $1::uuid
		   AND (e.created_at, e.id) > ($2::timestamptz, $3::uuid)
		   AND e.created_at < NOW() - INTERVAL '`+strconv.Itoa(int(settleDelay.Seconds()))+` seconds'
		 ORDER BY e.created_at, e.id
		 LIMIT $4
	`, workspaceID, cur.At, cur.ID, batchSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []conversionRow
	for rows.Next() {
		var c conversionRow
		if err := rows.Scan(&c.id, &c.customerID, &c.clickID, &c.amountMinor, &c.currency, &c.occurredAt, &c.createdAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// saveState persists the cursor and the run outcome. Returns runErr (or the save error)
// so callers can `return saveState(...)`.
func saveState(ctx context.Context, workspaceID, kind string, cur cursorKey, processed int, runErr error) error {
	var errText any
	if runErr != nil {
		errText = truncate(runErr.Error(), 500)
	}
	// A cancelled context cannot write; use a short detached one so the error still lands.
	wctx := ctx
	if ctx.Err() != nil {
		var cancel context.CancelFunc
		wctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}
	_, err := db.Pool.Exec(wctx, `
		INSERT INTO attribution_build_state
			(workspace_id, conversion_type, cursor_at, cursor_id, last_run_at, last_error, processed_total)
		VALUES ($1::uuid, $2, $3, $4::uuid, NOW(), $5, $6)
		ON CONFLICT (workspace_id, conversion_type)
		DO UPDATE SET cursor_at = EXCLUDED.cursor_at,
		              cursor_id = EXCLUDED.cursor_id,
		              last_run_at = NOW(),
		              last_error = EXCLUDED.last_error,
		              processed_total = attribution_build_state.processed_total + EXCLUDED.processed_total
	`, workspaceID, kind, cur.At, cur.ID, errText, processed)
	if runErr != nil {
		return runErr
	}
	return err
}

// touch is one resolved click in a path, before positional fields are computed.
type touch struct {
	clickID      string
	linkID       *string
	campaignID   *string
	source       string
	medium       string
	utmCampaign  string
	channel      string
	country      string
	device       string
	referrerHost string
	occurredAt   time.Time
	isDirect     bool
	unattributed bool
}

// ledgerRow is one row to insert into attribution_touches.
type ledgerRow struct {
	t             touch
	index, total  int
	lastNonDirect bool
	daysBefore    float64
}

// planPath turns collected touches into ledger rows: chronological order, cap to the
// newest maxTouchesPerPath, positions, last-non-direct flag, recency. A conversion with
// no touches gets one synthetic unattributed row (weight 1 under every model), so
// totals always match real conversions. Pure.
func planPath(touches []touch, conversionAt time.Time) []ledgerRow {
	if len(touches) == 0 {
		return []ledgerRow{{
			t: touch{
				source:       UnattributedSource,
				channel:      "(none)",
				occurredAt:   conversionAt,
				isDirect:     true,
				unattributed: true,
			},
			index: 0, total: 1,
		}}
	}
	ts := make([]touch, len(touches))
	copy(ts, touches)
	sortTouches(ts)
	if len(ts) > maxTouchesPerPath {
		ts = ts[len(ts)-maxTouchesPerPath:]
	}
	lastNonDirect := -1
	for i := len(ts) - 1; i >= 0; i-- {
		if !ts[i].isDirect {
			lastNonDirect = i
			break
		}
	}
	out := make([]ledgerRow, len(ts))
	for i, t := range ts {
		days := conversionAt.Sub(t.occurredAt).Hours() / 24
		if days < 0 {
			days = 0
		}
		out[i] = ledgerRow{t: t, index: i, total: len(ts), lastNonDirect: i == lastNonDirect, daysBefore: days}
	}
	return out
}

// pathHash fingerprints everything a path is built from.
func pathHash(kind string, c conversionRow, lookback time.Duration, rows []ledgerRow) string {
	h := sha256.New()
	w := func(parts ...string) {
		for _, p := range parts {
			h.Write([]byte(p))
			h.Write([]byte{0})
		}
	}
	w(pathHashVersion, kind, c.id, deref(c.customerID), deref(c.clickID),
		strconv.FormatInt(c.amountMinor, 10), c.currency,
		c.occurredAt.UTC().Format(time.RFC3339Nano), lookback.String())
	for _, r := range rows {
		t := r.t
		w(t.clickID, deref(t.linkID), deref(t.campaignID), t.source, t.medium, t.utmCampaign,
			t.channel, t.country, t.device, t.referrerHost,
			t.occurredAt.UTC().Format(time.RFC3339Nano),
			strconv.FormatBool(t.isDirect), strconv.FormatBool(t.unattributed))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// buildPath reconstructs and stores one conversion's touch path. Returns whether the
// ledger was rewritten (false when the stored path is already identical).
func buildPath(ctx context.Context, workspaceID, kind string, c conversionRow, lookback time.Duration) (bool, error) {
	touches, err := collectTouches(ctx, workspaceID, c, lookback)
	if err != nil {
		return false, err
	}
	rows := planPath(touches, c.occurredAt)
	hash := pathHash(kind, c, lookback, rows)

	var existing *string
	err = db.Pool.QueryRow(ctx,
		`SELECT path_hash FROM attribution_touches
		  WHERE conversion_type = $1 AND conversion_id = $2::uuid LIMIT 1`,
		kind, c.id).Scan(&existing)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	if existing != nil && *existing == hash {
		return false, nil
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx,
		`DELETE FROM attribution_touches WHERE conversion_type = $1 AND conversion_id = $2::uuid`,
		kind, c.id); err != nil {
		return false, err
	}
	sql, args := touchInsertSQL(workspaceID, kind, c, hash, rows)
	if _, err := tx.Exec(ctx, sql, args...); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// touchColumns is the insert column list; touchInsertSQL emits one VALUES tuple per row.
var touchColumns = []string{
	"workspace_id", "conversion_id", "conversion_type", "conversion_at", "customer_id",
	"amount_minor", "currency", "click_id", "link_id", "campaign_id",
	"source", "medium", "channel", "occurred_at",
	"touch_index", "total_touches", "is_direct", "is_last_non_direct", "days_before",
	"utm_campaign", "country", "device", "referrer_host", "is_unattributed", "path_hash",
}

// touchCasts gives each column's placeholder cast (uuid columns arrive as text).
var touchCasts = map[string]string{
	"workspace_id": "::uuid", "conversion_id": "::uuid", "customer_id": "::uuid",
	"click_id": "::uuid", "link_id": "::uuid", "campaign_id": "::uuid",
}

// touchInsertSQL builds a single multi-row INSERT for a whole path. 25 columns x at
// most 50 rows stays far below Postgres' 65535-parameter limit.
func touchInsertSQL(workspaceID, kind string, c conversionRow, hash string, rows []ledgerRow) (string, []any) {
	var b strings.Builder
	b.WriteString("INSERT INTO attribution_touches (")
	b.WriteString(strings.Join(touchColumns, ", "))
	b.WriteString(") VALUES ")
	args := make([]any, 0, len(rows)*len(touchColumns))
	n := 0
	for i, r := range rows {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString("(")
		for j, col := range touchColumns {
			if j > 0 {
				b.WriteString(", ")
			}
			n++
			b.WriteString("$" + strconv.Itoa(n) + touchCasts[col])
		}
		b.WriteString(")")
		t := r.t
		args = append(args,
			workspaceID, c.id, kind, c.occurredAt, c.customerID,
			c.amountMinor, c.currency, nilIfEmpty(t.clickID), t.linkID, t.campaignID,
			t.source, t.medium, t.channel, t.occurredAt,
			r.index, r.total, t.isDirect, r.lastNonDirect, r.daysBefore,
			t.utmCampaign, t.country, t.device, t.referrerHost, t.unattributed, hash,
		)
	}
	return b.String(), args
}

// touchSelect is shared by both sources: one click joined to its link (via link_id,
// else short_code) and the link's primary campaign, scoped to the workspace.
const touchSelect = `
	SELECT ae.id::text, l.id::text, c.id::text,
	       COALESCE(l.utm_source,''), COALESCE(l.utm_medium,''), COALESCE(l.utm_campaign,''),
	       COALESCE(l.destination_url, l.original_url, ''),
	       COALESCE(CASE WHEN c.deleted_at IS NULL THEN c.utm_source END,''),
	       COALESCE(CASE WHEN c.deleted_at IS NULL THEN c.utm_medium END,''),
	       COALESCE(CASE WHEN c.deleted_at IS NULL THEN c.utm_campaign END,''),
	       COALESCE(ae.ad_click_ids::text,''),
	       COALESCE(ae.referer,''), COALESCE(ae.channel,''),
	       COALESCE(ae.country,''), COALESCE(ae.device,''), ae.created_at`

// touchJoins: the campaign must be in the link's own workspace. Older backfills copied
// primary_campaign_id across workspaces, and such a campaign must not
// take this workspace's credit. A deleted campaign keeps its credit by id but
// gives no UTMs, as before.
const touchJoins = `
	  JOIN links l ON ((ae.link_id IS NOT NULL AND l.id = ae.link_id)
	                OR (ae.link_id IS NULL AND l.short_code = ae.short_code))
	  LEFT JOIN campaigns c ON c.id = l.primary_campaign_id AND c.workspace_id = l.workspace_id`

// collectTouches finds every click attributable to this conversion.
//
//  1. The click stored on the conversion itself.
//  2. Every click by a visitor identified as this customer, newest first, so the cap
//     keeps the touches closest to the conversion.
//
// Both are workspace-scoped through the link (and the event's own workspace_id when
// set), bounded by the lookback window and exclude bot traffic.
func collectTouches(ctx context.Context, workspaceID string, c conversionRow, lookback time.Duration) ([]touch, error) {
	if lookback <= 0 {
		lookback = lookbackWindow
	}
	since := c.occurredAt.Add(-lookback)
	seen := map[string]bool{}
	var out []touch

	scan := func(rows pgx.Rows) error {
		defer rows.Close()
		for rows.Next() {
			var clickID string
			var linkID, campaignID *string
			var in touchInputs
			var channel, country, device string
			var at time.Time
			if err := rows.Scan(&clickID, &linkID, &campaignID,
				&in.LinkSource, &in.LinkMedium, &in.LinkCampaign, &in.DestinationURL,
				&in.CampaignSource, &in.CampaignMedium, &in.CampaignCampaign,
				&in.AdClickIDsJSON, &in.Referrer, &channel, &country, &device, &at); err != nil {
				return err
			}
			if seen[clickID] {
				continue
			}
			seen[clickID] = true
			cl := classifyTouch(in)
			out = append(out, touch{
				clickID:      clickID,
				linkID:       linkID,
				campaignID:   campaignID,
				source:       cl.Source,
				medium:       cl.Medium,
				utmCampaign:  cl.Campaign,
				channel:      channelOrDefault(channel),
				country:      strings.ToUpper(strings.TrimSpace(country)),
				device:       strings.ToLower(strings.TrimSpace(device)),
				referrerHost: cl.ReferrerHost,
				occurredAt:   at,
				isDirect:     cl.IsDirect,
			})
		}
		return rows.Err()
	}

	// Source 1: the conversion's own click.
	if c.clickID != nil && strings.TrimSpace(*c.clickID) != "" {
		if id := normalizeClickID(*c.clickID); isUUID(id) {
			rows, err := db.Pool.Query(ctx, touchSelect+`
				  FROM analytics_events ae`+touchJoins+`
				 WHERE ae.id = $1::uuid
				   AND l.workspace_id = $2::uuid
				   AND (ae.workspace_id IS NULL OR ae.workspace_id = $2::uuid)
				   AND ae.created_at >= $3
				   AND COALESCE(ae.is_bot, FALSE) = FALSE
			`, id, workspaceID, since)
			if err != nil {
				return nil, err
			}
			if err := scan(rows); err != nil {
				return nil, err
			}
		}
	}

	// Source 2: everything this customer's visitors did in the window, newest first.
	if c.customerID != nil && *c.customerID != "" {
		rows, err := db.Pool.Query(ctx, touchSelect+`
			  FROM visitors v
			  JOIN analytics_events ae ON ae.visitor_id = v.visitor_id`+touchJoins+`
			 WHERE v.workspace_id = $1::uuid
			   AND v.customer_id = $2::uuid
			   AND l.workspace_id = $1::uuid
			   AND (ae.workspace_id IS NULL OR ae.workspace_id = $1::uuid)
			   AND ae.created_at >= $3 AND ae.created_at <= $4
			   AND COALESCE(ae.is_bot, FALSE) = FALSE
			 ORDER BY ae.created_at DESC, ae.id DESC
			 LIMIT $5
		`, workspaceID, *c.customerID, since, c.occurredAt, maxTouchesPerPath*2)
		if err != nil {
			return nil, err
		}
		if err := scan(rows); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func channelOrDefault(c string) string {
	if c = strings.TrimSpace(c); c != "" {
		return c
	}
	return "link"
}

// sortTouches orders touches chronologically, breaking ties on click id so the
// resulting positions are deterministic across rebuilds.
func sortTouches(ts []touch) {
	for i := 1; i < len(ts); i++ {
		for j := i; j > 0; j-- {
			a, b := ts[j-1], ts[j]
			if a.occurredAt.Before(b.occurredAt) ||
				(a.occurredAt.Equal(b.occurredAt) && a.clickID <= b.clickID) {
				break
			}
			ts[j-1], ts[j] = ts[j], ts[j-1]
		}
	}
}

// normalizeClickID accepts either click-id wire form and returns the canonical uuid.
func normalizeClickID(raw string) string {
	if id, ok := analytics.DecodeClickID(raw); ok {
		return id.String()
	}
	return strings.ToLower(strings.TrimSpace(raw))
}

// isUUID is a cheap shape check so a garbage click_id cannot fail the ::uuid cast and
// stall the whole batch.
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
				return false
			}
		}
	}
	return true
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func nilIfEmpty(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
