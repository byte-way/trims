package addelivery

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Per-platform spend fetchers.
//
// Each returns daily per-campaign spend for one destination. Everything downstream
// (resolving the platform campaign to a TRIMS campaign through the explicit mapping
// table, upserting by (destination, campaign, day), recording the sync timestamp)
// is shared, so a fetcher's only job is to talk to its API and normalise the numbers
// into minor units.
//
// All four use explicit campaign mappings (ad_campaign_map), never name guessing. The
// platform's campaign id is what gets stored; the name is carried only for display
// and for the ambiguity-safe fallback.

// TikTok

// fetchTikTokSpend pulls daily campaign spend from TikTok's synchronous reporting
// endpoint.
//
// GET /open_api/v1.3/report/integrated/get/ with data_level AUCTION_CAMPAIGN,
// dimensions [campaign_id, stat_time_day], metrics [spend, campaign_name].
//
// Same trap as the Events API: TikTok answers with HTTP 200 and a non-zero `code` on
// failure, so the body is authoritative.
func fetchTikTokSpend(ctx context.Context, dest Destination, since, until time.Time) ([]metaSpendRow, error) {
	advertiserID := strings.TrimSpace(dest.AdAccountID)
	if advertiserID == "" {
		return nil, nil
	}
	if strings.TrimSpace(dest.AccessToken) == "" {
		return nil, fmt.Errorf("tiktok spend: no access token")
	}

	dims, _ := json.Marshal([]string{"campaign_id", "stat_time_day"})
	metrics, _ := json.Marshal([]string{"spend", "campaign_name"})

	var out []metaSpendRow
	// TikTok paginates with page/page_size and reports total_page in the body.
	for page := 1; page <= 50; page++ {
		q := url.Values{}
		q.Set("advertiser_id", advertiserID)
		q.Set("report_type", "BASIC")
		q.Set("data_level", "AUCTION_CAMPAIGN")
		q.Set("dimensions", string(dims))
		q.Set("metrics", string(metrics))
		q.Set("start_date", since.Format("2006-01-02"))
		q.Set("end_date", until.Format("2006-01-02"))
		q.Set("page", strconv.Itoa(page))
		q.Set("page_size", "200")

		endpoint := "https://business-api.tiktok.com/open_api/v1.3/report/integrated/get/?" + q.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Access-Token", dest.AccessToken)

		resp, err := spendClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("tiktok spend: request: %w", err)
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode == 401 || resp.StatusCode == 403 {
			return nil, Permanent(fmt.Errorf("tiktok spend: auth rejected (%d)", resp.StatusCode))
		}

		rows, totalPages, err := parseTikTokSpend(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
		if page >= totalPages {
			break
		}
	}
	return out, nil
}

// parseTikTokSpend converts one reporting page into spend rows plus the total page
// count. Pure; unit-tested.
func parseTikTokSpend(raw []byte) ([]metaSpendRow, int, error) {
	var payload struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			PageInfo struct {
				TotalPage int `json:"total_page"`
			} `json:"page_info"`
			List []struct {
				Dimensions struct {
					CampaignID  string `json:"campaign_id"`
					StatTimeDay string `json:"stat_time_day"`
				} `json:"dimensions"`
				Metrics struct {
					Spend        string `json:"spend"`
					CampaignName string `json:"campaign_name"`
				} `json:"metrics"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, 0, fmt.Errorf("tiktok spend: parse: %w", err)
	}
	// The body's code is authoritative, exactly as for event delivery.
	if err := classifyTikTokCode(payload.Code, payload.Message); err != nil {
		return nil, 0, err
	}

	rows := make([]metaSpendRow, 0, len(payload.Data.List))
	for _, r := range payload.Data.List {
		if r.Dimensions.CampaignID == "" {
			continue
		}
		// stat_time_day arrives as "2026-08-17 00:00:00"; only the date is used.
		day := r.Dimensions.StatTimeDay
		if len(day) >= 10 {
			day = day[:10]
		}
		if day == "" {
			continue
		}
		rows = append(rows, metaSpendRow{
			CampaignID:   r.Dimensions.CampaignID,
			CampaignName: r.Metrics.CampaignName,
			SpendMinor:   spendToMinor(r.Metrics.Spend),
			Date:         day,
		})
	}
	total := payload.Data.PageInfo.TotalPage
	if total < 1 {
		total = 1
	}
	return rows, total, nil
}

// Google Ads

// fetchGoogleSpend pulls daily campaign cost via GAQL through searchStream.
//
// Gated on the same approved developer token as conversion upload: reporting and
// upload share one credential, so if delivery is blocked on approval, so is spend.
// cost_micros is millionths of the account currency, not cents: dividing by 10,000
// gives minor units. Getting that factor wrong would misstate every ROI by 100x, so
// the conversion is a named, tested function rather than an inline expression.
func fetchGoogleSpend(ctx context.Context, dest Destination, since, until time.Time) ([]metaSpendRow, error) {
	devToken := GoogleDeveloperToken()
	if devToken == "" {
		return nil, Permanent(fmt.Errorf(
			"google spend: server has no approved developer token (GOOGLE_ADS_DEVELOPER_TOKEN)"))
	}
	customerID := normalizeGoogleCustomerID(dest.AdAccountID)
	if customerID == "" {
		return nil, nil
	}
	if strings.TrimSpace(dest.AccessToken) == "" {
		return nil, Permanent(fmt.Errorf("google spend: destination not connected"))
	}

	// GAQL. Dates are inclusive and must be quoted.
	query := fmt.Sprintf(
		"SELECT campaign.id, campaign.name, metrics.cost_micros, segments.date "+
			"FROM campaign WHERE segments.date BETWEEN '%s' AND '%s'",
		since.Format("2006-01-02"), until.Format("2006-01-02"))

	payload, _ := json.Marshal(map[string]string{"query": query})
	endpoint := fmt.Sprintf("https://googleads.googleapis.com/%s/customers/%s/googleAds:searchStream",
		googleAdsVersion, customerID)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+dest.AccessToken)
	req.Header.Set("developer-token", devToken)
	if mcc := normalizeGoogleCustomerID(dest.LoginCustomerID); mcc != "" {
		req.Header.Set("login-customer-id", mcc)
	}

	resp, err := spendClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("google spend: request: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))

	switch {
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return nil, Permanent(fmt.Errorf("google spend: auth rejected (%d): %s", resp.StatusCode, snippet(raw)))
	case resp.StatusCode == 429 || resp.StatusCode >= 500:
		return nil, fmt.Errorf("google spend: retryable http %d", resp.StatusCode)
	case resp.StatusCode >= 400:
		return nil, Permanent(fmt.Errorf("google spend: rejected (%d): %s", resp.StatusCode, snippet(raw)))
	}
	return parseGoogleSpend(raw)
}

// parseGoogleSpend reads a searchStream response.
//
// searchStream returns a JSON array of result chunks, not a single object: a detail
// that makes a naive object-shaped decode fail on every response.
func parseGoogleSpend(raw []byte) ([]metaSpendRow, error) {
	type googleRow struct {
		Campaign struct {
			ID   json.Number `json:"id"`
			Name string      `json:"name"`
		} `json:"campaign"`
		Metrics struct {
			CostMicros json.Number `json:"costMicros"`
		} `json:"metrics"`
		Segments struct {
			Date string `json:"date"`
		} `json:"segments"`
	}
	var chunks []struct {
		Results []googleRow `json:"results"`
	}
	if err := json.Unmarshal(raw, &chunks); err != nil {
		// Tolerate a single-object response too, in case the transport collapses it.
		var one struct {
			Results []googleRow `json:"results"`
		}
		if err2 := json.Unmarshal(raw, &one); err2 != nil {
			return nil, fmt.Errorf("google spend: parse: %w", err)
		}
		chunks = append(chunks, one)
	}

	var out []metaSpendRow
	for _, c := range chunks {
		for _, r := range c.Results {
			id := r.Campaign.ID.String()
			if id == "" || r.Segments.Date == "" {
				continue
			}
			micros, _ := strconv.ParseInt(r.Metrics.CostMicros.String(), 10, 64)
			out = append(out, metaSpendRow{
				CampaignID:   id,
				CampaignName: r.Campaign.Name,
				SpendMinor:   microsToMinor(micros),
				Date:         r.Segments.Date,
			})
		}
	}
	return out, nil
}

// microsToMinor converts Google's cost_micros (millionths of the currency unit) to
// minor units (cents).
//
// 1 unit = 1,000,000 micros = 100 minor units, so the divisor is 10,000. Named and
// tested because an off-by-100 here would misstate every Google ROI by two orders of
// magnitude while still looking like a plausible number.
func microsToMinor(micros int64) int64 {
	return micros / 10000
}

// LinkedIn

// fetchLinkedInSpend pulls daily campaign cost from the adAnalytics endpoint.
//
// Gated on LinkedIn's approval of the reporting scope, like delivery. LinkedIn returns
// costInLocalCurrency as a decimal string, so it reuses the same decimal parser as
// Meta rather than an integer path.
func fetchLinkedInSpend(ctx context.Context, dest Destination, since, until time.Time) ([]metaSpendRow, error) {
	if ok, reason := OAuthConfigured(PlatformLinkedIn); !ok {
		return nil, Permanent(fmt.Errorf("linkedin spend: %s", reason))
	}
	account := strings.TrimSpace(dest.AdAccountID)
	if account == "" {
		return nil, nil
	}
	if strings.TrimSpace(dest.AccessToken) == "" {
		return nil, Permanent(fmt.Errorf("linkedin spend: destination not connected"))
	}

	// LinkedIn's analytics finder wants an exploded date range and a pivot.
	q := url.Values{}
	q.Set("q", "analytics")
	q.Set("pivot", "CAMPAIGN")
	q.Set("timeGranularity", "DAILY")
	q.Set("dateRange.start.day", strconv.Itoa(since.Day()))
	q.Set("dateRange.start.month", strconv.Itoa(int(since.Month())))
	q.Set("dateRange.start.year", strconv.Itoa(since.Year()))
	q.Set("dateRange.end.day", strconv.Itoa(until.Day()))
	q.Set("dateRange.end.month", strconv.Itoa(int(until.Month())))
	q.Set("dateRange.end.year", strconv.Itoa(until.Year()))
	q.Set("accounts", "urn:li:sponsoredAccount:"+account)
	q.Set("fields", "costInLocalCurrency,pivotValues,dateRange")

	endpoint := "https://api.linkedin.com/rest/adAnalytics?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+dest.AccessToken)
	req.Header.Set("LinkedIn-Version", linkedInVersion)
	req.Header.Set("X-Restli-Protocol-Version", "2.0.0")

	resp, err := spendClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("linkedin spend: request: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))

	switch {
	case resp.StatusCode == 401:
		return nil, Permanent(fmt.Errorf("linkedin spend: token rejected (401)"))
	case resp.StatusCode == 403:
		return nil, Permanent(fmt.Errorf("linkedin spend: permission denied (403), app may lack r_ads_reporting"))
	case resp.StatusCode == 429 || resp.StatusCode >= 500:
		return nil, fmt.Errorf("linkedin spend: retryable http %d", resp.StatusCode)
	case resp.StatusCode >= 400:
		return nil, Permanent(fmt.Errorf("linkedin spend: rejected (%d): %s", resp.StatusCode, snippet(raw)))
	}
	return parseLinkedInSpend(raw)
}

// parseLinkedInSpend reads an adAnalytics response.
func parseLinkedInSpend(raw []byte) ([]metaSpendRow, error) {
	var payload struct {
		Elements []struct {
			CostInLocalCurrency string   `json:"costInLocalCurrency"`
			PivotValues         []string `json:"pivotValues"`
			DateRange           struct {
				Start struct {
					Day   int `json:"day"`
					Month int `json:"month"`
					Year  int `json:"year"`
				} `json:"start"`
			} `json:"dateRange"`
		} `json:"elements"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("linkedin spend: parse: %w", err)
	}
	var out []metaSpendRow
	for _, e := range payload.Elements {
		if len(e.PivotValues) == 0 {
			continue
		}
		// pivotValues carries a URN like urn:li:sponsoredCampaign:123456789. The
		// trailing id is what maps to a campaign.
		campaignID := e.PivotValues[0]
		if i := strings.LastIndex(campaignID, ":"); i >= 0 && i+1 < len(campaignID) {
			campaignID = campaignID[i+1:]
		}
		if campaignID == "" {
			continue
		}
		s := e.DateRange.Start
		if s.Year == 0 || s.Month == 0 || s.Day == 0 {
			continue
		}
		day := time.Date(s.Year, time.Month(s.Month), s.Day, 0, 0, 0, 0, time.UTC)
		out = append(out, metaSpendRow{
			CampaignID: campaignID,
			SpendMinor: spendToMinor(e.CostInLocalCurrency),
			Date:       day.Format("2006-01-02"),
		})
	}
	return out, nil
}
