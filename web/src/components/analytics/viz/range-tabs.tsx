"use client";

import { motion } from "framer-motion";
import { cn } from "@/lib/utils";

export type RangeKey = "today" | "7d" | "30d" | "90d" | "12m" | "custom";

// "today" is the last 24 hours on the server (it spans two calendar dates), so
// the label says 24h rather than "Today".
const OPTIONS: { value: RangeKey; label: string; tooltip: string }[] = [
  { value: "today", label: "24h", tooltip: "Last 24 hours" },
  { value: "7d", label: "7d", tooltip: "Last 7 days" },
  { value: "30d", label: "30d", tooltip: "Last 30 days" },
  { value: "90d", label: "90d", tooltip: "Last 90 days" },
  { value: "12m", label: "12m", tooltip: "Last 12 months" },
];

interface RangeTabsProps {
  value: RangeKey;
  onChange: (value: RangeKey) => void;
  /** Hide the "Custom" trigger when no popover is wired up */
  showCustom?: boolean;
  onCustomClick?: () => void;
  /** Compact variant for chart card headers (smaller, transparent bg) */
  compact?: boolean;
  className?: string;
}

/**
 * Date-range pill group. The active pill gets a violet-tinted background and
 * an animated underline that slides between options. Used in the analytics
 * page header and inside individual chart cards.
 */
export function RangeTabs({
  value,
  onChange,
  showCustom,
  onCustomClick,
  compact,
  className,
}: RangeTabsProps) {
  const opts = showCustom
    ? [...OPTIONS, { value: "custom" as const, label: "Custom", tooltip: "Custom range" }]
    : OPTIONS;

  return (
    <div
      role="group"
      aria-label="Date range"
      className={cn(
        "inline-flex items-center rounded-[8px] border border-[var(--border-subtle)] bg-[var(--bg-base)] p-0.5",
        compact && "border-transparent bg-transparent p-0",
        className,
      )}
    >
      {opts.map((opt) => {
        const isActive = opt.value === value;
        return (
          <button
            key={opt.value}
            type="button"
            onClick={() => {
              if (opt.value === "custom") {
                onCustomClick?.();
              } else {
                onChange(opt.value);
              }
            }}
            // The selected state was visual only, and "7d" is not a name.
            aria-pressed={isActive}
            aria-label={opt.tooltip}
            title={opt.tooltip}
            className={cn(
              "relative inline-flex items-center justify-center rounded-[6px] font-mono tabular-nums transition-colors",
              compact
                ? "h-6 px-2 text-[12px]"
                : "h-7 px-2.5 text-[12px]",
              // Ink on a raised white pill for the selected label, which is how
              // every other segmented control here works and reads at full
              // contrast.
              isActive
                ? "text-[var(--text-100)] font-semibold"
                : "text-[var(--text-300)] hover:text-[var(--text-100)]",
            )}
          >
            {isActive && (
              <motion.span
                layoutId="range-tab-active"
                // Was border-violet-500/30 with bg-violet-500/[0.10]: a leftover
                // from the indigo palette, and the last coloured pill in the
                // product. A raised white surface with a hairline reads as
                // "selected" without introducing a hue that means nothing.
                className="absolute inset-0 rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-elevated)] shadow-sm"
                transition={{ type: "spring", stiffness: 400, damping: 32 }}
              />
            )}
            <span className="relative z-10">{opt.label}</span>
          </button>
        );
      })}
    </div>
  );
}
