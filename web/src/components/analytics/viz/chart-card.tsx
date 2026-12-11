"use client";

import { type ReactNode } from "react";
import { cn } from "@/lib/utils";

interface ChartCardProps {
  title?: string;
  subtitle?: string;
  /** Renders right of the title (e.g. range tabs, "Live" pill) */
  action?: ReactNode;
  /** Compact badge next to the title (e.g. "Live") */
  badge?: ReactNode;
  /** Optional bottom-right metadata, e.g. "Last 30 days" */
  footer?: ReactNode;
  children: ReactNode;
  className?: string;
  /** Disable internal padding (chart bleeds to the edge) */
  flush?: boolean;
}

/**
 * Standard chart card. Used as the container for every chart on the analytics
 * page. Has a subtle inner glow at the top, a hairline border, and a hover
 * state that brightens the border. Matches the spec in section 1.
 */
export function ChartCard({
  title,
  subtitle,
  action,
  badge,
  footer,
  children,
  className,
  flush,
}: ChartCardProps) {
  const hasHeader = Boolean(title || subtitle || action || badge);

  return (
    <div
      className={cn(
        "group/card relative overflow-hidden rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]",
        "transition-colors duration-200 hover:border-[var(--border-default)]",
        className,
      )}
    >
      {hasHeader && (
        <div
          className={cn(
            "relative z-[1] flex items-start justify-between gap-3 px-4 pt-3.5 pb-2.5",
          )}
        >
          <div className="min-w-0 flex-1">
            {title && (
              <div className="flex items-center gap-2">
                <h3 className="text-sm font-semibold leading-tight text-[var(--text-100)]">
                  {title}
                </h3>
                {badge}
              </div>
            )}
            {subtitle && (
              <p className="mt-0.5 text-[12px] leading-snug text-[var(--text-300)]">
                {subtitle}
              </p>
            )}
          </div>
          {action && <div className="shrink-0">{action}</div>}
        </div>
      )}

      <div
        className={cn(
          "relative z-[1]",
          flush ? "px-0 pb-0" : "px-4 pb-4",
          flush && hasHeader ? "pt-0" : !hasHeader && !flush ? "pt-4" : "",
        )}
      >
        {children}
      </div>

      {footer && (
        <div className="relative z-[1] border-t border-[var(--border-subtle)] px-4 py-2 text-[12px] text-[var(--text-300)]">
          {footer}
        </div>
      )}
    </div>
  );
}
