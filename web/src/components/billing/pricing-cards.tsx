"use client";

import { useState } from "react";
import Link from "next/link";
import { IconCheck, IconArrowRight } from "@tabler/icons-react";
import { cn } from "@/lib/utils";
import { PRICING_TIERS } from "@/lib/pricing-data";
import { useAuth } from "@/lib/auth-context";
import {
  FOUNDING_MONTHLY_PRICE, FOUNDING_MONTHS, isFoundingOfferActive,
} from "@/lib/founding-offer";

/** Feature-full pricing cards: sleek dark cards with a violet-accent featured tier. */
export function PricingCards() {
  const [annual, setAnnual] = useState(true);
  const { user, loading: authLoading } = useAuth();
  const paidHref = !authLoading && !user ? `/signup?next=${encodeURIComponent("/billing")}` : "/billing";
  // Tracks the billing toggle: monthly and annual have separate Paddle discounts
  // and either can be retired on its own, so the banner should follow whichever
  // period the visitor is looking at.
  const founding = isFoundingOfferActive(annual);

  return (
    <div>
      {founding && (
        <div className="mx-auto mb-8 flex max-w-xl items-center justify-center gap-2 rounded-full border border-[#C4BFB6]/40 bg-[var(--brand-soft)]/[0.08] px-4 py-2 text-center text-[13px] text-[var(--text-200)]">
          <span className="rounded-full bg-[var(--brand-soft)] px-2 py-0.5 text-[11px] font-bold tracking-wide text-[var(--brand-ink)]">
            FOUNDING
          </span>
          <span>
            Founding members get Pro at{" "}
            <strong className="text-[var(--text-100)]">${FOUNDING_MONTHLY_PRICE}/mo</strong> for {FOUNDING_MONTHS} months
          </span>
        </div>
      )}
      {/* Monthly / Annual toggle */}
      <div className="flex justify-center">
        <div className="inline-flex items-center gap-1 rounded-full border border-[rgba(var(--wash-rgb),0.1)] bg-[rgba(var(--wash-rgb),0.02)] p-1">
          <button type="button" aria-pressed={!annual} onClick={() => setAnnual(false)}
            className={cn("rounded-full px-5 py-2 text-sm font-medium transition-all", !annual ? "bg-[var(--brand)] text-[var(--brand-ink)]" : "text-[var(--text-200)] hover:text-[var(--text-100)]")}>
            Monthly
          </button>
          <button type="button" aria-pressed={annual} onClick={() => setAnnual(true)}
            className={cn("rounded-full px-5 py-2 text-sm font-medium transition-all", annual ? "bg-[var(--brand)] text-[var(--brand-ink)]" : "text-[var(--text-200)] hover:text-[var(--text-100)]")}>
            Annual <span className="ml-1 text-xs text-[var(--brand-soft)]">-20%</span>
          </button>
        </div>
      </div>

      <div className="mt-12 grid gap-4 md:grid-cols-2 lg:grid-cols-4">
        {PRICING_TIERS.map((plan) => {
          const price = plan.price.monthly === 0 ? "Free" : `$${annual ? plan.price.annual : plan.price.monthly}`;
          const period = plan.price.monthly > 0 ? "/mo" : "";
          const upcoming = plan.upcoming;
          const feat = plan.featured && !upcoming;
          return (
            <div key={plan.id}
              className={cn(
                "relative flex flex-col rounded-3xl border p-7",
                feat
                  // The recommended plan is marked by an ink border and a
                  // lighter surface, with no glow.
                  ? "border-[#C4BFB6]/60 bg-[var(--bg-overlay)]"
                  : "border-[rgba(var(--wash-rgb),0.12)] bg-[var(--bg-overlay)]",
                upcoming && "opacity-70",
              )}>
              {feat && (
                <div className="absolute -top-3 left-1/2 -translate-x-1/2 whitespace-nowrap rounded-full bg-[var(--brand-soft)] px-4 py-1 text-[11px] font-bold tracking-widest text-[var(--brand-ink)]">
                  MOST POPULAR
                </div>
              )}
              {upcoming && (
                <div className="absolute -top-3 left-1/2 -translate-x-1/2 whitespace-nowrap rounded-full border border-[rgba(var(--wash-rgb),0.15)] bg-[var(--bg-overlay)] px-4 py-1 text-[11px] font-bold tracking-widest text-[var(--text-200)]">
                  UPCOMING
                </div>
              )}
              <div className="text-2xl font-semibold text-[var(--text-100)]">{plan.name}</div>
              <div className="mt-1 text-sm text-[var(--text-200)]">{plan.tagline}</div>

              <div className="my-6">
                <span className="text-5xl font-semibold tracking-tighter text-[var(--text-100)]">{price}</span>
                {period && <span className="text-[var(--text-200)]">{period}</span>}
                {!upcoming && annual && plan.price.monthly > 0 && (
                  <div className="mt-1.5 text-xs text-[var(--text-200)]">
                    <span className="mr-1.5">Billed yearly</span>
                    <span className="line-through">${plan.price.monthly}/mo</span>
                    <span className="ml-1.5 text-[var(--brand-soft)]">Save ${Math.round((plan.price.monthly - plan.price.annual) * 12)}/yr</span>
                  </div>
                )}
                {upcoming && <div className="mt-1.5 text-xs text-[var(--text-200)]">planned pricing</div>}
              </div>

              {upcoming ? (
                <div className="inline-flex w-full items-center justify-center gap-1.5 rounded-2xl border border-[rgba(var(--wash-rgb),0.12)] bg-[rgba(var(--wash-rgb),0.03)] py-3 text-sm font-semibold text-[var(--text-200)] cursor-default">
                  Upcoming
                </div>
              ) : (
                // Paid tiers go to /billing; only Free goes to /signup.
                //
                // Sending a signed-in visitor to /signup is a dead end: the
                // middleware bounces authenticated users off auth-only routes, so
                // the upgrade CTA dumped them on the dashboard. /billing is right
                // when signed in. A signed-out visitor goes to sign-up with
                // ?next=/billing instead of the "Welcome back" sign-in page, the
                // same as the homepage card; while the session
                // check runs the link stays /billing, which works in both states.
                <Link href={plan.price.monthly === 0 ? "/signup" : paidHref}
                  className={cn(
                    "inline-flex w-full items-center justify-center gap-1.5 rounded-2xl py-3 text-sm font-semibold transition-all active:scale-[0.98]",
                    feat ? "bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]" : "border border-[rgba(var(--wash-rgb),0.15)] text-[var(--text-100)] hover:bg-[rgba(var(--wash-rgb),0.04)]",
                  )}>
                  {plan.cta} <IconArrowRight className="h-4 w-4" />
                </Link>
              )}

              {plan.inherits && (
                <p className="mt-7 text-[13px] font-semibold text-[var(--text-100)]">Everything in {plan.inherits}, plus:</p>
              )}
              <ul className={cn("flex-1 space-y-2.5 text-sm", plan.inherits ? "mt-3" : "mt-7")}>
                {plan.features.map((f) => (
                  <li key={f} className="flex items-start gap-2 text-[var(--text-200)]">
                    <IconCheck className="mt-0.5 h-4 w-4 shrink-0 text-[var(--brand-soft)]" /> {f}
                  </li>
                ))}
              </ul>
            </div>
          );
        })}
      </div>
    </div>
  );
}
