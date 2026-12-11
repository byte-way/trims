package attribution

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/byte-way/trims/server/internal/db"
)

// Postgres integration tests for the attribution SQL.
//
// Why these exist. The attribution weight expressions are SQL, executed by Postgres.
// The unit tests in attribution_test.go verify the model spec via an independent Go
// reference implementation, but they cannot verify that the SQL is a faithful
// translation of that spec, and a wrong translation would misallocate
// revenue while every number still looked plausible. That is the worst failure class
// available for an analytics product, so it gets a real database.
//
// How to run:
//
//	$env:TRIMS_TEST_DATABASE_URL = "postgres://user:pass@localhost:5432/trims_test"
//	go test ./internal/attribution/... -run TestPG -v
//
// If the variable is unset these tests skip, and skipped means unverified. A green
// `go test ./...` on a machine with no database says nothing about the SQL below.
//
// Isolation. Each run creates a throwaway schema, points a dedicated pool at it via
// search_path, and drops it afterwards. Nothing touches an existing table, so this is
// safe to run against a local database that has other data, though a dedicated test
// database is still the right habit.
//
// Schema under test. attribution_touches is created from the real migration file
// (065), not from DDL copied into this test, so the table under test cannot drift away
// from what production will have. The parent tables it references (workspaces,
// customers, campaigns, links, sale_events) are minimal stubs: they are not what is
// being tested, only what the foreign keys and reporting joins require.
//
// What is not covered here, stated so the coverage claim is accurate: the builder's own
// reconstruction of a path from clicks (collectTouches / buildPath). These tests seed
// the ledger directly with known values in order to isolate the weighting maths. The
// builder's ordering and classification logic is unit-tested separately.

// pgHarness owns the throwaway schema and the pool pointed at it.
type pgHarness struct {
	schema  string
	pool    *pgxpool.Pool
	restore *pgxpool.Pool
	wsID    string
	custID  string
}

// newPGHarness prepares an isolated schema, or skips the test when no database is
// configured.
func newPGHarness(t *testing.T) *pgHarness {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TRIMS_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TRIMS_TEST_DATABASE_URL is not set — the attribution SQL is UNVERIFIED in this run. " +
			"Set it to a Postgres DSN to exercise these tests.")
	}
	ctx := context.Background()

	schema := fmt.Sprintf("trims_attr_test_%d_%d", time.Now().UnixNano(), rand.Intn(10000))

	// DDL runs on its own connection in simple-protocol mode, because the migration
	// file is a multi-statement script and pgx's default extended protocol rejects
	// those. The pool used by the code under test keeps the DEFAULT mode,
	// so the queries being tested run exactly as they will in production.
	ddlCfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse DSN: %v", err)
	}
	ddlCfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	ddlConn, err := pgx.ConnectConfig(ctx, ddlCfg)
	if err != nil {
		t.Skipf("cannot reach TRIMS_TEST_DATABASE_URL (%v) — attribution SQL UNVERIFIED", err)
	}
	defer ddlConn.Close(ctx)

	if _, err := ddlConn.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	// pgcrypto/gen_random_uuid is needed by the migration's DEFAULTs. Built in from
	// Postgres 13; the extension call is a no-op safety net for older servers.
	_, _ = ddlConn.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pgcrypto")

	if _, err := ddlConn.Exec(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatalf("set search_path: %v", err)
	}

	// Minimal stubs for the tables attribution_touches references and the reports join
	// to. Only the columns the attribution queries read.
	stubs := `
		CREATE TABLE workspaces (
			id UUID PRIMARY KEY,
			deleted_at TIMESTAMPTZ
		);
		CREATE TABLE customers (
			id UUID PRIMARY KEY,
			name TEXT,
			email TEXT
		);
		CREATE TABLE campaigns (
			id UUID PRIMARY KEY,
			workspace_id UUID,
			name TEXT,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			deleted_at TIMESTAMPTZ
		);
		CREATE TABLE links (
			id UUID PRIMARY KEY,
			short_code TEXT,
			deleted_at TIMESTAMPTZ
		);
		CREATE TABLE sale_events (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL,
			customer_id UUID,
			amount BIGINT NOT NULL DEFAULT 0,
			amount_minor BIGINT,
			currency TEXT NOT NULL DEFAULT 'usd',
			occurred_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE TABLE lead_events (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL,
			customer_id UUID,
			occurred_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
	`
	if _, err := ddlConn.Exec(ctx, stubs); err != nil {
		t.Fatalf("create stub tables: %v", err)
	}

	// The real migrations, so attribution_touches DDL cannot drift from production.
	// 077 adds the columns the reports now read (is_unattributed, currency, ...).
	for _, name := range []string{"065_multitouch_attribution.sql", "077_attribution_hardening.sql"} {
		migration, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatalf("read migration %s: %v", name, err)
		}
		if _, err := ddlConn.Exec(ctx, string(migration)); err != nil {
			t.Fatalf("apply migration %s: %v", name, err)
		}
	}

	// The pool the code under test will use, pinned to the throwaway schema.
	poolCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse pool DSN: %v", err)
	}
	if poolCfg.ConnConfig.RuntimeParams == nil {
		poolCfg.ConnConfig.RuntimeParams = map[string]string{}
	}
	poolCfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		t.Fatalf("create test pool: %v", err)
	}

	h := &pgHarness{schema: schema, pool: pool, restore: db.Pool}
	db.Pool = pool

	// A workspace and a customer every test can attach rows to.
	h.wsID = uuid.NewString()
	h.custID = uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO workspaces (id) VALUES ($1::uuid)`, h.wsID); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO customers (id, name, email) VALUES ($1::uuid, 'Test Customer', 'c@example.com')`,
		h.custID); err != nil {
		t.Fatalf("seed customer: %v", err)
	}

	t.Cleanup(func() {
		db.Pool = h.restore
		pool.Close()
		cleanupCfg, err := pgx.ParseConfig(dsn)
		if err != nil {
			return
		}
		cleanupCfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
		c, err := pgx.ConnectConfig(context.Background(), cleanupCfg)
		if err != nil {
			return
		}
		defer c.Close(context.Background())
		_, _ = c.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
	})
	return h
}

// seedTouch describes one touch to insert, in the order given.
type seedTouch struct {
	source     string
	isDirect   bool
	daysBefore float64
	channel    string
	campaignID string
	linkID     string
}

// seedConversion writes one conversion's complete path.
//
// touch_index, total_touches and is_last_non_direct are computed here the same way the
// builder computes them. That is deliberate: these tests isolate the weighting maths by
// providing a ledger known to be correct, so a failure points at the SQL rather than at
// path reconstruction.
func (h *pgHarness) seedConversion(t *testing.T, convID string, kind string, revenueMinor int64, convAt time.Time, touches []seedTouch) {
	t.Helper()
	ctx := context.Background()

	lastNonDirect := -1
	for i := len(touches) - 1; i >= 0; i-- {
		if !touches[i].isDirect {
			lastNonDirect = i
			break
		}
	}
	for i, tc := range touches {
		ch := tc.channel
		if ch == "" {
			ch = "link"
		}
		var campaignArg, linkArg any
		if tc.campaignID != "" {
			campaignArg = tc.campaignID
		}
		if tc.linkID != "" {
			linkArg = tc.linkID
		}
		_, err := h.pool.Exec(ctx, `
			INSERT INTO attribution_touches
				(workspace_id, conversion_id, conversion_type, conversion_at, customer_id,
				 amount_minor, currency, click_id, link_id, campaign_id,
				 source, medium, channel, occurred_at,
				 touch_index, total_touches, is_direct, is_last_non_direct, days_before)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5::uuid,
			        $6, 'usd', $7::uuid, $8::uuid, $9::uuid,
			        $10, '', $11, $12,
			        $13, $14, $15, $16, $17)
		`, h.wsID, convID, kind, convAt, h.custID,
			revenueMinor, uuid.NewString(), linkArg, campaignArg,
			tc.source, ch, convAt.Add(-time.Duration(tc.daysBefore*24)*time.Hour),
			i, len(touches), tc.isDirect, i == lastNonDirect, tc.daysBefore)
		if err != nil {
			t.Fatalf("seed touch %d: %v", i, err)
		}
	}
}

// creditBySource runs Credit and returns a source -> revenue map for easy assertions.
func creditBySource(t *testing.T, wsID, model string, since, until time.Time) (map[string]int64, map[string]float64, int64) {
	t.Helper()
	rows, err := Credit(context.Background(), pgQuery(wsID, since, until), model, DimensionSource, 200)
	if err != nil {
		t.Fatalf("Credit(%s): %v", model, err)
	}
	rev := map[string]int64{}
	conv := map[string]float64{}
	var total int64
	for _, r := range rows {
		rev[r.Key] = r.RevenueMinor
		conv[r.Key] = r.Conversions
		total += r.RevenueMinor
	}
	return rev, conv, total
}

func testWindow() (time.Time, time.Time) {
	now := time.Now().UTC()
	return now.AddDate(0, 0, -60), now.AddDate(0, 0, 1)
}

// Per-model allocation

// TestPGModelAllocationFourTouch is the core assertion: a four-touch path with known
// positions must be split exactly as each model specifies.
//
// Path: google(3d) -> newsletter(2d) -> facebook(1d) -> direct(0d)
// Revenue: $100.00 (10000 minor units), chosen because it divides cleanly under every
// model so an exact assertion is possible without rounding tolerance.
func TestPGModelAllocationFourTouch(t *testing.T) {
	h := newPGHarness(t)
	since, until := testWindow()
	convAt := time.Now().UTC().AddDate(0, 0, -1)

	h.seedConversion(t, uuid.NewString(), "sale", 10000, convAt, []seedTouch{
		{source: "google", daysBefore: 3},
		{source: "newsletter", daysBefore: 2},
		{source: "facebook", daysBefore: 1},
		{source: "direct", isDirect: true, daysBefore: 0},
	})

	t.Run("first_touch", func(t *testing.T) {
		rev, conv, total := creditBySource(t, h.wsID, ModelFirstTouch, since, until)
		if rev["google"] != 10000 {
			t.Errorf("google got %d, want all 10000", rev["google"])
		}
		for _, s := range []string{"newsletter", "facebook", "direct"} {
			if rev[s] != 0 {
				t.Errorf("%s got %d, want 0", s, rev[s])
			}
		}
		if conv["google"] != 1 {
			t.Errorf("google conversions = %v, want 1", conv["google"])
		}
		if total != 10000 {
			t.Errorf("total = %d, want 10000", total)
		}
	})

	t.Run("last_touch", func(t *testing.T) {
		rev, _, total := creditBySource(t, h.wsID, ModelLastTouch, since, until)
		// Direct is the last touch and last-click credits it, unlike last-non-direct.
		if rev["direct"] != 10000 {
			t.Errorf("direct got %d, want all 10000", rev["direct"])
		}
		if rev["facebook"] != 0 {
			t.Errorf("facebook got %d, want 0", rev["facebook"])
		}
		if total != 10000 {
			t.Errorf("total = %d, want 10000", total)
		}
	})

	t.Run("last_non_direct", func(t *testing.T) {
		rev, _, total := creditBySource(t, h.wsID, ModelLastNonDirect, since, until)
		// The default model skips the trailing direct visit and credits the
		// campaign that brought them in.
		if rev["facebook"] != 10000 {
			t.Errorf("facebook got %d, want all 10000", rev["facebook"])
		}
		if rev["direct"] != 0 {
			t.Errorf("direct got %d, want 0 under last-non-direct", rev["direct"])
		}
		if total != 10000 {
			t.Errorf("total = %d, want 10000", total)
		}
	})

	t.Run("linear", func(t *testing.T) {
		rev, conv, total := creditBySource(t, h.wsID, ModelLinear, since, until)
		for _, s := range []string{"google", "newsletter", "facebook", "direct"} {
			if rev[s] != 2500 {
				t.Errorf("%s got %d, want 2500 (an even quarter)", s, rev[s])
			}
			if conv[s] != 0.25 {
				t.Errorf("%s conversions = %v, want 0.25", s, conv[s])
			}
		}
		if total != 10000 {
			t.Errorf("total = %d, want 10000", total)
		}
	})

	t.Run("position_based", func(t *testing.T) {
		rev, _, total := creditBySource(t, h.wsID, ModelPositionBased, since, until)
		// 40 / 10 / 10 / 40 for a four-touch path: the middle 20% split across two.
		if rev["google"] != 4000 {
			t.Errorf("first touch got %d, want 4000 (40%%)", rev["google"])
		}
		if rev["direct"] != 4000 {
			t.Errorf("last touch got %d, want 4000 (40%%)", rev["direct"])
		}
		if rev["newsletter"] != 1000 || rev["facebook"] != 1000 {
			t.Errorf("middle touches got %d/%d, want 1000 each",
				rev["newsletter"], rev["facebook"])
		}
		if total != 10000 {
			t.Errorf("total = %d, want 10000", total)
		}
	})

	t.Run("time_decay_is_monotonic", func(t *testing.T) {
		rev, _, total := creditBySource(t, h.wsID, ModelTimeDecay, since, until)
		// Exact values depend on the 7-day half-life; what must hold is that a touch
		// closer to the conversion never receives less credit than an older one.
		// Asserting the ordering rather than hard-coded decimals keeps the test
		// meaningful if the half-life is ever retuned.
		if !(rev["direct"] >= rev["facebook"] &&
			rev["facebook"] >= rev["newsletter"] &&
			rev["newsletter"] >= rev["google"]) {
			t.Errorf("time decay not monotonic by recency: google=%d newsletter=%d facebook=%d direct=%d",
				rev["google"], rev["newsletter"], rev["facebook"], rev["direct"])
		}
		// And the oldest touch must get strictly less than the newest, or the model is
		// behaving like linear.
		if rev["google"] >= rev["direct"] {
			t.Errorf("time decay gave the oldest touch (%d) at least as much as the newest (%d)",
				rev["google"], rev["direct"])
		}
		if total < 9995 || total > 10005 {
			t.Errorf("total = %d, want ~10000", total)
		}
	})
}

// The revenue-conservation invariant

// TestPGRevenueConservation is the most important test in this file.
//
// For every model and every path shape, the credited revenue must add up to the real
// revenue. A model that changes the total rather than its distribution is not an
// attribution model; it is a bug that presents as an insight. This sweeps the shapes
// most likely to break that: single touch, two touches, an odd count, a long path, an
// all-direct path, and a first-touch-only-non-direct path.
func TestPGRevenueConservation(t *testing.T) {
	h := newPGHarness(t)
	since, until := testWindow()
	convAt := time.Now().UTC().AddDate(0, 0, -2)

	shapes := []struct {
		name    string
		revenue int64
		touches []seedTouch
	}{
		{"single_touch", 5000, []seedTouch{
			{source: "google", daysBefore: 1},
		}},
		{"two_touches", 7500, []seedTouch{
			{source: "google", daysBefore: 4},
			{source: "facebook", daysBefore: 1},
		}},
		{"three_touches", 9000, []seedTouch{
			{source: "a", daysBefore: 5},
			{source: "b", daysBefore: 3},
			{source: "c", daysBefore: 1},
		}},
		{"long_path", 12000, []seedTouch{
			{source: "s1", daysBefore: 20}, {source: "s2", daysBefore: 18},
			{source: "s3", daysBefore: 15}, {source: "s4", daysBefore: 12},
			{source: "s5", daysBefore: 9}, {source: "s6", daysBefore: 6},
			{source: "s7", daysBefore: 3}, {source: "s8", daysBefore: 1},
		}},
		{"all_direct", 4200, []seedTouch{
			{source: "direct", isDirect: true, daysBefore: 3},
			{source: "direct", isDirect: true, daysBefore: 1},
		}},
		{"only_first_non_direct", 6600, []seedTouch{
			{source: "google", daysBefore: 6},
			{source: "direct", isDirect: true, daysBefore: 2},
			{source: "direct", isDirect: true, daysBefore: 0},
		}},
	}

	for _, shape := range shapes {
		t.Run(shape.name, func(t *testing.T) {
			// A dedicated workspace per shape so each is measured in isolation.
			ws := uuid.NewString()
			if _, err := h.pool.Exec(context.Background(),
				`INSERT INTO workspaces (id) VALUES ($1::uuid)`, ws); err != nil {
				t.Fatalf("seed workspace: %v", err)
			}
			saved := h.wsID
			h.wsID = ws
			h.seedConversion(t, uuid.NewString(), "sale", shape.revenue, convAt, shape.touches)
			h.wsID = saved

			for _, m := range Models() {
				_, _, total := creditBySource(t, ws, m.ID, since, until)
				// Tolerance is one minor unit per output row. Credit is fractional, and
				// each aggregated row is rounded to the nearest minor unit, so a split
				// that does not divide evenly can lose or gain a sub-unit per row. This
				// is a bounded, documented rounding characteristic, not drift: the bound
				// does not grow with the number of conversions, only with the number of
				// distinct dimension values shown.
				tolerance := int64(len(shape.touches))
				if diff := total - shape.revenue; diff > tolerance || diff < -tolerance {
					t.Errorf("model %s: credited %d but real revenue is %d (diff %d, tolerance %d)",
						m.ID, total, shape.revenue, diff, tolerance)
				}
			}
		})
	}
}

// An all-direct path must not vanish. Without the fallback in the last-non-direct
// expression, these conversions would receive zero credit under the DEFAULT model and
// total attributed revenue would sit below real revenue.
func TestPGAllDirectPathStillCredited(t *testing.T) {
	h := newPGHarness(t)
	since, until := testWindow()
	convAt := time.Now().UTC().AddDate(0, 0, -1)

	h.seedConversion(t, uuid.NewString(), "sale", 3300, convAt, []seedTouch{
		{source: "direct", isDirect: true, daysBefore: 5},
		{source: "direct", isDirect: true, daysBefore: 2},
		{source: "direct", isDirect: true, daysBefore: 0},
	})

	rev, _, total := creditBySource(t, h.wsID, ModelLastNonDirect, since, until)
	if total != 3300 {
		t.Errorf("all-direct path credited %d, want the full 3300 — revenue must never vanish", total)
	}
	if rev["direct"] != 3300 {
		t.Errorf("direct got %d, want 3300 via the fallback", rev["direct"])
	}
}

// Two-touch and one-touch paths are the position-based model's degenerate cases. Getting
// them wrong loses 20% of revenue while every visible number still looks reasonable.
func TestPGPositionBasedDegenerateePaths(t *testing.T) {
	h := newPGHarness(t)
	since, until := testWindow()
	convAt := time.Now().UTC().AddDate(0, 0, -1)

	t.Run("single_touch_gets_everything", func(t *testing.T) {
		ws := uuid.NewString()
		_, _ = h.pool.Exec(context.Background(), `INSERT INTO workspaces (id) VALUES ($1::uuid)`, ws)
		saved := h.wsID
		h.wsID = ws
		h.seedConversion(t, uuid.NewString(), "sale", 10000, convAt, []seedTouch{
			{source: "solo", daysBefore: 1},
		})
		h.wsID = saved

		rev, _, total := creditBySource(t, ws, ModelPositionBased, since, until)
		if rev["solo"] != 10000 || total != 10000 {
			t.Errorf("single touch got %d (total %d), want the full 10000 — not 80%%", rev["solo"], total)
		}
	})

	t.Run("two_touches_split_evenly", func(t *testing.T) {
		ws := uuid.NewString()
		_, _ = h.pool.Exec(context.Background(), `INSERT INTO workspaces (id) VALUES ($1::uuid)`, ws)
		saved := h.wsID
		h.wsID = ws
		h.seedConversion(t, uuid.NewString(), "sale", 10000, convAt, []seedTouch{
			{source: "first", daysBefore: 3},
			{source: "second", daysBefore: 1},
		})
		h.wsID = saved

		rev, _, total := creditBySource(t, ws, ModelPositionBased, since, until)
		if rev["first"] != 5000 || rev["second"] != 5000 {
			t.Errorf("two touches got %d/%d, want 5000/5000 — not 40/40 which would lose 20%%",
				rev["first"], rev["second"])
		}
		if total != 10000 {
			t.Errorf("total = %d, want 10000", total)
		}
	})
}

// Leads carry no money. They must still be counted as conversions, and must contribute
// zero revenue rather than being dropped from the report entirely.
func TestPGLeadsCountWithoutRevenue(t *testing.T) {
	h := newPGHarness(t)
	since, until := testWindow()
	convAt := time.Now().UTC().AddDate(0, 0, -1)

	h.seedConversion(t, uuid.NewString(), "lead", 0, convAt, []seedTouch{
		{source: "google", daysBefore: 2},
		{source: "facebook", daysBefore: 1},
	})

	rows, err := Credit(context.Background(), pgQuery(h.wsID, since, until), ModelLinear, DimensionSource, 50)
	if err != nil {
		t.Fatalf("Credit: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected both sources present, got %d rows", len(rows))
	}
	for _, r := range rows {
		if r.RevenueMinor != 0 {
			t.Errorf("%s revenue = %d, want 0 for a lead", r.Key, r.RevenueMinor)
		}
		if r.Conversions != 0.5 {
			t.Errorf("%s conversions = %v, want 0.5", r.Key, r.Conversions)
		}
	}
}

// Aggregation across conversions

// Multiple conversions must aggregate, and each conversion's weights must normalise
// within its own path. A global (rather than per-conversion) normalisation would make a
// long path steal credit from a short one.
func TestPGMultipleConversionsNormalizeIndependently(t *testing.T) {
	h := newPGHarness(t)
	since, until := testWindow()
	base := time.Now().UTC().AddDate(0, 0, -3)

	// Conversion A: one touch, $50 -> google gets all of it.
	h.seedConversion(t, uuid.NewString(), "sale", 5000, base, []seedTouch{
		{source: "google", daysBefore: 1},
	})
	// Conversion B: four touches, $100 -> google gets a quarter under linear.
	h.seedConversion(t, uuid.NewString(), "sale", 10000, base.Add(time.Hour), []seedTouch{
		{source: "google", daysBefore: 4},
		{source: "bing", daysBefore: 3},
		{source: "reddit", daysBefore: 2},
		{source: "email", daysBefore: 1},
	})

	rev, conv, total := creditBySource(t, h.wsID, ModelLinear, since, until)
	// google: all of A (5000) + a quarter of B (2500) = 7500.
	if rev["google"] != 7500 {
		t.Errorf("google = %d, want 7500 (all of a one-touch sale plus a quarter of a four-touch one)", rev["google"])
	}
	for _, s := range []string{"bing", "reddit", "email"} {
		if rev[s] != 2500 {
			t.Errorf("%s = %d, want 2500", s, rev[s])
		}
	}
	// google appears in both: 1.0 + 0.25 conversions.
	if conv["google"] != 1.25 {
		t.Errorf("google conversions = %v, want 1.25", conv["google"])
	}
	if total != 15000 {
		t.Errorf("total = %d, want 15000 (both sales)", total)
	}
}

// The date window must exclude conversions outside it, or every report includes
// all history.
func TestPGWindowFiltering(t *testing.T) {
	h := newPGHarness(t)
	now := time.Now().UTC()

	h.seedConversion(t, uuid.NewString(), "sale", 1000, now.AddDate(0, 0, -2), []seedTouch{
		{source: "recent", daysBefore: 1},
	})
	h.seedConversion(t, uuid.NewString(), "sale", 9000, now.AddDate(0, 0, -100), []seedTouch{
		{source: "old", daysBefore: 1},
	})

	// A 7-day window must see only the recent one.
	rev, _, total := creditBySource(t, h.wsID, ModelLastTouch, now.AddDate(0, 0, -7), now.AddDate(0, 0, 1))
	if total != 1000 {
		t.Errorf("7-day window total = %d, want 1000", total)
	}
	if _, present := rev["old"]; present {
		t.Error("a conversion outside the window leaked into the report")
	}

	// A wide window must see both.
	_, _, wide := creditBySource(t, h.wsID, ModelLastTouch, now.AddDate(0, 0, -365), now.AddDate(0, 0, 1))
	if wide != 10000 {
		t.Errorf("wide window total = %d, want 10000", wide)
	}
}

// Workspace scoping: one tenant's conversions must never appear in another's report.
func TestPGWorkspaceIsolation(t *testing.T) {
	h := newPGHarness(t)
	since, until := testWindow()
	convAt := time.Now().UTC().AddDate(0, 0, -1)

	other := uuid.NewString()
	if _, err := h.pool.Exec(context.Background(),
		`INSERT INTO workspaces (id) VALUES ($1::uuid)`, other); err != nil {
		t.Fatalf("seed other workspace: %v", err)
	}

	h.seedConversion(t, uuid.NewString(), "sale", 4000, convAt, []seedTouch{{source: "mine", daysBefore: 1}})
	saved := h.wsID
	h.wsID = other
	h.seedConversion(t, uuid.NewString(), "sale", 9999, convAt, []seedTouch{{source: "theirs", daysBefore: 1}})
	h.wsID = saved

	rev, _, total := creditBySource(t, h.wsID, ModelLastTouch, since, until)
	if total != 4000 {
		t.Errorf("total = %d, want only this workspace's 4000", total)
	}
	if _, leaked := rev["theirs"]; leaked {
		t.Error("another workspace's source leaked into the report")
	}
}

// Dimensions

// Grouping by campaign and link must join correctly and label unmapped rows as unmapped
// rather than dropping them.
func TestPGDimensions(t *testing.T) {
	h := newPGHarness(t)
	since, until := testWindow()
	convAt := time.Now().UTC().AddDate(0, 0, -1)
	ctx := context.Background()

	campaignID := uuid.NewString()
	linkID := uuid.NewString()
	if _, err := h.pool.Exec(ctx,
		`INSERT INTO campaigns (id, workspace_id, name) VALUES ($1::uuid, $2::uuid, 'Summer Sale')`,
		campaignID, h.wsID); err != nil {
		t.Fatalf("seed campaign: %v", err)
	}
	if _, err := h.pool.Exec(ctx,
		`INSERT INTO links (id, short_code) VALUES ($1::uuid, 'abc123')`, linkID); err != nil {
		t.Fatalf("seed link: %v", err)
	}

	h.seedConversion(t, uuid.NewString(), "sale", 8000, convAt, []seedTouch{
		{source: "google", daysBefore: 2, campaignID: campaignID, linkID: linkID, channel: "link"},
		// A touch with no campaign and no link: must appear, labelled, not be dropped.
		{source: "direct", isDirect: true, daysBefore: 0, channel: "qr"},
	})

	t.Run("campaign", func(t *testing.T) {
		rows, err := Credit(ctx, pgQuery(h.wsID, since, until), ModelLinear, DimensionCampaign, 50)
		if err != nil {
			t.Fatalf("Credit: %v", err)
		}
		var named, unmapped bool
		var total int64
		for _, r := range rows {
			total += r.RevenueMinor
			if r.Label == "Summer Sale" {
				named = true
			}
			if r.Label == "No campaign" {
				unmapped = true
			}
		}
		if !named {
			t.Error("campaign name was not resolved")
		}
		if !unmapped {
			t.Error("a touch with no campaign must be labelled, not dropped")
		}
		if total != 8000 {
			t.Errorf("campaign dimension total = %d, want 8000", total)
		}
	})

	t.Run("link", func(t *testing.T) {
		rows, err := Credit(ctx, pgQuery(h.wsID, since, until), ModelLinear, DimensionLink, 50)
		if err != nil {
			t.Fatalf("Credit: %v", err)
		}
		var found bool
		for _, r := range rows {
			if r.Label == "abc123" {
				found = true
			}
		}
		if !found {
			t.Error("link short_code was not resolved")
		}
	})

	t.Run("channel", func(t *testing.T) {
		rows, err := Credit(ctx, pgQuery(h.wsID, since, until), ModelLinear, DimensionChannel, 50)
		if err != nil {
			t.Fatalf("Credit: %v", err)
		}
		got := map[string]int64{}
		for _, r := range rows {
			got[r.Key] = r.RevenueMinor
		}
		if got["link"] != 4000 || got["qr"] != 4000 {
			t.Errorf("channel split = link:%d qr:%d, want 4000 each", got["link"], got["qr"])
		}
	})

	// An unknown dimension must fall back to source rather than erroring or injecting.
	t.Run("unknown_dimension_falls_back", func(t *testing.T) {
		rows, err := Credit(ctx, pgQuery(h.wsID, since, until), ModelLinear, "'; DROP TABLE workspaces; --", 50)
		if err != nil {
			t.Fatalf("unknown dimension should fall back, got error: %v", err)
		}
		if len(rows) == 0 {
			t.Error("fallback returned no rows")
		}
		// Prove the table still exists, i.e. nothing was injected.
		var n int
		if err := h.pool.QueryRow(ctx, `SELECT COUNT(*) FROM workspaces`).Scan(&n); err != nil {
			t.Fatalf("workspaces table is gone or unreadable: %v", err)
		}
	})
}

// An unknown model must produce the default model's numbers, not an error and not zeros.
func TestPGUnknownModelFallsBackToDefault(t *testing.T) {
	h := newPGHarness(t)
	since, until := testWindow()
	convAt := time.Now().UTC().AddDate(0, 0, -1)

	h.seedConversion(t, uuid.NewString(), "sale", 10000, convAt, []seedTouch{
		{source: "google", daysBefore: 2},
		{source: "direct", isDirect: true, daysBefore: 0},
	})

	bogus, _, bogusTotal := creditBySource(t, h.wsID, "not_a_model", since, until)
	def, _, defTotal := creditBySource(t, h.wsID, ModelLastNonDirect, since, until)
	if bogusTotal != defTotal {
		t.Errorf("unknown model total %d != default total %d", bogusTotal, defTotal)
	}
	if bogus["google"] != def["google"] {
		t.Errorf("unknown model allocation %v != default %v", bogus, def)
	}
	if def["google"] != 10000 {
		t.Errorf("sanity: default should credit google 10000, got %d", def["google"])
	}
}

// CompareModels

// Every model must report the same total revenue. This is the invariant the UI surfaces,
// so it is asserted end to end through the real comparison function.
func TestPGCompareModelsTotalsAgree(t *testing.T) {
	h := newPGHarness(t)
	since, until := testWindow()
	base := time.Now().UTC().AddDate(0, 0, -5)

	h.seedConversion(t, uuid.NewString(), "sale", 10000, base, []seedTouch{
		{source: "google", daysBefore: 6},
		{source: "email", daysBefore: 3},
		{source: "direct", isDirect: true, daysBefore: 0},
	})
	h.seedConversion(t, uuid.NewString(), "sale", 25000, base.Add(time.Hour), []seedTouch{
		{source: "facebook", daysBefore: 10},
		{source: "google", daysBefore: 1},
	})

	totals, err := CompareModels(context.Background(), pgQuery(h.wsID, since, until), DimensionSource)
	if err != nil {
		t.Fatalf("CompareModels: %v", err)
	}
	if len(totals) != len(Models()) {
		t.Fatalf("expected %d models, got %d", len(Models()), len(totals))
	}
	const want = int64(35000)
	for _, mt := range totals {
		// Tolerance of a few minor units for fractional rounding across rows.
		if diff := mt.TotalRevenue - want; diff > 5 || diff < -5 {
			t.Errorf("model %s total = %d, want ~%d — models must split the same revenue",
				mt.Model, mt.TotalRevenue, want)
		}
		if mt.Top == "" {
			t.Errorf("model %s reported no top contributor", mt.Model)
		}
	}

	// The models must disagree on this data, otherwise the comparison feature
	// is untested by this fixture.
	tops := map[string]bool{}
	for _, mt := range totals {
		tops[mt.Top] = true
	}
	if len(tops) < 2 {
		t.Error("fixture is too simple: every model picked the same winner, so disagreement is unverified")
	}
}

// Summarize

func TestPGSummarize(t *testing.T) {
	h := newPGHarness(t)
	since, until := testWindow()
	base := time.Now().UTC().AddDate(0, 0, -4)

	// One single-touch and two multi-touch conversions.
	h.seedConversion(t, uuid.NewString(), "sale", 1000, base, []seedTouch{
		{source: "a", daysBefore: 0},
	})
	h.seedConversion(t, uuid.NewString(), "sale", 2000, base.Add(time.Hour), []seedTouch{
		{source: "a", daysBefore: 4}, {source: "b", daysBefore: 1},
	})
	h.seedConversion(t, uuid.NewString(), "sale", 3000, base.Add(2*time.Hour), []seedTouch{
		{source: "a", daysBefore: 10}, {source: "b", daysBefore: 5}, {source: "c", daysBefore: 2},
	})

	s, err := Summarize(context.Background(), pgQuery(h.wsID, since, until))
	if err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	if s.Conversions != 3 {
		t.Errorf("conversions = %d, want 3", s.Conversions)
	}
	if s.SingleTouch != 1 {
		t.Errorf("singleTouch = %d, want 1", s.SingleTouch)
	}
	if s.MultiTouch != 2 {
		t.Errorf("multiTouch = %d, want 2", s.MultiTouch)
	}
	if s.LongestPath != 3 {
		t.Errorf("longestPath = %d, want 3", s.LongestPath)
	}
	// (1 + 2 + 3) / 3 = 2
	if s.AvgTouches != 2 {
		t.Errorf("avgTouches = %v, want 2", s.AvgTouches)
	}
	// Span is the largest days_before per conversion: 0, 4, 10 -> avg 4.67.
	if s.AvgDaysToConvert < 4.6 || s.AvgDaysToConvert > 4.7 {
		t.Errorf("avgDaysToConvert = %v, want ~4.67", s.AvgDaysToConvert)
	}
}

// Journeys

func TestPGJourneys(t *testing.T) {
	h := newPGHarness(t)
	since, until := testWindow()
	base := time.Now().UTC().AddDate(0, 0, -2)

	h.seedConversion(t, uuid.NewString(), "sale", 1500, base, []seedTouch{
		{source: "short", daysBefore: 0},
	})
	h.seedConversion(t, uuid.NewString(), "sale", 4500, base.Add(time.Hour), []seedTouch{
		{source: "step1", daysBefore: 9},
		{source: "step2", daysBefore: 5},
		{source: "step3", daysBefore: 1},
	})

	journeys, err := Journeys(context.Background(), pgQuery(h.wsID, since, until), 10)
	if err != nil {
		t.Fatalf("Journeys: %v", err)
	}
	if len(journeys) != 2 {
		t.Fatalf("expected 2 journeys, got %d", len(journeys))
	}
	// Longest path first, because a one-touch journey teaches nobody anything.
	if len(journeys[0].Steps) != 3 {
		t.Errorf("longest journey should lead, got %d steps first", len(journeys[0].Steps))
	}
	// Steps must be in chronological order.
	got := []string{}
	for _, s := range journeys[0].Steps {
		got = append(got, s.Source)
	}
	if strings.Join(got, ",") != "step1,step2,step3" {
		t.Errorf("steps out of order: %v", got)
	}
	if journeys[0].RevenueMinor != 4500 {
		t.Errorf("revenue = %d, want 4500", journeys[0].RevenueMinor)
	}
	if journeys[0].CustomerEmail != "c@example.com" {
		t.Errorf("customer not joined: %q", journeys[0].CustomerEmail)
	}
	// days_before of the earliest touch is the journey span.
	if journeys[0].DaysToConvert < 8.9 || journeys[0].DaysToConvert > 9.1 {
		t.Errorf("daysToConvert = %v, want ~9", journeys[0].DaysToConvert)
	}
}

// Cohorts and LTV

// Revenue cohorts group by first purchase month and track subsequent months.
func TestPGCohorts(t *testing.T) {
	h := newPGHarness(t)
	ctx := context.Background()

	// Two customers acquired in the same month; one returns the following month.
	c1, c2 := uuid.NewString(), uuid.NewString()
	for _, c := range []string{c1, c2} {
		if _, err := h.pool.Exec(ctx, `INSERT INTO customers (id) VALUES ($1::uuid)`, c); err != nil {
			t.Fatalf("seed customer: %v", err)
		}
	}
	now := time.Now().UTC()
	// Anchor to the start of a month two months back so the arithmetic is unambiguous
	// regardless of when the test runs.
	m0 := time.Date(now.Year(), now.Month(), 1, 12, 0, 0, 0, time.UTC).AddDate(0, -2, 0)
	m1 := m0.AddDate(0, 1, 0)

	addSale := func(cust string, at time.Time, amount int64) {
		if _, err := h.pool.Exec(ctx, `
			INSERT INTO sale_events (workspace_id, customer_id, amount, currency, occurred_at, created_at)
			VALUES ($1::uuid, $2::uuid, $3, 'usd', $4, $4)`,
			h.wsID, cust, amount, at); err != nil {
			t.Fatalf("seed sale: %v", err)
		}
	}
	addSale(c1, m0, 10000)
	addSale(c2, m0, 5000)
	addSale(c1, m1, 7000) // c1 returns

	cohorts, err := Cohorts(ctx, Query{WorkspaceID: h.wsID, Since: CohortSince(12, time.Now()), Currency: "usd"})
	if err != nil {
		t.Fatalf("Cohorts: %v", err)
	}
	if len(cohorts) != 1 {
		t.Fatalf("expected 1 cohort, got %d: %+v", len(cohorts), cohorts)
	}
	c := cohorts[0]
	if c.Size != 2 {
		t.Errorf("cohort size = %d, want 2", c.Size)
	}
	if c.Cohort != m0.Format("2006-01") {
		t.Errorf("cohort label = %q, want %q", c.Cohort, m0.Format("2006-01"))
	}
	if c.TotalRevenueMinor != 22000 {
		t.Errorf("lifetime revenue = %d, want 22000", c.TotalRevenueMinor)
	}

	byOffset := map[int]CohortPeriod{}
	for _, p := range c.Periods {
		byOffset[p.Offset] = p
	}
	// Month 0: both active, 100%, 15000.
	if p := byOffset[0]; p.Active != 2 || p.Percent != 100 || p.RevenueMinor != 15000 {
		t.Errorf("month 0 = %+v, want 2 active / 100%% / 15000", p)
	}
	// Month 1: only c1, 50%, 7000.
	if p := byOffset[1]; p.Active != 1 || p.Percent != 50 || p.RevenueMinor != 7000 {
		t.Errorf("month 1 = %+v, want 1 active / 50%% / 7000", p)
	}
}

// LTV must attribute a customer to their first touch, and must count each customer once
// no matter how many touches they had. The distinct on is what guarantees the second
// property; without it a customer with five touches would be counted five times and
// every source's totals would be inflated.
func TestPGLTVBySourceCountsEachCustomerOnce(t *testing.T) {
	h := newPGHarness(t)
	ctx := context.Background()
	convAt := time.Now().UTC().AddDate(0, 0, -1)

	// One customer, four touches, first touch is google.
	h.seedConversion(t, uuid.NewString(), "sale", 10000, convAt, []seedTouch{
		{source: "google", daysBefore: 8},
		{source: "facebook", daysBefore: 5},
		{source: "email", daysBefore: 2},
		{source: "direct", isDirect: true, daysBefore: 0},
	})
	if _, err := h.pool.Exec(ctx, `
		INSERT INTO sale_events (workspace_id, customer_id, amount, currency, occurred_at, created_at)
		VALUES ($1::uuid, $2::uuid, 10000, 'usd', $3, $3)`,
		h.wsID, h.custID, convAt); err != nil {
		t.Fatalf("seed sale: %v", err)
	}

	rows, err := LTVBySource(ctx, Query{WorkspaceID: h.wsID, Type: "all", Currency: "usd"}, 25)
	if err != nil {
		t.Fatalf("LTVBySource: %v", err)
	}
	// Exactly one source may claim this customer: their first touch.
	if len(rows) != 1 {
		t.Fatalf("expected exactly 1 acquisition source, got %d: %+v", len(rows), rows)
	}
	if rows[0].Source != "google" {
		t.Errorf("acquisition source = %q, want google (the first touch)", rows[0].Source)
	}
	if rows[0].Customers != 1 {
		t.Errorf("customers = %d, want 1 — a multi-touch customer must not be counted per touch",
			rows[0].Customers)
	}
	if rows[0].TotalRevenueMinor != 10000 {
		t.Errorf("lifetime revenue = %d, want 10000", rows[0].TotalRevenueMinor)
	}
	if rows[0].AvgLifetimeMinor != 10000 {
		t.Errorf("avg lifetime = %d, want 10000", rows[0].AvgLifetimeMinor)
	}
	if rows[0].RepeatRate != 0 {
		t.Errorf("repeat rate = %v, want 0 for a single purchase", rows[0].RepeatRate)
	}
}

// Repeat rate must reflect customers with more than one purchase.
func TestPGLTVRepeatRate(t *testing.T) {
	h := newPGHarness(t)
	ctx := context.Background()
	convAt := time.Now().UTC().AddDate(0, 0, -1)

	// custID (from the harness) becomes a repeat buyer.
	h.seedConversion(t, uuid.NewString(), "sale", 5000, convAt, []seedTouch{
		{source: "google", daysBefore: 3},
	})
	for i := 0; i < 2; i++ {
		if _, err := h.pool.Exec(ctx, `
			INSERT INTO sale_events (workspace_id, customer_id, amount, currency, occurred_at, created_at)
			VALUES ($1::uuid, $2::uuid, 5000, 'usd', $3, $3)`,
			h.wsID, h.custID, convAt.AddDate(0, 0, -i)); err != nil {
			t.Fatalf("seed sale: %v", err)
		}
	}

	rows, err := LTVBySource(ctx, Query{WorkspaceID: h.wsID, Type: "all", Currency: "usd"}, 25)
	if err != nil {
		t.Fatalf("LTVBySource: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 source, got %d", len(rows))
	}
	if rows[0].RepeatRate != 100 {
		t.Errorf("repeat rate = %v, want 100 (the only customer bought twice)", rows[0].RepeatRate)
	}
	if rows[0].TotalRevenueMinor != 10000 {
		t.Errorf("total revenue = %d, want 10000 across both purchases", rows[0].TotalRevenueMinor)
	}
}

// Idempotency of the ledger's own constraint

// The UNIQUE (conversion_type, conversion_id, touch_index) constraint is what makes the
// builder safe to re-run. If it were missing, a rebuild would duplicate touches and
// every model would over-report revenue.
func TestPGLedgerUniqueConstraintPreventsDuplicateTouches(t *testing.T) {
	h := newPGHarness(t)
	ctx := context.Background()
	convID := uuid.NewString()
	convAt := time.Now().UTC().AddDate(0, 0, -1)

	h.seedConversion(t, convID, "sale", 10000, convAt, []seedTouch{
		{source: "google", daysBefore: 1},
	})

	// Re-inserting the same (type, id, index) must be rejected.
	_, err := h.pool.Exec(ctx, `
		INSERT INTO attribution_touches
			(workspace_id, conversion_id, conversion_type, conversion_at,
			 amount_minor, source, channel, occurred_at, touch_index, total_touches, days_before)
		VALUES ($1::uuid, $2::uuid, 'sale', $3, 10000, 'google', 'link', $3, 0, 1, 1)
	`, h.wsID, convID, convAt)
	if err == nil {
		t.Fatal("duplicate touch was accepted — a rebuild would double-count revenue")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "duplicate") &&
		!strings.Contains(strings.ToLower(err.Error()), "unique") {
		t.Errorf("expected a uniqueness violation, got: %v", err)
	}

	// And the report still shows exactly the real revenue.
	since, until := testWindow()
	_, _, total := creditBySource(t, h.wsID, ModelLastTouch, since, until)
	if total != 10000 {
		t.Errorf("total = %d, want 10000", total)
	}
}

// An empty workspace must produce empty results, not an error and not a nil slice that
// would serialise as JSON null and break the frontend's .map().
func TestPGEmptyWorkspaceReturnsEmptyNotNull(t *testing.T) {
	h := newPGHarness(t)
	since, until := testWindow()
	ctx := context.Background()

	rows, err := Credit(ctx, pgQuery(h.wsID, since, until), ModelLastNonDirect, DimensionSource, 50)
	if err != nil {
		t.Fatalf("Credit on empty workspace: %v", err)
	}
	if rows == nil {
		t.Error("Credit returned nil; must be an empty slice so it serialises as []")
	}
	if len(rows) != 0 {
		t.Errorf("expected no rows, got %d", len(rows))
	}

	journeys, err := Journeys(ctx, pgQuery(h.wsID, since, until), 10)
	if err != nil {
		t.Fatalf("Journeys on empty workspace: %v", err)
	}
	if journeys == nil {
		t.Error("Journeys returned nil; must be an empty slice")
	}

	s, err := Summarize(ctx, pgQuery(h.wsID, since, until))
	if err != nil {
		t.Fatalf("Summarize on empty workspace: %v", err)
	}
	if s.Conversions != 0 {
		t.Errorf("empty workspace reported %d conversions", s.Conversions)
	}

	cohorts, err := Cohorts(ctx, Query{WorkspaceID: h.wsID, Since: CohortSince(12, time.Now()), Currency: "usd"})
	if err != nil {
		t.Fatalf("Cohorts on empty workspace: %v", err)
	}
	if cohorts == nil {
		t.Error("Cohorts returned nil; must be an empty slice")
	}

	ltv, err := LTVBySource(ctx, Query{WorkspaceID: h.wsID, Type: "all", Currency: "usd"}, 25)
	if err != nil {
		t.Fatalf("LTVBySource on empty workspace: %v", err)
	}
	if ltv == nil {
		t.Error("LTVBySource returned nil; must be an empty slice")
	}
}

// pgQuery is the report filter these tests were written against before 077: every
// conversion type, revenue in usd.
func pgQuery(wsID string, since, until time.Time) Query {
	return Query{WorkspaceID: wsID, Since: since, Until: until, Type: "all", Currency: "usd"}
}
