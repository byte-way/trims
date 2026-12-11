"use client";

import { IconAlertTriangle, IconRefresh } from "@tabler/icons-react";
import { cn } from "@/lib/utils";

/**
 * The failed state shared by the Insights cards.
 *
 * They had none, so a failed request fell through to the empty state and read
 * "Not enough data to forecast yet", "No dark social traffic detected" or
 * "No alerts", which are claims about the link, not about the request.
 *
 * `bare` drops the card frame for panels that already sit inside a ChartCard.
 */
export function InsightError({
  what,
  onRetry,
  retrying,
  bare,
  className,
}: {
  /** Finishes "Couldn't load …", e.g. "the forecast". */
  what: string;
  onRetry?: () => void;
  retrying?: boolean;
  bare?: boolean;
  className?: string;
}) {
  return (
    <div
      role="alert"
      className={cn(
        bare
          ? "py-8"
          : "rounded-[10px] border border-dashed border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4 py-8",
        "flex flex-col items-center justify-center text-center",
        className,
      )}
    >
      <IconAlertTriangle size={16} className="mb-2 text-[var(--text-300)]" aria-hidden="true" />
      <p className="text-[12px] font-medium text-[var(--text-200)]">Couldn&apos;t load {what}.</p>
      {onRetry && (
        <button
          type="button"
          onClick={onRetry}
          disabled={retrying}
          className="focus-ring mt-2 inline-flex h-7 items-center gap-1 rounded-[6px] border border-[var(--border-subtle)] px-2 text-[12px] text-[var(--text-200)] transition-colors hover:bg-[rgba(var(--wash-rgb),0.04)] hover:text-[var(--text-100)] disabled:opacity-60"
        >
          <IconRefresh size={12} className={retrying ? "animate-spin" : undefined} aria-hidden="true" />
          {retrying ? "Retrying…" : "Try again"}
        </button>
      )}
    </div>
  );
}
