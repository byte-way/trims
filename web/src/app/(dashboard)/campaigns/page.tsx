"use client";

// Campaign list. Every row carries links, human clicks, sales and revenue for one
// chosen window, the list sorts by them, children sit under their parent, and up
// to four campaigns can be compared side by side.

import { useMemo, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  IconAdjustmentsHorizontal, IconCalendar, IconChartBar, IconClick, IconCurrencyDollar, IconDots,
  IconPlayerPause, IconPlayerPlay, IconPlus, IconSearch, IconShoppingCart, IconSpeakerphone, IconTag,
  IconTrash, IconX, IconCornerDownRight,
} from "@tabler/icons-react";
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "@/components/ui/tooltip";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Checkbox } from "@/components/ui/checkbox";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { ConfirmationDialog } from "@/components/shared/confirmation-dialog";
import { NewCampaignModal } from "@/components/campaigns/new-campaign-modal";
import { UTMRulesDialog } from "@/components/campaigns/utm-rules-dialog";
import {
  DaysPicker, StatusBadge, daysLabel, errorText, fmtCount, fmtMoney, revenueParts, scheduleLabel, todayUTC,
} from "@/components/campaigns/campaign-shared";
import { cn } from "@/lib/utils";
import { api, queryKeys } from "@/lib/api";
import type { Campaign, CampaignDays } from "@/lib/api";
import { useAppStore } from "@/lib/store";

const STATUS_FILTERS = ["all", "active", "scheduled", "paused", "ended"] as const;
type SortKey = "newest" | "oldest" | "clicks" | "revenue" | "sales" | "name";
const MAX_COMPARE = 4;

function revenueCell(c: Campaign): string {
  if (!c.revenueByCurrency.length) return "—";
  const { headline, others } = revenueParts(c.revenueByCurrency);
  return others.length ? `${headline} +${others.length}` : headline;
}

function revenueTitle(c: Campaign): string | undefined {
  if (c.revenueByCurrency.length < 2) return undefined;
  return c.revenueByCurrency.map((t) => fmtMoney(t.amount, t.currency)).join(" · ");
}

function StatCard({ label, value, sub, icon: Icon }: {
  label: string; value: string; sub?: string; icon: typeof IconChartBar;
}) {
  return (
    <div className="flex min-w-0 items-start justify-between gap-2 rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-4 py-3.5 shadow-[0_1px_2px_rgba(0,0,0,0.04)]">
      <div className="min-w-0">
        <p className="text-[11px] font-medium uppercase tracking-[0.07em] text-[var(--text-300)]">{label}</p>
        <p className="mt-1.5 truncate text-[22px] font-semibold leading-none tracking-[-0.02em] tabular-nums text-[var(--text-100)]">{value}</p>
        {sub && <p className="mt-1.5 truncate text-[12px] text-[var(--text-300)]">{sub}</p>}
      </div>
      <div className="hidden h-9 w-9 shrink-0 items-center justify-center rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-overlay)] sm:flex">
        <Icon size={16} stroke={1.5} className="text-[var(--text-200)]" />
      </div>
    </div>
  );
}

/** The campaign's UTMs as people read them: "newsletter · email · spring_sale". */
function utmSummary(c: Campaign): string {
  return [c.utmSource, c.utmMedium, c.utmCampaign].map((v) => v.trim()).filter(Boolean).join(" · ");
}

/** True when the end date has passed, so resuming needs a new end date first. */
function endedForGood(c: Campaign): boolean {
  return !!c.endDate && c.endDate < todayUTC();
}

export default function CampaignsPage() {
  const router = useRouter();
  const queryClient = useQueryClient();
  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id ?? "";

  const [days, setDays] = useState<CampaignDays>("30");
  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<(typeof STATUS_FILTERS)[number]>("all");
  const [sortBy, setSortBy] = useState<SortKey>("newest");
  const [compare, setCompare] = useState<Set<string>>(new Set());
  const [toDelete, setToDelete] = useState<Campaign | null>(null);
  const [rulesOpen, setRulesOpen] = useState(false);

  const { data: campaigns, isLoading, isError, refetch } = useQuery({
    queryKey: [...queryKeys.campaigns.list(workspaceId), days],
    queryFn: () => api.campaigns.list(workspaceId, days),
    enabled: Boolean(workspaceId),
  });

  const invalidate = () => queryClient.invalidateQueries({ queryKey: ["campaigns"] });

  const del = useMutation({
    mutationFn: (id: string) => api.campaigns.delete(id),
    onSuccess: (res) => {
      invalidate();
      const n = res?.released_links ?? 0;
      toast.success("Campaign deleted", { description: n ? `${n} link${n === 1 ? "" : "s"} kept in your workspace` : undefined });
      setToDelete(null);
    },
    onError: (err) => toast.error(errorText(err, "Couldn't delete the campaign")),
  });

  const setStatus = useMutation({
    mutationFn: ({ id, status }: { id: string; status: "active" | "paused" }) => api.campaigns.update(id, { status }),
    onSuccess: (_d, v) => { invalidate(); toast.success(v.status === "paused" ? "Campaign paused" : "Campaign is live"); },
    onError: (err) => toast.error(errorText(err, "Couldn't update the campaign")),
  });

  const byId = useMemo(() => new Map((campaigns ?? []).map((c) => [c.id, c])), [campaigns]);

  // Filter and sort, then place each child straight after its parent. While a
  // search or status filter is on, a matching child is shown even if its parent
  // does not match, so nothing a filter finds is hidden.
  const rows = useMemo(() => {
    const all = campaigns ?? [];
    const q = search.trim().toLowerCase();
    const match = (c: Campaign) =>
      (!q || c.name.toLowerCase().includes(q) || c.utmCampaign.toLowerCase().includes(q) || (c.ownerName ?? "").toLowerCase().includes(q)) &&
      (statusFilter === "all" || c.status === statusFilter);
    const cmp = (a: Campaign, b: Campaign) => {
      switch (sortBy) {
        case "oldest": return a.createdAt.localeCompare(b.createdAt);
        case "clicks": return b.humanClicks - a.humanClicks;
        case "sales": return b.sales - a.sales;
        case "revenue": return (b.revenue ?? 0) - (a.revenue ?? 0);
        case "name": return a.name.localeCompare(b.name);
        default: return b.createdAt.localeCompare(a.createdAt);
      }
    };
    const filtering = q !== "" || statusFilter !== "all";
    if (filtering) return all.filter(match).sort(cmp).map((c) => ({ c, child: !!c.parentId && byId.has(c.parentId) }));
    const children = new Map<string, Campaign[]>();
    for (const c of all) {
      if (c.parentId && byId.has(c.parentId)) {
        children.set(c.parentId, [...(children.get(c.parentId) ?? []), c]);
      }
    }
    const out: Array<{ c: Campaign; child: boolean }> = [];
    for (const top of all.filter((c) => !c.parentId || !byId.has(c.parentId)).sort(cmp)) {
      out.push({ c: top, child: false });
      for (const ch of (children.get(top.id) ?? []).sort(cmp)) out.push({ c: ch, child: true });
    }
    return out;
  }, [campaigns, byId, search, statusFilter, sortBy]);

  const stats = useMemo(() => {
    const all = campaigns ?? [];
    const byCur = new Map<string, number>();
    for (const c of all) for (const t of c.revenueByCurrency) byCur.set(t.currency, (byCur.get(t.currency) ?? 0) + t.amount);
    const totals = Array.from(byCur, ([currency, amount]) => ({ currency, amount, sales: 0 }));
    return {
      active: all.filter((c) => c.status === "active").length,
      paused: all.filter((c) => c.status === "paused").length,
      total: all.length,
      clicks: all.reduce((s, c) => s + c.humanClicks, 0),
      sales: all.reduce((s, c) => s + c.sales, 0),
      revenue: revenueParts(totals),
      hasRevenue: totals.length > 0,
    };
  }, [campaigns]);

  const toggleCompare = (id: string) => setCompare((prev) => {
    const next = new Set(prev);
    if (next.has(id)) next.delete(id);
    else if (next.size >= MAX_COMPARE) { toast.error(`Compare up to ${MAX_COMPARE} campaigns`); return prev; }
    else next.add(id);
    return next;
  });
  const compared = Array.from(compare).map((id) => byId.get(id)).filter(Boolean) as Campaign[];

  return (
    <div className="space-y-5">
      <header className="flex flex-wrap items-end justify-between gap-3">
        <div className="min-w-0">
          <h1 className="text-xl font-bold tracking-tight text-[var(--text-100)] md:text-2xl">Campaigns</h1>
          <p className="mt-1 hidden text-sm text-[var(--text-300)] md:block">
            Group links, tag them with shared UTMs and see what each campaign earned.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Button variant="outline" className="h-9 gap-1.5 px-3 text-[13px]" onClick={() => setRulesOpen(true)}
            disabled={!workspaceId}>
            <IconAdjustmentsHorizontal size={14} /> <span className="hidden sm:inline">UTM rules</span>
            <span className="sr-only sm:hidden">UTM rules</span>
          </Button>
          <NewCampaignModal>
            <Button className="h-9 gap-1.5 bg-[var(--brand)] px-3 text-[13px] font-medium text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]">
              <IconPlus size={14} stroke={2} /> New campaign
            </Button>
          </NewCampaignModal>
        </div>
      </header>

      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        <StatCard icon={IconSpeakerphone} label="Active" value={fmtCount(stats.active)} sub={`${stats.paused} paused · ${stats.total} total`} />
        <StatCard icon={IconClick} label="Human clicks" value={fmtCount(stats.clicks)} sub={daysLabel(days)} />
        <StatCard icon={IconShoppingCart} label="Sales" value={fmtCount(stats.sales)} sub={daysLabel(days)} />
        <StatCard icon={IconCurrencyDollar} label="Revenue" value={stats.hasRevenue ? stats.revenue.headline : "—"}
          sub={stats.revenue.others.length ? `+ ${stats.revenue.others.join(" · ")}` : daysLabel(days)} />
      </div>

      <div className="flex flex-col gap-2 lg:flex-row lg:items-center">
        <div className="relative min-w-0 flex-1 lg:max-w-sm">
          <IconSearch size={14} className="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--text-300)]" aria-hidden="true" />
          <Input placeholder="Search name, UTM or owner" value={search} aria-label="Search campaigns"
            onChange={(e) => setSearch(e.target.value)}
            className="h-9 border-[var(--border-subtle)] bg-[var(--bg-elevated)] pl-8 pr-8 text-base sm:text-[13px]" />
          {search && (
            <button onClick={() => setSearch("")} aria-label="Clear search"
              className="absolute right-2 top-1/2 -translate-y-1/2 text-[var(--text-300)] hover:text-[var(--text-100)]">
              <IconX size={13} />
            </button>
          )}
        </div>
        {/* A raised pill in a recessed track, like the other list pages. */}
        <div className="flex items-center gap-0.5 overflow-x-auto rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-overlay)] p-0.5">
          {STATUS_FILTERS.map((s) => (
            <button key={s} onClick={() => setStatusFilter(s)} aria-pressed={statusFilter === s}
              className={cn("h-7 flex-1 whitespace-nowrap rounded-[5px] px-2.5 text-xs font-medium capitalize transition-colors lg:flex-initial",
                statusFilter === s ? "bg-[var(--bg-elevated)] text-[var(--text-100)] shadow-sm" : "text-[var(--text-300)] hover:text-[var(--text-100)]")}>
              {s}
            </button>
          ))}
        </div>
        <div className="flex items-center gap-2">
          <DaysPicker value={days} onChange={setDays} className="flex-1 lg:flex-initial" />
          <Select value={sortBy} onValueChange={(v) => setSortBy(v as SortKey)}>
            <SelectTrigger aria-label="Sort campaigns" className="h-9 w-[140px] shrink-0 border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)] text-xs">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="newest">Newest first</SelectItem>
              <SelectItem value="oldest">Oldest first</SelectItem>
              <SelectItem value="clicks">Most clicks</SelectItem>
              <SelectItem value="sales">Most sales</SelectItem>
              <SelectItem value="revenue">Most revenue</SelectItem>
              <SelectItem value="name">Name A–Z</SelectItem>
            </SelectContent>
          </Select>
        </div>
      </div>

      {compared.length >= 2 && (
        <section aria-label="Campaign comparison" className="overflow-hidden rounded-[var(--r-lg)] border border-[var(--brand-border)] bg-[var(--bg-elevated)]">
          <div className="flex items-center justify-between gap-2 border-b border-[var(--border-subtle)] px-4 py-2.5">
            <p className="text-[13px] font-semibold text-[var(--text-100)]">Comparing {compared.length} campaigns · {daysLabel(days)}</p>
            <button onClick={() => setCompare(new Set())} className="text-xs text-[var(--text-300)] hover:text-[var(--text-100)]">Clear</button>
          </div>
          <div className="overflow-x-auto">
            <table className="w-full min-w-[520px] text-left text-xs">
              <thead className="text-[12px] text-[var(--text-300)]">
                <tr>
                  <th className="px-4 py-2 font-medium">Campaign</th>
                  <th className="px-3 py-2 text-right font-medium">Links</th>
                  <th className="px-3 py-2 text-right font-medium">Human clicks</th>
                  <th className="px-3 py-2 text-right font-medium">Sales</th>
                  <th className="px-3 py-2 text-right font-medium">Conv.</th>
                  <th className="px-4 py-2 text-right font-medium">Revenue</th>
                </tr>
              </thead>
              <tbody>
                {compared.map((c) => {
                  const best = (k: (x: Campaign) => number) => compared.every((o) => k(c) >= k(o)) && k(c) > 0;
                  return (
                    <tr key={c.id} className="border-t border-[var(--border-subtle)]">
                      <td className="max-w-[200px] truncate px-4 py-2 font-medium text-[var(--text-100)]">{c.name}</td>
                      <td className="px-3 py-2 text-right tabular-nums">{fmtCount(c.linkCount)}</td>
                      <td className={cn("px-3 py-2 text-right tabular-nums", best((x) => x.humanClicks) && "font-semibold text-[var(--brand)]")}>{fmtCount(c.humanClicks)}</td>
                      <td className={cn("px-3 py-2 text-right tabular-nums", best((x) => x.sales) && "font-semibold text-[var(--brand)]")}>{fmtCount(c.sales)}</td>
                      <td className="px-3 py-2 text-right tabular-nums">{c.humanClicks > 0 ? `${((c.sales / c.humanClicks) * 100).toFixed(1)}%` : "—"}</td>
                      <td className="px-4 py-2 text-right tabular-nums" title={revenueTitle(c)}>{revenueCell(c)}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          {new Set(compared.map((c) => c.currency).filter(Boolean)).size > 1 && (
            <p className="border-t border-[var(--border-subtle)] px-4 py-2 text-[12px] text-[var(--text-300)]">
              These campaigns earn in different currencies, so revenue is not ranked.
            </p>
          )}
        </section>
      )}

      {isLoading ? (
        <div className="overflow-hidden rounded-[var(--r-lg)] border border-[var(--border-subtle)]">
          {Array.from({ length: 5 }).map((_, i) => (
            <div key={i} className="flex h-14 items-center gap-3 border-b border-[var(--border-subtle)] px-4 last:border-0">
              <div className="h-3.5 w-40 rounded bg-[var(--bg-overlay)] shimmer" />
              <div className="ml-auto h-3 w-24 rounded bg-[var(--bg-overlay)] shimmer" />
            </div>
          ))}
        </div>
      ) : isError ? (
        <div className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] px-6 py-12 text-center">
          <p className="text-sm font-semibold text-[var(--text-100)]">Couldn&apos;t load campaigns</p>
          <Button onClick={() => refetch()} className="mt-4 h-8 px-3 text-xs">Retry</Button>
        </div>
      ) : rows.length === 0 ? (
        <div className="flex flex-col items-center rounded-[var(--r-lg)] border border-[var(--border-subtle)] px-6 py-12 text-center">
          <IconSpeakerphone size={22} className="mb-3 text-[var(--text-300)]" aria-hidden="true" />
          <p className="text-sm font-semibold text-[var(--text-100)]">{campaigns?.length ? "No campaigns match" : "No campaigns yet"}</p>
          <p className="mt-1 max-w-xs text-xs text-[var(--text-300)]">
            {campaigns?.length ? "Try another search or status." : "A campaign groups links under shared UTMs so you can measure them together."}
          </p>
          {!campaigns?.length && (
            <NewCampaignModal>
              <Button className="mt-4 h-8 gap-1.5 px-3 text-xs"><IconPlus size={14} /> Create campaign</Button>
            </NewCampaignModal>
          )}
        </div>
      ) : (
        <TooltipProvider delayDuration={300}>
        <div className="overflow-hidden rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] shadow-[0_1px_2px_rgba(0,0,0,0.04)]">
          {/* Column widths here and in each row must stay the same. */}
          <div className="hidden h-10 items-center gap-4 border-b border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-4 text-[11px] font-medium uppercase tracking-[0.06em] text-[var(--text-300)] md:flex">
            <span className="w-4" aria-hidden="true" />
            <span className="flex-1 text-[12px] normal-case tracking-normal text-[var(--text-300)]">
              {rows.length} campaign{rows.length === 1 ? "" : "s"}
            </span>
            <span className="w-14 text-right">Links</span>
            <span className="w-20 text-right">Clicks</span>
            <span className="w-14 text-right">Sales</span>
            <span className="w-24 text-right">Revenue</span>
            <span className="hidden w-32 xl:block">Owner</span>
            <span className="w-[68px]" aria-hidden="true" />
          </div>
          {rows.map(({ c, child }) => {
            const utms = utmSummary(c);
            const schedule = scheduleLabel(c.startDate, c.endDate);
            return (
              <div key={c.id} className="group flex items-center gap-3 border-b border-[var(--border-subtle)] px-4 py-3 transition-colors last:border-0 hover:bg-[var(--bg-overlay)] md:gap-4">
                <Tooltip>
                  <TooltipTrigger asChild>
                    <span className="flex shrink-0">
                      <Checkbox checked={compare.has(c.id)} onCheckedChange={() => toggleCompare(c.id)}
                        aria-label={`Compare ${c.name}`} />
                    </span>
                  </TooltipTrigger>
                  <TooltipContent>Tick 2 to {MAX_COMPARE} campaigns to compare them</TooltipContent>
                </Tooltip>
                <Link href={`/campaigns/${c.id}?days=${days}`} className="min-w-0 flex-1 rounded focus-visible:outline focus-visible:outline-2 focus-visible:outline-[var(--brand)]">
                  {/* Two lines: the name and its status, then its UTMs and dates. */}
                  <div className={cn("flex min-w-0 items-center gap-2", child && "pl-5")}>
                    {child && <IconCornerDownRight size={13} className="shrink-0 text-[var(--text-300)]" aria-label="Inside" />}
                    <span className="truncate text-[14px] font-semibold leading-5 text-[var(--text-100)]">{c.name}</span>
                    <StatusBadge status={c.status} />
                    {c.inactiveBehavior === "fallback" && c.status !== "active" && (
                      <span className="hidden whitespace-nowrap text-[11px] text-[var(--text-300)] sm:inline">→ fallback page</span>
                    )}
                  </div>
                  <div className={cn("mt-0.5 flex min-w-0 items-center gap-1.5 text-[12.5px] text-[var(--text-300)]", child && "pl-5")}>
                    <IconTag size={12} stroke={1.5} className="shrink-0" aria-hidden />
                    <span className="min-w-0 truncate" title={utms ? `UTMs: ${utms}` : undefined}>
                      {utms || "No UTMs set"}
                    </span>
                    {schedule && (
                      <>
                        <span aria-hidden className="shrink-0">·</span>
                        <IconCalendar size={12} stroke={1.5} className="shrink-0" aria-hidden />
                        <span className="shrink-0 whitespace-nowrap">{schedule}</span>
                      </>
                    )}
                  </div>
                  {/* Phone summary: the same numbers as the desktop columns. */}
                  <p className={cn("mt-0.5 truncate text-[12px] text-[var(--text-300)] md:hidden", child && "pl-5")}>
                    {fmtCount(c.linkCount)} links · {fmtCount(c.humanClicks)} clicks · {fmtCount(c.sales)} sales · {revenueCell(c)}
                  </p>
                </Link>
                <span className="hidden w-14 text-right text-[13px] tabular-nums text-[var(--text-200)] md:block">{fmtCount(c.linkCount)}</span>
                <span className="hidden w-20 text-right text-[13px] font-semibold tabular-nums text-[var(--text-100)] md:block">{fmtCount(c.humanClicks)}</span>
                <span className="hidden w-14 text-right text-[13px] tabular-nums text-[var(--text-200)] md:block">{fmtCount(c.sales)}</span>
                <span className="hidden w-24 truncate text-right text-[13px] tabular-nums text-[var(--text-200)] md:block" title={revenueTitle(c)}>{revenueCell(c)}</span>
                <span className="hidden w-32 min-w-0 items-center gap-2 xl:flex">
                  {c.ownerName ? (
                    <>
                      <span aria-hidden className="flex h-6 w-6 shrink-0 items-center justify-center rounded-full border border-[var(--border-subtle)] bg-[var(--bg-overlay)] text-[11px] font-semibold uppercase text-[var(--text-200)]">
                        {c.ownerName.trim().charAt(0)}
                      </span>
                      <span className="truncate text-[12px] text-[var(--text-300)]">{c.ownerName}</span>
                    </>
                  ) : (
                    <span className="text-[12px] text-[var(--text-300)]">—</span>
                  )}
                </span>
                <div className="flex w-8 shrink-0 items-center justify-end gap-0.5 md:w-[68px]">
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <button type="button" aria-label={`Analytics for ${c.name}`}
                        onClick={() => router.push(`/campaigns/${c.id}?tab=analytics&days=${days}`)}
                        className="hidden h-8 w-8 items-center justify-center rounded-[var(--r-sm)] border border-transparent text-[var(--text-300)] transition-colors hover:border-[var(--border-subtle)] hover:bg-[var(--bg-elevated)] hover:text-[var(--text-100)] md:flex">
                        <IconChartBar size={15} stroke={1.5} />
                      </button>
                    </TooltipTrigger>
                    <TooltipContent>Analytics</TooltipContent>
                  </Tooltip>
                  <DropdownMenu>
                    <DropdownMenuTrigger asChild>
                      <button aria-label={`Actions for ${c.name}`}
                        className="flex h-8 w-8 shrink-0 items-center justify-center rounded-[var(--r-sm)] border border-transparent text-[var(--text-300)] hover:border-[var(--border-subtle)] hover:bg-[var(--bg-elevated)] hover:text-[var(--text-100)]">
                        <IconDots size={15} />
                      </button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end" className="w-52">
                      <DropdownMenuItem className="gap-2 text-[12px]" onSelect={() => router.push(`/campaigns/${c.id}?tab=analytics&days=${days}`)}>
                        <IconChartBar size={14} /> Analytics
                      </DropdownMenuItem>
                      {c.status === "active" && (
                        <DropdownMenuItem className="gap-2 text-[12px]" onSelect={() => setStatus.mutate({ id: c.id, status: "paused" })}>
                          <IconPlayerPause size={14} /> Pause
                        </DropdownMenuItem>
                      )}
                      {c.status !== "active" && (
                        // Past its end date, the server refuses to restart it until the
                        // date moves (the status worker would end it again), so this
                        // opens the campaign's edit form, set to Active, at the dates.
                        endedForGood(c) ? (
                          <DropdownMenuItem className="gap-2 text-[12px]" onSelect={() => router.push(`/campaigns/${c.id}?days=${days}&edit=resume`)}>
                            <IconCalendar size={14} /> Change the end date to resume
                          </DropdownMenuItem>
                        ) : (
                          <DropdownMenuItem className="gap-2 text-[12px]" onSelect={() => setStatus.mutate({ id: c.id, status: "active" })}>
                            <IconPlayerPlay size={14} /> {c.status === "scheduled" ? "Start now" : "Resume"}
                          </DropdownMenuItem>
                        )
                      )}
                      <DropdownMenuSeparator />
                      <DropdownMenuItem className="gap-2 text-[12px] text-[var(--danger)]" onSelect={() => setToDelete(c)}>
                        <IconTrash size={14} /> Delete
                      </DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                </div>
              </div>
            );
          })}
        </div>
        </TooltipProvider>
      )}

      {compare.size === 1 && (
        <p className="text-center text-xs text-[var(--text-300)]">Select one more campaign to compare.</p>
      )}

      <ConfirmationDialog
        open={!!toDelete}
        onOpenChange={(o) => { if (!o) setToDelete(null); }}
        title="Delete campaign"
        description={toDelete ? `Delete "${toDelete.name}"? Its ${toDelete.linkCount} link${toDelete.linkCount === 1 ? "" : "s"} stay in your workspace and keep working. Campaigns inside it move to the top level.` : ""}
        confirmLabel="Delete"
        variant="destructive"
        onConfirm={() => { if (toDelete) del.mutate(toDelete.id); }}
      />
      <UTMRulesDialog open={rulesOpen} onOpenChange={setRulesOpen} workspaceId={workspaceId} />
    </div>
  );
}
