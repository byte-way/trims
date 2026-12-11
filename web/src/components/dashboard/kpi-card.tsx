"use client";

import { cn } from "@/lib/utils";
import { motion } from "framer-motion";
import CountUp from "react-countup";
import { SparkChart } from "@/components/shared/spark-chart";

interface KpiCardProps {
  title: string;
  value: string | number;
  icon: React.ComponentType<any>;
  delta?: number;
  deltaLabel?: string;
  subtitle?: string;
  index?: number;
  sparkline?: number[];
  /** Shown before a text value, e.g. the country's flag. */
  leading?: React.ReactNode;
}

export function KpiCard({
  title, value, icon: Icon, delta, deltaLabel, subtitle, index = 0, sparkline, leading,
}: KpiCardProps) {
  const isPositive = delta !== undefined && delta >= 0;
  const numericValue = typeof value === "number" ? value : parseFloat(value.replace(/[^0-9.]/g, ""));
  const suffix = typeof value === "string" ? value.replace(/[0-9.,]/g, "") : "";
  const isNumeric = !isNaN(numericValue);

  return (
    <motion.div
      initial={{ opacity: 0, y: 10 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.4, delay: index * 0.06, ease: [0.16, 1, 0.3, 1] }}
      className="min-w-0 bg-[rgba(var(--bg-elevated-rgb),0.6)] border border-[var(--border-subtle)] rounded-[var(--r-lg)] px-4 py-3 transition-colors hover:border-[var(--border-default)]"
    >
      {/* Top row: icon + label + delta */}
      <div className="flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-1.5">
          <Icon size={12} stroke={1.5} className="shrink-0 text-[var(--text-300)]" />
          <span className="truncate text-[11px] font-medium uppercase tracking-[0.07em] text-[var(--text-300)]">{title}</span>
        </div>
        {delta !== undefined && (
          <span title={deltaLabel} className={cn(
            "inline-flex shrink-0 items-center text-[11px] font-mono font-medium px-[6px] py-[1px] rounded-[4px] border",
            isPositive
              ? "bg-[rgba(34,197,94,0.1)] text-[#22C55E] border-[rgba(34,197,94,0.2)]"
              : "bg-[rgba(239,68,68,0.1)] text-[#EF4444] border-[rgba(239,68,68,0.2)]"
          )}>
            {isPositive ? "↑" : "↓"} {Math.abs(delta).toFixed(1)}%
          </span>
        )}
      </div>

      {/* Value.
          Numbers stay in the mono face so columns of digits line up. Words do not:
          "United States" in 20px mono wrapped onto two lines on a phone, which made
          that card, and the card beside it, taller than the rest of the grid. A
          text value is one line in the UI face, cut with an ellipsis if it must be. */}
      {isNumeric ? (
        <div className="mt-1.5 font-mono text-[20px] font-semibold tracking-[-0.03em] text-[var(--text-100)] leading-tight">
          <CountUp end={numericValue} duration={1.2} separator="," suffix={suffix} preserveValue />
        </div>
      ) : (
        <div className="mt-1.5 flex min-w-0 items-center gap-1.5 text-[17px] font-semibold leading-[25px] tracking-[-0.01em] text-[var(--text-100)]">
          {leading}
          <span className="min-w-0 truncate" title={String(value)}>{value}</span>
        </div>
      )}

      {/* The comparison label only means something next to a real delta. */}
      {delta !== undefined && deltaLabel && (
        <p className="text-[11px] text-[var(--text-400)] mt-0.5">{deltaLabel}</p>
      )}

      {subtitle && (
        <p className="text-[11px] text-[var(--text-400)] mt-0.5">{subtitle}</p>
      )}

      {/* Sparkline */}
      {sparkline && sparkline.length > 1 && (
        <div className="mt-2">
          <SparkChart
            data={sparkline}
            width={200}
            height={24}
            color="rgba(255,255,255,0.5)"
            fillColor="rgba(var(--wash-rgb),0.06)"
            strokeWidth={1}
          />
        </div>
      )}
    </motion.div>
  );
}

export function KpiSkeleton() {
  return (
    <div className="bg-[rgba(var(--bg-elevated-rgb),0.6)] border border-[var(--border-subtle)] rounded-[var(--r-lg)] px-4 py-3">
      <div className="flex items-center justify-between mb-2">
        <div className="h-2.5 w-20 rounded bg-[var(--bg-overlay)] shimmer" />
        <div className="h-3.5 w-10 rounded bg-[var(--bg-overlay)] shimmer" />
      </div>
      <div className="h-5 w-20 rounded bg-[var(--bg-overlay)] shimmer" />
    </div>
  );
}
