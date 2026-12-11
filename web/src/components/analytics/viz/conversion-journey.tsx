"use client";

import { motion } from "framer-motion";
import Link from "next/link";
import {
  IconArrowRight,
  IconCheck,
  IconClick,
  IconInfoCircle,
  IconRepeat,
  IconTarget,
  IconUsers,
} from "@tabler/icons-react";
import { CHART_COLORS } from "./tokens";
import type { FunnelStage } from "./funnel-chart";

/**
 * Conversion journey.
 *
 * The numbers are not one descending funnel (human clicks -> unique sessions ->
 * return visitors -> conversions), because that framing misleads in three ways:
 *
 *   1. Clicks -> sessions is a change of unit, not a drop-off. 329 clicks from 91
 *      people would read as "-72.3%", as though 238 people had been lost, when it
 *      says each visitor opened a link ~3.6 times, which is engagement.
 *   2. Returning visitors are a subset of visitors, not a later stage on the way
 *      to a purchase. 54 of 91 returning is a 59% return rate, a good result.
 *   3. Conversions divided by clicks dilutes the rate with repeat clicks from the
 *      same person.
 *
 * So the journey has an audience section (clicks, people, returners) with each
 * relationship labelled in plain language, and a separate conversion result
 * measured per person. When no conversion events exist the card says so and
 * points at setup instead of printing 0.0%.
 */

interface ConversionJourneyProps {
  /** Stages as returned by /api/analytics/funnels (name + value). */
  stages: FunnelStage[];
  className?: string;
}

function findStage(stages: FunnelStage[], ...needles: string[]): number | null {
  for (const needle of needles) {
    const hit = stages.find((s) => s.name.toLowerCase().includes(needle));
    if (hit) return hit.value;
  }
  return null;
}

const fmt = (n: number) => n.toLocaleString();

export function ConversionJourney({ stages, className }: ConversionJourneyProps) {
  const clicks = findStage(stages, "click") ?? 0;
  const visitors = findStage(stages, "session", "visitor", "unique") ?? 0;
  const returning = findStage(stages, "return") ?? 0;
  const conversions = findStage(stages, "conversion") ?? 0;

  if (!stages.length || clicks === 0) {
    return (
      <div className="flex flex-col items-center justify-center py-14 text-center">
        <div className="mb-3 flex h-10 w-10 items-center justify-center rounded-full border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.02)]">
          <IconTarget size={16} className="text-[var(--text-300)]" />
        </div>
        <p className="text-[12px] font-medium text-[var(--text-200)]">No journey data yet</p>
        <p className="mt-1 max-w-[240px] text-[12px] text-[var(--text-300)]">
          Share a link and this fills in as soon as the first click arrives.
        </p>
      </div>
    );
  }

  // Ratios, each expressed the way a person would say it out loud.
  const clicksPerVisitor = visitors > 0 ? clicks / visitors : 0;
  const returnRate = visitors > 0 ? (returning / visitors) * 100 : 0;
  // Per person, not per click: repeat clicks from one visitor must not dilute it.
  const conversionRate = visitors > 0 ? (conversions / visitors) * 100 : 0;

  const steps = [
    {
      key: "clicks",
      icon: IconClick,
      label: "Clicks",
      value: clicks,
      caption: "times your links were opened",
      tint: CHART_COLORS.tertiary,
    },
    {
      key: "visitors",
      icon: IconUsers,
      label: "People",
      value: visitors,
      caption: "distinct visitors behind those clicks",
      tint: CHART_COLORS.primary,
    },
    {
      key: "returning",
      icon: IconRepeat,
      label: "Came back",
      value: returning,
      caption: "returned for a second visit",
      tint: CHART_COLORS.secondary,
    },
  ];

  return (
    <div className={className}>
      {/* Audience journey */}
      <div className="grid gap-2 sm:grid-cols-[1fr_auto_1fr_auto_1fr] sm:items-stretch">
        {steps.map((step, i) => {
          const Icon = step.icon;
          return (
            <div key={step.key} className="contents">
              <motion.div
                initial={{ opacity: 0, y: 6 }}
                animate={{ opacity: 1, y: 0 }}
                transition={{ duration: 0.35, delay: i * 0.08 }}
                className="rounded-[10px] border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.015)] p-3.5"
              >
                <div className="flex items-center gap-1.5">
                  <Icon size={13} style={{ color: step.tint }} />
                  <span className="text-[11px] font-semibold uppercase tracking-[0.1em] text-[var(--text-300)]">
                    {step.label}
                  </span>
                </div>
                <div className="mt-1.5 font-mono text-[26px] font-bold leading-none tracking-[-0.04em] text-[var(--text-100)] tabular-nums">
                  {fmt(step.value)}
                </div>
                <p className="mt-1.5 text-[12px] leading-snug text-[var(--text-300)]">{step.caption}</p>
              </motion.div>

              {/* Relationship between this step and the next, in words. */}
              {i < steps.length - 1 && (
                <div className="flex items-center justify-center sm:flex-col sm:justify-center sm:px-1">
                  <IconArrowRight size={14} className="hidden text-[var(--text-400)] sm:block" />
                  <span className="rounded-full border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-2 py-0.5 font-mono text-[11px] text-[var(--text-200)] sm:mt-1.5">
                    {i === 0
                      ? `${clicksPerVisitor.toFixed(1)}x each`
                      : `${returnRate.toFixed(0)}% of them`}
                  </span>
                </div>
              )}
            </div>
          );
        })}
      </div>

      {/* Plain-language reading of the two ratios above, so nobody has to infer
          whether "3.6x" is good or bad. */}
      <p className="mt-2.5 flex items-start gap-1.5 text-[12px] leading-relaxed text-[var(--text-300)]">
        <IconInfoCircle size={13} className="mt-[1px] shrink-0 text-[var(--text-300)]" />
        <span>
          {visitors > 0 ? (
            <>
              On average each person opened a link{" "}
              <span className="text-[var(--text-200)]">{clicksPerVisitor.toFixed(1)} times</span>, and{" "}
              <span className="text-[var(--text-200)]">{returnRate.toFixed(0)}%</span> of them came back for
              another visit. More clicks per person means stronger interest, not lost traffic.
            </>
          ) : (
            <>Visitor-level figures appear once sessions are recorded.</>
          )}
        </span>
      </p>

      {/* Conversion result */}
      <div className="mt-4 rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4">
        {conversions > 0 ? (
          <div className="flex flex-wrap items-end justify-between gap-3">
            <div>
              <div className="flex items-center gap-1.5">
                <IconTarget size={13} style={{ color: CHART_COLORS.secondary }} />
                <span className="text-[11px] font-semibold uppercase tracking-[0.1em] text-[var(--text-300)]">
                  Converted
                </span>
              </div>
              <p className="mt-1.5 text-[12px] text-[var(--text-300)]">
                {fmt(conversions)} of {fmt(visitors)} people completed a tracked goal
              </p>
            </div>
            <div className="flex items-baseline gap-2 font-mono tabular-nums">
              <span
                className="text-[30px] font-bold leading-none tracking-[-0.04em]"
                style={{ color: CHART_COLORS.secondary }}
              >
                {conversionRate.toFixed(1)}%
              </span>
              <span className="text-[11px] text-[var(--text-300)]">per person</span>
            </div>
          </div>
        ) : (
          // 0 conversions is almost always "not wired up yet", not "everyone
          // bounced". Saying that outright is more useful than a red 0.0%.
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="min-w-0">
              <div className="flex items-center gap-1.5">
                <IconTarget size={13} className="text-[var(--text-300)]" />
                <span className="text-[11px] font-semibold uppercase tracking-[0.1em] text-[var(--text-300)]">
                  Conversions
                </span>
              </div>
              <p className="mt-1.5 max-w-[420px] text-[12px] leading-relaxed text-[var(--text-300)]">
                No conversion events recorded in this period. Conversions are only counted once you
                tell TRIMS what counts as a goal: a signup, a purchase, or any event you send.
              </p>
            </div>
            <Link
              href="/conversions"
              className="inline-flex shrink-0 items-center gap-1.5 rounded-[7px] border border-[var(--border-default)] bg-[rgba(var(--wash-rgb),0.03)] px-3 py-1.5 text-[12px] font-medium text-[var(--text-100)] transition-colors hover:bg-[rgba(var(--wash-rgb),0.07)]"
            >
              <IconCheck size={13} /> Set up tracking
            </Link>
          </div>
        )}
      </div>
    </div>
  );
}
