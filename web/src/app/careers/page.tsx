import Link from "next/link";
import { MarketingShell, serif, Kicker } from "@/components/marketing/marketing-chrome";
import { IconArrowRight, IconMail } from "@tabler/icons-react";

/**
 * Careers.
 *
 * TRIMS is one person, so this page lists no open roles or benefits. It says what
 * is true and keeps the door open, which is the only thing a careers page can
 * usefully do at this size.
 */

const HOW = [
  ["Small surface, real ownership", "One person builds and ships all of it today, which means anyone who joins owns whole areas immediately."],
  ["Ship, then measure", "Release early, watch what the analytics say, then improve it. The product is built the way it tells you to work."],
  ["Write things down", "Decisions live in docs and commit messages, so the reasoning survives the person who made it."],
];

export default function CareersPage() {
  return (
    <MarketingShell>
      {/* Hero */}
      <section className="mx-auto max-w-4xl px-5 sm:px-6 pt-20 pb-14 sm:pt-28">
        <Kicker>Careers</Kicker>
        <h1 className="mt-6" style={{ ...serif, fontWeight: 700, letterSpacing: "-0.025em", lineHeight: 1.05, fontSize: "clamp(36px, 6vw, 56px)" }}>
          No open roles right now.
        </h1>
        <p className="mt-6 max-w-xl text-[17px] leading-[1.7] text-[var(--text-200)]">
          TRIMS is built and run by one person. There is no team to join yet, and no
          hiring budget to pretend otherwise, but that changes as the product grows,
          and the first few people will matter more than any later ten.
        </p>
        <a
          href="mailto:info@trims.app"
          className="mt-8 inline-flex items-center gap-1.5 rounded-lg bg-[var(--brand)] px-5 py-2.5 text-sm font-semibold text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] transition-colors"
        >
          <IconMail className="h-4 w-4" aria-hidden="true" /> Introduce yourself anyway
        </a>
      </section>

      {/* How the work happens: true today, and true of whoever joins next. */}
      <section className="mx-auto max-w-4xl border-t border-[var(--border-subtle)] px-5 sm:px-6 py-16">
        <Kicker as="h2">How the work happens</Kicker>
        <div className="mt-7 grid gap-x-12 gap-y-7 sm:grid-cols-3">
          {HOW.map(([t, d], i) => (
            <div key={t}>
              <div className="mb-2.5 font-mono text-[12px] text-[var(--text-300)]">0{i + 1}</div>
              <div className="text-[15px] font-medium text-[var(--text-100)]">{t}</div>
              <p className="mt-1 text-[13.5px] leading-relaxed text-[var(--text-200)]">{d}</p>
            </div>
          ))}
        </div>
      </section>

      {/* What to send */}
      <section className="mx-auto max-w-4xl border-t border-[var(--border-subtle)] px-5 sm:px-6 py-16">
        <Kicker as="h2">If you want to be first in line</Kicker>
        <p className="mt-6 max-w-xl text-[15px] leading-[1.75] text-[var(--text-200)]">
          Email <span className="text-[var(--text-100)]">info@trims.app</span> with something you have
          built and one thing you would change about TRIMS after using it. That is more useful
          than a CV, and it is what will be remembered when there is a role to fill. Go / Postgres,
          Next.js / TypeScript, and product design are the areas where help will be needed first.
        </p>
        <div className="mt-8 flex flex-wrap gap-3">
          <a
            href="mailto:info@trims.app"
            className="inline-flex items-center gap-1.5 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-5 py-2.5 text-sm font-semibold text-[var(--text-100)] transition-colors hover:border-[var(--border-strong)]"
          >
            <IconMail className="h-4 w-4" aria-hidden="true" /> info@trims.app
          </a>
          <Link
            href="/about"
            className="inline-flex items-center gap-1.5 rounded-lg px-5 py-2.5 text-sm font-semibold text-[var(--text-200)] transition-colors hover:text-[var(--text-100)]"
          >
            Read about the project <IconArrowRight className="h-4 w-4" aria-hidden="true" />
          </Link>
        </div>
      </section>
    </MarketingShell>
  );
}
