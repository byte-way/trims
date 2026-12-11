import Link from "next/link";
import { MarketingShell, serif, Kicker } from "@/components/marketing/marketing-chrome";
import { StartFreeCTA } from "@/components/marketing/start-free-cta";
import {
  IconArrowRight, IconLink, IconChartHistogram, IconBrain, IconCoin, IconQrcode,
  IconUsersGroup, IconCode, IconShieldLock, IconCheck,
} from "@tabler/icons-react";

const PILLARS = [
  [IconLink, "Links & routing", "Branded links with rules for every scenario."],
  [IconChartHistogram, "Analytics", "Realtime clicks, breakdowns, and history."],
  [IconBrain, "ML insights", "Forecasts, anomalies, and segments: automatic."],
  [IconCoin, "Revenue", "Attribute leads and sales to the exact link."],
  [IconQrcode, "QR codes", "Dynamic, styled, and fully tracked."],
  [IconUsersGroup, "Teams", "Workspaces, roles, and white-label."],
] as const;

// `pro` marks a group that needs a paid plan as a whole. In mixed groups the
// paid bullets are listed in PRO_ONLY below. Without either, this page read as if
// everything here came with Free, which the pricing table contradicts.
type Group = { id: string; icon: any; kicker: string; title: string; desc: string; bullets: string[]; pro?: boolean };

// Taken from the Free column of FEATURE_GROUPS in src/lib/pricing-data.ts and
// checked against the backend gates. One deliberate difference: bot & VPN
// detection is not listed. The pricing table marks it Pro, but the analytics
// summary returns human, bot and VPN counts on every plan and the dashboard's
// traffic-quality strip shows them to Free workspaces too.
const PRO_ONLY = new Set([
  "Link cloaking & social (OG) previews", "Expiration dates & password protection", "Geo & device / OS targeting",
  "A/B testing & round-robin rotation", "Bulk creation via API", "CSV import with shared options",
  "Funnels, cohorts & retention", "Workspace audit logs",
  // Pro in the backend too: UTM and campaign breakdowns come from the summary's
  // `secondary` block (advanced_analytics only), and /api/analytics-export and
  // /api/dashboards sit behind saas.RequireFeature(FeatureAdvancedAnalytics).
  "UTM & campaign attribution", "CSV & JSON export", "Shareable public dashboards",
]);

const GROUPS: Group[] = [
  { id: "links", icon: IconLink, kicker: "Links & routing", title: "Links that carry context everywhere.", desc: "Brand every link and control exactly where it goes, by geography, device, or test.",
    bullets: ["Custom domains with automatic SSL", "Memorable aliases & UTM builder", "Link cloaking & social (OG) previews", "Expiration dates & password protection", "Geo & device / OS targeting", "A/B testing & round-robin rotation", "Bulk creation via API", "CSV import with shared options"] },
  // "PostHog-grade depth with Plausible-clear reporting" was one of five places
  // that defined the product with three competitors' adjectives. Borrowed
  // credibility reads as having nothing of your own to say.
  { id: "analytics", icon: IconChartHistogram, kicker: "Analytics", title: "Every click, decoded in realtime.", desc: "Per-click country, city, device, browser and referrer, with funnels and cohorts on top.",
    // "Up to unlimited history retention" named the Premium figure, and Premium
    // cannot be bought yet. These are the two windows on sale today.
    bullets: ["Realtime click stream", "Geo, device, browser & referrer breakdowns", "UTM & campaign attribution", "Funnels, cohorts & retention", "Bot & VPN traffic detection", "30 days of history on Free, 2 years on Pro", "CSV & JSON export", "Shareable public dashboards"] },
  { id: "ml", icon: IconBrain, kicker: "Intelligence", title: "Analytics that think ahead.", desc: "On-platform machine learning surfaces what a data team would, without one.", pro: true,
    bullets: ["Significant-trend detection (with p-value)", "7-day click forecasts with confidence bands", "Spike & anomaly alerts", "Visitor segments via k-means", "Peak-window detection", "Dark-social classification"] },
  // "then feed your ad platforms" dropped from the description for the same reason
  // as the server-side pixel bullet below: nothing is sent to any ad platform.
  { id: "revenue", icon: IconCoin, kicker: "Revenue", title: "Turn clicks into revenue.", desc: "Close the loop between a link and a dollar.", pro: true,
    // Server-side pixel delivery is not listed: the backend makes no outbound
    // call to Meta, Google, TikTok or LinkedIn for pixels. The pixel capability
    // listed is the one that exists.
    bullets: ["Lead & sale conversion reporting: Upcoming", "Customer profiles & lifetime revenue: Upcoming", "Agency-scale integrations: Upcoming", "Ad platform pixels & connections: Upcoming"] },
  { id: "qr", icon: IconQrcode, kicker: "QR codes", title: "QR codes worth scanning.", desc: "Dynamic codes you can restyle and repoint after they're printed.",
    bullets: ["Brand colors, rounded modules & center logo", "Change the destination any time", "Scans tracked as clicks", "Export PNG, SVG, PDF or bulk ZIP"] },
  // "Unlimited white-label workspaces": Pro has 3 and the unlimited tier is not on
  // sale, so no plan anyone can buy matched it.
  { id: "teams", icon: IconUsersGroup, kicker: "Teams", title: "Built for teams & agencies.", desc: "Isolated workspaces, granular roles, and a portal that feels like your brand.", pro: true,
    bullets: ["Up to 3 white-label workspaces and 5 members", "Role-based access control (RBAC)", "Invites & searchable activity log", "Custom dashboard domains", "Per-workspace domains & tokens"] },
  // "OpenAPI spec & SDKs" -> spec only. There is no published SDK; the spec is real
  // and is served at /api/v1/openapi.json.
  { id: "developers", icon: IconCode, kicker: "Developers", title: "An API for everything.", desc: "Automate link creation and pull analytics into your stack.", pro: true,
    bullets: ["REST API under /api/v1", "Scoped bearer tokens", "Outbound event webhooks", "OAuth 2.0 provider", "OpenAPI spec at /api/v1/openapi.json"] },
  // "Bot & malware protection" here is the part that runs for every link: the
  // malware check on destinations. Bot counts live in the analytics group. Audit
  // logs are a Pro feature, so they are not listed among the Free items, and SSO
  // is not listed because it is not built.
  { id: "security", icon: IconShieldLock, kicker: "Security", title: "Locked down by default.", desc: "Everything below is on every plan, including Free, unless it is marked Pro.",
    bullets: ["Two-factor auth (TOTP) + recovery codes", "TLS 1.3 in transit, AES-256 at rest", "Automatic SSL on every domain", "Malware checks on link destinations", "Workspace audit logs"] },
];

const PRO_TAG = "rounded-full border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-2 py-0.5 text-[11px] font-bold uppercase tracking-[0.1em] text-[var(--text-200)]";

const INTEGRATIONS = ["Slack", "Zapier", "Make", "Segment", "Shopify", "HubSpot", "Stripe", "Discord", "Bitly import", "AppsFlyer", "Google", "Meta"];

function Bullet({ children, pro = false }: { children: React.ReactNode; pro?: boolean }) {
  return <li className="flex gap-2.5 text-[14px] leading-[1.6] text-[var(--text-200)]"><IconCheck className="mt-1 h-3.5 w-3.5 shrink-0 text-[var(--text-100)]" stroke={3} aria-hidden /><span>{children}{pro && <span className="ml-1.5 whitespace-nowrap rounded border border-[var(--border-subtle)] px-1.5 py-px align-[1px] text-[11px] font-semibold uppercase tracking-[0.08em] text-[var(--text-300)]">Pro</span>}</span></li>;
}

export default function FeaturesPage() {
  return (
    <MarketingShell>
      {/* Hero */}
      <section className="mx-auto max-w-5xl px-5 sm:px-6 pt-20 pb-12 sm:pt-28">
        <Kicker>Features</Kicker>
        <h1 className="mt-6 max-w-3xl" style={{ ...serif, fontWeight: 700, letterSpacing: "-0.025em", lineHeight: 1.04, fontSize: "clamp(38px, 6.5vw, 62px)" }}>
          One link, and <span className="text-[var(--brand-soft)]">everything that happened after it</span>.
        </h1>
        {/* "on a global edge network" removed: redirects resolve on one origin
            behind Cloudflare, so the phrase promised edge-speed resolution. */}
        <p className="mt-6 max-w-2xl text-[17px] leading-[1.7] text-[var(--text-200)]">
          Branded short links, realtime analytics, predictive ML, dynamic QR, white-label
          teams, and a full API. Links, QR codes and basic analytics are free. Paid features are marked Pro.
        </p>
        <div className="mt-8 flex flex-wrap gap-3">
          <Link href="/signup" className="inline-flex items-center gap-1.5 rounded-lg bg-[var(--brand)] px-5 py-2.5 text-sm font-semibold text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] transition-colors">Start free <IconArrowRight className="h-4 w-4" /></Link>
          <Link href="/pricing" className="inline-flex items-center rounded-lg border border-[var(--border-subtle)] px-5 py-2.5 text-sm font-semibold text-[var(--text-100)] hover:bg-[rgba(var(--wash-rgb),0.04)] transition-colors">See pricing</Link>
        </div>
      </section>

      {/* Pillars at a glance */}
      <section className="mx-auto max-w-5xl border-t border-[var(--border-subtle)] px-5 sm:px-6 py-12">
        <div className="grid gap-x-12 gap-y-7 sm:grid-cols-2 lg:grid-cols-3">
          {PILLARS.map(([Icon, t, d], i) => (
            <a key={t} href={`#${GROUPS[i].id}`} className="group flex gap-3.5">
              <Icon className="mt-0.5 h-[18px] w-[18px] shrink-0 text-[var(--text-300)]" stroke={1.6} />
              <div>
                <div className="text-[15px] font-medium text-[var(--text-100)] group-hover:text-[var(--text-100)] transition-colors">{t}</div>
                <p className="mt-0.5 text-[13px] leading-relaxed text-[var(--text-200)]">{d}</p>
              </div>
            </a>
          ))}
        </div>
      </section>

      {/* Deep feature groups */}
      {GROUPS.map((g) => {
        const Icon = g.icon;
        return (
          <section key={g.id} id={g.id} className="mx-auto max-w-5xl scroll-mt-20 border-t border-[var(--border-subtle)] px-5 sm:px-6 py-14">
            <div className="grid gap-8 lg:grid-cols-[minmax(0,0.9fr)_minmax(0,1.1fr)]">
              <div>
                {g.pro ? (
                  <div className="flex items-center gap-2">
                    <Kicker>{g.kicker}</Kicker>
                    <span className={PRO_TAG}>Pro</span>
                  </div>
                ) : (
                  <Kicker>{g.kicker}</Kicker>
                )}
                <h2 className="mt-5 flex items-start gap-3" style={{ ...serif, fontWeight: 700, fontSize: "clamp(26px, 3.4vw, 36px)", letterSpacing: "-0.02em", lineHeight: 1.1 }}>
                  <Icon className="mt-1 hidden h-6 w-6 shrink-0 text-[var(--text-100)] sm:block" stroke={1.6} />{g.title}
                </h2>
                <p className="mt-4 max-w-md text-[15px] leading-relaxed text-[var(--text-200)]">{g.desc}</p>
              </div>
              <ul className="grid gap-x-8 gap-y-2.5 self-center sm:grid-cols-2">
                {g.bullets.map((b) => <Bullet key={b} pro={!g.pro && PRO_ONLY.has(b)}>{b}</Bullet>)}
              </ul>
            </div>
          </section>
        );
      })}

      {/* Integrations */}
      <section id="integrations" className="mx-auto max-w-5xl scroll-mt-20 border-t border-[var(--border-subtle)] px-5 sm:px-6 py-14">
        <div className="grid gap-8 lg:grid-cols-[minmax(0,0.9fr)_minmax(0,1.1fr)]">
          <div>
            <div className="flex items-center gap-2">
              <Kicker>Integrations</Kicker>
              <span className="rounded-full border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-2 py-0.5 text-[11px] font-bold uppercase tracking-[0.1em] text-[var(--text-200)]">Upcoming</span>
            </div>
            <h2 className="mt-5" style={{ ...serif, fontWeight: 700, fontSize: "clamp(26px, 3.4vw, 36px)", letterSpacing: "-0.02em", lineHeight: 1.1 }}>Connected to your whole stack.</h2>
            <p className="mt-4 max-w-md text-[15px] leading-relaxed text-[var(--text-200)]">One-click integrations are still in development. The tools below are what we plan to ship, and in the meantime the REST API and outbound webhooks already connect TRIMS to anything.</p>
          </div>
          <div className="grid grid-cols-2 gap-x-8 gap-y-3 self-center sm:grid-cols-3">
            {INTEGRATIONS.map((name) => (
              <div key={name} className="flex items-center gap-2.5 text-[14px] text-[var(--text-200)]"><span className="h-1.5 w-1.5 rounded-full bg-[var(--brand)]" />{name}</div>
            ))}
          </div>
        </div>
      </section>

      {/* Shared closing CTA. The claim stays scoped to what Free gives:
          advanced analytics, teams and the API are paid. */}
      <StartFreeCTA
        title="Free to start. No card required."
        body="Unlimited links and unlimited tracked clicks on the free plan, with 30 days of analytics history."
        secondary={{ href: "/docs", label: "Read the docs" }}
      />
    </MarketingShell>
  );
}
