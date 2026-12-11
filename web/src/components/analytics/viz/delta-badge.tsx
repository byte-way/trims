"use client";

import { cn } from "@/lib/utils";

interface DeltaBadgeProps {
  /** Decimal percentage change (e.g. 12.5 = +12.5%) */
  delta?: number;
  /** Override label, e.g. "vs previous" */
  suffix?: string;
  /** Inverts the color logic (lower is better, e.g. bot rate) */
  inverse?: boolean;
  size?: "sm" | "md";
  className?: string;
}

/**
 * Compact delta pill used in stat cards and chart headers.
 * Positive: emerald, negative: red, neutral: zinc. Mono font, tabular nums.
 */
export function DeltaBadge({
  delta,
  suffix,
  inverse,
  size = "sm",
  className,
}: DeltaBadgeProps) {
  if (delta === undefined || delta === null || Number.isNaN(delta) || delta === -Infinity) {
    return null;
  }

  // Up from nothing. Dividing by a zero previous period gave "↑ Infinity%".
  if (delta === Infinity) {
    return (
      <span
        className={cn(
          "inline-flex items-center gap-1 rounded-[4px] border font-mono tabular-nums font-medium tracking-tight",
          size === "sm" ? "px-1.5 py-px text-[11px]" : "px-2 py-0.5 text-[12px]",
          "border-[rgba(var(--success-rgb),0.25)] bg-[var(--success-subtle)] text-[var(--success)]",
          className,
        )}
      >
        New
        {suffix && <span className="ml-0.5 text-[var(--text-300)] font-normal">{suffix}</span>}
      </span>
    );
  }

  const isPositive = delta > 0;
  const isNegative = delta < 0;
  const good = inverse ? isNegative : isPositive;
  const bad = inverse ? isPositive : isNegative;

  const arrow = isPositive ? "↑" : isNegative ? "↓" : "—";
  const value = Math.abs(delta);

  return (
    <span
      className={cn(
        "inline-flex items-center gap-1 rounded-[4px] border font-mono tabular-nums",
        size === "sm" ? "px-1.5 py-px text-[11px]" : "px-2 py-0.5 text-[12px]",
        "font-medium tracking-tight",
        good &&
          "border-[rgba(var(--success-rgb),0.25)] bg-[var(--success-subtle)] text-[var(--success)]",
        bad &&
          "border-[rgba(var(--danger-rgb),0.25)] bg-[var(--danger-subtle)] text-[var(--danger)]",
        !good &&
          !bad &&
          "border-[rgba(var(--wash-rgb),0.09)] bg-[rgba(var(--bg-overlay-rgb),0.4)] text-[var(--text-200)]",
        className,
      )}
    >
      <span aria-hidden>{arrow}</span>
      {/* The arrow is hidden from screen readers, so say the direction. */}
      <span className="sr-only">{isPositive ? "Up " : isNegative ? "Down " : "No change, "}</span>
      <span>{value < 100 ? value.toFixed(1) : value.toFixed(0)}%</span>
      {suffix && (
        <span className="ml-0.5 text-[var(--text-300)] font-normal">
          {suffix}
        </span>
      )}
    </span>
  );
}
