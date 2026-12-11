/**
 * Lowest plan that includes each feature.
 *
 * Mirrors `FeatureMinPlan` in server/internal/saas/service.go, the map the server
 * puts in the `requiredPlan` field of its `upgrade_required` 403s, so a lock shown
 * before a click names the same plan as the error after it. Read required plans
 * from here, never from a call site. Pro unlocks every feature for now, so every
 * entry is "pro".
 */

export type RequiredPlan = "pro" | "business" | "intermediate" | "advanced" | "enterprise";

const FEATURE_MIN_PLAN: Record<string, RequiredPlan> = {
  custom_alias: "pro",
  qr_code: "pro",
  api_access: "pro",
  advanced_analytics: "pro",
  custom_domain: "pro",
  bulk_shortening: "pro",
  ab_testing: "pro",
  geo_routing: "pro",
  csv_import: "pro",
  team_members: "pro",
  workflows: "pro",
  priority_support: "pro",
  white_label: "pro",
  password_protection: "pro",
  link_expiration: "pro",
  device_targeting: "pro",
  link_cloaking: "pro",
  link_preview: "pro",
};

/** Upsell plan for `feature`. Defaults to "pro", matching the backend's minPlanFor. */
export function minPlanFor(feature: string): RequiredPlan {
  return FEATURE_MIN_PLAN[feature] ?? "pro";
}

/** Display name for a plan id, as shown in lock copy and the upgrade modal. */
const PLAN_LABELS: Record<string, string> = {
  free: "Free",
  basic: "Free",
  pro: "Pro",
  business: "Business",
  intermediate: "Business",
  advanced: "Premium",
  enterprise: "Premium",
};

/**
 * Label for the plan a visitor should upgrade to. It defaults to "Pro", the
 * cheapest paid tier, for lock copy like "Upgrade to Pro". For the plan a
 * workspace is on, use currentPlanLabel.
 */
export function planLabelFor(plan: string): string {
  return PLAN_LABELS[plan] ?? "Pro";
}

/**
 * Label for the plan a workspace is on now. It falls back to "Free", since a
 * missing or unknown plan means no paid subscription.
 */
export function currentPlanLabel(plan: string | undefined | null): string {
  const key = (plan ?? "").trim().toLowerCase();
  if (!key) return "Free";
  return PLAN_LABELS[key] ?? "Free";
}
