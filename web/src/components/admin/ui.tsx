"use client";

/**
 * Shared primitives for the operator console.
 *
 * These exist so the console has one visual language instead of each page
 * assembling its own cards, and so the pure-black palette lives in one place.
 * Colour carries meaning here and nothing else: red is destructive, amber is
 * "at risk but recoverable", green is healthy, everything else is greyscale.
 */

import * as React from "react";
import { cn } from "@/lib/utils";
import { IconLoader2 } from "@tabler/icons-react";
import { Button } from "@/components/ui/button";
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent,
  AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle,
} from "@/components/ui/alert-dialog";

/** Bordered black panel. The console's only container. */
export function Panel({
  title,
  description,
  actions,
  className,
  bodyClassName,
  tone = "default",
  children,
}: {
  title?: React.ReactNode;
  description?: React.ReactNode;
  actions?: React.ReactNode;
  className?: string;
  bodyClassName?: string;
  tone?: "default" | "danger" | "warn";
  children?: React.ReactNode;
}) {
  const toneBorder =
    tone === "danger"
      ? "border-red-500/25"
      : tone === "warn"
        ? "border-amber-500/25"
        : "border-white/[0.08]";
  return (
    <section className={cn("rounded-lg border bg-black", toneBorder, className)}>
      {/* The header wraps on narrow screens, so a search box plus a Segmented control stays inside
          the panel on a phone. */}
      {(title || description || actions) && (
        <header className="flex flex-wrap items-start justify-between gap-x-4 gap-y-2 border-b border-white/[0.06] px-5 py-4">
          <div className="min-w-0">
            {title && <h2 className="text-[13px] font-medium text-[#EDEDED]">{title}</h2>}
            {description && (
              <p className="mt-1 text-[12px] leading-relaxed text-[#8F8F8F]">{description}</p>
            )}
          </div>
          {actions && <div className="flex max-w-full flex-wrap items-center gap-2">{actions}</div>}
        </header>
      )}
      <div className={cn("px-5 py-4", bodyClassName)}>{children}</div>
    </section>
  );
}

/**
 * A single metric. `hint` is for the caveat that belongs next to the number
 * rather than in a footnote nobody reads: an estimate should say so where it
 * is displayed.
 */
export function StatTile({
  label,
  value,
  hint,
  tone = "default",
}: {
  label: string;
  value: React.ReactNode;
  hint?: string;
  tone?: "default" | "good" | "warn" | "bad";
}) {
  const valueColor =
    tone === "good"
      ? "text-emerald-400"
      : tone === "warn"
        ? "text-amber-400"
        : tone === "bad"
          ? "text-red-400"
          : "text-[#EDEDED]";
  return (
    <div className="rounded-lg border border-white/[0.08] bg-black px-4 py-3.5">
      <p className="text-[12px] uppercase tracking-wide text-[#6B6B6B]">{label}</p>
      <p className={cn("tabnum mt-1.5 text-[22px] font-medium leading-none", valueColor)}>{value}</p>
      {hint && <p className="mt-1.5 text-[12px] text-[#6B6B6B]">{hint}</p>}
    </div>
  );
}

const PILL_TONES: Record<string, string> = {
  neutral: "border-white/[0.12] text-[#A1A1A1]",
  good: "border-emerald-500/30 text-emerald-400",
  warn: "border-amber-500/30 text-amber-400",
  bad: "border-red-500/30 text-red-400",
  info: "border-sky-500/30 text-sky-300",
};

export function Pill({
  children,
  tone = "neutral",
  className,
}: {
  children: React.ReactNode;
  tone?: keyof typeof PILL_TONES;
  className?: string;
}) {
  return (
    <span
      className={cn(
        "inline-flex items-center rounded-full border px-2 py-0.5 text-[11px] font-medium uppercase tracking-wide",
        PILL_TONES[tone],
        className
      )}
    >
      {children}
    </span>
  );
}

/** Maps a subscription status to a tone. Kept here so every screen agrees. */
export function subscriptionTone(status: string): keyof typeof PILL_TONES {
  switch (status) {
    case "active":
      return "good";
    case "trialing":
      return "info";
    case "past_due":
      return "warn";
    case "canceled":
    case "cancelled":
    case "paused":
      return "bad";
    default:
      return "neutral";
  }
}

/** Segmented filter control. */
export function Segmented<T extends string>({
  value,
  onChange,
  options,
}: {
  value: T;
  onChange: (v: T) => void;
  options: { value: T; label: string; count?: number }[];
}) {
  return (
    <div className="inline-flex items-center gap-1 rounded-lg border border-white/[0.08] bg-black p-1">
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          onClick={() => onChange(o.value)}
          aria-pressed={value === o.value}
          className={cn(
            "rounded-md px-2.5 py-1 text-[12px] transition-colors",
            value === o.value
              ? "bg-white/[0.09] text-[#EDEDED]"
              : "text-[#8F8F8F] hover:bg-white/[0.04] hover:text-[#EDEDED]"
          )}
        >
          {o.label}
          {typeof o.count === "number" && (
            <span className="tabnum ml-1.5 text-[#6B6B6B]">{o.count}</span>
          )}
        </button>
      ))}
    </div>
  );
}

export function EmptyState({ title, description }: { title: string; description?: string }) {
  return (
    <div className="flex flex-col items-center justify-center gap-1.5 py-12 text-center">
      <p className="text-[13px] text-[#A1A1A1]">{title}</p>
      {description && <p className="max-w-md text-[12px] text-[#6B6B6B]">{description}</p>}
    </div>
  );
}

/**
 * A request failed. Never shown as an empty list or zeros: on these screens an
 * empty blocklist or audit log reads as "all clear", which is the wrong
 * conclusion exactly when something is broken.
 */
export function ErrorState({
  title,
  message,
  onRetry,
  retrying,
}: {
  title: string;
  message?: string;
  onRetry?: () => void;
  retrying?: boolean;
}) {
  return (
    <div role="alert" className="flex flex-col items-center justify-center gap-2 py-10 text-center">
      <p className="text-[13px] text-[#EDEDED]">{title}</p>
      {message && <p className="max-w-md text-[12px] text-[#8F8F8F]">{message}</p>}
      {onRetry && (
        <Button size="sm" variant="outline" onClick={onRetry} disabled={retrying} className="mt-1 gap-1.5">
          {retrying && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
          Retry
        </Button>
      )}
    </div>
  );
}

/**
 * Confirmation for operator actions that change other people's accounts or the
 * whole platform. It names the target in `description` and closes before
 * running `onConfirm`, so the step-up prompt that action may open never stacks
 * on top of this dialog (the same order the links page uses).
 */
export function ConfirmDialog({
  open,
  onOpenChange,
  title,
  description,
  confirmLabel,
  destructive,
  onConfirm,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description: React.ReactNode;
  confirmLabel: string;
  destructive?: boolean;
  onConfirm: () => void;
}) {
  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      {/* `admin-shell` again: Radix portals this outside the console layout. */}
      <AlertDialogContent className="admin-shell border-white/[0.1] bg-black">
        <AlertDialogHeader>
          <AlertDialogTitle>{title}</AlertDialogTitle>
          <AlertDialogDescription asChild>
            <div className="text-[12.5px] leading-relaxed text-[#A1A1A1]">{description}</div>
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
          <AlertDialogAction
            className={cn(destructive && "bg-red-600 text-white hover:bg-red-600/90")}
            onClick={() => {
              onOpenChange(false);
              onConfirm();
            }}
          >
            {confirmLabel}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

function Spinner({ className }: { className?: string }) {
  return <IconLoader2 className={cn("h-4 w-4 animate-spin text-[#6B6B6B]", className)} />;
}

export function LoadingBlock({ label = "Loading" }: { label?: string }) {
  return (
    <div className="flex items-center justify-center gap-2 py-16">
      <Spinner />
      <span className="text-[12px] text-[#6B6B6B]">{label}…</span>
    </div>
  );
}

/** Table shell with the console's row rhythm. */
export function Table({ head, children }: { head: React.ReactNode; children: React.ReactNode }) {
  return (
    <div className="overflow-x-auto">
      <table className="w-full border-collapse text-left">
        <thead>
          <tr className="border-b border-white/[0.06]">{head}</tr>
        </thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  );
}

export function Th({ children, className }: { children?: React.ReactNode; className?: string }) {
  return (
    <th
      className={cn(
        "whitespace-nowrap px-3 py-2 text-[11px] font-medium uppercase tracking-wide text-[#6B6B6B]",
        className
      )}
    >
      {children}
    </th>
  );
}

export function Td({ children, className }: { children?: React.ReactNode; className?: string }) {
  return <td className={cn("px-3 py-2.5 align-middle text-[12px] text-[#EDEDED]", className)}>{children}</td>;
}

export function Tr({ children, className }: { children: React.ReactNode; className?: string }) {
  return (
    <tr className={cn("border-b border-white/[0.04] last:border-0 hover:bg-white/[0.02]", className)}>
      {children}
    </tr>
  );
}

/**
 * A health indicator. `ok === null` means "not configured", which is a third
 * state and not the same as broken: a missing Redis in local dev is expected,
 * a broken one in production is not.
 */
function StatusDot({ ok }: { ok: boolean | null }) {
  const cls = ok === null ? "bg-[#3F3F46]" : ok ? "bg-emerald-500" : "bg-red-500";
  // The colour alone carried the status; screen readers get it as text.
  return (
    <>
      <span aria-hidden="true" className={cn("inline-block h-1.5 w-1.5 shrink-0 rounded-full", cls)} />
      <span className="sr-only">{ok === null ? "Not configured" : ok ? "OK" : "Failing"}</span>
    </>
  );
}

export function HealthRow({
  label,
  ok,
  detail,
  children,
}: {
  label: string;
  ok: boolean | null;
  detail?: React.ReactNode;
  children?: React.ReactNode;
}) {
  return (
    <div className="flex items-start justify-between gap-4 border-b border-white/[0.04] py-2.5 last:border-0">
      <div className="flex min-w-0 items-center gap-2">
        <StatusDot ok={ok} />
        <span className="text-[12px] text-[#EDEDED]">{label}</span>
      </div>
      <div className="tabnum shrink-0 text-right text-[12px] text-[#8F8F8F]">
        {detail}
        {children}
      </div>
    </div>
  );
}

/** Relative time, for "how stale is this". */
export function relativeTime(iso?: string): string {
  if (!iso) return "never";
  const then = new Date(iso).getTime();
  if (Number.isNaN(then)) return "unknown";
  const secs = Math.max(0, Math.floor((Date.now() - then) / 1000));
  if (secs < 60) return `${secs}s ago`;
  const mins = Math.floor(secs / 60);
  if (mins < 60) return `${mins}m ago`;
  const hours = Math.floor(mins / 60);
  if (hours < 48) return `${hours}h ago`;
  return `${Math.floor(hours / 24)}d ago`;
}

/** Trims a URL for a table cell without hiding the host, which is what matters. */
export function shortenUrl(raw: string, max = 52): string {
  const s = (raw ?? "").replace(/^https?:\/\//, "");
  return s.length > max ? `${s.slice(0, max - 1)}…` : s;
}

/**
 * Returns a URL safe to put in an href, or undefined.
 *
 * The console is the one screen that renders arbitrary tenant-supplied
 * destination URLs as clickable anchors, and it runs on the highest-value origin
 * in the system. The API rejects non-http(s) schemes at link creation, so a
 * `javascript:` destination should not exist, but "should not exist" is not a
 * control. Rows predate that validation, and importers are a second write path.
 * One bad row would otherwise be a click-to-execute XSS against an operator
 * session, so the scheme is checked again at render time.
 *
 * React escapes text content automatically; href is the exception, because a
 * `javascript:` URL is not markup and so is not escaped.
 */
export function safeHref(raw: string): string | undefined {
  const s = (raw ?? "").trim();
  if (!s) return undefined;
  try {
    // Parsed rather than pattern-matched: "java\tscript:alert(1)" and
    // "JaVaScRiPt:alert(1)" both defeat a naive prefix check, and the URL parser
    // normalises them into a protocol this can compare.
    const u = new URL(s);
    return u.protocol === "http:" || u.protocol === "https:" ? s : undefined;
  } catch {
    // Relative or unparseable: not something to hand to the browser as a link.
    return undefined;
  }
}
