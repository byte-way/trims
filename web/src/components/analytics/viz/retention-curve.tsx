"use client";

import { useMemo } from "react";
import {
  LineChart,
  Line,
  XAxis,
  YAxis,
  CartesianGrid,
  Tooltip,
  ResponsiveContainer,
} from "recharts";
import { ChartTooltip } from "./chart-tooltip";
import { CHART_COLORS, SERIES_COLORS } from "./tokens";
import { lastReachedWeek } from "./cohort-weeks";
import type { RetentionResponse } from "@/lib/api";

interface RetentionCurveProps {
  data?: RetentionResponse | null;
  loading?: boolean;
  height?: number;
  className?: string;
}

/**
 * Retention decay curves: one line per cohort. Y axis is retention %, X axis
 * is weeks since cohort start.
 */
export function RetentionCurve({
  data,
  loading,
  height = 240,
  className,
}: RetentionCurveProps) {
  const chartData = useMemo(() => {
    if (!data?.series?.length || !data?.periodLabels?.length) return [];
    // Weeks a cohort has not reached are left out (null ends the line) rather
    // than drawn as 0%, which made every young cohort plunge to zero.
    const lastWeek = new Map(data.series.map((s) => [s.name, lastReachedWeek(s.name)]));
    return data.periodLabels.map((label, i) => {
      const row: Record<string, number | string | null> = { period: label };
      for (const s of data.series) {
        const reach = lastWeek.get(s.name);
        row[s.name] = reach !== null && reach !== undefined && i > reach ? null : (s.data[i] ?? null);
      }
      return row;
    });
  }, [data]);

  if (loading) {
    return (
      <div
        className={className}
        style={{ height }}
      >
        <div className="h-full w-full animate-pulse rounded bg-[rgba(var(--wash-rgb),0.025)]" />
      </div>
    );
  }

  // A single period is not a curve. With only "Week 0" every cohort is 100% by
  // definition, so the chart would be one dot at 100%. Say why instead.
  const singlePeriod = chartData.length === 1;

  if (!chartData.length || !data?.series.length || singlePeriod) {
    return (
      <div className={className} style={{ height }}>
        <div className="flex h-full flex-col items-center justify-center px-6 text-center">
          <svg width="40" height="40" viewBox="0 0 40 40" fill="none" className="mb-3 text-[var(--text-400)]">
            <path d="M6 32 L12 24 L18 26 L24 18 L30 20 L36 10" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" opacity="0.5" />
            <circle cx="6" cy="32" r="2" fill="rgba(167,139,250,0.3)" />
            <circle cx="36" cy="10" r="2" fill="rgba(167,139,250,0.3)" />
          </svg>
          {singlePeriod ? (
            <>
              <p className="text-[12px] font-medium text-[var(--text-200)]">Not enough weeks yet</p>
              <p className="mt-1 max-w-[260px] text-[12px] leading-relaxed text-[var(--text-300)]">
                Retention compares later weeks against a visitor&apos;s first week. Everyone is
                100% in week 0, so the curve starts to mean something once a second week of data
                exists.
              </p>
            </>
          ) : (
            <>
              <p className="text-[12px] font-medium text-[var(--text-200)]">No retention data yet</p>
              <p className="mt-1 max-w-[200px] text-[12px] text-[var(--text-300)]">
                Retention curves appear after visitors return to your links
              </p>
            </>
          )}
        </div>
      </div>
    );
  }

  return (
    <div className={className} style={{ height }}>
      <ResponsiveContainer width="100%" height="100%">
        <LineChart data={chartData} margin={{ top: 8, right: 12, left: -8, bottom: 0 }}>
          <CartesianGrid
            horizontal
            vertical={false}
            stroke={CHART_COLORS.grid}
          />
          {/* tickText, not tick: the tick grey is 2.6:1 on white, too faint for labels. */}
          <XAxis
            dataKey="period"
            axisLine={false}
            tickLine={false}
            tick={{
              fill: CHART_COLORS.tickText,
              fontSize: 11,
              fontFamily: "var(--font-geist-mono)",
            }}
          />
          <YAxis
            axisLine={false}
            tickLine={false}
            width={40}
            domain={[0, 100]}
            tickFormatter={(v) => `${v}%`}
            tick={{
              fill: CHART_COLORS.tickText,
              fontSize: 11,
              fontFamily: "var(--font-geist-mono)",
            }}
          />
          <Tooltip
            content={
              <ChartTooltip
                valueFormatter={(v) => `${v.toFixed(1)}%`}
              />
            }
            cursor={{ stroke: "rgba(var(--wash-rgb),0.06)", strokeWidth: 1 }}
          />
          {data.series.map((s, i) => (
            <Line
              key={s.name}
              type="monotone"
              dataKey={s.name}
              name={s.name}
              stroke={SERIES_COLORS[i % SERIES_COLORS.length]}
              strokeWidth={1.5}
              dot={{
                r: 2.5,
                fill: SERIES_COLORS[i % SERIES_COLORS.length],
                strokeWidth: 0,
              }}
              activeDot={{
                r: 4,
                fill: SERIES_COLORS[i % SERIES_COLORS.length],
                stroke: "var(--bg-elevated)",
                strokeWidth: 2,
              }}
              animationDuration={700}
              animationEasing="ease-out"
            />
          ))}
        </LineChart>
      </ResponsiveContainer>
    </div>
  );
}
