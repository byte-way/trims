"use client";

import { type ComponentType } from "react";
import { motion } from "framer-motion";
import CountUp from "react-countup";
import { DeltaBadge } from "./delta-badge";
import { InlineSparkline } from "./inline-sparkline";
import { CHART_COLORS } from "./tokens";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "@/components/ui/tooltip";

// Tabler icons declare a richer prop type than `SVGProps<SVGSVGElement>`,
// so we accept any component that takes the basic styling props we care about.
type IconLike = ComponentType<{
  width?: number | string;
  height?: number | string;
  strokeWidth?: number | string;
  className?: string;
  size?: number | string;
}>;

interface StatCardProps {
  label: string;
  value: number;
  /** Pre-formatted display value (overrides value formatting) */
  displayValue?: string;
  /** Decimal percentage change vs prev period */
  delta?: number;
  /** Optional sparkline data */
  sparkline?: number[];
  icon: IconLike;
  format?: "number" | "percent" | "compact" | "decimal";
  /** Sparkline / icon accent color */
  accent?: string;
  /** Stagger index for entrance animation */
  index?: number;
  /** Inverse delta (lower is better) */
  inverseDelta?: boolean;
  /** Suffix appended after the value (e.g. "%") */
  suffix?: string;
  /** Tooltip explaining how the metric is computed */
  hint?: string;
  className?: string;
}

const formatters: Record<NonNullable<StatCardProps["format"]>, (n: number) => {
  end: number;
  decimals: number;
  suffix?: string;
}> = {
  number: (n) => ({ end: n, decimals: 0 }),
  decimal: (n) => ({ end: n, decimals: 1 }),
  percent: (n) => ({ end: n, decimals: 1, suffix: "%" }),
  compact: (n) => {
    if (n >= 1_000_000) return { end: n / 1_000_000, decimals: 2, suffix: "M" };
    if (n >= 10_000) return { end: n / 1_000, decimals: 1, suffix: "k" };
    return { end: n, decimals: 0 };
  },
};

/**
 * Hero KPI stat card. 4 of these go in a row at the top of the analytics page.
 * Anatomy:
 *   row 1: icon + label + delta pill
 *   row 2: large mono number (CountUp animated)
 *   row 3: 24px sparkline (optional)
 *
 * Matches the spec in section 4.
 */
export function StatCard({
  label,
  value,
  displayValue,
  delta,
  sparkline,
  icon: Icon,
  format = "number",
  accent = "#F3F1EC",
  index = 0,
  inverseDelta,
  suffix,
  hint,
  className,
}: StatCardProps) {
  const fmt = formatters[format](value);
  const formattedSuffix = suffix ?? fmt.suffix;

  return (
    <motion.div
      initial={{ opacity: 0, y: 6 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{
        delay: index * 0.05,
        duration: 0.3,
        ease: [0.16, 1, 0.3, 1],
      }}
      className={[
        "group relative overflow-hidden rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]",
        "px-4 py-3 transition-colors duration-200",
        "hover:border-[var(--border-default)]",
        className ?? "",
      ].join(" ")}
    >
      {/* Top row: icon + label.  Delta moves below the value on mobile. */}
      <div className="relative flex items-start gap-1.5">
        <Icon
          width={12}
          height={12}
          strokeWidth={1.5}
          className="shrink-0 mt-0.5 text-[var(--text-300)]"
        />
        {hint ? (
          // Own provider: StatCard also renders outside the dashboard layout
          // (public stats), where no TooltipProvider exists.
          <TooltipProvider delayDuration={150}>
            <Tooltip>
              <TooltipTrigger asChild>
                <span
                  tabIndex={0}
                  className="text-[11px] font-medium uppercase tracking-[0.07em] text-[var(--text-300)] leading-tight md:truncate flex-1 min-w-0 cursor-help underline decoration-dotted decoration-[var(--text-400)] underline-offset-2"
                >
                  {label}
                  <span className="sr-only"> ({hint})</span>
                </span>
              </TooltipTrigger>
              <TooltipContent className="max-w-[240px] text-[12px]">{hint}</TooltipContent>
            </Tooltip>
          </TooltipProvider>
        ) : (
          <span className="text-[11px] font-medium uppercase tracking-[0.07em] text-[var(--text-300)] leading-tight md:truncate flex-1 min-w-0">
            {label}
          </span>
        )}
        {/* Delta on desktop only sits up top */}
        <span className="hidden md:block shrink-0">
          <DeltaBadge delta={delta} inverse={inverseDelta} />
        </span>
      </div>

      {/* Number: paired with delta pill on mobile */}
      <div className="relative mt-1.5 flex items-baseline justify-between gap-2">
        {displayValue ? (
          <span className="font-mono text-[22px] font-semibold leading-tight tracking-[-0.03em] text-[var(--text-100)] tabular-nums">
            {displayValue}
          </span>
        ) : (
          <CountUp
            end={fmt.end}
            duration={1.2}
            decimals={fmt.decimals}
            separator=","
            suffix={formattedSuffix}
            preserveValue
            useEasing
            className="font-mono text-[22px] font-semibold leading-tight tracking-[-0.03em] text-[var(--text-100)] tabular-nums"
          />
        )}
        {/* Delta on mobile only, paired with value */}
        <span className="md:hidden shrink-0">
          <DeltaBadge delta={delta} inverse={inverseDelta} />
        </span>
      </div>

      {/* Sparkline (hidden when there's no data: saves ~28px of empty space) */}
      {sparkline && sparkline.length > 1 && (
        <div className="relative mt-2 h-5">
          <InlineSparkline
            data={sparkline}
            color={accent}
            height={20}
            width={120}
            strokeWidth={1.25}
          />
        </div>
      )}
    </motion.div>
  );
}

export function StatCardSkeleton({ index = 0 }: { index?: number }) {
  return (
    <motion.div
      initial={{ opacity: 0 }}
      animate={{ opacity: 1 }}
      transition={{ delay: index * 0.05 }}
      className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)] px-4 py-3"
    >
      <div className="flex items-center justify-between">
        <div className="h-2.5 w-20 rounded bg-[var(--bg-overlay)] animate-pulse" />
        <div className="h-3.5 w-10 rounded bg-[var(--bg-overlay)] animate-pulse" />
      </div>
      <div className="mt-1.5 h-5 w-20 rounded bg-[var(--bg-overlay)] animate-pulse" />
      <div className="mt-2 h-5 w-full rounded bg-[rgba(var(--bg-overlay-rgb),0.6)] animate-pulse" />
    </motion.div>
  );
}
