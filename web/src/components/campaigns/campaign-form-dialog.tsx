"use client";

// One form for creating and editing a campaign, so both validate the same way (an
// end date cannot come before the start) and both send every field the API stores.

import { useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { IconLoader2 } from "@tabler/icons-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { cn } from "@/lib/utils";
import { api, queryKeys } from "@/lib/api";
import type {
  Campaign, CampaignInput, CampaignInactiveBehavior, CampaignStatus, UTMField, UTMRule,
} from "@/lib/api";
import { CURRENCIES, RE2_ONLY_SYNTAX, StatusBadge, fromMinor, toMinor, todayUTC } from "./campaign-shared";

const NONE = "__none__";

const UTM_PRESETS = [
  { id: "email", label: "Email", source: "email", medium: "newsletter" },
  { id: "social", label: "Social", source: "social", medium: "organic" },
  { id: "paid", label: "Paid search", source: "google", medium: "cpc" },
  { id: "affiliate", label: "Affiliate", source: "affiliate", medium: "partner" },
];

export interface CampaignFormValues {
  name: string;
  description: string;
  status: CampaignStatus;
  startDate: string;
  endDate: string;
  utmSource: string;
  utmMedium: string;
  utmCampaign: string;
  ownerId: string;
  parentId: string;
  budget: string;
  budgetCurrency: string;
  inactiveBehavior: CampaignInactiveBehavior;
  fallbackUrl: string;
  defaultDomainId: string;
}

export const EMPTY_CAMPAIGN_FORM: CampaignFormValues = {
  name: "", description: "", status: "active", startDate: "", endDate: "",
  utmSource: "", utmMedium: "", utmCampaign: "", ownerId: "", parentId: "",
  budget: "", budgetCurrency: "usd", inactiveBehavior: "keep", fallbackUrl: "", defaultDomainId: "",
};

function slugifyUTM(v: string): string {
  return v.toLowerCase().replace(/[^a-z0-9]+/g, "_").replace(/^_|_$/g, "");
}

/** Client-side checks that mirror the API, so mistakes show before a round trip. */
function validateCampaignForm(v: CampaignFormValues): string | null {
  if (!v.name.trim()) return "Campaign name is required";
  if (v.name.trim().length > 200) return "Campaign name must be 200 characters or fewer";
  if (v.description.length > 2000) return "Description must be 2000 characters or fewer";
  if (v.startDate && v.endDate && v.endDate < v.startDate) return "The end date is before the start date";
  if (toMinor(v.budget, v.budgetCurrency) === null) return "Budget must be a positive number";
  if (v.inactiveBehavior === "fallback") {
    if (!v.fallbackUrl.trim()) return "Add a fallback URL, or keep links redirecting while the campaign is inactive";
    try {
      const u = new URL(v.fallbackUrl.trim());
      if (u.protocol !== "https:" && u.protocol !== "http:") return "Fallback URL must start with https://";
    } catch {
      return "Fallback URL must be a full URL, like https://example.com/offer-ended";
    }
  }
  return null;
}

/**
 * A new campaign's status, from its dates: Ended if the end date has passed,
 * Scheduled if it starts after today, otherwise Active. The server refuses a running
 * status past the end date, and the form has no status field when creating.
 */
export function createStatusFor(startDate: string, endDate: string, today = todayUTC()): CampaignStatus {
  if (endDate && endDate < today) return "ended";
  if (startDate && startDate > today) return "scheduled";
  return "active";
}

/**
 * validateCampaignSchedule in campaigns_core.go: a status the server's status worker
 * would undo at its next run. Dates are YYYY-MM-DD, so they compare as strings.
 */
function scheduleProblem(status: string, startDate: string, endDate: string, today = todayUTC()): string | null {
  if ((status === "active" || status === "scheduled") && endDate && endDate < today) {
    return `The end date (${endDate}) has passed. Pick a later date or clear it to run the campaign, or set the status to Ended.`;
  }
  if (status === "scheduled" && (!startDate || startDate <= today)) {
    return "A scheduled campaign needs a start date after today. Set one, or make the campaign Active.";
  }
  return null;
}

/** Form values -> API input. Empty strings are sent so an edit can clear a field. */
export function campaignFormToInput(v: CampaignFormValues): CampaignInput {
  return {
    name: v.name.trim(),
    description: v.description.trim(),
    status: v.status,
    startDate: v.startDate,
    endDate: v.endDate,
    utmSource: v.utmSource.trim(),
    utmMedium: v.utmMedium.trim(),
    utmCampaign: v.utmCampaign.trim(),
    ownerId: v.ownerId,
    parentId: v.parentId,
    budgetMinor: toMinor(v.budget, v.budgetCurrency) ?? 0,
    budgetCurrency: v.budget.trim() ? v.budgetCurrency : "",
    inactiveBehavior: v.inactiveBehavior,
    fallbackUrl: v.inactiveBehavior === "fallback" ? v.fallbackUrl.trim() : "",
    defaultDomainId: v.defaultDomainId,
  };
}

export function campaignFormFromDetail(d: {
  name: string; description?: string; status: string; startDate?: string; endDate?: string;
  utmSource: string; utmMedium: string; utmCampaign: string; owner?: { id: string }; parent?: { id: string };
  budget?: number; budgetCurrency?: string; inactiveBehavior: CampaignInactiveBehavior; fallbackUrl: string;
  defaultDomainId: string;
}): CampaignFormValues {
  const cur = (d.budgetCurrency || "usd").toLowerCase();
  return {
    name: d.name, description: d.description ?? "",
    status: (["active", "paused", "ended", "scheduled"].includes(d.status) ? d.status : "active") as CampaignStatus,
    startDate: d.startDate ?? "", endDate: d.endDate ?? "",
    utmSource: d.utmSource, utmMedium: d.utmMedium, utmCampaign: d.utmCampaign,
    ownerId: d.owner?.id ?? "", parentId: d.parent?.id ?? "",
    budget: fromMinor(d.budget, cur), budgetCurrency: cur,
    inactiveBehavior: d.inactiveBehavior, fallbackUrl: d.fallbackUrl ?? "",
    defaultDomainId: d.defaultDomainId ?? "",
  };
}

function Field({ label, htmlFor, hint, badge, children, className }: {
  label: string; htmlFor?: string; hint?: string; badge?: React.ReactNode; children: React.ReactNode; className?: string;
}) {
  return (
    <div className={cn("space-y-1.5 min-w-0", className)}>
      <div className="flex items-center gap-1.5">
        <Label htmlFor={htmlFor} className="text-xs font-medium text-[var(--text-200)]">{label}</Label>
        {badge}
      </div>
      {children}
      {hint && <p className="text-[12px] leading-snug text-[var(--text-300)]">{hint}</p>}
    </div>
  );
}

export function CampaignFormDialog({
  open, onOpenChange, mode, workspaceId, initial, presetStatus, campaignId, hasChildren, saving, onSubmit,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  mode: "create" | "edit";
  workspaceId: string;
  initial: CampaignFormValues;
  /**
   * Opens the form at this status instead of the saved one ("Change the end date to
   * resume" opens it at Active). `initial` stays the saved campaign, so the schedule
   * check still sees the status as changed.
   */
  presetStatus?: CampaignStatus;
  /** The campaign being edited, so it is not offered as its own parent. */
  campaignId?: string;
  /** A campaign with children can't itself be nested. */
  hasChildren?: boolean;
  saving: boolean;
  onSubmit: (values: CampaignFormValues) => void;
}) {
  const [v, setV] = useState<CampaignFormValues>(initial);
  const [error, setError] = useState<string | null>(null);
  const [slugTouched, setSlugTouched] = useState(false);

  // Reset to the latest initial values each time the dialog opens.
  useEffect(() => {
    if (open) {
      setV(presetStatus ? { ...initial, status: presetStatus } : initial);
      setError(null);
      setSlugTouched(mode === "edit");
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  const set = <K extends keyof CampaignFormValues>(k: K, val: CampaignFormValues[K]) =>
    setV((prev) => ({ ...prev, [k]: val }));

  const { data: members } = useQuery({
    queryKey: queryKeys.team.list(workspaceId),
    queryFn: () => api.team.members(workspaceId),
    enabled: open && !!workspaceId,
    staleTime: 300_000,
  });
  const { data: domains } = useQuery({
    queryKey: queryKeys.domains.list(workspaceId),
    queryFn: () => api.domains.list(workspaceId),
    enabled: open && !!workspaceId,
    staleTime: 300_000,
  });
  const { data: campaigns } = useQuery<Campaign[]>({
    queryKey: [...queryKeys.campaigns.list(workspaceId), "30"],
    queryFn: () => api.campaigns.list(workspaceId, "30"),
    enabled: open && !!workspaceId,
    staleTime: 60_000,
  });

  // One level of nesting: only top-level campaigns can be parents.
  const parentOptions = useMemo(
    () => (campaigns ?? []).filter((c) => !c.parentId && c.id !== campaignId),
    [campaigns, campaignId],
  );
  const ownerOptions = (members ?? []).filter((m) => m.userId);
  const domainOptions = (domains ?? []).filter((d) => d.verified && !d.archived);

  // The workspace's UTM rules (the UTM rules box on the Campaigns page), so the form
  // can offer the allowed values and say what is required before the server refuses
  // the save.
  const { data: utmRules } = useQuery({
    queryKey: ["utm-rules", workspaceId],
    queryFn: () => api.utmRules.get(workspaceId),
    enabled: open && !!workspaceId,
    staleTime: 300_000,
  });
  const ruleFor = (field: UTMField): UTMRule | undefined => utmRules?.rules.find((r) => r.field === field);

  // The same checks as checkUTMRule in campaigns_core.go: allowed values ignore case,
  // and a pattern must match the whole value.
  const utmRuleProblem = (field: UTMField, label: string, value: string): string | null => {
    const rule = ruleFor(field);
    if (!rule) return null;
    const val = value.trim();
    if (!val) return rule.required ? `UTM ${label} is required by this workspace's rules` : null;
    if (rule.allowedValues.length && !rule.allowedValues.some((a) => a.trim().toLowerCase() === val.toLowerCase())) {
      return `UTM ${label} "${val}" isn't allowed here. Allowed values: ${rule.allowedValues.join(", ")}`;
    }
    const p = rule.pattern.trim();
    if (p && !RE2_ONLY_SYNTAX.test(p)) {
      try {
        if (!new RegExp(`^(?:${p})$`).test(val)) return `UTM ${label} "${val}" doesn't match this workspace's naming rule (${p})`;
      } catch {
        /* a broken pattern is the server's to report */
      }
    }
    return null;
  };

  // Like the server, check the schedule only when an edit changes it, so renaming a
  // campaign the status worker hasn't ended yet still saves. A new campaign's status
  // comes from its dates (createStatusFor), which can't fail this check.
  const scheduleChanged = v.status !== initial.status || v.startDate !== initial.startDate || v.endDate !== initial.endDate;
  const scheduleMsg = mode === "edit" && scheduleChanged ? scheduleProblem(v.status, v.startDate, v.endDate) : null;
  const createStatus = createStatusFor(v.startDate, v.endDate);

  const submit = () => {
    const msg = validateCampaignForm(v)
      ?? scheduleMsg
      ?? utmRuleProblem("utm_source", "source", v.utmSource)
      ?? utmRuleProblem("utm_medium", "medium", v.utmMedium)
      ?? utmRuleProblem("utm_campaign", "campaign", v.utmCampaign);
    setError(msg);
    if (!msg) onSubmit(v);
  };

  // 16px on phones so iOS does not zoom into the field.
  const inputCls = "h-9 text-base sm:text-[13px]";

  const utmPreview = [
    ["utm_source", v.utmSource], ["utm_medium", v.utmMedium], ["utm_campaign", v.utmCampaign],
  ].filter(([, x]) => x.trim()).map(([k, x]) => `${k}=${encodeURIComponent(x.trim())}`).join("&");

  /** The workspace's allowed values for a field, as chips that fill it in. */
  const ruleChips = (field: UTMField, current: string, pick: (value: string) => void) => {
    const rule = ruleFor(field);
    if (!rule) return null;
    const values = rule.allowedValues.slice(0, 8);
    if (!values.length && !rule.pattern.trim()) return null;
    const cur = current.trim().toLowerCase();
    return (
      <div className="flex flex-wrap items-center gap-1">
        {values.map((a) => (
          <button key={a} type="button" onClick={() => pick(a)} aria-pressed={cur === a.toLowerCase()}
            className={cn(
              "rounded-full border px-2 py-px text-[11px] transition-colors",
              cur === a.toLowerCase()
                ? "border-[var(--text-200)] bg-[var(--bg-overlay)] text-[var(--text-100)]"
                : "border-[var(--border-subtle)] text-[var(--text-300)] hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)]",
            )}>
            {a}
          </button>
        ))}
        {rule.pattern.trim() && (
          <span className="font-mono text-[11px] text-[var(--text-300)]" title="This workspace's naming rule">
            shape: {rule.pattern.trim()}
          </span>
        )}
      </div>
    );
  };

  const sectionCls =
    "space-y-3 rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4 shadow-[0_1px_2px_rgba(0,0,0,0.04)]";

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      {/* Same footprint as the link-creation box: one wide rectangle, the campaign
          itself on the left and its settings in a panel on the right, so the whole
          form fits a laptop screen without scrolling. */}
      <DialogContent className="w-[calc(100%-2rem)] sm:max-w-[980px] max-h-[92vh] overflow-y-auto scrollbar-thin bg-[var(--bg-base)] border-[var(--border-subtle)]">
        <DialogHeader className="pb-0 pr-8">
          <DialogTitle className="text-[15px] font-semibold tracking-tight">
            {mode === "create" ? "New campaign" : "Edit campaign"}
          </DialogTitle>
          <DialogDescription className="text-[12.5px] text-[var(--text-300)]">
            A campaign groups links, adds the same UTMs to all of them, and adds up their clicks and sales.
          </DialogDescription>
        </DialogHeader>

        <form onSubmit={(e) => { e.preventDefault(); submit(); }} noValidate>
          <div className="mt-3 grid gap-4 md:grid-cols-[minmax(0,1fr)_330px]">
            <div className="min-w-0 space-y-4">
              {/* 1. Basics */}
              <section className={sectionCls}>
                <SectionTitle step={1} title="Basics" text="What the campaign is called and when it runs." />
                <Field label="Name" htmlFor="cf-name">
                  <Input id="cf-name" value={v.name} maxLength={200} autoFocus={mode === "create"}
                    placeholder="e.g. Spring sale 2026" className={inputCls}
                    onChange={(e) => {
                      const name = e.target.value;
                      setV((p) => ({ ...p, name, utmCampaign: slugTouched ? p.utmCampaign : slugifyUTM(name) }));
                    }} />
                </Field>
                <Field label="Description" htmlFor="cf-desc" hint="Optional. Only your team sees it.">
                  <Textarea id="cf-desc" rows={2} maxLength={2000} value={v.description}
                    placeholder="e.g. Goal, audience or brief" className="resize-none text-base sm:text-[13px]"
                    onChange={(e) => set("description", e.target.value)} />
                </Field>
                <div className={cn("grid grid-cols-2 gap-3", mode === "edit" && "sm:grid-cols-3")}>
                  {mode === "edit" && (
                    <Field label="Status" htmlFor="cf-status" className="col-span-2 sm:col-span-1">
                      <Select value={v.status} onValueChange={(s) => set("status", s as CampaignStatus)}>
                        <SelectTrigger id="cf-status" className="h-9 text-[13px]"><SelectValue /></SelectTrigger>
                        <SelectContent>
                          <SelectItem value="active">Active</SelectItem>
                          <SelectItem value="scheduled">Scheduled</SelectItem>
                          <SelectItem value="paused">Paused</SelectItem>
                          <SelectItem value="ended">Ended</SelectItem>
                        </SelectContent>
                      </Select>
                    </Field>
                  )}
                  <Field label="Start" htmlFor="cf-start">
                    <Input id="cf-start" type="date" value={v.startDate} className={inputCls}
                      onChange={(e) => set("startDate", e.target.value)} />
                  </Field>
                  <Field label="End" htmlFor="cf-end">
                    <Input id="cf-end" type="date" value={v.endDate} min={v.startDate || undefined} className={inputCls}
                      aria-invalid={!!(v.startDate && v.endDate && v.endDate < v.startDate)}
                      onChange={(e) => set("endDate", e.target.value)} />
                  </Field>
                </div>
                {scheduleMsg ? (
                  <p role="alert" className="text-[12px] leading-snug text-[var(--danger)]">{scheduleMsg}</p>
                ) : mode === "create" ? (
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[12px] leading-snug text-[var(--text-300)]">
                    <span className="inline-flex items-center gap-1.5">Starts as <StatusBadge status={createStatus} /></span>
                    <span>
                      {createStatus === "scheduled"
                        ? "It goes live on the start date."
                        : createStatus === "ended"
                          ? "The end date has passed, so it is saved as a finished campaign."
                          : "Both dates are optional. With no end date it runs until you pause or end it."}
                    </span>
                  </div>
                ) : (
                  <p className="text-[12px] leading-snug text-[var(--text-300)]">
                    A Scheduled campaign goes live on its start date. Active and Scheduled campaigns end on
                    their own the day after the end date.
                  </p>
                )}
              </section>

              {/* 2. Tracking */}
              <section className={sectionCls}>
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <SectionTitle step={2} title="Tracking (UTM)"
                    text="Added to every link in the campaign, so analytics tools know where each visit came from." />
                  <div className="flex flex-wrap items-center gap-1">
                    <span className="text-[11px] text-[var(--text-300)]">Quick fill:</span>
                    {UTM_PRESETS.map((p) => {
                      const on = v.utmSource === p.source && v.utmMedium === p.medium;
                      return (
                        <button key={p.id} type="button" aria-pressed={on}
                          onClick={() => setV((prev) => ({ ...prev, utmSource: p.source, utmMedium: p.medium }))}
                          className={cn("h-6 rounded-full border px-2.5 text-[12px] transition-colors",
                            on ? "border-[var(--text-200)] bg-[var(--bg-overlay)] text-[var(--text-100)]"
                               : "border-[var(--border-subtle)] text-[var(--text-200)] hover:bg-[var(--bg-overlay)]")}>
                          {p.label}
                        </button>
                      );
                    })}
                  </div>
                </div>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <Field label="Source" htmlFor="cf-src" hint="Where visitors come from"
                    badge={ruleFor("utm_source")?.required ? <RequiredPill /> : undefined}>
                    <Input id="cf-src" value={v.utmSource} placeholder="e.g. newsletter" className={inputCls}
                      onChange={(e) => set("utmSource", e.target.value)} />
                    {ruleChips("utm_source", v.utmSource, (x) => set("utmSource", x))}
                  </Field>
                  <Field label="Medium" htmlFor="cf-med" hint="How they reach you"
                    badge={ruleFor("utm_medium")?.required ? <RequiredPill /> : undefined}>
                    <Input id="cf-med" value={v.utmMedium} placeholder="e.g. email" className={inputCls}
                      onChange={(e) => set("utmMedium", e.target.value)} />
                    {ruleChips("utm_medium", v.utmMedium, (x) => set("utmMedium", x))}
                  </Field>
                  <Field label="Campaign" htmlFor="cf-camp" hint="Its name in reports. Filled in from the name."
                    badge={ruleFor("utm_campaign")?.required ? <RequiredPill /> : undefined}>
                    <Input id="cf-camp" value={v.utmCampaign} placeholder="e.g. spring_sale" className={inputCls}
                      onChange={(e) => { setSlugTouched(true); set("utmCampaign", e.target.value); }} />
                    {ruleChips("utm_campaign", v.utmCampaign, (x) => { setSlugTouched(true); set("utmCampaign", x); })}
                  </Field>
                </div>
                <div className="rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-base)] px-3 py-2">
                  <p className="text-[11px] font-medium uppercase tracking-[0.06em] text-[var(--text-300)]">What every link adds</p>
                  <p className={cn("mt-0.5 break-all text-[12px]", utmPreview ? "font-mono text-[var(--text-200)]" : "text-[var(--text-300)]")}>
                    {utmPreview
                      ? `your-page.com/…?${utmPreview}`
                      : "Nothing yet. Fill in a field above, or pick a quick fill."}
                  </p>
                </div>
                {mode === "edit" && (
                  <p className="text-[12px] text-[var(--text-300)]">
                    Changing a UTM updates links that still use the old value. Links with their own value keep it.
                  </p>
                )}
              </section>
            </div>

            {/* 3. Settings */}
            <aside className={cn(sectionCls, "min-w-0 space-y-4")}>
              <SectionTitle step={3} title="Settings" text="Optional. The defaults suit most campaigns." />

              <SubHead>Who and where</SubHead>
              <Field label="Owner" htmlFor="cf-owner" hint="Who answers for this campaign.">
                <Select value={v.ownerId || NONE} onValueChange={(s) => set("ownerId", s === NONE ? "" : s)}>
                  <SelectTrigger id="cf-owner" className="h-9 text-[13px]"><SelectValue placeholder="No owner" /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value={NONE}>{mode === "create" ? "Me" : "No owner"}</SelectItem>
                    {ownerOptions.map((m) => (
                      <SelectItem key={m.userId} value={m.userId!}>{m.name || m.email}</SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </Field>
              <Field label="Parent campaign" htmlFor="cf-parent"
                hint={hasChildren ? "This campaign contains others, so it can't be nested." : "Put it inside a bigger campaign to add up their numbers."}>
                <Select value={v.parentId || NONE} disabled={hasChildren}
                  onValueChange={(s) => set("parentId", s === NONE ? "" : s)}>
                  <SelectTrigger id="cf-parent" className="h-9 text-[13px]"><SelectValue placeholder="None" /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value={NONE}>None (top level)</SelectItem>
                    {parentOptions.map((c) => <SelectItem key={c.id} value={c.id}>{c.name}</SelectItem>)}
                  </SelectContent>
                </Select>
              </Field>

              <SubHead>Budget</SubHead>
              <div className="grid grid-cols-[minmax(0,1fr)_88px] gap-2">
                <Field label="Amount" htmlFor="cf-budget">
                  <Input id="cf-budget" type="number" inputMode="decimal" min={0} step="0.01" value={v.budget}
                    placeholder="e.g. 500" className={inputCls} onChange={(e) => set("budget", e.target.value)} />
                </Field>
                <Field label="Currency" htmlFor="cf-cur">
                  <Select value={v.budgetCurrency} onValueChange={(s) => set("budgetCurrency", s)}>
                    <SelectTrigger id="cf-cur" className="h-9 text-[13px] uppercase"><SelectValue /></SelectTrigger>
                    <SelectContent>
                      {CURRENCIES.map((c) => <SelectItem key={c} value={c} className="uppercase">{c}</SelectItem>)}
                    </SelectContent>
                  </Select>
                </Field>
              </div>
              <p className="-mt-2 text-[12px] leading-snug text-[var(--text-300)]">
                Optional. Used to work out return on spend when no ad account is connected.
              </p>

              <SubHead>When it isn&apos;t running</SubHead>
              <Field label="Paused, ended or not started yet" htmlFor="cf-behavior">
                <Select value={v.inactiveBehavior} onValueChange={(s) => set("inactiveBehavior", s as CampaignInactiveBehavior)}>
                  <SelectTrigger id="cf-behavior" className="h-9 text-[13px]"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="keep">Links keep redirecting</SelectItem>
                    <SelectItem value="fallback">Send to a fallback page</SelectItem>
                  </SelectContent>
                </Select>
              </Field>
              {v.inactiveBehavior === "fallback" && (
                <Field label="Fallback URL" htmlFor="cf-fallback" hint="Visitors land here instead. Clicks are still counted.">
                  <Input id="cf-fallback" type="url" inputMode="url" value={v.fallbackUrl}
                    placeholder="https://example.com/offer-ended" className={inputCls}
                    onChange={(e) => set("fallbackUrl", e.target.value)} />
                </Field>
              )}

              <SubHead>New links</SubHead>
              <Field label="Domain" htmlFor="cf-domain" hint="Links created inside this campaign use it.">
                <Select value={v.defaultDomainId || NONE} onValueChange={(s) => set("defaultDomainId", s === NONE ? "" : s)}>
                  <SelectTrigger id="cf-domain" className="h-9 text-[13px]"><SelectValue placeholder="Workspace default" /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value={NONE}>Workspace default</SelectItem>
                    {domainOptions.map((d) => <SelectItem key={d.id} value={d.id}>{d.domain}</SelectItem>)}
                  </SelectContent>
                </Select>
              </Field>
            </aside>
          </div>

          {error && (
            <p role="alert" className="mt-4 rounded-[var(--r-md)] border border-[var(--danger)]/30 bg-[var(--danger)]/5 px-3 py-2 text-xs text-[var(--danger)]">
              {error}
            </p>
          )}

          <DialogFooter className="mt-4 gap-2 border-t border-[var(--border-subtle)] pt-4 sm:gap-0">
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>Cancel</Button>
            <Button type="submit" disabled={saving}
              className="bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]">
              {saving && <IconLoader2 size={14} className="mr-1.5 animate-spin" />}
              {mode === "create" ? "Create campaign" : "Save changes"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/** A numbered card heading with one line on what the card is for. */
function SectionTitle({ step, title, text }: { step: number; title: string; text: string }) {
  return (
    <div className="flex min-w-0 items-start gap-2.5">
      <span aria-hidden className="mt-px flex h-5 w-5 shrink-0 items-center justify-center rounded-full border border-[var(--border-default)] text-[11px] font-semibold text-[var(--text-200)]">
        {step}
      </span>
      <div className="min-w-0">
        <p className="text-[13px] font-semibold text-[var(--text-100)]">{title}</p>
        <p className="text-[12px] leading-snug text-[var(--text-300)]">{text}</p>
      </div>
    </div>
  );
}

/** A small heading inside the Settings card. */
function SubHead({ children }: { children: React.ReactNode }) {
  return (
    <p className="border-t border-[var(--border-subtle)] pt-3 text-[11px] font-medium uppercase tracking-[0.06em] text-[var(--text-300)] first-of-type:border-t-0">
      {children}
    </p>
  );
}

/** Marks a UTM field the workspace's rules make required. */
function RequiredPill() {
  return (
    <span className="rounded-full border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-1.5 py-px text-[10.5px] font-medium text-[var(--text-300)]">
      required
    </span>
  );
}
