"use client";

import { useMemo } from "react";
import {
  Area,
  AreaChart,
  Line,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import { motion } from "framer-motion";
import { IconChartLine, IconTrendingUp } from "@tabler/icons-react";
import type { ForecastResponse } from "@/lib/api";
import { CHART_COLORS } from "./tokens";
import { ChartTooltip } from "./chart-tooltip";
import { InsightError } from "./insight-error";
import { cn } from "@/lib/utils";

interface ForecastCardProps {
  data?: ForecastResponse | null;
  /** Trailing historical data to anchor the chart against. */
  history?: number[];
  loading?: boolean;
  /** The request failed; shown instead of "Not enough data to forecast yet". */
  error?: boolean;
  onRetry?: () => void;
  retrying?: boolean;
  height?: number;
  className?: string;
}

/**
 * Forecast deep-dive card: uses the dedicated /api/analytics/forecast endpoint
 * which returns a Holt-Winters forecast plus the underlying linear regression
 * trend (slope, intercept, r2, growth_rate_pct).
 */
export function ForecastCard({
  data,
  history,
  loading,
  error,
  onRetry,
  retrying,
  height = 220,
  className,
}: ForecastCardProps) {
  const chartData = useMemo(() => {
    if (!data?.forecast) return [];
    const tail = history?.slice(-21) ?? [];
    const out: {
      idx: number;
      label: string;
      historical?: number;
      forecast?: number;
      /** [lower, upper] confidence range, drawn as one range area. */
      band?: [number, number];
    }[] = [];

    tail.forEach((v, i) => {
      out.push({
        idx: i,
        label: i === tail.length - 1 ? "today" : `-${tail.length - 1 - i}d`,
        historical: v,
      });
    });

    const lastHist = tail.length > 0 ? tail[tail.length - 1] : 0;
    if (data.forecast.next_7_days?.length) {
      // The forecast starts from today's real value, so the chart draws one
      // "today" point, not a flat step with two "today" ticks.
      if (out.length > 0) {
        const today = out[out.length - 1];
        today.forecast = lastHist;
        today.band = [lastHist, lastHist];
      } else {
        out.push({ idx: 0, label: "today", forecast: lastHist, band: [lastHist, lastHist] });
      }
      const start = out.length;
      data.forecast.next_7_days.forEach((v, i) => {
        out.push({
          idx: start + i,
          label: `+${i + 1}d`,
          forecast: v,
          band: [data.forecast.lower?.[i] ?? v, data.forecast.upper?.[i] ?? v],
        });
      });
    }
    return out;
  }, [data, history]);

  if (loading) {
    return (
      <div
        className={cn(
          "rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4",
          className,
        )}
        style={{ height: height + 80 }}
      >
        <div className="h-4 w-32 rounded bg-[rgba(var(--wash-rgb),0.05)] animate-pulse" />
        <div className="mt-3 h-[200px] rounded bg-[rgba(var(--wash-rgb),0.025)] animate-pulse" />
      </div>
    );
  }

  if (error && !data) {
    return <InsightError what="the forecast" onRetry={onRetry} retrying={retrying} className={className} />;
  }

  if (!data?.forecast?.next_7_days?.length) {
    return (
      <div
        className={cn(
          "rounded-[10px] border border-dashed border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4",
          className,
        )}
      >
        <div className="flex flex-col items-center justify-center py-8 text-center">
          <svg width="40" height="32" viewBox="0 0 40 32" fill="none" className="mb-2 text-[var(--text-400)]">
            <path d="M4 28 L10 20 L16 22 L22 14 L28 16" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
            <path d="M28 16 L34 8 L38 6" stroke="currentColor" strokeOpacity={0.5} strokeWidth="1.5" strokeLinecap="round" strokeDasharray="3 3" />
          </svg>
          <p className="text-[12px] font-medium text-[var(--text-200)]">
            Not enough data to forecast yet
          </p>
          <p className="mt-1 max-w-[220px] text-[12px] text-[var(--text-300)]">
            Forecasting requires at least 5 days of click history
          </p>
        </div>
      </div>
    );
  }

  const conf = Math.round(data.forecast.confidence * 100);
  const total = data.forecast.next_7_days.reduce((s, n) => s + n, 0);
  const trendDir = data.trend.growth_rate_pct;

  return (
    <div
      className={cn(
        "relative overflow-hidden rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4",
        className,
      )}
    >
      <div className="flex items-start justify-between gap-3">
        <div className="flex items-center gap-2">
          <span
            className="flex h-8 w-8 items-center justify-center rounded-[8px]"
            style={{
              background: `${CHART_COLORS.primary}15`,
              boxShadow: `inset 0 0 0 1px ${CHART_COLORS.primary}25`,
            }}
          >
            <IconChartLine size={14} style={{ color: CHART_COLORS.primary }} />
          </span>
          <div>
            <p className="text-[12px] font-medium leading-tight text-[var(--text-100)]">
              Click forecast
            </p>
            <p className="text-[11px] leading-tight text-[var(--text-300)]">
              Based on {data.series_length} day{data.series_length === 1 ? "" : "s"} of clicks
            </p>
          </div>
        </div>
        <div className="flex flex-wrap items-center justify-end gap-1.5">
          <span
            className="rounded-full border px-1.5 py-px font-mono text-[11px] font-medium uppercase tracking-wider"
            style={{
              color: CHART_COLORS.primaryText,
              borderColor: `${CHART_COLORS.primary}40`,
              background: `${CHART_COLORS.primary}10`,
            }}
          >
            {conf}% confidence
          </span>
          <span
            className="rounded-full border px-1.5 py-px font-mono text-[11px] font-medium uppercase tracking-wider"
            style={{
              color: trendDir >= 0 ? CHART_COLORS.secondary : CHART_COLORS.danger,
              borderColor: trendDir >= 0
                ? `${CHART_COLORS.secondary}40`
                : `${CHART_COLORS.danger}40`,
              background: trendDir >= 0
                ? `${CHART_COLORS.secondary}10`
                : `${CHART_COLORS.danger}10`,
            }}
          >
            {trendDir >= 0 ? "+" : ""}
            {trendDir.toFixed(1)}%/period
          </span>
        </div>
      </div>

      {/* Stats strip */}
      <div className="mt-3 grid grid-cols-3 gap-2 border-y border-[rgba(var(--wash-rgb),0.05)] py-3">
        <div>
          <div className="font-mono text-[11px] uppercase tracking-wider text-[var(--text-300)]">
            Predicted (7d)
          </div>
          <div
            className="mt-0.5 font-mono text-[18px] font-semibold leading-none tracking-tight tabular-nums"
            style={{ color: CHART_COLORS.primaryText }}
          >
            {total.toLocaleString()}
          </div>
        </div>
        <div>
          <div className="font-mono text-[11px] uppercase tracking-wider text-[var(--text-300)]">
            Trend slope
          </div>
          <div className="mt-0.5 font-mono text-[18px] font-semibold leading-none tracking-tight tabular-nums text-[var(--text-100)]">
            {data.trend.slope.toFixed(3)}
          </div>
        </div>
        <div>
          <div className="font-mono text-[11px] uppercase tracking-wider text-[var(--text-300)]">
            Fit (R²)
          </div>
          <div className="mt-0.5 font-mono text-[18px] font-semibold leading-none tracking-tight tabular-nums text-[var(--text-100)]">
            {(data.trend.r2 * 100).toFixed(0)}%
          </div>
        </div>
      </div>

      {/* Chart */}
      <div className="mt-3" style={{ height }}>
        <ResponsiveContainer width="100%" height="100%">
          <AreaChart
            data={chartData}
            margin={{ top: 8, right: 12, left: -8, bottom: 0 }}
          >
            <defs>
              <linearGradient id="fc-band" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor={CHART_COLORS.primary} stopOpacity={0.18} />
                <stop offset="100%" stopColor={CHART_COLORS.primary} stopOpacity={0} />
              </linearGradient>
              <linearGradient id="fc-hist" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor={CHART_COLORS.secondary} stopOpacity={0.16} />
                <stop offset="100%" stopColor={CHART_COLORS.secondary} stopOpacity={0} />
              </linearGradient>
            </defs>
            <XAxis
              dataKey="label"
              axisLine={false}
              tickLine={false}
              minTickGap={20}
              interval="preserveStartEnd"
              tick={{
                fill: CHART_COLORS.tickText,
                fontSize: 10,
                fontFamily: "var(--font-geist-mono)",
              }}
            />
            <YAxis
              axisLine={false}
              tickLine={false}
              width={36}
              tick={{
                fill: CHART_COLORS.tickText,
                fontSize: 10,
                fontFamily: "var(--font-geist-mono)",
              }}
            />
            <Tooltip
              content={<ChartTooltip />}
              cursor={{ stroke: "rgba(var(--wash-rgb),0.06)", strokeWidth: 1 }}
            />
            {/* One range area between lower and upper, so the band works on a light card. */}
            <Area
              type="monotone"
              dataKey="band"
              name="Likely range"
              stroke="none"
              fill="url(#fc-band)"
              fillOpacity={1}
              isAnimationActive={false}
              activeDot={false}
              connectNulls
            />
            <Area
              type="monotone"
              dataKey="historical"
              name="Historical"
              stroke={CHART_COLORS.secondary}
              strokeWidth={1.5}
              fill="url(#fc-hist)"
              dot={false}
              activeDot={{ r: 4, fill: CHART_COLORS.secondary, stroke: "var(--bg-elevated)", strokeWidth: 2 }}
              animationDuration={600}
            />
            <Line
              type="monotone"
              dataKey="forecast"
              name="Forecast"
              stroke={CHART_COLORS.primary}
              strokeWidth={1.5}
              strokeDasharray="4 3"
              dot={false}
              activeDot={{ r: 4, fill: CHART_COLORS.primary, stroke: "var(--bg-elevated)", strokeWidth: 2 }}
              animationDuration={700}
            />
          </AreaChart>
        </ResponsiveContainer>
      </div>
    </div>
  );
}
