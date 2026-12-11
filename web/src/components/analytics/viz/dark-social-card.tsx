"use client";

import { useMemo } from "react";
import { motion } from "framer-motion";
import { IconMessageCircle2 } from "@tabler/icons-react";
import { CHART_COLORS } from "./tokens";
import { InsightError } from "./insight-error";
import type { DarkSocialResponse } from "@/lib/api";
import { cn } from "@/lib/utils";

interface DarkSocialCardProps {
  data?: DarkSocialResponse | null;
  loading?: boolean;
  /** The request failed; shown instead of "No dark social traffic". */
  error?: boolean;
  onRetry?: () => void;
  retrying?: boolean;
  className?: string;
}

const SOURCE_LABELS: Record<string, string> = {
  whatsapp: "WhatsApp",
  imessage: "iMessage",
  telegram: "Telegram",
  signal: "Signal",
  email: "Email",
  slack: "Slack",
  discord: "Discord",
  unknown: "Unknown",
  other: "Other",
};

const SOURCE_COLORS: Record<string, string> = {
  whatsapp: "#25D366",
  imessage: "#34D399",
  telegram: "#229ED9",
  signal: "#3A76F0",
  email: CHART_COLORS.primary,
  slack: "#4A154B",
  discord: "#5865F2",
  unknown: CHART_COLORS.tick,
  other: CHART_COLORS.tertiary,
};

/**
 * Dark social card: shows the percentage of dark-social traffic and a
 * stacked breakdown by inferred source (WhatsApp, iMessage, Telegram, etc.)
 */
export function DarkSocialCard({
  data,
  loading,
  error,
  onRetry,
  retrying,
  className,
}: DarkSocialCardProps) {
  const sources = useMemo(() => {
    if (!data?.sources) return [];
    return Object.entries(data.sources)
      .map(([key, value]) => ({
        key,
        label: SOURCE_LABELS[key] ?? key,
        value: Number(value) || 0,
        color: SOURCE_COLORS[key] ?? CHART_COLORS.tick,
      }))
      .filter((s) => s.value > 0)
      .sort((a, b) => b.value - a.value);
  }, [data]);

  const total = sources.reduce((s, x) => s + x.value, 0);

  if (loading) {
    return (
      <div
        className={cn(
          "rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4",
          className,
        )}
      >
        <div className="h-4 w-32 rounded bg-[rgba(var(--wash-rgb),0.05)] animate-pulse" />
        <div className="mt-3 h-8 w-24 rounded bg-[rgba(var(--wash-rgb),0.04)] animate-pulse" />
        <div className="mt-3 h-2 w-full rounded bg-[rgba(var(--wash-rgb),0.04)] animate-pulse" />
      </div>
    );
  }

  if (error && !data) {
    return <InsightError what="dark social traffic" onRetry={onRetry} retrying={retrying} className={className} />;
  }

  const pct = data?.dark_social_pct ?? 0;

  return (
    <div
      className={cn(
        "relative overflow-hidden rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4",
        className,
      )}
    >
      <div className="flex items-center gap-2.5">
        <span
          className="flex h-8 w-8 items-center justify-center rounded-[8px]"
          style={{
            background: `${CHART_COLORS.primary}15`,
            boxShadow: `inset 0 0 0 1px ${CHART_COLORS.primary}25`,
          }}
        >
          <IconMessageCircle2
            size={14}
            style={{ color: CHART_COLORS.primary }}
          />
        </span>
        <div>
          <p className="text-[12px] font-medium leading-tight text-[var(--text-100)]">
            Dark social
          </p>
          <p className="text-[11px] leading-tight text-[var(--text-300)]">
            Private messaging & email shares
          </p>
        </div>
      </div>

      <div className="mt-4 flex items-baseline gap-2">
        <span className="font-mono text-[28px] font-semibold leading-none tracking-[-0.04em] text-[var(--text-100)] tabular-nums">
          {pct.toFixed(1)}%
        </span>
        <span className="text-[12px] text-[var(--text-300)]">
          of{" "}
          <span className="text-[var(--text-200)] tabular-nums">
            {(data?.total_clicks ?? 0).toLocaleString()}
          </span>{" "}
          clicks
        </span>
      </div>

      {/* Stacked bar */}
      {sources.length > 0 && total > 0 && (
        <>
          <div className="mt-4 flex h-2 overflow-hidden rounded-full bg-[rgba(var(--wash-rgb),0.04)]">
            {sources.map((s, i) => {
              const w = (s.value / total) * 100;
              return (
                <motion.div
                  key={s.key}
                  initial={{ width: 0 }}
                  animate={{ width: `${w}%` }}
                  transition={{
                    duration: 0.6,
                    delay: i * 0.05,
                    ease: [0.16, 1, 0.3, 1],
                  }}
                  className="h-full"
                  style={{ background: s.color }}
                  title={`${s.label}: ${s.value} clicks`}
                />
              );
            })}
          </div>

          <div className="mt-3 grid grid-cols-2 gap-x-3 gap-y-1.5 sm:grid-cols-3">
            {sources.slice(0, 6).map((s) => (
              <div
                key={s.key}
                className="flex items-center justify-between gap-2 text-[12px]"
              >
                <span className="flex min-w-0 items-center gap-1.5 text-[var(--text-200)]">
                  <span
                    className="h-1.5 w-1.5 shrink-0 rounded-full"
                    style={{ background: s.color }}
                  />
                  <span className="truncate">{s.label}</span>
                </span>
                <span className="font-mono tabular-nums text-[var(--text-300)]">
                  {s.value}
                </span>
              </div>
            ))}
          </div>
        </>
      )}

      {sources.length === 0 && (
        <p className="mt-3 text-[12px] text-[var(--text-300)]">
          No dark social traffic detected in this period.
        </p>
      )}
    </div>
  );
}
