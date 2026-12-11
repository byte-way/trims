// Single source of truth for pricing/plan presentation.
//
// Feature availability here mirrors the backend gating in
// internal/saas/service.go (planFromName / HasFeature) and the plan limits in
// internal/billing/handlers.go (planLimitsMap). Keep them in sync.
//
// Plan ids match the marketing tiers. The backend/Paddle plan names are:
//   free -> "basic" | "free",  pro -> "pro",
//   business -> "intermediate", premium -> "advanced".

export type PlanId = "free" | "pro" | "business" | "premium";

export interface PricingTier {
  id: PlanId;
  name: string;
  tagline: string;
  price: { monthly: number; annual: number };
  highlight: string;
  cta: string;
  featured?: boolean;
  /** Teased but not yet purchasable (shown as "Upcoming"). */
  upcoming?: boolean;
  /** Name of the tier this one builds on ("Everything in X, plus"). */
  inherits?: string;
  /** Compact headline features shown on the card. */
  features: string[];
}

export const PRICING_TIERS: PricingTier[] = [
  {
    id: "free",
    name: "Free",
    tagline: "For creators & side projects",
    price: { monthly: 0, annual: 0 },
    highlight: "Unlimited links, forever free",
    cta: "Start free",
    features: [
      "Unlimited short links & tracked clicks",
      "1 custom domain with free SSL",
      "Custom aliases & branded QR codes",
      "UTM builder, tags & folders",
      "Realtime analytics · 30-day history",
      "Community support",
    ],
  },
  {
    id: "pro",
    name: "Pro",
    tagline: "Everything, at fair limits",
    // $19 list. Free already gives away the link product, so Pro is priced for
    // the analytics product it sells. For reference, the closest
    // comparable charges $30 for less and $90 for this feature set.
    price: { monthly: 19, annual: 15 },
    highlight: "Every feature unlocked · early access",
    // No trial at launch: a 30-day money-back guarantee removes the same purchase
    // risk without the funnel step, and there is no traffic yet to measure a
    // trial against. Revisit once signups are steady.
    cta: "Upgrade to Pro",
    featured: true,
    inherits: "Free",
    features: [
      "Every feature unlocked during early access",
      "Advanced analytics, ML insights & forecasts",
      // Revenue and conversion reporting is not live yet (see /conversions).
      // Add revenue here when conversion tracking ships.
      "Advanced funnels & cohort analytics",
      "A/B testing, geo & device targeting",
      "Team roles (RBAC), workflows & white-label",
      "REST API, webhooks & bulk creation",
      "Agency-scale integrations: Upcoming",
      "5 domains · 3 workspaces · 5 members",
      "2-year history · priority support",
    ],
  },
  {
    id: "business",
    name: "Business",
    tagline: "For teams & agencies",
    price: { monthly: 39, annual: 29 },
    highlight: "Higher limits for teams & agencies",
    cta: "Upgrade to Business",
    inherits: "Pro",
    features: [
      "Everything in Pro, at greater scale",
      "25 domains · 10 workspaces · 20 members",
      "3-year analytics history",
      "Client management for agencies",
      "Priority support",
    ],
  },
  {
    id: "premium",
    name: "Premium",
    tagline: "For scale & white-label",
    price: { monthly: 99, annual: 79 },
    highlight: "Unlimited scale + enterprise controls",
    cta: "Upgrade to Premium",
    inherits: "Business",
    features: [
      "Everything in Business, unlimited",
      "Unlimited domains, workspaces & members",
      "Unlimited analytics history",
      "Audit logs & retention controls",
      "Dedicated success manager",
    ],
  },
];
/** Order of columns in the comparison table: Free, Pro, Business, Premium. */
export type FeatureValue = boolean | string;

export interface FeatureGroup {
  category: string;
  rows: { label: string; values: [FeatureValue, FeatureValue, FeatureValue, FeatureValue] }[];
}

const YES: [boolean, boolean, boolean, boolean] = [true, true, true, true];

export const FEATURE_GROUPS: FeatureGroup[] = [
  {
    category: "Links & QR codes",
    rows: [
      { label: "Short links", values: ["Unlimited", "Unlimited", "Unlimited", "Unlimited"] },
      { label: "Tracked clicks", values: ["Unlimited", "Unlimited", "Unlimited", "Unlimited"] },
      // Published because an unpublished ceiling is one customers only discover by
      // hitting it. These are anti-abuse burst limits on creation, not quotas on
      // total links, and redirects are never metered.
      { label: "New links per hour (anti-abuse)", values: ["100", "1,000", "2,500", "5,000"] },
      { label: "New links per day (anti-abuse)", values: ["500", "10,000", "25,000", "50,000"] },
      { label: "Custom back-half aliases", values: YES },
      { label: "Custom & branded QR codes", values: YES },
      { label: "UTM builder + templates", values: YES },
      { label: "Tags & folders", values: YES },
      { label: "Link expiration & click limits", values: [false, true, true, true] },
      { label: "Password protection", values: [false, true, true, true] },
      { label: "Deep links & device targeting", values: [false, true, true, true] },
      { label: "Link cloaking (masking)", values: [false, true, true, true] },
      { label: "Custom link previews (OG)", values: [false, true, true, true] },
      { label: "Bulk link creation", values: [false, true, true, true] },
      { label: "CSV import", values: [false, true, true, true] },
      { label: "A/B testing & link rotation", values: [false, true, true, true] },
      { label: "Geo targeting rules", values: [false, true, true, true] },
    ],
  },
  {
    category: "Analytics & intelligence",
    rows: [
      { label: "Realtime click analytics", values: YES },
      // Free is 30 days, matching AnalyticsRetentionDays in internal/saas/service.go.
      // It read "1 year" while the backend also served the full breakdown depth, so
      // the free tier had no ceiling and nothing to upgrade for.
      { label: "Analytics history", values: ["30 days", "2 years", "3 years", "Unlimited"] },
      { label: "Full breakdown depth (all countries, cities, referrers)", values: [false, true, true, true] },
      { label: "Advanced analytics - funnels & cohorts", values: [false, true, true, true] },
      { label: "ML insights - forecasts & spike alerts", values: [false, true, true, true] },
      { label: "Customer insights", values: [false, true, true, true] },
      { label: "Custom dashboards", values: [false, true, true, true] },
      { label: "Scheduled & exportable reports", values: [false, true, true, true] },
      // Free gets it too: the analytics summary returns human/bot/VPN counts on every
      // plan (outside the deepAnalytics gate in internal/app), and the dashboard shows them.
      { label: "Bot & VPN traffic detection", values: [true, true, true, true] },
    ],
  },
  {
    category: "Domains, teams & agencies",
    rows: [
      { label: "Custom domains", values: ["1", "5", "25", "Unlimited"] },
      { label: "Workspaces", values: ["1", "3", "10", "Unlimited"] },
      // 1, not 2: inviting a teammate is gated behind FeatureTeamMembers (Pro+),
      // so a free workspace is its owner and nobody else.
      { label: "Team members", values: ["1", "5", "20", "Unlimited"] },
      { label: "Roles & permissions (RBAC)", values: [false, true, true, true] },
      { label: "Client management", values: [false, "3", "25", "Unlimited"] },
      { label: "White-label branding", values: [false, true, true, true] },
      { label: "Free SSL on all domains", values: YES },
    ],
  },
  {
    category: "Developer & integrations",
    rows: [
      { label: "REST API access", values: [false, true, true, true] },
      { label: "Scoped API tokens", values: [false, true, true, true] },
      { label: "Outbound webhooks", values: [false, true, true, true] },
      { label: "Workflows & automation", values: [false, true, true, true] },
      { label: "Server-to-server postbacks", values: [false, true, true, true] },
      { label: "Embeddable analytics widgets", values: [false, true, true, true] },
      // Not shipped yet, so it is not marked as included on any tier.
      { label: "Integrations marketplace", values: ["Upcoming", "Upcoming", "Upcoming", "Upcoming"] },
    ],
  },
  {
    category: "Security & support",
    rows: [
      // SSO / SAML was listed as included on all three paid tiers. There is no SAML
      // implementation anywhere in the codebase, so it is not sold. Google sign-in is
      // real and available to everyone, which is a different thing.
      { label: "Two-factor authentication (TOTP)", values: YES },
      { label: "Audit logs", values: [false, true, true, true] },
      { label: "Support", values: ["Community", "Priority", "Priority", "Dedicated manager"] },
    ],
  },
];
