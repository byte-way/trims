"use client";

import { useMemo } from "react";
import {
  PieChart,
  Pie,
  Cell,
  ResponsiveContainer,
  Tooltip,
} from "recharts";
import { motion } from "framer-motion";
import { CHART_COLORS, DEVICE_COLORS, SERIES_COLORS } from "./tokens";

interface DonutSlice {
  name: string;
  value: number;
}

interface DonutStatProps {
  data: DonutSlice[];
  /** Total label rendered inside the donut */
  centerLabel?: string;
  /** Pre-formatted total value rendered inside the donut */
  centerValue?: string;
  /** Override colors per slice (by name). Falls back to DEVICE_COLORS / SERIES_COLORS. */
  colorMap?: Record<string, string>;
  /** Donut size in px (default 120) */
  size?: number;
  /** Show legend below */
  showLegend?: boolean;
  /** Limit legend rows */
  legendLimit?: number;
  className?: string;
}

const formatValue = (n: number) => {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`;
  return n.toLocaleString();
};

/**
 * Compact donut + legend block. Used for Device Type / Browser / OS donuts
 * in the Devices tab. The donut itself is small (120px); the legend below
 * provides the rank and percentages.
 */
export function DonutStat({
  data,
  centerLabel,
  centerValue,
  colorMap,
  size = 120,
  showLegend = true,
  legendLimit = 4,
  className,
}: DonutStatProps) {
  const total = useMemo(
    () => data.reduce((sum, item) => sum + (item.value || 0), 0),
    [data],
  );

  const sliceColor = (name: string, idx: number) => {
    if (colorMap?.[name]) return colorMap[name];
    if (DEVICE_COLORS[name]) return DEVICE_COLORS[name];
    return SERIES_COLORS[idx % SERIES_COLORS.length];
  };

  const isEmpty = total === 0;

  return (
    <div className={className}>
      <div
        className="relative mx-auto"
        style={{ width: size, height: size }}
      >
        <ResponsiveContainer width="100%" height="100%">
          <PieChart>
            <Pie
              data={isEmpty ? [{ name: "empty", value: 1 }] : data}
              dataKey="value"
              nameKey="name"
              cx="50%"
              cy="50%"
              innerRadius={size * 0.34}
              outerRadius={size * 0.46}
              paddingAngle={isEmpty ? 0 : 2}
              strokeWidth={0}
              startAngle={90}
              endAngle={-270}
              animationDuration={700}
              animationEasing="ease-out"
            >
              {(isEmpty ? [{ name: "empty", value: 1 }] : data).map(
                (entry, i) => (
                  <Cell
                    key={entry.name}
                    fill={
                      isEmpty
                        ? CHART_COLORS.mapEmpty
                        : sliceColor(entry.name, i)
                    }
                  />
                ),
              )}
            </Pie>
            {!isEmpty && (
              <Tooltip
                content={({ active, payload }) => {
                  if (!active || !payload?.length) return null;
                  const entry = payload[0];
                  const value = Number(entry.value) || 0;
                  return (
                    <div
                      className="rounded-[6px] border border-[rgba(var(--wash-rgb),0.1)] bg-[var(--bg-overlay)] px-2.5 py-1.5 shadow-[0_8px_28px_rgba(0,0,0,0.6)]"
                      style={{ pointerEvents: "none" }}
                    >
                      <div className="flex items-center gap-1.5 text-[12px] text-[var(--text-200)]">
                        <span
                          className="h-2 w-2 rounded-full"
                          style={{ background: entry.payload.fill }}
                        />
                        {entry.name}
                      </div>
                      <div className="mt-0.5 font-mono text-[12px] font-semibold tabular-nums text-[var(--text-100)]">
                        {value.toLocaleString()}
                        <span className="ml-2 text-[11px] font-normal text-[var(--text-300)]">
                          {((value / total) * 100).toFixed(1)}%
                        </span>
                      </div>
                    </div>
                  );
                }}
                cursor={false}
              />
            )}
          </PieChart>
        </ResponsiveContainer>

        {/* Center label */}
        <motion.div
          initial={{ opacity: 0, scale: 0.92 }}
          animate={{ opacity: 1, scale: 1 }}
          transition={{ delay: 0.4, duration: 0.4 }}
          className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center"
        >
          {centerLabel && (
            <span className="text-[11px] font-medium uppercase tracking-[0.08em] text-[var(--text-300)]">
              {centerLabel}
            </span>
          )}
          <span className="font-mono text-[18px] font-semibold leading-tight tracking-[-0.02em] text-[var(--text-100)] tabular-nums">
            {centerValue ?? formatValue(total)}
          </span>
        </motion.div>
      </div>

      {showLegend && !isEmpty && (
        <div className="mt-3 space-y-1">
          {data.slice(0, legendLimit).map((slice, i) => (
            <div
              key={slice.name}
              className="flex items-center justify-between gap-2 text-[12px]"
            >
              <span className="flex min-w-0 items-center gap-1.5 text-[var(--text-200)]">
                <span
                  className="h-1.5 w-1.5 shrink-0 rounded-full"
                  style={{ background: sliceColor(slice.name, i) }}
                />
                <span className="truncate">{slice.name}</span>
              </span>
              <span className="font-mono tabular-nums text-[var(--text-300)]">
                {((slice.value / total) * 100).toFixed(1)}%
              </span>
            </div>
          ))}
          {data.length > legendLimit && (
            <div className="font-mono text-[11px] text-[var(--text-300)]">
              +{data.length - legendLimit} more
            </div>
          )}
        </div>
      )}
    </div>
  );
}
