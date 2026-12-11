"use client";

import { motion } from "framer-motion";
import { CHART_COLORS } from "./tokens";

interface ChartTooltipPayload {
  name: string;
  /** A [low, high] pair for range series. */
  value: number | [number, number];
  color: string;
  dataKey?: string;
  payload?: Record<string, unknown>;
}

interface ChartTooltipProps {
  active?: boolean;
  payload?: ChartTooltipPayload[];
  label?: string;
  /** Optional override for the label shown at the top of the tooltip */
  labelFormatter?: (label: string) => string;
  /** Optional override for the value formatting */
  valueFormatter?: (value: number, name: string) => string;
  /** Show a "share" percentage column (only useful when total is meaningful) */
  showShare?: boolean;
}

/**
 * Custom recharts tooltip shared by every chart on the analytics page.
 * Matches the spec in Section 3: dark elevated surface, hairline border,
 * heavy drop shadow, mono numbers, colored dot per series.
 */
export function ChartTooltip({
  active,
  payload,
  label,
  labelFormatter,
  valueFormatter,
  showShare,
}: ChartTooltipProps) {
  if (!active || !payload?.length) return null;

  const items = payload.filter((p) => p.value !== undefined && p.value !== null);
  if (!items.length) return null;

  // Range series (e.g. a forecast's [lower, upper] band) carry an array value;
  // Number([a, b]) is NaN, which printed as 0.
  const isRange = (v: unknown): v is [number, number] => Array.isArray(v) && v.length === 2;

  const total = showShare
    ? items.reduce((sum, p) => sum + (isRange(p.value) ? 0 : Number(p.value) || 0), 0)
    : 0;

  return (
    <motion.div
      initial={{ opacity: 0, y: 4 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.12, ease: "easeOut" }}
      style={{
        background: CHART_COLORS.tooltipBg,
        border: `0.5px solid ${CHART_COLORS.tooltipBorder}`,
        borderRadius: 8,
        padding: "10px 14px",
        // Theme token: a 70% black shadow was a heavy smudge on the light card.
        boxShadow: "var(--tooltip-shadow)",
        minWidth: 168,
        pointerEvents: "none",
      }}
    >
      {label && (
        <p
          style={{
            fontSize: 11,
            color: "var(--text-300)",
            marginBottom: 8,
            fontFamily: "var(--font-geist-mono)",
            letterSpacing: "0.01em",
          }}
        >
          {labelFormatter ? labelFormatter(label) : label}
        </p>
      )}
      <div style={{ display: "flex", flexDirection: "column", gap: 4 }}>
        {items.map((entry) => {
          const numericValue = Number(entry.value) || 0;
          const share = total > 0 ? (numericValue / total) * 100 : 0;
          return (
            <div
              key={entry.dataKey ?? entry.name}
              style={{
                display: "flex",
                alignItems: "center",
                justifyContent: "space-between",
                gap: 16,
              }}
            >
              <span
                style={{
                  display: "flex",
                  alignItems: "center",
                  gap: 6,
                  fontSize: 12,
                  color: "var(--text-200)",
                  minWidth: 0,
                }}
              >
                <span
                  style={{
                    width: 8,
                    height: 8,
                    borderRadius: "50%",
                    background: entry.color,
                    display: "inline-block",
                    flexShrink: 0,
                  }}
                />
                <span
                  style={{
                    overflow: "hidden",
                    textOverflow: "ellipsis",
                    whiteSpace: "nowrap",
                  }}
                >
                  {entry.name}
                </span>
              </span>
              <span
                style={{
                  fontSize: 12,
                  fontWeight: 600,
                  color: "var(--text-100)",
                  fontFamily: "var(--font-geist-mono)",
                  fontVariantNumeric: "tabular-nums",
                  whiteSpace: "nowrap",
                  display: "inline-flex",
                  alignItems: "center",
                  gap: 8,
                }}
              >
                {isRange(entry.value)
                  ? `${Math.round(entry.value[0]).toLocaleString()} – ${Math.round(entry.value[1]).toLocaleString()}`
                  : valueFormatter
                    ? valueFormatter(numericValue, entry.name)
                    : numericValue.toLocaleString()}
                {showShare && total > 0 && (
                  <span
                    style={{
                      fontSize: 10,
                      fontWeight: 500,
                      color: "var(--text-300)",
                    }}
                  >
                    {share.toFixed(1)}%
                  </span>
                )}
              </span>
            </div>
          );
        })}
      </div>
    </motion.div>
  );
}
