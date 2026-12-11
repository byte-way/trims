"use client";

import { format } from "date-fns";
import { toast } from "sonner";
import { triggerUpgrade } from "@/lib/store/upgrade-store";

type ListFilterKey = "domains" | "campaigns" | "tags" | "countries" | "devices" | "referrerType";

export interface AnalyticsExportParams {
  workspaceId: string;
  period: string;
  /** Export one link. Leave out to export every link in the workspace. */
  alias?: string;
  /** The same list filters the summary request uses, so the file matches the screen. */
  filters?: Partial<Record<ListFilterKey, string[]>>;
}

/**
 * Downloads GET /api/analytics/export as a CSV for the whole workspace, with
 * feedback on success and a readable error (including the plan gate), rather
 * than opening the URL in a new tab.
 */
export async function downloadAnalyticsExport({ workspaceId, period, alias, filters }: AnalyticsExportParams): Promise<boolean> {
  const search = new URLSearchParams({ format: "csv", period });
  if (workspaceId) search.set("workspace", workspaceId);
  if (alias) search.set("alias", alias);
  for (const [key, values] of Object.entries(filters ?? {})) {
    const clean = (values ?? []).map((v) => v.trim()).filter(Boolean);
    if (clean.length > 0) search.set(key, clean.join(","));
  }

  const toastId = toast.loading("Preparing your CSV…");
  try {
    const res = await fetch(`/api/analytics/export?${search.toString()}`, { credentials: "include" });
    if (!res.ok) {
      const body = await res.json().catch(() => null);
      if (res.status === 403 && body?.code === "upgrade_required") {
        toast.dismiss(toastId);
        triggerUpgrade({ feature: body.feature, requiredPlan: body.requiredPlan, message: body.error });
        return false;
      }
      throw new Error(typeof body?.error === "string" ? body.error : "");
    }
    const blob = await res.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `trims-analytics-${alias ? `${alias}-` : ""}${period}-${format(new Date(), "yyyy-MM-dd")}.csv`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    // Revoking straight after click() can cancel the download in Safari.
    setTimeout(() => URL.revokeObjectURL(url), 10_000);
    toast.success("Export downloaded", { id: toastId });
    return true;
  } catch (err) {
    const message = err instanceof Error && err.message ? err.message : "Couldn't export analytics. Try again.";
    toast.error(message, { id: toastId });
    return false;
  }
}
