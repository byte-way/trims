import Link from "next/link";
import { pageMetadata } from "@/lib/seo";
import { MarketingShell, serif, Kicker } from "@/components/marketing/marketing-chrome";
import { PricingCards } from "@/components/billing/pricing-cards";
import { FeatureComparison } from "@/components/billing/feature-comparison";

/**
 * Public pricing page.
 *
 * It renders inside MarketingShell like every other content page, so the header,
 * footer, palette and type are the shared ones, and a visitor deciding whether to
 * pay sees the same site as on the homepage.
 *
 * Backend billing (checkout, plan resolution, gating) lives in the dashboard.
 */

// The root title template appends "| TRIMS", so titles here carry no brand
// suffix.
export const metadata = pageMetadata({
  title: "Pricing",
  description:
    "Start free with unlimited links. Compare every feature across Free, Pro, Business and Premium.",
  path: "/pricing",
});

export default function PricingPage() {
  return (
    <MarketingShell>
      <section className="mx-auto max-w-6xl px-5 sm:px-6 pt-20 pb-14 sm:pt-28">
        <div className="mx-auto max-w-2xl text-center">
          <div className="flex justify-center">
            <Kicker>Pricing</Kicker>
          </div>
          <h1
            className="mt-6"
            style={{ ...serif, fontWeight: 700, letterSpacing: "-0.025em", lineHeight: 1.05, fontSize: "clamp(36px, 6vw, 56px)" }}
          >
            Pricing you can predict.
          </h1>
          <p className="mx-auto mt-6 max-w-lg text-[17px] leading-[1.7] text-[var(--text-200)]">
            Start free and upgrade when the limits start to matter. Every plan includes unlimited
            links and unmetered redirects, and no card is needed to begin.
          </p>
        </div>

        <div className="mt-12">
          <PricingCards />
        </div>

        {/* No free trial at launch. A 30-day money-back guarantee removes the same
            purchase risk without adding a funnel step, and it is a promise we can
            honour on day one. */}
        <p className="mt-8 text-center text-[13px] text-[var(--text-300)]">
          30-day money-back guarantee &middot; cancel anytime &middot; prices in USD
        </p>
      </section>

      <section className="mx-auto max-w-6xl border-t border-[var(--border-subtle)] px-5 sm:px-6 py-16">
        <FeatureComparison />
      </section>

      {/* The guarantee is advertised above, so the policy behind it stays one click
          from the claim rather than only in the global footer. */}
      <section className="mx-auto max-w-6xl border-t border-[var(--border-subtle)] px-5 sm:px-6 py-10">
        <p className="text-[13px] text-[var(--text-300)]">
          Read the{" "}
          <Link href="/refunds" className="font-medium text-[var(--brand-soft)] hover:underline">
            refund policy
          </Link>{" "}
          or{" "}
          <Link href="/contact" className="font-medium text-[var(--brand-soft)] hover:underline">
            ask a question
          </Link>{" "}
          before you buy.
        </p>
      </section>
    </MarketingShell>
  );
}
