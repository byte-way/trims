package attribution

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/db"
)

// Reporting over the touch ledger.
//
// Every query here weights the same rows differently. The invariant: for any model, the
// sum of credited revenue across all dimensions equals total revenue in the window, and
// credited conversions sum to the real conversion count (unattributed conversions carry
// one synthetic touch, so they are counted rather than dropped).
//
// Money is never summed across currencies. Every report takes one currency (the
// handler resolves the workspace's primary currency when the caller names none);
// revenue figures cover that currency only, conversion counts cover all.

// Query is the common filter for every report.
type Query struct {
	WorkspaceID string
	Since       time.Time
	Until       time.Time
	// Type is sale | lead | all (see NormalizeType).
	Type string
	// Currency is the lowercased currency revenue is reported in. "" means the window
	// has no sales, so revenue is 0.
	Currency string
	// HalfLifeDays is the time-decay half-life (settings), defaulted when 0.
	HalfLifeDays float64
	// Timezone is an IANA zone used for month bucketing (cohorts). Defaults to UTC.
	Timezone string
}

func (q Query) normalized() Query {
	q.Type = NormalizeType(q.Type)
	q.Currency = NormalizeCurrency(q.Currency)
	q.HalfLifeDays = clampHalfLife(q.HalfLifeDays)
	if _, ok := LoadTimezone(q.Timezone); !ok {
		q.Timezone = "UTC"
	}
	return q
}

// touchFilter is the shared WHERE over attribution_touches t, using $1..$4:
// $1 workspace, $2 since, $3 until, $4 type.
const touchFilter = `t.workspace_id = $1::uuid
	   AND t.conversion_at >= $2 AND t.conversion_at < $3
	   AND ($4::text = 'all' OR t.conversion_type = $4::text)`

// revenueExpr is a touch's revenue in the report currency ($5): sales only.
const revenueExpr = `(CASE WHEN t.conversion_type = 'sale' AND t.currency = $5::text THEN t.amount_minor ELSE 0 END)`

// CurrencyInfo is returned alongside every money-bearing report.
type CurrencyInfo struct {
	// Currency the revenue figures are in (lowercase ISO code), "" when no sales.
	Currency string `json:"currency"`
	// Currencies seen in the window, largest revenue first.
	Currencies []string `json:"currencies"`
	// MixedCurrency is true when more than one currency was seen, i.e. some revenue is
	// excluded from the figures shown.
	MixedCurrency bool `json:"mixedCurrency"`
}

type currencyTotal struct {
	code  string
	total int64
}

// pickCurrency chooses the report currency. An explicit valid request wins; otherwise
// the currency with the largest revenue (ties broken alphabetically by the caller's
// ordering). Pure.
func pickCurrency(totals []currencyTotal, requested string) CurrencyInfo {
	info := CurrencyInfo{Currencies: []string{}}
	for _, t := range totals {
		if t.code == "" {
			continue
		}
		info.Currencies = append(info.Currencies, t.code)
	}
	info.MixedCurrency = len(info.Currencies) > 1
	if r := NormalizeCurrency(requested); r != "" {
		info.Currency = r
		return info
	}
	if len(info.Currencies) > 0 {
		info.Currency = info.Currencies[0]
	}
	return info
}

// ResolveCurrency lists the window's sale currencies and picks the report currency.
func ResolveCurrency(ctx context.Context, workspaceID string, since, until time.Time, requested string) (CurrencyInfo, error) {
	if db.Pool == nil {
		return CurrencyInfo{Currencies: []string{}}, errors.New("database unavailable")
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT lower(currency), COALESCE(SUM(COALESCE(amount_minor, amount)), 0)::bigint
		  FROM sale_events
		 WHERE workspace_id = $1::uuid
		   AND COALESCE(occurred_at, created_at) >= $2
		   AND COALESCE(occurred_at, created_at) < $3
		 GROUP BY 1
		 ORDER BY 2 DESC, 1
	`, workspaceID, since, until)
	if err != nil {
		return CurrencyInfo{Currencies: []string{}}, err
	}
	defer rows.Close()
	var totals []currencyTotal
	for rows.Next() {
		var t currencyTotal
		if err := rows.Scan(&t.code, &t.total); err != nil {
			return CurrencyInfo{Currencies: []string{}}, err
		}
		totals = append(totals, t)
	}
	if err := rows.Err(); err != nil {
		return CurrencyInfo{Currencies: []string{}}, err
	}
	return pickCurrency(totals, requested), nil
}

// CreditRow is one dimension value's share of credit under a model.
type CreditRow struct {
	// Key is the dimension value. "(unattributed)" for conversions with no path.
	Key string `json:"key"`
	// Label is the display name ("Unattributed" for the synthetic row).
	Label string `json:"label"`
	// Conversions is fractional under multi-touch models.
	Conversions float64 `json:"conversions"`
	// RevenueMinor is credited revenue in minor units of the report currency.
	RevenueMinor int64 `json:"revenueMinor"`
	// Touches is the raw, unweighted touch count.
	Touches int64 `json:"touches"`
}

// Dimension identifies what to group credit by.
const (
	DimensionSource      = "source"
	DimensionMedium      = "medium"
	DimensionUTMCampaign = "utm_campaign"
	DimensionCampaign    = "campaign"
	DimensionLink        = "link"
	DimensionChannel     = "channel"
	DimensionCountry     = "country"
	DimensionDevice      = "device"
	DimensionReferrer    = "referrer"
)

// Dimensions is the allowlist, in display order.
func Dimensions() []string {
	return []string{DimensionSource, DimensionMedium, DimensionUTMCampaign, DimensionCampaign,
		DimensionLink, DimensionChannel, DimensionCountry, DimensionDevice, DimensionReferrer}
}

// NormalizeDimension returns a known dimension, defaulting to source.
func NormalizeDimension(d string) string {
	d = strings.ToLower(strings.TrimSpace(d))
	for _, k := range Dimensions() {
		if k == d {
			return d
		}
	}
	return DimensionSource
}

// dimensionSQL maps a dimension to its key expression, label expression and join.
// Literals from a fixed switch, never interpolated from user input. Unattributed
// conversions always group under key "(unattributed)", label "Unattributed".
func dimensionSQL(dim string) (keyExpr, labelExpr, join string) {
	var k, l string
	switch NormalizeDimension(dim) {
	case DimensionMedium:
		k, l = "t.medium", "COALESCE(NULLIF(t.medium,''),'(none)')"
	case DimensionUTMCampaign:
		k, l = "t.utm_campaign", "COALESCE(NULLIF(t.utm_campaign,''),'(not set)')"
	case DimensionCampaign:
		k, l = "COALESCE(t.campaign_id::text,'')", "COALESCE(c.name,'No campaign')"
		// Same workspace only: touches built before the builder checked this can
		// carry another workspace's campaign id, whose name must not show.
		join = "LEFT JOIN campaigns c ON c.id = t.campaign_id AND c.workspace_id = t.workspace_id"
	case DimensionLink:
		k, l = "COALESCE(t.link_id::text,'')", "COALESCE(l.short_code,'Unknown link')"
		join = "LEFT JOIN links l ON l.id = t.link_id"
	case DimensionChannel:
		k, l = "t.channel", "t.channel"
	case DimensionCountry:
		k, l = "t.country", "COALESCE(NULLIF(t.country,''),'Unknown')"
	case DimensionDevice:
		k, l = "t.device", "COALESCE(NULLIF(t.device,''),'Unknown')"
	case DimensionReferrer:
		k, l = "t.referrer_host", "COALESCE(NULLIF(t.referrer_host,''),'(no referrer)')"
	default:
		k, l = "t.source", "t.source"
	}
	keyExpr = "CASE WHEN t.is_unattributed THEN '" + UnattributedSource + "' ELSE " + k + " END"
	labelExpr = "CASE WHEN t.is_unattributed THEN 'Unattributed' ELSE " + l + " END"
	return keyExpr, labelExpr, join
}

// Credit returns credited conversions and revenue by dimension under one model.
// limit is clamped to 1..5000 (default 50).
func Credit(ctx context.Context, q Query, model, dimension string, limit int) ([]CreditRow, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	q = q.normalized()
	model = NormalizeModel(model)
	keyExpr, labelExpr, join := dimensionSQL(dimension)
	if limit <= 0 {
		limit = 50
	}
	if limit > 5000 {
		limit = 5000
	}

	sql := fmt.Sprintf(`
		WITH weighted AS (
			SELECT %s AS k, %s AS label,
			       %s AS amt,
			       %s AS w
			  FROM attribution_touches t
			  %s
			 WHERE %s
		)
		SELECT k, MIN(label), SUM(w)::float8, SUM(amt * w)::float8, COUNT(*)
		  FROM weighted
		 GROUP BY k
		 HAVING SUM(w) > 0
		 ORDER BY SUM(amt * w) DESC, SUM(w) DESC, k
		 LIMIT $6
	`, keyExpr, labelExpr, revenueExpr, normalizedWeightSQLHL(model, q.HalfLifeDays), join, touchFilter)

	rows, err := db.Pool.Query(ctx, sql, q.WorkspaceID, q.Since, q.Until, q.Type, q.Currency, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []CreditRow{}
	for rows.Next() {
		var r CreditRow
		var conv, revenue float64
		if err := rows.Scan(&r.Key, &r.Label, &conv, &revenue, &r.Touches); err != nil {
			return nil, err
		}
		r.Conversions = round2(conv)
		r.RevenueMinor = int64(revenue + 0.5)
		out = append(out, r)
	}
	return out, rows.Err()
}

// Totals is a model's un-LIMITed total over the whole window.
type Totals struct {
	Conversions  float64 `json:"conversions"`
	RevenueMinor int64   `json:"revenueMinor"`
	Touches      int64   `json:"touches"`
}

// CreditTotals sums credit over every touch in the window under one model (no LIMIT).
func CreditTotals(ctx context.Context, q Query, model string) (Totals, error) {
	var t Totals
	if db.Pool == nil {
		return t, errors.New("database unavailable")
	}
	q = q.normalized()
	model = NormalizeModel(model)
	sql := fmt.Sprintf(`
		WITH weighted AS (
			SELECT %s AS amt, %s AS w
			  FROM attribution_touches t
			 WHERE %s
		)
		SELECT COALESCE(SUM(w),0)::float8, COALESCE(SUM(amt * w),0)::float8, COUNT(*)
		  FROM weighted
	`, revenueExpr, normalizedWeightSQLHL(model, q.HalfLifeDays), touchFilter)
	var conv, revenue float64
	if err := db.Pool.QueryRow(ctx, sql, q.WorkspaceID, q.Since, q.Until, q.Type, q.Currency).
		Scan(&conv, &revenue, &t.Touches); err != nil {
		return t, err
	}
	t.Conversions = round2(conv)
	t.RevenueMinor = int64(revenue + 0.5)
	return t, nil
}

// ModelTotal is one model's headline numbers, for side-by-side comparison.
type ModelTotal struct {
	Model string `json:"model"`
	Label string `json:"label"`
	// Top is the label of the dimension value this model credits most.
	Top        string `json:"top,omitempty"`
	TopKey     string `json:"topKey,omitempty"`
	TopRevenue int64  `json:"topRevenueMinor"`
	// TopConversions is the top value's credited conversions, for lead reports
	// where there is no revenue to rank by.
	TopConversions float64 `json:"topConversions"`
	TotalRevenue   int64   `json:"totalRevenueMinor"`
	Conversions    float64 `json:"conversions"`
}

// CompareModels runs every model over the same window. Totals come from an un-LIMITed
// SUM per model, not from summing the top rows.
func CompareModels(ctx context.Context, q Query, dimension string) ([]ModelTotal, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	out := []ModelTotal{}
	for _, m := range Models() {
		// Two rows so the "Unattributed" bucket can never be named the top
		// contributor: it is the absence of evidence, not a channel.
		top, err := Credit(ctx, q, m.ID, dimension, 2)
		if err != nil {
			return nil, err
		}
		tot, err := CreditTotals(ctx, q, m.ID)
		if err != nil {
			return nil, err
		}
		t := ModelTotal{Model: m.ID, Label: m.Label, TotalRevenue: tot.RevenueMinor, Conversions: tot.Conversions}
		for _, r := range top {
			if r.Key == UnattributedSource {
				continue
			}
			t.Top = r.Label
			t.TopKey = r.Key
			t.TopRevenue = r.RevenueMinor
			t.TopConversions = r.Conversions
			break
		}
		out = append(out, t)
	}
	return out, nil
}

// JourneyStep is one touch in a customer's path, for the journey view.
type JourneyStep struct {
	Source       string    `json:"source"`
	Medium       string    `json:"medium,omitempty"`
	UTMCampaign  string    `json:"utmCampaign,omitempty"`
	Channel      string    `json:"channel"`
	ShortCode    string    `json:"shortCode,omitempty"`
	Campaign     string    `json:"campaign,omitempty"`
	Country      string    `json:"country,omitempty"`
	Device       string    `json:"device,omitempty"`
	ReferrerHost string    `json:"referrerHost,omitempty"`
	OccurredAt   time.Time `json:"occurredAt"`
	IsDirect     bool      `json:"isDirect"`
}

// Journey is one conversion's full path.
type Journey struct {
	ConversionID   string    `json:"conversionId"`
	ConversionType string    `json:"conversionType"`
	CustomerName   string    `json:"customerName,omitempty"`
	CustomerEmail  string    `json:"customerEmail,omitempty"`
	RevenueMinor   int64     `json:"revenueMinor"`
	Currency       string    `json:"currency"`
	ConvertedAt    time.Time `json:"convertedAt"`
	// DaysToConvert is the span from first touch to conversion.
	DaysToConvert float64       `json:"daysToConvert"`
	Steps         []JourneyStep `json:"steps"`
}

// Journeys returns recent conversion paths, longest-path first. Unattributed
// conversions (no real touch) are excluded. When q.Currency is set, sales in other
// currencies are excluded; each journey reports its own currency.
func Journeys(ctx context.Context, q Query, limit int) ([]Journey, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	q = q.normalized()
	if limit <= 0 || limit > 100 {
		limit = 25
	}

	rows, err := db.Pool.Query(ctx, `
		SELECT t.conversion_id::text, t.conversion_type, MIN(t.conversion_at),
		       MAX(t.amount_minor), MIN(t.currency), MAX(t.total_touches),
		       MAX(t.days_before)::float8,
		       COALESCE(MIN(cu.name),''), COALESCE(MIN(cu.email),'')
		  FROM attribution_touches t
		  LEFT JOIN customers cu ON cu.id = t.customer_id
		 WHERE `+touchFilter+`
		   AND NOT t.is_unattributed
		   AND (t.conversion_type <> 'sale' OR $5::text = '' OR t.currency = $5::text)
		 GROUP BY t.conversion_id, t.conversion_type
		 ORDER BY MAX(t.total_touches) DESC, MIN(t.conversion_at) DESC
		 LIMIT $6
	`, q.WorkspaceID, q.Since, q.Until, q.Type, q.Currency, limit)
	if err != nil {
		return nil, err
	}
	type key struct{ id, kind string }
	order := []key{}
	byKey := map[key]*Journey{}
	for rows.Next() {
		var j Journey
		var totalTouches int
		var daysBefore float64
		if err := rows.Scan(&j.ConversionID, &j.ConversionType, &j.ConvertedAt,
			&j.RevenueMinor, &j.Currency, &totalTouches, &daysBefore,
			&j.CustomerName, &j.CustomerEmail); err != nil {
			rows.Close()
			return nil, err
		}
		j.DaysToConvert = round2(daysBefore)
		j.Steps = []JourneyStep{}
		k := key{j.ConversionID, j.ConversionType}
		cp := j
		byKey[k] = &cp
		order = append(order, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(order) == 0 {
		return []Journey{}, nil
	}

	ids := make([]string, 0, len(order))
	for _, k := range order {
		ids = append(ids, k.id)
	}
	stepRows, err := db.Pool.Query(ctx, `
		SELECT t.conversion_id::text, t.conversion_type, t.source, t.medium, t.utm_campaign,
		       t.channel, COALESCE(l.short_code,''), COALESCE(c.name,''),
		       t.country, t.device, t.referrer_host, t.occurred_at, t.is_direct
		  FROM attribution_touches t
		  LEFT JOIN links l ON l.id = t.link_id
		  LEFT JOIN campaigns c ON c.id = t.campaign_id AND c.workspace_id = t.workspace_id
		 WHERE t.workspace_id = $1::uuid AND t.conversion_id = ANY($2::uuid[])
		 ORDER BY t.conversion_id, t.touch_index
	`, q.WorkspaceID, ids)
	if err != nil {
		return nil, err
	}
	defer stepRows.Close()
	for stepRows.Next() {
		var id, kind string
		var s JourneyStep
		if err := stepRows.Scan(&id, &kind, &s.Source, &s.Medium, &s.UTMCampaign, &s.Channel,
			&s.ShortCode, &s.Campaign, &s.Country, &s.Device, &s.ReferrerHost,
			&s.OccurredAt, &s.IsDirect); err != nil {
			return nil, err
		}
		if j, ok := byKey[key{id, kind}]; ok {
			j.Steps = append(j.Steps, s)
		}
	}
	if err := stepRows.Err(); err != nil {
		return nil, err
	}

	out := make([]Journey, 0, len(order))
	for _, k := range order {
		if j, ok := byKey[k]; ok {
			out = append(out, *j)
		}
	}
	return out, nil
}

// PathSummary describes how multi-touch a workspace's conversions are.
type PathSummary struct {
	// Conversions built into the ledger in the window, unattributed included.
	Conversions int64 `json:"conversions"`
	// Attributed have at least one real touch; Unattributed have none.
	Attributed   int64 `json:"attributed"`
	Unattributed int64 `json:"unattributed"`
	// SingleTouch / MultiTouch split the attributed conversions.
	SingleTouch int64 `json:"singleTouch"`
	MultiTouch  int64 `json:"multiTouch"`
	// AvgTouches / AvgDaysToConvert are over attributed conversions.
	AvgTouches       float64 `json:"avgTouches"`
	AvgDaysToConvert float64 `json:"avgDaysToConvert"`
	LongestPath      int     `json:"longestPath"`
}

// Summarize describes the shape of a workspace's conversion journeys.
func Summarize(ctx context.Context, q Query) (PathSummary, error) {
	var s PathSummary
	if db.Pool == nil {
		return s, errors.New("database unavailable")
	}
	q = q.normalized()
	var avgTouches, avgDays *float64
	var longest *int
	err := db.Pool.QueryRow(ctx, `
		WITH per_conversion AS (
			SELECT t.conversion_id, t.conversion_type,
			       BOOL_OR(t.is_unattributed) AS unattributed,
			       MAX(t.total_touches) AS touches,
			       MAX(t.days_before)   AS span
			  FROM attribution_touches t
			 WHERE `+touchFilter+`
			 GROUP BY t.conversion_id, t.conversion_type
		)
		SELECT COUNT(*),
		       COUNT(*) FILTER (WHERE NOT unattributed),
		       COUNT(*) FILTER (WHERE unattributed),
		       COUNT(*) FILTER (WHERE NOT unattributed AND touches = 1),
		       COUNT(*) FILTER (WHERE NOT unattributed AND touches > 1),
		       (AVG(touches) FILTER (WHERE NOT unattributed))::float8,
		       (AVG(span) FILTER (WHERE NOT unattributed))::float8,
		       MAX(touches) FILTER (WHERE NOT unattributed)
		  FROM per_conversion
	`, q.WorkspaceID, q.Since, q.Until, q.Type).Scan(&s.Conversions, &s.Attributed, &s.Unattributed,
		&s.SingleTouch, &s.MultiTouch, &avgTouches, &avgDays, &longest)
	if err != nil {
		return s, err
	}
	if avgTouches != nil {
		s.AvgTouches = round2(*avgTouches)
	}
	if avgDays != nil {
		s.AvgDaysToConvert = round2(*avgDays)
	}
	if longest != nil {
		s.LongestPath = *longest
	}
	return s, nil
}

func round2(v float64) float64 {
	if v < 0 {
		return -float64(int64(-v*100+0.5)) / 100
	}
	return float64(int64(v*100+0.5)) / 100
}
