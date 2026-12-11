"use client";

import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { IconBolt, IconLock, IconCheck, IconLoader2 } from "@tabler/icons-react";
import { api, apiFetch, ApiError, queryKeys } from "@/lib/api";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import {
  Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger,
} from "@/components/ui/dialog";
import { cn } from "@/lib/utils";
import { useAppStore } from "@/lib/store";
import { useAuth } from "@/lib/auth-context";
import { useUpgradeStore } from "@/lib/store/upgrade-store";
import { usePlanFeatures } from "@/lib/hooks/use-plan-features";
import { RedeemPromo } from "@/components/billing/redeem-promo";
import { openPaddleCheckout, isPaddleConfigured, PADDLE_PRICES } from "@/lib/paddle";
import {
  FOUNDING_MONTHLY_PRICE, FOUNDING_MONTHS,
  foundingDiscountId, isFoundingOfferActive,
} from "@/lib/founding-offer";
import { PRICING_TIERS, type PlanId } from "@/lib/pricing-data";

/**
 * Prices come from the published pricing (web/src/lib/pricing-data.ts), the same
 * table the home page and /pricing render, so the plan picker cannot quote
 * different numbers from the website.
 */
function priceOf(tier: PlanId): { monthly: number; annual: number } {
  return PRICING_TIERS.find((t) => t.id === tier)?.price ?? { monthly: 0, annual: 0 };
}

// Plan ids must match the backend checkout mapping (pro / intermediate / advanced).
// Feature copy is kept in sync with src/lib/pricing-data.ts.
const PLANS = [
  {
    id: "free",
    name: "Free",
    tagline: "For creators & side projects",
    price: priceOf("free"),
    inherits: "",
    features: [
      "Unlimited short links & tracked clicks",
      "1 custom domain with free SSL",
      "Custom aliases & branded QR codes",
      "UTM builder, tags & folders",
      "Realtime analytics · 30-day history",
      "Community support",
    ],
  },
  {
    id: "pro",
    name: "Pro",
    tagline: "Everything, at fair limits",
    price: priceOf("pro"),
    inherits: "Free",
    features: [
      "Every feature unlocked during early access",
      "Advanced analytics, ML insights & forecasts",
      // See pricing-data.ts: "pixels" implied ad-platform forwarding that does not
      // exist, and revenue reporting is not live yet either. This modal is shown at
      // the moment of payment, so it is the last place an unbacked claim should survive.
      "Advanced funnels & cohort analytics",
      "Ad platform connections: Upcoming",
      "A/B testing, geo & device targeting",
      "Team roles (RBAC), workflows & white-label",
      "REST API, webhooks & bulk creation",
      "Agency-scale integrations: Upcoming",
      "5 domains · 3 workspaces · 5 members",
      "2-year history · priority support",
    ],
    popular: true,
  },
  {
    id: "intermediate",
    name: "Business",
    tagline: "For teams & agencies",
    price: priceOf("business"),
    inherits: "",
    features: [
      "Everything in Pro, at greater scale",
      "25 domains · 10 workspaces · 20 members",
      "3-year analytics history",
      "Client management for agencies",
      "Priority support",
    ],
  },
  {
    id: "advanced",
    name: "Premium",
    tagline: "For scale & white-label",
    price: priceOf("premium"),
    inherits: "",
    features: [
      "Everything in Business, unlimited",
      "Unlimited domains, workspaces & members",
      "Unlimited analytics history",
      // Not "SSO / SAML & audit logs": no SAML exists in the product.
      "Audit logs & retention controls",
      "Dedicated success manager",
    ],
  },
];

type Plan = (typeof PLANS)[number];

// Tier order of the backend plan ids ("basic" is the legacy id for Free).
const PLAN_RANK: Record<string, number> = { free: 0, basic: 0, pro: 1, intermediate: 2, advanced: 3 };

// Backend requiredPlan values -> the card id to highlight.
const REQUIRED_PLAN_TO_CARD: Record<string, string> = {
  pro: "pro",
  business: "intermediate",
  intermediate: "intermediate",
  premium: "advanced",
  advanced: "advanced",
};

// Friendly labels for the contextual headline.
const FEATURE_LABELS: Record<string, string> = {
  custom_alias: "Custom aliases",
  qr_code: "QR codes",
  api_access: "API access",
  advanced_analytics: "Advanced analytics",
  custom_domain: "Custom domains",
  bulk_shortening: "Bulk creation",
  ab_testing: "A/B testing",
  geo_routing: "Geo targeting",
  csv_import: "CSV import",
  team_members: "Team members",
  workflows: "Workflows",
  white_label: "White-label branding",
  priority_support: "Priority support",
  unlimited_links: "Unlimited links",
};

// All four plan cards use the live Paddle price IDs mirrored from the backend.
const PADDLE_PRICE_BY_PLAN: Record<string, { monthly: string; annual: string }> = {
  pro: { monthly: PADDLE_PRICES.proMonthly, annual: PADDLE_PRICES.proAnnual },
  intermediate: { monthly: PADDLE_PRICES.businessMonthly, annual: PADDLE_PRICES.businessAnnual },
  advanced: { monthly: PADDLE_PRICES.premiumMonthly, annual: PADDLE_PRICES.premiumAnnual },
};

const PRO = PLANS.find((p) => p.id === "pro")!;

/**
 * The yearly saving on Pro, as the customer would see it, in whole percent.
 *
 * Computed from the per-month figures the cards display, not asserted.
 * While the founding offer runs on both periods both cards say $9/mo, and a
 * "save 20%" badge beside two identical prices reads as an error, so the badge
 * only appears when the numbers on screen back it up.
 */
function yearlySavingPct(): number {
  const monthly = isFoundingOfferActive(false) ? FOUNDING_MONTHLY_PRICE : PRO.price.monthly;
  const yearly = isFoundingOfferActive(true) ? FOUNDING_MONTHLY_PRICE : PRO.price.annual;
  if (!monthly || yearly >= monthly) return 0;
  return Math.round((1 - yearly / monthly) * 100);
}

/**
 * What the customer is charged, in words, under the price: the same
 * wording the home page pricing uses, so the two read as one price list.
 *
 * The big number is always a per-month figure, so on the yearly toggle a "$15" card
 * opens a checkout for $180. This line states the amount and how often it is taken
 * before the button, not after.
 */
function billedLine(plan: Plan, annual: boolean, founding: boolean): string {
  if (plan.price.monthly === 0) return "No payment required.";
  const price = annual ? plan.price.annual : plan.price.monthly;
  if ("upcoming" in plan && plan.upcoming) {
    return annual ? `$${price * 12}/year total, proposed` : `$${price}/month total, proposed`;
  }
  if (!annual) return `$${price} billed monthly`;
  return founding
    ? `$${FOUNDING_MONTHLY_PRICE * FOUNDING_MONTHS} billed for the first year, then $${price * 12}/yr`
    : `$${price * 12} billed annually`;
}

/** What POST /api/billing/change-plan previews: Paddle's own numbers, in cents. */
interface PlanChangePreview {
  plan: string;
  plan_name: string;
  interval?: string;
  /** "charge": amount_minor is taken now. "credit": it goes to the account balance. */
  action: string;
  amount_minor: number;
  currency: string;
  recurring_minor: number;
  next_billed_at?: string;
}

interface PlanChange {
  planId: string;
  priceId: string;
  annual: boolean;
  preview: PlanChangePreview;
}

/** Paddle amounts are in the currency's smallest unit (cents, or whole yen). */
function money(minor: number, currency: string): string {
  const code = (currency || "USD").toUpperCase();
  try {
    const fmt = new Intl.NumberFormat(undefined, { style: "currency", currency: code });
    const digits = fmt.resolvedOptions().maximumFractionDigits ?? 2;
    return fmt.format(minor / 10 ** digits);
  } catch {
    return `${(minor / 100).toFixed(2)} ${code}`;
  }
}

/**
 * The confirm step for a workspace that already pays. The plan changes on the
 * same subscription, so nothing is billed twice; Paddle's preview gives the
 * amount, after credit for the unused part of the current plan.
 */
function PlanChangeConfirm({ change, applying, onCancel, onConfirm }: {
  change: PlanChange; applying: boolean; onCancel: () => void; onConfirm: () => void;
}) {
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => { ref.current?.scrollIntoView({ block: "nearest", behavior: "smooth" }); }, [change]);
  const p = change.preview;
  const period = (p.interval || (change.annual ? "year" : "month")) === "year" ? "year" : "month";
  const charge = p.action !== "credit" && p.amount_minor > 0;
  const next = p.next_billed_at ? new Date(p.next_billed_at) : null;
  const nextLabel = next && !isNaN(next.getTime())
    ? next.toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" })
    : "";
  return (
    <div ref={ref} role="alertdialog" aria-labelledby="plan-change-title" aria-describedby="plan-change-text"
      className="rounded-xl border border-[var(--brand)] bg-[rgba(var(--brand-rgb),0.04)] p-4">
      <p id="plan-change-title" className="text-[14px] font-semibold text-[var(--text-100)]">
        Switch to {p.plan_name} · {period === "year" ? "yearly" : "monthly"}
      </p>
      <div id="plan-change-text" className="mt-1.5 space-y-1 text-[13px] leading-snug text-[var(--text-200)]">
        <p>
          {charge
            ? <>You pay <strong className="text-[var(--text-100)]">{money(p.amount_minor, p.currency)}</strong> now: the new plan for the rest of this period, minus what is left of your current one.</>
            : p.action === "credit" && p.amount_minor > 0
              ? <>Nothing to pay now. {money(p.amount_minor, p.currency)} is credited to your account.</>
              : <>Nothing to pay now.</>}
        </p>
        {p.recurring_minor > 0 && (
          <p>Then {money(p.recurring_minor, p.currency)} every {period}{nextLabel ? `, from ${nextLabel}` : ""}.</p>
        )}
        <p className="text-[12px] text-[var(--text-300)]">
          Your current subscription changes, using the card on file. You are not billed twice.
        </p>
      </div>
      <div className="mt-3 flex flex-wrap gap-2">
        <Button variant="outline" className="h-9 text-[13px]" onClick={onCancel} disabled={applying}>Cancel</Button>
        <Button className="h-9 text-[13px] font-semibold bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]"
          onClick={onConfirm} disabled={applying}>
          {applying ? <IconLoader2 className="h-4 w-4 animate-spin" /> : charge ? `Confirm and pay ${money(p.amount_minor, p.currency)}` : "Confirm"}
        </Button>
      </div>
    </div>
  );
}

/**
 * Monthly | Yearly.
 *
 * A segmented control rather than a switch: a switch says on/off, and neither
 * billing period is "off". Rendered outside the scrolling list, so it stays in
 * view while the customer scrolls to the plan they want: on a phone the plans
 * stack, and the old switch scrolled away above the first card, leaving no way
 * to change the period from the Pro card without scrolling back up.
 */
function BillingPeriodToggle({ annual, onChange }: { annual: boolean; onChange: (annual: boolean) => void }) {
  const saving = yearlySavingPct();
  const option = (value: boolean, label: React.ReactNode) => (
    <button
      type="button"
      role="radio"
      aria-checked={annual === value}
      onClick={() => onChange(value)}
      className={cn(
        "flex h-9 items-center justify-center gap-1.5 rounded-md text-[13px] font-medium transition-colors",
        "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand)]",
        annual === value
          ? "bg-[var(--bg-elevated)] text-[var(--text-100)] shadow-sm"
          : "text-[var(--text-300)] hover:text-[var(--text-100)]",
      )}
    >
      {label}
    </button>
  );
  return (
    <div
      role="radiogroup"
      aria-label="Billing period"
      className="mx-auto grid w-full max-w-xs grid-cols-2 gap-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-overlay)] p-1"
    >
      {option(false, "Monthly")}
      {option(true, (
        <>
          Yearly
          {saving > 0 && (
            <span className="rounded-full bg-[var(--success-subtle)] px-1.5 py-px text-[11px] font-semibold text-[var(--success)]">
              -{saving}%
            </span>
          )}
        </>
      ))}
    </div>
  );
}

function PlanGrid({ currentPlan, highlightCardId, onClose }: { currentPlan: string; highlightCardId?: string; onClose: () => void }) {
  // Monthly first. Opening on yearly meant the Pro button started a checkout for a
  // full year up front, which is not what someone who wanted one month expected.
  // Yearly is one tap away, with its saving on the toggle.
  const [annual, setAnnual] = useState(false);
  const [loadingPlan, setLoadingPlan] = useState<string | null>(null);
  const { activeWorkspace } = useAppStore();
  const { user } = useAuth();
  const billingEnabled = isPaddleConfigured();
  // POST /api/billing/checkout requires admin on the workspace, so editors and
  // viewers are told who can upgrade instead of being offered a checkout that
  // the server will refuse after payment details are entered.
  // A workspace set straight from a create response may lack the role; the
  // cached workspace list carries it.
  const { data: workspaceList } = useQuery({
    queryKey: queryKeys.workspaces.list(),
    queryFn: () => api.workspaces.list(),
    staleTime: 300_000,
  });
  const myRole =
    (activeWorkspace as { role?: string } | null)?.role ||
    workspaceList?.find((w) => w.id === activeWorkspace?.id)?.role ||
    "";
  const canCheckout = myRole === "owner" || myRole === "admin";
  // Recomputed per billing period: the monthly and annual prices have separate
  // Paddle discounts, and either can be retired independently. Deriving this from
  // the same `annual` toggle that picks the price is what stops the modal showing
  // $9 while checkout charges list price.
  const founding = isFoundingOfferActive(annual);
  const queryClient = useQueryClient();
  // Set when the workspace already pays: its subscription is changed in place.
  const [change, setChange] = useState<PlanChange | null>(null);
  const [applying, setApplying] = useState(false);

  const applyChange = async () => {
    if (!change || !activeWorkspace?.id) return;
    setApplying(true);
    try {
      await apiFetch("/api/billing/change-plan", {
        method: "POST",
        body: JSON.stringify({ workspace_id: activeWorkspace.id, price_id: change.priceId, confirm: true }),
      });
      toast.success(`You're on ${change.preview.plan_name || "the new plan"} now.`);
      queryClient.invalidateQueries({ queryKey: ["billing"] });
      queryClient.invalidateQueries({ queryKey: ["plan-features"] });
      queryClient.invalidateQueries({ queryKey: queryKeys.workspaces.list() });
      setChange(null);
      onClose();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Couldn't change the plan.");
    } finally {
      setApplying(false);
    }
  };

  const startCheckout = async (planId: string) => {
    const prices = PADDLE_PRICE_BY_PLAN[planId];
    if (!prices) return;
    if (!activeWorkspace?.id) {
      toast.error("Select a workspace first.");
      return;
    }
    const priceId = annual ? prices.annual : prices.monthly;
    setLoadingPlan(planId);
    setChange(null);

    // A workspace that already pays must change its subscription, not buy a
    // second one: a second checkout started another subscription, and the old
    // one kept billing next to it. Only "no_subscription" opens a checkout; any
    // other answer stops here, so a server problem can't lead to a double charge.
    try {
      const res = await apiFetch<{ preview: PlanChangePreview }>("/api/billing/change-plan", {
        method: "POST",
        body: JSON.stringify({ workspace_id: activeWorkspace.id, price_id: priceId, confirm: false }),
      });
      setChange({ planId, priceId, annual, preview: res.preview });
      setLoadingPlan(null);
      return;
    } catch (e) {
      const code = e instanceof ApiError ? (e.body as { code?: unknown } | undefined)?.code : undefined;
      if (code !== "no_subscription") {
        toast.error(e instanceof Error ? e.message : "Couldn't check your current plan.");
        setLoadingPlan(null);
        return;
      }
    }

    // Close this dialog before handing over to Paddle.
    //
    // Paddle's overlay is appended to document.body, which puts it outside this
    // Radix Dialog. A Radix modal dialog traps focus and applies
    // `pointer-events: none` to everything outside itself, so the Paddle iframe
    // rendered on top of us was completely dead - visible, but you could not type
    // in it or click anything. It looked like the whole page had frozen.
    //
    // `onClose` was already being passed by both call sites; it just was not
    // destructured, so it did nothing.
    //
    // Closing first is also the right UX: the overlay is a full-screen takeover,
    // so there is nothing useful behind it, and dismissing the checkout returns
    // the customer to the page rather than to a stale plan picker.
    onClose();

    try {
      await openPaddleCheckout({
        priceId,
        workspaceId: activeWorkspace.id,
        plan: planId,
        email: user?.email,
        // Paddle enforces the redemption cap; if the cohort is full it declines
        // the discount and the customer pays list price rather than failing.
        // The id must match the billing period - each discount is scoped to one
        // price in Paddle.
        ...(founding && planId === "pro"
          ? { discountId: foundingDiscountId(annual) }
          : {}),
      });
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Couldn't open checkout.");
    } finally {
      setLoadingPlan(null);
    }
  };

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {/* Pinned: outside the scroller, so it never scrolls out of reach. */}
      <div className="shrink-0 border-b border-[var(--border-subtle)] px-4 pb-3 sm:px-6">
        <BillingPeriodToggle annual={annual} onChange={setAnnual} />
      </div>

      <div className="min-h-0 flex-1 space-y-4 overflow-y-auto overscroll-contain px-4 py-4 sm:px-6">
        {change && (
          <PlanChangeConfirm change={change} applying={applying}
            onCancel={() => setChange(null)} onConfirm={applyChange} />
        )}
        {/* Four columns on wide screens. On a phone they stack, and the plan you can buy comes
            first while Free, the plan this customer is already on, goes last. */}
        <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-4">
          {PLANS.map((plan) => {
            const isCurrent = currentPlan === plan.id || (currentPlan === "free" && plan.id === "free") || (currentPlan === "basic" && plan.id === "free");
            // A paid tier below the current one is not an upgrade. Business and
            // Premium workspaces were offered "Upgrade to Pro", which opened a
            // second, cheaper subscription that replaced their plan.
            const isIncluded = !isCurrent && plan.id !== "free" && (PLAN_RANK[plan.id] ?? 0) < (PLAN_RANK[currentPlan] ?? 0);
            const price = annual ? plan.price.annual : plan.price.monthly;
            const purchasable = Boolean(PADDLE_PRICE_BY_PLAN[plan.id]) && billingEnabled;
            const highlighted = highlightCardId === plan.id || plan.popular;
            const showFounding = founding && plan.id === "pro";

            return (
              <div key={plan.id}
                className={cn(
                  "flex flex-col rounded-xl border p-4",
                  plan.id === "free" && "order-last md:order-none",
                  highlighted ? "border-[var(--brand)] bg-[rgba(var(--brand-rgb),0.04)]" : "border-[var(--border-subtle)] bg-[var(--bg-elevated)]",
                )}>
                <div className="flex items-center justify-between gap-1">
                  <h3 className="text-[14px] font-semibold text-[var(--text-100)]">{plan.name}</h3>
                  {plan.popular && <span className="rounded-full bg-[var(--brand)] px-2 py-px text-[11px] font-semibold text-[var(--brand-ink)]">Popular</span>}
                </div>
                <p className="mt-0.5 text-[12px] leading-tight text-muted-foreground">{plan.tagline}</p>

                {/* Price, then exactly what is billed, then the button. */}
                <div className="mt-3 flex items-baseline gap-1">
                  <span className="text-[26px] font-bold leading-none tracking-[-0.02em] tabular-nums text-[var(--text-100)]">
                    ${showFounding ? FOUNDING_MONTHLY_PRICE : price}
                  </span>
                  <span className="text-[13px] text-muted-foreground">
                    {plan.price.monthly === 0 ? "forever" : "/month"}
                  </span>
                  {showFounding && (
                    <span className="ml-1 text-[13px] text-muted-foreground line-through">${price}</span>
                  )}
                </div>
                {showFounding && (
                  <p className="mt-1.5 text-[12px] font-medium text-[var(--brand)]">
                    Founding rate · first {FOUNDING_MONTHS} months{annual ? "" : `, then $${price}/mo`}
                  </p>
                )}
                <p className="mt-1 text-[12px] text-[var(--text-300)]">{billedLine(plan, annual, founding)}</p>

                <div className="mt-3">
                  {plan.id === "free" ? (
                    <Button disabled variant="outline" className="h-9 w-full text-[13px]">{isCurrent ? "Current plan" : "Free"}</Button>
                  ) : isCurrent ? (
                    <Button disabled variant="outline" className="h-9 w-full text-[13px]">Current plan</Button>
                  ) : isIncluded ? (
                    <Button disabled variant="outline" className="h-9 w-full text-[13px]">Included in your plan</Button>
                  ) : purchasable && !canCheckout ? (
                    <p className="flex min-h-9 items-center justify-center rounded-md border border-[var(--border-subtle)] px-2 py-1.5 text-center text-[12px] leading-tight text-[var(--text-300)]">
                      Ask a workspace admin to upgrade
                    </p>
                  ) : purchasable ? (
                    <Button
                      className="h-10 w-full text-[13px] font-semibold bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]"
                      disabled={loadingPlan !== null || applying}
                      onClick={() => startCheckout(plan.id)}>
                      {loadingPlan === plan.id
                        ? <IconLoader2 className="h-4 w-4 animate-spin" />
                        : `Upgrade to ${plan.name} · ${annual ? "yearly" : "monthly"}`}
                    </Button>
                  ) : (
                    <Button disabled variant="outline" className="h-9 w-full text-[13px]">Upcoming</Button>
                  )}
                </div>

                {/* Single column: in a 4-up grid each card is narrow, and a nested
                    2-column list wrapped every line and read as noise. */}
                <div className="mt-4 flex-1 space-y-1.5 border-t border-[var(--border-subtle)] pt-3">
                  {plan.inherits && (
                    <div className="text-[12px] font-semibold text-[var(--text-100)]">Everything in {plan.inherits}, plus:</div>
                  )}
                  {plan.features.map((f) => (
                    <div key={f} className="flex items-start gap-1.5 text-[12px] leading-[1.4] text-[var(--text-200)]">
                      <IconCheck size={12} className="mt-[2px] shrink-0 text-[var(--brand)]" />
                      <span>{f}</span>
                    </div>
                  ))}
                </div>
              </div>
            );
          })}
        </div>

        {/* Redemption sits directly under the cards: launch traffic arrives with a
            code in the clipboard, and the plan picker is where they look. */}
        <RedeemPromo onRedeemed={onClose} />

        {billingEnabled ? (
          <p className="text-center text-[12px] text-muted-foreground">
            {/* No seat count: nothing here can read Paddle's redemption counter, so a
                number would eventually be wrong while still on screen. */}
            {founding && `Founding rate · limited time · `}
            30-day money-back guarantee · cancel anytime
          </p>
        ) : (
          <p className="text-center text-[12px] text-muted-foreground">
            Billing isn&apos;t enabled in this environment yet.
          </p>
        )}
      </div>
    </div>
  );
}

/**
 * The picker's frame. One screen tall at most, with the list scrolling inside it
 * so the header and the billing toggle stay put. On a phone it is inset from the
 * edges with rounded corners instead of a full-bleed sheet with square ones.
 */
const PLAN_DIALOG_CLASS =
  "flex w-[calc(100%-1.5rem)] flex-col gap-0 overflow-hidden rounded-2xl p-0 sm:max-w-5xl sm:rounded-2xl " +
  "max-h-[92vh] supports-[height:100dvh]:max-h-[calc(100dvh-1.5rem)] sm:supports-[height:100dvh]:max-h-[92dvh]";

const PLAN_HEADER_CLASS = "shrink-0 space-y-1 px-4 pb-3 pr-12 pt-5 text-left sm:px-6 sm:pt-6";

// Trigger-based modal (used on the billing page). Wraps a clickable child.
export function UpgradeModal({ children, currentPlan = "free" }: { children: React.ReactNode; currentPlan?: string }) {
  const [open, setOpen] = useState(false);
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>{children}</DialogTrigger>
      <DialogContent className={PLAN_DIALOG_CLASS}>
        <DialogHeader className={PLAN_HEADER_CLASS}>
          <DialogTitle className="flex items-center gap-2">
            <IconBolt size={20} stroke={1.5} className="text-[var(--brand)]" />
            Upgrade your plan
          </DialogTitle>
          <DialogDescription>Choose the plan that fits how you grow.</DialogDescription>
        </DialogHeader>
        <PlanGrid currentPlan={currentPlan} onClose={() => setOpen(false)} />
      </DialogContent>
    </Dialog>
  );
}

// Global, store-controlled modal. Mounted once in the dashboard layout; opens
// automatically whenever a premium feature is blocked (or via openUpgrade()).
export function GlobalUpgradeModal() {
  const { open, setOpen, feature, requiredPlan, message } = useUpgradeStore();
  const { activeWorkspace } = useAppStore();
  // The plan the workspace is entitled to (/api/billing, as the sidebar and the
  // feature gates read it). The workspace column is only the fallback while it loads.
  const { plan: entitledPlan, resolved: planResolved } = usePlanFeatures();
  const currentPlan = (planResolved ? entitledPlan : (activeWorkspace?.plan as string)) || "free";
  const highlightCardId = requiredPlan ? REQUIRED_PLAN_TO_CARD[requiredPlan] : undefined;
  const featureLabel = feature ? FEATURE_LABELS[feature] : undefined;

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogContent className={PLAN_DIALOG_CLASS}>
        <DialogHeader className={PLAN_HEADER_CLASS}>
          <DialogTitle className="flex items-center gap-2">
            <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-[rgba(var(--brand-rgb),0.1)]">
              <IconLock size={16} stroke={1.5} className="text-[var(--brand)]" />
            </span>
            {featureLabel ? `Unlock ${featureLabel}` : "Upgrade your plan"}
          </DialogTitle>
          <DialogDescription>
            {message ||
              (featureLabel
                ? `${featureLabel} is a premium feature. Upgrade to unlock it and more.`
                : "Choose the plan that fits how you grow.")}
          </DialogDescription>
        </DialogHeader>
        <PlanGrid currentPlan={currentPlan} highlightCardId={highlightCardId} onClose={() => setOpen(false)} />
      </DialogContent>
    </Dialog>
  );
}
