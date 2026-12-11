"use client";

import { useCallback, useState } from "react";
import { toast } from "sonner";
import { api, type AnalyticsQueryParams } from "@/lib/api";
import { useFeatureAccess, type FeatureAccess } from "@/lib/hooks/use-plan-features";
import { triggerUpgrade } from "@/lib/store/upgrade-store";
import { minPlanFor } from "@/lib/feature-min-plan";

export type ExportFormat = "csv" | "json";

export interface AnalyticsExportParams extends AnalyticsQueryParams {
  /** Omit for a workspace-wide export (same scope + filters as the summary). */
  alias?: string;
  period?: string;
  format?: ExportFormat;
}

const FEATURE = "advanced_analytics";

function filenameFrom(res: Response, fallback: string): string {
  const cd = res.headers.get("Content-Disposition") ?? "";
  const m = /filename\*?=(?:UTF-8'')?"?([^";]+)"?/i.exec(cd);
  return m?.[1] ? decodeURIComponent(m[1]) : fallback;
}

async function errorMessage(res: Response): Promise<{ message: string; upgrade?: { feature?: string; requiredPlan?: string; error?: string } }> {
  let body: unknown = null;
  try {
    body = await res.json();
  } catch {
    // non-JSON error body
  }
  const b = (body ?? {}) as { code?: string; error?: string; message?: string; feature?: string; requiredPlan?: string };
  if (res.status === 403 && b.code === "upgrade_required") {
    return { message: b.error ?? "Export requires a paid plan.", upgrade: b };
  }
  return { message: b.error ?? b.message ?? `Export failed (${res.status})` };
}

/**
 * Analytics export via fetch + blob so HTTP errors are detectable. Export is an
 * advanced-analytics (paid) route server-side; plans without it get the upgrade
 * modal instead of a request that can only 403.
 */
export function useAnalyticsExport(): {
  access: FeatureAccess;
  locked: boolean;
  busy: ExportFormat | null;
  exportAnalytics: (params: AnalyticsExportParams) => Promise<void>;
} {
  const access = useFeatureAccess(FEATURE);
  const locked = access === "denied";
  const [busy, setBusy] = useState<ExportFormat | null>(null);

  const exportAnalytics = useCallback(
    async (params: AnalyticsExportParams) => {
      if (busy) return;
      if (locked) {
        triggerUpgrade({
          feature: FEATURE,
          requiredPlan: minPlanFor(FEATURE),
          message: "Exporting analytics is available on paid plans.",
        });
        return;
      }
      const format = params.format ?? "csv";
      const { alias, ...rest } = params;
      setBusy(format);
      try {
        const url = api.analytics.exportUrl({
          ...rest,
          ...(alias ? { alias } : {}),
          format,
        });
        const res = await fetch(url, { credentials: "include" });
        if (!res.ok) {
          const { message, upgrade } = await errorMessage(res);
          if (upgrade) {
            triggerUpgrade({
              feature: upgrade.feature ?? FEATURE,
              requiredPlan: upgrade.requiredPlan ?? minPlanFor(FEATURE),
              message,
            });
          }
          toast.error(message);
          return;
        }
        const blob = await res.blob();
        const href = URL.createObjectURL(blob);
        const a = document.createElement("a");
        a.href = href;
        a.download = filenameFrom(res, `${alias || "workspace"}-analytics.${format}`);
        document.body.appendChild(a);
        a.click();
        a.remove();
        setTimeout(() => URL.revokeObjectURL(href), 1000);
        if (res.headers.get("X-Trims-Truncated") === "1" || res.headers.get("X-Truncated") === "1") {
          toast.warning("Export downloaded, but it was capped", {
            description: "The file hit the export row limit. Narrow the date range or filters to get everything.",
          });
        } else {
          toast.success("Export downloaded");
        }
      } catch {
        toast.error("Export failed. Check your connection and try again.");
      } finally {
        setBusy(null);
      }
    },
    [busy, locked],
  );

  return { access, locked, busy, exportAnalytics };
}
