"use client";

import { motion } from "framer-motion";
import { CHART_COLORS } from "./tokens";

export interface FunnelStage {
  name: string;
  value: number;
}

interface FunnelChartProps {
  stages: FunnelStage[];
  /** Optional descriptive label shown beneath the headline metric */
  totalLabel?: string;
  className?: string;
}

/**
 * Custom SVG funnel: every URL shortener competitor uses generic chart-library
 * funnels (ugly trapezoids with bright colors). This is a proper trapezoid
 * funnel with violet gradient stages, drop-off badges, and conversion rates.
 */
export function FunnelChart({
  stages,
  totalLabel = "Overall conversion",
  className,
}: FunnelChartProps) {
  if (!stages.length) {
    return (
      <div className="flex flex-col items-center justify-center py-14 text-center">
        <div className="relative mb-4">
          {/* Decorative funnel shape */}
          <svg width="48" height="48" viewBox="0 0 48 48" fill="none" className="text-[var(--text-400)]">
            <path d="M8 8h32l-8 14v12l-4 6h-8l-4-6V22L8 8z" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" opacity="0.5" />
            <path d="M12 12h24l-6 10v10l-3 5h-6l-3-5V22l-6-10z" fill="rgba(167,139,250,0.06)" />
          </svg>
        </div>
        <p className="text-[12px] font-medium text-[var(--text-200)]">
          No conversion data yet
        </p>
        <p className="mt-1 max-w-[240px] text-[12px] text-[var(--text-300)]">
          Funnel data appears once your links receive clicks and conversion events are tracked
        </p>
      </div>
    );
  }

  const top = stages[0]?.value ?? 0;
  const max = Math.max(...stages.map((s) => s.value), 1);
  const overall = top > 0 ? (stages[stages.length - 1].value / top) * 100 : 0;

  return (
    <div className={className}>
      <div className="space-y-1">
        {stages.map((stage, i) => {
          const prev = i > 0 ? stages[i - 1] : null;
          const conversion =
            prev && prev.value > 0
              ? (stage.value / prev.value) * 100
              : 100;
          const dropoff =
            prev && prev.value > 0
              ? ((prev.value - stage.value) / prev.value) * 100
              : 0;

          const widthPct = (stage.value / max) * 100;
          // Each stage gets progressively darker violet
          const intensity = 1 - (i / Math.max(stages.length - 1, 1)) * 0.45;

          return (
            <div key={stage.name}>
              <div className="flex items-center justify-between gap-3 px-1 pb-1.5 pt-2">
                <div className="flex items-center gap-2 min-w-0">
                  <span className="font-mono text-[11px] tabular-nums text-[var(--text-300)]">
                    {String(i + 1).padStart(2, "0")}
                  </span>
                  <span className="truncate text-[12px] font-medium text-[var(--text-100)]">
                    {stage.name}
                  </span>
                </div>
                <div className="flex shrink-0 items-center gap-2 font-mono text-[12px] tabular-nums">
                  <span className="text-[var(--text-100)]">
                    {stage.value.toLocaleString()}
                  </span>
                  {i > 0 && (
                    <span
                      className={
                        conversion >= 50
                          ? "text-[var(--success)]"
                          : conversion >= 25
                            ? "text-[var(--warning)]"
                            : "text-[var(--danger)]"
                      }
                    >
                      {conversion.toFixed(1)}%
                    </span>
                  )}
                </div>
              </div>

              <div className="relative h-10 overflow-hidden rounded-[8px] bg-[rgba(var(--wash-rgb),0.025)]">
                <motion.div
                  initial={{ width: 0, opacity: 0 }}
                  animate={{ width: `${widthPct}%`, opacity: 1 }}
                  transition={{
                    duration: 0.7,
                    delay: i * 0.08,
                    ease: [0.16, 1, 0.3, 1],
                  }}
                  className="h-full rounded-[8px]"
                  style={{
                    background: `linear-gradient(90deg, rgba(167,139,250,${0.4 * intensity}) 0%, rgba(167,139,250,${0.7 * intensity}) 100%)`,
                    boxShadow: `inset 0 1px 0 rgba(255,255,255,0.1), 0 0 20px -4px rgba(167,139,250,${0.15 * intensity})`,
                  }}
                />
                {i > 0 && dropoff > 0 && (
                  <motion.div
                    initial={{ opacity: 0 }}
                    animate={{ opacity: 1 }}
                    transition={{ delay: 0.4 + i * 0.08, duration: 0.3 }}
                    className="absolute right-3 top-1/2 -translate-y-1/2 font-mono text-[11px] tabular-nums text-[var(--danger)]/70"
                  >
                    −{dropoff.toFixed(1)}%
                  </motion.div>
                )}
              </div>
            </div>
          );
        })}
      </div>

      {/* Overall conversion footer */}
      {stages.length >= 2 && (
        <div className="mt-5 flex items-center justify-between rounded-[8px] border border-[rgba(var(--wash-rgb),0.05)] bg-[rgba(var(--wash-rgb),0.015)] px-4 py-3">
          <span className="text-[12px] text-[var(--text-300)]">{totalLabel}</span>
          <div className="flex items-baseline gap-2 font-mono tabular-nums">
            <span
              className="text-[22px] font-bold tracking-[-0.04em]"
              style={{ color: CHART_COLORS.primary }}
            >
              {overall.toFixed(1)}%
            </span>
            <span className="text-[11px] text-[var(--text-300)]">
              {stages[stages.length - 1].value.toLocaleString()} / {top.toLocaleString()}
            </span>
          </div>
        </div>
      )}
    </div>
  );
}
