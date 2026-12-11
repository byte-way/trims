"use client";

import React, { useState, useEffect, useRef } from "react";
import Link from "next/link";
import { LogoMark } from "@/components/brand/logo";
import { IconArrowRight, IconMenu2, IconX } from "@tabler/icons-react";
import { useAuth } from "@/lib/auth-context";

// Shared chrome for TRIMS marketing pages (About, Blog, Careers, Contact).
// Restrained, professional: near-black canvas, neutral text, a single indigo
// accent. Fraunces serif display · Space Grotesk UI.

// Type comes from the shared palette module, and is re-exported because every
// marketing page imports `serif` from here.
// Imported for use in this file and re-exported, because every marketing page
// imports `serif` from here. A bare `export ... from` would not bind the names
// locally, which is exactly what broke the build a moment ago.
import { C, serif, grotesk } from "./palette";
export { serif,  };
/**
 * Legacy alias for the shared palette.
 *
 * `T` was a fourth independently-declared colour object. It is kept as a thin
 * mapping onto the one source of truth so the pages importing it do not all have to
 * change at once, but nothing new should use it: import C from ./palette instead.
 */
const T = {
  bg: C.paper, ink: C.ink, ink2: C.ink2, ink3: C.ink3, line: C.hairline,
  card: C.paper2, accent: C.brand, accentSoft: C.brandL,
};

const NAV = [
  { href: "/features", label: "Features" },
  { href: "/pricing", label: "Pricing" },
  { href: "/docs", label: "Docs" },
  { href: "/about", label: "About" },
  { href: "/careers", label: "Careers" },
];

const FOOTER = [
  { title: "Product", links: [["Features", "/features"], ["Pricing", "/pricing"], ["Integrations", "/features#integrations"]] },
  { title: "Company", links: [["About", "/about"], ["Blog", "/blog"], ["Careers", "/careers"], ["Contact", "/contact"]] },
  { title: "Developers", links: [["Docs", "/docs"], ["API", "/api-reference"]] },
  // Refunds is linked from the footer, not just from /terms: payment
  // processors verify that the policy is reachable from the site, and a buyer
  // should be able to find it without reading the terms.
  { title: "Legal", links: [["Privacy", "/privacy"], ["Terms", "/terms"], ["Refunds", "/refunds"], ["Security", "/security"]] },
];

/**
 * The one marketing header.
 *
 * Exported separately from MarketingShell because the homepage cannot use the
 * shell: its nav is anchor-based (#features, #pricing) rather than route-based, and
 * it renders its own full-bleed sections rather than a centred column.
 *
 * `anchors` swaps the route links for in-page anchors, which is the only thing the
 * homepage needs to differ on.
 */
export function MarketingHeader({ anchors }: { anchors?: { id: string; label: string }[] } = {}) {
  const [open, setOpen] = useState(false);
  const [scrolled, setScrolled] = useState(false);
  const { user, loading: authLoading } = useAuth();
  const signedIn = !!user;
  const menuButton = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    const onScroll = () => setScrolled(window.scrollY > 16);
    onScroll(); window.addEventListener("scroll", onScroll, { passive: true });
    return () => window.removeEventListener("scroll", onScroll);
  }, []);
  // Escape closes the phone menu and puts focus back on its button, and the menu
  // closes if the window grows past the breakpoint (it is hidden there, but stayed
  // "open" for the next time the window narrowed).
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") { setOpen(false); menuButton.current?.focus(); }
    };
    const wide = window.matchMedia("(min-width: 768px)");
    const onWide = () => { if (wide.matches) setOpen(false); };
    window.addEventListener("keydown", onKey);
    wide.addEventListener("change", onWide);
    return () => { window.removeEventListener("keydown", onKey); wide.removeEventListener("change", onWide); };
  }, [open]);

  const items = anchors
    ? anchors.map((a) => ({ href: `#${a.id}`, label: a.label }))
    : NAV;

  return (
    <nav className={`sticky top-0 z-50 transition-colors ${scrolled ? "border-b border-[var(--border-subtle)] bg-[rgba(var(--bg-base-rgb),0.9)] backdrop-blur-xl" : "border-b border-transparent"}`}>
      <div className="mx-auto flex h-16 max-w-6xl items-center justify-between px-5 sm:px-6">
        <Link href="/" className="flex items-center gap-2.5">
          <LogoMark size={28} decorative />
          <span className="text-[18px] tracking-[-0.02em]" style={{ ...serif, fontWeight: 700 }}>TRIMS</span>
        </Link>
        <div className="hidden md:flex items-center gap-7">
          {items.map((l) => (
            <Link key={l.href} href={l.href} className="text-[14px] text-[var(--text-200)] hover:text-[var(--text-100)] transition-colors">{l.label}</Link>
          ))}
        </div>
        {/* Hidden (not removed) while the session check runs, so a signed-in visitor
            never sees "Sign in" flash before it turns into "Go to dashboard".
            `invisible` as well as transparent, so the hidden links are also out of
            the tab order. The menu button sits outside that wrapper: it does not
            depend on the session and must stay reachable. */}
        <div className="flex items-center gap-4">
          <div className={`flex items-center gap-4 transition-opacity ${authLoading ? "invisible opacity-0" : "visible opacity-100"}`}>
            {signedIn ? (
              <Link href="/dashboard" className="inline-flex items-center gap-1.5 rounded-lg bg-[var(--brand)] px-4 h-9 text-[14px] font-semibold text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] transition-colors">
                Go to dashboard <IconArrowRight className="h-4 w-4" aria-hidden="true" />
              </Link>
            ) : (
              <>
                <Link href="/login" className="hidden md:block text-[14px] font-medium text-[var(--text-200)] hover:text-[var(--text-100)] transition-colors">Sign in</Link>
                <Link href="/signup" className="inline-flex items-center gap-1.5 rounded-lg bg-[var(--brand)] px-4 h-9 text-[14px] font-semibold text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] transition-colors">Start free</Link>
              </>
            )}
          </div>
          <button ref={menuButton} type="button" onClick={() => setOpen(!open)} aria-label={open ? "Close menu" : "Open menu"} aria-expanded={open} aria-controls="marketing-mobile-menu" className="md:hidden flex h-9 w-9 items-center justify-center rounded-lg border border-[var(--border-subtle)]">{open ? <IconX className="h-5 w-5" aria-hidden="true" /> : <IconMenu2 className="h-5 w-5" aria-hidden="true" />}</button>
        </div>
      </div>
      {open && (
        <div id="marketing-mobile-menu" className="border-t border-[var(--border-subtle)] md:hidden">
          <div className="px-5 py-3 space-y-0.5">
            {items.map((l) => <Link key={l.href} href={l.href} onClick={() => setOpen(false)} className="block rounded-lg px-3 py-2.5 text-[15px] text-[var(--brand-soft)] hover:bg-[rgba(var(--wash-rgb),0.04)]">{l.label}</Link>)}
            {signedIn ? (
              <Link href="/dashboard" onClick={() => setOpen(false)} className="mt-2 flex items-center justify-center gap-1.5 rounded-lg bg-[var(--brand)] px-4 py-2.5 text-[15px] font-semibold text-[var(--brand-ink)]">Go to dashboard <IconArrowRight className="h-4 w-4" aria-hidden="true" /></Link>
            ) : (
              <>
                <Link href="/login" onClick={() => setOpen(false)} className="block rounded-lg px-3 py-2.5 text-[15px] text-[var(--brand-soft)] hover:bg-[rgba(var(--wash-rgb),0.04)]">Sign in</Link>
                <Link href="/signup" onClick={() => setOpen(false)} className="mt-2 flex items-center justify-center gap-1.5 rounded-lg bg-[var(--brand)] px-4 py-2.5 text-[15px] font-semibold text-[var(--brand-ink)]">Start free <IconArrowRight className="h-4 w-4" aria-hidden="true" /></Link>
              </>
            )}
          </div>
        </div>
      )}
    </nav>
  );
}

/** The one marketing footer. Same reasoning as MarketingHeader. */
export function MarketingFooter() {
  return (
    <footer className="border-t border-[var(--border-subtle)]">
      <div className="mx-auto max-w-6xl px-5 sm:px-6 py-10">
        <div className="flex flex-col gap-8 sm:flex-row sm:justify-between">
          <Link href="/" className="flex h-fit items-center gap-2.5">
            <LogoMark size={24} decorative />
            <span className="text-[16px] tracking-[-0.02em]" style={{ ...serif, fontWeight: 700 }}>TRIMS</span>
          </Link>
          <div className="grid grid-cols-2 gap-x-12 gap-y-6 sm:grid-cols-4">
            {FOOTER.map((col) => (
              <div key={col.title}>
                <div className="mb-2.5 text-[12px] font-semibold uppercase tracking-[0.14em] text-[var(--text-300)]">{col.title}</div>
                <ul className="space-y-1.5">{col.links.map(([l, href]) => <li key={l}><Link href={href} className="text-[14px] text-[var(--text-200)] hover:text-[var(--text-100)] transition-colors">{l}</Link></li>)}</ul>
              </div>
            ))}
          </div>
        </div>
        <div className="mt-8 flex flex-col items-center justify-between gap-2 border-t border-[var(--border-subtle)] pt-6 text-[13px] text-[var(--text-300)] sm:flex-row">
          <span>&copy; {new Date().getFullYear()} TRIMS Technologies</span>
          <span>Questions? <a href="mailto:info@trims.app" className="hover:text-[var(--text-100)] transition-colors">info@trims.app</a></span>
        </div>
      </div>
    </footer>
  );
}

/**
 * Centred-column shell for the content marketing pages: About, Blog, Careers,
 * Contact, Features, Pricing.
 *
 * It now composes MarketingHeader and MarketingFooter rather than carrying its own
 * copies, so there is exactly one header and one footer implementation on the site.
 */
export function MarketingShell({ children }: { children: React.ReactNode }) {
  return (
    <div className="relative min-h-screen" style={{ background: T.bg, color: T.ink, ...grotesk }}>
      <MarketingHeader />
      <main>{children}</main>
      <MarketingFooter />
    </div>
  );
}

// Shared primitives (neutral, single-accent)

// Understated section label: small uppercase, one indigo tick, thin rule.
//
// `as="h2"` where the kicker is the only label a section has (About, Careers), so
// screen-reader users can reach the section by heading. Those pages had a single
// heading, the h1. Above a real heading it stays a div, as an eyebrow should.
// Preflight resets heading size and weight, so both render the same.
export function Kicker({ children, as: Tag = "div" }: { children: React.ReactNode; as?: "div" | "h2" }) {
  return (
    <Tag className="flex items-center gap-3 text-[12px] font-semibold uppercase tracking-[0.22em] text-[var(--text-300)]">
      <span className="h-1 w-1 rounded-full bg-[var(--brand)]" />
      {children}
      <span className="h-px w-8 bg-[var(--bg-overlay)]" />
    </Tag>
  );
}
