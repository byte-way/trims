package addelivery

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/db"
)

// Ad-spend sync.
//
// The other half of ROI. TRIMS knows revenue from its own conversions but has no
// way to know what a campaign cost: that number lives in the ad account. This
// pulls daily per-campaign spend from Meta's Insights API into ad_spend, so campaign
// ROI is computed from a real, self-updating cost instead of a budget the user typed
// once and forgot.
//
// Separate ID from delivery. Delivery (CAPI) posts to a pixel id
// (ad_destinations.account_id). Spend comes from the ad account (act_<n>,
// ad_destinations.ad_account_id): a different Meta object, addressed by the same
// token when it carries ads_read. A destination without an ad_account_id is skipped:
// it was connected for delivery only.
//
// Re-sync is an upsert. Meta adjusts spend numbers retroactively for a day or two,
// so each run re-pulls a trailing window and overwrites by (destination, platform
// campaign, day) rather than appending: the unique index in migration 060 makes
// that a no-op-or-update, never a duplicate.
//
// Matching. A platform campaign is matched to a TRIMS campaign by exact,
// case-insensitive name. No match leaves campaign_id NULL (surfaced as "unmatched
// spend") rather than guessing: attaching spend to the wrong campaign is worse
// than showing it unattributed.

// spendSyncWindow is how many trailing days each run re-pulls. Wide enough to catch
// Meta's retroactive spend adjustments, narrow enough to stay cheap.
const spendSyncWindow = 7

// spendClient is shared, with a timeout. A hung Insights call must not wedge the
// sync worker.
var spendClient = &http.Client{Timeout: 30 * time.Second}

// metaSpendRow is one day of spend for one platform campaign, as parsed from an
// Insights response.
type metaSpendRow struct {
	CampaignID   string
	CampaignName string
	SpendMinor   int64
	Currency     string
	Date         string // YYYY-MM-DD
}

// spendFetcher pulls daily per-campaign spend from one platform.
//
// One implementation per platform, so the shared half (windowing, campaign
// resolution, the upsert, the sync timestamp, error isolation) is written once. A
// platform with no entry here has no spend sync and its ROI falls back to the
// typed budget; nothing else changes.
type spendFetcher func(ctx context.Context, dest Destination, since, until time.Time) ([]metaSpendRow, error)

// spendFetchers is the registry. Every platform whose reporting API exposes daily
// per-campaign cost is here.
var spendFetchers = map[string]spendFetcher{
	PlatformMeta:     fetchMetaSpend,
	PlatformTikTok:   fetchTikTokSpend,
	PlatformGoogle:   fetchGoogleSpend,
	PlatformLinkedIn: fetchLinkedInSpend,
}

// SyncOnce pulls spend for every enabled destination that has an ad account
// configured, across every platform with a fetcher, and upserts it into ad_spend.
//
// Entry point for the shared background worker harness. Never returns an error that
// would stop the harness: per-destination failures are logged and skipped, so one
// revoked token cannot block spend sync for every other workspace.
func SyncOnce(ctx context.Context, logger *zap.Logger) error {
	if logger == nil {
		logger = zap.NewNop()
	}
	if db.Pool == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	// Only destinations that can produce spend: enabled, not deleted, with
	// an ad account set and some credential present.
	rows, err := db.Pool.Query(ctx, `
		SELECT id::text
		  FROM ad_destinations
		 WHERE enabled = TRUE AND deleted_at IS NULL
		   AND ad_account_id IS NOT NULL AND ad_account_id <> ''
		   AND ((access_token IS NOT NULL AND access_token <> '')
		     OR (refresh_token IS NOT NULL AND refresh_token <> ''))
	`)
	if err != nil {
		logger.Warn("ad spend: query destinations", zap.Error(err))
		return nil
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()

	for _, id := range ids {
		dest, err := loadDestination(ctx, id)
		if err != nil {
			continue
		}
		fetch, ok := spendFetchers[dest.Platform]
		if !ok {
			continue
		}
		// Renew an expired OAuth token first, same as the delivery worker.
		if dest.NeedsRefresh() {
			if err := RefreshAccessToken(ctx, &dest); err != nil {
				recordSpendSyncError(ctx, dest.ID, "token refresh: "+err.Error())
				logger.Warn("ad spend: token refresh",
					zap.String("destination", dest.ID), zap.Error(err))
				continue
			}
		}
		if err := syncDestinationSpend(ctx, dest, fetch); err != nil {
			recordSpendSyncError(ctx, dest.ID, err.Error())
			logger.Warn("ad spend: sync destination",
				zap.String("destination", dest.ID),
				zap.String("platform", dest.Platform), zap.Error(err))
			continue
		}
		_, _ = db.Pool.Exec(ctx,
			`UPDATE ad_destinations SET last_spend_synced_at = NOW(), last_spend_error = NULL, updated_at = NOW()
			  WHERE id = $1::uuid`, dest.ID)
	}
	return nil
}

// recordSpendSyncError stores why the last spend sync failed, so the dashboard can
// explain a stale ROI instead of just showing an old timestamp.
func recordSpendSyncError(ctx context.Context, destID, reason string) {
	_, _ = db.Pool.Exec(ctx,
		`UPDATE ad_destinations SET last_spend_error = $2, updated_at = NOW() WHERE id = $1::uuid`,
		destID, trim(reason))
}

// syncDestinationSpend fetches and stores spend for one destination.
//
// Campaigns are resolved once each, not per spend row: a 7-day window returns 7 rows
// per campaign, and resolution is the same for all of them. So the resolve queries
// scale with campaign count, not campaign-days.
func syncDestinationSpend(ctx context.Context, dest Destination, fetch spendFetcher) error {
	until := time.Now().UTC()
	since := until.AddDate(0, 0, -spendSyncWindow)
	rows, err := fetch(ctx, dest, since, until)
	if err != nil {
		return err
	}
	destID, workspaceID := dest.ID, dest.WorkspaceID

	// Resolve each distinct platform campaign once, memoised for this run.
	resolved := map[string]string{}
	for _, r := range rows {
		if _, done := resolved[r.CampaignID]; done {
			continue
		}
		resolved[r.CampaignID] = resolveCampaign(ctx, workspaceID, destID, r.CampaignID, r.CampaignName)
	}

	for _, r := range rows {
		upsertSpend(ctx, workspaceID, destID, r, resolved[r.CampaignID])
	}
	return nil
}

// resolveCampaign records that a platform campaign exists and returns the TRIMS
// campaign id its spend belongs to, or "" when it cannot be resolved.
//
// Precedence, and why it is this order:
//
//  1. ignored          -> "" . An explicit "do not count this" decision must not be
//     undone by the name fallback later.
//  2. manual mapping   -> that campaign. A person chose it; nothing overrides it.
//  3. name fallback    -> only when exactly one live campaign has that name.
//  4. otherwise        -> "" , surfaced as unattributed spend.
//
// The ambiguity guard in step 3 is the important part. Picking the oldest of two
// campaigns that share a name would attach spend to an arbitrary campaign while
// looking correct on the dashboard. Spend on the wrong campaign is worse than spend
// on no campaign, because the second is visibly missing and the first is quietly wrong.
// So a tie resolves to nothing and the UI asks the user to map it.
func resolveCampaign(ctx context.Context, workspaceID, destID, platformCampaignID, platformName string) string {
	if db.Pool == nil || platformCampaignID == "" {
		return ""
	}

	// Record/refresh the discovery row and read back the current decision in one
	// round trip. The name is refreshed on every sync so a rename on the platform is
	// reflected without losing the mapping (keyed on id, not name).
	var existingCampaign *string
	var ignored bool
	var matchSource string
	err := db.Pool.QueryRow(ctx, `
		INSERT INTO ad_campaign_map
			(workspace_id, destination_id, platform_campaign_id, platform_campaign_name)
		VALUES ($1::uuid, $2::uuid, $3, $4)
		ON CONFLICT (destination_id, platform_campaign_id) DO UPDATE
		   SET platform_campaign_name = EXCLUDED.platform_campaign_name,
		       last_seen_at = NOW(),
		       updated_at = NOW()
		RETURNING campaign_id::text, ignored, match_source
	`, workspaceID, destID, platformCampaignID, platformName).
		Scan(&existingCampaign, &ignored, &matchSource)
	if err != nil {
		return ""
	}

	if ignored {
		return ""
	}
	// A manual mapping is authoritative. A name-derived one is re-derived below so a
	// renamed campaign follows the name rather than sticking to a stale match.
	if existingCampaign != nil && *existingCampaign != "" && matchSource == "manual" {
		return *existingCampaign
	}

	// Name fallback, ambiguity-safe: collect matches and require exactly one.
	matched := ""
	count := 0
	rows, qErr := db.Pool.Query(ctx, `
		SELECT id::text FROM campaigns
		 WHERE workspace_id = $1::uuid AND deleted_at IS NULL
		   AND lower(name) = lower($2)
		 LIMIT 2
	`, workspaceID, platformName)
	if qErr == nil {
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				matched = id
				count++
			}
		}
		rows.Close()
	}
	if count != 1 {
		// Zero matches, or ambiguous. Clear any previously name-derived mapping so a
		// campaign that was renamed or duplicated stops collecting spend.
		if existingCampaign != nil && *existingCampaign != "" {
			_, _ = db.Pool.Exec(ctx, `
				UPDATE ad_campaign_map SET campaign_id = NULL, updated_at = NOW()
				 WHERE destination_id = $1::uuid AND platform_campaign_id = $2
				   AND match_source = 'name'
			`, destID, platformCampaignID)
		}
		return ""
	}

	// Persist the derived mapping so the UI can show how it was resolved.
	_, _ = db.Pool.Exec(ctx, `
		UPDATE ad_campaign_map
		   SET campaign_id = $3::uuid, match_source = 'name', updated_at = NOW()
		 WHERE destination_id = $1::uuid AND platform_campaign_id = $2
		   AND match_source = 'name'
	`, destID, platformCampaignID, matched)
	return matched
}

// fetchMetaSpend calls the Insights API for an ad account, following pagination, and
// returns per-campaign-per-day spend. Isolated so the parser can be unit-tested
// without the network.
func fetchMetaSpend(ctx context.Context, dest Destination, since, until time.Time) ([]metaSpendRow, error) {
	adAccountID, token := dest.AdAccountID, dest.AccessToken
	acct := normalizeAdAccount(adAccountID)
	timeRange := fmt.Sprintf(`{"since":"%s","until":"%s"}`,
		since.Format("2006-01-02"), until.Format("2006-01-02"))
	q := url.Values{}
	q.Set("level", "campaign")
	q.Set("fields", "campaign_id,campaign_name,spend,account_currency")
	q.Set("time_range", timeRange)
	q.Set("time_increment", "1")
	q.Set("limit", "500")
	q.Set("access_token", token)

	next := fmt.Sprintf("https://graph.facebook.com/%s/%s/insights?%s",
		metaGraphVersion, url.PathEscape(acct), q.Encode())

	var out []metaSpendRow
	// Bound pagination so a pathological response cannot loop forever.
	for page := 0; page < 50 && next != ""; page++ {
		// Both errors below would otherwise print the URL, which carries the
		// access token (ours on page one, Meta's paging.next after that).
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, next, nil)
		if err != nil {
			return nil, fmt.Errorf("meta insights: build request: %w", withoutRequestURL(err))
		}
		resp, err := spendClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("meta insights: request: %w", withoutRequestURL(err))
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("meta insights: status %d: %s", resp.StatusCode, snippet(body))
		}
		rows, nextURL, err := parseMetaInsights(body)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
		next = nextURL
	}
	return out, nil
}

// parseMetaInsights turns one Insights response page into spend rows plus the URL
// of the next page (empty when there is none). Pure; unit-tested.
func parseMetaInsights(body []byte) ([]metaSpendRow, string, error) {
	var payload struct {
		Data []struct {
			CampaignID      string `json:"campaign_id"`
			CampaignName    string `json:"campaign_name"`
			Spend           string `json:"spend"`
			AccountCurrency string `json:"account_currency"`
			DateStart       string `json:"date_start"`
		} `json:"data"`
		Paging struct {
			Next string `json:"next"`
		} `json:"paging"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, "", fmt.Errorf("meta insights: parse: %w", err)
	}
	rows := make([]metaSpendRow, 0, len(payload.Data))
	for _, d := range payload.Data {
		if d.CampaignID == "" || d.DateStart == "" {
			continue
		}
		rows = append(rows, metaSpendRow{
			CampaignID:   d.CampaignID,
			CampaignName: d.CampaignName,
			SpendMinor:   spendToMinor(d.Spend),
			Currency:     strings.ToLower(strings.TrimSpace(d.AccountCurrency)),
			Date:         d.DateStart,
		})
	}
	return rows, payload.Paging.Next, nil
}

// upsertSpend writes one day of spend. campaignID is the already-resolved TRIMS
// campaign (see resolveCampaign); empty means unattributed, stored as NULL.
func upsertSpend(ctx context.Context, workspaceID, destID string, r metaSpendRow, campaignID string) {
	currency := r.Currency
	if currency == "" {
		currency = "usd"
	}
	var campaignArg any
	if campaignID != "" {
		campaignArg = campaignID
	}
	_, _ = db.Pool.Exec(ctx, `
		INSERT INTO ad_spend
			(workspace_id, destination_id, campaign_id, platform_campaign_id, spend_date, spend_minor, currency)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5::date, $6, $7)
		ON CONFLICT (destination_id, platform_campaign_id, spend_date)
		DO UPDATE SET
			spend_minor = EXCLUDED.spend_minor,
			campaign_id = EXCLUDED.campaign_id,
			currency    = EXCLUDED.currency,
			updated_at  = NOW()
	`, workspaceID, destID, campaignArg, r.CampaignID, r.Date, r.SpendMinor, currency)
}

// spendToMinor converts Meta's decimal spend string ("12.34") to minor units
// (1234). Tolerant of an empty string, whole numbers, and >2 decimal places (Meta
// occasionally returns more precision), which it truncates rather than rounds.
func spendToMinor(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	dot := strings.Index(s, ".")
	var whole, frac string
	if dot < 0 {
		whole = s
	} else {
		whole = s[:dot]
		frac = s[dot+1:]
	}
	if len(frac) > 2 {
		frac = frac[:2]
	}
	for len(frac) < 2 {
		frac += "0"
	}
	w, _ := strconv.ParseInt(whole, 10, 64)
	f, _ := strconv.ParseInt(frac, 10, 64)
	v := w*100 + f
	if neg {
		v = -v
	}
	return v
}

// normalizeAdAccount ensures the Insights path segment carries the required act_
// prefix, accepting either "act_123" or "123" from the user.
func normalizeAdAccount(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if strings.HasPrefix(id, "act_") {
		return id
	}
	return "act_" + id
}

// Campaign-mapping management API.
//
// Backs the "connect your ad campaigns to TRIMS campaigns" screen. Everything the
// sync discovers shows up here with its spend, so unattributed cost is visible and
// fixable in one place rather than being an invisible gap in ROI.

// PlatformCampaignView is one discovered ad-platform campaign plus how it maps.
type PlatformCampaignView struct {
	ID                 string `json:"id"`
	DestinationID      string `json:"destinationId"`
	Platform           string `json:"platform"`
	PlatformCampaignID string `json:"platformCampaignId"`
	Name               string `json:"name"`
	CampaignID         string `json:"campaignId,omitempty"`
	CampaignName       string `json:"campaignName,omitempty"`
	Ignored            bool   `json:"ignored"`
	// MatchSource is "manual" when a person chose the mapping and "name" when it was
	// derived. The UI labels derived mappings so a user knows which ones are guesses
	// worth confirming.
	MatchSource string     `json:"matchSource"`
	SpendMinor  int64      `json:"spendMinor"`
	Currency    string     `json:"currency,omitempty"`
	LastSeenAt  *time.Time `json:"lastSeenAt,omitempty"`
}

// ListPlatformCampaigns returns every discovered platform campaign in a workspace,
// with its total synced spend and current mapping. Unmapped ones sort first, because
// they are the ones costing the user accuracy.
func ListPlatformCampaigns(ctx context.Context, workspaceID string) ([]PlatformCampaignView, error) {
	if db.Pool == nil {
		return nil, fmt.Errorf("database unavailable")
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT m.id::text, m.destination_id::text, d.platform, m.platform_campaign_id,
		       COALESCE(m.platform_campaign_name,''), COALESCE(m.campaign_id::text,''),
		       COALESCE(c.name,''), m.ignored, m.match_source, m.last_seen_at,
		       COALESCE(s.spend_minor, 0), COALESCE(s.currency, '')
		  FROM ad_campaign_map m
		  JOIN ad_destinations d ON d.id = m.destination_id
		  LEFT JOIN campaigns c ON c.id = m.campaign_id AND c.deleted_at IS NULL
		  LEFT JOIN (
		        SELECT destination_id, platform_campaign_id,
		               SUM(spend_minor) AS spend_minor,
		               MIN(currency)    AS currency
		          FROM ad_spend
		         GROUP BY destination_id, platform_campaign_id
		  ) s ON s.destination_id = m.destination_id
		     AND s.platform_campaign_id = m.platform_campaign_id
		 WHERE m.workspace_id = $1::uuid AND d.deleted_at IS NULL
		 ORDER BY (m.campaign_id IS NOT NULL OR m.ignored), s.spend_minor DESC NULLS LAST, m.last_seen_at DESC
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []PlatformCampaignView{}
	for rows.Next() {
		var v PlatformCampaignView
		if err := rows.Scan(&v.ID, &v.DestinationID, &v.Platform, &v.PlatformCampaignID,
			&v.Name, &v.CampaignID, &v.CampaignName, &v.Ignored, &v.MatchSource,
			&v.LastSeenAt, &v.SpendMinor, &v.Currency); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// MapCampaignInput is a mapping change. CampaignID empty + Ignored false means
// "unmap and let the name fallback try again".
type MapCampaignInput struct {
	// CampaignID is the TRIMS campaign to attribute this platform campaign's spend
	// to. Empty clears the mapping.
	CampaignID string
	// Ignored marks the platform campaign as not counted.
	Ignored bool
}

// MapPlatformCampaign sets (or clears) the mapping for one discovered platform
// campaign and immediately re-attributes the spend rows already stored for it.
//
// The backfill matters: without it a user maps a campaign, sees ROI unchanged, and
// concludes the feature is broken, because the next sync is up to an hour away and
// only refreshes a 7-day window, so older spend would never be re-attributed at all.
//
// The campaign is verified to belong to the same workspace before it is used, so a
// caller cannot attach another tenant's campaign id.
func MapPlatformCampaign(ctx context.Context, workspaceID, mapID string, in MapCampaignInput) error {
	if db.Pool == nil {
		return fmt.Errorf("database unavailable")
	}

	var campaignArg any
	if id := strings.TrimSpace(in.CampaignID); id != "" {
		var ok bool
		if err := db.Pool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM campaigns
			   WHERE id = $1::uuid AND workspace_id = $2::uuid AND deleted_at IS NULL)`,
			id, workspaceID).Scan(&ok); err != nil || !ok {
			return fmt.Errorf("campaign not found in this workspace")
		}
		campaignArg = id
	}

	// match_source becomes 'manual' whenever a person sets a campaign, so a later
	// sync's name fallback will not override the choice.
	source := "name"
	if campaignArg != nil {
		source = "manual"
	}

	var destID, platformCampaignID string
	err := db.Pool.QueryRow(ctx, `
		UPDATE ad_campaign_map
		   SET campaign_id = $3::uuid, ignored = $4, match_source = $5, updated_at = NOW()
		 WHERE id = $1::uuid AND workspace_id = $2::uuid
		RETURNING destination_id::text, platform_campaign_id
	`, mapID, workspaceID, campaignArg, in.Ignored, source).Scan(&destID, &platformCampaignID)
	if err != nil {
		return pgx.ErrNoRows
	}

	// Re-attribute spend already stored for this platform campaign. An ignored
	// campaign's spend is detached (NULL) rather than deleted: the rows stay as a
	// record of real money spent, just not counted against a TRIMS campaign.
	target := campaignArg
	if in.Ignored {
		target = nil
	}
	_, _ = db.Pool.Exec(ctx, `
		UPDATE ad_spend SET campaign_id = $3::uuid, updated_at = NOW()
		 WHERE destination_id = $1::uuid AND platform_campaign_id = $2
	`, destID, platformCampaignID, target)
	return nil
}
