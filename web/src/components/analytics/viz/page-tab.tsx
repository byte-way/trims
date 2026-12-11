"use client";

import { type ComponentType, type ReactNode } from "react";
import { TabsTrigger } from "@/components/ui/tabs";
import { cn } from "@/lib/utils";

/**
 * The analytics tab strip trigger and chart legend.
 *
 * Shared by the links and bio analytics pages, so the two screens use the same tab strip and
 * legend and cannot drift apart.
 *
 * The active state is a bottom border plus a faint brand wash, not a filled pill. A tab strip
 * that fills competes with the range pills directly above it.
 */

type IconLike = ComponentType<{ size?: number | string; className?: string }>;

export function PageTab({
  value,
  icon: Icon,
  children,
}: {
  value: string;
  icon: IconLike;
  children: ReactNode;
}) {
  return (
    <TabsTrigger
      value={value}
      className="data-[state=active]:bg-[rgba(var(--brand-rgb),0.06)] data-[state=active]:text-[var(--text-100)] data-[state=active]:border-[var(--brand)] rounded-none border-b-2 border-transparent px-3 py-2 text-xs font-medium text-[var(--text-300)] hover:text-[var(--text-200)] hover:bg-[rgba(var(--wash-rgb),0.02)] transition-all duration-200 whitespace-nowrap shrink-0"
    >
      <Icon size={13} className="mr-1.5 opacity-70" />
      {children}
    </TabsTrigger>
  );
}

/**
 * Legend for a multi-series chart.
 *
 * Sits below the chart rather than in the card header, because the header already carries the
 * title, subtitle and any series toggles, and a legend there gets read as another control.
 */
export function ChartLegend({
  series,
}: {
  series: { color: string; label: string; dashed?: boolean }[];
}) {
  return (
    <div className="mt-2 flex flex-wrap items-center gap-3 px-1 text-[12px] text-[var(--text-200)]">
      {series.map((s) => (
        <span key={s.label} className="inline-flex items-center gap-1.5">
          <span
            className={cn(
              "inline-block h-[6px] w-[18px] rounded-full",
              s.dashed && "opacity-70",
            )}
            style={{
              background: s.dashed
                ? `repeating-linear-gradient(90deg, ${s.color} 0 4px, transparent 4px 7px)`
                : s.color,
            }}
          />
          {s.label}
        </span>
      ))}
    </div>
  );
}
