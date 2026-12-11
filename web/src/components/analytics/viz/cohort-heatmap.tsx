"use client";

import { useMemo } from "react";
import { motion } from "framer-motion";
import { scaleSequential } from "d3-scale";
import { interpolateRgb } from "d3-interpolate";
import { CHART_COLORS } from "./tokens";
import { lastReachedWeek } from "./cohort-weeks";
import type { CohortResponse } from "@/lib/api";

// Cell text. The ramp runs from a pale grey to teal-600 in both themes (d3 needs
// literal colours), and dark ink passes AA across all of it (4.8:1 on the
// darkest cell). The old near-white text was 1.2–1.9:1 on the pale cells.
const CELL_INK = "#18181B";
const CELL_INK_MUTED = "#52525B";

interface CohortHeatmapProps {
  cohorts?: CohortResponse[];
  loading?: boolean;
  /** Cell width in px (default 56) */
  cellWidth?: number;
  /** Cell height in px (default 28) */
  cellHeight?: number;
  className?: string;
}

/**
 * GitHub-style cohort retention heatmap. Rows = cohort start dates,
 * columns = weeks since cohort start, cells = retention %.
 */
export function CohortHeatmap({
  cohorts,
  loading,
  cellWidth = 56,
  cellHeight = 26,
  className,
}: CohortHeatmapProps) {
  const sorted = useMemo(
    () =>
      [...(cohorts ?? [])].sort((a, b) =>
        a.cohortLabel.localeCompare(b.cohortLabel),
      ),
    [cohorts],
  );

  const periodLabels =
    sorted[0]?.periodLabels ??
    Array.from({ length: 8 }, (_, i) => `Week ${i}`);

  const colorScale = useMemo(
    () =>
      scaleSequential<string>(
        interpolateRgb(CHART_COLORS.mapEmpty, CHART_COLORS.primary),
      ).domain([0, 100]),
    [],
  );

  if (loading) {
    return (
      <div className={className}>
        <div className="space-y-1">
          {Array.from({ length: 6 }).map((_, i) => (
            <div
              key={i}
              className="h-6 rounded bg-[rgba(var(--wash-rgb),0.025)] animate-pulse"
            />
          ))}
        </div>
      </div>
    );
  }

  if (!sorted.length) {
    return (
      <div className={className}>
        <div className="flex flex-col items-center justify-center py-14 text-center">
          <svg width="44" height="44" viewBox="0 0 44 44" fill="none" className="mb-3 text-[var(--text-400)]">
            <rect x="4" y="4" width="8" height="8" rx="2" fill="rgba(167,139,250,0.08)" stroke="currentColor" strokeWidth="0.5" />
            <rect x="14" y="4" width="8" height="8" rx="2" fill="rgba(167,139,250,0.15)" stroke="currentColor" strokeWidth="0.5" />
            <rect x="24" y="4" width="8" height="8" rx="2" fill="rgba(167,139,250,0.06)" stroke="currentColor" strokeWidth="0.5" />
            <rect x="4" y="14" width="8" height="8" rx="2" fill="rgba(167,139,250,0.12)" stroke="currentColor" strokeWidth="0.5" />
            <rect x="14" y="14" width="8" height="8" rx="2" fill="rgba(167,139,250,0.04)" stroke="currentColor" strokeWidth="0.5" />
            <rect x="24" y="14" width="8" height="8" rx="2" fill="rgba(167,139,250,0.02)" stroke="currentColor" strokeWidth="0.5" />
            <rect x="4" y="24" width="8" height="8" rx="2" fill="rgba(167,139,250,0.06)" stroke="currentColor" strokeWidth="0.5" />
          </svg>
          <p className="text-[12px] font-medium text-[var(--text-200)]">No cohort data yet</p>
          <p className="mt-1 max-w-[220px] text-[12px] text-[var(--text-300)]">
            Cohort retention appears after visitors return across multiple periods
          </p>
        </div>
      </div>
    );
  }

  // With a single period every cell is week 0, which is 100% by definition. The
  // grid is still rendered (the cohort sizes are real information) but it gets a
  // note, because a column of identical 100% badges otherwise looks like a bug.
  const singlePeriod = periodLabels.length <= 1;

  return (
    <div className={className}>
      {singlePeriod && (
        <p className="mb-3 rounded-[8px] border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.02)] px-3 py-2 text-[12px] leading-relaxed text-[var(--text-200)]">
          Only week 0 exists so far, and every cohort is 100% in its own first week. Once these
          cohorts age into a second week, the columns to the right will show how many visitors
          actually came back.
        </p>
      )}
      <div className="overflow-x-auto pb-2">
        {/* Header */}
        <div
          className="grid"
          style={{
            gridTemplateColumns: `120px 60px repeat(${periodLabels.length}, ${cellWidth}px)`,
            gap: 2,
            marginBottom: 4,
          }}
        >
          <div className="font-mono text-[11px] uppercase tracking-[0.08em] text-[var(--text-300)]">
            Cohort
          </div>
          <div className="text-right font-mono text-[11px] uppercase tracking-[0.08em] text-[var(--text-300)]">
            Size
          </div>
          {periodLabels.map((p) => (
            <div
              key={p}
              className="text-center font-mono text-[11px] tabular-nums text-[var(--text-300)]"
            >
              {p}
            </div>
          ))}
        </div>

        {/* Rows */}
        <div className="space-y-[2px]">
          {sorted.map((row, ri) => (
            <motion.div
              key={row.cohortLabel}
              initial={{ opacity: 0, y: 4 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ delay: ri * 0.03, duration: 0.25 }}
              className="grid"
              style={{
                gridTemplateColumns: `120px 60px repeat(${periodLabels.length}, ${cellWidth}px)`,
                gap: 2,
                height: cellHeight,
              }}
            >
              <div className="flex items-center font-mono text-[12px] tabular-nums text-[var(--text-200)]">
                {row.cohortLabel}
              </div>
              <div className="flex items-center justify-end font-mono text-[12px] tabular-nums text-[var(--text-300)]">
                {row.cohortSize.toLocaleString()}
              </div>
              {Array.from({ length: periodLabels.length }).map((_, ci) => {
                const value = row.retentionValues[ci] ?? 0;
                // A week the cohort has not reached is ": "; a reached week with
                // nobody back is a real 0%. The API sends 0 for both.
                const lastWeek = lastReachedWeek(row.cohortLabel);
                const hasValue = lastWeek === null
                  ? ci <= row.retentionValues.length - 1 && value > 0
                  : ci <= lastWeek && ci <= row.retentionValues.length - 1;
                return (
                  <div
                    key={ci}
                    title={
                      hasValue
                        ? `${row.cohortLabel} → ${periodLabels[ci]}: ${value.toFixed(1)}%`
                        : `${row.cohortLabel} → ${periodLabels[ci]}: not reached yet`
                    }
                    className="flex items-center justify-center rounded-[4px] font-mono text-[11px] font-medium tabular-nums transition-transform hover:scale-105"
                    style={{
                      background: hasValue
                        ? colorScale(value)
                        : CHART_COLORS.mapEmpty,
                      color: hasValue ? CELL_INK : CELL_INK_MUTED,
                    }}
                  >
                    {hasValue ? `${Math.round(value)}%` : "—"}
                  </div>
                );
              })}
            </motion.div>
          ))}
        </div>
      </div>
    </div>
  );
}
