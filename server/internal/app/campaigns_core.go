package app

// The parts of campaigns that act on traffic and data: UTM tags applied on the
// redirect, what a paused or ended campaign does to a click, and what deleting
// a campaign does to its links. They live apart from the HTTP handlers in
// campaigns.go so they can be tested without a request.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/db"
)

// UTMs on the redirect

// linkUTM is a link's own UTM fields, as stored on the link row.
type linkUTM struct {
	Source, Medium, Campaign string
	Term, Content            string
}

func (u linkUTM) empty() bool {
	return strings.TrimSpace(u.Source) == "" && strings.TrimSpace(u.Medium) == "" && strings.TrimSpace(u.Campaign) == "" &&
		strings.TrimSpace(u.Term) == "" && strings.TrimSpace(u.Content) == ""
}

type ctxKeyLinkUTM struct{}

// withLinkUTM attaches a link's UTMs to the request, for fastRedirect to apply.
func withLinkUTM(ctx context.Context, u linkUTM) context.Context {
	if u.empty() {
		return ctx
	}
	return context.WithValue(ctx, ctxKeyLinkUTM{}, u)
}

func linkUTMFromContext(ctx context.Context) linkUTM {
	u, _ := ctx.Value(ctxKeyLinkUTM{}).(linkUTM)
	return u
}

// applyLinkUTMs adds the link's UTM fields to a destination URL.
//
// Rules, each of which matters:
//   - All five keys (utm_source/medium/campaign/term/content) are applied.
//   - A key that is set on the link wins over the same key already present in the
//     destination: the create form bakes the UTMs into the URL, and a later edit of
//     the link's UTM must not be shadowed by that stale baked-in copy. A key that is
//     not set on the link is left exactly as the destination has it.
//   - The rest of the existing query is kept verbatim (order and escaping), never
//     re-encoded. url.Values.Encode sorts keys and normalises escaping, which can
//     change what a destination server receives.
//   - Anything that is not an absolute http(s) URL is returned untouched, because the
//     redirect would refuse it anyway and a rewrite must never be what breaks it.
func applyLinkUTMs(raw string, u linkUTM) string {
	if u.empty() {
		return raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return raw
	}
	if s := strings.ToLower(parsed.Scheme); s != "http" && s != "https" {
		return raw
	}
	existing := parsed.Query()
	extra := url.Values{}
	for _, kv := range [][2]string{
		{"utm_source", u.Source}, {"utm_medium", u.Medium}, {"utm_campaign", u.Campaign},
		{"utm_term", u.Term}, {"utm_content", u.Content},
	} {
		v := strings.TrimSpace(kv[1])
		if v == "" {
			continue
		}
		if vals, ok := existing[kv[0]]; ok && len(vals) == 1 && vals[0] == v {
			continue // already exactly right; leave the URL untouched
		}
		extra.Set(kv[0], v)
	}
	if len(extra) == 0 {
		return raw
	}
	// Drop the destination's own copies of the keys the link overrides, keeping
	// every other pair byte-for-byte.
	kept := []string{}
	if parsed.RawQuery != "" {
		for _, pair := range strings.Split(parsed.RawQuery, "&") {
			if pair == "" {
				continue
			}
			k := pair
			if i := strings.IndexByte(pair, '='); i >= 0 {
				k = pair[:i]
			}
			if dk, err := url.QueryUnescape(k); err == nil {
				k = dk
			}
			if _, overridden := extra[k]; overridden {
				continue
			}
			kept = append(kept, pair)
		}
	}
	// Encode sorts, which is fine for the keys we add: their order cannot change
	// anything the destination already relied on.
	kept = append(kept, extra.Encode())
	parsed.RawQuery = strings.Join(kept, "&")
	return parsed.String()
}

// Campaign state on the redirect

const (
	inactiveKeep     = "keep"
	inactiveFallback = "fallback"
)

// linkCampaignState is the owning campaign's state, joined onto the redirect lookup.
// Status is "" when the link belongs to no live campaign.
type linkCampaignState struct {
	Status           string
	InactiveBehavior string
	FallbackURL      string
	StartDate        *time.Time
}

// canDivert reports whether this campaign is configured to redirect elsewhere when
// inactive. A link whose campaign can divert must be evaluated on every click.
func (c linkCampaignState) canDivert() bool {
	return c.Status != "" && c.InactiveBehavior == inactiveFallback && strings.TrimSpace(c.FallbackURL) != ""
}

// fallbackTarget returns where to send a click instead of the link's destination.
func (c linkCampaignState) fallbackTarget(now time.Time) (string, bool) {
	if !c.canDivert() || !isCampaignInactive(c.Status, c.StartDate, now) {
		return "", false
	}
	return c.FallbackURL, true
}

// isCampaignInactive reports whether a campaign is not currently running.
//
// "scheduled" is inactive only until its start date. The status worker flips it to
// active, but only every thirty minutes, so without the date check a campaign's first
// half hour would be diverted even though it had started.
func isCampaignInactive(status string, start *time.Time, now time.Time) bool {
	switch status {
	case "paused", "ended":
		return true
	case "scheduled":
		if start == nil {
			return true
		}
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		return start.After(today)
	default:
		return false
	}
}

func campaignCanDivert(ctx context.Context, campaignID string) bool {
	if db.Pool == nil {
		return false
	}
	var ok bool
	_ = db.Pool.QueryRow(ctx,
		`SELECT inactive_behavior = 'fallback' AND COALESCE(fallback_url,'') <> ''
		   FROM campaigns WHERE id = $1 AND deleted_at IS NULL`, campaignID).Scan(&ok)
	return ok
}

// Dates

// validateCampaignDates refuses an end before the start; the status worker would
// otherwise move the campaign between states that make no sense.
func validateCampaignDates(start, end string) error {
	start, end = strings.TrimSpace(start), strings.TrimSpace(end)
	var s, e time.Time
	var err error
	if start != "" {
		if s, err = time.Parse("2006-01-02", start); err != nil {
			return errors.New("start_date must be a date in YYYY-MM-DD form")
		}
	}
	if end != "" {
		if e, err = time.Parse("2006-01-02", end); err != nil {
			return errors.New("end_date must be a date in YYYY-MM-DD form")
		}
	}
	if start != "" && end != "" && e.Before(s) {
		return errors.New("The end date is before the start date")
	}
	return nil
}

// validateCampaignSchedule refuses a status that campaignStatusWorker would undo at
// its next run: running (active or scheduled) after the end date, or scheduled with
// no start date still to come.
//
// Accepting them would let "Resume" on an ended campaign answer success while the
// worker ends it again within half an hour, and leave a campaign scheduled without a
// future start stuck forever or live at the next tick. start and end are YYYY-MM-DD
// (validateCampaignDates), so they compare as strings; today is a UTC date, like the
// worker's CURRENT_DATE.
func validateCampaignSchedule(status, start, end string, today time.Time) error {
	day := today.UTC().Format("2006-01-02")
	if (status == "active" || status == "scheduled") && end != "" && end < day {
		return fmt.Errorf("This campaign's end date (%s) has passed. Clear it or pick a later date to run the campaign again, or set the status to Ended.", end)
	}
	if status == "scheduled" && (start == "" || start <= day) {
		return errors.New("A scheduled campaign needs a start date after today. Set one, or make the campaign active.")
	}
	return nil
}

// Reporting window

// campaignRange is the period every number on a campaign screen covers, so the chart
// and the totals on one page always agree.
type campaignRange struct {
	Days  int // 0 = all time
	Since time.Time
}

func parseCampaignRange(raw string, now time.Time) campaignRange {
	switch strings.TrimSpace(raw) {
	case "7":
		return campaignRange{7, now.AddDate(0, 0, -7)}
	case "90":
		return campaignRange{90, now.AddDate(0, 0, -90)}
	case "365":
		return campaignRange{365, now.AddDate(0, 0, -365)}
	case "0", "all":
		// A fixed early instant rather than the zero time: it is a valid timestamptz
		// and keeps every query a plain ">= $n" with no special case.
		return campaignRange{0, time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)}
	default:
		return campaignRange{30, now.AddDate(0, 0, -30)}
	}
}

// Money

// currencyTotal is revenue in one currency. Amounts in different currencies cannot be
// added, so each currency gets its own total.
type currencyTotal struct {
	Currency  string `json:"currency"`
	Amount    int64  `json:"amount"`
	Sales     int64  `json:"sales"`
	Customers int64  `json:"customers"`
}

// primaryCurrency picks the currency to headline: the one with the most revenue, with
// sales count and then code breaking ties so the choice is stable between requests.
func primaryCurrency(totals []currencyTotal) (currencyTotal, bool) {
	if len(totals) == 0 {
		return currencyTotal{}, false
	}
	best := totals[0]
	for _, t := range totals[1:] {
		if t.Amount > best.Amount ||
			(t.Amount == best.Amount && t.Sales > best.Sales) ||
			(t.Amount == best.Amount && t.Sales == best.Sales && t.Currency < best.Currency) {
			best = t
		}
	}
	return best, true
}

// campaignROI computes return on spend only when the inputs support it.
//
// It returns ok=false, with a reason the UI shows, when:
//   - there is no cost to compare against;
//   - the cost and the revenue are in different currencies (no conversion is applied,
//     because an exchange rate picked here would be a guess presented as a result);
//   - the cost is a lifetime budget but the revenue is for a shorter window, which
//     would make every campaign look worse the shorter the window chosen.
func campaignROI(revenue currencyTotal, costMinor int64, costCurrency string, costIsLifetimeBudget bool, rng campaignRange) (roi float64, ok bool, reason string) {
	if costMinor <= 0 {
		return 0, false, "Add a budget or connect ad spend to see return on spend."
	}
	if costCurrency != "" && revenue.Currency != "" && !strings.EqualFold(costCurrency, revenue.Currency) {
		return 0, false, fmt.Sprintf("Spend is in %s and revenue is in %s, so they can't be compared.",
			strings.ToUpper(costCurrency), strings.ToUpper(revenue.Currency))
	}
	if costIsLifetimeBudget && rng.Days != 0 {
		return 0, false, "The budget covers the whole campaign. Choose \"All time\" to compare it with revenue."
	}
	r := float64(revenue.Amount-costMinor) / float64(costMinor)
	return float64(int64(r*10000+sign(r)*0.5)) / 100, true, ""
}

func sign(f float64) float64 {
	if f < 0 {
		return -1
	}
	return 1
}

// UTM governance

var utmFields = []string{"utm_source", "utm_medium", "utm_campaign"}

type utmRule struct {
	Field         string   `json:"field"`
	AllowedValues []string `json:"allowedValues"`
	Pattern       string   `json:"pattern"`
	Required      bool     `json:"required"`
}

func (r utmRule) isEmpty() bool {
	return len(r.AllowedValues) == 0 && strings.TrimSpace(r.Pattern) == "" && !r.Required
}

// compileUTMPattern anchors a rule pattern so it must match the whole value. An
// unanchored "[a-z]+" would otherwise accept "Spring Sale!" because it contains "pring".
func compileUTMPattern(p string) (*regexp.Regexp, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return nil, nil
	}
	if len(p) > 200 {
		return nil, errors.New("pattern must be 200 characters or fewer")
	}
	return regexp.Compile("^(?:" + p + ")$")
}

// checkUTMRule validates one value against one rule.
func checkUTMRule(rule utmRule, value string, enforceRequired bool) error {
	label := strings.TrimPrefix(rule.Field, "utm_")
	v := strings.TrimSpace(value)
	if v == "" {
		if enforceRequired && rule.Required {
			return fmt.Errorf("UTM %s is required by this workspace's rules", label)
		}
		return nil
	}
	if len(rule.AllowedValues) > 0 {
		allowed := false
		for _, a := range rule.AllowedValues {
			if strings.EqualFold(strings.TrimSpace(a), v) {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("UTM %s %q is not allowed. Allowed values: %s",
				label, v, strings.Join(rule.AllowedValues, ", "))
		}
	}
	if re, err := compileUTMPattern(rule.Pattern); err == nil && re != nil && !re.MatchString(v) {
		return fmt.Errorf("UTM %s %q does not match this workspace's naming rule (%s)", label, v, rule.Pattern)
	}
	return nil
}

func loadUTMRules(ctx context.Context, workspaceID string) (map[string]utmRule, error) {
	rules := map[string]utmRule{}
	if db.Pool == nil || strings.TrimSpace(workspaceID) == "" {
		return rules, nil
	}
	rows, err := db.Pool.Query(ctx,
		`SELECT field, allowed_values, COALESCE(pattern,''), required FROM utm_rules WHERE workspace_id = $1`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r utmRule
		if err := rows.Scan(&r.Field, &r.AllowedValues, &r.Pattern, &r.Required); err == nil {
			rules[r.Field] = r
		}
	}
	return rules, rows.Err()
}

// validateUTMValues enforces the workspace's rules on a set of UTM values.
//
// Fails closed on a database error: a governance check that passes when it
// cannot run is a governance check in name only.
func validateUTMValues(ctx context.Context, workspaceID, source, medium, campaign string, enforceRequired bool) error {
	rules, err := loadUTMRules(ctx, workspaceID)
	if err != nil {
		if logger != nil {
			logger.Warn("load utm rules", zap.String("workspace", workspaceID), zap.Error(err))
		}
		return errors.New("Couldn't check this workspace's UTM rules. Try again in a moment.")
	}
	values := map[string]string{"utm_source": source, "utm_medium": medium, "utm_campaign": campaign}
	for _, f := range utmFields {
		if rule, ok := rules[f]; ok {
			if err := checkUTMRule(rule, values[f], enforceRequired); err != nil {
				return err
			}
		}
	}
	return nil
}

// Membership and ownership

type dbExecer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// applyCampaignMembershipWith adds links to a campaign and gives them its defaults.
//
// Workspace isolation is in the INSERT itself: only links in the campaign's own
// workspace can join, so a foreign id changes nothing. For every link now a member it
// then sets the revenue owner when the link has none (first campaign wins, so joining a
// second campaign never moves revenue) and fills blank UTM fields from the campaign.
func applyCampaignMembershipWith(ctx context.Context, ex dbExecer, campaignID string, linkIDs []string) (int64, error) {
	if len(linkIDs) == 0 {
		return 0, nil
	}
	tag, err := ex.Exec(ctx, `
		INSERT INTO campaign_links (campaign_id, link_id)
		SELECT c.id, l.id
		  FROM campaigns c
		  JOIN links l ON l.workspace_id = c.workspace_id
		 WHERE c.id = $1 AND c.deleted_at IS NULL
		   AND l.id = ANY($2::uuid[]) AND l.deleted_at IS NULL
		ON CONFLICT DO NOTHING`, campaignID, linkIDs)
	if err != nil {
		return 0, err
	}
	if _, err := ex.Exec(ctx, `
		UPDATE links l
		   SET primary_campaign_id = COALESCE(l.primary_campaign_id, c.id),
		       utm_source   = COALESCE(NULLIF(l.utm_source,''),   NULLIF(c.utm_source,'')),
		       utm_medium   = COALESCE(NULLIF(l.utm_medium,''),   NULLIF(c.utm_medium,'')),
		       utm_campaign = COALESCE(NULLIF(l.utm_campaign,''), NULLIF(c.utm_campaign,'')),
		       updated_at   = NOW()
		  FROM campaigns c, campaign_links cl
		 WHERE c.id = $1 AND cl.campaign_id = c.id AND cl.link_id = l.id
		   AND l.workspace_id = c.workspace_id
		   AND l.id = ANY($2::uuid[]) AND l.deleted_at IS NULL`, campaignID, linkIDs); err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func applyCampaignMembership(ctx context.Context, campaignID string, linkIDs []string) (int64, error) {
	n, err := applyCampaignMembershipWith(ctx, db.Pool, campaignID, linkIDs)
	if err == nil {
		evictLinksCache(ctx, linkIDs)
	}
	return n, err
}

// reownLinksAway moves revenue ownership off a campaign for the given links (or all of
// its links when linkIDs is nil), to each link's oldest other live membership, or to
// nothing. Used when a link leaves a campaign and when a campaign is deleted.
//
// Without this a link kept pointing at the campaign it had left, and because
// ownership is "first campaign wins" it could never be owned by another.
func reownLinksAway(ctx context.Context, ex dbExecer, campaignID string, linkIDs []string) error {
	_, err := ex.Exec(ctx, `
		UPDATE links l
		   SET primary_campaign_id = (
		        SELECT cl.campaign_id
		          FROM campaign_links cl
		          JOIN campaigns c ON c.id = cl.campaign_id AND c.deleted_at IS NULL
		                          AND c.workspace_id = l.workspace_id
		         WHERE cl.link_id = l.id AND cl.campaign_id <> $1
		         ORDER BY c.created_at, c.id
		         LIMIT 1),
		       updated_at = NOW()
		 WHERE l.primary_campaign_id = $1
		   AND ($2::uuid[] IS NULL OR l.id = ANY($2::uuid[]))`, campaignID, nullableUUIDs(linkIDs))
	return err
}

func nullableUUIDs(ids []string) any {
	if ids == nil {
		return nil
	}
	return ids
}

// campaignLinkIDs lists a campaign's member links.
func campaignLinkIDs(ctx context.Context, campaignID string) []string {
	var ids []string
	rows, err := db.Pool.Query(ctx, `SELECT link_id::text FROM campaign_links WHERE campaign_id = $1`, campaignID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

// evictLinksCache drops cached redirects so a campaign change takes effect on the next
// click rather than when the cache entry happens to expire.
func evictLinksCache(ctx context.Context, linkIDs []string) {
	for _, id := range linkIDs {
		evictRedirectCacheForLink(ctx, id)
	}
}

// propagateCampaignUTMs pushes an edited campaign UTM value to its member links.
//
// Only links still carrying the old campaign value, or none at all, are changed. A link
// whose value was set to something else on purpose keeps it: that is a per-link override,
// and a campaign edit must not undo it.
func propagateCampaignUTMs(ctx context.Context, campaignID string, before, after linkUTM) error {
	pairs := []struct {
		col      string
		old, new string
	}{
		{"utm_source", before.Source, after.Source},
		{"utm_medium", before.Medium, after.Medium},
		{"utm_campaign", before.Campaign, after.Campaign},
	}
	for _, p := range pairs {
		if p.old == p.new {
			continue
		}
		// The column name comes from the fixed list above, never from input. Only
		// links still in the campaign's workspace: a link moved to another workspace
		// may still have a campaign_links row, and an edit here must not rewrite that
		// workspace's link.
		q := fmt.Sprintf(`
			UPDATE links l SET %[1]s = NULLIF($2,''), updated_at = NOW()
			  FROM campaign_links cl
			  JOIN campaigns c ON c.id = cl.campaign_id
			 WHERE cl.campaign_id = $1 AND cl.link_id = l.id AND l.deleted_at IS NULL
			   AND l.workspace_id = c.workspace_id
			   AND (COALESCE(l.%[1]s,'') = '' OR l.%[1]s = $3)`, p.col)
		if _, err := db.Pool.Exec(ctx, q, campaignID, p.new, p.old); err != nil {
			return err
		}
	}
	return nil
}

// Defaults for links created inside a campaign

type campaignLinkDefaults struct {
	UTMSource, UTMMedium, UTMCampaign string
	DomainID                          string
	QRStyle                           json.RawMessage
}

// loadCampaignLinkDefaults reads a campaign's defaults, refusing a campaign in another
// workspace. The default domain is only returned while it is verified, so a domain that
// lost verification cannot be used to create links that would not resolve.
func loadCampaignLinkDefaults(ctx context.Context, campaignID, workspaceID string) (campaignLinkDefaults, error) {
	var d campaignLinkDefaults
	var qr []byte
	err := db.Pool.QueryRow(ctx, `
		SELECT COALESCE(c.utm_source,''), COALESCE(c.utm_medium,''), COALESCE(c.utm_campaign,''),
		       COALESCE(CASE WHEN dm.verified AND dm.deleted_at IS NULL THEN dm.id::text END, ''),
		       c.default_qr_style
		  FROM campaigns c
		  LEFT JOIN domains dm ON dm.id = c.default_domain_id
		 WHERE c.id = $1 AND c.workspace_id::text = $2 AND c.deleted_at IS NULL`, campaignID, workspaceID).
		Scan(&d.UTMSource, &d.UTMMedium, &d.UTMCampaign, &d.DomainID, &qr)
	if err != nil {
		return d, err
	}
	if len(qr) > 0 {
		d.QRStyle = json.RawMessage(qr)
	}
	return d, nil
}
