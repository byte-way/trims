/**
 * TRIMS integration catalogue.
 *
 * Mirrors the integrations Dub ships with, adapted to the TRIMS data model
 * and routing. Used as a static fallback when the backend's `integrations`
 * table is empty, and as the source of truth for the per-integration detail
 * pages at /integrations/[slug].
 *
 * Status: only Google sign-in is live. Every other entry is `comingSoon: true`
 * and must not render an Install/Connect CTA. Today, external systems connect
 * through outbound webhooks (/webhooks) and the REST API (/api-tokens).
 *
 * Categories follow Dub's groupings:
 *   Payments, Automations, Analytics, Conversion, CMS, Productivity,
 *   Authentication, Social Media, Mobile Attribution, Migration.
 */

export type IntegrationCategory =
  | "Payments"
  | "Automations"
  | "Analytics"
  | "Conversion"
  | "CMS"
  | "Productivity"
  | "Authentication"
  | "Social Media"
  | "Mobile Attribution"
  | "Migration";

export interface IntegrationDef {
  /** Stable internal id (matches the backend's integration row id when seeded). */
  id: string;
  /** URL slug used at /integrations/[slug]. */
  slug: string;
  /** Display name. */
  name: string;
  /** One-sentence description used on cards. */
  description: string;
  /** Long-form description rendered on the detail page. */
  longDescription?: string;
  /** Vendor / company name shown under the card. */
  developer: string;
  /** Public website. */
  website: string;
  /** Category label. */
  category: IntegrationCategory;
  /** Whether TRIMS officially built this integration. */
  trimsCrafted?: boolean;
  /** Whether the integration is verified by TRIMS. */
  verified?: boolean;
  /** Whether the integration is queued for release. */
  comingSoon?: boolean;
  /** Featured on the homepage carousel. */
  featured?: boolean;
  /** Optional screenshots for the carousel on the detail page. */
  screenshots?: string[];
  /** Where to start the install OAuth/redirect. */
  installUrl?: string;
  /** External setup guide. */
  guideUrl?: string;
  /** Capability tags rendered on the detail page. */
  capabilities?: string[];
}

export const CATEGORY_ORDER: IntegrationCategory[] = [
  "Payments",
  "Automations",
  "Analytics",
  "Conversion",
  "CMS",
  "Productivity",
  "Authentication",
  "Social Media",
  "Mobile Attribution",
  "Migration",
];
/**
 * Logo source resolver.
 *
 * Uses each brand's official colour from Simple Icons so the marketplace
 * feels vibrant and recognisable. Falls back to a generic icon at the call
 * site when no mapping exists.
 */
const BRAND_LOGOS: Record<string, { icon: string; color: string }> = {
  stripe:           { icon: "stripe",          color: "635BFF" },
  zapier:           { icon: "zapier",          color: "FF4A00" },
  make:             { icon: "make",            color: "6D00CC" },
  slack:            { icon: "slack",           color: "4A154B" },
  shopify:          { icon: "shopify",         color: "7AB55C" },
  segment:          { icon: "segment",         color: "52BD94" },
  hubspot:          { icon: "hubspot",         color: "FF7A59" },
  "google-analytics": { icon: "googleanalytics", color: "E37400" },
  appsflyer:        { icon: "appsflyer",       color: "00C7F7" },
  bitly:            { icon: "bitly",           color: "EE6123" },
  webflow:          { icon: "webflow",         color: "4353FF" },
  framer:           { icon: "framer",          color: "0055FF" },
  raycast:          { icon: "raycast",         color: "FF6363" },
  notion:           { icon: "notion",          color: "FFFFFF" },
  cal:              { icon: "caldotcom",       color: "292929" },
  wordpress:        { icon: "wordpress",       color: "21759B" },
  discord:          { icon: "discord",         color: "5865F2" },
  telegram:         { icon: "telegram",        color: "26A5E4" },
  posthog:          { icon: "posthog",         color: "F9BD2B" },
  mixpanel:         { icon: "mixpanel",        color: "7856FF" },
  amplitude:        { icon: "amplitude",       color: "1324E3" },
  rewardful:        { icon: "rewardful",       color: "FF4F64" },
  intercom:         { icon: "intercom",        color: "6AFDEF" },
  vercel:           { icon: "vercel",          color: "FFFFFF" },
  github:           { icon: "github",          color: "FFFFFF" },
  google:           { icon: "google",          color: "4285F4" },
  "google-sso":     { icon: "google",          color: "4285F4" },
  twitter:          { icon: "x",              color: "FFFFFF" },
  microsoft:        { icon: "microsoft",       color: "5E5E5E" },
  okta:             { icon: "okta",            color: "007DC1" },
};

/**
 * Returns the brand-coloured SVG URL for a given integration slug.
 * Uses the official brand hex from Simple Icons.
 */
export function logoFor(slug: string): string | null {
  const brand = BRAND_LOGOS[slug];
  if (!brand) return null;
  return `https://cdn.simpleicons.org/${brand.icon}/${brand.color}`;
}

/**
 * Returns the brand accent colour for a given integration slug.
 * Useful for tinting card backgrounds or borders.
 */
export function brandColorFor(slug: string): string | null {
  const brand = BRAND_LOGOS[slug];
  if (!brand) return null;
  return `#${brand.color}`;
}

// Catalogue

export const INTEGRATIONS: IntegrationDef[] = [
  // Payments
  {
    id: "stripe",
    slug: "stripe",
    name: "Stripe",
    description:
      "Attribute revenue to link clicks and automatically track sales as conversions.",
    longDescription:
      "Connect your Stripe account to capture payment events and tie them back to the link click that drove the sale. Automatically populates the Customers and Conversion Tracking views with real revenue data, no extra code required.",
    developer: "Stripe",
    website: "https://stripe.com",
    category: "Payments",
    trimsCrafted: true,
    verified: true,
    comingSoon: true,
    featured: true,
    capabilities: [
      "Sale event tracking",
      "Refund handling",
      "Subscription lifecycle",
      "Customer LTV attribution",
    ],
  },

  // Automations
  {
    id: "zapier",
    slug: "zapier",
    name: "Zapier",
    description:
      "Automate workflows with 5,000+ apps. Trigger Zaps when links are created or clicked.",
    longDescription:
      "Connect TRIMS to Zapier to fire Zaps on link creation, click, lead, and sale events. Push data to Sheets, Notion, Airtable, or any of 5,000+ supported apps without writing code.",
    developer: "Zapier",
    website: "https://zapier.com",
    category: "Automations",
    verified: true,
    comingSoon: true,
    featured: true,
    capabilities: [
      "Trigger on link.created",
      "Trigger on click events",
      "Trigger on conversions",
      "Authenticated via API key",
    ],
  },
  {
    id: "make",
    slug: "make",
    name: "Make",
    description:
      "Build visual workflows that react to link events without writing code.",
    longDescription:
      "Make (formerly Integromat) gives you a low-code canvas to build advanced multi-step workflows triggered by TRIMS link events.",
    developer: "Make",
    website: "https://make.com",
    category: "Automations",
    verified: true,
    comingSoon: true,
    featured: true,
    capabilities: [
      "Visual scenario builder",
      "Event-driven triggers",
      "Conditional branching",
    ],
  },
  {
    id: "raycast",
    slug: "raycast",
    name: "Raycast",
    description: "Shorten links from anywhere with a single keystroke.",
    longDescription:
      "Use the Raycast extension to shorten any URL in your clipboard, search your TRIMS links, and copy short URLs straight into the app you're using.",
    developer: "Raycast",
    website: "https://raycast.com",
    category: "Automations",
    verified: true,
    comingSoon: true,
    capabilities: ["Quick shorten", "Search links", "Workspace switching"],
  },

  // Analytics
  {
    id: "google-analytics",
    slug: "google-analytics",
    name: "Google Analytics",
    description:
      "Forward link click events to GA4 for cross-channel funnel reporting.",
    longDescription:
      "Stream click and conversion events into Google Analytics 4 with the Measurement Protocol. Build full-funnel dashboards from awareness to conversion.",
    developer: "Google",
    website: "https://analytics.google.com",
    category: "Analytics",
    verified: true,
    comingSoon: true,
    capabilities: ["GA4 Measurement Protocol", "Custom events", "User identification"],
  },
  {
    id: "segment",
    slug: "segment",
    name: "Segment",
    description: "Pipe link click and conversion events to your data warehouse.",
    longDescription:
      "Send TRIMS events to Segment so they flow into every tool in your CDP: Snowflake, BigQuery, Mixpanel, Amplitude, and 300+ destinations.",
    developer: "Twilio",
    website: "https://segment.com",
    category: "Analytics",
    verified: true,
    comingSoon: true,
    featured: true,
    capabilities: ["Track API forwarding", "Identify calls", "Source token auth"],
  },
  {
    id: "posthog",
    slug: "posthog",
    name: "PostHog",
    description: "Stream click events into your PostHog product analytics.",
    developer: "PostHog",
    website: "https://posthog.com",
    category: "Analytics",
    verified: true,
    comingSoon: true,
    capabilities: ["Event capture", "Session replay correlation"],
  },
  {
    id: "mixpanel",
    slug: "mixpanel",
    name: "Mixpanel",
    description: "Send link click events as Mixpanel events for funnel analysis.",
    developer: "Mixpanel",
    website: "https://mixpanel.com",
    category: "Analytics",
    verified: true,
    comingSoon: true,
  },
  {
    id: "amplitude",
    slug: "amplitude",
    name: "Amplitude",
    description: "Track click and conversion events in Amplitude for product analytics.",
    developer: "Amplitude",
    website: "https://amplitude.com",
    category: "Analytics",
    verified: true,
    comingSoon: true,
  },

  // Conversion
  {
    id: "shopify",
    slug: "shopify",
    name: "Shopify",
    description:
      "Track revenue from your store back to the link clicks that drove the sale.",
    longDescription:
      "Install the TRIMS Shopify app to record orders as sale events automatically. Every order is attributed back to its source link with no manual tagging.",
    developer: "Shopify",
    website: "https://shopify.com",
    category: "Conversion",
    trimsCrafted: true,
    verified: true,
    comingSoon: true,
    featured: true,
    capabilities: [
      "Order webhook listener",
      "Refund attribution",
      "Customer enrichment",
    ],
  },
  {
    id: "hubspot",
    slug: "hubspot",
    name: "HubSpot",
    description: "Sync link analytics to your CRM and personalise outreach by source.",
    longDescription:
      "Push link clicks as HubSpot timeline events and tag contacts with the originating campaign. Segment lists by referrer for targeted plays.",
    developer: "HubSpot",
    website: "https://hubspot.com",
    category: "Conversion",
    verified: true,
    comingSoon: true,
    capabilities: ["Timeline events", "Contact enrichment", "List segmentation"],
  },
  {
    id: "rewardful",
    slug: "rewardful",
    name: "Rewardful",
    description: "Run an affiliate program on top of your TRIMS partner links.",
    developer: "Rewardful",
    website: "https://rewardful.com",
    category: "Conversion",
    verified: true,
    comingSoon: true,
  },

  // CMS
  {
    id: "webflow",
    slug: "webflow",
    name: "Webflow",
    description: "Auto-shorten outbound links on your Webflow site.",
    developer: "Webflow",
    website: "https://webflow.com",
    category: "CMS",
    verified: true,
    comingSoon: true,
  },
  {
    id: "framer",
    slug: "framer",
    name: "Framer",
    description: "Embed live link analytics inside your Framer dashboards.",
    developer: "Framer",
    website: "https://framer.com",
    category: "CMS",
    verified: true,
    comingSoon: true,
  },
  {
    id: "wordpress",
    slug: "wordpress",
    name: "WordPress",
    description: "WordPress plugin to shorten links and track post-share clicks.",
    developer: "WordPress",
    website: "https://wordpress.org",
    category: "CMS",
    verified: true,
    comingSoon: true,
  },

  // Productivity
  {
    id: "slack",
    slug: "slack",
    name: "Slack",
    description: "Get notifications and create short links with a slash command.",
    longDescription:
      "Install the TRIMS Slack app to receive alerts when high-traffic links spike, post the daily clicks digest to a channel, and shorten URLs from any channel using `/trims`.",
    developer: "Slack",
    website: "https://slack.com",
    category: "Productivity",
    trimsCrafted: true,
    verified: true,
    comingSoon: true,
    capabilities: [
      "Slash command shortening",
      "Channel notifications",
      "Daily digest",
    ],
  },
  {
    id: "discord",
    slug: "discord",
    name: "Discord",
    description: "Post link events to a Discord channel via webhook.",
    developer: "Discord",
    website: "https://discord.com",
    category: "Productivity",
    verified: true,
    comingSoon: true,
    capabilities: ["Webhook notifications", "Per-channel routing"],
  },
  {
    id: "notion",
    slug: "notion",
    name: "Notion",
    description: "Embed live click stats inside any Notion page.",
    developer: "Notion",
    website: "https://notion.so",
    category: "Productivity",
    verified: true,
    comingSoon: true,
  },
  {
    id: "telegram",
    slug: "telegram",
    name: "Telegram",
    description: "Shorten links and get alerts from a Telegram bot.",
    developer: "Telegram",
    website: "https://telegram.org",
    category: "Productivity",
    verified: true,
    comingSoon: true,
  },
  {
    id: "cal",
    slug: "cal",
    name: "Cal.com",
    description: "Auto-shorten Cal.com booking links and track conversions.",
    developer: "Cal.com",
    website: "https://cal.com",
    category: "Productivity",
    verified: true,
    comingSoon: true,
  },

  // Authentication
  {
    // The only entry that is live today: "Continue with Google" on the sign-in
    // page. Everything else in this catalogue is comingSoon.
    id: "google-sso",
    slug: "google-sso",
    name: "Google sign-in",
    description: "Sign in to TRIMS with your Google account.",
    developer: "Google",
    website: "https://workspace.google.com",
    category: "Authentication",
    trimsCrafted: true,
    verified: true,
    capabilities: ["OAuth 2.0"],
  },
  {
    id: "github",
    slug: "github",
    name: "GitHub SSO",
    description: "Sign in with your GitHub account.",
    developer: "GitHub",
    website: "https://github.com",
    category: "Authentication",
    verified: true,
    comingSoon: true,
  },
  {
    id: "okta",
    slug: "okta",
    name: "Okta SAML",
    description: "Enterprise SSO with SAML and SCIM provisioning.",
    developer: "Okta",
    website: "https://okta.com",
    category: "Authentication",
    verified: true,
    comingSoon: true,
  },
  {
    id: "microsoft",
    slug: "microsoft",
    name: "Microsoft Entra",
    description: "Enterprise SSO via Microsoft Entra (formerly Azure AD).",
    developer: "Microsoft",
    website: "https://entra.microsoft.com",
    category: "Authentication",
    verified: true,
    comingSoon: true,
  },

  // Social Media
  {
    id: "twitter",
    slug: "twitter",
    name: "X (Twitter)",
    description: "Auto-shorten X post links and pull in click stats.",
    developer: "X",
    website: "https://x.com",
    category: "Social Media",
    verified: true,
    comingSoon: true,
  },

  // Mobile Attribution
  {
    id: "appsflyer",
    slug: "appsflyer",
    name: "AppsFlyer",
    description: "Mobile attribution and deep linking for iOS and Android.",
    longDescription:
      "Pair TRIMS short links with AppsFlyer OneLink for deferred deep linking, install attribution, and post-install conversion tracking.",
    developer: "AppsFlyer",
    website: "https://appsflyer.com",
    category: "Mobile Attribution",
    verified: true,
    comingSoon: true,
    capabilities: ["OneLink integration", "Install attribution", "Deferred deep links"],
  },
  {
    id: "singular",
    slug: "singular",
    name: "Singular",
    description: "Cross-platform mobile attribution analytics.",
    developer: "Singular",
    website: "https://singular.net",
    category: "Mobile Attribution",
    verified: true,
    comingSoon: true,
    capabilities: ["Postback receiver", "Cross-platform attribution"],
  },

  // Migration
  {
    id: "bitly",
    slug: "bitly",
    name: "Bitly Importer",
    description: "Import all your Bitly links and historical clicks into TRIMS.",
    longDescription:
      "Bring your Bitly archive into TRIMS in minutes. We migrate links, custom domains, and click history while preserving every short slug so existing URLs keep working.",
    developer: "TRIMS",
    website: "https://bitly.com",
    category: "Migration",
    trimsCrafted: true,
    verified: true,
    comingSoon: true,
  },
];
