import Link from "next/link";
import { MarketingShell, serif, Kicker } from "@/components/marketing/marketing-chrome";
import {
  IconArrowRight, IconBolt, IconChartHistogram, IconShieldLock, IconHeartHandshake,
  IconWorld, IconSparkles,
} from "@tabler/icons-react";

// Capability facts only. The previous strip mixed in invented adoption figures
// ("287K+ links shortened", "10K+ teams") that nothing in the product measures.
// "Edge redirect network" went the same way: redirects resolve on one origin
// behind Cloudflare. "Unmetered redirects" is the commitment stated further down.
const STATS = [["Unmetered", "redirects on every plan"], ["City-level", "geo resolution"], ["AES-256", "encrypted at rest"], ["Unlimited", "links on every plan"]];

const PILLARS = [
  ["Branded links", "Custom domains, aliases, UTMs, cloaking, and deep links."],
  ["Realtime analytics", "Every click decoded live: geo, device, referrer, campaign."],
  ["Predictive ML", "Trends, forecasts, spike alerts, and visitor segments."],
  // "fire server-side pixels" dropped: there is no pixel. Conversions reach ad
  // platforms only through Ad destinations (Meta and TikTok conversion APIs).
  ["Revenue attribution: Upcoming", "Lead, sale, customer and campaign attribution is not available yet."],
  ["Dynamic QR", "Styled codes whose destination you can change after printing."],
  ["Teams & white-label", "Workspaces, RBAC, and branded client dashboards."],
];

// Three commitments with a consequence attached, not six aphorisms.
//
// This was a six-item grid of one-line maxims: "Speed is a feature", "Clarity over
// vanity", "Craft matters", which is the generated values-page format: every entry
// the same length, none of them falsifiable, and no way to tell whether the company
// behaves that way. Each of these names a decision the product visibly
// made instead, so a reader can check it.
const VALUES = [
  [IconBolt, "Redirects are never metered",
   "No plan, including Free, caps or throttles a redirect. A link that exists always resolves, even after a subscription lapses."],
  [IconChartHistogram, "The free tier is not a trial",
   "Unlimited links, unlimited tracked clicks, a custom domain with SSL. What you pay for is depth and history, not permission to use it."],
  [IconShieldLock, "Claims match the code",
   "If a feature is not built, it is labelled upcoming rather than sold. Sample data on this site is labelled as sample data."],
] as const;

export default function AboutPage() {
  return (
    <MarketingShell>
      {/* Hero */}
      <section className="mx-auto max-w-4xl px-5 sm:px-6 pt-20 pb-14 sm:pt-28">
        <Kicker>About</Kicker>
        <h1 className="mt-6" style={{ ...serif, fontWeight: 700, letterSpacing: "-0.025em", lineHeight: 1.05, fontSize: "clamp(36px, 6vw, 56px)" }}>
          Every link tells a <span className="text-[var(--brand-soft)]">story</span>.
        </h1>
        <p className="mt-6 max-w-xl text-[17px] leading-[1.7] text-[var(--text-200)]">
          Link tools were either dumb shorteners or bloated enterprise suites. We built the one in between:
          fast branded links with the analytics to actually understand them, and no pricing maze.
        </p>
        <dl className="mt-10 flex flex-wrap gap-x-12 gap-y-4">
          {STATS.map(([v, l]) => (
            <div key={l}>
              <dt className="text-[24px] tabular-nums text-[var(--text-100)]" style={{ ...serif, fontWeight: 700 }}>{v}</dt>
              <dd className="mt-0.5 text-[12px] uppercase tracking-[0.12em] text-[var(--text-300)]">{l}</dd>
            </div>
          ))}
        </dl>
      </section>

      {/* Mission */}
      <section className="mx-auto max-w-4xl border-t border-[var(--border-subtle)] px-5 sm:px-6 py-16">
        <Kicker as="h2">Why we exist</Kicker>
        <div className="mt-7 grid gap-10 md:grid-cols-[1.5fr_1fr]">
          <div className="space-y-5 text-[16px] leading-[1.8] text-[var(--text-200)]">
            <p>A link is the smallest unit of marketing, and the most under-measured. We give teams the power to brand every link, route it intelligently, and read exactly what happens after the click.</p>
            <p>Fast enough to trust with production traffic, deep enough to replace three tools, and generous enough that anyone can start for free.</p>
          </div>
          <blockquote className="self-center border-l border-[var(--brand)] pl-5 text-[19px] leading-snug text-[var(--text-100)]" style={serif}>
            Short links you can brand, route and measure, without a second tool for the analytics.
          </blockquote>
        </div>
      </section>

      {/* What we build */}
      <section className="mx-auto max-w-4xl border-t border-[var(--border-subtle)] px-5 sm:px-6 py-16">
        <Kicker as="h2">What we build</Kicker>
        <div className="mt-7 grid gap-x-12 sm:grid-cols-2">
          {PILLARS.map(([t, d], i) => (
            <div key={t} className="flex gap-4 border-b border-[var(--border-subtle)] py-4 last:border-0 sm:[&:nth-last-child(2)]:border-0">
              <span className="mt-1 font-mono text-[12px] text-[var(--text-300)]">{String(i + 1).padStart(2, "0")}</span>
              <div>
                <div className="text-[15px] font-medium text-[var(--text-100)]">{t}</div>
                <p className="mt-1 text-[13.5px] leading-relaxed text-[var(--text-200)]">{d}</p>
              </div>
            </div>
          ))}
        </div>
      </section>

      {/* Values */}
      <section className="mx-auto max-w-4xl border-t border-[var(--border-subtle)] px-5 sm:px-6 py-16">
        <Kicker as="h2">What we value</Kicker>
        <div className="mt-7 grid gap-x-12 gap-y-7 sm:grid-cols-2">
          {VALUES.map(([Icon, t, d]) => (
            <div key={t} className="flex gap-3.5">
              <Icon className="mt-0.5 h-[18px] w-[18px] shrink-0 text-[var(--text-300)]" stroke={1.6} aria-hidden="true" />
              <div>
                <div className="text-[15px] font-medium text-[var(--text-100)]">{t}</div>
                <p className="mt-1 text-[13.5px] leading-relaxed text-[var(--text-200)]">{d}</p>
              </div>
            </div>
          ))}
        </div>
      </section>

      {/* CTA */}
      <section className="mx-auto max-w-4xl border-t border-[var(--border-subtle)] px-5 sm:px-6 py-16">
        <div className="flex flex-col items-start justify-between gap-5 sm:flex-row sm:items-center">
          <p className="text-[19px] text-[var(--text-100)]" style={serif}>Built and run by one person, in the open.</p>
          <div className="flex gap-3">
            <Link href="/blog" className="inline-flex items-center gap-1.5 rounded-lg bg-[var(--brand)] px-5 py-2.5 text-sm font-semibold text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] transition-colors">Read the blog <IconArrowRight className="h-4 w-4" aria-hidden /></Link>
            <Link href="/contact" className="inline-flex items-center rounded-lg border border-[var(--border-subtle)] px-5 py-2.5 text-sm font-semibold text-[var(--text-100)] hover:bg-[rgba(var(--wash-rgb),0.04)] transition-colors">Contact</Link>
          </div>
        </div>
      </section>
    </MarketingShell>
  );
}
