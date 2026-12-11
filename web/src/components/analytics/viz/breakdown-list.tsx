"use client";

import { useMemo, useState, type ReactNode } from "react";
import Link from "next/link";
import { motion } from "framer-motion";
import { IconArrowUpRight, IconSearch } from "@tabler/icons-react";
import { cn } from "@/lib/utils";
import { CHART_COLORS } from "./tokens";

export interface BreakdownItem {
  /** Stable key: used for keys + animation tracking */
  id?: string;
  /** Visible label */
  label: string;
  /** Secondary line (e.g. domain hostname under a slug) */
  secondary?: string;
  /** Optional icon (flag, favicon, glyph block) */
  icon?: ReactNode;
  /** Click count */
  value: number;
  /** Click href. "/..." navigates in the app; full URLs open in a new tab. */
  href?: string;
  /** onClick handler: drilldown */
  onClick?: () => void;
  /** Optional inline trend sparkline data */
  trend?: number[];
}

interface BreakdownListProps {
  items: BreakdownItem[];
  /** Visible row count when collapsed */
  limit?: number;
  /** Searchable filter input (auto-shown when items > limit) */
  searchable?: boolean;
  searchPlaceholder?: string;
  /** Empty state node */
  emptyState?: ReactNode;
  /** Total to compute %; defaults to sum of values */
  total?: number;
  /** Hide the percentage column */
  hidePercent?: boolean;
  /** Color for the bg fill bars */
  accent?: string;
  className?: string;
}

/**
 * Progress bar list. Background fill bars animate from 0
 * to their share width on mount. Click a row to drill down (filter by it).
 *
 * This is the workhorse for every breakdown panel: countries, cities,
 * referrers, browsers, OS, languages, etc.
 */
export function BreakdownList({
  items,
  limit = 8,
  searchable,
  searchPlaceholder = "Search…",
  emptyState,
  total,
  hidePercent,
  accent = CHART_COLORS.primary,
  className,
}: BreakdownListProps) {
  const [search, setSearch] = useState("");
  const [expanded, setExpanded] = useState(false);

  const grandTotal =
    total ?? items.reduce((sum, item) => sum + (item.value || 0), 0);
  const max = useMemo(
    () => Math.max(...items.map((item) => item.value || 0), 1),
    [items],
  );

  const filtered = useMemo(() => {
    if (!search.trim()) return items;
    const q = search.trim().toLowerCase();
    return items.filter(
      (it) =>
        it.label.toLowerCase().includes(q) ||
        it.secondary?.toLowerCase().includes(q),
    );
  }, [items, search]);

  const visible = expanded ? filtered : filtered.slice(0, limit);
  const hasMore = filtered.length > limit;

  if (!items.length) {
    return (
      <div className="py-10 text-center text-[12px] text-[var(--text-300)]">
        {emptyState ?? "No data yet"}
      </div>
    );
  }

  return (
    <div className={cn("space-y-2", className)}>
      {searchable && items.length > limit && (
        <div className="relative">
          <IconSearch className="absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-300)]" />
          <input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={searchPlaceholder}
            aria-label={searchPlaceholder?.replace(/…$/, "") || "Search"}
            className="h-7 w-full rounded-[6px] border border-[var(--border-subtle)] bg-transparent pl-8 pr-2 text-[12px] text-[var(--text-100)] placeholder:text-[var(--text-300)] focus:outline-none focus-visible:border-[var(--border-default)] focus-visible:ring-2 focus-visible:ring-ring"
          />
        </div>
      )}

      <div>
        {visible.map((item, i) => {
          const sharePct = grandTotal > 0 ? (item.value / grandTotal) * 100 : 0;
          const widthPct = (item.value / max) * 100;
          const isInteractive = !!(item.href || item.onClick);
          // In-app rows (e.g. a top link's analytics page) navigate in place;
          // only external hrefs open a new tab.
          const isInternal = !!item.href && item.href.startsWith("/") && !item.href.startsWith("//");
          const Tag: any = item.href
            ? (isInternal ? Link : "a")
            : item.onClick
              ? "button"
              : "div";

          return (
            <motion.div
              key={item.id ?? `${item.label}-${i}`}
              initial={{ opacity: 0, x: -6 }}
              animate={{ opacity: 1, x: 0 }}
              transition={{
                delay: Math.min(i * 0.025, 0.18),
                duration: 0.25,
              }}
            >
              <Tag
                {...(item.href
                  ? isInternal
                    ? { href: item.href }
                    : {
                        href: item.href,
                        target: "_blank",
                        rel: "noopener noreferrer",
                      }
                  : {})}
                {...(item.onClick
                  ? { onClick: item.onClick, type: "button" as const }
                  : {})}
                className={cn(
                  "group relative flex h-8 w-full items-center justify-between gap-2 overflow-hidden rounded-[5px] px-2 text-[12px]",
                  "border-b border-[rgba(var(--wash-rgb),0.04)] last:border-b-0",
                  "transition-all duration-200",
                  isInteractive && "cursor-pointer hover:bg-[rgba(var(--wash-rgb),0.02)]",
                )}
                style={{ borderBottomStyle: "solid" }}
              >
                {/* Animated bg fill */}
                <motion.div
                  initial={{ width: 0 }}
                  animate={{ width: `${widthPct}%` }}
                  transition={{
                    duration: 0.6,
                    delay: 0.1 + Math.min(i * 0.02, 0.15),
                    ease: [0.16, 1, 0.3, 1],
                  }}
                  className={cn(
                    "absolute inset-y-0 left-0 rounded-[3px] transition-all duration-200",
                    isInteractive && "group-hover:opacity-80",
                  )}
                  style={{
                    background: `linear-gradient(90deg, ${accent}1A, ${accent}0D)`,
                  }}
                />

                {/* Left accent bar on hover */}
                <span
                  className={cn(
                    "absolute left-0 top-1 bottom-1 w-[2px] rounded-full transition-all duration-200",
                    isInteractive
                      ? "opacity-0 group-hover:opacity-100"
                      : "opacity-0",
                  )}
                  style={{ background: accent }}
                />

                <div className="relative z-10 flex min-w-0 items-center gap-2">
                  {item.icon && (
                    <span className="shrink-0 inline-flex items-center">
                      {item.icon}
                    </span>
                  )}
                  <span className="truncate font-medium text-[var(--text-100)]">
                    {item.label}
                  </span>
                  {item.secondary && (
                    <span className="hidden truncate text-[var(--text-300)] sm:inline">
                      {item.secondary}
                    </span>
                  )}
                  {item.href && !isInternal && (
                    <>
                      <IconArrowUpRight
                        size={11}
                        aria-hidden
                        className="shrink-0 text-[var(--text-300)] opacity-0 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100"
                      />
                      <span className="sr-only">(opens in a new tab)</span>
                    </>
                  )}
                </div>

                <div className="relative z-10 flex shrink-0 items-center gap-3">
                  {!hidePercent && (
                    <span className="hidden w-12 text-right font-mono text-[11px] tabular-nums text-[var(--text-300)] sm:inline">
                      {sharePct.toFixed(1)}%
                    </span>
                  )}
                  <span className="min-w-[44px] text-right font-mono text-[12px] font-medium tabular-nums text-[var(--text-100)]">
                    {item.value.toLocaleString()}
                  </span>
                </div>
              </Tag>
            </motion.div>
          );
        })}
      </div>

      {hasMore && (
        <button
          type="button"
          onClick={() => setExpanded((e) => !e)}
          className="text-[12px] text-[var(--text-300)] transition-colors hover:text-[var(--text-100)]"
        >
          {expanded
            ? "Show less"
            : `+ ${filtered.length - limit} more`}
        </button>
      )}

      {searchable && filtered.length === 0 && search && (
        <div className="py-4 text-center text-[12px] text-[var(--text-300)]">
          No matches for &ldquo;{search}&rdquo;
        </div>
      )}
    </div>
  );
}

export function BreakdownListSkeleton({ rows = 6 }: { rows?: number }) {
  return (
    <div className="space-y-1">
      {Array.from({ length: rows }).map((_, i) => (
        <div
          key={i}
          className="h-7 rounded-[5px] bg-[rgba(var(--wash-rgb),0.025)] animate-pulse"
          style={{ width: `${100 - i * 10}%` }}
        />
      ))}
    </div>
  );
}
