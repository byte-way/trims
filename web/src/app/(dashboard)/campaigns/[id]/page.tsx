"use client";

// Cloudflare Pages (next-on-pages) requires dynamic routes to run on the edge runtime.
export const runtime = "edge";

// Campaign detail.
//
// What changed, by problem found:
//   totals were all-time while the chart was 30 days    one ?days= window drives everything
//   "Total clicks" included bots                         human clicks headline, bots shown apart
//   revenue in several currencies was summed             each currency listed on its own
//   ROI missing                                 roiNote says why
//   200-link cap, client-side search, wrong short URLs   paged + server search, real URLs
//   remove links one at a time                           select and remove in bulk
//   export had no metrics                                server CSV with clicks, sales, revenue
//   no breakdowns, no record of changes                  analytics breakdowns + activity tab
//   ?tab= ignored, delete left you on a dead page        both fixed
//   no way to create a link inside a campaign            "New link" creates it here

import { Suspense, useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { useParams, useRouter, useSearchParams } from "next/navigation";
import { useMutation, useQuery, useQueryClient, keepPreviousData } from "@tanstack/react-query";
import { formatDistanceToNow } from "date-fns";
import { toast } from "sonner";
import {
  IconCalendar, IconCheck, IconChevronLeft, IconChevronRight, IconCopy, IconDots, IconDownload,
  IconExternalLink, IconLink, IconPencil, IconPlayerPause, IconPlayerPlay, IconPlus, IconSearch,
  IconTrash, IconUser, IconX,
} from "@tabler/icons-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Checkbox } from "@/components/ui/checkbox";
import { Skeleton } from "@/components/ui/skeleton";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { ClickChart } from "@/components/shared/click-chart";
import { BreakdownTable } from "@/components/analytics/breakdown-table";
import { EmptyState } from "@/components/shared/empty-state";
import { ConfirmationDialog } from "@/components/shared/confirmation-dialog";
import { NewLinkSheet } from "@/components/links/new-link-sheet";
import { NewCampaignModal } from "@/components/campaigns/new-campaign-modal";
import {
  CampaignFormDialog, campaignFormFromDetail, campaignFormToInput, type CampaignFormValues,
} from "@/components/campaigns/campaign-form-dialog";
import {
  DaysPicker, StatusBadge, daysLabel, errorText, fmtCount, fmtMoney, isCampaignDays, revenueParts, todayUTC,
} from "@/components/campaigns/campaign-shared";
import { cn } from "@/lib/utils";
import { api, ApiError } from "@/lib/api";
import type { CampaignBreakdownRow, CampaignDays, CampaignDetail, CampaignLinkRow } from "@/lib/api";
import { useAppStore } from "@/lib/store";

const TABS = ["links", "analytics", "activity"] as const;
type Tab = (typeof TABS)[number];
const PAGE_SIZE = 50;

function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value);
  useEffect(() => { const t = setTimeout(() => setV(value), ms); return () => clearTimeout(t); }, [value, ms]);
  return v;
}

function Kpi({ label, value, sub, subTitle, tone, loading }: {
  label: string; value: string; sub?: string; subTitle?: string; tone?: "good" | "bad"; loading?: boolean;
}) {
  return (
    <div className="min-w-0 rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-4 py-3">
      <p className="text-[11px] font-medium uppercase tracking-[0.07em] text-[var(--text-300)]">{label}</p>
      {loading ? <Skeleton className="mt-1.5 h-6 w-20" /> : (
        <p className={cn("mt-1 truncate font-mono text-[20px] font-semibold tabular-nums tracking-[-0.03em] text-[var(--text-100)]",
          tone === "good" && "text-[var(--success)]", tone === "bad" && "text-[var(--danger)]")}>{value}</p>
      )}
      {sub && <p title={subTitle} className="mt-0.5 line-clamp-2 text-[11px] leading-snug text-[var(--text-400)]">{sub}</p>}
    </div>
  );
}

function toRows(rows: CampaignBreakdownRow[] | undefined) {
  const list = rows ?? [];
  const total = list.reduce((s, r) => s + r.value, 0);
  return list.map((r) => ({ label: r.label || "Unknown", value: r.value, pct: total ? Math.round((r.value / total) * 100) : 0 }));
}

// Shown in place of an empty state when a request failed, so a failure never
// reads as "nothing here yet".
function LoadError({ what, error, onRetry, retrying }: {
  what: string; error?: unknown; onRetry: () => void; retrying?: boolean;
}) {
  const detail = error instanceof Error && error.message && !error.message.startsWith("API Error") ? error.message : "";
  return (
    <div role="alert" className="px-6 py-10 text-center">
      <p className="text-sm font-medium text-[var(--text-100)]">Couldn&apos;t load {what}.</p>
      {detail && <p className="mx-auto mt-1 max-w-sm text-xs text-[var(--text-300)]">{detail}</p>}
      <Button size="sm" variant="outline" className="mt-3 h-8" onClick={onRetry} disabled={retrying}>Retry</Button>
    </div>
  );
}

function Panel({ title, children, className }: { title: string; children: React.ReactNode; className?: string }) {
  return (
    <section className={cn("min-w-0 rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4", className)}>
      <h3 className="mb-3 text-[13px] font-semibold text-[var(--text-100)]">{title}</h3>
      {children}
    </section>
  );
}

function roiValue(d: CampaignDetail): { value: string; tone?: "good" | "bad" } {
  if (d.roiPercent == null) return { value: "—" };
  return { value: `${d.roiPercent > 0 ? "+" : ""}${d.roiPercent}%`, tone: d.roiPercent >= 0 ? "good" : "bad" };
}

function CampaignDetailInner() {
  const params = useParams();
  const campaignId = params.id as string;
  const router = useRouter();
  const searchParams = useSearchParams();
  const queryClient = useQueryClient();
  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id ?? "";

  const initialTab = searchParams.get("tab");
  const initialDays = searchParams.get("days");
  const [tab, setTabState] = useState<Tab>(TABS.includes(initialTab as Tab) ? (initialTab as Tab) : "links");
  const [days, setDaysState] = useState<CampaignDays>(isCampaignDays(initialDays) ? initialDays : "30");

  // Keep tab and window in the URL so a view can be shared and survives reload.
  const syncUrl = (next: { tab?: Tab; days?: CampaignDays }) => {
    const sp = new URLSearchParams(searchParams.toString());
    sp.delete("edit");
    sp.set("tab", next.tab ?? tab);
    sp.set("days", next.days ?? days);
    router.replace(`/campaigns/${campaignId}?${sp.toString()}`, { scroll: false });
  };
  const setTab = (t: Tab) => { setTabState(t); syncUrl({ tab: t }); };
  const setDays = (d: CampaignDays) => { setDaysState(d); setPage(0); syncUrl({ days: d }); };

  const [search, setSearch] = useState("");
  const q = useDebounced(search.trim(), 300);
  const [page, setPage] = useState(0);
  useEffect(() => { setPage(0); }, [q]);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [detachIds, setDetachIds] = useState<string[] | null>(null);
  const [deleteOpen, setDeleteOpen] = useState(false);
  // "?edit=resume" comes from the list's "Change the end date to resume": the form
  // opens at Active, so moving the end date is the only step left. The parameter is
  // dropped from the URL at once, so a reload doesn't reopen the form.
  const [resumeEdit, setResumeEdit] = useState(() => searchParams.get("edit") === "resume");
  const [editOpen, setEditOpen] = useState(() => searchParams.get("edit") === "resume");
  useEffect(() => {
    if (searchParams.get("edit") !== null) syncUrl({});
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  const openEdit = (resume: boolean) => { setResumeEdit(resume); setEditOpen(true); };
  const [addOpen, setAddOpen] = useState(false);
  const [newLinkOpen, setNewLinkOpen] = useState(false);

  const { data: campaign, isLoading, isError, error: detailError, refetch: refetchDetail, isFetching: detailFetching } = useQuery({
    queryKey: ["campaign", campaignId, "detail", days],
    queryFn: () => api.campaigns.detail(campaignId, days),
    placeholderData: keepPreviousData,
  });

  const {
    data: linksPage, isLoading: linksLoading, isFetching: linksFetching,
    isError: linksError, refetch: refetchLinks,
  } = useQuery({
    queryKey: ["campaign", campaignId, "links", days, q, page],
    queryFn: () => api.campaigns.links(campaignId, { days, q, limit: PAGE_SIZE, offset: page * PAGE_SIZE }),
    placeholderData: keepPreviousData,
  });

  const {
    data: analytics, isLoading: analyticsLoading, isError: analyticsError, refetch: refetchAnalytics, isFetching: analyticsFetching,
  } = useQuery({
    queryKey: ["campaign", campaignId, "analytics", days],
    queryFn: () => api.campaigns.analytics(campaignId, days),
    enabled: tab === "analytics",
  });

  const {
    data: activity, isLoading: activityLoading, isError: activityError, refetch: refetchActivity, isFetching: activityFetching,
  } = useQuery({
    queryKey: ["campaign", campaignId, "activity"],
    queryFn: () => api.campaigns.activity(campaignId),
    enabled: tab === "activity",
  });

  const refreshAll = () => {
    queryClient.invalidateQueries({ queryKey: ["campaign", campaignId] });
    queryClient.invalidateQueries({ queryKey: ["campaigns"] });
  };

  const links = linksPage?.links ?? [];
  const total = linksPage?.total ?? 0;
  const pageCount = Math.max(1, Math.ceil(total / PAGE_SIZE));
  const linkCurrency = linksPage?.currency || campaign?.currency;

  // Selection is per page: moving pages or searching clears it, so nothing off
  // screen is removed by surprise.
  useEffect(() => { setSelected(new Set()); }, [page, q, days]);
  const allOnPage = links.length > 0 && links.every((l) => selected.has(l.id));
  const togglePage = () => setSelected(allOnPage ? new Set() : new Set(links.map((l) => l.id)));
  const toggle = (id: string) => setSelected((prev) => {
    const next = new Set(prev);
    if (next.has(id)) next.delete(id); else next.add(id);
    return next;
  });

  const setStatus = useMutation({
    mutationFn: (status: "active" | "paused") => api.campaigns.update(campaignId, { status }),
    onSuccess: (_d, s) => { refreshAll(); toast.success(s === "paused" ? "Campaign paused" : "Campaign is live"); },
    onError: (err) => toast.error(errorText(err, "Couldn't update the campaign")),
  });

  const save = useMutation({
    mutationFn: (v: CampaignFormValues) => api.campaigns.update(campaignId, campaignFormToInput(v)),
    onSuccess: () => { refreshAll(); setEditOpen(false); toast.success("Campaign updated"); },
    onError: (err) => toast.error(errorText(err, "Couldn't save changes")),
  });

  const del = useMutation({
    mutationFn: () => api.campaigns.delete(campaignId),
    onSuccess: (res) => {
      queryClient.invalidateQueries({ queryKey: ["campaigns"] });
      const n = res?.released_links ?? 0;
      toast.success("Campaign deleted", { description: n ? `${n} link${n === 1 ? "" : "s"} kept in your workspace` : undefined });
      router.push("/campaigns");
    },
    onError: (err) => toast.error(errorText(err, "Couldn't delete the campaign")),
  });

  const detach = useMutation({
    mutationFn: (ids: string[]) => ids.length === 1
      ? api.campaigns.detachLink(campaignId, ids[0])
      : api.campaigns.detachLinks(campaignId, ids),
    onSuccess: (res, ids) => {
      const n = res?.removed ?? ids.length;
      toast.success(`${n} link${n === 1 ? "" : "s"} removed from the campaign`);
      setDetachIds(null);
      setSelected(new Set());
      refreshAll();
    },
    onError: (err) => toast.error(errorText(err, "Couldn't remove links")),
  });

  const copy = async (text: string) => {
    try { await navigator.clipboard.writeText(text); toast.success("Copied"); }
    catch { toast.error("Couldn't copy"); }
  };

  // Year and all-time views are drawn by month, so daily rows are summed per month
  // first. The chart would otherwise plot one arbitrary day for each month.
  const chartPeriod = days === "7" ? "7d" : days === "30" ? "30d" : days === "90" ? "90d" : "12m";
  const chartData = useMemo(() => {
    const ts = analytics?.timeseries ?? [];
    if (chartPeriod !== "12m") return ts;
    const m = new Map<string, { date: string; clicks: number; unique: number }>();
    for (const p of ts) {
      const k = p.date.slice(0, 7);
      const cur = m.get(k) ?? { date: k, clicks: 0, unique: 0 };
      cur.clicks += p.clicks; cur.unique += p.unique;
      m.set(k, cur);
    }
    return Array.from(m.values());
  }, [analytics, chartPeriod]);

  const conversions = analytics?.conversions ?? [];
  const maxSales = Math.max(1, ...conversions.map((c) => c.sales));

  if (isError && !campaign) {
    // campaignAccess answers 404 for a missing campaign only (campaigns.go), so
    // only a 404 reads "not found"; a 403, a 500 or a dropped connection is an
    // error.
    const notFound = detailError instanceof ApiError && detailError.status === 404;
    return (
      <div className="space-y-4">
        <Link href="/campaigns" className="inline-flex items-center gap-1 text-sm text-[var(--text-300)] hover:text-[var(--text-100)]">
          <IconChevronLeft size={14} /> Campaigns
        </Link>
        {notFound ? (
          <EmptyState variant="campaigns" title="Campaign not found" description="It may have been deleted, or it belongs to another workspace." />
        ) : (
          <LoadError
            what="this campaign"
            error={detailError}
            onRetry={() => refetchDetail()}
            retrying={detailFetching}
          />
        )}
      </div>
    );
  }

  const d = campaign;
  const rev = d ? revenueParts(d.revenueByCurrency) : null;
  const roi = d ? roiValue(d) : { value: "—" };
  const cost = d ? (d.costBasis === "synced" || (d.adSpend ?? 0) > 0 ? d.adSpend : d.budget) : undefined;
  const costCurrency = d?.budgetCurrency || d?.currency;

  return (
    <div className="space-y-5">
      <nav aria-label="Breadcrumb" className="flex min-w-0 items-center gap-1 text-sm text-[var(--text-300)]">
        <Link href="/campaigns" className="shrink-0 hover:text-[var(--text-100)]">Campaigns</Link>
        {d?.parent && (
          <>
            <IconChevronRight size={14} className="shrink-0" aria-hidden="true" />
            <Link href={`/campaigns/${d.parent.id}?days=${days}`} className="truncate hover:text-[var(--text-100)]">{d.parent.name}</Link>
          </>
        )}
        <IconChevronRight size={14} className="shrink-0" aria-hidden="true" />
        <span className="truncate font-medium text-[var(--text-100)]">{d?.name ?? "Campaign"}</span>
      </nav>

      {/* Header */}
      <section className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4 sm:p-5">
        {isLoading && !d ? (
          <div className="space-y-2"><Skeleton className="h-6 w-48" /><Skeleton className="h-4 w-72" /></div>
        ) : d && (
          <div className="flex flex-col gap-4 lg:flex-row lg:items-start lg:justify-between">
            <div className="min-w-0 space-y-2">
              <div className="flex min-w-0 flex-wrap items-center gap-2">
                <h1 className="min-w-0 break-words text-xl font-bold text-[var(--text-100)]">{d.name}</h1>
                <StatusBadge status={d.status} />
              </div>
              {d.description && <p className="max-w-2xl whitespace-pre-line text-sm text-[var(--text-200)]">{d.description}</p>}
              <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-[var(--text-300)]">
                <span className="inline-flex items-center gap-1.5">
                  <IconCalendar size={13} aria-hidden="true" />
                  {d.startDate ? `${d.startDate} to ${d.endDate || "ongoing"}` : d.endDate ? `Ends ${d.endDate}` : "No schedule"}
                </span>
                <span className="inline-flex items-center gap-1.5">
                  <IconUser size={13} aria-hidden="true" />
                  {d.owner ? (d.owner.name || d.owner.email) : "No owner"}
                </span>
                <span>
                  {d.inactiveBehavior === "fallback"
                    ? <>When inactive, visitors go to <span className="break-all text-[var(--text-200)]">{d.fallbackUrl}</span></>
                    : "When inactive, links keep redirecting"}
                </span>
              </div>
              {(d.utmSource || d.utmMedium || d.utmCampaign) && (
                <div className="flex flex-wrap gap-1.5 pt-1">
                  {[["source", d.utmSource], ["medium", d.utmMedium], ["campaign", d.utmCampaign]].filter(([, v]) => v).map(([k, v]) => (
                    <span key={k} className="max-w-full truncate rounded-[4px] border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-1.5 py-0.5 font-mono text-[12px] text-[var(--text-200)]">
                      utm_{k}={v}
                    </span>
                  ))}
                </div>
              )}
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button size="sm" className="h-8 gap-1.5" onClick={() => setNewLinkOpen(true)}>
                <IconPlus size={14} /> New link
              </Button>
              <Button size="sm" variant="outline" className="h-8 gap-1.5" onClick={() => setAddOpen(true)}>
                <IconLink size={14} /> Add links
              </Button>
              <Button size="sm" variant="outline" className="h-8 gap-1.5" onClick={() => openEdit(false)}>
                <IconPencil size={14} /> Edit
              </Button>
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <Button size="icon" variant="outline" className="h-8 w-8" aria-label="More actions"><IconDots size={15} /></Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" className="w-48">
                  {d.status === "active" ? (
                    <DropdownMenuItem className="gap-2 text-xs" onSelect={() => setStatus.mutate("paused")}>
                      <IconPlayerPause size={14} /> Pause campaign
                    </DropdownMenuItem>
                  ) : d.endDate && d.endDate < todayUTC() ? (
                    // The server won't restart a campaign past its end date (the
                    // status worker would end it again), so open the form at Active.
                    <DropdownMenuItem className="gap-2 text-xs" onSelect={() => openEdit(true)}>
                      <IconCalendar size={14} /> Change the end date to resume
                    </DropdownMenuItem>
                  ) : (
                    <DropdownMenuItem className="gap-2 text-xs" onSelect={() => setStatus.mutate("active")}>
                      <IconPlayerPlay size={14} /> {d.status === "scheduled" ? "Start now" : "Resume campaign"}
                    </DropdownMenuItem>
                  )}
                  <DropdownMenuItem className="gap-2 text-xs" asChild>
                    <a href={api.campaigns.exportUrl(campaignId, days)} download>
                      <IconDownload size={14} /> Export CSV ({daysLabel(days).toLowerCase()})
                    </a>
                  </DropdownMenuItem>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem className="gap-2 text-xs text-[var(--danger)]" onSelect={() => setDeleteOpen(true)}>
                    <IconTrash size={14} /> Delete campaign
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </div>
          </div>
        )}
      </section>

      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-xs text-[var(--text-300)]">All numbers cover {daysLabel(days).toLowerCase()}.</p>
        <DaysPicker value={days} onChange={setDays} />
      </div>

      {/* KPIs */}
      <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
        <Kpi label="Human clicks" loading={!d} value={fmtCount(d?.humanClicks)}
          sub={d ? `${fmtCount(d.botClicks)} bot clicks filtered · ${fmtCount(d.uniqueVisitors)} unique` : undefined}
          subTitle="unique visitors (session or IP)" />
        <Kpi label="Sales" loading={!d} value={fmtCount(d?.sales)}
          sub={d ? `${fmtCount(d.leads)} leads · ${fmtCount(d.customers)} customers` : undefined} />
        <Kpi label="Revenue" loading={!d} value={d && d.revenueByCurrency.length ? rev!.headline : "—"}
          sub={rev?.others.length ? `Also ${rev.others.join(" · ")}` : d?.conversionRate != null ? `${d.conversionRate}% of clicks converted` : undefined} />
        <Kpi label="Return on spend" loading={!d} value={roi.value} tone={roi.tone}
          sub={d ? [
            cost ? `${fmtMoney(cost, costCurrency)} ${d.costBasis === "synced" ? "ad spend" : "budget"}` : null,
            d.cac != null ? `${fmtMoney(d.cac, costCurrency)} per customer` : null,
            d.roiNote ?? null,
          ].filter(Boolean).join(" · ") : undefined} />
      </div>

      {/* Hierarchy */}
      {d && (d.children.length > 0 || !d.parent) && (
        <section className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4">
          <div className="flex items-center justify-between gap-2">
            <h2 className="text-[13px] font-semibold text-[var(--text-100)]">
              {d.children.length ? `Campaigns inside (${d.children.length})` : "Campaigns inside"}
            </h2>
            <NewCampaignModal parentId={campaignId}>
              <Button size="sm" variant="ghost" className="h-7 gap-1 text-xs"><IconPlus size={13} /> Add</Button>
            </NewCampaignModal>
          </div>
          {d.children.length > 0 ? (
            <ul className="mt-2 divide-y divide-[var(--border-subtle)]">
              {d.children.map((c) => (
                <li key={c.id}>
                  <Link href={`/campaigns/${c.id}?days=${days}`} className="flex min-h-10 items-center gap-2 py-2 text-[13px] hover:text-[var(--brand)]">
                    <span className="min-w-0 flex-1 truncate">{c.name}</span>
                    <StatusBadge status={c.status} />
                  </Link>
                </li>
              ))}
            </ul>
          ) : (
            <p className="mt-1 text-xs text-[var(--text-300)]">Split a campaign by channel or region to compare the parts.</p>
          )}
        </section>
      )}

      <Tabs value={tab} onValueChange={(t) => setTab(t as Tab)}>
        <TabsList>
          <TabsTrigger value="links">Links{d ? ` (${fmtCount(d.linkCount)})` : ""}</TabsTrigger>
          <TabsTrigger value="analytics">Analytics</TabsTrigger>
          <TabsTrigger value="activity">Activity</TabsTrigger>
        </TabsList>

        {/* Links */}
        <TabsContent value="links" className="mt-4 space-y-3">
          <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
            <div className="relative min-w-0 flex-1 sm:max-w-sm">
              <IconSearch size={14} className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--text-300)]" aria-hidden="true" />
              <Input value={search} onChange={(e) => setSearch(e.target.value)} placeholder="Search title, slug or destination"
                aria-label="Search links in this campaign" className="h-9 pl-8 pr-8 text-base sm:text-[13px]" />
              {search && (
                <button onClick={() => setSearch("")} aria-label="Clear search"
                  className="absolute right-2 top-1/2 -translate-y-1/2 text-[var(--text-300)] hover:text-[var(--text-100)]"><IconX size={13} /></button>
              )}
            </div>
            {selected.size > 0 && (
              <div className="flex items-center gap-2 rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-3 py-1.5 text-xs">
                <span className="font-medium text-[var(--text-100)]">{selected.size} selected</span>
                <Button size="sm" variant="ghost" className="h-7 gap-1 text-xs text-[var(--danger)]"
                  onClick={() => setDetachIds(Array.from(selected))}>
                  <IconTrash size={13} /> Remove from campaign
                </Button>
                <button onClick={() => setSelected(new Set())} className="text-[var(--text-300)] hover:text-[var(--text-100)]" aria-label="Clear selection"><IconX size={13} /></button>
              </div>
            )}
          </div>

          <div className="overflow-hidden rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)]">
            <div className="flex h-9 items-center gap-3 border-b border-[var(--border-subtle)] bg-[rgba(var(--bg-overlay-rgb),0.4)] px-4 text-[12px] text-[var(--text-400)]">
              <Checkbox checked={allOnPage} onCheckedChange={togglePage} aria-label="Select all links on this page" disabled={!links.length} />
              <span className="flex-1">
                {linksError && !linksPage ? "Links" : <>{fmtCount(total)} link{total === 1 ? "" : "s"}{q ? ` matching "${q}"` : ""}</>}
              </span>
              <span className="hidden w-20 text-right md:block">Clicks</span>
              <span className="hidden w-14 text-right md:block">Sales</span>
              <span className="hidden w-24 text-right md:block">Revenue</span>
              <span className="w-[68px]" aria-hidden="true" />
            </div>
            {linksLoading ? (
              Array.from({ length: 4 }).map((_, i) => (
                <div key={i} className="flex h-14 items-center gap-3 border-b border-[var(--border-subtle)] px-4 last:border-0">
                  <Skeleton className="h-4 w-4" /><Skeleton className="h-3.5 w-48" />
                </div>
              ))
            ) : linksError && !linksPage ? (
              /* A failed request must not read "No links in this campaign yet",
                 with buttons inviting people to add links that are already there. */
              <LoadError what="this campaign's links" onRetry={() => refetchLinks()} retrying={linksFetching} />
            ) : links.length === 0 ? (
              <div className="px-6 py-10 text-center">
                <p className="text-sm font-medium text-[var(--text-100)]">{q ? "No links match" : "No links in this campaign yet"}</p>
                {!q && (
                  <div className="mt-3 flex justify-center gap-2">
                    <Button size="sm" className="h-8 gap-1" onClick={() => setNewLinkOpen(true)}><IconPlus size={13} /> New link</Button>
                    <Button size="sm" variant="outline" className="h-8 gap-1" onClick={() => setAddOpen(true)}><IconLink size={13} /> Add existing</Button>
                  </div>
                )}
              </div>
            ) : (
              <ul className={cn(linksFetching && "opacity-70 transition-opacity")}>
                {links.map((l: CampaignLinkRow) => (
                  <li key={l.id} className="flex min-h-[60px] items-center gap-3 border-b border-[var(--border-subtle)] px-4 py-2 last:border-0 hover:bg-[var(--bg-overlay)]">
                    <Checkbox checked={selected.has(l.id)} onCheckedChange={() => toggle(l.id)} aria-label={`Select ${l.title || l.shortUrl}`} />
                    <div className="min-w-0 flex-1">
                      <div className="flex min-w-0 items-center gap-1.5">
                        <a href={l.shortUrl} target="_blank" rel="noopener noreferrer"
                          className="truncate text-[13px] font-semibold text-[var(--text-100)] hover:text-[var(--brand)]">
                          {l.shortUrl.replace(/^https?:\/\//, "")}
                        </a>
                        {l.archived && <span className="shrink-0 text-[11px] text-[var(--text-400)]">archived</span>}
                      </div>
                      <p className="truncate text-[12px] text-[var(--text-300)]" title={l.destination}>
                        {l.title ? `${l.title} · ` : ""}{l.destination}
                      </p>
                      <p className="mt-0.5 truncate text-[12px] text-[var(--text-300)] md:hidden">
                        {fmtCount(l.humanClicks)} clicks · {fmtCount(l.sales)} sales · {l.revenue ? fmtMoney(l.revenue, linkCurrency) : "—"}
                      </p>
                    </div>
                    <span className="hidden w-20 text-right text-xs tabular-nums text-[var(--text-200)] md:block" title={`${fmtCount(l.clickCount)} all-time, including bots`}>{fmtCount(l.humanClicks)}</span>
                    <span className="hidden w-14 text-right text-xs tabular-nums text-[var(--text-200)] md:block">{fmtCount(l.sales)}</span>
                    <span className="hidden w-24 truncate text-right text-xs tabular-nums text-[var(--text-200)] md:block">{l.revenue ? fmtMoney(l.revenue, linkCurrency) : "—"}</span>
                    <div className="flex w-[68px] shrink-0 items-center justify-end gap-0.5">
                      <button onClick={() => copy(l.shortUrl)} aria-label={`Copy ${l.shortUrl}`}
                        className="flex h-8 w-8 items-center justify-center rounded-[var(--r-sm)] text-[var(--text-300)] hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)]">
                        <IconCopy size={14} />
                      </button>
                      <DropdownMenu>
                        <DropdownMenuTrigger asChild>
                          <button aria-label={`More for ${l.shortUrl}`}
                            className="flex h-8 w-8 items-center justify-center rounded-[var(--r-sm)] text-[var(--text-300)] hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)]">
                            <IconDots size={14} />
                          </button>
                        </DropdownMenuTrigger>
                        <DropdownMenuContent align="end" className="w-48">
                          <DropdownMenuItem className="gap-2 text-xs" asChild>
                            <Link href={`/analytics/${l.shortCode}`}><IconExternalLink size={14} /> Link analytics</Link>
                          </DropdownMenuItem>
                          <DropdownMenuItem className="gap-2 text-xs text-[var(--danger)]" onSelect={() => setDetachIds([l.id])}>
                            <IconTrash size={14} /> Remove from campaign
                          </DropdownMenuItem>
                        </DropdownMenuContent>
                      </DropdownMenu>
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </div>

          {pageCount > 1 && (
            <div className="flex items-center justify-between gap-2 text-xs text-[var(--text-300)]">
              <span>Page {page + 1} of {pageCount}</span>
              <div className="flex gap-1">
                <Button size="sm" variant="outline" className="h-8" disabled={page === 0} onClick={() => setPage((p) => p - 1)}>Previous</Button>
                <Button size="sm" variant="outline" className="h-8" disabled={page + 1 >= pageCount} onClick={() => setPage((p) => p + 1)}>Next</Button>
              </div>
            </div>
          )}
        </TabsContent>

        {/* Analytics */}
        <TabsContent value="analytics" className="mt-4 space-y-4">
          {analyticsError && !analytics ? (
            /* Otherwise every panel below reads "No clicks yet" / "No data yet". */
            <section className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)]">
              <LoadError what="campaign analytics" onRetry={() => refetchAnalytics()} retrying={analyticsFetching} />
            </section>
          ) : (
          <>
          <Panel title="Human clicks over time">
            <div className="h-[260px] sm:h-[300px]">
              {analyticsLoading ? <Skeleton className="h-full w-full" /> : <ClickChart data={chartData} period={chartPeriod} />}
            </div>
            {days === "all" && <p className="mt-2 text-[12px] text-[var(--text-300)]">The chart shows the last 12 months.</p>}
          </Panel>

          <Panel title="Sales by day">
            {analyticsLoading ? <Skeleton className="h-24 w-full" /> : conversions.length === 0 ? (
              <p className="text-xs text-[var(--text-300)]">No sales in this period.</p>
            ) : (
              <ul className="space-y-1.5">
                {conversions.slice(-31).map((c) => (
                  <li key={c.date} className="grid grid-cols-[72px_minmax(0,1fr)_auto] items-center gap-2 text-[12px]">
                    <span className="tabular-nums text-[var(--text-300)]">{c.date.slice(5)}</span>
                    <span className="h-2 rounded-full bg-[var(--bg-overlay)]">
                      <span className="block h-2 rounded-full bg-[var(--brand)]" style={{ width: `${(c.sales / maxSales) * 100}%` }} />
                    </span>
                    <span className="tabular-nums text-[var(--text-200)]">
                      {c.sales} · {fmtMoney(c.revenue, analytics?.currency)}
                    </span>
                  </li>
                ))}
              </ul>
            )}
            {/* The list keeps the 31 most recent days with sales; say so for longer windows. */}
            {!analyticsLoading && conversions.length > 31 && (
              <p className="mt-2 text-[12px] text-[var(--text-300)]">
                Showing the 31 most recent days with sales. Export CSV for the full period.
              </p>
            )}
            {d?.mixedCurrency && <p className="mt-2 text-[12px] text-[var(--text-300)]">Revenue here is {(analytics?.currency || "").toUpperCase()} only.</p>}
          </Panel>

          <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
            <Panel title="Top links"><BreakdownTable rows={toRows(analytics?.links)} valueLabel="Clicks" maxRows={10} /></Panel>
            <Panel title="Countries"><BreakdownTable rows={toRows(analytics?.countries)} valueLabel="Clicks" /></Panel>
            <Panel title="Devices"><BreakdownTable rows={toRows(analytics?.devices)} valueLabel="Clicks" /></Panel>
            <Panel title="Referrers"><BreakdownTable rows={toRows(analytics?.referrers)} valueLabel="Clicks" /></Panel>
            <Panel title="Clicks vs QR scans"><BreakdownTable rows={toRows(analytics?.channels)} valueLabel="Visits" /></Panel>
          </div>
          </>
          )}
        </TabsContent>

        {/* Activity */}
        <TabsContent value="activity" className="mt-4">
          <section className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)]">
            {activityLoading ? (
              <div className="space-y-2 p-4">{Array.from({ length: 4 }).map((_, i) => <Skeleton key={i} className="h-8 w-full" />)}</div>
            ) : activityError && !activity ? (
              <LoadError what="the activity history" onRetry={() => refetchActivity()} retrying={activityFetching} />
            ) : !activity?.activity.length ? (
              <p className="px-4 py-10 text-center text-xs text-[var(--text-300)]">No changes recorded yet.</p>
            ) : (
              <ol className="divide-y divide-[var(--border-subtle)]">
                {activity.activity.map((a) => (
                  <li key={a.id} className="flex flex-col gap-0.5 px-4 py-3 sm:flex-row sm:items-center sm:gap-3">
                    <span className="min-w-0 flex-1 break-words text-[13px] text-[var(--text-100)]">{a.label}</span>
                    <span className="shrink-0 text-[12px] text-[var(--text-300)]">
                      {a.actor || "Someone"} · <time dateTime={a.time} title={new Date(a.time).toLocaleString()}>{formatDistanceToNow(new Date(a.time), { addSuffix: true })}</time>
                    </span>
                  </li>
                ))}
              </ol>
            )}
          </section>
        </TabsContent>
      </Tabs>

      <ConfirmationDialog
        open={deleteOpen}
        onOpenChange={setDeleteOpen}
        title="Delete campaign"
        description={`Delete "${d?.name ?? "this campaign"}"? Its links stay in your workspace and keep working. Campaigns inside it move to the top level.`}
        confirmLabel="Delete"
        variant="destructive"
        onConfirm={() => del.mutate()}
      />
      <ConfirmationDialog
        open={!!detachIds}
        onOpenChange={(o) => { if (!o) setDetachIds(null); }}
        title={detachIds && detachIds.length > 1 ? `Remove ${detachIds.length} links` : "Remove link"}
        description="The links stay in your workspace and keep working. They stop counting toward this campaign."
        confirmLabel="Remove"
        variant="destructive"
        onConfirm={() => { if (detachIds) detach.mutate(detachIds); }}
      />

      {d && workspaceId && (
        <CampaignFormDialog
          open={editOpen}
          onOpenChange={setEditOpen}
          mode="edit"
          workspaceId={workspaceId}
          campaignId={campaignId}
          hasChildren={d.children.length > 0}
          initial={campaignFormFromDetail(d)}
          presetStatus={resumeEdit ? "active" : undefined}
          saving={save.isPending}
          onSubmit={(v) => save.mutate(v)}
        />
      )}

      <AttachLinksDialog open={addOpen} onOpenChange={setAddOpen} campaignId={campaignId} workspaceId={workspaceId}
        onAttached={refreshAll} />

      <NewLinkSheet open={newLinkOpen} onOpenChange={setNewLinkOpen} campaignId={campaignId} />
    </div>
  );
}

/**
 * Pick existing links to add. Searches the server, so a workspace with thousands
 * of links is not limited to the first few hundred loaded into the browser.
 */
function AttachLinksDialog({ open, onOpenChange, campaignId, workspaceId, onAttached }: {
  open: boolean; onOpenChange: (o: boolean) => void; campaignId: string; workspaceId: string; onAttached: () => void;
}) {
  const [search, setSearch] = useState("");
  const q = useDebounced(search.trim(), 300);
  const [picked, setPicked] = useState<Set<string>>(new Set());
  useEffect(() => { if (!open) { setSearch(""); setPicked(new Set()); } }, [open]);

  const { data, isFetching, isError: searchError } = useQuery({
    queryKey: ["campaign-attach-search", workspaceId, q],
    queryFn: () => api.links.list({ workspaceId, search: q || undefined, limit: 50 }),
    enabled: open && !!workspaceId,
    placeholderData: keepPreviousData,
  });
  // Ids already in the campaign, to mark them rather than offer them again.
  const { data: members } = useQuery({
    queryKey: ["campaign", campaignId, "member-ids", q],
    queryFn: () => api.campaigns.links(campaignId, { q, limit: 200, days: "7" }),
    enabled: open,
  });
  const memberIds = useMemo(() => new Set((members?.links ?? []).map((l) => l.id)), [members]);
  const results = data?.links ?? [];

  const attach = useMutation({
    mutationFn: () => api.campaigns.attachLinks(campaignId, Array.from(picked)),
    onSuccess: (res) => {
      toast.success(`${res.attached} link${res.attached === 1 ? "" : "s"} added`);
      onAttached();
      onOpenChange(false);
    },
    onError: (err) => toast.error(errorText(err, "Couldn't add links")),
  });

  const toggle = (id: string) => setPicked((prev) => {
    const next = new Set(prev);
    if (next.has(id)) next.delete(id); else next.add(id);
    return next;
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="w-[calc(100vw-1.5rem)] sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Add links</DialogTitle>
          <DialogDescription>Blank UTM fields on these links are filled from the campaign.</DialogDescription>
        </DialogHeader>
        <div className="relative">
          <IconSearch size={14} className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--text-300)]" aria-hidden="true" />
          <Input value={search} onChange={(e) => setSearch(e.target.value)} placeholder="Search all links"
            aria-label="Search links to add" className="pl-8 text-base sm:text-[13px]" autoFocus />
        </div>
        <div className={cn("-mx-1 max-h-72 space-y-1 overflow-y-auto px-1", isFetching && "opacity-70")}>
          {results.length === 0 ? (
            <p className="py-8 text-center text-sm text-[var(--text-300)]" role={searchError && !isFetching ? "alert" : undefined}>
              {isFetching ? "Searching…" : searchError ? "Couldn't search your links. Try again." : "No links found."}
            </p>
          ) : results.map((l) => {
            const inCampaign = memberIds.has(l.id);
            const checked = picked.has(l.id);
            return (
              <button key={l.id} type="button" disabled={inCampaign} onClick={() => toggle(l.id)} aria-pressed={checked}
                className={cn("flex w-full items-center gap-3 rounded-md border px-3 py-2 text-left transition-colors disabled:opacity-60",
                  checked ? "border-[var(--brand)] bg-[var(--brand-subtle)]" : "border-[var(--border-subtle)] hover:bg-[var(--bg-overlay)]")}>
                <span className={cn("flex h-4 w-4 shrink-0 items-center justify-center rounded-[4px] border",
                  checked || inCampaign ? "border-[var(--brand)] bg-[var(--brand)] text-[var(--brand-ink)]" : "border-[var(--border-default)]")}>
                  {(checked || inCampaign) && <IconCheck size={11} />}
                </span>
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-[13px] font-medium">{l.title || l.shortUrl || l.shortCode}</span>
                  <span className="block truncate text-[12px] text-[var(--text-300)]">{inCampaign ? "Already in this campaign" : l.originalUrl}</span>
                </span>
              </button>
            );
          })}
        </div>
        <DialogFooter className="gap-2 sm:gap-0">
          <Button variant="outline" onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button onClick={() => attach.mutate()} disabled={picked.size === 0 || attach.isPending}>
            {attach.isPending ? "Adding…" : picked.size ? `Add ${picked.size} link${picked.size === 1 ? "" : "s"}` : "Add links"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export default function CampaignDetailPage() {
  return (
    <Suspense fallback={<div className="space-y-3"><Skeleton className="h-6 w-48" /><Skeleton className="h-32 w-full" /></div>}>
      <CampaignDetailInner />
    </Suspense>
  );
}
