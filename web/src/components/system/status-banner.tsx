"use client";

/**
 * Operator status banner.
 *
 * Reads the public /api/platform/notice endpoint, which an operator sets from
 * /admin/controls. Rendered in the dashboard shell so a planned maintenance
 * window or a known incident reaches customers before the support queue does.
 *
 * Quiet about failure: if the endpoint errors or the backend is
 * unreachable, nothing renders. A banner component that shows an error is worse
 * than one that shows nothing: it would put a scary red bar on the dashboard
 * every time a fetch blipped.
 */

import { useEffect, useState } from "react";
import { IconAlertTriangle, IconInfoCircle, IconX } from "@tabler/icons-react";
import { backendUrl } from "@/lib/backend";
import { cn } from "@/lib/utils";

type Notice = { active: boolean; message?: string; level?: "info" | "warn" | "critical" };

const DISMISS_KEY = "trims.notice.dismissed";

export function StatusBanner() {
  const [notice, setNotice] = useState<Notice | null>(null);
  const [dismissed, setDismissed] = useState<string | null>(null);

  useEffect(() => {
    try {
      setDismissed(localStorage.getItem(DISMISS_KEY));
    } catch {
      /* private mode / storage disabled, just never treat it as dismissed */
    }

    let cancelled = false;
    const fetchNotice = async () => {
      try {
        const res = await fetch(backendUrl("/api/platform/notice"), { credentials: "omit" });
        if (!res.ok) return;
        const body = (await res.json()) as Notice;
        if (!cancelled) setNotice(body);
      } catch {
        /* silent by design */
      }
    };
    void fetchNotice();

    // Re-checked periodically so clearing a banner takes effect without the
    // customer reloading, which they will not do while something is broken.
    const t = setInterval(fetchNotice, 120_000);
    return () => {
      cancelled = true;
      clearInterval(t);
    };
  }, []);

  if (!notice?.active || !notice.message) return null;
  // Dismissal is keyed on the message text, so a new banner reappears even if the
  // previous one was dismissed. Keying it on a boolean would mean the first
  // dismissal silenced every future notice.
  if (dismissed === notice.message) return null;

  const level = notice.level ?? "info";
  const critical = level === "critical";
  const warn = level === "warn";

  return (
    <div
      role={critical ? "alert" : "status"}
      aria-live={critical ? "assertive" : "polite"}
      className={cn(
        "flex items-center gap-2.5 border-b px-4 py-2 text-[12px]",
        // red-200 and amber-100 only have contrast on the dark theme, so the
        // light theme gets dark ink on the same tint.
        critical
          ? "border-red-500/25 bg-red-500/10 text-red-200 [.light_&]:text-red-800"
          : warn
            ? "border-amber-500/25 bg-amber-500/10 text-amber-100 [.light_&]:text-amber-900"
            : "border-[rgba(var(--wash-rgb),0.1)] bg-[rgba(var(--wash-rgb),0.04)] text-[var(--text-200)]"
      )}
    >
      {critical || warn ? (
        <IconAlertTriangle className="h-4 w-4 shrink-0" />
      ) : (
        <IconInfoCircle className="h-4 w-4 shrink-0" />
      )}
      <span className="flex-1">{notice.message}</span>
      {/* Critical notices cannot be dismissed. If it is critical enough to set
          at that level, it is not something to let someone click away. */}
      {!critical && (
        <button
          type="button"
          aria-label="Dismiss notice"
          onClick={() => {
            setDismissed(notice.message ?? null);
            try {
              localStorage.setItem(DISMISS_KEY, notice.message ?? "");
            } catch {
              /* ignore */
            }
          }}
          className="flex h-6 w-6 shrink-0 items-center justify-center rounded opacity-60 transition-opacity hover:opacity-100 focus-visible:opacity-100"
        >
          <IconX className="h-3.5 w-3.5" />
        </button>
      )}
    </div>
  );
}
