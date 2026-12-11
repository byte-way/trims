"use client";

import { useState } from "react";
import Link from "next/link";
import { IconArrowRight, IconCheck } from "@tabler/icons-react";
import { PRICING_TIERS } from "@/lib/pricing-data";
import { useAuth } from "@/lib/auth-context";

const focusStyles =
  "focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-[var(--text-100)]";

export function HomepagePricing() {
  const [billingPeriod, setBillingPeriod] = useState<"monthly" | "annual">("monthly");
  // /billing is right for a signed-in visitor. A signed-out one was sent through it
  // to the sign-in page ("Welcome back"), although most people here have no account.
  // Sign-up keeps ?next=/billing and onboarding ends on billing. While the session
  // check runs the link stays /billing, which still works in both states.
  const { user, loading: authLoading } = useAuth();
  const paidHref = !authLoading && !user ? `/signup?next=${encodeURIComponent("/billing")}` : "/billing";

  return (
    <section
      id="pricing"
      aria-labelledby="homepage-pricing-heading"
      className="scroll-mt-24 border-t border-[var(--border-subtle)] bg-[var(--bg-base)] tracking-normal text-[var(--text-100)]"
    >
      <div className="mx-auto min-w-0 max-w-6xl px-5 py-20 sm:px-6 sm:py-28">
        <div className="mb-10 flex min-w-0 flex-col gap-8 md:mb-12 md:flex-row md:items-end md:justify-between">
          <div className="min-w-0 max-w-xl">
            <p className="text-[12px] font-semibold uppercase tracking-[0.18em] text-[var(--text-300)]">Plans that grow with you</p>
            <h2 id="homepage-pricing-heading" className="mt-4 break-words text-[36px] font-semibold leading-[1.12] tracking-[-0.045em] sm:text-[48px]">
              Start small. Think bigger.
            </h2>
            <p className="mt-4 max-w-lg text-base leading-relaxed text-[var(--text-200)]">
              A free home for your links. More insight and control when you need it.
            </p>
          </div>
          <div className="flex min-w-0 flex-col items-start gap-3 md:items-end">
            <div
              role="group"
              aria-label="Billing period"
              className="grid w-full min-w-0 max-w-xs grid-cols-2 gap-1 rounded-full border border-[var(--border-default)] bg-[var(--bg-elevated)] p-1 md:w-56"
            >
              {(["monthly", "annual"] as const).map((period) => (
                <button
                  key={period}
                  type="button"
                  aria-pressed={billingPeriod === period}
                  onClick={() => setBillingPeriod(period)}
                  className={`${focusStyles} min-h-11 min-w-0 rounded-full px-4 py-2 text-sm font-medium transition-colors ${
                    billingPeriod === period
                      ? "bg-[var(--brand)] text-[var(--brand-ink)]"
                      : "text-[var(--text-200)] hover:bg-[var(--bg-elevated)] hover:text-[var(--text-100)]"
                  }`}
                >
                  {period === "monthly" ? "Monthly" : "Yearly"}
                </button>
              ))}
            </div>
            <p className="px-1 text-sm text-[var(--text-300)]">Save with yearly billing</p>
          </div>
        </div>

        <div className="grid min-w-0 grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
          {PRICING_TIERS.map((tier) => {
            const isFree = tier.id === "free";
            const price = tier.price[billingPeriod];
            const total = billingPeriod === "annual" ? price * 12 : price;
            const mutedText = tier.featured ? "text-[var(--bg-base)] opacity-80" : "text-[var(--text-200)]";
            const subtleText = tier.featured ? "text-[var(--bg-base)] opacity-70" : "text-[var(--text-300)]";
            const ctaFocus = tier.featured
              ? "focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-[var(--bg-base)]"
              : focusStyles;
            const ctaStyles = `${ctaFocus} flex min-h-12 min-w-0 items-center justify-center gap-2 rounded-xl border px-3 py-3 text-center text-[15px] font-semibold transition-colors`;

            return (
              <article
                key={tier.id}
                aria-labelledby={`homepage-plan-${tier.id}`}
                className={`row-span-4 grid min-w-0 grid-rows-subgrid gap-y-0 rounded-[20px] border p-5 xl:p-6 ${
                  tier.featured
                    ? "border-[var(--text-100)] bg-[var(--text-100)] text-[var(--bg-base)] shadow-[0_18px_50px_-30px_rgba(0,0,0,0.3)]"
                    : "border-[var(--border-default)] bg-[var(--bg-elevated)]"
                }`}
              >
                <div className="min-w-0">
                  <div className="flex min-h-7 min-w-0 flex-wrap items-center justify-between gap-2">
                    <h3 id={`homepage-plan-${tier.id}`} className="min-w-0 break-words text-xl font-semibold tracking-tight">
                      {tier.name}
                    </h3>
                    {(tier.upcoming || tier.featured) && (
                      <span className={`rounded-full border px-2.5 py-1 text-[12px] font-medium leading-none ${tier.featured ? "border-[rgba(var(--bg-base-rgb),0.2)] bg-[rgba(var(--bg-base-rgb),0.08)] text-[var(--bg-base)]" : "border-[var(--border-default)] bg-[var(--bg-base)] text-[var(--text-200)]"}`}>
                        {tier.upcoming ? "Upcoming" : "Featured"}
                      </span>
                    )}
                  </div>
                  <p className={`mt-3 min-w-0 break-words text-[15px] leading-6 ${mutedText}`}>
                    {tier.tagline}
                  </p>
                </div>

                <div aria-live="polite" aria-atomic="true" className="my-7 min-w-0">
                  <p className={`mb-2 text-[13px] font-medium leading-5 ${subtleText}`}>
                    <span className="sr-only">{tier.name}: </span>
                    {tier.upcoming ? "Proposed pricing" : isFree ? "Free forever" : "Available now"}
                  </p>
                  <p className="flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-1">
                    <span className="break-all text-[44px] font-semibold leading-tight tracking-[-0.05em] tabular-nums">${price}</span>
                    <span className={`text-sm ${mutedText}`}>
                      {isFree ? "forever" : "/month"}
                    </span>
                  </p>
                  <p className={`mt-2 min-h-10 break-words text-sm leading-5 tabular-nums ${subtleText}`}>
                    {isFree
                      ? "No payment required."
                      : tier.upcoming
                        ? `$${total}/${billingPeriod === "annual" ? "year" : "month"} total, proposed`
                        : `$${total} billed ${billingPeriod === "annual" ? "annually" : "monthly"}`}
                  </p>
                </div>

                {tier.upcoming ? (
                  <button
                    type="button"
                    disabled
                    aria-describedby="homepage-upcoming-notice"
                    className={`${ctaStyles} cursor-not-allowed border-[var(--border-subtle)] bg-[var(--bg-overlay)] text-[var(--text-300)]`}
                  >
                    <span className="min-w-0 break-words">{tier.cta}</span>
                  </button>
                ) : (
                  <Link
                    href={isFree ? "/signup" : paidHref}
                    className={`${ctaStyles} ${
                      tier.featured
                        ? "border-[var(--bg-base)] bg-[var(--bg-base)] text-[var(--text-100)] hover:opacity-90"
                        : "border-[var(--text-100)] bg-[var(--text-100)] text-[var(--bg-base)] hover:opacity-90"
                    }`}
                  >
                    <span className="min-w-0 break-words">{tier.cta}</span>
                    <IconArrowRight aria-hidden="true" className="h-4 w-4 shrink-0" />
                  </Link>
                )}

                <div className={`mt-6 min-w-0 border-t pt-6 ${tier.featured ? "border-[rgba(var(--bg-base-rgb),0.2)]" : "border-[var(--border-default)]"}`}>
                  <p className="break-words text-[15px] font-semibold leading-6">{tier.highlight}</p>
                  {tier.inherits && (
                    <p className={`mt-2 break-words text-[15px] leading-6 ${mutedText}`}>Everything in {tier.inherits}, plus:</p>
                  )}
                  <ul className="mt-4 space-y-3">
                    {tier.features.map((feature) => (
                      <li key={feature} className={`flex min-w-0 items-start gap-2 text-[15px] leading-6 ${mutedText}`}>
                        <IconCheck aria-hidden="true" className="mt-1 h-4 w-4 shrink-0" />
                        <span className="min-w-0 break-words">{feature}</span>
                      </li>
                    ))}
                  </ul>
                </div>
              </article>
            );
          })}
        </div>

        {PRICING_TIERS.some((tier) => tier.upcoming) && (
          <p id="homepage-upcoming-notice" className="mt-6 max-w-3xl break-words text-sm leading-6 text-[var(--text-300)]">
            Upcoming plans, features and pricing are proposed and subject to change. These plans are not yet available to purchase.
          </p>
        )}

        <div className="mt-7 flex min-w-0 flex-wrap items-center justify-between gap-x-6 gap-y-2 border-t border-[var(--border-subtle)] pt-5 text-[15px]">
          <Link href="/pricing" className={`${focusStyles} inline-flex min-h-11 min-w-0 items-center gap-2 py-2 font-medium underline decoration-[var(--border-default)] underline-offset-4 hover:decoration-current`}>
            <span className="min-w-0 break-words">Compare all plan details</span>
            <IconArrowRight aria-hidden="true" className="h-4 w-4 shrink-0" />
          </Link>
          <Link href="/refunds" className={`${focusStyles} inline-flex min-h-11 items-center py-2 text-[var(--text-200)] underline decoration-[var(--border-default)] underline-offset-4 hover:text-[var(--text-100)]`}>
            Paid plan refund policy
          </Link>
        </div>
      </div>
    </section>
  );
}
