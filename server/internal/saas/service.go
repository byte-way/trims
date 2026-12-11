package saas

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/wsauth"
)

// FeatureMinPlan maps a feature to the lowest plan that includes it. Used to
// tell the client which plan to upsell when a gate blocks a request.
var FeatureMinPlan = map[string]string{
	FeatureCustomAlias:       "pro",
	FeatureQRCode:            "pro",
	FeatureAPIAccess:         "pro",
	FeatureAdvancedAnalytics: "pro",
	FeatureCustomDomain:      "pro",
	FeatureBulkShortening:    "pro",
	// Early access: Pro unlocks every feature, so every gate upsells to Pro
	// (Business & Premium are "Upcoming"). Re-point these when those tiers launch.
	FeatureABTesting:          "pro",
	FeatureGeoRouting:         "pro",
	FeatureCSVImport:          "pro",
	FeatureTeamMembers:        "pro",
	FeatureWorkflows:          "pro",
	FeaturePrioritySupport:    "pro",
	FeatureWhiteLabel:         "pro",
	FeaturePasswordProtection: "pro",
	FeatureLinkExpiration:     "pro",
	FeatureDeviceTargeting:    "pro",
	FeatureLinkCloaking:       "pro",
	FeatureLinkPreview:        "pro",
	FeatureAuditLogs:          "pro",
}

// minPlanFor returns the upsell plan id for a feature (defaults to "pro").
func minPlanFor(feature string) string {
	if p, ok := FeatureMinPlan[feature]; ok {
		return p
	}
	return "pro"
}

// planDisplayName maps internal plan ids to the names used in the pricing page and
// in anything a customer reads. The ids are historical: "intermediate" is sold as
// Business and "advanced" as Premium.
var planDisplayName = map[string]string{
	"free":         "Free",
	"basic":        "Free",
	"pro":          "Pro",
	"intermediate": "Business",
	"advanced":     "Premium",
}

// PlanDisplayName returns the customer-facing name for a plan id.
func PlanDisplayName(id string) string {
	if name, ok := planDisplayName[strings.ToLower(strings.TrimSpace(id))]; ok {
		return name
	}
	return "Pro"
}

// featureEventualPlan records where a feature will live once Business and Premium
// launch, for features that early access currently hands to Pro.
//
// FeatureMinPlan is the gate: the plan that unlocks the feature today.
// This is only used to phrase the offer, so a customer is told both what unlocks it
// now and what it normally costs.
var featureEventualPlan = map[string]string{
	FeatureGeoRouting:  "intermediate",
	FeatureABTesting:   "intermediate",
	FeatureTeamMembers: "intermediate",
	FeatureCSVImport:   "intermediate",
	FeatureWorkflows:   "intermediate",
	FeatureWhiteLabel:  "advanced",
}

// UpgradeMessage builds the sentence shown when a gate refuses a request.
//
// Call sites pass the subject ("Geo targeting", "A/B testing") and nothing else, so
// the tier named in the copy is always the tier that opens the gate, and
// it agrees with the JSON requiredPlan the upgrade modal reads.
//
// During early access, when a feature's eventual tier sits above the plan that
// unlocks it, the message says so rather than hiding it. That keeps the pricing
// story accurate in both directions: the customer learns Pro is enough today, and
// that the feature is normally a higher tier.
func UpgradeMessage(feature, subject string) string {
	required := minPlanFor(feature)
	msg := subject + " is available on the " + PlanDisplayName(required) + " plan."
	if eventual, ok := featureEventualPlan[feature]; ok && eventual != required {
		msg += " It is normally part of " + PlanDisplayName(eventual) +
			", and is included with " + PlanDisplayName(required) + " during early access."
	}
	return msg
}

// WriteUpgradeRequired emits a standardized 403 the frontend can detect to open
// the upgrade modal: {"error","code":"upgrade_required","feature","requiredPlan"}.
func WriteUpgradeRequired(w http.ResponseWriter, feature, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":        message,
		"code":         "upgrade_required",
		"feature":      feature,
		"requiredPlan": minPlanFor(feature),
	})
}

// ResolveFeatures returns the full feature flag map for a plan name. Used by the
// billing endpoint so the frontend can pre-emptively lock premium controls.
func ResolveFeatures(planName string) map[string]bool {
	p := planFromName(planName)
	feats := []string{
		FeatureCustomAlias, FeatureQRCode, FeatureAdvancedAnalytics, FeatureAPIAccess,
		FeatureBulkShortening, FeaturePrioritySupport, FeatureCustomDomain, FeatureABTesting,
		FeatureGeoRouting, FeatureCSVImport, FeatureWhiteLabel, FeatureTeamMembers, FeatureWorkflows,
		FeaturePasswordProtection, FeatureLinkExpiration, FeatureDeviceTargeting,
		FeatureLinkCloaking, FeatureLinkPreview, FeatureAuditLogs,
	}
	out := make(map[string]bool, len(feats))
	for _, f := range feats {
		out[f] = HasFeature(p, f)
	}
	return out
}

const (
	FeatureCustomAlias       = "custom_alias"
	FeatureQRCode            = "qr_code"
	FeatureAdvancedAnalytics = "advanced_analytics"
	FeatureAPIAccess         = "api_access"
	FeatureBulkShortening    = "bulk_shortening"
	FeaturePrioritySupport   = "priority_support"
	FeatureCustomDomain      = "custom_domain"
	FeatureABTesting         = "ab_testing"
	FeatureGeoRouting        = "geo_routing"
	FeatureCSVImport         = "csv_import"
	FeatureWhiteLabel        = "white_label"
	FeatureTeamMembers       = "team_members"
	FeatureWorkflows         = "workflows"
	// Advanced link controls: Pro+ (parity with Dub's Pro bundle).
	FeaturePasswordProtection = "password_protection"
	FeatureLinkExpiration     = "link_expiration"
	FeatureDeviceTargeting    = "device_targeting"
	FeatureLinkCloaking       = "link_cloaking"
	FeatureLinkPreview        = "link_preview"

	// FeatureAuditLogs gates the workspace audit log (list + CSV export). Pro,
	// matching the pricing table. Mirrored in src/lib/feature-min-plan.ts.
	FeatureAuditLogs = "audit_logs"
)

type Plan struct {
	ID   string
	Name string
	// Link-creation burst limits. These are ABUSE ceilings, not quotas: the
	// product promises unlimited links, and that promise is about total volume,
	// not about how fast one account may mint them in a single burst. Set them
	// high enough that no human workflow reaches them, but low enough that a
	// script cannot fill the table overnight.
	//
	// Pro's ceiling in particular must stay well above a realistic bulk/CSV
	// import, because those are features Pro customers pay for.
	MaxLinksPerDay      int // -1 or 0 = unlimited
	MaxLinksPerHour     int // -1 or 0 = unlimited
	MaxLinksTotal       int // 0 = unlimited
	CustomDomainEnabled bool
	AnalyticsLevel      string
	APIAccess           bool
	BulkShortening      bool
	PrioritySupport     bool
	CustomAliasEnabled  bool
	QRCodeEnabled       bool
	ABTestingEnabled    bool
	GeoRoutingEnabled   bool
	CSVImportEnabled    bool
	WhiteLabelEnabled   bool
	TeamMembersEnabled  bool
	WorkflowsEnabled    bool
	MaxDomains          int // 0 = unlimited
	// MaxWorkspaces caps how many live workspaces one user may own; the limit
	// comes from the best plan among the workspaces they own. 0 = unlimited.
	MaxWorkspaces int
	// MaxMembers caps a workspace's seats (owner + members + pending, unexpired
	// invitations). 0 = unlimited. Matches billing.planLimitsMap.
	MaxMembers             int
	AnalyticsRetentionDays int

	// Developer-API limits, applied to /api/v1/* (Bearer token). Both are hard
	// numbers rather than 0-means-unlimited: a zero here denies API traffic, so a
	// missing or defaulted value can never be mistaken for unmetered access.
	//
	// These are the metered, commercial allowances. Keep them in step with the
	// published table in src/app/docs/page.tsx: a limit customers cannot read is
	// a limit they will design around and then be surprised by.
	APIRequestsPerMonth int
	APIRatePerMinute    int

	// SessionRatePerMinute bounds the app's own authenticated API (/api/*, cookie
	// or JWT), keyed per user.
	//
	// This is not the developer-API allowance, and the two must not
	// be merged. The dashboard is a heavy, legitimate consumer of /api/*: a
	// customer browsing analytics would burn a metered API quota just by using the
	// product, and then file a ticket saying they are out of API quota despite
	// never having touched the API.
	//
	// What it is for: /api/* exposes the same capabilities as the paid API, so
	// without a ceiling here the entire priced ladder is bypassable by scripting
	// the cookie endpoints. Size it generously for a human driving a browser and
	// uselessly for bulk automation. A heavy dashboard page issues on the order of
	// 10-30 requests, so even the free tier has a wide margin.
	//
	// Applied per endpoint group rather than as a global total, because a page load
	// fans out across several groups: see rateLimitMiddlewareMode.
	SessionRatePerMinute int
}

type cachedPlan struct {
	plan      Plan
	expiresAt time.Time
}

// Sharded plan cache.
//
// A single-mutex cache would be a contention point when many authenticated
// requests arrive at once, because every miss takes the write lock to insert
// the fetched plan. So the cache is split into 32 independent shards, each with
// its own RWMutex and map. Shard selection uses the last byte of the userID
// string, which is typically a UUID hex character: good distribution with zero
// allocation.
//
// Eviction: a background goroutine sweeps each shard every PlanCacheTTL/2. The
// write path only evicts when a shard exceeds its hard cap (1 600 entries),
// keeping the hot path O(1) in the common case.

const (
	planCacheShardCount  = 32
	planCacheCapPerShard = 1600 // 32 × 1600 = 51 200 total entries
)

type planCacheShard struct {
	mu    sync.RWMutex
	items map[string]cachedPlan
}

type shardedPlanCache struct {
	shards [planCacheShardCount]planCacheShard
}

func newShardedPlanCache() *shardedPlanCache {
	c := &shardedPlanCache{}
	for i := range c.shards {
		c.shards[i].items = make(map[string]cachedPlan, 64)
	}
	return c
}

func (c *shardedPlanCache) shard(userID string) *planCacheShard {
	if len(userID) == 0 {
		return &c.shards[0]
	}
	return &c.shards[int(userID[len(userID)-1])%planCacheShardCount]
}

func (c *shardedPlanCache) get(userID string) (Plan, bool) {
	s := c.shard(userID)
	now := time.Now()
	s.mu.RLock()
	entry, ok := s.items[userID]
	s.mu.RUnlock()
	if !ok {
		return Plan{}, false
	}
	if now.After(entry.expiresAt) {
		// Stale: delete under write lock with double-check.
		s.mu.Lock()
		if e, still := s.items[userID]; still && now.After(e.expiresAt) {
			delete(s.items, userID)
		}
		s.mu.Unlock()
		return Plan{}, false
	}
	return entry.plan, true
}

func (c *shardedPlanCache) set(userID string, plan Plan, ttl time.Duration) {
	if strings.TrimSpace(userID) == "" || ttl <= 0 {
		return
	}
	s := c.shard(userID)
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[userID] = cachedPlan{plan: plan, expiresAt: now.Add(ttl)}
	// Hard cap per shard: evict expired entries when over limit.
	if len(s.items) > planCacheCapPerShard {
		for id, entry := range s.items {
			if now.After(entry.expiresAt) {
				delete(s.items, id)
			}
			if len(s.items) <= planCacheCapPerShard*3/4 {
				break
			}
		}
	}
}

func (c *shardedPlanCache) delete(userID string) {
	s := c.shard(userID)
	s.mu.Lock()
	delete(s.items, userID)
	s.mu.Unlock()
}

// evictAll sweeps all shards and removes expired entries.
// Called by the background eviction goroutine.
func (c *shardedPlanCache) evictAll() {
	now := time.Now()
	for i := range c.shards {
		s := &c.shards[i]
		s.mu.Lock()
		for id, entry := range s.items {
			if now.After(entry.expiresAt) {
				delete(s.items, id)
			}
		}
		s.mu.Unlock()
	}
}

var globalPlanCache = newShardedPlanCache()

func init() {
	go planCacheEvictionLoop()
}

// planCacheEvictionLoop sweeps all shards every PlanCacheTTL/2.
// Each shard is locked independently so the sweep never blocks all shards
// simultaneously.
func planCacheEvictionLoop() {
	ticker := time.NewTicker(PlanCacheTTL() / 2)
	defer ticker.Stop()
	for range ticker.C {
		globalPlanCache.evictAll()
	}
}

func defaultFreePlan() Plan {
	// Strategy: give away the link product, sell the analytics product.
	//
	// The link side stays unlimited: unlimited links, unlimited
	// redirects, custom aliases, styled QR codes, one custom domain. That is the
	// acquisition engine: it costs little to serve, and every shared trims.app
	// link advertises the platform. Redirects are never metered.
	//
	// What is paid is depth and history: 30 days of analytics instead of two
	// years, shallow breakdowns, and none of the conversion/team/API surface.
	// "I can only see the last 30 days" is the natural upgrade trigger
	// for an analytics product.
	//
	// Retention was 365 days, which combined with unlimited everything left the
	// free tier with no ceiling at all: nothing ever ran out, so nobody had a
	// reason to upgrade. For reference, Dub bills itself as the most generous
	// free plan on the market at 25 links/mo, 1K events/mo and 30-day retention.
	return Plan{
		Name:                   "free",
		MaxLinksPerDay:         500, // abuse ceiling, not a product quota
		MaxLinksPerHour:        100,
		MaxLinksTotal:          0, // unlimited total links
		CustomDomainEnabled:    true,
		MaxDomains:             1,
		MaxWorkspaces:          1,
		MaxMembers:             1,
		AnalyticsLevel:         "basic",
		APIAccess:              false,
		BulkShortening:         false,
		PrioritySupport:        false,
		CustomAliasEnabled:     true,
		QRCodeEnabled:          true,
		ABTestingEnabled:       false,
		GeoRoutingEnabled:      false,
		CSVImportEnabled:       false,
		WhiteLabelEnabled:      false,
		AnalyticsRetentionDays: 30,
		// Creating a token requires Pro (FeatureAPIAccess), but an already-issued
		// token keeps working after a downgrade. A small grace
		// allowance makes that degrade gracefully instead of breaking a customer's
		// integration the moment they downgrade.
		//
		// So the published "API access is not included on Free" is accurate about
		// what you can buy: no new token can be minted. It is not a claim that an
		// existing token is severed mid-month.
		APIRequestsPerMonth:  1000,
		APIRatePerMinute:     10,
		SessionRatePerMinute: 120,
	}
}

// planFromName maps a subscription's plan name to its limits.
//
// This is the enforcement source of truth: GetUserPlan never SELECTs the plans
// table. The plans rows (see migration 048) mirror these numbers for the pricing
// page and admin tooling, so API limits must be changed in both places.
func planFromName(name string) Plan {
	switch strings.ToLower(name) {
	case "pro":
		// Early access: Pro unlocks every feature so real customers exercise the
		// full product. Tiering is by limits (domains/workspaces/members/
		// retention), not features. When Business & Premium launch, higher
		// limits + scale features move up: grandfather existing Pro users.
		return Plan{
			Name:                   "pro",
			MaxLinksPerDay:         10000,
			MaxLinksPerHour:        1000,
			MaxLinksTotal:          0,
			CustomDomainEnabled:    true,
			MaxDomains:             5,
			MaxWorkspaces:          3,
			MaxMembers:             5,
			AnalyticsLevel:         "advanced",
			APIAccess:              true,
			BulkShortening:         true,
			PrioritySupport:        true,
			CustomAliasEnabled:     true,
			QRCodeEnabled:          true,
			ABTestingEnabled:       true,
			GeoRoutingEnabled:      true,
			CSVImportEnabled:       true,
			WhiteLabelEnabled:      true,
			TeamMembersEnabled:     true,
			WorkflowsEnabled:       true,
			AnalyticsRetentionDays: 730,
			// Raised from 30/min. Thirty requests a minute is half a request per
			// second, which cannot drive a bulk workflow, and the docs advertised
			// 1,200: customers were designing against a number 40x the enforced
			// one. These figures are what src/app/docs/page.tsx now publishes.
			APIRequestsPerMonth:  100000,
			APIRatePerMinute:     600,
			SessionRatePerMinute: 600,
		}
	case "intermediate":
		// Business sits above Pro, so it must include everything Pro has. White
		// label was false here while early-access Pro had it, so a Business
		// workspace was locked out of white-label branding and custom dashboard
		// domains that a cheaper Pro workspace could use (the pricing table says
		// Business includes it). TestHigherPlansIncludeEverythingBelow pins this.
		return Plan{
			Name:                   "intermediate",
			MaxLinksPerDay:         25000,
			MaxLinksPerHour:        2500,
			MaxLinksTotal:          0,
			CustomDomainEnabled:    true,
			MaxDomains:             25,
			MaxWorkspaces:          10,
			MaxMembers:             20,
			AnalyticsLevel:         "advanced",
			APIAccess:              true,
			BulkShortening:         true,
			PrioritySupport:        true,
			CustomAliasEnabled:     true,
			QRCodeEnabled:          true,
			ABTestingEnabled:       true,
			GeoRoutingEnabled:      true,
			CSVImportEnabled:       true,
			WhiteLabelEnabled:      true,
			TeamMembersEnabled:     true,
			WorkflowsEnabled:       true,
			AnalyticsRetentionDays: 1095,
			APIRequestsPerMonth:    500000,
			APIRatePerMinute:       1500,
			SessionRatePerMinute:   900,
		}
	case "advanced":
		return Plan{
			Name:                   "advanced",
			MaxLinksPerDay:         50000,
			MaxLinksPerHour:        5000,
			MaxLinksTotal:          0,
			CustomDomainEnabled:    true,
			MaxDomains:             0, // unlimited
			AnalyticsLevel:         "advanced",
			APIAccess:              true,
			BulkShortening:         true,
			PrioritySupport:        true,
			CustomAliasEnabled:     true,
			QRCodeEnabled:          true,
			ABTestingEnabled:       true,
			GeoRoutingEnabled:      true,
			CSVImportEnabled:       true,
			WhiteLabelEnabled:      true,
			TeamMembersEnabled:     true,
			WorkflowsEnabled:       true,
			AnalyticsRetentionDays: 3650, // unlimited (10y)
			// 3,000/min is 50 requests a second sustained from one workspace, which
			// is more than the current single-instance origin should absorb from a
			// single customer. The published table calls Premium "negotiated", and
			// this is the ceiling that number is negotiated down from, not a
			// capacity promise.
			APIRequestsPerMonth:  2000000,
			APIRatePerMinute:     3000,
			SessionRatePerMinute: 1200,
		}
	default:
		return defaultFreePlan()
	}
}

// GetUserPlan returns the active plan for userID.
// Results are cached in the sharded plan cache for PlanCacheTTL.
func GetUserPlan(ctx context.Context, userID string) (Plan, error) {
	if strings.TrimSpace(userID) == "" {
		return defaultFreePlan(), nil
	}
	if db.Pool == nil {
		return Plan{}, fmt.Errorf("database unavailable")
	}

	if cached, ok := globalPlanCache.get(userID); ok {
		return cached, nil
	}

	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	// Resolve the plan from the workspace-scoped subscriptions table (the one the
	// Stripe checkout/webhook populates) via the user's workspace ownership or
	// membership. A user gets the best active plan across their workspaces. The
	// subscriptions table is keyed by workspace_id (no user_id column), so the
	// query joins through workspaces. `past_due` counts as entitled for a grace
	// window.
	//
	// Paddle marks a subscription `past_due` when a renewal fails and then retries
	// for about two weeks. Revoking paid features at that point would take a
	// customer's analytics away in the common case (an expired card, a bank fraud
	// hold) while Paddle is still collecting the money.
	//
	// The window is bounded off current_period_end so a row stuck in `past_due`
	// cannot grant a paid plan indefinitely. A null period end is treated as
	// in-grace: it means we never recorded one, which is our gap to own, not a
	// reason to cut off a paying customer. Real revocation happens on
	// subscription.canceled / paused, which sets the plan back to basic.
	var planName, status string
	err := db.Pool.QueryRow(dbCtx, `
		SELECT s.plan, s.status
		FROM subscriptions s
		JOIN workspaces w ON w.id = s.workspace_id
		WHERE w.deleted_at IS NULL
		  AND (w.owner_id = $1 OR EXISTS (
		        SELECT 1 FROM workspace_members wm
		        WHERE wm.workspace_id = s.workspace_id AND wm.user_id = $1))
		  AND (
		        -- Provider-backed subscriptions: entitlement is webhook-driven and
		        -- current_period_end is deliberately NOT enforced here. A missed
		        -- renewal webhook would otherwise revoke a customer who is paying
		        -- perfectly well. Revocation happens on subscription.canceled/paused.
		        (s.status IN ('active', 'trialing')
		         AND COALESCE(s.stripe_subscription_id, '') <> '')
		        OR (
		          -- GRANTED plans (promo codes, operator overrides) have no provider
		          -- subscription behind them, so nothing will ever arrive to end them.
		          -- Their expiry MUST be enforced here, or a "one month free" becomes
		          -- free forever -- which is exactly what a 50-seat launch promo
		          -- would silently have become.
		          s.status IN ('active', 'trialing')
		          AND COALESCE(s.stripe_subscription_id, '') = ''
		          AND (s.current_period_end IS NULL OR s.current_period_end > NOW())
		        )
		        OR (
		          s.status = 'past_due'
		          AND $2::int > 0
		          AND (
		            s.current_period_end IS NULL
		            OR s.current_period_end > NOW() - make_interval(days => $2::int)
		          )
		        )
		      )
		ORDER BY (CASE s.plan
		    WHEN 'advanced' THEN 4
		    WHEN 'intermediate' THEN 3
		    WHEN 'pro' THEN 2
		    WHEN 'basic' THEN 1
		    ELSE 0 END) DESC
		LIMIT 1
	`, userID, PastDueGraceDays()).Scan(&planName, &status)

	if err != nil {
		// No active subscription: return free plan
		plan := defaultFreePlan()
		globalPlanCache.set(userID, plan, PlanCacheTTL())
		return plan, nil
	}

	// Map plan name to plan limits
	plan := planFromName(planName)
	globalPlanCache.set(userID, plan, PlanCacheTTL())
	return plan, nil
}

// GetWorkspacePlan returns the active plan of one workspace, with the same entitlement
// rules as GetUserPlan (provider-backed, granted with expiry, past_due grace). Cached
// under a "ws:" key.
//
// Feature gates use it whenever the request names a workspace, so Pro in workspace A
// does not unlock paid features in a free workspace B, a free member of a Pro
// workspace is not blocked inside it, and the gate agrees with the billing page.
func GetWorkspacePlan(ctx context.Context, workspaceID string) (Plan, error) {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return defaultFreePlan(), nil
	}
	if db.Pool == nil {
		return Plan{}, fmt.Errorf("database unavailable")
	}
	key := "ws:" + workspaceID
	if cached, ok := globalPlanCache.get(key); ok {
		return cached, nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var planName string
	err := db.Pool.QueryRow(dbCtx, `
		SELECT s.plan
		FROM subscriptions s
		JOIN workspaces w ON w.id = s.workspace_id
		WHERE w.deleted_at IS NULL
		  AND s.workspace_id::text = $1
		  AND (
		        (s.status IN ('active', 'trialing') AND COALESCE(s.stripe_subscription_id, '') <> '')
		        OR (s.status IN ('active', 'trialing') AND COALESCE(s.stripe_subscription_id, '') = ''
		            AND (s.current_period_end IS NULL OR s.current_period_end > NOW()))
		        OR (s.status = 'past_due' AND $2::int > 0
		            AND (s.current_period_end IS NULL
		                 OR s.current_period_end > NOW() - make_interval(days => $2::int)))
		      )
		ORDER BY (CASE s.plan
		    WHEN 'advanced' THEN 4 WHEN 'intermediate' THEN 3
		    WHEN 'pro' THEN 2 WHEN 'basic' THEN 1 ELSE 0 END) DESC
		LIMIT 1
	`, workspaceID, PastDueGraceDays()).Scan(&planName)
	plan := defaultFreePlan()
	if err == nil {
		plan = planFromName(planName)
	}
	globalPlanCache.set(key, plan, PlanCacheTTL())
	return plan, nil
}

// planRank orders plan ids for "best plan" comparisons.
func planRank(name string) int {
	switch strings.ToLower(name) {
	case "advanced":
		return 4
	case "intermediate":
		return 3
	case "pro":
		return 2
	case "basic":
		return 1
	}
	return 0
}

// NextPlanUp returns the plan id one tier above name (used to phrase limit
// upsells). Premium has nothing above it and returns "advanced".
func NextPlanUp(name string) string {
	switch strings.ToLower(name) {
	case "pro":
		return "intermediate"
	case "intermediate", "advanced":
		return "advanced"
	}
	return "pro"
}

// OwnerPlan returns the best entitled plan among the live workspaces userID
// owns. It is the plan the workspace-count limit is read from: a member of
// someone else's Business workspace does not get ten workspaces of their own.
func OwnerPlan(ctx context.Context, userID string) (Plan, error) {
	best := defaultFreePlan()
	if strings.TrimSpace(userID) == "" {
		return best, nil
	}
	if db.Pool == nil {
		return Plan{}, fmt.Errorf("database unavailable")
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	rows, err := db.Pool.Query(dbCtx,
		`SELECT id::text FROM workspaces WHERE owner_id = $1 AND deleted_at IS NULL`, userID)
	if err != nil {
		cancel()
		return Plan{}, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	cancel()
	for _, id := range ids {
		p, perr := GetWorkspacePlan(ctx, id)
		if perr != nil {
			continue
		}
		if planRank(p.Name) > planRank(best.Name) {
			best = p
		}
	}
	return best, nil
}

// WriteLimitReached emits the same 403 shape as WriteUpgradeRequired (code
// "upgrade_required") for a numeric plan limit, naming the plan that raises it.
func WriteLimitReached(w http.ResponseWriter, limit, requiredPlan, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":        message,
		"code":         "upgrade_required",
		"feature":      limit,
		"limit":        limit,
		"requiredPlan": requiredPlan,
	})
}

// requestWorkspaceID finds the workspace a request is about: the API key's own
// workspace first (authoritative), then the query string.
func requestWorkspaceID(r *http.Request) string {
	if ws, _ := r.Context().Value(auth.WorkspaceIDKey).(string); strings.TrimSpace(ws) != "" {
		return ws
	}
	q := r.URL.Query()
	for _, k := range []string{"workspace", "workspaceId", "workspace_id"} {
		if v := strings.TrimSpace(q.Get(k)); v != "" {
			return v
		}
	}
	return ""
}

// planForRequest resolves the plan a feature gate should use: the named workspace's
// plan when the request names one, otherwise the user's best plan (requests whose
// workspace is only in the body; their handlers still check membership).
func planForRequest(r *http.Request, userID string) (Plan, error) {
	if ws := requestWorkspaceID(r); ws != "" {
		// A session may only borrow the plan of a workspace it belongs to.
		// Otherwise naming someone else's Pro workspace in ?workspace= passed the
		// gate; the handler's own membership check was the only thing left.
		if wsauth.TrustedWorkspace(r) == "" {
			if _, member, err := wsauth.Role(r.Context(), ws, userID); err != nil {
				return Plan{}, err
			} else if !member {
				return defaultFreePlan(), nil
			}
		}
		return GetWorkspacePlan(r.Context(), ws)
	}
	return GetUserPlan(r.Context(), userID)
}

// InvalidateWorkspacePlanCache drops a workspace's cached plan (see GetWorkspacePlan).
func InvalidateWorkspacePlanCache(workspaceID string) {
	if strings.TrimSpace(workspaceID) == "" {
		return
	}
	globalPlanCache.delete("ws:" + strings.TrimSpace(workspaceID))
}

// InvalidatePlanCache removes a user's cached plan immediately.
// Call this after a subscription change to force a fresh DB lookup.
func InvalidatePlanCache(userID string) {
	if strings.TrimSpace(userID) == "" {
		return
	}
	globalPlanCache.delete(userID)
}

func HasFeature(plan Plan, featureName string) bool {
	switch featureName {
	case FeatureCustomAlias:
		return plan.CustomAliasEnabled
	case FeatureQRCode:
		return plan.QRCodeEnabled
	case FeatureAdvancedAnalytics:
		return strings.EqualFold(plan.AnalyticsLevel, "advanced")
	case FeatureAPIAccess:
		return plan.APIAccess
	case FeatureBulkShortening:
		return plan.BulkShortening
	case FeaturePrioritySupport:
		return plan.PrioritySupport
	case FeatureCustomDomain:
		return plan.CustomDomainEnabled
	case FeatureABTesting:
		return plan.ABTestingEnabled
	case FeatureGeoRouting:
		return plan.GeoRoutingEnabled
	case FeatureCSVImport:
		return plan.CSVImportEnabled
	case FeatureWhiteLabel:
		return plan.WhiteLabelEnabled
	case FeatureTeamMembers:
		return plan.TeamMembersEnabled
	case FeatureWorkflows:
		return plan.WorkflowsEnabled
	case FeaturePasswordProtection, FeatureLinkExpiration, FeatureDeviceTargeting,
		FeatureLinkCloaking, FeatureLinkPreview, FeatureAuditLogs:
		// Advanced link controls unlock on any paid plan (Pro and above), which
		// is exactly where the analytics level becomes "advanced".
		return strings.EqualFold(plan.AnalyticsLevel, "advanced")
	default:
		return false
	}
}

// RequireFeature is an HTTP middleware that gates a handler behind a plan feature.
// It fetches the plan once per request and caches it for the request lifetime.
func RequireFeature(featureName string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID, _ := r.Context().Value(auth.UserIDKey).(string)
		if userID == "" {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}

		plan, err := planForRequest(r, userID)
		if err != nil {
			http.Error(w, "failed to resolve subscription plan", http.StatusInternalServerError)
			return
		}
		if !HasFeature(plan, featureName) {
			WriteUpgradeRequired(w, featureName, fmt.Sprintf("This feature requires the %s plan.", PlanDisplayName(minPlanFor(featureName))))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireAnalyticsFeature enforces analytics capability by level.
// Supported levels: "basic", "advanced".
func RequireAnalyticsFeature(level string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID, _ := r.Context().Value(auth.UserIDKey).(string)
		if userID == "" {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		plan, err := planForRequest(r, userID)
		if err != nil {
			http.Error(w, "failed to resolve subscription plan", http.StatusInternalServerError)
			return
		}
		switch strings.ToLower(strings.TrimSpace(level)) {
		case "basic", "":
			// All authenticated users have basic analytics.
			next.ServeHTTP(w, r)
			return
		case "advanced":
			if !HasFeature(plan, FeatureAdvancedAnalytics) {
				WriteUpgradeRequired(w, FeatureAdvancedAnalytics, "Advanced analytics require the Pro plan.")
				return
			}
			next.ServeHTTP(w, r)
			return
		default:
			http.Error(w, "invalid analytics feature level", http.StatusInternalServerError)
			return
		}
	})
}

// PlanForName exposes the plan table for callers that need a tier's limits
// without a user to look up: the pricing surface and the tests that assert the
// tiers stay monotonic. An unknown name yields the free plan, matching
// enforcement.
func PlanForName(name string) Plan { return planFromName(name) }

// APILimits is the developer-API allowance, exported so callers can pass the
// numbers around without importing the whole Plan.
type APILimits struct {
	RequestsPerMonth int
	RatePerMinute    int
}

// FreePlanAPILimits is the downgrade grace allowance, and doubles as the
// degraded allowance when a plan lookup fails. Reading it from the plan table
// rather than hard-coding it at the call site means there is one number to
// change.
func FreePlanAPILimits() APILimits {
	p := defaultFreePlan()
	return APILimits{RequestsPerMonth: p.APIRequestsPerMonth, RatePerMinute: p.APIRatePerMinute}
}

// FreePlanHistoryDays is the free plan's analytics history. The analytics
// clamp falls back to it (fail closed) when a plan lookup errors.
func FreePlanHistoryDays() int { return defaultFreePlan().AnalyticsRetentionDays }

func PlanCacheTTL() time.Duration {
	return 5 * time.Minute
}

// DefaultPastDueGraceDays is how long a subscription keeps its entitlements after
// a payment fails.
//
// Paddle does not give up on the first decline. A failed renewal moves the
// subscription to `past_due` and Paddle retries over a dunning window of roughly
// two weeks before cancelling. Most of those recoveries succeed: an expired card,
// a bank's fraud hold, a temporary limit, and the customer never needed to know.
//
// Fourteen days covers that window. It is a deliberate choice to briefly
// over-serve rather than under-serve: the cost of granting a few extra days to
// someone who ultimately fails to pay is a rounding error, while locking a paying
// customer out of their analytics because their bank hiccupped is the kind of thing
// that ends the relationship.
const DefaultPastDueGraceDays = 14

// PastDueGraceDays reads BILLING_PAST_DUE_GRACE_DAYS, falling back to the default.
//
// A zero or negative value means no grace: entitlements end the moment a payment
// fails. That is a legitimate configuration, just an aggressive one, so it has to
// be asked for explicitly.
func PastDueGraceDays() int {
	raw := strings.TrimSpace(os.Getenv("BILLING_PAST_DUE_GRACE_DAYS"))
	if raw == "" {
		return DefaultPastDueGraceDays
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return DefaultPastDueGraceDays
	}
	if n < 0 {
		return 0
	}
	return n
}

// EntitledSubscriptionSQL is the SQL condition, over the subscriptions row
// aliased alias, that holds while that row grants its plan. It spells out the
// same three rules as GetUserPlan and GetWorkspacePlan:
//
//   - provider-backed (a Paddle subscription id): active or trialing. Paddle's
//     webhook ends it, and the subscription-expiry worker catches a webhook that
//     never arrived;
//   - granted (promo code, operator override; no provider id): active or
//     trialing until current_period_end;
//   - past_due: inside the dunning grace window.
//
// Screens that report a plan (admin overview, workspaces, revenue, growth) use
// this instead of workspaces.plan or a bare status check. Those said "Pro" and
// "active" for a plan that had ended, because nothing rewrites them when a grant
// runs out. A LEFT JOIN without a row is not entitled.
//
// alias must be a fixed table alias from the caller's own SQL, never input.
func EntitledSubscriptionSQL(alias string) string {
	grace := PastDueGraceDays()
	return fmt.Sprintf(`COALESCE((
		(%[1]s.status IN ('active','trialing') AND COALESCE(%[1]s.stripe_subscription_id,'') <> '')
		OR (%[1]s.status IN ('active','trialing') AND COALESCE(%[1]s.stripe_subscription_id,'') = ''
		    AND (%[1]s.current_period_end IS NULL OR %[1]s.current_period_end > NOW()))
		OR (%[1]s.status = 'past_due' AND %[2]d > 0
		    AND (%[1]s.current_period_end IS NULL
		         OR %[1]s.current_period_end > NOW() - make_interval(days => %[2]d)))
	), false)`, alias, grace)
}

// EffectivePlanSQL is the plan id the subscriptions row aliased alias grants
// right now: its plan while EntitledSubscriptionSQL holds, otherwise 'free'.
// The legacy 'basic' id is reported as 'free', as everywhere else.
func EffectivePlanSQL(alias string) string {
	return fmt.Sprintf(`(CASE WHEN %s THEN COALESCE(NULLIF(%s.plan,'basic'),'free') ELSE 'free' END)`,
		EntitledSubscriptionSQL(alias), alias)
}
