package attribution

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Old backfills could set a link's primary_campaign_id to another
// workspace's campaign. That campaign must get no credit and give no UTMs, and
// a report must not show its name.
func TestPGForeignPrimaryCampaignGetsNoCredit(t *testing.T) {
	h := newPGHarness(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := h.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	// collectTouches reads clicks, which the shared stubs do not model.
	exec(`ALTER TABLE links ADD COLUMN workspace_id UUID, ADD COLUMN primary_campaign_id UUID,
		ADD COLUMN utm_source TEXT, ADD COLUMN utm_medium TEXT, ADD COLUMN utm_campaign TEXT,
		ADD COLUMN destination_url TEXT, ADD COLUMN original_url TEXT`)
	exec(`ALTER TABLE campaigns ADD COLUMN utm_source TEXT, ADD COLUMN utm_medium TEXT, ADD COLUMN utm_campaign TEXT`)
	exec(`CREATE TABLE analytics_events (id UUID PRIMARY KEY, workspace_id UUID, link_id UUID,
		short_code TEXT, visitor_id TEXT, ad_click_ids JSONB, referer TEXT, channel TEXT,
		country TEXT, device TEXT, is_bot BOOLEAN, created_at TIMESTAMPTZ)`)

	other, foreign, own := uuid.NewString(), uuid.NewString(), uuid.NewString()
	link, click := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO workspaces (id) VALUES ($1::uuid)`, other)
	exec(`INSERT INTO campaigns (id, workspace_id, name, utm_source) VALUES ($1::uuid, $2::uuid, 'Theirs', 'their-source')`, foreign, other)
	exec(`INSERT INTO campaigns (id, workspace_id, name, utm_source) VALUES ($1::uuid, $2::uuid, 'Ours', 'our-source')`, own, h.wsID)
	exec(`INSERT INTO links (id, short_code, workspace_id, primary_campaign_id) VALUES ($1::uuid, 'x1', $2::uuid, $3::uuid)`, link, h.wsID, foreign)
	exec(`INSERT INTO analytics_events (id, workspace_id, link_id, short_code, created_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'x1', NOW() - INTERVAL '1 hour')`, click, h.wsID, link)

	touchFor := func() touch {
		t.Helper()
		touches, err := collectTouches(ctx, h.wsID, conversionRow{id: uuid.NewString(), clickID: &click, occurredAt: time.Now()}, 0)
		if err != nil || len(touches) != 1 {
			t.Fatalf("collectTouches = %d touches, %v", len(touches), err)
		}
		return touches[0]
	}
	if got := touchFor(); got.campaignID != nil || got.source == "their-source" {
		t.Errorf("foreign campaign credited: campaign=%v source=%q", got.campaignID, got.source)
	}
	exec(`UPDATE links SET primary_campaign_id = $2::uuid WHERE id = $1::uuid`, link, own)
	if got := touchFor(); got.campaignID == nil || *got.campaignID != own || got.source != "our-source" {
		t.Errorf("own campaign not credited: campaign=%v source=%q", got.campaignID, got.source)
	}

	// A touch already in the ledger with the foreign id shows no campaign name.
	since, until := testWindow()
	h.seedConversion(t, uuid.NewString(), "sale", 5000, time.Now().Add(-time.Hour),
		[]seedTouch{{source: "x", campaignID: foreign}})
	rows, err := Credit(ctx, pgQuery(h.wsID, since, until), ModelLastTouch, DimensionCampaign, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Label == "Theirs" {
			t.Errorf("report shows another workspace's campaign name: %+v", r)
		}
	}
}
