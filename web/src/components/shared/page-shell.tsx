"use client";

// Shared page chrome for the revenue screens (Customers, Attribution, Pixels).
// One header, one KPI strip and one section card, so the three pages read as one
// product instead of three differently-sized experiments.

import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

export function PageHeader({
  eyebrow, title, description, actions, className,
}: {
  eyebrow?: string;
  title: string;
  description?: ReactNode;
  actions?: ReactNode;
  className?: string;
}) {
  return (
    <header className={cn("flex flex-col gap-4 border-b border-[var(--border-subtle)] pb-5 lg:flex-row lg:items-end lg:justify-between", className)}>
      <div className="min-w-0">
        {eyebrow && (
          <p className="text-[11px] font-semibold uppercase tracking-[0.12em] text-[var(--text-400)]">{eyebrow}</p>
        )}
        <h1 className="mt-1 text-[22px] font-semibold leading-tight tracking-[-0.02em] text-[var(--text-100)] sm:text-[26px]">
          {title}
        </h1>
        {description && (
          <p className="mt-1.5 max-w-2xl text-[13px] leading-relaxed text-[var(--text-300)]">{description}</p>
        )}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
    </header>
  );
}

export interface Kpi {
  label: string;
  value: ReactNode;
  hint?: ReactNode;
  icon?: ReactNode;
  tone?: "default" | "good" | "bad";
}

/** A joined strip of figures: one bordered rectangle, divided cells. */
export function KpiStrip({ items, loading, className }: { items: Kpi[]; loading?: boolean; className?: string }) {
  return (
    <section
      aria-label="Key figures"
      className={cn(
        "grid overflow-hidden rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)]",
        "grid-cols-2 lg:grid-cols-4",
        "[&>*]:border-[var(--border-subtle)] [&>*:nth-child(odd)]:border-r lg:[&>*]:border-r lg:[&>*:last-child]:border-r-0",
        "[&>*:nth-child(-n+2)]:border-b lg:[&>*:nth-child(-n+2)]:border-b-0",
        className,
      )}
    >
      {items.map((k) => (
        <div key={k.label} className="min-w-0 px-4 py-3.5">
          <div className="flex items-center justify-between gap-2">
            <p className="truncate text-[12px] font-medium text-[var(--text-300)]">{k.label}</p>
            {k.icon && <span className="shrink-0 text-[var(--text-400)]" aria-hidden="true">{k.icon}</span>}
          </div>
          {loading ? (
            <div className="mt-2 h-6 w-20 rounded bg-[var(--bg-overlay)] shimmer" />
          ) : (
            <p className={cn(
              "mt-1 truncate font-mono text-[21px] font-semibold tabular-nums tracking-[-0.03em] text-[var(--text-100)]",
              k.tone === "good" && "text-[var(--success)]",
              k.tone === "bad" && "text-[var(--danger)]",
            )}>
              {k.value}
            </p>
          )}
          {k.hint && <p className="mt-0.5 truncate text-[12px] text-[var(--text-400)]">{k.hint}</p>}
        </div>
      ))}
    </section>
  );
}

export function SectionCard({
  title, description, actions, children, className, bodyClassName, flush,
}: {
  title?: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
  bodyClassName?: string;
  /** No body padding, for tables and lists that run edge to edge. */
  flush?: boolean;
}) {
  return (
    <section className={cn("overflow-hidden rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)]", className)}>
      {(title || actions) && (
        <div className="flex flex-col gap-2 border-b border-[var(--border-subtle)] px-4 py-3 sm:flex-row sm:items-center sm:justify-between">
          <div className="min-w-0">
            {title && <h2 className="text-[13.5px] font-semibold text-[var(--text-100)]">{title}</h2>}
            {description && <p className="mt-0.5 text-[12px] leading-snug text-[var(--text-300)]">{description}</p>}
          </div>
          {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
        </div>
      )}
      <div className={cn(!flush && "p-4", bodyClassName)}>{children}</div>
    </section>
  );
}
