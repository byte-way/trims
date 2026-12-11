"use client";

import { useMemo, useState } from "react";
import { motion } from "framer-motion";
import { scaleSequential } from "d3-scale";
import { interpolateRgb } from "d3-interpolate";
import { CHART_COLORS } from "./tokens";

const DAYS = ["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"];
const HOURS = Array.from({ length: 24 }, (_, i) => i);

interface HourlyHeatmapProps {
  /** 7x24 matrix: rows = days of week (Mon..Sun), cols = hours (0..23). */
  data?: number[][];
  /** Local hour offset (e.g. user's tz). Default: 0 (UTC). */
  hourOffset?: number;
  onCellClick?: (day: number, hour: number, value: number) => void;
  className?: string;
}

const formatHour = (h: number) => {
  if (h === 0) return "12am";
  if (h === 12) return "12pm";
  return h > 12 ? `${h - 12}pm` : `${h}am`;
};

const formatHourLabel = (h: number) => {
  if (h === 0) return "12a";
  if (h === 12) return "12p";
  return h > 12 ? `${h - 12}p` : `${h}a`;
};

/**
 * 7x24 hourly heatmap: the "when do my links get clicked?" chart.
 * This is one of the three things that should make users go "wow".
 *
 * Cells animate in row-by-row with a 30ms stagger, hover scales 1.1x,
 * uses a smooth d3 sequential color scale instead of stepped opacity bins.
 */
export function HourlyHeatmap({
  data,
  hourOffset = 0,
  onCellClick,
  className,
}: HourlyHeatmapProps) {
  const [hovered, setHovered] = useState<{
    day: number;
    hour: number;
    value: number;
  } | null>(null);

  const matrix = useMemo<number[][]>(() => {
    if (!data || !data.length) return DAYS.map(() => HOURS.map(() => 0));
    return DAYS.map((_, di) =>
      HOURS.map((h) => {
        const sourceHour = (h - hourOffset + 24) % 24;
        return data[di]?.[sourceHour] ?? 0;
      }),
    );
  }, [data, hourOffset]);

  const { maxValue, totalClicks, peakCell } = useMemo(() => {
    let max = 0;
    let total = 0;
    let peak = { day: 0, hour: 0, value: 0 };
    for (let di = 0; di < matrix.length; di++) {
      for (let h = 0; h < matrix[di].length; h++) {
        const v = matrix[di][h];
        total += v;
        if (v > peak.value) peak = { day: di, hour: h, value: v };
        if (v > max) max = v;
      }
    }
    return {
      maxValue: max,
      totalClicks: total,
      peakCell: peak,
    };
  }, [matrix]);

  const colorScale = useMemo(
    () =>
      scaleSequential<string>(
        interpolateRgb(CHART_COLORS.mapEmpty, CHART_COLORS.primary),
      ).domain([0, maxValue || 1]),
    [maxValue],
  );

  const cellGap = 3;
  const labelColWidth = 32;

  // Check if data is truly empty (all zeros or null)
  const isEmpty = maxValue === 0;

  return (
    <div className={className}>
      {isEmpty && (
        <div className="flex flex-col items-center justify-center py-8 text-center">
          <svg width="40" height="26" viewBox="0 0 48 32" fill="none" className="mb-2 text-[var(--text-400)]">
            {/* Mini heatmap grid illustration */}
            {Array.from({ length: 4 }).map((_, row) =>
              Array.from({ length: 7 }).map((_, col) => (
                <rect
                  key={`${row}-${col}`}
                  x={2 + col * 6.5}
                  y={2 + row * 7.5}
                  width="5"
                  height="6"
                  rx="1"
                  // Teal, matching --chart-primary. Was rgba(167,139,250,...):
                  // the old violet, written as a decimal triple inside a template
                  // literal, which is why no hex sweep ever found it.
                  fill={`rgba(13,148,136,${0.02 + Math.random() * 0.06})`}
                  stroke="currentColor"
                  strokeWidth="0.3"
                />
              ))
            )}
          </svg>
          <p className="text-xs font-medium text-[var(--text-300)]">
            No hourly data yet
          </p>
          <p className="mt-0.5 max-w-[240px] text-[11px] leading-relaxed text-[var(--text-400)]">
            This heatmap shows when your links get the most clicks: data appears as traffic comes in.
          </p>
        </div>
      )}

      {!isEmpty && (
        <>
          {/* Hour labels */}
          <div
            className="grid"
            style={{
              gridTemplateColumns: `36px repeat(24, 1fr)`,
              gap: 2,
              marginBottom: 4,
            }}
          >
            <div />
            {HOURS.map((h) => (
              <div
                key={h}
                className="text-center font-mono text-[11px] tabular-nums text-[var(--text-400)] truncate"
              >
                {h % 3 === 0 ? formatHourLabel(h) : ""}
              </div>
            ))}
          </div>

          {/* Grid. Read as one image with a summary. The 168 cells are buttons only when there is a
              click handler, so they do not fill the tab order and a screen reader's path with stops
              that do nothing. */}
          <div
            className="space-y-[2px]"
            role={onCellClick ? undefined : "img"}
            aria-label={
              onCellClick
                ? undefined
                : peakCell.value > 0
                  ? `Clicks by day and hour. Busiest: ${DAYS[peakCell.day]} ${formatHour(peakCell.hour)}, ${peakCell.value.toLocaleString()} clicks. ${totalClicks.toLocaleString()} clicks across the week.`
                  : "Clicks by day and hour. No clicks yet."
            }
          >
            {DAYS.map((day, di) => (
              <motion.div
                key={day}
                initial={{ opacity: 0 }}
                animate={{ opacity: 1 }}
                transition={{ delay: di * 0.03, duration: 0.3 }}
                className="grid"
                style={{
                  gridTemplateColumns: `36px repeat(24, 1fr)`,
                  gap: 2,
                }}
              >
                <div className="flex items-center font-mono text-[11px] text-[var(--text-300)]">
                  {day}
                </div>
                {HOURS.map((h) => {
                  const value = matrix[di][h];
                  const isPeak =
                    peakCell.value > 0 && di === peakCell.day && h === peakCell.hour;
                  const fill =
                    value === 0 ? CHART_COLORS.mapEmpty : colorScale(value);
                  const cellStyle = {
                    background: fill,
                    boxShadow: isPeak
                      ? `0 0 0 1px ${CHART_COLORS.primary}, 0 0 12px ${CHART_COLORS.primaryGlow}`
                      : undefined,
                    border: "none",
                    padding: 0,
                    minHeight: 12,
                    maxHeight: 32,
                  };
                  if (!onCellClick) {
                    return (
                      <motion.div
                        key={h}
                        aria-hidden="true"
                        title={`${day} ${formatHour(h)}: ${value.toLocaleString()} ${value === 1 ? "click" : "clicks"}`}
                        onMouseEnter={() => setHovered({ day: di, hour: h, value })}
                        onMouseLeave={() => setHovered(null)}
                        whileHover={{ scale: 1.18, zIndex: 5 }}
                        transition={{ duration: 0.12 }}
                        className="aspect-square w-full rounded-[3px]"
                        style={cellStyle}
                      />
                    );
                  }
                  return (
                    <motion.button
                      type="button"
                      key={h}
                      onMouseEnter={() => setHovered({ day: di, hour: h, value })}
                      onMouseLeave={() => setHovered(null)}
                      onFocus={() => setHovered({ day: di, hour: h, value })}
                      onBlur={() => setHovered(null)}
                      onClick={() =>
                        value > 0 && onCellClick(di, h, value)
                      }
                      whileHover={{ scale: 1.18, zIndex: 5 }}
                      transition={{ duration: 0.12 }}
                      className="focus-ring aspect-square w-full rounded-[3px]"
                      style={{ ...cellStyle, cursor: value > 0 ? "pointer" : "default" }}
                      aria-label={`${day} ${formatHour(h)}: ${value.toLocaleString()} ${value === 1 ? "click" : "clicks"}`}
                    />
                  );
                })}
              </motion.div>
            ))}
          </div>

          {/* Footer: legend + tooltip readout */}
          <div className="mt-4 flex flex-wrap items-center justify-between gap-3 text-[12px]">
            <div className="flex items-center gap-2">
              <span className="text-[var(--text-300)]">Less</span>
              {[0, 0.2, 0.4, 0.6, 0.8, 1].map((t) => (
                <div
                  key={t}
                  className="h-3.5 w-3.5 rounded-[3px]"
                  style={{
                    background: colorScale(t * (maxValue || 1)),
                  }}
                />
              ))}
              <span className="text-[var(--text-300)]">More</span>
            </div>

            {hovered && hovered.value > 0 ? (
              <div className="font-mono tabular-nums text-[var(--text-200)]">
                <span className="text-[var(--text-300)]">
                  {DAYS[hovered.day]} {formatHour(hovered.hour)}
                </span>
                <span className="mx-2 text-[var(--text-400)]">·</span>
                <span className="text-[var(--text-100)]">
                  {hovered.value.toLocaleString()}
                </span>
                <span className="ml-1 text-[var(--text-300)]">clicks</span>
              </div>
            ) : peakCell.value > 0 ? (
              <div className="font-mono tabular-nums text-[var(--text-300)]">
                Peak:{" "}
                {/* primaryText: var(--accent) is not a colour in this theme. */}
                <span style={{ color: CHART_COLORS.primaryText }}>
                  {DAYS[peakCell.day]} {formatHour(peakCell.hour)}
                </span>
                <span className="mx-1.5 text-[var(--text-400)]">·</span>
                <span className="text-[var(--text-100)]">
                  {peakCell.value.toLocaleString()}
                </span>
              </div>
            ) : (
              <div className="font-mono tabular-nums text-[var(--text-300)]">
                {totalClicks.toLocaleString()} clicks across the week
              </div>
            )}
          </div>
        </>
      )}
    </div>
  );
}
