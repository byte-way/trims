"use client";

import React, { useState, useEffect, useMemo, useRef } from "react";
import Link from "next/link";
import { PUBLIC_API_ORIGIN } from "@/lib/backend";
import { LogoMark } from "@/components/brand/logo";
import {
  IconArrowRight, IconArrowUpRight, IconBook, IconBolt, IconCheck,
  IconChevronRight, IconCode, IconCopy, IconInfoCircle, IconLink, IconMenu2, IconRocket,
  IconSearch, IconShieldLock, IconSparkles, IconTerminal2, IconAlertTriangle, IconBulb,
  IconChartBar, IconUsers, IconWebhook, IconQrcode, IconCreditCard, IconX, IconApi,
} from "@tabler/icons-react";
import { CodeBlock, Callout, PropTable, Endpoint, Section, P, H3, Code, Li } from "@/components/docs/primitives";

// TRIMS Documentation: a complete, single-page developer + product guide.
// Dark editorial theme: Fraunces display serif · Space Grotesk · indigo accent.

const serif = { fontFamily: "var(--font-jakarta), ui-sans-serif, system-ui" } as const;
const grotesk = { fontFamily: "var(--font-jakarta), ui-sans-serif, system-ui" } as const;

/**
 * Token references, not literals.
 *
 * Every colour here is consumed inside inline `style={{}}` objects rather than
 * Tailwind classes, so the theme has to reach it through var(), which resolves
 * normally inside a style object. Pointing the keys at tokens makes the whole page
 * theme-aware with no change to the ~200 call sites below.
 *
 * The three surface steps map onto the real ladder: bg is the page, bg2/codebg are
 * raised, card is the top. Under the light theme that means grey page, white
 * cards, the same as the rest of the product.
 */
const C = {
  bg: "var(--bg-base)", bg2: "var(--bg-elevated)", card: "var(--bg-overlay)", codebg: "var(--bg-elevated)",
  line: "var(--border-subtle)", ink: "var(--text-100)", ink2: "var(--text-200)", ink3: "var(--text-300)",
  brand: "var(--brand)", brandD: "var(--brand-hover)", mint: "var(--success)", coral: "var(--danger)",
  amber: "var(--warning)", sky: "rgb(var(--accent-rgb))", brandSoft: "var(--brand-soft)",
};

const BASE_URL = `${PUBLIC_API_ORIGIN}/api`;

// Sidebar navigation model. `keywords` carries the terms and synonyms a person
// would type for each section, so a real question ("how do I rotate an
// API token?") finds the answer, not only a matching section title.
type NavItem = { id: string; label: string; keywords?: string };
type NavGroup = { label: string; icon: React.ComponentType<{ className?: string }>; items: NavItem[] };

const NAV: NavGroup[] = [
  { label: "Getting started", icon: IconRocket, items: [
    { id: "introduction", label: "Introduction", keywords: "overview what is trims getting started intro platform" },
    { id: "quickstart", label: "Quickstart", keywords: "quick start first link setup begin tutorial two minutes" },
    { id: "concepts", label: "Core concepts", keywords: "core concepts terminology glossary model workspace link click" },
    { id: "dashboard", label: "The dashboard", keywords: "dashboard ui navigation sidebar home overview screen" },
  ]},
  { label: "Links", icon: IconLink, items: [
    { id: "links-overview", label: "Creating links", keywords: "create link shorten new link shortener destination url" },
    { id: "custom-links", label: "Aliases, UTMs & metadata", keywords: "alias slug custom code utm parameters metadata title description og tags" },
    { id: "targeting", label: "Geo & device targeting", keywords: "geo targeting country device mobile ios android routing rules redirect by location" },
    { id: "ab-testing", label: "A/B testing & rotation", keywords: "ab test split testing rotation variants traffic split experiment" },
    { id: "bulk", label: "Bulk & CSV import", keywords: "bulk csv import export mass create upload spreadsheet migrate" },
    { id: "qr-codes", label: "QR codes", keywords: "qr code scan dynamic styled logo download png svg" },
  ]},
  { label: "Analytics", icon: IconChartBar, items: [
    { id: "analytics-basics", label: "Analytics basics", keywords: "analytics clicks stats metrics report basics unique visitors" },
    { id: "realtime", label: "Realtime stream", keywords: "realtime live stream events feed now activity" },
    { id: "advanced-analytics", label: "Funnels, cohorts & retention", keywords: "funnels cohorts retention segments advanced breakdown" },
    { id: "ml-insights", label: "ML insights", keywords: "machine learning forecast prediction anomaly spike alert insight trend" },
  ]},
  { label: "Teams", icon: IconUsers, items: [
    { id: "workspaces", label: "Workspaces", keywords: "workspace team multi tenant client separate brand switch" },
    { id: "roles", label: "Roles & permissions", keywords: "roles permissions rbac owner admin editor viewer access invite member" },
    { id: "white-label", label: "White-label", keywords: "white label branding custom domain dashboard logo colors client portal" },
  ]},
  { label: "Developers", icon: IconCode, items: [
    { id: "api-auth", label: "Authentication", keywords: "api authentication token api key bearer scoped rotate revoke secret" },
    { id: "api-links", label: "Links API", keywords: "links api endpoint create link rest post get update delete" },
    { id: "api-analytics", label: "Analytics API", keywords: "analytics api endpoint query stats export data pull" },
    { id: "webhooks", label: "Webhooks", keywords: "webhook event signature retry delivery payload subscribe callback" },
    { id: "oauth", label: "OAuth & scopes", keywords: "oauth scopes authorize app integration grant" },
    { id: "rate-limits", label: "Rate limits & errors", keywords: "rate limit throttle 429 quota errors error codes status" },
    { id: "sdks", label: "Using the API", keywords: "sdk cli library javascript typescript python node install" },
  ]},
  { label: "Platform", icon: IconShieldLock, items: [
    { id: "integrations", label: "Integrations", keywords: "integrations slack zapier shopify stripe notion connect" },
    { id: "security", label: "Security", keywords: "security 2fa two factor encryption audit log ssl tls password malware bot" },
    { id: "billing", label: "Billing & plans", keywords: "billing plans pricing upgrade invoice subscription cancel refund trial" },
    { id: "faq", label: "FAQ", keywords: "faq questions help common problems" },
    { id: "glossary", label: "Glossary", keywords: "glossary definitions terms vocabulary" },
    { id: "support", label: "Support", keywords: "support contact help email ticket response time" },
  ]},
];

export default function DocsPage() {
  const [active, setActive] = useState("introduction");
  const [mobileNav, setMobileNav] = useState(false);
  const [query, setQuery] = useState("");
  const [cursor, setCursor] = useState(0);

  // Scrollspy: highlight the section nearest the top of the viewport.
  useEffect(() => {
    const ids = NAV.flatMap((g) => g.items.map((i) => i.id));
    const obs = new IntersectionObserver(
      (entries) => {
        const visible = entries.filter((e) => e.isIntersecting).sort((a, b) => a.boundingClientRect.top - b.boundingClientRect.top);
        if (visible[0]) setActive(visible[0].target.id);
      },
      { rootMargin: "-80px 0px -70% 0px", threshold: 0 }
    );
    ids.forEach((id) => { const el = document.getElementById(id); if (el) obs.observe(el); });
    return () => obs.disconnect();
  }, []);

  const allItems = useMemo(() => NAV.flatMap((g) => g.items), []);

  // Every token has to match somewhere, so "api token" narrows instead of
  // returning everything containing "api". Title hits outrank keyword hits, and a
  // prefix hit outranks a mid-word one, which keeps exact section names on top.
  const results = useMemo(() => {
    const tokens = query.toLowerCase().split(/\s+/).filter(Boolean);
    if (!tokens.length) return [];

    const scored: { item: NavItem; group: string; score: number }[] = [];
    for (const group of NAV) {
      for (const item of group.items) {
        const title = item.label.toLowerCase();
        const keywords = (item.keywords ?? "").toLowerCase();
        let score = 0;
        let matchedAll = true;

        for (const token of tokens) {
          if (title === token) score += 120;
          else if (title.startsWith(token)) score += 70;
          else if (title.includes(token)) score += 45;
          else if (new RegExp(`\\b${token.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}`).test(keywords)) score += 22;
          else if (keywords.includes(token)) score += 10;
          else { matchedAll = false; break; }
        }

        if (matchedAll && score > 0) scored.push({ item, group: group.label, score });
      }
    }
    return scored.sort((a, b) => b.score - a.score || a.item.label.localeCompare(b.item.label)).slice(0, 8);
  }, [query]);

  const searching = query.trim().length > 0;

  // Reset the highlight whenever the result set changes, otherwise the cursor can
  // point past the end of a newly narrowed list.
  useEffect(() => { setCursor(0); }, [query]);

  // preventDefault on Escape tells the drawer's own Escape handler below that the
  // key was spent clearing the search, so one press does not also close the drawer.
  const onSearchKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (!results.length) {
      if (e.key === "Escape" && query) { e.preventDefault(); setQuery(""); }
      return;
    }
    if (e.key === "ArrowDown") { e.preventDefault(); setCursor((c) => (c + 1) % results.length); }
    else if (e.key === "ArrowUp") { e.preventDefault(); setCursor((c) => (c - 1 + results.length) % results.length); }
    else if (e.key === "Enter") { e.preventDefault(); goResult(results[cursor]?.item.id); }
    else if (e.key === "Escape") { e.preventDefault(); setQuery(""); }
  };

  // Escape closes the phone drawer and focus goes back to the button that opened it.
  const navButton = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!mobileNav) return;
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape" && !e.defaultPrevented) { setMobileNav(false); navButton.current?.focus(); } };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [mobileNav]);

  const go = (id: string) => {
    document.getElementById(id)?.scrollIntoView({ behavior: "smooth", block: "start" });
    setMobileNav(false);
  };

  // Jumping from a result also clears the query, so the sidebar returns to the
  // full contents rather than leaving the visitor inside a filtered view.
  const goResult = (id?: string) => {
    if (!id) return;
    go(id);
    setActive(id);
    setQuery("");
  };

  const SidebarInner = (
    <nav className="space-y-6">
      <div className="relative">
        <IconSearch className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-[var(--text-300)]" />
        <input value={query} onChange={(e) => setQuery(e.target.value)} onKeyDown={onSearchKeyDown}
          role="combobox" aria-expanded={searching} aria-controls="docs-search-results" aria-label="Search documentation"
          placeholder="Search docs…"
          className="w-full rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-elevated)] py-2 pl-9 pr-8 text-[13px] text-[var(--text-100)] placeholder:text-[var(--text-400)] focus:border-[var(--brand)] focus:outline-none focus:ring-2 focus:ring-[rgba(var(--brand-rgb),0.15)]" style={grotesk} />
        {searching && (
          <button type="button" onClick={() => setQuery("")} aria-label="Clear search"
            className="absolute right-2 top-1/2 -translate-y-1/2 rounded p-1 text-[var(--text-300)] hover:text-[var(--text-100)]">
            <IconX className="h-3.5 w-3.5" />
          </button>
        )}
      </div>

      {/* While searching, ranked results replace the contents tree, so the list never looks like
          navigation while hiding everything that does not match. */}
      {searching ? (
        <div id="docs-search-results" role="listbox" aria-label="Search results">
          <div className="mb-2 px-1 text-[12px] font-semibold uppercase tracking-[0.14em] text-[var(--text-300)]">
            {results.length ? `${results.length} result${results.length > 1 ? "s" : ""}` : "No matches"}
          </div>
          {results.length === 0 ? (
            <p className="px-1 text-[12.5px] leading-relaxed text-[var(--text-300)]">
              Nothing matched “{query.trim()}”. Try a broader term such as <button type="button" onClick={() => setQuery("api")} className="text-[var(--brand-soft)] hover:underline">api</button>,{" "}
              <button type="button" onClick={() => setQuery("qr")} className="text-[var(--brand-soft)] hover:underline">qr</button> or{" "}
              <button type="button" onClick={() => setQuery("analytics")} className="text-[var(--brand-soft)] hover:underline">analytics</button>.
            </p>
          ) : (
            <ul className="space-y-0.5">
              {results.map((r, i) => (
                <li key={r.item.id}>
                  <button onClick={() => goResult(r.item.id)} onMouseEnter={() => setCursor(i)}
                    role="option" aria-selected={i === cursor}
                    className={`flex w-full flex-col items-start gap-0.5 rounded-lg px-3 py-2 text-left transition-colors ${i === cursor ? "bg-[var(--brand-subtle)] text-[var(--text-100)]" : "text-[var(--text-200)] hover:bg-[rgba(var(--wash-rgb),0.04)] hover:text-[var(--text-100)]"}`}>
                    <span className="text-[13.5px] font-medium">{r.item.label}</span>
                    <span className="text-[12px] text-[var(--text-300)]">{r.group}</span>
                  </button>
                </li>
              ))}
            </ul>
          )}
          <div className="mt-3 flex items-center gap-2 px-1 text-[11px] text-[var(--text-400)]">
            <kbd className="rounded border border-[var(--border-subtle)] px-1">↑</kbd>
            <kbd className="rounded border border-[var(--border-subtle)] px-1">↓</kbd> to move
            <kbd className="ml-1 rounded border border-[var(--border-subtle)] px-1">↵</kbd> to open
            <kbd className="ml-1 rounded border border-[var(--border-subtle)] px-1">esc</kbd> to clear
          </div>
        </div>
      ) : NAV.map((group) => {
        const Icon = group.icon;
        return (
          <div key={group.label}>
            <div className="mb-2 flex items-center gap-2 px-1 text-[12px] font-semibold uppercase tracking-[0.14em] text-[var(--text-300)]">
              <Icon className="h-3.5 w-3.5" /> {group.label}
            </div>
            <ul className="space-y-0.5">
              {group.items.map((item) => (
                <li key={item.id}>
                  <button onClick={() => go(item.id)}
                    className={`flex w-full items-center gap-2 rounded-lg px-3 py-1.5 text-left text-[13.5px] transition-colors ${active === item.id ? "bg-[var(--brand-subtle)] font-medium text-[var(--text-100)]" : "text-[var(--text-200)] hover:bg-[rgba(var(--wash-rgb),0.04)] hover:text-[var(--text-100)]"}`}>
                    <span className={`h-1.5 w-1.5 shrink-0 rounded-full transition-colors ${active === item.id ? "bg-[var(--brand)]" : "bg-transparent"}`} />
                    {item.label}
                  </button>
                </li>
              ))}
            </ul>
          </div>
        );
      })}
    </nav>
  );

  return (
    <div className="relative min-h-screen" style={{ background: C.bg, color: C.ink, ...grotesk }}>

      {/* Top bar */}
      <header className="sticky top-0 z-50 border-b border-[var(--border-subtle)] bg-[rgba(var(--bg-base-rgb),0.85)] backdrop-blur-xl">
        <div className="mx-auto flex h-16 max-w-[1400px] items-center justify-between gap-4 px-4 sm:px-6">
          <div className="flex items-center gap-3">
            <button ref={navButton} type="button" onClick={() => setMobileNav(true)} aria-label="Open navigation" aria-expanded={mobileNav} className="flex h-9 w-9 items-center justify-center rounded-lg border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.03)] lg:hidden">
              <IconMenu2 className="h-5 w-5" aria-hidden />
            </button>
            <Link href="/" className="flex items-center gap-2.5">
              <LogoMark size={30} decorative />
              <span className="text-[19px] tracking-[-0.03em]" style={{ ...serif, fontWeight: 700 }}>TRIMS</span>
              <span className="hidden rounded-md border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.06)] px-1.5 py-0.5 text-[11px] font-semibold tracking-wider text-[var(--text-300)] sm:inline">DOCS</span>
            </Link>
          </div>
          <div className="flex items-center gap-2">
            <a href="#api-auth" onClick={(e) => { e.preventDefault(); go("api-auth"); }} className="hidden items-center gap-1.5 rounded-lg px-3 py-2 text-[13.5px] font-medium text-[var(--text-200)] transition-colors hover:text-[var(--text-100)] sm:flex"><IconApi className="h-4 w-4" /> API</a>
            <Link href="/pricing" className="hidden rounded-lg px-3 py-2 text-[13.5px] font-medium text-[var(--text-200)] transition-colors hover:text-[var(--text-100)] sm:block">Pricing</Link>
            <Link href="/signup" className="inline-flex items-center gap-1.5 rounded-xl bg-[var(--brand)] px-4 py-2 text-[13.5px] font-semibold text-[var(--brand-ink)] transition-colors hover:bg-[var(--brand-hover)]">Start free <IconArrowRight className="h-4 w-4" /></Link>
          </div>
        </div>
      </header>

      {/* Mobile nav drawer */}
      {mobileNav && (
        <div className="fixed inset-0 z-[60] lg:hidden">
          <div className="absolute inset-0 bg-black/60 backdrop-blur-sm" onClick={() => setMobileNav(false)} />
          <div role="dialog" aria-modal="true" aria-label="Documentation navigation" className="absolute left-0 top-0 h-full w-[300px] max-w-[85%] overflow-y-auto border-r border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-5">
            <div className="mb-5 flex items-center justify-between">
              <span className="text-[13px] font-semibold uppercase tracking-widest text-[var(--text-300)]">Documentation</span>
              <button type="button" autoFocus onClick={() => { setMobileNav(false); navButton.current?.focus(); }} aria-label="Close navigation" className="flex h-8 w-8 items-center justify-center rounded-lg border border-[var(--border-subtle)]"><IconX className="h-4 w-4" aria-hidden /></button>
            </div>
            {SidebarInner}
          </div>
        </div>
      )}

      <div className="relative z-10 mx-auto flex max-w-[1400px] gap-10 px-4 sm:px-6">
        {/* Desktop sidebar */}
        <aside className="sticky top-16 hidden max-h-[calc(100vh-4rem)] w-[280px] shrink-0 overflow-y-auto overscroll-contain py-8 pr-2 lg:block">
          {SidebarInner}
        </aside>

        {/* Main content */}
        <main className="min-w-0 flex-1 py-10 lg:py-14">
          <div className="mx-auto max-w-3xl">
            <DocsContent go={go} allItems={allItems} />
          </div>
        </main>
      </div>
    </div>
  );
}

// All documentation content

function DocsContent({ go, allItems }: { go: (id: string) => void; allItems: NavItem[] }) {
  return (
    <div className="space-y-14">
      {/* Hero */}
      <div>
        <div className="mb-4 inline-flex items-center gap-2 rounded-full border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.05)] px-3 py-1.5 text-[12px] font-semibold text-[var(--text-200)]">
          <IconBook className="h-3.5 w-3.5 text-[var(--text-100)]" /> Documentation · v2.0
        </div>
        <h1 style={{ ...serif, fontWeight: 700, fontSize: "clamp(38px, 6vw, 60px)", letterSpacing: "-0.025em", lineHeight: 1.02 }}>
          Build on <span className="text-[var(--text-100)]">TRIMS</span> with three endpoints and a bearer token.
        </h1>
        <p className="mt-5 max-w-2xl text-[17px] leading-relaxed text-[var(--text-200)]">
          The complete guide to branded short links, dynamic QR codes, realtime analytics, conversion
          and the developer API. Whether you&apos;re shortening your first link or wiring TRIMS
          into your data stack, start here.
        </p>
        <div className="mt-7 flex flex-wrap gap-3">
          <button onClick={() => go("quickstart")} className="inline-flex items-center gap-1.5 rounded-xl bg-[var(--brand)] px-5 py-2.5 text-sm font-semibold text-[var(--brand-ink)] transition-colors hover:bg-[var(--brand-hover)]"><IconRocket className="h-4 w-4" /> Quickstart</button>
          <button onClick={() => go("api-auth")} className="inline-flex items-center gap-1.5 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-5 py-2.5 text-sm font-semibold text-[var(--text-100)] transition-colors hover:bg-[var(--bg-overlay)]"><IconTerminal2 className="h-4 w-4" /> API reference</button>
        </div>

        {/* Quick cards */}
        <div className="mt-10 grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {[
            { id: "quickstart", icon: IconRocket, t: "Quickstart", d: "Shorten your first link in under two minutes." },
            { id: "links-overview", icon: IconLink, t: "Links", d: "Aliases, targeting, A/B tests, bulk import." },
            { id: "analytics-basics", icon: IconChartBar, t: "Analytics", d: "Realtime clicks, funnels, cohorts & ML." },
            { id: "api-auth", icon: IconCode, t: "Developer API", d: "REST API, scoped tokens & webhooks." },
            { id: "security", icon: IconShieldLock, t: "Security", d: "2FA, encryption, audit logs & SSL." },
          ].map((c) => {
            const Icon = c.icon;
            return (
              <button key={c.id} onClick={() => go(c.id)} className="group rounded-2xl border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4 text-left transition-all hover:-translate-y-0.5 hover:border-[var(--border-strong)]">
                <div className="mb-3 flex h-9 w-9 items-center justify-center rounded-lg bg-[var(--brand-subtle)] text-[var(--brand-soft)]"><Icon className="h-5 w-5" /></div>
                <div className="flex items-center gap-1.5 text-[15px] font-semibold text-[var(--text-100)]" style={serif}>{c.t} <IconArrowUpRight className="h-3.5 w-3.5 text-[var(--text-300)] transition-transform group-hover:translate-x-0.5 group-hover:-translate-y-0.5" /></div>
                <p className="mt-1 text-[13px] leading-relaxed text-[var(--text-200)]">{c.d}</p>
              </button>
            );
          })}
        </div>
      </div>

      {/* Getting started */}
      <Section id="introduction" eyebrow="Getting started" title="Introduction">
        <P>TRIMS shortens links on your own domain and keeps the analytics behind them: per-click geography and device data, dynamic QR codes, and white-label workspaces for clients.</P>
        <P>This documentation covers both the <strong className="text-[var(--text-100)]">product</strong> (using the dashboard) and the <strong className="text-[var(--text-100)]">platform</strong> (the REST API, webhooks, and integrations). Every concept links to a hands-on example.</P>
        <H3>What you can do with TRIMS</H3>
        <ul className="space-y-2.5">
          <Li>Create branded short links on your own custom domains with memorable aliases.</Li>
          <Li>Track every click in realtime: geography, device, browser, referrer, and UTM parameters.</Li>
          <Li>Attribute leads and revenue back to the exact link that earned them.</Li>
          <Li>Run A/B tests, geo &amp; device routing, and round-robin rotation on any link.</Li>
          <Li>Generate styled, dynamic QR codes whose destination you can change any time.</Li>
          <Li>Invite your team, organize work into workspaces, and ship white-label client dashboards.</Li>
          <Li>Automate through a documented REST API and webhooks.</Li>
        </ul>
        <Callout type="tip" title="New to link platforms?">
          Start with the <button className="font-semibold text-[var(--brand-soft)] underline-offset-2 hover:underline" onClick={() => go("quickstart")}>Quickstart</button>, then skim <button className="font-semibold text-[var(--brand-soft)] underline-offset-2 hover:underline" onClick={() => go("concepts")}>Core concepts</button> so the rest of the docs click into place.
        </Callout>
      </Section>

      <Section id="quickstart" eyebrow="Getting started" title="Quickstart">
        <P>Get from zero to a tracked short link in four steps.</P>
        <H3>1. Create your account</H3>
        <P>Sign up with email or Google. Every new account starts on the generous <button className="font-semibold text-[var(--brand-soft)] hover:underline" onClick={() => go("billing")}>Free plan</button>: unlimited links, unlimited tracked clicks, and 30 days of analytics history. No credit card required.</P>
        <H3>2. Shorten your first link</H3>
        <P>From the dashboard, click <Code>New link</Code>, paste a destination URL, and (optionally) set a custom alias. Hit create. The link works right away.</P>
        <CodeBlock lang="bash" title="Shorten via API" code={`curl -X POST ${BASE_URL}/links \\
  -H "Authorization: Bearer $TRIMS_API_KEY" \\
  -H "Content-Type: application/json" \\
  -d '{
    "url": "https://northlight.co/products/launch-2026",
    "customCode": "q4-launch",
    "workspaceId": "'$TRIMS_WORKSPACE'"
  }'`} />
        <H3>3. Share it & watch clicks arrive</H3>
        <P>Every visit is recorded as it happens and streamed to your dashboard. Open the link&apos;s analytics to see geography, devices, and referrers update live.</P>
        <H3>4. Add your domain (optional)</H3>
        <P>Bring your own domain (e.g. <Code>go.northlight.co</Code>) so links are fully branded. See <button className="font-semibold text-[var(--brand-soft)] hover:underline" onClick={() => go("concepts")}>custom domains</button> for the DNS setup.</P>
        <Callout type="info" title="Base URL">
          All API requests go to <Code>{BASE_URL}</Code>. Responses are JSON. Authenticate with a bearer token: see <button className="font-semibold text-[var(--brand-soft)] hover:underline" onClick={() => go("api-auth")}>Authentication</button>. Paths under <Code>/v1</Code> are the versioned public API with per-plan quotas, listed in full in the <Link href="/api-reference" className="font-semibold text-[var(--brand-soft)] hover:underline">API reference</Link>.
        </Callout>
      </Section>

      <Section id="concepts" eyebrow="Getting started" title="Core concepts">
        <P>A handful of objects power everything in TRIMS. Understanding how they relate makes the rest of the docs intuitive.</P>
        <PropTable rows={[
          { name: "Workspace", type: "object", desc: "The top-level container for a brand or client. Holds its own links, domains, members, and billing. You can belong to many." },
          { name: "Link", type: "object", desc: "A short link: a short code on a domain that redirects to a destination URL, plus its rules (targeting, expiry, password) and analytics." },
          { name: "Domain", type: "object", desc: "A custom domain (e.g. go.northlight.co) verified for a workspace. Links are minted on the workspace's domains." },
          { name: "Tag / Folder", type: "object", desc: "Organizational labels and containers used to group and filter links." },
          { name: "API token", type: "object", desc: "A scoped credential used to authenticate REST API requests on behalf of a workspace." },
        ]} />
        <H3>Custom domains</H3>
        <P>To brand links on your own domain, add it in <Code>Settings → Domains</Code>, then create the CNAME record that page shows. SSL is provisioned automatically.</P>
        <CodeBlock lang="dns" title="DNS record" code={`Type   Name              Value
CNAME  go.northlight.co       cname.trims.app.`} />
        <Callout type="warning" title="Propagation">DNS changes can take a few minutes to propagate. TRIMS re-checks verification automatically and issues an SSL certificate the moment your record resolves.</Callout>
      </Section>

      <Section id="dashboard" eyebrow="Getting started" title="The dashboard">
        <P>The dashboard is your command center. The left sidebar switches between areas; the workspace switcher at the top lets you jump between brands and clients.</P>
        <ul className="space-y-2.5">
          <Li><strong className="text-[var(--text-100)]">Links</strong>: create, search, filter, and bulk-manage every short link.</Li>
          <Li><strong className="text-[var(--text-100)]">Analytics</strong>: realtime stream, breakdowns, funnels, cohorts, and ML insights.</Li>
          <Li><strong className="text-[var(--text-100)]">QR codes</strong>: design and export styled dynamic QR codes.</Li>
          <Li><strong className="text-[var(--text-100)]">Team</strong>: invite members, assign roles, and review the activity log.</Li>
          <Li><strong className="text-[var(--text-100)]">Developers</strong>: API tokens, webhooks, and embeds.</Li>
          <Li><strong className="text-[var(--text-100)]">Settings</strong> (gear at the bottom of the sidebar): profile, workspace, domains, billing, and security.</Li>
        </ul>
        <Callout type="tip" title="Command palette">Press <Code>⌘K</Code> (or <Code>Ctrl+K</Code>) anywhere in the app to jump to any link, page, or action instantly.</Callout>
      </Section>

      {/* Links */}
      <Section id="links-overview" eyebrow="Links" title="Creating links">
        <P>A link needs only a destination URL. Everything else is optional. Create one from the dashboard&apos;s <Code>New link</Code> sheet or via the API.</P>
        <Endpoint method="POST" path="/links" />
        <PropTable rows={[
          { name: "url", type: "string", required: true, desc: "The destination the short link redirects to. Must be a valid, absolute http(s) URL." },
          { name: "workspaceId", type: "string", desc: "Workspace to create the link in. Inferred from the API key if omitted." },
          { name: "customCode", type: "string", desc: "Custom alias (the part after the domain). If omitted, a random code is generated." },
          { name: "domainId", type: "string", desc: "Id of the custom domain to mint the link on. Defaults to the platform domain." },
          { name: "title", type: "string", desc: "A human-readable title shown in the dashboard and social previews." },
          { name: "tags", type: "string[]", desc: "Tag names to attach. Unknown tags are created automatically." },
          { name: "folderId", type: "string", desc: "The folder to place the link in." },
          { name: "expiresInDays", type: "integer", desc: "Auto-disable the link after N days. Pair with expiredUrl for a fallback." },
          { name: "password", type: "string", desc: "Require a password before the destination is revealed." },
          { name: "utmSource…utmContent", type: "string", desc: "UTM parameters appended to the destination and stored for reporting." },
        ]} />
        <CodeBlock lang="javascript" title="Node.js" code={`const res = await fetch("${BASE_URL}/links", {
  method: "POST",
  headers: {
    Authorization: \`Bearer \${process.env.TRIMS_API_KEY}\`,
    "Content-Type": "application/json",
  },
  body: JSON.stringify({
    url: "https://northlight.co/pricing",
    customCode: "pricing",
    workspaceId: process.env.TRIMS_WORKSPACE,
    tags: ["campaign", "q4"],
    title: "Q4 Pricing Page",
  }),
});
const link = await res.json();
console.log(link.shortUrl); // → https://go.northlight.co/pricing`} />
        <Callout type="info" title="Response">A successful create returns the link object including <Code>id</Code>, <Code>shortCode</Code>, <Code>shortUrl</Code>, and the full set of rules and counters.</Callout>
      </Section>

      <Section id="custom-links" eyebrow="Links" title="Aliases, UTMs & metadata">
        <H3>Custom aliases</H3>
        <P>Aliases make links memorable and on-brand (<Code>go.northlight.co/webinar</Code> instead of a random code). Aliases are unique per domain. Custom aliases are included on every plan, <em>including Free</em>.</P>
        <H3>UTM builder</H3>
        <P>Attach UTM parameters so downstream analytics tools (GA4, your CDP) attribute traffic correctly. TRIMS appends them to the destination and also stores them as structured fields for its own reporting.</P>
        <CodeBlock lang="json" title="Link with UTMs" code={`{
  "url": "https://northlight.co/blog/state-of-links",
  "customCode": "newsletter",
  "utmSource": "newsletter",
  "utmMedium": "email",
  "utmCampaign": "march-2026"
}`} />
        <H3>Social previews (OG metadata)</H3>
        <P>Override the title, description, and image that appear when a link is shared on social platforms. Great for making every shared link look intentional.</P>
        <H3>Expiration & password</H3>
        <ul className="space-y-2.5">
          <Li>Set <Code>expiresAt</Code> to automatically disable a link at a chosen time, with an optional fallback URL.</Li>
          <Li>Set a <Code>password</Code> to gate the destination behind a prompt: ideal for private or paid content.</Li>
          <Li>Enable link cloaking to keep your branded URL visible in the address bar after redirect.</Li>
        </ul>
      </Section>

      <Section id="targeting" eyebrow="Links" title="Geo & device targeting">
        <P>Route the same short link to different destinations based on where and how a visitor opens it. <span className="text-[var(--text-200)]">(Pro plan and above.)</span></P>
        <H3>Geo targeting</H3>
        <P>Send visitors from specific countries to localized pages. Anyone not matched falls through to the default URL.</P>
        <CodeBlock lang="json" title="Geo rules" code={`{
  "url": "https://northlight.co/us",
  "geoRules": [
    { "countryCode": "GB", "destinationUrl": "https://northlight.co/uk" },
    { "countryCode": "DE", "destinationUrl": "https://northlight.co/de" }
  ]
}`} />
        <H3>Device & OS targeting</H3>
        <P>Point mobile users to an app store and desktop users to the web app, or split by OS (iOS, Android, Windows, macOS, Linux). Perfect for deep links.</P>
        <PropTable rows={[
          { name: "androidRedirect", type: "string", desc: "Destination for Android devices (e.g. Play Store or deep link)." },
          { name: "iosRedirect", type: "string", desc: "Destination for iOS devices (e.g. App Store or universal link)." },
          { name: "macosRedirect", type: "string", desc: "Destination for macOS visitors." },
          { name: "windowsRedirect", type: "string", desc: "Destination for Windows visitors." },
        ]} />
      </Section>

      <Section id="ab-testing" eyebrow="Links" title="A/B testing & rotation">
        <P>Split traffic across multiple destinations to test which converts best, or distribute load evenly. <span className="text-[var(--text-200)]">(Pro plan and above.)</span></P>
        <H3>A/B testing</H3>
        <P>Assign weights (that sum to 100) across variants. TRIMS deterministically bucket-assigns visitors and reports conversion by variant.</P>
        <CodeBlock lang="bash" title="Enable A/B variants" code={`curl -X POST ${BASE_URL}/links/{id}/ab-variants \\
  -H "Authorization: Bearer $TRIMS_TOKEN" \\
  -d '{
    "enabled": true,
    "variants": [
      { "destination_url": "https://northlight.co/a", "weight": 50 },
      { "destination_url": "https://northlight.co/b", "weight": 50 }
    ]
  }'`} />
        <H3>Round-robin rotation</H3>
        <P>Rotation cycles visitors evenly across a list of URLs: useful for affiliate pools or load spreading.</P>
        <Callout type="warning" title="Weights must total 100">A/B variant weights are validated server-side and must sum to exactly 100, or the request is rejected with a 400.</Callout>
      </Section>

      <Section id="bulk" eyebrow="Links" title="Bulk creation & CSV import">
        <P>Create up to 100 links in one request with the array endpoint, or upload a CSV (both Pro and above). Each item takes the same fields as a single create.</P>
        <Endpoint method="POST" path="/links/bulk-create" />
        <CodeBlock lang="json" title="Bulk payload" code={`[
  { "url": "https://northlight.co/a", "customCode": "promo-a" },
  { "url": "https://northlight.co/b", "customCode": "promo-b" },
  { "url": "https://northlight.co/c", "customCode": "promo-c" }
]`} />
        <P>CSV import accepts a <Code>url</Code> column plus optional <Code>alias</Code>, <Code>title</Code>, and <Code>tags</Code> columns. Shared options (folder, tags, UTMs) can be applied to the whole batch.</P>
        <CodeBlock lang="csv" title="import.csv" code={`url,title,alias
https://northlight.co/1,Landing One,promo-1
https://northlight.co/2,Landing Two,promo-2`} />
      </Section>

      <Section id="qr-codes" eyebrow="Links" title="QR codes">
        <P>Every link can generate a dynamic QR code. Because the code encodes the short link (not the destination), you can change where it points <em>after</em> it&apos;s printed.</P>
        <ul className="space-y-2.5">
          <Li>Style the code with brand colors, rounded modules, and a center logo.</Li>
          <Li>Track scans as clicks: QR scans flow into the same analytics as web clicks.</Li>
          <Li>Export as PNG, SVG, or PDF, or bulk-export a whole campaign as a ZIP.</Li>
        </ul>
        <CodeBlock lang="bash" title="Fetch a link's QR (PNG)" code={`curl "${BASE_URL}/v1/qr?code={shortCode}" \\
  -H "Authorization: Bearer $TRIMS_TOKEN" --output qr.png`} />
      </Section>

      {/* Analytics */}
      <Section id="analytics-basics" eyebrow="Analytics" title="Analytics basics">
        <P>Every click is captured, enriched, and stored. Open any link to see its analytics, or view the workspace-wide dashboard for the full picture. Basic analytics are available on all plans; deeper reports require Pro.</P>
        <H3>What we capture per click</H3>
        <PropTable rows={[
          { name: "timestamp", type: "datetime", desc: "When the click occurred, to the millisecond." },
          { name: "country / city", type: "string", desc: "Geo-located from IP via a maintained MaxMind database." },
          { name: "device / os / browser", type: "string", desc: "Parsed from the user agent and client hints." },
          { name: "referrer", type: "string", desc: "Where the click came from (domain and full referrer)." },
          { name: "utm_*", type: "string", desc: "UTM parameters carried on the link." },
          { name: "bot / vpn", type: "boolean", desc: "Whether the click was flagged as automated or VPN traffic." },
        ]} />
        <H3>Reading a link's summary</H3>
        <Endpoint method="GET" path="/v1/analytics?alias={code}&period=30d" />
        <CodeBlock lang="json" title="Example response" code={`{
  "summary": {
    "total_clicks": 12483,
    "unique_visitors": 8121,
    "human_clicks": 11902,
    "bot_clicks": 581,
    "period_days": 30
  },
  "trends": { "daily_clicks": [ /* … */ ] },
  "demographics": { "countries": [ /* … */ ], "devices": [ /* … */ ], "browsers": [ /* … */ ], "os": [ /* … */ ] },
  "referrers": [ /* … */ ],
  "timestamp": "2026-03-02T12:04:11Z"
}`} />
        <P>Supported <Code>period</Code> values are <Code>24h</Code>, <Code>7d</Code>, <Code>30d</Code> (the default), <Code>90d</Code>, and <Code>12m</Code>, or pass <Code>days</Code> with any value from 1 to 365. Your plan caps how far back that reaches: 30 days on Free, 2 years on Pro.</P>
      </Section>

      <Section id="realtime" eyebrow="Analytics" title="Realtime stream">
        <P>The realtime feed shows clicks the instant they happen (city, link, and device) streamed over a live connection. It&apos;s the same pipeline that powers spike alerts.</P>
        <ul className="space-y-2.5">
          <Li>Live click ticker with geography and referrer.</Li>
          <Li>Active-visitor count updated every few seconds.</Li>
          <Li>Automatic spike detection with optional notifications.</Li>
        </ul>
        <Callout type="info" title="Under the hood">Realtime is delivered via a websocket channel scoped to your workspace. Clicks are also written to durable storage so historical reports stay accurate.</Callout>
      </Section>

      <Section id="advanced-analytics" eyebrow="Analytics" title="Funnels, cohorts & retention">
        <P>Advanced analytics turn raw clicks into decisions. <span className="text-[var(--text-200)]">(Pro plan and above.)</span></P>
        <H3>Funnels</H3>
        <P>Define an ordered sequence of steps (e.g. <em>click → lead → sale</em>) and see conversion and drop-off at each stage.</P>
        <H3>Cohorts & retention</H3>
        <P>Group visitors by the week they first clicked and watch how many return over time. The classic retention curve, applied to link engagement.</P>
        <H3>Breakdowns</H3>
        <P>Slice any metric by country, device, browser, referrer, or UTM. Compare campaigns side by side.</P>
        <Endpoint method="GET" path="/analytics/funnels?workspace={id}&period=30d" />
      </Section>

      <Section id="ml-insights" eyebrow="Analytics" title="ML insights">
        <P>TRIMS runs machine-learning models over your click data to surface what a human analyst would: automatically. <span className="text-[var(--text-200)]">(Pro plan and above.)</span></P>
        <PropTable rows={[
          { name: "Trend", type: "regression", desc: "Linear-regression trend over the period with a p-value so you know if it's statistically significant." },
          { name: "Forecast", type: "projection", desc: "N-period-ahead click forecast with a confidence band." },
          { name: "Anomalies", type: "EWMA z-score", desc: "Spike/dip detection that flags unusual traffic the moment it happens." },
          { name: "Segments", type: "k-means", desc: "Clusters visitors into power / casual / bot-risk groups from behavioral signals." },
          { name: "Peak windows", type: "pattern", desc: "The days and hours your audience is most active." },
          { name: "Dark social", type: "classifier", desc: "Estimates the share of 'direct' traffic that's really shared privately." },
        ]} />
        <CodeBlock lang="bash" title="Fetch ML features for a link" code={`curl "${BASE_URL}/analytics/ml/{code}?workspace={id}" \\
  -H "Authorization: Bearer $TRIMS_TOKEN"`} />
      </Section>

      {/* Revenue */}

      {/* Teams */}
      <Section id="workspaces" eyebrow="Teams" title="Workspaces">
        <P>Workspaces isolate everything (links, domains, analytics, members, and billing) for a brand or client. Agencies typically run one workspace per client; product teams run one per brand.</P>
        <ul className="space-y-2.5">
          <Li>Switch instantly with the workspace switcher (top-left).</Li>
          <Li>Each workspace has its own custom domains and API tokens.</Li>
          <Li>Plan limits (domains, members) apply per workspace.</Li>
        </ul>
      </Section>

      <Section id="roles" eyebrow="Teams" title="Roles & permissions">
        <P>Invite teammates and assign a role. Role-based access control is available on Pro and above.</P>
        <PropTable rows={[
          { name: "Owner", type: "role", desc: "Full control including billing and workspace deletion. Exactly one per workspace." },
          { name: "Admin", type: "role", desc: "Manage members, domains, tokens, and all links. Cannot delete the workspace." },
          { name: "Editor", type: "role", desc: "Create and manage links, QR codes, and view analytics." },
          { name: "Viewer", type: "role", desc: "Read-only access to links, dashboards, and reports." },
          { name: "Client", type: "role", desc: "Read-only access for a client you share a workspace with." },
        ]} />
        <Callout type="info" title="Audit log">Every privileged action (invites, role changes, deletions, token creation) is recorded in a timestamped, searchable audit log (Pro and above).</Callout>
      </Section>

      <Section id="white-label" eyebrow="Teams" title="White-label">
        <P>On Pro, make TRIMS disappear behind your brand. White-label workspaces get a custom dashboard domain, your logo and colors, and branded PDF/CSV reports your clients can read as a first-class asset.</P>
        <ul className="space-y-2.5">
          <Li>Custom dashboard domain (e.g. <Code>analytics.northlight.co</Code>).</Li>
          <Li>Logo, accent color, and favicon replacement.</Li>
          <Li>Branded, shareable public dashboards and exports.</Li>
        </ul>
      </Section>

      {/* Developers */}
      <Section id="api-auth" eyebrow="Developers" title="Authentication">
        <P>The TRIMS REST API uses bearer API keys. Create one under <Code>API Tokens</Code> in the Developers section of the sidebar (API access requires the Pro plan), choose the scopes it should carry, and copy the key. It starts with <Code>trims_</Code> and is shown only once. Send it in the <Code>Authorization</Code> header on every request.</P>
        <CodeBlock lang="bash" title="Authenticated request" code={`curl ${BASE_URL}/links?workspace=$TRIMS_WORKSPACE \\
  -H "Authorization: Bearer $TRIMS_API_KEY"`} />
        <PropTable rows={[
          { name: "Authorization", type: "header", required: true, desc: "Bearer trims_<key>. The key is bound to one workspace and carries a set of permission scopes." },
          { name: "Content-Type", type: "header", desc: "application/json for requests with a JSON body." },
          { name: "workspace", type: "query", desc: "The workspace id. Required on most read endpoints (e.g. GET /links?workspace=...)." },
        ]} />
        <Callout type="warning" title="Keep keys secret">Treat API keys like passwords. They are shown only once at creation. Never embed a live key in client-side code, a mobile app, or a public repo: call the API from your server only, and rotate immediately if a key leaks.</Callout>

        <H3 id="api-scopes">Scopes &amp; permissions</H3>
        <P>Every key carries one or more scopes. Scopes are <strong className="text-[var(--text-100)]">enforced on each request</strong>: a key that lacks the required scope gets a <Code>403</Code> naming the scope it needs, even if the key is otherwise valid. Grant a key the least privilege it needs.</P>
        <PropTable rows={[
          { name: "links.read", type: "scope", desc: "Read links and their metadata (GET on /links)." },
          { name: "links.write", type: "scope", desc: "Create, update, and delete links (POST/PATCH/DELETE on /links). Implies links.read." },
          { name: "analytics.read", type: "scope", desc: "Read analytics for links and workspaces (GET on /analytics/*)." },
          { name: "tags · domains · folders", type: "scope", desc: "tags.read, domains.read, folders.read, each with a matching .write." },
          { name: "full access", type: "scope", desc: "A token created with no scopes. Needed for anything without a scope of its own, such as team, billing and webhooks. Use sparingly." },
        ]} />
        <Callout type="tip" title="How enforcement resolves">
          A <em>write</em> (POST/PATCH/PUT/DELETE) requires the resource&apos;s <Code>.write</Code> scope; a <em>read</em> (GET) is satisfied by that resource&apos;s <Code>.read</Code> or <Code>.write</Code>. A full-access token passes everything, and is the only kind that reaches resources without a scope of their own.
        </Callout>
        <CodeBlock lang="json" title="403: insufficient scope" code={`{
  "error": "Insufficient permissions. Required scope: links.write",
  "code": "forbidden",
  "status": 403,
  "message": "Insufficient permissions. Required scope: links.write",
  "resolution": "Use an API key with the scope required by this endpoint."
}`} />
      </Section>

      <Section id="api-links" eyebrow="Developers" title="Links API">
        <P>Full CRUD over links. Every endpoint is scoped to the key&apos;s workspace. Reads need <Code>links.read</Code>; writes need <Code>links.write</Code>.</P>
        <Endpoint method="GET" path="/links?workspace={id}" />
        <Endpoint method="POST" path="/links" />
        <Endpoint method="PATCH" path="/links/{id}" />
        <Endpoint method="DELETE" path="/links/{id}" />
        <H3>List with filters</H3>
        <P>Filtering, sorting, and pagination are applied server-side across the whole workspace (not just the current page).</P>
        <CodeBlock lang="bash" title="List links" code={`curl "${BASE_URL}/links?workspace=$TRIMS_WORKSPACE&tags=campaign&search=q4&status=active&sort=clicks&order=desc&limit=50&offset=0" \\
  -H "Authorization: Bearer $TRIMS_API_KEY"`} />
        <PropTable rows={[
          { name: "workspace", type: "string", required: true, desc: "Workspace id to list links from." },
          { name: "search", type: "string", desc: "Full-text match on short code, title, or destination URL." },
          { name: "tags", type: "string", desc: "Comma-separated tag names to filter by (OR)." },
          { name: "domain", type: "string", desc: "Filter to a custom domain host (e.g. go.northlight.co) or its id." },
          { name: "folder", type: "string", desc: "Filter to a folder id." },
          { name: "status", type: "string", desc: "active · archived · expired." },
          { name: "sort / order", type: "string", desc: "sort: created_at · click_count · updated_at · title. order: asc · desc." },
          { name: "limit / offset", type: "integer", desc: "Pagination. limit max 500. The response includes the true filtered total." },
        ]} />
        <H3>Update a link</H3>
        <CodeBlock lang="python" title="Python" code={`import requests

requests.patch(
    "${BASE_URL}/links/{id}",
    headers={"Authorization": f"Bearer {api_key}"},
    json={"title": "Updated title", "tags": ["q4", "paid"]},
)`} />
      </Section>

      <Section id="api-analytics" eyebrow="Developers" title="Analytics API">
        <P>Pull the same data that powers the dashboard. Requires <Code>analytics.read</Code>. Advanced breakdowns (funnels, cohorts, ML) require the Pro plan.</P>
        <Endpoint method="GET" path="/analytics/{shortCode}?period=30d" />
        <Endpoint method="GET" path="/analytics/recent-clicks?alias={shortCode}&limit=20" />
        <CodeBlock lang="bash" title="Per-link summary" code={`curl "${BASE_URL}/analytics/q4-launch?period=30d" \\
  -H "Authorization: Bearer $TRIMS_API_KEY"`} />
        <PropTable rows={[
          { name: "period", type: "string", desc: "24h · 7d · 30d · 90d · 12m. Defaults to 30d." },
          { name: "days", type: "integer", desc: "1 to 365. Overrides period." },
          { name: "countries / devices / referrers / tags / domains / campaigns", type: "string", desc: "Comma-separated filters to narrow the result set." },
        ]} />
        <Callout type="tip" title="Realtime & breakdowns">The summary payload includes totals, unique visitors, a daily timeseries, and breakdowns by country, device, browser, OS, and referrer. The same shape the dashboard renders.</Callout>
      </Section>

      <Section id="webhooks" eyebrow="Developers" title="Webhooks">
        <P>Subscribe to events and TRIMS will POST a signed JSON payload to your endpoint whenever they occur. Manage webhooks under <Code>Webhooks</Code> in the Developers section of the sidebar, or with a full-access token. Webhooks require API access (Pro).</P>
        <Endpoint method="POST" path="/webhooks" />
        <PropTable rows={[
          { name: "url", type: "string", required: true, desc: "Your HTTPS endpoint that receives event payloads." },
          { name: "events", type: "string[]", required: true, desc: "Events to subscribe to (see list below)." },
          { name: "secret", type: "string", desc: "Used to sign payloads; verify the signature to confirm authenticity." },
        ]} />
        <H3>Available events</H3>
        <ul className="space-y-2.5">
          <Li><Code>link.created</Code>, <Code>link.updated</Code>, <Code>link.deleted</Code></Li>
        </ul>
        <P>Clicks are not sent as webhooks; read them from the analytics endpoints.</P>
        <CodeBlock lang="json" title="Example delivery" code={`{
  "id": "evt_2b9c6d1e",
  "workspaceId": "ws_4f1a",
  "timestamp": "2026-03-02T12:04:11Z",
  "data": {
    "link": "q4-launch",
    "destination": "https://example.com/summer",
    "shortCode": "q4-launch"
  }
}`} />
        <H3>Verifying signatures</H3>
        <P>Each delivery carries a <Code>Trims-Signature</Code> header of the form <Code>t=&lt;unix seconds&gt;,v1=&lt;hex&gt;</Code>. The <Code>v1</Code> value is an HMAC-SHA256, keyed with your webhook secret, of the timestamp, a dot, and the raw body. Recompute it, compare in constant time, and reject old timestamps so a captured delivery cannot be replayed.</P>
        <CodeBlock lang="javascript" title="Verify (Node.js)" code={`import crypto from "node:crypto";

function verify(rawBody, header, secret, toleranceSec = 300) {
  const parts = Object.fromEntries(header.split(",").map((p) => p.trim().split("=")));
  const t = Number(parts.t);
  if (!t || !parts.v1 || Math.abs(Date.now() / 1000 - t) > toleranceSec) return false;
  const expected = crypto
    .createHmac("sha256", secret)
    .update(\`\${t}.\${rawBody}\`)
    .digest("hex");
  return expected.length === parts.v1.length &&
    crypto.timingSafeEqual(Buffer.from(expected), Buffer.from(parts.v1));
}`} />
      </Section>

      <Section id="oauth" eyebrow="Developers" title="OAuth & scopes">
        <P>Building an app that acts on behalf of other TRIMS users? Use the OAuth 2.0 authorization-code flow instead of static tokens.</P>
        <Endpoint method="GET" path="/oauth/authorize" />
        <Endpoint method="POST" path="/oauth/token" />
        <ol className="my-4 space-y-2.5">
          {["Redirect the user to /oauth/authorize with your client_id, redirect_uri, and requested scopes.",
            "The user approves; TRIMS redirects back with a short-lived authorization code.",
            "Exchange the code at /oauth/token for an access token (and refresh token).",
            "Call the API with the access token; refresh it when it expires."].map((s, i) => (
            <li key={i} className="flex gap-3 text-[15px] leading-[1.7] text-[var(--brand-soft)]"><span className="flex h-6 w-6 shrink-0 items-center justify-center rounded-full bg-[var(--brand-subtle)] text-[12px] font-bold text-[var(--brand-soft)]">{i + 1}</span>{s}</li>
          ))}
        </ol>
      </Section>

      <Section id="rate-limits" eyebrow="Developers" title="Rate limits & errors">
        <H3>Rate limits</H3>
        <P>
          Two limits apply together, and both are counted per workspace across all of its
          tokens: a per-minute rate that bounds bursts, and a monthly request quota that is
          the actual ceiling for the billing period. Minting extra tokens does not raise
          either one.
        </P>
        <PropTable rows={[
          { name: "Free", type: "—", desc: "API access is not included. A workspace that downgrades keeps a reduced allowance so existing integrations degrade rather than break." },
          { name: "Pro", type: "600 / min · 100,000 / month", desc: "Per workspace, across all tokens." },
          { name: "Business", type: "1,500 / min · 500,000 / month", desc: "Per workspace, across all tokens." },
          { name: "Premium", type: "3,000 / min · 2,000,000 / month", desc: "Per workspace. Higher ceilings and dedicated capacity are negotiated." },
        ]} />
        <P>
          Every response carries your current position, so you never have to guess:
          <Code>X-RateLimit-Limit</Code>, <Code>X-RateLimit-Remaining</Code> and{" "}
          <Code>X-RateLimit-Reset</Code> describe the per-minute window, and{" "}
          <Code>X-RateLimit-Quota-Limit</Code>, <Code>X-RateLimit-Quota-Remaining</Code> and{" "}
          <Code>X-RateLimit-Quota-Reset</Code> describe the month. Once you pass 80% of the
          monthly quota, <Code>X-RateLimit-Quota-Warning</Code> appears: watch for it and
          slow down rather than waiting to be cut off.
        </P>
        <P>
          Exceeding either limit returns <Code>429</Code>, but they are not the same
          condition and should not be handled the same way. A burst rejection carries{" "}
          <Code>code: &quot;rate_limit_exceeded&quot;</Code> and a small{" "}
          <Code>Retry-After</Code>, so backing off works. An exhausted monthly quota carries{" "}
          <Code>code: &quot;quota_exceeded&quot;</Code> and a <Code>resetsAt</Code> timestamp
          that may be days away: retrying will not help, and the plan needs raising.
          Requests refused by either limit do not consume monthly quota.
        </P>
        <H3>Link-creation ceilings</H3>
        <P>
          Separately from the API limits above, link <em>creation</em> is capped per hour and
          per day. These are anti-abuse ceilings, not quotas on how many links you may own:
          the total number of links stays unlimited on every plan, and{" "}
          <strong>redirects are never metered, throttled, or stopped</strong>: a link that
          exists always resolves.
        </P>
        <PropTable rows={[
          { name: "Anonymous (no account)", type: "10 / day per browser", desc: "The public shortener on the homepage. The counter is shown live as you use it. Signing up removes it." },
          { name: "Free", type: "100 / hour · 500 / day", desc: "Far above any manual workflow; sized to stop scripted bulk creation." },
          { name: "Pro", type: "1,000 / hour · 10,000 / day", desc: "Comfortably above a large CSV import or bulk run." },
          { name: "Business", type: "2,500 / hour · 25,000 / day", desc: "Per account." },
          { name: "Premium", type: "5,000 / hour · 50,000 / day", desc: "Per account. Raise on request." },
        ]} />
        <P>
          Exceeding one returns <Code>429</Code> with{" "}
          <Code>code: &quot;link_quota_exceeded&quot;</Code>, the window that tripped
          (<Code>window: &quot;hour&quot;</Code> or <Code>&quot;day&quot;</Code>),{" "}
          <Code>limit</Code>, <Code>used</Code>, <Code>remaining</Code>, a{" "}
          <Code>resetAt</Code> timestamp and a <Code>Retry-After</Code> header, so a client
          can say exactly when creation resumes instead of guessing. Read the current position
          at any time from <Code>GET /api/shorten/quota</Code>.
        </P>
        <H3>Error format</H3>
        <P>Errors return the appropriate HTTP status and a JSON body. Plan-gated features return <Code>403</Code> with a machine-readable code.</P>
        <CodeBlock lang="json" title="Upgrade-required error" code={`{
  "error": "Advanced analytics require the Pro plan.",
  "code": "upgrade_required",
  "feature": "advanced_analytics",
  "requiredPlan": "pro"
}`} />
        <PropTable rows={[
          { name: "400", type: "Bad Request", desc: "Malformed input or validation failure." },
          { name: "401", type: "Unauthorized", desc: "Missing or invalid token." },
          { name: "403", type: "Forbidden", desc: "Valid key but insufficient scope (insufficient_scope) or plan (upgrade_required)." },
          { name: "404", type: "Not Found", desc: "Resource doesn't exist or isn't in your workspace." },
          { name: "409", type: "Conflict", desc: "Duplicate alias or domain." },
          { name: "429", type: "Too Many Requests", desc: "Rate limit exceeded; retry after the given delay." },
        ]} />
      </Section>

      <Section id="sdks" eyebrow="Developers" title="Using the API from your stack">
        {/* `npm install @trims/sdk` and `pip install trims` were documented here.
            Neither package is published, so the very first command in the developer
            path failed. The worst possible place to lose a technical evaluator.
            The API is plain REST with a Bearer token, which needs no SDK. */}
        <Callout type="info" title="No SDK needed">
          There is no first-party SDK yet. The API is plain REST with a Bearer token, so any HTTP
          client works. The examples below use <Code>fetch</Code> and <Code>curl</Code>, and the
          full spec is served at <Code>/api/v1/openapi.json</Code> if you would rather generate a
          client.
        </Callout>
        <P>Creating a link with nothing but <Code>fetch</Code>:</P>
        <CodeBlock lang="javascript" title="TypeScript" code={`const res = await fetch("${BASE_URL}/v1/links", {
  method: "POST",
  headers: {
    Authorization: \`Bearer \${process.env.TRIMS_TOKEN}\`,
    "Content-Type": "application/json",
  },
  body: JSON.stringify({ url: "https://northlight.co/launch", customCode: "launch" }),
});
const link = await res.json();
console.log(link.shortUrl);`} />
        <CodeBlock lang="bash" title="Generate a client from the spec" code={`npx openapi-typescript ${BASE_URL}/v1/openapi.json -o trims.d.ts`} />
      </Section>

      {/* Platform */}
      <Section id="integrations" eyebrow="Platform" title="Integrations">
        <Callout type="warning" title="Not available yet">
          One-click integrations are still in development, so there is nothing to install from the
          dashboard today. The catalogue below is the roadmap. To connect TRIMS to another system
          right now, use the <Code>REST API</Code> or <Code>outbound webhooks</Code>: both are live.
        </Callout>
        <P>These are the integrations we plan to ship:</P>
        <div className="my-5 grid grid-cols-2 gap-3 sm:grid-cols-3">
          {["Slack", "Zapier", "Make", "Segment", "Shopify", "HubSpot", "Stripe", "Discord", "Bitly import", "AppsFlyer", "Google", "Meta"].map((name) => (
            <div key={name} className="flex items-center gap-2.5 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-3.5 py-3 text-[14px] font-medium text-[var(--text-200)]">
              <span className="h-2 w-2 rounded-full bg-[var(--brand)]" /> {name}
            </div>
          ))}
        </div>
        <ul className="space-y-2.5">
          <Li><strong className="text-[var(--text-100)]">Slack</strong>: get spike alerts and daily digests; shorten links with a slash command.</Li>
          <Li><strong className="text-[var(--text-100)]">Zapier / Make</strong>: trigger workflows on any TRIMS event, no code required.</Li>
          <Li><strong className="text-[var(--text-100)]">Shopify / Stripe</strong>: native automatic order and sale integration is upcoming.</Li>
          <Li><strong className="text-[var(--text-100)]">Bitly import</strong>: migrate your existing links and history in one click.</Li>
        </ul>
      </Section>

      <Section id="security" eyebrow="Platform" title="Security">
        <P>Security is built in, not bolted on.</P>
        <ul className="space-y-2.5">
          <Li><strong className="text-[var(--text-100)]">2FA (TOTP)</strong>: protect accounts with authenticator-app two-factor and recovery codes.</Li>
          <Li><strong className="text-[var(--text-100)]">Encryption</strong>: TLS 1.3 in transit, AES-256 at rest for sensitive fields.</Li>
          <Li><strong className="text-[var(--text-100)]">Automatic SSL</strong>: every custom domain gets a managed certificate.</Li>
          <Li><strong className="text-[var(--text-100)]">Bot &amp; VPN detection</strong>: filter automated traffic so your metrics stay honest.</Li>
          <Li><strong className="text-[var(--text-100)]">Malware scanning</strong>: destinations are checked so your brand never fronts a bad link.</Li>
          <Li><strong className="text-[var(--text-100)]">Audit logs</strong> (Pro): a record of who changed what, and when.</Li>
        </ul>
        <Callout type="warning" title="Report a vulnerability">Found a security issue? Email <Code>info@trims.app</Code>. Please do not open a public issue for undisclosed vulnerabilities.</Callout>
      </Section>

      <Section id="billing" eyebrow="Platform" title="Billing & plans">
        <P>Four tiers. Free includes unlimited links and unlimited tracked clicks with 30 days of history; paid plans add depth, longer retention, more domains and team features. Prices below are per month, billed annually.</P>
        <div className="my-6 overflow-hidden rounded-xl border border-[var(--border-subtle)]">
          <table className="w-full border-collapse text-left text-[13.5px]">
            <thead className="bg-[var(--bg-elevated)]">
              <tr className="text-[12px] uppercase tracking-wider text-[var(--text-300)]">
                <th className="px-4 py-2.5 font-semibold">Plan</th>
                <th className="px-4 py-2.5 font-semibold">Price</th>
                <th className="px-4 py-2.5 font-semibold">Highlights</th>
              </tr>
            </thead>
            <tbody className="text-[var(--text-200)]">
              {[
                ["Free", "$0", "Unlimited links & clicks · 1 domain · aliases & QR · 30-day history"],
                ["Pro", "$15", "Every feature unlocked (early access) · fair limits · 2-year history"],
                ["Business", "Upcoming", "Higher limits for teams & agencies · 25 domains · 20 members"],
                ["Premium", "Upcoming", "Unlimited scale · white-label · audit logs · retention controls"],
              ].map(([plan, price, hi]) => (
                <tr key={plan} className="border-t border-[var(--border-subtle)] align-top">
                  <td className="px-4 py-3 font-semibold text-[var(--text-100)]">{plan}</td>
                  <td className="px-4 py-3 font-mono text-[var(--brand-soft)]">{price}{price.startsWith("$") && <span className="text-[var(--text-300)]">/mo</span>}</td>
                  <td className="px-4 py-3">{hi}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        <P>See the full comparison on the <Link href="/pricing" className="font-semibold text-[var(--brand-soft)] hover:underline">pricing page</Link>. Upgrade or downgrade at any time. Your links keep redirecting on every plan, including after a downgrade.</P>
        <Callout type="info" title="Hitting a paywall?">When a request needs a higher plan, the API returns a <Code>403</Code> with <Code>code: upgrade_required</Code> and the app opens the plan picker automatically.</Callout>
      </Section>

      <Section id="faq" eyebrow="Platform" title="Frequently asked questions">
        <div className="space-y-3">
          {[
            { q: "Is there really no click limit on the free plan?", a: "Correct, Free includes unlimited short links and unlimited tracked clicks, with 30 days of analytics history. Redirects are never metered or throttled, on any plan. Paid plans add deeper reporting, longer history, more domains, and team features." },
            { q: "Can I use my own domain?", a: "Yes. Every plan includes at least one custom domain (Free: 1, Pro: 5, Business: 25, Premium: unlimited). Add a CNAME and SSL is provisioned automatically." },
            { q: "What happens to my links if I downgrade?", a: "Your links keep redirecting. Features above your new plan become read-only, and you'll be prompted to upgrade if you try to use them again." },
            { q: "Do you offer an API on every plan?", a: "The REST API and webhooks are available on Pro and above. Free focuses on the core link + analytics experience." },
            // The old answer promised a "weekly-refreshed" database, a cadence
            // nothing in the codebase guarantees, and rated itself against two
            // competitors. This describes the actual accuracy characteristics.
            { q: "How accurate is geo and device data?", a: "Country comes from a MaxMind GeoIP2 database and is reliable at country level for most traffic. City is a rough distribution rather than a precise count, and VPN traffic resolves to its exit node, which we flag rather than hide." },
            { q: "Can I bring links across from another shortener?", a: "Yes, via CSV import: export your links, then upload a CSV with url, alias, title and tags columns. A one-click Bitly importer is on the roadmap but is not built yet. The CSV route is what exists today." },
          ].map((f, i) => (
            <details key={i} className="group rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-4 open:bg-[var(--bg-elevated)]">
              <summary className="flex cursor-pointer list-none items-center justify-between py-4 text-[15px] font-medium text-[var(--text-100)]">
                {f.q}
                <IconChevronRight className="h-4 w-4 shrink-0 text-[var(--text-300)] transition-transform group-open:rotate-90" />
              </summary>
              <p className="pb-4 text-[14.5px] leading-relaxed text-[var(--text-200)]">{f.a}</p>
            </details>
          ))}
        </div>
      </Section>

      <Section id="glossary" eyebrow="Platform" title="Glossary">
        <PropTable rows={[
          { name: "Short code / alias", type: "term", desc: "The part after the domain that identifies a link (e.g. the 'q4-launch' in go.northlight.co/q4-launch)." },
          { name: "Destination URL", type: "term", desc: "The long URL a short link redirects to." },
          { name: "Click", type: "term", desc: "A single resolved visit to a short link (web or QR scan), after bot filtering." },
          { name: "Unique visitor", type: "term", desc: "A distinct person, de-duplicated within the reporting window." },
          { name: "Cloaking", type: "term", desc: "Keeping the branded short URL in the address bar after redirect." },
          { name: "Dark social", type: "term", desc: "Sharing that happens privately (DMs, email) and shows up as direct traffic." },
        ]} />
      </Section>

      <Section id="support" eyebrow="Platform" title="Support">
        <P>We&apos;re here to help.</P>
        <div className="my-5 grid gap-3 sm:grid-cols-2">
          <a href="mailto:info@trims.app" className="flex items-center justify-between rounded-2xl border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4 transition-colors hover:border-[var(--border-strong)]">
            <div><div className="text-[15px] font-semibold text-[var(--text-100)]" style={serif}>Email support</div><div className="mt-0.5 text-[13px] text-[var(--text-200)]">info@trims.app</div></div>
            <IconArrowUpRight className="h-4 w-4 text-[var(--text-300)]" />
          </a>
          {/* Was a "Community" card linking to github.com itself: there is no public
              TRIMS repository or forum, so it opened GitHub's home page. */}
          <Link href="/contact" className="flex items-center justify-between rounded-2xl border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4 transition-colors hover:border-[var(--border-strong)]">
            <div><div className="text-[15px] font-semibold text-[var(--text-100)]" style={serif}>Contact form</div><div className="mt-0.5 text-[13px] text-[var(--text-200)]">Questions, feedback and bug reports</div></div>
            <IconArrowUpRight className="h-4 w-4 text-[var(--text-300)]" aria-hidden />
          </Link>
        </div>
        {/* Free said "community support", but there is no forum or public repository
            (see the card note above). Everyone can email; paid plans are answered first. */}
        <P>Every plan can reach us by email. Pro and Business include priority email support, and Premium (upcoming) adds a dedicated success manager.</P>

        {/* Next steps CTA */}
        <div className="mt-10 rounded-2xl border border-[var(--brand-border)] bg-gradient-to-br from-[var(--bg-elevated)] to-[var(--bg-elevated)] p-7 text-center">
          <div className="mx-auto mb-4 flex h-12 w-12 items-center justify-center rounded-2xl bg-[var(--brand-subtle)]"><IconSparkles className="h-6 w-6 text-[var(--brand-soft)]" /></div>
          <h3 style={{ ...serif, fontWeight: 700, fontSize: "24px" }}>Ready to build?</h3>
          <p className="mx-auto mt-2 max-w-md text-[15px] text-[var(--text-200)]">Create a free account, grab a token, and ship your first tracked link in minutes.</p>
          <div className="mt-5 flex flex-wrap justify-center gap-3">
            <Link href="/signup" className="inline-flex items-center gap-1.5 rounded-xl bg-[var(--brand)] px-5 py-2.5 text-sm font-semibold text-[var(--brand-ink)] transition-colors hover:bg-[var(--brand-hover)]">Start free <IconArrowRight className="h-4 w-4" /></Link>
            <Link href="/" className="inline-flex items-center gap-1.5 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-5 py-2.5 text-sm font-semibold text-[var(--text-100)] transition-colors hover:bg-[var(--bg-overlay)]">Back to home</Link>
          </div>
        </div>
      </Section>
    </div>
  );
}
