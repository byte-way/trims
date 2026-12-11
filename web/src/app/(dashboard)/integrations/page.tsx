"use client";

import Link from "next/link";
import { motion } from "framer-motion";
import {
  IconApi,
  IconArrowRight,
  IconClock,
  IconPlug,
  IconWebhook,
} from "@tabler/icons-react";
import {
  INTEGRATIONS,
  CATEGORY_ORDER,
  brandColorFor,
} from "@/lib/integrations/catalogue";
import { IntegrationLogo } from "@/components/integrations/integration-logo";

/**
 * Integrations: upcoming. This renders a read-only preview of the planned
 * catalogue instead of install buttons that would start a connection nobody can
 * finish.
 *
 * It shows:
 *   * the catalogue itself, grouped by category, so the roadmap is visible;
 *   * pointers to the two things that work today for wiring TRIMS into other
 *     systems: the REST API and outbound webhooks.
 *
 * The install flows in lib/integrations/{flows,use-installed}.ts are untouched;
 * they have no entry point while this is gated.
 */
export default function IntegrationsUpcomingPage() {
  // Preview ordering follows the roadmap grouping rather than install state.
  const byCategory = CATEGORY_ORDER.map((category) => ({
    category,
    items: INTEGRATIONS.filter((i) => i.category === category),
  })).filter((g) => g.items.length > 0);
  const plannedCount = INTEGRATIONS.filter((i) => i.comingSoon).length;

  return (
    <div className="space-y-8">
      {/* Header */}
      <div className="space-y-3">
        <div className="inline-flex items-center gap-1.5 rounded-full border border-[var(--border-default)] bg-[var(--bg-overlay)] px-2.5 py-0.5">
          <IconClock className="h-3 w-3 text-[var(--text-200)]" />
          <span className="text-[11px] font-semibold uppercase tracking-wider text-[var(--text-200)]">
            Upcoming
          </span>
        </div>
        <h1 className="text-2xl font-bold tracking-tight md:text-3xl">Integrations</h1>
        <p className="max-w-2xl text-sm text-[var(--text-300)]">
          One-click integrations are not available yet, apart from Google sign-in. The rest of this
          catalogue is what we plan to ship. Until then you can connect TRIMS to other systems with
          the REST API or outbound webhooks, both of which are live today.
        </p>
      </div>

      {/* What works today, so this page is not a dead end */}
      <div className="grid gap-3 sm:grid-cols-2">
        <Link
          href="/api-tokens"
          className="group flex items-start gap-3 rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4 transition-colors hover:border-[var(--border-default)]"
        >
          <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-overlay)]">
            <IconApi className="h-4 w-4 text-[var(--brand)]" />
          </span>
          <div className="min-w-0">
            <div className="flex items-center gap-1.5 text-[13.5px] font-semibold text-[var(--text-100)]">
              REST API
              <IconArrowRight className="h-3.5 w-3.5 text-[var(--text-300)] transition-transform group-hover:translate-x-0.5" />
            </div>
            <p className="mt-1 text-[12px] leading-relaxed text-[var(--text-300)]">
              Create links, pull analytics, and track leads and sales from your own code with a
              scoped token.
            </p>
          </div>
        </Link>

        <Link
          href="/webhooks"
          className="group flex items-start gap-3 rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4 transition-colors hover:border-[var(--border-default)]"
        >
          <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-overlay)]">
            <IconWebhook className="h-4 w-4 text-[var(--brand)]" />
          </span>
          <div className="min-w-0">
            <div className="flex items-center gap-1.5 text-[13.5px] font-semibold text-[var(--text-100)]">
              Outbound webhooks
              <IconArrowRight className="h-3.5 w-3.5 text-[var(--text-300)] transition-transform group-hover:translate-x-0.5" />
            </div>
            <p className="mt-1 text-[12px] leading-relaxed text-[var(--text-300)]">
              Receive signed HTTP callbacks on your own endpoint when links are created, updated,
              or deleted, and when leads and sales are tracked.
            </p>
          </div>
        </Link>
      </div>

      {/* Roadmap catalogue: presentation only, nothing here connects */}
      <div className="space-y-6">
        <div className="flex items-baseline gap-2">
          <h2 className="text-[15px] font-semibold text-[var(--text-100)]">On the roadmap</h2>
          <span className="font-mono text-[12px] text-[var(--text-300)] tabular-nums">
            {plannedCount} planned
          </span>
        </div>

        {byCategory.map((group, gi) => (
          <div key={group.category}>
            <div className="mb-2.5 flex items-center gap-2">
              <IconPlug className="h-3.5 w-3.5 text-[var(--text-300)]" />
              <span className="text-[12px] font-semibold uppercase tracking-[0.1em] text-[var(--text-300)]">
                {group.category}
              </span>
            </div>
            <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
              {group.items.map((integration, i) => (
                <motion.div
                  key={integration.slug}
                  initial={{ opacity: 0, y: 4 }}
                  animate={{ opacity: 1, y: 0 }}
                  transition={{ duration: 0.25, delay: Math.min(gi * 0.04 + i * 0.02, 0.4) }}
                  className="flex items-center gap-3 rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-3"
                >
                  <span
                    className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-[var(--border-subtle)]"
                    style={{ background: `${brandColorFor(integration.slug)}14` }}
                  >
                    <IntegrationLogo slug={integration.slug} name={integration.name} size="sm" />
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-[13px] font-medium text-[var(--text-100)]">
                      {integration.name}
                    </div>
                    <div className="truncate text-[12px] text-[var(--text-300)]">
                      {integration.description || integration.category}
                    </div>
                  </div>
                  {integration.comingSoon ? (
                    <span className="shrink-0 rounded-full border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-2 py-0.5 text-[11px] font-semibold uppercase tracking-wider text-[var(--text-300)]">
                      Coming soon
                    </span>
                  ) : (
                    <span className="shrink-0 rounded-full border border-[var(--border-subtle)] bg-[var(--success-subtle)] px-2 py-0.5 text-[11px] font-semibold uppercase tracking-wider text-[var(--success)]">
                      Available
                    </span>
                  )}
                </motion.div>
              ))}
            </div>
          </div>
        ))}
      </div>
    </div>
  );
}
