package app

// Shared helpers for the analytics endpoints: the plan
// history clamp (one rule for summary, top links, click log, export, campaigns,
// reports, QR scans and customers), the filter-aware cache key, and the
// "does this request carry filters" test used to keep the ClickHouse fast path
// accurate.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
)

// analyticsFilterParams are the query parameters buildAnalyticsScope reads.
var analyticsFilterParams = []string{
	"countries", "country", "devices", "device", "domains", "domain",
	"campaigns", "campaign", "tags", "tag",
	"referrerType", "referrer_type", "referrers", "filters",
}

// analyticsHasFilters reports whether r narrows the analytics scope beyond
// "these links, this period". Pre-aggregated stores (ClickHouse daily MV) can't
// apply these, so callers fall back to Postgres when it returns true.
func analyticsHasFilters(r *http.Request) bool {
	q := r.URL.Query()
	for _, k := range analyticsFilterParams {
		for _, v := range q[k] {
			if strings.TrimSpace(v) != "" {
				return true
			}
		}
	}
	return false
}

// analyticsQueryFingerprint is a stable digest of every query parameter that
// can change an analytics answer (cache busters excluded), so two requests
// with different filters never share a cache entry.
func analyticsQueryFingerprint(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		switch k {
		case "_", "t", "ts", "nocache", "cb":
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		b.WriteString(url.QueryEscape(k))
		b.WriteByte('=')
		b.WriteString(url.QueryEscape(strings.Join(vals, "\x1f")))
		b.WriteByte('&')
	}
	return b.String()
}

// analyticsCacheKey builds a bounded cache key from the scope (user, codes)
// and every filter. Codes are hashed: a workspace can have thousands.
func analyticsCacheKey(prefix, userID string, codes []string, r *http.Request, days int, extra ...string) string {
	h := sha256.New()
	sorted := append([]string(nil), codes...)
	sort.Strings(sorted)
	h.Write([]byte(strings.Join(sorted, ",")))
	h.Write([]byte{0})
	h.Write([]byte(analyticsQueryFingerprint(r.URL.Query())))
	for _, e := range extra {
		h.Write([]byte{0})
		h.Write([]byte(e))
	}
	sum := hex.EncodeToString(h.Sum(nil))[:32]
	return prefix + ":" + userID + ":" + strconv.Itoa(days) + ":" + sum
}

// historyWindow is the result of clamping a requested period to the plan's
// analytics history.
type historyWindow struct {
	Days    int       // effective period in days
	Since   time.Time // start of the effective period (UTC)
	Limited bool      // true when the plan shortened the requested period
}

// clampHistoryDays applies a plan's history limit (maxDays <= 0 = unlimited).
func clampHistoryDays(requested, maxDays int) (int, bool) {
	if requested <= 0 {
		requested = 30
	}
	if maxDays > 0 && requested > maxDays {
		return maxDays, true
	}
	return requested, false
}

// analyticsPlanFor resolves the plan whose history limit applies: the
// workspace's plan when the request is workspace-scoped, else the user's.
//
// The workspace id usually comes from the query string, so a caller may only
// borrow the limit of a workspace it belongs to. Without that check any paid
// workspace's UUID lifted a free plan's limit, and period_days in the reply told
// the caller whether that workspace pays. A non-member gets the free plan.
// userID == "" is a server-side caller (scheduled report emails) acting on a
// report's own workspace, so it is not checked.
func analyticsPlanFor(ctx context.Context, userID, workspaceID string) (saas.Plan, error) {
	if ws := strings.TrimSpace(workspaceID); ws != "" && looksLikeUUID(ws) {
		if strings.TrimSpace(userID) != "" {
			_, member, err := effectiveWorkspaceRole(ctx, ws, userID)
			if err != nil {
				return saas.Plan{}, err
			}
			if !member {
				return saas.PlanForName("free"), nil
			}
		}
		return saas.GetWorkspacePlan(ctx, ws)
	}
	return saas.GetUserPlan(ctx, userID)
}

// linkWorkspaceByCode returns the workspace of a live link, or "" for a personal
// link, an unknown code or a lookup error.
func linkWorkspaceByCode(ctx context.Context, shortCode string) string {
	if db.Pool == nil || strings.TrimSpace(shortCode) == "" {
		return ""
	}
	var ws string
	_ = db.Pool.QueryRow(ctx,
		`SELECT COALESCE(workspace_id::text, '') FROM links WHERE short_code = $1 AND deleted_at IS NULL`,
		shortCode).Scan(&ws)
	return ws
}

// analyticsScopeWorkspaceKey carries a workspace the handler has already
// authorized (a campaign's own workspace), so the history clamp uses that
// workspace's plan instead of whatever ?workspace= the caller sent.
type analyticsScopeWorkspaceKey struct{}

// withAnalyticsWorkspace pins the history clamp of r to workspaceID.
func withAnalyticsWorkspace(r *http.Request, workspaceID string) *http.Request {
	if strings.TrimSpace(workspaceID) == "" {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), analyticsScopeWorkspaceKey{}, workspaceID))
}

// analyticsHistoryWindow is the history clamp: every analytics-like endpoint
// (summary, top links, click log, export, campaigns, reports, QR scans,
// customers) calls it so a free plan's limit can't be sidestepped through a
// different endpoint. On a plan lookup error it fails closed to the free
// plan's limit rather than serving unlimited history.
func analyticsHistoryWindow(ctx context.Context, userID, workspaceID string, requestedDays int) historyWindow {
	maxDays := saas.FreePlanHistoryDays()
	if plan, err := analyticsPlanFor(ctx, userID, workspaceID); err == nil {
		maxDays = plan.AnalyticsRetentionDays
	}
	days, limited := clampHistoryDays(requestedDays, maxDays)
	return historyWindow{Days: days, Since: time.Now().UTC().AddDate(0, 0, -days), Limited: limited}
}

// analyticsWindowFromRequest parses ?days= / ?period= and clamps it to the plan
// of analyticsScopeWorkspace.
func analyticsWindowFromRequest(ctx context.Context, r *http.Request, userID string) historyWindow {
	days, _ := parseDays(r)
	return analyticsHistoryWindow(ctx, userID, analyticsScopeWorkspace(ctx, r, userID, ""), days)
}

// analyticsLinkWorkspace is the workspace of the one link a request is about
// (code, else ?alias= or ?shortCode=), when the caller can read that link. ""
// for a personal link, an unknown code, or no link.
func analyticsLinkWorkspace(ctx context.Context, r *http.Request, userID, code string) string {
	if code == "" {
		q := r.URL.Query()
		if code = q.Get("alias"); code == "" {
			code = q.Get("shortCode")
		}
	}
	if ws := linkWorkspaceByCode(ctx, code); ws != "" {
		if _, allowed := userCanAccessLink(ctx, userID, code); allowed {
			return ws
		}
	}
	return ""
}

// analyticsScopeWorkspace is the workspace whose plan governs an analytics
// request: the one link's workspace (analyticsLinkWorkspace), else the pinned or
// named workspace, else the API key's own. The link's workspace wins over
// ?workspace=, so a member of a paid workspace cannot read a free workspace's
// link on the paid plan.
func analyticsScopeWorkspace(ctx context.Context, r *http.Request, userID, code string) string {
	if ws := analyticsLinkWorkspace(ctx, r, userID, code); ws != "" {
		return ws
	}
	if pinned, _ := r.Context().Value(analyticsScopeWorkspaceKey{}).(string); pinned != "" {
		return pinned
	}
	if ws := analyticsWorkspaceParam(r); ws != "" {
		return ws
	}
	return boundWorkspace(r.Context())
}

// analyticsRequestPlan is the plan an analytics request is served under: that of
// analyticsScopeWorkspace (membership-checked), or the caller's best plan when
// the request covers their own links across workspaces.
func analyticsRequestPlan(ctx context.Context, r *http.Request, userID, code string) (saas.Plan, error) {
	return analyticsPlanFor(ctx, userID, analyticsScopeWorkspace(ctx, r, userID, code))
}

// analyticsWorkspaceParam reads the workspace id from the usual parameters, in
// the order saas.RequireFeature reads them, so the gate and the scope agree.
func analyticsWorkspaceParam(r *http.Request) string {
	q := r.URL.Query()
	for _, k := range []string{"workspace", "workspaceId", "workspace_id"} {
		if v := strings.TrimSpace(q.Get(k)); v != "" {
			return v
		}
	}
	return ""
}

// clampSince moves since forward so it is never earlier than the plan window.
func (hw historyWindow) clampSince(since time.Time) time.Time {
	if since.Before(hw.Since) {
		return hw.Since
	}
	return since
}

// meta is merged into responses: period_days always, history_limited when set.
func (hw historyWindow) meta() map[string]any {
	m := map[string]any{"period_days": hw.Days}
	if hw.Limited {
		m["history_limited"] = true
	}
	return m
}

// campaignRangeForRequest is parseCampaignRange(?days=) clamped to the plan's
// analytics history (analyticsHistoryWindow), so "all time" on a free plan
// means the free plan's window, as on every other analytics screen. The second
// result reports whether the clamp applied.
func campaignRangeForRequest(r *http.Request) (campaignRange, bool) {
	rng := parseCampaignRange(r.URL.Query().Get("days"), time.Now().UTC())
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	requested := rng.Days
	if requested == 0 {
		requested = 1 << 20 // all time
	}
	ws := analyticsWorkspaceParam(r)
	if pinned, _ := r.Context().Value(analyticsScopeWorkspaceKey{}).(string); pinned != "" {
		ws = pinned
	}
	hw := analyticsHistoryWindow(r.Context(), userID, ws, requested)
	if hw.Limited {
		return campaignRange{Days: hw.Days, Since: hw.Since}, true
	}
	return rng, false
}
