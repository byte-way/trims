"use client";

import React, { useState, useEffect, useRef } from "react";
import Link from "next/link";
import { LogoMark } from "@/components/brand/logo";
import {
  IconArrowRight, IconArrowUpRight, IconBook, IconCheck, IconCode,
  IconCopy, IconInfoCircle, IconMenu2, IconSearch, IconShieldLock, IconTerminal2,
  IconAlertTriangle, IconBulb, IconX, IconKey,
  IconSparkles, IconFileText,
} from "@tabler/icons-react";
import { CodeBlock, Callout, PropTable, Endpoint, Section, P, H3, Code, Li } from "@/components/docs/primitives";
import { PUBLIC_API_BASE } from "@/lib/backend";

// TRIMS API Reference: the complete rest API surface (/api/v1/*).
// Accurate to the backend: Bearer trims_ tokens, scoped, same-host base URL.

const serif = { fontFamily: "var(--font-jakarta), ui-sans-serif, system-ui" } as const;
const grotesk = { fontFamily: "var(--font-jakarta), ui-sans-serif, system-ui" } as const;

// Token references, not literals: see the note on the same object in
// src/app/docs/page.tsx. These colours are consumed inside inline style objects,
// which is why this page and /docs both stayed dark while everything else moved:
// no className sweep can see them.
const C = {
  bg: "var(--bg-base)", card: "var(--bg-overlay)", line: "var(--border-subtle)", ink: "var(--text-100)", ink2: "var(--text-200)",
  ink3: "var(--text-300)", brand: "var(--brand)", brandD: "var(--brand-hover)", mint: "var(--success)", coral: "var(--danger)",
  amber: "var(--warning)", sky: "rgb(var(--accent-rgb))", brandSoft: "var(--brand-soft)",
};

// Public API base (same host as the app, versioned under /api/v1).
const BASE = PUBLIC_API_BASE;

type NavItem = { id: string; label: string };
type NavGroup = { label: string; icon: React.ComponentType<{ className?: string }>; items: NavItem[] };

const NAV: NavGroup[] = [
  { label: "Overview", icon: IconBook, items: [
    { id: "introduction", label: "Introduction" },
    { id: "base-url", label: "Base URL & versioning" },
    { id: "authentication", label: "Authentication" },
    { id: "scopes", label: "Scopes" },
    { id: "rate-limits", label: "Rate limits" },
    { id: "errors", label: "Errors" },
    { id: "pagination", label: "Pagination" },
    { id: "openapi", label: "OpenAPI spec" },
  ]},
  { label: "Resources", icon: IconCode, items: [
    { id: "links", label: "Links" },
    { id: "tags", label: "Tags" },
    { id: "domains", label: "Domains" },
    { id: "folders", label: "Folders" },
    { id: "analytics", label: "Analytics" },
    { id: "track", label: "Conversion tracking" },
    { id: "qr", label: "QR codes" },
  ]},
  { label: "Advanced", icon: IconShieldLock, items: [
    { id: "oauth", label: "OAuth 2.0" },
    { id: "webhooks", label: "Webhooks" },
    { id: "sdks", label: "SDKs & tooling" },
    { id: "changelog", label: "Changelog" },
    { id: "support", label: "Support" },
  ]},
];

// Page shell

export default function ApiReferencePage() {
  const [active, setActive] = useState("introduction");
  const [mobileNav, setMobileNav] = useState(false);
  const [query, setQuery] = useState("");

  useEffect(() => {
    const ids = NAV.flatMap((g) => g.items.map((i) => i.id));
    const obs = new IntersectionObserver(
      (entries) => { const v = entries.filter((e) => e.isIntersecting).sort((a, b) => a.boundingClientRect.top - b.boundingClientRect.top); if (v[0]) setActive(v[0].target.id); },
      { rootMargin: "-80px 0px -70% 0px", threshold: 0 }
    );
    ids.forEach((id) => { const el = document.getElementById(id); if (el) obs.observe(el); });
    return () => obs.disconnect();
  }, []);

  // Escape closes the phone drawer and focus goes back to the button that opened it.
  const navButton = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!mobileNav) return;
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") { setMobileNav(false); navButton.current?.focus(); } };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [mobileNav]);

  const go = (id: string) => { document.getElementById(id)?.scrollIntoView({ behavior: "smooth", block: "start" }); setMobileNav(false); };
  const filteredNav = query.trim()
    ? NAV.map((g) => ({ ...g, items: g.items.filter((i) => i.label.toLowerCase().includes(query.toLowerCase())) })).filter((g) => g.items.length)
    : NAV;

  const SidebarInner = (
    <nav className="space-y-6">
      <div className="relative">
        <IconSearch className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-[var(--text-300)]" />
        <input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Search API…" aria-label="Search the API reference" className="w-full rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-elevated)] py-2 pl-9 pr-3 text-[13px] text-[var(--text-100)] placeholder:text-[var(--text-400)] focus:border-[var(--brand)] focus:outline-none focus:ring-2 focus:ring-[rgba(var(--brand-rgb),0.15)]" style={grotesk} />
      </div>
      {filteredNav.length === 0 && (
        <p role="status" className="px-1 text-[12.5px] leading-relaxed text-[var(--text-300)]">Nothing matched “{query.trim()}”. Try a resource name such as links, tags or webhooks.</p>
      )}
      {filteredNav.map((group) => {
        const Icon = group.icon;
        return (
          <div key={group.label}>
            <div className="mb-2 flex items-center gap-2 px-1 text-[12px] font-semibold uppercase tracking-[0.14em] text-[var(--text-300)]"><Icon className="h-3.5 w-3.5" /> {group.label}</div>
            <ul className="space-y-0.5">
              {group.items.map((item) => (
                <li key={item.id}>
                  <button onClick={() => go(item.id)} className={`flex w-full items-center gap-2 rounded-lg px-3 py-1.5 text-left text-[13.5px] transition-colors ${active === item.id ? "bg-[var(--brand-subtle)] font-medium text-[var(--text-100)]" : "text-[var(--text-200)] hover:bg-[rgba(var(--wash-rgb),0.04)] hover:text-[var(--text-100)]"}`}>
                    <span className={`h-1.5 w-1.5 shrink-0 rounded-full transition-colors ${active === item.id ? "bg-[var(--brand)]" : "bg-transparent"}`} />{item.label}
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

      <header className="sticky top-0 z-50 border-b border-[var(--border-subtle)] bg-[rgba(var(--bg-base-rgb),0.85)] backdrop-blur-xl">
        <div className="mx-auto flex h-16 max-w-[1400px] items-center justify-between gap-4 px-4 sm:px-6">
          <div className="flex items-center gap-3">
            <button ref={navButton} type="button" onClick={() => setMobileNav(true)} aria-label="Open navigation" aria-expanded={mobileNav} className="flex h-9 w-9 items-center justify-center rounded-lg border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.03)] lg:hidden"><IconMenu2 className="h-5 w-5" aria-hidden /></button>
            <Link href="/" className="flex items-center gap-2.5">
              <LogoMark size={30} decorative />
              <span className="text-[19px] tracking-[-0.03em]" style={{ ...serif, fontWeight: 700 }}>TRIMS</span>
              <span className="hidden rounded-md border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.06)] px-1.5 py-0.5 text-[11px] font-semibold tracking-wider text-[var(--text-300)] sm:inline">API</span>
            </Link>
          </div>
          <div className="flex items-center gap-2">
            <Link href="/docs" className="hidden items-center gap-1.5 rounded-lg px-3 py-2 text-[13.5px] font-medium text-[var(--text-200)] transition-colors hover:text-[var(--text-100)] sm:flex"><IconBook className="h-4 w-4" /> Docs</Link>
            <Link href="/pricing" className="hidden rounded-lg px-3 py-2 text-[13.5px] font-medium text-[var(--text-200)] transition-colors hover:text-[var(--text-100)] sm:block">Pricing</Link>
            <Link href="/signup" className="inline-flex items-center gap-1.5 rounded-xl bg-[var(--brand)] px-4 py-2 text-[13.5px] font-semibold text-[var(--brand-ink)] transition-colors hover:bg-[var(--brand-hover)]">Get a token <IconArrowRight className="h-4 w-4" /></Link>
          </div>
        </div>
      </header>

      {mobileNav && (
        <div className="fixed inset-0 z-[60] lg:hidden">
          <div className="absolute inset-0 bg-black/60 backdrop-blur-sm" onClick={() => setMobileNav(false)} />
          <div role="dialog" aria-modal="true" aria-label="API reference navigation" className="absolute left-0 top-0 h-full w-[300px] max-w-[85%] overflow-y-auto border-r border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-5">
            <div className="mb-5 flex items-center justify-between"><span className="text-[13px] font-semibold uppercase tracking-widest text-[var(--text-300)]">API Reference</span><button type="button" autoFocus onClick={() => { setMobileNav(false); navButton.current?.focus(); }} aria-label="Close navigation" className="flex h-8 w-8 items-center justify-center rounded-lg border border-[var(--border-subtle)]"><IconX className="h-4 w-4" aria-hidden /></button></div>
            {SidebarInner}
          </div>
        </div>
      )}

      <div className="relative z-10 mx-auto flex max-w-[1400px] gap-10 px-4 sm:px-6">
        <aside className="sticky top-16 hidden max-h-[calc(100vh-4rem)] w-[280px] shrink-0 overflow-y-auto overscroll-contain py-8 pr-2 lg:block">{SidebarInner}</aside>
        <main className="min-w-0 flex-1 py-10 lg:py-14"><div className="mx-auto max-w-3xl"><ApiContent go={go} /></div></main>
      </div>
    </div>
  );
}

// Content

function ApiContent({ go }: { go: (id: string) => void }) {
  return (
    <div className="space-y-14">
      {/* Hero */}
      <div>
        <div className="mb-4 inline-flex items-center gap-2 rounded-full border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.05)] px-3 py-1.5 text-[12px] font-semibold text-[var(--text-200)]"><IconCode className="h-3.5 w-3.5 text-[var(--text-100)]" /> REST API · v1</div>
        <h1 style={{ ...serif, fontWeight: 700, fontSize: "clamp(38px, 6vw, 60px)", letterSpacing: "-0.025em", lineHeight: 1.02 }}>
          The TRIMS<br /><span className="text-[var(--text-100)]">API Reference</span>.
        </h1>
        <p className="mt-5 max-w-2xl text-[17px] leading-relaxed text-[var(--text-200)]">
          A predictable, resource-oriented REST API. JSON everywhere, bearer-token auth with granular scopes,
          and a machine-readable OpenAPI spec. Everything below maps one-to-one to a live endpoint under
          <Code>/api/v1</Code>.
        </p>
        <div className="mt-7 flex flex-wrap gap-3">
          <button onClick={() => go("authentication")} className="inline-flex items-center gap-1.5 rounded-xl bg-[var(--brand)] px-5 py-2.5 text-sm font-semibold text-[var(--brand-ink)] transition-colors hover:bg-[var(--brand-hover)]"><IconKey className="h-4 w-4" /> Authenticate</button>
          <button onClick={() => go("links")} className="inline-flex items-center gap-1.5 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-5 py-2.5 text-sm font-semibold text-[var(--text-100)] transition-colors hover:bg-[var(--bg-overlay)]"><IconTerminal2 className="h-4 w-4" /> Jump to endpoints</button>
        </div>
      </div>

      <Section id="introduction" eyebrow="Overview" title="Introduction">
        <P>The TRIMS API lets you manage links, pull analytics, and generate QR codes programmatically. It follows REST conventions: resource-based URLs, standard HTTP verbs, JSON request and response bodies, and conventional status codes.</P>
        <ul className="space-y-2.5">
          <Li>All requests must be made over HTTPS.</Li>
          <Li>All requests are authenticated with a workspace-scoped bearer token.</Li>
          <Li>All responses are JSON, except binary endpoints like QR image export.</Li>
          <Li>Every request made with a token is logged on our side.</Li>
        </ul>
        <Callout type="info" title="Availability">The developer API (tokens and webhooks) is available on the <button className="font-semibold text-[var(--brand-soft)] hover:underline" onClick={() => go("scopes")}>Pro plan and above</button>. Free plans use the dashboard.</Callout>
      </Section>

      <Section id="base-url" eyebrow="Overview" title="Base URL & versioning">
        <P>All public API endpoints live under a single versioned base path on your TRIMS host:</P>
        <CodeBlock lang="text" title="Base URL" code={BASE} />
        <P>The version is pinned in the path (<Code>/v1</Code>). Backwards-incompatible changes ship under a new version; additive changes (new fields, new endpoints) may arrive within <Code>v1</Code>, so write clients that ignore unknown fields.</P>
        <Callout type="tip" title="Custom domains">API calls always go to <Code>api.trims.app</Code>, including calls about links on your own domains.</Callout>
      </Section>

      <Section id="authentication" eyebrow="Overview" title="Authentication">
        <P>Authenticate every request with a bearer token in the <Code>Authorization</Code> header. Create tokens in the dashboard under <Code>API Tokens</Code>, in the Developers section of the sidebar. You choose the workspace and the scopes each token carries.</P>
        <CodeBlock lang="bash" title="Authorization header" code={`Authorization: Bearer trims_9f8a7b6c5d4e3f2a1b0c8d7e6f5a4b3c`} />
        <PropTable rows={[
          { name: "Authorization", type: "header", required: true, desc: "Bearer <token>. Tokens begin with the trims_ prefix and are bound to one workspace." },
          { name: "Content-Type", type: "header", desc: "application/json for POST/PATCH requests carrying a body." },
        ]} />
        <P>A token resolves to its workspace automatically. You never pass a workspace id. Requests with a missing, malformed, or revoked token return <Code>401</Code>; a valid token lacking the required scope returns <Code>403</Code>.</P>
        <CodeBlock lang="bash" title="Verify your token" code={`curl ${BASE}/links \\
  -H "Authorization: Bearer $TRIMS_TOKEN"`} />
        <Callout type="warning" title="Keep tokens server-side">Tokens are shown only once at creation and grant full scope-level access to a workspace. Never embed a live token in browser or mobile code. Rotate immediately if one leaks.</Callout>
      </Section>

      <Section id="scopes" eyebrow="Overview" title="Scopes">
        <P>Tokens are least-privilege by design. Each endpoint requires a specific scope; grant a token only the scopes its integration needs.</P>
        <PropTable rows={[
          { name: "links.read", type: "scope", desc: "List and read links; generate QR codes." },
          { name: "links.write", type: "scope", desc: "Create, update, and delete links." },
          { name: "tags.read", type: "scope", desc: "Read workspace tags." },
          { name: "domains.read", type: "scope", desc: "Read verified custom domains." },
          { name: "folders.read", type: "scope", desc: "Read folders." },
          { name: "analytics.read", type: "scope", desc: "Read analytics summaries and breakdowns." },
        ]} />
        <Callout type="info" title="Insufficient scope">Calling an endpoint without its scope returns <Code>403</Code> with <Code>{`{"error":"Insufficient permissions. Required scope: <scope>"}`}</Code>.</Callout>
      </Section>

      <Section id="rate-limits" eyebrow="Overview" title="Rate limits">
        {/* Same figures as internal/saas/service.go enforces and as the rate-limit table in /docs.
            The monthly quota is the real ceiling. */}
        <P>Two limits apply per workspace, across all of its tokens: a per-minute rate and a monthly request quota. Exceeding either returns <Code>429</Code> with a <Code>Retry-After</Code> header (in seconds) and a <Code>code</Code> saying which one you hit.</P>
        <PropTable rows={[
          { name: "Pro", type: "600 / min · 100,000 / month", desc: "Standard developer throughput." },
          { name: "Business", type: "1,500 / min · 500,000 / month", desc: "For higher-volume automation (upcoming)." },
          { name: "Premium", type: "3,000 / min · 2,000,000 / month", desc: "Higher ceilings are negotiated (upcoming)." },
        ]} />
        <CodeBlock lang="text" title="429 response" code={`HTTP/1.1 429 Too Many Requests
Retry-After: 12
Content-Type: application/json

{
  "error": "Too many requests. Slow down and retry shortly.",
  "code": "rate_limit_exceeded",
  "retryAfter": 12,
  "limit": 600
}`} />
        <P>A spent monthly quota answers with <Code>code: &quot;quota_exceeded&quot;</Code> and a <Code>resetsAt</Code> timestamp instead. Retrying will not help until then.</P>
        <Callout type="tip" title="Be a good client">Batch where possible, cache reads, and honor <Code>Retry-After</Code> with exponential backoff rather than tight retry loops.</Callout>
      </Section>

      <Section id="errors" eyebrow="Overview" title="Errors">
        <P>TRIMS uses conventional HTTP status codes. <Code>2xx</Code> means success, <Code>4xx</Code> indicates a client problem (the JSON body explains it), and <Code>5xx</Code> indicates a server error.</P>
        <PropTable rows={[
          { name: "200 / 201", type: "Success", desc: "The request succeeded (201 for resource creation)." },
          { name: "400", type: "Bad Request", desc: "Malformed JSON or failed validation." },
          { name: "401", type: "Unauthorized", desc: "Missing, malformed, or revoked token." },
          { name: "403", type: "Forbidden", desc: "Valid token, but missing scope or an upgrade-required plan gate." },
          { name: "404", type: "Not Found", desc: "Resource doesn't exist or isn't in your workspace." },
          { name: "409", type: "Conflict", desc: "Duplicate alias or domain." },
          { name: "429", type: "Too Many Requests", desc: "Rate limit exceeded; retry after the given delay." },
          { name: "500", type: "Server Error", desc: "Something went wrong on our end: safe to retry." },
        ]} />
        <H3>Plan-gated errors</H3>
        <P>When an endpoint needs a higher plan, the response is a structured <Code>403</Code> your client can detect programmatically:</P>
        <CodeBlock lang="json" title="upgrade_required" code={`{
  "error": "Advanced analytics require the Pro plan.",
  "code": "upgrade_required",
  "feature": "advanced_analytics",
  "requiredPlan": "pro"
}`} />
      </Section>

      <Section id="pagination" eyebrow="Overview" title="Pagination">
        <P>List endpoints are paginated with <Code>limit</Code> and <Code>offset</Code> query parameters (<Code>page</Code> works too, counted in steps of <Code>limit</Code>). <Code>limit</Code> defaults to 100 and is capped at 500. <Code>total</Code> is the full count after filters.</P>
        <CodeBlock lang="bash" title="Paginated list" code={`curl "${BASE}/links?limit=50&offset=50" \\
  -H "Authorization: Bearer $TRIMS_TOKEN"`} />
        <CodeBlock lang="json" title="Paginated response shape" code={`{
  "links": [ /* … */ ],
  "total": 3842
}`} />
      </Section>

      <Section id="openapi" eyebrow="Overview" title="OpenAPI spec">
        <P>A machine-readable OpenAPI 3 document describes the entire public surface. Point Postman, Insomnia, or an OpenAPI code generator at it to scaffold a client in seconds.</P>
        <Endpoint method="GET" path="/api/v1/openapi.json" />
        <CodeBlock lang="bash" title="Download the spec" code={`curl ${BASE}/openapi.json --output trims-openapi.json`} />
      </Section>

      {/* Resources */}
      <Section id="links" eyebrow="Resources" title="Links">
        <P>The core resource. List your workspace links or create new ones. Each link carries its rules and live click counters.</P>
        <Endpoint method="GET" path="/api/v1/links" scope="links.read" />
        <Endpoint method="POST" path="/api/v1/links" scope="links.write" />
        <H3>The link object</H3>
        <PropTable rows={[
          { name: "id", type: "string", desc: "Unique identifier for the link." },
          { name: "shortCode", type: "string", desc: "The alias / key after the domain (e.g. q4-launch)." },
          { name: "shortUrl", type: "string", desc: "The full short URL, including the domain." },
          { name: "url", type: "string", desc: "The destination the link redirects to." },
          { name: "title", type: "string", desc: "Human-readable title." },
          { name: "tags", type: "string[]", desc: "Tag names attached to the link." },
          { name: "clickCount", type: "integer", desc: "Total resolved clicks (after bot filtering)." },
          { name: "createdAt", type: "datetime", desc: "When the link was created (ISO 8601)." },
        ]} />
        <H3>List links</H3>
        <P>Supports <Code>search</Code>, <Code>tags</Code> (comma-separated), <Code>folder</Code>, <Code>domain</Code>, <Code>status</Code>, <Code>sort</Code> and <Code>order</Code>, and pagination.</P>
        <CodeBlock lang="bash" title="cURL" code={`curl "${BASE}/links?search=q4&tags=campaign&limit=50" \\
  -H "Authorization: Bearer $TRIMS_TOKEN"`} />
        <CodeBlock lang="json" title="200 response" code={`{
  "links": [
    {
      "id": "lnk_8f2a",
      "shortCode": "q4-launch",
      "shortUrl": "https://go.northlight.co/q4-launch",
      "url": "https://northlight.co/products/launch-2026",
      "title": "Q4 Launch",
      "tags": ["campaign", "q4"],
      "clickCount": 12483,
      "createdAt": "2026-02-01T10:22:00Z"
    }
  ],
  "total": 128
}`} />
        <H3>Create a link</H3>
        <PropTable rows={[
          { name: "url", type: "string", required: true, desc: "Destination URL. Must be absolute and valid." },
          { name: "customCode", type: "string", desc: "Custom alias. If omitted, a random code is generated. 409 if taken." },
          { name: "domainId", type: "string", desc: "Id of the custom domain to mint on. Defaults to the platform domain." },
          { name: "title", type: "string", desc: "Title for the dashboard and social previews." },
          { name: "tags", type: "string[]", desc: "Tag names; unknown tags are auto-created." },
          { name: "utmSource…", type: "string", desc: "Optional utmSource, utmMedium, utmCampaign, utmContent, utmTerm." },
          { name: "expiresAt", type: "datetime", desc: "Optional expiry timestamp (ISO 8601)." },
          { name: "password", type: "string", desc: "Optional password to gate the destination." },
        ]} />
        <CodeBlock lang="bash" title="cURL" code={`curl -X POST ${BASE}/links \\
  -H "Authorization: Bearer $TRIMS_TOKEN" \\
  -H "Content-Type: application/json" \\
  -d '{ "url": "https://northlight.co/pricing", "customCode": "pricing", "tags": ["q4"] }'`} />
        <CodeBlock lang="javascript" title="Node.js" code={`const res = await fetch("${BASE}/links", {
  method: "POST",
  headers: {
    Authorization: \`Bearer \${process.env.TRIMS_TOKEN}\`,
    "Content-Type": "application/json",
  },
  body: JSON.stringify({ url: "https://northlight.co/pricing", customCode: "pricing" }),
});
const link = await res.json();
console.log(link.shortUrl);`} />
        <Callout type="info" title="Updating & deleting links">Item-level updates, archiving, A/B variants, rotation, and deletion are managed in the dashboard (and the workspace app API). The public v1 surface focuses on listing and creation for high-volume automation.</Callout>
      </Section>

      <Section id="tags" eyebrow="Resources" title="Tags">
        <P>Read the tags in your workspace to build filters or dashboards.</P>
        <Endpoint method="GET" path="/api/v1/tags" scope="tags.read" />
        <CodeBlock lang="json" title="200 response" code={`{
  "tags": [
    { "id": "tag_1", "name": "campaign", "color": "#F3F1EC" },
    { "id": "tag_2", "name": "q4", "color": "#12B886" }
  ]
}`} />
      </Section>

      <Section id="domains" eyebrow="Resources" title="Domains">
        <P>List the verified custom domains available for minting links in this workspace.</P>
        <Endpoint method="GET" path="/api/v1/domains" scope="domains.read" />
        <CodeBlock lang="json" title="200 response" code={`{
  "domains": [
    { "id": "dom_1", "domain": "go.northlight.co", "verified": true, "ssl_status": "active" }
  ]
}`} />
      </Section>

      <Section id="folders" eyebrow="Resources" title="Folders">
        <P>Folders group links for organization. Read them to power navigation or filtered creation.</P>
        <Endpoint method="GET" path="/api/v1/folders" scope="folders.read" />
        <CodeBlock lang="json" title="200 response" code={`{
  "folders": [
    { "id": "fld_1", "name": "Campaigns", "linkCount": 42 }
  ]
}`} />
      </Section>

      <Section id="analytics" eyebrow="Resources" title="Analytics">
        <P>Read analytics for a link or your workspace. Requires the <Code>analytics.read</Code> scope (advanced metrics require the Pro plan).</P>
        <Endpoint method="GET" path="/api/v1/analytics" scope="analytics.read" />
        <P>Pass an <Code>alias</Code> for a single link, or omit it for workspace-wide aggregates. Control the window with <Code>period</Code> (<Code>24h</Code>, <Code>7d</Code>, <Code>30d</Code>, <Code>90d</Code>, <Code>12m</Code>) or <Code>days</Code> (1 to 365). Your plan caps how far back that reaches.</P>
        <CodeBlock lang="bash" title="cURL" code={`curl "${BASE}/analytics?alias=q4-launch&period=30d" \\
  -H "Authorization: Bearer $TRIMS_TOKEN"`} />
        <CodeBlock lang="json" title="Example summary" code={`{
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
        <Callout type="tip" title="Deeper reports">Funnels, cohorts, retention, and ML insights are available in the dashboard analytics area. Raw click export is available via the analytics export in-app and to Pro tokens.</Callout>
      </Section>

      <Section id="qr" eyebrow="Resources" title="QR codes">
        <P>Generate a QR code image for any URL, or pass <Code>code</Code> to render one of your links with its saved QR design. Requires <Code>links.read</Code>. This endpoint has its own limit of 30 requests per minute.</P>
        <Endpoint method="GET" path="/api/v1/qr?url={url}" scope="links.read" />
        <Endpoint method="GET" path="/api/v1/qr?code={shortCode}" scope="links.read" />
        <CodeBlock lang="bash" title="Fetch a QR image" code={`curl "${BASE}/qr?url=https://go.northlight.co/q4-launch" \\
  -H "Authorization: Bearer $TRIMS_TOKEN" --output qr.png`} />
        <Callout type="info" title="Dynamic QR">For a link's dynamic QR (whose destination you can change later), generate the code for the link's short URL: scans are tracked as clicks automatically.</Callout>
      </Section>

      {/* Advanced */}
      <Section id="oauth" eyebrow="Advanced" title="OAuth 2.0">
        <P>Building an app that acts on behalf of other TRIMS users? Use the OAuth 2.0 authorization-code flow instead of a static token, so each user grants your app scoped access to their workspace.</P>
        <Endpoint method="GET" path="/oauth/authorize" />
        <Endpoint method="POST" path="/oauth/token" />
        <ol className="my-4 space-y-2.5">
          {["Redirect the user to /oauth/authorize with your client_id, redirect_uri, response_type=code, and requested scopes.",
            "The user reviews the scopes and approves; TRIMS redirects back to your redirect_uri with a short-lived authorization code.",
            "Your server exchanges the code at /oauth/token for an access token and a refresh token.",
            "Call /api/v1/* with the access token; use the refresh token to obtain a new one when it expires."].map((s, i) => (
            <li key={i} className="flex gap-3 text-[15px] leading-[1.7] text-[var(--brand-soft)]"><span className="flex h-6 w-6 shrink-0 items-center justify-center rounded-full bg-[var(--brand-subtle)] text-[12px] font-bold text-[var(--brand-soft)]">{i + 1}</span>{s}</li>
          ))}
        </ol>
        <CodeBlock lang="bash" title="Exchange the code" code={`curl -X POST https://api.trims.app/oauth/token \\
  -d grant_type=authorization_code \\
  -d code=$AUTH_CODE \\
  -d client_id=$CLIENT_ID \\
  -d client_secret=$CLIENT_SECRET \\
  -d redirect_uri=$REDIRECT_URI`} />
      </Section>

      <Section id="webhooks" eyebrow="Advanced" title="Webhooks">
        <P>Instead of polling, subscribe to events and TRIMS will POST a signed JSON payload to your endpoint whenever they occur. Manage webhook subscriptions under <Code>Webhooks</Code>, in the Developers section of the sidebar (API access / Pro required).</P>
        <H3>Events</H3>
        <ul className="space-y-2.5">
          <Li><Code>link.created</Code>, <Code>link.updated</Code>, <Code>link.deleted</Code></Li>
        </ul>
        <P>Clicks are not sent as webhooks; read them from <Code>/api/v1/analytics</Code>.</P>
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
        <P>Each delivery carries a <Code>Trims-Signature</Code> header of the form <Code>t=&lt;unix seconds&gt;,v1=&lt;hex&gt;</Code>. The <Code>v1</Code> value is an HMAC-SHA256, keyed with your webhook secret, of the timestamp, a dot, and the raw request body. Recompute it, compare in constant time, and reject old timestamps so a captured delivery cannot be replayed.</P>
        <CodeBlock lang="javascript" title="Verify (Node.js)" code={`import crypto from "node:crypto";

export function verify(rawBody, header, secret, toleranceSec = 300) {
  const parts = Object.fromEntries(header.split(",").map((p) => p.trim().split("=")));
  const t = Number(parts.t);
  if (!t || !parts.v1 || Math.abs(Date.now() / 1000 - t) > toleranceSec) return false;
  const expected = crypto.createHmac("sha256", secret).update(\`\${t}.\${rawBody}\`).digest("hex");
  return expected.length === parts.v1.length &&
    crypto.timingSafeEqual(Buffer.from(expected), Buffer.from(parts.v1));
}`} />
        <Callout type="warning" title="Respond fast">Return a 2xx within a few seconds. Do heavy work asynchronously: TRIMS retries failed deliveries with backoff and records every attempt.</Callout>
      </Section>

      <Section id="sdks" eyebrow="Advanced" title="SDKs & tooling">
        <P>Use the raw REST API from any language, or generate a typed client from the OpenAPI spec.</P>
        <ul className="space-y-2.5">
          <Li>Point <strong className="text-[var(--text-100)]">Postman</strong> or <strong className="text-[var(--text-100)]">Insomnia</strong> at <Code>{`${BASE}/openapi.json`}</Code> to import every endpoint.</Li>
          <Li>Run <strong className="text-[var(--text-100)]">openapi-generator</strong> to scaffold a client in your language of choice.</Li>
          <Li>Store your token in an environment variable (<Code>TRIMS_TOKEN</Code>), never in source control.</Li>
        </ul>
        <CodeBlock lang="bash" title="Generate a typed client" code={`npx @openapitools/openapi-generator-cli generate \\
  -i ${BASE}/openapi.json \\
  -g typescript-fetch \\
  -o ./trims-client`} />
      </Section>

      <Section id="changelog" eyebrow="Advanced" title="Changelog">
        <div className="space-y-4">
          {[
            { v: "v1 · current", d: "Links, tags, domains, folders, analytics, QR, OpenAPI spec, OAuth 2.0, and webhooks." },
            { v: "Compatibility", d: "Additive changes (new fields/endpoints) ship within v1. Breaking changes will be released under a new version path." },
          ].map((c, i) => (
            <div key={i} className="rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4">
              <div className="text-[13px] font-mono text-[var(--brand-soft)]">{c.v}</div>
              <div className="mt-1 text-[14.5px] leading-relaxed text-[var(--brand-soft)]">{c.d}</div>
            </div>
          ))}
        </div>
      </Section>

      <Section id="support" eyebrow="Advanced" title="Support">
        <P>Stuck on an integration? We&apos;re happy to help.</P>
        <div className="my-5 grid gap-3 sm:grid-cols-2">
          <a href="mailto:info@trims.app" className="flex items-center justify-between rounded-2xl border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4 transition-colors hover:border-[var(--border-strong)]">
            <div><div className="flex items-center gap-2 text-[15px] font-semibold text-[var(--text-100)]" style={serif}><IconFileText className="h-4 w-4" /> Developer support</div><div className="mt-0.5 text-[13px] text-[var(--text-200)]">info@trims.app</div></div>
            <IconArrowUpRight className="h-4 w-4 text-[var(--text-300)]" />
          </a>
          <Link href="/docs" className="flex items-center justify-between rounded-2xl border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4 transition-colors hover:border-[var(--border-strong)]">
            <div><div className="flex items-center gap-2 text-[15px] font-semibold text-[var(--text-100)]" style={serif}><IconBook className="h-4 w-4" /> Product docs</div><div className="mt-0.5 text-[13px] text-[var(--text-200)]">Guides & concepts</div></div>
            <IconArrowUpRight className="h-4 w-4 text-[var(--text-300)]" />
          </Link>
        </div>

        <div className="mt-10 rounded-2xl border border-[var(--brand-border)] bg-gradient-to-br from-[var(--bg-elevated)] to-[var(--bg-elevated)] p-7 text-center">
          <div className="mx-auto mb-4 flex h-12 w-12 items-center justify-center rounded-2xl bg-[var(--brand-subtle)]"><IconSparkles className="h-6 w-6 text-[var(--brand-soft)]" /></div>
          <h3 style={{ ...serif, fontWeight: 700, fontSize: "24px" }}>Build something great</h3>
          <p className="mx-auto mt-2 max-w-md text-[15px] text-[var(--text-200)]">Create a scoped token under API Tokens in the dashboard and make your first API call in minutes.</p>
          <div className="mt-5 flex flex-wrap justify-center gap-3">
            <Link href="/signup" className="inline-flex items-center gap-1.5 rounded-xl bg-[var(--brand)] px-5 py-2.5 text-sm font-semibold text-[var(--brand-ink)] transition-colors hover:bg-[var(--brand-hover)]">Get a token <IconArrowRight className="h-4 w-4" /></Link>
            <Link href="/docs" className="inline-flex items-center gap-1.5 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-5 py-2.5 text-sm font-semibold text-[var(--text-100)] transition-colors hover:bg-[var(--bg-overlay)]">Read the docs</Link>
          </div>
        </div>
      </Section>
    </div>
  );
}
