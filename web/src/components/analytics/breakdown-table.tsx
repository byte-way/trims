"use client";

import { useState } from "react";
import { cn } from "@/lib/utils";
import { motion } from "framer-motion";

interface BreakdownRow {
  label: string;
  value: number;
  pct: number;
  icon?: React.ReactNode;
  flag?: string;
}

interface BreakdownTableProps {
  rows: BreakdownRow[];
  valueLabel?: string;
  accentColor?: string;
  maxRows?: number;
  onRowClick?: (label: string) => void;
}

const COLOR_MAP: Record<string, string> = {
  primary: "from-primary to-primary",
  blue: "from-blue-500 to-blue-400",
  brandSoft: "from-violet-500 to-violet-400",
  amber: "from-amber-500 to-amber-400",
  emerald: "from-emerald-500 to-emerald-400",
};

export function BreakdownTable({
  rows, valueLabel = "Clicks", accentColor = "primary", maxRows = 10, onRowClick,
}: BreakdownTableProps) {
  // "Show N more" expands past the first maxRows rows.
  const [expanded, setExpanded] = useState(false);
  const maxPct = Math.max(...rows.map(r => r.pct), 1);
  const display = expanded ? rows : rows.slice(0, maxRows);
  const gradient = COLOR_MAP[accentColor] ?? COLOR_MAP.primary;

  return (
    <div className="space-y-1">
      {/* Header */}
      <div className="flex items-center justify-between px-1 mb-2">
        <span className="text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">Source</span>
        <div className="flex items-center gap-4 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
          <span>{valueLabel}</span>
          <span className="w-8 text-right">%</span>
        </div>
      </div>

      {display.map((row, i) => {
        const barWidth = maxPct > 0 ? (row.pct / maxPct) * 100 : 0;
        return (
          <motion.div
            key={row.label}
            initial={{ opacity: 0, x: -6 }}
            animate={{ opacity: 1, x: 0 }}
            transition={{ delay: Math.min(i * 0.03, 0.3), duration: 0.2 }}
            onClick={() => onRowClick?.(row.label)}
            // Clickable rows are reachable by keyboard too.
            role={onRowClick ? "button" : undefined}
            tabIndex={onRowClick ? 0 : undefined}
            onKeyDown={onRowClick ? (e) => {
              if (e.key === "Enter" || e.key === " ") { e.preventDefault(); onRowClick(row.label); }
            } : undefined}
            className={cn(
              "group relative flex items-center justify-between px-2 py-2 rounded-md hover:bg-secondary/50 transition-colors",
              onRowClick && "cursor-pointer focus-ring"
            )}
          >
            {/* Background bar */}
            <div className="absolute inset-y-0 left-0 rounded-md overflow-hidden">
              <motion.div
                className={cn("h-full bg-gradient-to-r opacity-[0.08]", gradient)}
                initial={{ width: 0 }}
                animate={{ width: `${barWidth}%` }}
                transition={{ duration: 0.5, delay: Math.min(i * 0.04, 0.4) }}
              />
            </div>

            {/* Label */}
            <div className="relative flex items-center gap-2 min-w-0">
              {row.flag && <span className="text-sm">{row.flag}</span>}
              {row.icon}
              <span className="text-sm font-medium truncate">{row.label}</span>
            </div>

            {/* Values */}
            <div className="relative flex items-center gap-4">
              <span className="text-sm tabular-nums font-medium">{row.value.toLocaleString()}</span>
              <span className="text-xs tabular-nums text-muted-foreground w-8 text-right">{row.pct}%</span>
            </div>
          </motion.div>
        );
      })}

      {rows.length > maxRows && (
        <button
          type="button"
          onClick={() => setExpanded((v) => !v)}
          aria-expanded={expanded}
          className="focus-ring w-full rounded-md text-center text-xs text-muted-foreground hover:text-foreground py-2 transition-colors"
        >
          {expanded ? "Show fewer" : `Show ${rows.length - maxRows} more`}
        </button>
      )}

      {rows.length === 0 && (
        <div className="text-center text-sm text-muted-foreground py-8">No data yet</div>
      )}
    </div>
  );
}

// Simple column-based table for public/shared pages
interface DataTableColumn {
  key: string;
  label: string;
  align?: "left" | "right" | "center";
}

interface DataTableProps {
  columns: DataTableColumn[];
  data: Record<string, string | number>[];
  isLoading?: boolean;
}

export function DataTable({ columns, data, isLoading }: DataTableProps) {
  if (isLoading) {
    return (
      <div className="space-y-2">
        {Array.from({ length: 5 }).map((_, i) => (
          <div key={i} className="h-8 rounded bg-muted/50 animate-pulse" />
        ))}
      </div>
    );
  }

  if (data.length === 0) {
    return <div className="text-center text-sm text-muted-foreground py-8">No data yet</div>;
  }

  return (
    <div className="overflow-x-auto">
      <table className="w-full text-sm">
        <thead>
          <tr className="border-b">
            {columns.map((col) => (
              <th
                key={col.key}
                className={cn(
                  "py-2 px-2 text-xs font-semibold uppercase tracking-wider text-muted-foreground",
                  col.align === "right" ? "text-right" : "text-left"
                )}
              >
                {col.label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {data.map((row, i) => (
            <tr key={i} className="border-b last:border-0 hover:bg-muted/30 transition-colors">
              {columns.map((col) => (
                <td
                  key={col.key}
                  className={cn(
                    "py-2 px-2",
                    col.align === "right" ? "text-right tabular-nums" : "text-left"
                  )}
                >
                  {row[col.key] ?? "—"}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
