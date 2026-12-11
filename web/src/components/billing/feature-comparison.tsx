"use client";

import { Fragment } from "react";
import { IconCheck, IconMinus } from "@tabler/icons-react";
import { FEATURE_GROUPS, PRICING_TIERS, type FeatureValue } from "@/lib/pricing-data";
import { cn } from "@/lib/utils";

function Cell({ value, featured }: { value: FeatureValue; featured?: boolean }) {
  if (value === true) {
    return (
      <div className="flex justify-center">
        <IconCheck aria-hidden="true" className="h-4 w-4 text-[var(--brand)]" />
        <span className="sr-only">Included</span>
      </div>
    );
  }
  if (value === false) {
    return (
      <div className="flex justify-center">
        <IconMinus aria-hidden="true" className="h-4 w-4 text-[rgba(var(--text-300-rgb),0.4)]" />
        <span className="sr-only">Not included</span>
      </div>
    );
  }
  return (
    <div className={cn("text-center text-[12.5px] font-medium", featured ? "text-[var(--text-100)]" : "text-[var(--text-200)]")}>
      {value}
    </div>
  );
}

/** Full feature comparison table. Columns: Free, Pro, Business, Premium. */
export function FeatureComparison() {
  return (
    <div className="mx-auto max-w-5xl">
      <div className="mb-8 text-center">
        <h2 className="text-2xl font-bold tracking-tight sm:text-3xl">Compare every feature</h2>
        <p className="mt-2 text-sm text-[var(--text-300)]">Everything TRIMS offers, tier by tier.</p>
      </div>

      <div className="overflow-x-auto rounded-[var(--r-lg)] border border-[var(--border-subtle)]">
        <table className="w-full min-w-[640px] border-collapse">
          {/* Sticky-ish header with plan names */}
          <thead>
            <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-elevated)]">
              <th className="w-[34%] px-4 py-3 text-left text-[13px] font-semibold text-[var(--text-100)]">Features</th>
              {PRICING_TIERS.map((t) => (
                <th key={t.id} className={cn("px-3 py-3 text-center", t.featured && !t.upcoming && "bg-[rgba(var(--brand-rgb),0.06)]")}>
                  <div className={cn("text-[13px] font-semibold", t.featured && !t.upcoming ? "text-[var(--brand)]" : "text-[var(--text-100)]")}>{t.name}</div>
                  {t.upcoming ? (
                    <div className="mt-0.5 inline-block rounded-full border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-1.5 text-[11px] font-semibold uppercase tracking-wide text-[var(--text-300)]">Upcoming</div>
                  ) : (
                    <div className="text-[12px] font-normal text-[var(--text-300)]">
                      {t.price.monthly === 0 ? "Free" : `$${t.price.annual}/mo`}
                      {t.price.monthly > 0 && <div className="text-[11px]">billed yearly</div>}
                    </div>
                  )}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {FEATURE_GROUPS.map((group) => (
              <Fragment key={group.category}>
                <tr className="bg-[rgba(var(--bg-overlay-rgb),0.6)]">
                  <td colSpan={5} className="px-4 py-2 text-[12px] font-semibold uppercase tracking-wide text-[var(--text-300)]">
                    {group.category}
                  </td>
                </tr>
                {/* Row separator carries no /60: --border-subtle is already
                    rgba(255,255,255,0.06), and Tailwind drops an alpha modifier on a
                    var() colour, so the separator was rendering with no colour. */}
                {group.rows.map((row) => (
                  <tr key={row.label} className="border-b border-[var(--border-subtle)] last:border-b-0">
                    <td className="px-4 py-2.5 text-[13px] text-[var(--text-200)]">{row.label}</td>
                    {row.values.map((v, i) => (
                      <td key={i} className={cn("px-3 py-2.5", PRICING_TIERS[i]?.featured && "bg-[rgba(var(--brand-rgb),0.04)]")}>
                        <Cell value={v} featured={PRICING_TIERS[i]?.featured} />
                      </td>
                    ))}
                  </tr>
                ))}
              </Fragment>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
