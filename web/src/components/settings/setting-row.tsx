"use client";

import { Label } from "@/components/ui/label";
import { cn } from "@/lib/utils";

/**
 * Tight horizontal settings row: label + description on the left, control on
 * the right, so settings pages stay compact.
 *
 * Stacks on small screens, side-by-side on sm+.
 */
export function SettingRow({
  title, description, htmlFor, children, className,
}: {
  title: string;
  description?: React.ReactNode;
  htmlFor?: string;
  children: React.ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("grid gap-3 sm:grid-cols-[1fr_minmax(260px,400px)] sm:items-start", className)}>
      <div className="space-y-0.5">
        <Label htmlFor={htmlFor} className="text-sm font-medium text-[var(--text-100)]">
          {title}
        </Label>
        {description && (
          <p className="text-xs text-[var(--text-300)] leading-snug">{description}</p>
        )}
      </div>
      <div className="min-w-0">{children}</div>
    </div>
  );
}

/** Subtle 1px divider between adjacent rows inside a settings card. */
export function SettingDivider() {
  return <div className="border-t border-[var(--border-subtle)]" />;
}

/**
 * Sticky-feel footer save bar shown only when a card is dirty. Two-button
 * layout: Discard (ghost) + Save (primary). The card decides when to show it.
 */
export function SettingFooter({
  children, className,
}: {
  children: React.ReactNode;
  className?: string;
}) {
  return (
    <div className={cn(
      "flex items-center justify-end gap-2 border-t border-[var(--border-subtle)] bg-[rgba(var(--bg-overlay-rgb),0.4)] px-5 py-3",
      className,
    )}>
      {children}
    </div>
  );
}
