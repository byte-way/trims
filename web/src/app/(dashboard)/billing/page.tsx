"use client";

import { useMutation, useQuery } from "@tanstack/react-query";
import { IconCheck, IconBolt, IconExternalLink, IconLoader2 } from "@tabler/icons-react";
import { toast } from "sonner";
import { useAppStore } from "@/lib/store";
import { apiFetch } from "@/lib/api";
import { UpgradeModal } from "@/components/billing/upgrade-modal";
import { RedeemPromo } from "@/components/billing/redeem-promo";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

interface BillingData {
  plan: string;
  status: string;
  renewal_date?: string;
  // A cancellation is scheduled: the plan stays until renewal_date, then ends.
  cancel_at_period_end?: boolean;
  // True when the workspace has a Paddle customer, so /api/billing/manage can
  // open the portal. Promo and granted plans have none (the endpoint 404s).
  stripe_portal_available?: boolean;
  limits: {
    domains: number; workspaces: number; members: number;
    retention_days: number; unlimited?: boolean;
  };
  usage: {
    links_used: number; domains_used: number; members_used: number; workspaces_used: number;
  };
}

const PLAN_LABELS: Record<string, string> = {
  basic: "Free", free: "Free", pro: "Pro", intermediate: "Business", advanced: "Premium",
};

// Subscription status as the customer should read it.
const STATUS_LABELS: Record<string, string> = {
  active: "Active", trialing: "Trial", past_due: "Payment failed", canceled: "Canceled", paused: "Paused",
};

// Same rule as team/page.tsx: owners and admins manage the workspace. The
// manage endpoint enforces it too (workspace admin).
const MANAGER_ROLES = new Set<string>(["owner", "admin"]);

function Metric({ label, used, limit }: { label: string; used: number; limit: number }) {
  const unlimited = limit === -1 || limit === 0;
  const pct = unlimited ? 0 : Math.min(100, Math.round((used / Math.max(1, limit)) * 100));
  return (
    <div className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4">
      <div className="text-[12px] font-medium uppercase tracking-wide text-[var(--text-300)]">{label}</div>
      <div className="mt-1 text-[19px] font-semibold text-[var(--text-100)]">
        {used}<span className="text-[13px] font-normal text-[var(--text-300)]"> / {unlimited ? "∞" : limit}</span>
      </div>
      {!unlimited && (
        <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-[var(--bg-overlay)]">
          <div className="h-full rounded-full bg-[var(--brand)]" style={{ width: `${pct}%` }} />
        </div>
      )}
    </div>
  );
}

export default function BillingSettingsPage() {
  const workspaceId = useAppStore((s) => s.activeWorkspace?.id) || "";
  // See the cast note in team/page.tsx: the runtime workspace carries `role`.
  const myRole = useAppStore((s) => (s.activeWorkspace as { role?: string } | null)?.role) || "";
  const canManage = MANAGER_ROLES.has(myRole);

  const { data, isPending, isError, error, refetch, isFetching } = useQuery<BillingData>({
    queryKey: ["billing", workspaceId],
    queryFn: () => apiFetch<BillingData>(`/api/billing?workspace=${encodeURIComponent(workspaceId)}`),
    enabled: !!workspaceId,
  });
  const canOpenPortal = canManage && !!data?.stripe_portal_available;

  // Paddle's customer portal handles the payment method, invoices and
  // cancellation, so the app only opens it.
  const manage = useMutation({
    mutationFn: () => apiFetch<{ url: string }>("/api/billing/manage", {
      method: "POST",
      body: JSON.stringify({ workspace_id: workspaceId }),
    }),
    onSuccess: (res) => {
      const url = typeof res?.url === "string" ? res.url : "";
      if (url.startsWith("https://")) {
        window.location.assign(url);
        return;
      }
      toast.error("Couldn't open the billing portal. Please try again.");
    },
    onError: (e: unknown) => {
      toast.error(e instanceof Error ? e.message : "Couldn't open the billing portal. Please try again.");
    },
  });

  // Derived only from loaded data. Before it arrives, or after an error, the page
  // shows a skeleton or an error: a fallback "Free" here showed paying customers
  // the free plan and a buyable Pro upgrade.
  const plan = data?.plan ?? "";
  const planLabel = PLAN_LABELS[plan] || plan;
  const isPaid = !!data && plan !== "basic" && plan !== "free";
  const status = data?.status || "active";
  const statusLabel = STATUS_LABELS[status] || (status.charAt(0).toUpperCase() + status.slice(1)).replace(/_/g, " ");
  const domainLimit = data?.limits.domains ?? 0;

  return (
    <div className="space-y-6">
      <div className="space-y-1">
        <h1 className="text-2xl font-bold tracking-tight">Billing</h1>
        <p className="text-sm text-[var(--text-300)]">Plan, usage and billing for this workspace.</p>
      </div>

      {!workspaceId || isPending ? (
        <div className="space-y-6" aria-busy="true">
          <div className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-5">
            <Skeleton className="h-3 w-24" />
            <Skeleton className="mt-2 h-6 w-32" />
            <Skeleton className="mt-2 h-3 w-56" />
          </div>
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            {Array.from({ length: 4 }).map((_, i) => (
              <Skeleton key={i} className="h-[84px] rounded-[var(--r-lg)]" />
            ))}
          </div>
        </div>
      ) : !data ? (
        <div role="alert" className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-destructive/40 p-4 text-sm">
          <p className="min-w-0">
            Couldn&apos;t load billing.
            {error instanceof Error && error.message && <span className="text-muted-foreground"> {error.message}</span>}
          </p>
          <Button size="sm" variant="outline" onClick={() => refetch()} disabled={isFetching}>
            {isFetching && <IconLoader2 className="mr-2 h-3 w-3 animate-spin" />}
            Retry
          </Button>
        </div>
      ) : (
      <>
      {/* A failed background refresh keeps the details that already loaded. */}
      {isError && (
        <div role="alert" className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-destructive/40 px-4 py-2.5 text-[13px]">
          <p className="min-w-0">Couldn&apos;t refresh billing. Showing the last loaded details.</p>
          <Button size="sm" variant="outline" onClick={() => refetch()} disabled={isFetching}>
            {isFetching && <IconLoader2 className="mr-2 h-3 w-3 animate-spin" />}
            Retry
          </Button>
        </div>
      )}
      {/* Current plan */}
      <div className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-5">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div className="min-w-0">
            <div className="text-[12px] font-medium uppercase tracking-wide text-[var(--text-300)]">Current plan</div>
            <div className="mt-1 flex items-center gap-2">
              <span className="text-xl font-bold text-[var(--text-100)]">{planLabel}</span>
              {isPaid && (
                <span className={cn("rounded-full px-2 py-0.5 text-[11px] font-semibold",
                  status === "active" || status === "trialing" ? "bg-[rgba(var(--success-rgb),0.15)] text-[var(--success)]"
                    : status === "past_due" ? "bg-[rgba(var(--danger-rgb),0.15)] text-[var(--danger)]"
                    : "bg-[var(--bg-overlay)] text-[var(--text-300)]")}>
                  {statusLabel}
                </span>
              )}
            </div>
            {data.renewal_date && (
              <p className="mt-1 text-[12px] text-[var(--text-300)]">
                {data.cancel_at_period_end
                  ? `Ends ${data.renewal_date}. You keep ${planLabel} until then.`
                  : `Renews ${data.renewal_date}`}
              </p>
            )}
            {isPaid && status === "past_due" && (
              <p className="mt-1 text-[12px] text-[var(--danger)]">
                {canOpenPortal
                  ? "The last payment didn't go through. Use Manage subscription to update the payment method."
                  : canManage
                    ? "The last payment didn't go through. Contact support to update the payment method."
                    : "The last payment didn't go through. A workspace owner or admin can update the payment method."}
              </p>
            )}
            {!isPaid && (
              <p className="mt-1 text-[13px] text-[var(--text-300)]">
                You&apos;re on the free plan. Upgrade to unlock advanced analytics, the API, and more.
              </p>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {/* Shown whenever a Paddle customer exists, including a canceled one
                (invoices, resubscribe). Promo and granted plans have no customer. */}
            {canOpenPortal && (
              <Button variant="outline" className="gap-1.5" onClick={() => manage.mutate()} disabled={manage.isPending}>
                {manage.isPending
                  ? <IconLoader2 size={16} className="animate-spin" />
                  : <IconExternalLink size={16} stroke={1.5} />}
                Manage subscription
              </Button>
            )}
            <UpgradeModal currentPlan={plan}>
              <Button className="gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]">
                <IconBolt size={16} stroke={1.5} /> {isPaid ? "Change plan" : "Upgrade"}
              </Button>
            </UpgradeModal>
          </div>
        </div>

        {/* Redemption lives on the billing page too: someone arriving from a
            Reddit or X post with a code in the clipboard comes here to use it,
            not to a feature gate. Hidden for accounts already on a paid plan:
            the endpoint refuses those anyway, and offering it would only invite
            a support ticket. */}
        {!isPaid && (
          <div className="mt-4 border-t border-[var(--border-subtle)] pt-4">
            <RedeemPromo />
          </div>
        )}
      </div>

      {/* Usage. Only links are counted per month; the rest are current totals. */}
      {data && (
        <div>
          <h2 className="mb-3 text-sm font-semibold text-[var(--text-200)]">Usage</h2>
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <Metric label="Links created this month" used={data.usage.links_used} limit={-1} />
            <Metric label="Domains" used={data.usage.domains_used} limit={data.limits.domains} />
            <Metric label="Members" used={data.usage.members_used} limit={data.limits.members} />
            <Metric label="Workspaces" used={data.usage.workspaces_used} limit={data.limits.workspaces} />
          </div>
        </div>
      )}

      {/* What's included */}
      <div className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-5">
        <h2 className="mb-3 text-sm font-semibold text-[var(--text-200)]">What&apos;s included in {planLabel}</h2>
        <div className="grid gap-2 sm:grid-cols-2">
          {(plan === "basic" || plan === "free"
            ? ["Unlimited links & clicks", "1 custom domain", "Custom aliases & QR codes", "Realtime analytics · 30-day history"]
            : ["Everything in Free", "Advanced analytics: funnels, cohorts & ML", "REST API, webhooks & bulk import",
                // -1 means unlimited (Premium).
                domainLimit < 0 ? "Unlimited custom domains" : `${domainLimit} custom domain${domainLimit === 1 ? "" : "s"}`,
                "Priority email support"]
          ).map((f) => (
            <div key={f} className="flex items-start gap-2 text-[13px] text-[var(--text-200)]">
              <IconCheck size={15} className="mt-0.5 shrink-0 text-[var(--brand)]" /> {f}
            </div>
          ))}
        </div>
      </div>
      </>
      )}
    </div>
  );
}
