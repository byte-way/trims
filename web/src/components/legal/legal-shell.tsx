"use client";

import React, { useState, useEffect, useRef } from "react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import { LogoMark } from "@/components/brand/logo";
import { IconArrowRight, IconMenu2, IconX, IconInfoCircle, IconCheck } from "@tabler/icons-react";
import { useAuth } from "@/lib/auth-context";

// Shared shell for the legal pages (Privacy, Terms, Security, GDPR).
// Dark editorial theme, sticky table of contents + scrollspy, cross-nav.

const serif = { fontFamily: "var(--font-jakarta), ui-sans-serif, system-ui" } as const;
const grotesk = { fontFamily: "var(--font-jakarta), ui-sans-serif, system-ui" } as const;

export type LegalSection = { id: string; title: string; body: React.ReactNode };

const LEGAL_NAV = [
  { href: "/privacy", label: "Privacy Policy" },
  { href: "/terms", label: "Terms of Service" },
  { href: "/refunds", label: "Refund Policy" },
  { href: "/security", label: "Security" },
  { href: "/gdpr", label: "GDPR" },
];

// Prose primitives (exported for the page files)
export const LP = ({ children }: { children: React.ReactNode }) => <p className="mb-4 text-[15px] leading-[1.8] text-[var(--brand-soft)]">{children}</p>;
export const LH = ({ children }: { children: React.ReactNode }) => <h3 className="mb-3 mt-8 text-[18px] font-semibold tracking-[-0.01em] text-[var(--text-100)]" style={serif}>{children}</h3>;
export const LUL = ({ children }: { children: React.ReactNode }) => <ul className="my-4 space-y-2.5">{children}</ul>;
export const LLi = ({ children }: { children: React.ReactNode }) => (
  <li className="flex gap-2.5 text-[15px] leading-[1.7] text-[var(--brand-soft)]"><IconCheck className="mt-1 h-4 w-4 shrink-0 text-[var(--text-100)]" stroke={3} /><span>{children}</span></li>
);
export const LStrong = ({ children }: { children: React.ReactNode }) => <strong className="font-semibold text-[var(--text-100)]">{children}</strong>;
export const LCode = ({ children }: { children: React.ReactNode }) => <code className="rounded-[5px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-1.5 py-0.5 font-mono text-[12.5px] text-[var(--brand-soft)]">{children}</code>;
// The title was #2CA9E1 text, about 2.6:1 on the light page. The blue stays on
// the border, tint and icon; the words use the ink colour.
export const LCallout = ({ title, children }: { title?: string; children: React.ReactNode }) => (
  <div className="my-5 flex gap-3 rounded-xl border border-[#2CA9E1]/30 bg-[#2CA9E1]/[0.08] p-4">
    <IconInfoCircle className="mt-0.5 h-5 w-5 shrink-0 text-[#2CA9E1]" aria-hidden />
    <div className="min-w-0"><div className="text-[13px] font-semibold text-[var(--text-100)]">{title ?? "Note"}</div><div className="mt-1 text-[14px] leading-relaxed text-[var(--text-200)]">{children}</div></div>
  </div>
);
export const LTable = ({ head, rows }: { head: string[]; rows: string[][] }) => (
  <div className="my-5 overflow-x-auto rounded-xl border border-[var(--border-subtle)]">
    <table className="w-full border-collapse text-left text-[13.5px]">
      <thead className="bg-[var(--bg-elevated)]"><tr className="text-[12px] uppercase tracking-wider text-[var(--text-300)]">{head.map((h) => <th key={h} className="px-4 py-2.5 font-semibold">{h}</th>)}</tr></thead>
      <tbody className="text-[var(--text-200)]">
        {rows.map((r, i) => <tr key={i} className="border-t border-[var(--border-subtle)] align-top">{r.map((c, j) => <td key={j} className={`px-4 py-3 ${j === 0 ? "font-medium text-[var(--text-100)]" : ""}`}>{c}</td>)}</tr>)}
      </tbody>
    </table>
  </div>
);

// Shell

export function LegalShell({ eyebrow, title, intro, updated, sections }: {
  eyebrow: string; title: string; intro: string; updated: string; sections: LegalSection[];
}) {
  const [active, setActive] = useState(sections[0]?.id);
  const [mobileNav, setMobileNav] = useState(false);
  const pathname = usePathname();
  const { user, loading: authLoading } = useAuth();

  useEffect(() => {
    const obs = new IntersectionObserver(
      (entries) => { const v = entries.filter((e) => e.isIntersecting).sort((a, b) => a.boundingClientRect.top - b.boundingClientRect.top); if (v[0]) setActive(v[0].target.id); },
      { rootMargin: "-90px 0px -70% 0px", threshold: 0 }
    );
    sections.forEach((s) => { const el = document.getElementById(s.id); if (el) obs.observe(el); });
    return () => obs.disconnect();
  }, [sections]);

  const go = (id: string) => { document.getElementById(id)?.scrollIntoView({ behavior: "smooth", block: "start" }); setMobileNav(false); };

  // Escape closes the phone contents drawer and focus goes back to its button.
  const tocButton = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!mobileNav) return;
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") { setMobileNav(false); tocButton.current?.focus(); } };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [mobileNav]);

  const Toc = (
    <nav className="space-y-6">
      <div>
        <div className="mb-2 px-1 text-[12px] font-semibold uppercase tracking-[0.14em] text-[var(--text-300)]">On this page</div>
        <ul className="space-y-0.5">
          {sections.map((s, i) => (
            <li key={s.id}>
              <button onClick={() => go(s.id)} className={`flex w-full items-start gap-2 rounded-lg px-3 py-1.5 text-left text-[13px] leading-snug transition-colors ${active === s.id ? "bg-[var(--brand-subtle)] font-medium text-[var(--text-100)]" : "text-[var(--text-200)] hover:bg-[rgba(var(--wash-rgb),0.04)] hover:text-[var(--text-100)]"}`}>
                <span className="mt-0.5 w-4 shrink-0 text-right font-mono text-[11px] text-[var(--text-300)]">{i + 1}</span>{s.title}
              </button>
            </li>
          ))}
        </ul>
      </div>
      <div>
        <div className="mb-2 px-1 text-[12px] font-semibold uppercase tracking-[0.14em] text-[var(--text-300)]">Legal</div>
        <ul className="space-y-0.5">
          {LEGAL_NAV.map((l) => (
            <li key={l.href}>
              <Link href={l.href} className={`block rounded-lg px-3 py-1.5 text-[13px] transition-colors ${pathname === l.href ? "bg-[rgba(var(--wash-rgb),0.06)] font-medium text-[var(--text-100)]" : "text-[var(--text-200)] hover:bg-[rgba(var(--wash-rgb),0.04)] hover:text-[var(--text-100)]"}`}>{l.label}</Link>
            </li>
          ))}
        </ul>
      </div>
    </nav>
  );

  return (
    <div className="relative min-h-screen" style={{ background: "var(--bg-base)", color: "var(--text-100)", ...grotesk }}>

      <header className="sticky top-0 z-50 border-b border-[var(--border-subtle)] bg-[rgba(var(--bg-base-rgb),0.85)] backdrop-blur-xl">
        <div className="mx-auto flex h-16 max-w-[1200px] items-center justify-between gap-4 px-4 sm:px-6">
          <div className="flex items-center gap-3">
            <button ref={tocButton} type="button" onClick={() => setMobileNav(true)} aria-label="Open contents" aria-expanded={mobileNav} className="flex h-9 w-9 items-center justify-center rounded-lg border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.03)] lg:hidden"><IconMenu2 className="h-5 w-5" aria-hidden /></button>
            <Link href="/" className="flex items-center gap-2.5">
              <LogoMark size={30} decorative />
              <span className="text-[19px] tracking-[-0.03em]" style={{ ...serif, fontWeight: 700 }}>TRIMS</span>
            </Link>
          </div>
          <Link href={user ? "/dashboard" : "/signup"}
            className={`inline-flex items-center gap-1.5 rounded-xl bg-[var(--brand)] px-4 py-2 text-[13.5px] font-semibold text-[var(--brand-ink)] transition-[opacity,background-color] hover:bg-[var(--brand-hover)] ${authLoading ? "invisible opacity-0" : "visible opacity-100"}`}>
            {user ? "Go to dashboard" : "Start free"} <IconArrowRight className="h-4 w-4" />
          </Link>
        </div>
      </header>

      {mobileNav && (
        <div className="fixed inset-0 z-[60] lg:hidden">
          <div className="absolute inset-0 bg-black/60 backdrop-blur-sm" onClick={() => setMobileNav(false)} />
          <div role="dialog" aria-modal="true" aria-label="Contents" className="absolute left-0 top-0 h-full w-[300px] max-w-[85%] overflow-y-auto border-r border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-5">
            <div className="mb-5 flex items-center justify-between"><span className="text-[13px] font-semibold uppercase tracking-widest text-[var(--text-300)]">Contents</span><button type="button" autoFocus onClick={() => { setMobileNav(false); tocButton.current?.focus(); }} aria-label="Close contents" className="flex h-8 w-8 items-center justify-center rounded-lg border border-[var(--border-subtle)]"><IconX className="h-4 w-4" aria-hidden /></button></div>
            {Toc}
          </div>
        </div>
      )}

      <div className="relative z-10 mx-auto flex max-w-[1200px] gap-12 px-4 sm:px-6">
        <aside className="sticky top-16 hidden max-h-[calc(100vh-4rem)] w-[260px] shrink-0 overflow-y-auto overscroll-contain py-10 pr-2 lg:block">{Toc}</aside>
        <main className="min-w-0 flex-1 py-10 lg:py-16">
          <div className="mx-auto max-w-2xl">
            <div className="mb-2 text-[12px] font-semibold uppercase tracking-[0.16em] text-[var(--text-100)]">{eyebrow}</div>
            <h1 style={{ ...serif, fontWeight: 700, fontSize: "clamp(34px, 5.5vw, 52px)", letterSpacing: "-0.025em", lineHeight: 1.05 }}>{title}</h1>
            <p className="mt-4 text-[16px] leading-relaxed text-[var(--text-200)]">{intro}</p>
            <div className="mt-4 inline-flex items-center gap-2 rounded-full border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.04)] px-3 py-1.5 text-[12px] text-[var(--text-300)]">Last updated · {updated}</div>

            <div className="mt-12 space-y-12">
              {sections.map((s, i) => (
                <section key={s.id} id={s.id} className="scroll-mt-24 border-t border-[var(--border-subtle)] pt-10 first:border-t-0 first:pt-0">
                  <h2 className="mb-4 flex items-baseline gap-3 text-[24px] font-semibold tracking-[-0.01em]" style={serif}>
                    <span className="font-mono text-[14px] text-[var(--text-100)]">{String(i + 1).padStart(2, "0")}</span>{s.title}
                  </h2>
                  <div>{s.body}</div>
                </section>
              ))}
            </div>

            <div className="mt-14 rounded-2xl border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-6 text-center">
              <p className="text-[14px] text-[var(--text-200)]">Questions about this document? Reach us at <a href="mailto:info@trims.app" className="font-semibold text-[var(--brand-soft)] hover:underline">info@trims.app</a>.</p>
            </div>
          </div>
        </main>
      </div>
    </div>
  );
}
