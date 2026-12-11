"use client";

import { useQuery } from "@tanstack/react-query";
import { apiFetch } from "@/lib/api";
import { useAppStore } from "@/lib/store";

interface BillingFeatures {
  plan: string;
  features: Record<string, boolean>;
}

// Reads the current workspace's plan and feature flags from the backend, so
// premium controls can show as locked before a free user clicks them.
export function usePlanFeatures() {
  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id;
  const { data, isLoading, isError } = useQuery({
    queryKey: ["plan-features", workspaceId],
    queryFn: () => apiFetch<BillingFeatures>(`/api/billing?workspace=${encodeURIComponent(workspaceId ?? "")}`),
    enabled: !!workspaceId,
    staleTime: 60_000,
  });
  return {
    plan: data?.plan ?? "free",
    features: data?.features ?? {},
    // "resolved" means there is an answer to base the UI on. Anything else counts as
    // loading in useFeature, so a locked state never flashes.
    resolved: !!data,
    isLoading,
    isError,
  };
}

/**
 * Tri-state entitlement: granted, denied or still loading. Collapsing loading
 * into either answer shows the wrong UI.
 */
export type FeatureAccess = "loading" | "granted" | "denied";

/**
 * Resolves `feature` to granted, denied or loading.
 *
 * A caller that both renders a gate and fires a request must derive both from
 * this one value, or a gated card can render unlocked but empty.
 *
 * A failed billing lookup resolves to granted on purpose, so a /api/billing error
 * never locks a paying customer out. The backend gate still applies: a free user
 * gets a 403 with code "upgrade_required", which opens the upgrade modal.
 */
export function useFeatureAccess(feature: string): FeatureAccess {
  const { features, resolved, isError } = usePlanFeatures();
  if (resolved) return features[feature] ? "granted" : "denied";
  if (isError) return "granted";
  return "loading";
}

// Returns true when the current plan includes `feature`. It is optimistic: while
// the answer is unknown it returns true, so a Pro badge never flickers on a paid
// plan, and the backend gate still applies. Use it for badges and styling; for
// anything that also controls a fetch, use useFeatureAccess.
export function useFeature(feature: string): boolean {
  return useFeatureAccess(feature) !== "denied";
}
