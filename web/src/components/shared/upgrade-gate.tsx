"use client";

import { IconLock, IconSparkles } from "@tabler/icons-react";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";
import {
  useFeatureAccess,
  usePlanFeatures,
} from "@/lib/hooks/use-plan-features";
import { useInertSubtree } from "@/lib/hooks/use-inert-subtree";
import {
  currentPlanLabel,
  minPlanFor,
  planLabelFor,
  type RequiredPlan,
} from "@/lib/feature-min-plan";
import { useUpgrade } from "@/components/billing/premium-lock";

// The locked preview is capped so the lock + CTA stay centred in something the
// user can see. Without a cap, gating a full tab body (the Insights tab
// is several thousand pixels tall) parks the upgrade button somewhere far down
// the page, off screen.
const PREVIEW_MAX_HEIGHT = 340;
const PREVIEW_MIN_HEIGHT = 180;

interface UpgradeGateProps {
  // Backend feature flag key, e.g. "geo_routing", "ab_testing", "advanced_analytics".
  feature: string;
  // Which plan to upsell. Derived from `feature` by default, only pass this to
  // override, and expect it to drift from the backend if you do.
  requiredPlan?: RequiredPlan;
  // Human-readable label for the lock card (defaults to a prettified feature key).
  label?: string;
  // Replaces the default line under the title, for gates that need to say more
  // than "X is part of the Y plan" (settings forms).
  description?: React.ReactNode;
  children: React.ReactNode;
  className?: string;
}

export function UpgradeGate({
  feature,
  requiredPlan: requiredPlanOverride,
  label,
  description,
  children,
  className,
}: UpgradeGateProps) {
  const requiredPlan = requiredPlanOverride ?? minPlanFor(feature);
  const access = useFeatureAccess(feature);
  const { plan } = usePlanFeatures();
  const openUpgrade = useUpgrade();
  const previewRef = useInertSubtree<HTMLDivElement>();

  if (access === "granted") {
    return <>{children}</>;
  }

  // Entitlements haven't landed yet. Showing `children` here is what made gated
  // sections look broken: the page's own queries stay disabled until access is
  // confirmed, so the children would render as a wall of "no data yet" cards.
  // A placeholder is accurate, and it avoids flashing a lock at paying users.
  if (access === "loading") {
    return (
      <div className={cn("w-full", className)} aria-busy="true">
        <Skeleton className="h-[180px] w-full" />
        <span className="sr-only">Checking plan access…</span>
      </div>
    );
  }

  const planLabel = planLabelFor(requiredPlan);
  const title = label ?? feature.replace(/_/g, " ");

  return (
    <div
      className={cn("relative overflow-hidden rounded-lg", className)}
      style={{ minHeight: PREVIEW_MIN_HEIGHT }}
    >
      <div
        ref={previewRef}
        aria-hidden="true"
        className="pointer-events-none select-none overflow-hidden opacity-40 blur-[3px]"
        style={{ maxHeight: PREVIEW_MAX_HEIGHT }}
      >
        {children}
      </div>
      {/* An even veil, not a gradient. The gradient started at 70% at the top, so the
          heading of whatever was locked showed through right behind "Requires Pro
          plan" and read as overlapping, broken text. */}
      <div className="absolute inset-0 flex flex-col items-center justify-center gap-3 rounded-lg bg-[rgba(var(--bg-base-rgb),0.9)] px-5 text-center">
        <span className="flex h-10 w-10 items-center justify-center rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-elevated)] shadow-sm">
          <IconLock className="h-4 w-4 text-[var(--text-200)]" />
        </span>
        <div className="max-w-xs space-y-1">
          <p className="text-[15px] font-semibold text-[var(--text-100)]">
            Unlock {title}
          </p>
          {/* The plan's display name, not its id: this said "You're on the basic
              plan", a name the customer has never seen anywhere else. A gate that
              needs to say more passes `description`. */}
          <p className="text-[13px] leading-snug text-[var(--text-300)]">
            {description ?? (
              <>Included with {planLabel}. You&apos;re on {currentPlanLabel(plan)}.</>
            )}
          </p>
        </div>
        {/* Short label: "Upgrade to unlock <long feature name>" was wider than
            a 360px screen and got clipped. */}
        <Button
          size="sm"
          className="h-9 gap-1.5 bg-[var(--brand)] px-4 text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]"
          onClick={() => openUpgrade({ feature, requiredPlan })}
        >
          <IconSparkles className="h-4 w-4" />
          Upgrade to {planLabel}
        </Button>
      </div>
    </div>
  );
}
