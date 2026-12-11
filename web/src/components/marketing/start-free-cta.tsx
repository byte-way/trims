import Link from "next/link";
import { IconArrowRight } from "@tabler/icons-react";
import { C, serif } from "./palette";

/**
 * The closing call to action.
 *
 * There were three hand-rolled versions of this across the site: on the homepage,
 * on /features and on /about: each with its own heading, its own button pair and its
 * own spacing, and ">Start free" appeared ten times in total. Three variants of the
 * same block is how a site starts feeling assembled rather than designed, and it
 * means a change to the offer has to be made in three places.
 *
 * One component, two props. The secondary action is optional because not every page
 * needs a second choice at the end.
 */
export function StartFreeCTA({
  title,
  body,
  secondary,
}: {
  title: string;
  body?: string;
  secondary?: { href: string; label: string };
}) {
  return (
    // An inverted panel. The background is --brand, so inside this block the whole
    // foreground scale flips: --brand-ink for solid text, --brand-ink-rgb with alpha
    // for muted text, and the primary button becomes a light fill with dark text.
    // The page foregrounds are dark and would vanish on this panel.
    <section className="mx-auto max-w-5xl px-5 sm:px-6 py-16">
      <div className="relative overflow-hidden rounded-2xl p-10 text-center sm:p-16" style={{ background: C.brand }}>
        <h2
          className="text-[var(--brand-ink)]"
          style={{ ...serif, fontWeight: 700, letterSpacing: "-0.025em", lineHeight: 0.98, fontSize: "clamp(34px, 5.5vw, 54px)" }}
        >
          {title}
        </h2>
        {body && <p className="mx-auto mt-4 max-w-md text-[16px] text-[rgba(var(--brand-ink-rgb),0.72)]">{body}</p>}
        <div className="mt-8 flex flex-col justify-center gap-3 sm:flex-row">
          {/* Inverted: light fill, dark label. On a dark panel this is the only
              treatment that reads as the primary action. */}
          <Link
            href="/signup"
            className="inline-flex items-center justify-center gap-2 rounded-xl bg-[var(--brand-ink)] px-8 py-4 text-[16px] font-semibold text-[var(--brand)] transition-opacity hover:opacity-90"
          >
            Start free <IconArrowRight className="h-5 w-5" />
          </Link>
          {secondary && (
            <Link
              href={secondary.href}
              className="inline-flex items-center justify-center gap-2 rounded-xl border border-[rgba(var(--brand-ink-rgb),0.28)] px-8 py-4 text-[16px] font-semibold text-[var(--brand-ink)] transition-colors hover:bg-[rgba(var(--brand-ink-rgb),0.1)]"
            >
              {secondary.label}
            </Link>
          )}
        </div>
      </div>
    </section>
  );
}
