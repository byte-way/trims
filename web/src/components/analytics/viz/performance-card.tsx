"use client";

import { motion } from "framer-motion";
import { IconAward, IconShield, IconTrophy, IconUsers } from "@tabler/icons-react";
import { CHART_COLORS } from "./tokens";
import { InsightError } from "./insight-error";
import type { PerformanceResponse } from "@/lib/api";
import { cn } from "@/lib/utils";

interface PerformanceCardProps {
  data?: PerformanceResponse | null;
  loading?: boolean;
  /** The request failed; shown instead of "Performance data not available yet". */
  error?: boolean;
  onRetry?: () => void;
  retrying?: boolean;
  className?: string;
}

// 1st, 2nd, 3rd, 11th-13th, 21st... The suffix was always "th" ("1th", "22th").
function ordinalSuffix(n: number): string {
  const v = n % 100;
  if (v >= 11 && v <= 13) return "th";
  return n % 10 === 1 ? "st" : n % 10 === 2 ? "nd" : n % 10 === 3 ? "rd" : "th";
}

/**
 * Performance card: shows the per-link percentile rank vs other links,
 * average click score, bot %, and unique sessions.
 */
export function PerformanceCard({
  data,
  loading,
  error,
  onRetry,
  retrying,
  className,
}: PerformanceCardProps) {
  if (loading) {
    return (
      <div
        className={cn(
          "rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4",
          className,
        )}
      >
        <div className="h-4 w-32 rounded bg-[rgba(var(--wash-rgb),0.05)] animate-pulse" />
        <div className="mt-3 h-12 w-full rounded bg-[rgba(var(--wash-rgb),0.04)] animate-pulse" />
      </div>
    );
  }

  if (error && !data) {
    return <InsightError what="performance" onRetry={onRetry} retrying={retrying} className={className} />;
  }

  if (!data) {
    return (
      <div
        className={cn(
          "rounded-[10px] border border-dashed border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4",
          className,
        )}
      >
        <div className="flex flex-col items-center justify-center py-8 text-center">
          <div className="mb-2 flex h-9 w-9 items-center justify-center rounded-full border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.02)]">
            <IconTrophy size={14} className="text-[var(--text-400)]" />
          </div>
          <p className="text-[12px] font-medium text-[var(--text-200)]">
            Performance data not available yet
          </p>
          <p className="mt-1 max-w-[200px] text-[12px] text-[var(--text-300)]">
            Percentile ranking requires click history
          </p>
        </div>
      </div>
    );
  }

  const percentile = Math.max(0, Math.min(100, data.percentile_rank));
  // A percentile is only meaningful against a population. With two links that have
  // traffic, the busier one is the "100th percentile" and got badged Top performer:
  // true, and worth nothing. Below four peers the ranking is suppressed and the plain
  // position is shown instead.
  const peers = data.peer_count ?? 0;
  const rankIsMeaningful = peers >= 4;
  // Below four peers the number, the bar and the tier are all hidden: "1 of N
  // links" or "100th percentile" means nothing in a tiny field.
  //
  // `text` is the colour for words; `color` stays on icons and the bar. Amber
  // (#D97706), teal (#0D9488) and the tick grey are below 4.5:1 for the 11px label.
  const tier =
    !rankIsMeaningful
      ? { label: "Not ranked", color: CHART_COLORS.tick, text: "var(--text-300)", icon: IconUsers }
      : percentile >= 90
      ? { label: "Top performer", color: CHART_COLORS.warning, text: "var(--warning)", icon: IconTrophy }
      : percentile >= 75
        ? { label: "High performer", color: CHART_COLORS.secondary, text: CHART_COLORS.secondary, icon: IconAward }
        : percentile >= 50
          ? { label: "Above average", color: CHART_COLORS.primary, text: CHART_COLORS.primaryText, icon: IconAward }
          : { label: "Below average", color: CHART_COLORS.tick, text: "var(--text-300)", icon: IconUsers };
  const TierIcon = tier.icon;
  const rounded = Math.round(percentile);

  return (
    <div
      className={cn(
        "relative overflow-hidden rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4",
        className,
      )}
    >
      <div className="flex items-center justify-between">
        <div className="flex items-center gap-2.5">
          <span
            className="flex h-8 w-8 items-center justify-center rounded-[8px]"
            style={{
              background: `${tier.color}15`,
              boxShadow: `inset 0 0 0 1px ${tier.color}25`,
            }}
          >
            <TierIcon size={14} style={{ color: tier.color }} />
          </span>
          <div>
            <p className="text-[12px] font-medium leading-tight text-[var(--text-100)]">
              Performance
            </p>
            <p className="text-[11px] leading-tight text-[var(--text-300)]">
              Percentile rank vs all links
            </p>
          </div>
        </div>
        <span
          className="rounded-[3px] border px-1.5 py-px font-mono text-[11px] font-medium uppercase tracking-wider"
          style={{
            color: tier.text,
            borderColor: `${tier.color}40`,
            background: `${tier.color}10`,
          }}
        >
          {tier.label}
        </span>
      </div>

      {!rankIsMeaningful ? (
        <p className="mt-4 text-[12px] leading-relaxed text-[var(--text-300)]">
          {peers <= 1
            ? "This is the only link with traffic in this workspace, so there is nothing to rank it against yet."
            : `Only ${peers} links have traffic. A percentile needs at least 4 to compare against.`}
        </p>
      ) : (
      <>
      <div className="mt-4 flex items-baseline gap-2">
        <span
          className="font-mono text-[36px] font-semibold leading-none tracking-[-0.04em] tabular-nums"
          style={{ color: tier.text }}
        >
          {rounded}
          <span className="text-[20px] text-[var(--text-300)]">{ordinalSuffix(rounded)}</span>
        </span>
        <span className="text-[12px] text-[var(--text-300)]">percentile</span>
      </div>

      {/* Percentile bar */}
      <div className="mt-3">
        <div className="relative h-1.5 overflow-hidden rounded-full bg-[rgba(var(--wash-rgb),0.04)]">
          <motion.div
            initial={{ width: 0 }}
            animate={{ width: `${percentile}%` }}
            transition={{ duration: 0.8, ease: [0.16, 1, 0.3, 1] }}
            className="h-full rounded-full"
            style={{ background: tier.color }}
          />
          {/* 50/75/90 markers */}
          {[50, 75, 90].map((m) => (
            <span
              key={m}
              aria-hidden
              className="absolute top-0 h-full w-px bg-[rgba(var(--wash-rgb),0.08)]"
              style={{ left: `${m}%` }}
            />
          ))}
        </div>
        {/* Placed at their values. justify-between spread them evenly, so "50"
            sat at the quarter mark, away from its tick. */}
        <div aria-hidden className="relative mt-1 h-3.5 font-mono text-[11px] tabular-nums text-[var(--text-400)]">
          {[0, 50, 75, 90, 100].map((m) => (
            <span
              key={m}
              className="absolute top-0 -translate-x-1/2 first:translate-x-0 last:-translate-x-full"
              style={{ left: `${m}%` }}
            >
              {m}
            </span>
          ))}
        </div>
      </div>
      </>
      )}

      {/* Stats row */}
      <div className="mt-4 grid grid-cols-3 gap-2 border-t border-[rgba(var(--wash-rgb),0.04)] pt-3">
        <Stat
          label="Click score"
          value={data.avg_click_score.toFixed(2)}
        />
        <Stat
          label="Bot rate"
          value={`${data.bot_percentage.toFixed(1)}%`}
          color={
            data.bot_percentage > 25
              ? CHART_COLORS.danger
              : data.bot_percentage > 10
                // The text token: #D97706 is 3.2:1 for this 14px figure.
                ? "var(--warning)"
                : CHART_COLORS.secondary
          }
        />
        <Stat
          label="Sessions"
          value={data.unique_sessions.toLocaleString()}
        />
      </div>
    </div>
  );
}

function Stat({
  label,
  value,
  color,
}: {
  label: string;
  value: string;
  color?: string;
}) {
  return (
    <div>
      <div
        className="font-mono text-[14px] font-semibold leading-none tracking-tight tabular-nums text-[var(--text-100)]"
        style={color ? { color } : undefined}
      >
        {value}
      </div>
      <div className="mt-1 font-mono text-[11px] uppercase tracking-wider text-[var(--text-300)]">
        {label}
      </div>
    </div>
  );
}
