"use client";

// Shared pieces for the campaign list and detail screens: status labels, the
// reporting-window picker, and money/count formatting that never adds amounts in
// different currencies together.

import type { CampaignDays, CurrencyTotal } from "@/lib/api";
import { cn } from "@/lib/utils";

// The only statuses the API stores (campaigns.status CHECK constraint).
//
// A coloured dot and a word, in a soft pill, the way the Links page shows a link's
// status. The old boxed chips were the loudest thing on every row.
const CAMPAIGN_STATUS: Record<string, { label: string; cls: string; dot: string }> = {
  active:    { label: "Active",    cls: "text-[var(--text-200)]", dot: "bg-emerald-500" },
  paused:    { label: "Paused",    cls: "text-[#B45309]",         dot: "bg-amber-500" },
  scheduled: { label: "Scheduled", cls: "text-[#2563EB]",         dot: "bg-blue-500" },
  ended:     { label: "Ended",     cls: "text-[var(--text-300)]", dot: "bg-[var(--text-300)]" },
};

function statusOf(status: string) {
  return CAMPAIGN_STATUS[status] ?? {
    label: status || "Unknown",
    cls: "text-[var(--text-300)]",
    dot: "bg-[var(--text-300)]",
  };
}

export function StatusBadge({ status, className }: { status: string; className?: string }) {
  const s = statusOf(status);
  return (
    <span className={cn(
      "inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-2 py-px text-[11px] font-medium",
      s.cls, className,
    )}>
      <span className={cn("h-1.5 w-1.5 shrink-0 rounded-full", s.dot)} aria-hidden />
      {s.label}
    </span>
  );
}

/**
 * "Mar 1 – Mar 31", "From Mar 1", "Until Mar 31", or "" with no dates. The year is
 * shown only when it isn't this year.
 */
export function scheduleLabel(start?: string, end?: string): string {
  const thisYear = new Date().getFullYear();
  const fmt = (d: string) => {
    const t = new Date(`${d}T00:00:00`);
    if (isNaN(t.getTime())) return d;
    const opts: Intl.DateTimeFormatOptions = t.getFullYear() === thisYear
      ? { month: "short", day: "numeric" }
      : { month: "short", day: "numeric", year: "numeric" };
    return t.toLocaleDateString(undefined, opts);
  };
  if (start && end) return `${fmt(start)} – ${fmt(end)}`;
  if (start) return `From ${fmt(start)}`;
  if (end) return `Until ${fmt(end)}`;
  return "";
}

/**
 * Go RE2 syntax that JavaScript's RegExp reads differently or rejects: POSIX classes,
 * \p{...}, \Q...\E, \A, \z and flag groups like (?i). UTM patterns run on the server as
 * RE2, so a pattern using any of these is left for the server to judge rather than
 * refusing a value the server would accept. (?: groups behave the same in both.
 */
export const RE2_ONLY_SYNTAX = /\[\[:|\\[pPQEAz]|\(\?(?!:)/;

/** Today as YYYY-MM-DD in UTC, the day the server's status worker uses. */
export function todayUTC(): string {
  return new Date().toISOString().slice(0, 10);
}

const DAY_OPTIONS: Array<{ value: CampaignDays; label: string; short: string }> = [
  { value: "7", label: "Last 7 days", short: "7d" },
  { value: "30", label: "Last 30 days", short: "30d" },
  { value: "90", label: "Last 90 days", short: "90d" },
  { value: "365", label: "Last 12 months", short: "12m" },
  { value: "all", label: "All time", short: "All" },
];

export function daysLabel(days: CampaignDays): string {
  return DAY_OPTIONS.find((o) => o.value === days)?.label ?? "Last 30 days";
}

export function isCampaignDays(v: string | null | undefined): v is CampaignDays {
  return !!v && DAY_OPTIONS.some((o) => o.value === v);
}

/** Segmented control for the reporting window. Every number on screen follows it. */
export function DaysPicker({ value, onChange, className }: {
  value: CampaignDays; onChange: (d: CampaignDays) => void; className?: string;
}) {
  return (
    <div role="radiogroup" aria-label="Reporting period"
      className={cn("flex items-center gap-0.5 overflow-x-auto rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-overlay)] p-0.5", className)}>
      {DAY_OPTIONS.map((o) => (
        <button key={o.value} type="button" role="radio" aria-checked={value === o.value}
          aria-label={o.label} title={o.label}
          onClick={() => onChange(o.value)}
          className={cn(
            "h-7 min-w-[40px] flex-1 whitespace-nowrap rounded-[5px] px-2 text-xs font-medium transition-colors sm:flex-initial",
            value === o.value ? "bg-[var(--bg-elevated)] text-[var(--text-100)] shadow-sm" : "text-[var(--text-300)] hover:text-[var(--text-100)]",
          )}>
          {o.short}
        </button>
      ))}
    </div>
  );
}

// Currencies whose minor unit is the major unit, so amounts are not divided by 100.
const ZERO_DECIMAL = new Set(["bif", "clp", "djf", "gnf", "jpy", "kmf", "krw", "mga", "pyg", "rwf", "ugx", "vnd", "vuv", "xaf", "xof", "xpf"]);

/** Formats a minor-unit amount in its own currency. */
export function fmtMoney(minor: number | undefined | null, currency?: string): string {
  const cur = (currency || "usd").toLowerCase();
  const major = ZERO_DECIMAL.has(cur) ? (minor ?? 0) : (minor ?? 0) / 100;
  try {
    return new Intl.NumberFormat(undefined, {
      style: "currency", currency: cur.toUpperCase(),
      maximumFractionDigits: ZERO_DECIMAL.has(cur) ? 0 : 2,
    }).format(major);
  } catch {
    return `${cur.toUpperCase()} ${major.toFixed(ZERO_DECIMAL.has(cur) ? 0 : 2)}`;
  }
}

/** Major units typed by a person -> minor units, or null when not a valid amount. */
export function toMinor(input: string, currency?: string): number | null {
  const t = input.trim();
  if (t === "") return 0;
  const n = Number(t);
  if (!isFinite(n) || n < 0) return null;
  return Math.round(ZERO_DECIMAL.has((currency || "usd").toLowerCase()) ? n : n * 100);
}

export function fromMinor(minor: number | undefined, currency?: string): string {
  if (!minor) return "";
  return String(ZERO_DECIMAL.has((currency || "usd").toLowerCase()) ? minor : minor / 100);
}

/** Revenue headline plus the other currencies, listed separately and never summed. */
export function revenueParts(totals: CurrencyTotal[]): { headline: string; others: string[] } {
  if (!totals.length) return { headline: fmtMoney(0), others: [] };
  const sorted = [...totals].sort((a, b) => b.amount - a.amount);
  return {
    headline: fmtMoney(sorted[0].amount, sorted[0].currency),
    others: sorted.slice(1).map((t) => fmtMoney(t.amount, t.currency)),
  };
}

export function fmtCount(n: number | undefined | null): string {
  return (n ?? 0).toLocaleString();
}

/** Readable message from an API error (the backend sends {error} or {message}). */
export function errorText(err: unknown, fallback: string): string {
  return err instanceof Error && err.message && !err.message.startsWith("API Error") ? err.message : fallback;
}

export const CURRENCIES = ["usd", "eur", "gbp", "inr", "cad", "aud", "jpy", "sgd", "aed", "brl"];
