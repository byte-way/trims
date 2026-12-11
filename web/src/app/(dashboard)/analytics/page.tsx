"use client";

import { useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { motion, AnimatePresence } from "framer-motion";
import {
  IconActivity,
  IconBolt,
  IconBrain,
  IconChartArea,
  IconCheck,
  IconChevronDown,
  IconClick,
  IconClipboardList,
  IconDeviceMobile,
  IconDownload,
  IconLink,
  IconLoader2,
  IconLock,
  IconRobot,
  IconPercentage,
  // IconShield went with BotQualityStrip to traffic-quality-strip.tsx.
  IconSearch,
  IconSparkles,
  IconTarget,
  IconTrendingUp,
  IconUsers,
  IconWorld,
} from "@tabler/icons-react";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Skeleton } from "@/components/ui/skeleton";
import {
  AnalyticsFilterBar,
  type AnalyticsFilters,
} from "@/components/analytics/filter-bar";
import { CountryFlag } from "@/components/analytics/country-flag";
import { useAppStore } from "@/lib/store";
import { api, queryKeys } from "@/lib/api";
import { mergeByLabel } from "@/lib/breakdown-merge";
import {
  ChartCard,
  ClickVolumeChart,
  type ClickPoint,
  BreakdownList,
  BreakdownListSkeleton,
  type BreakdownItem,
  GeoMap,
  type GeoCountry,
  HourlyHeatmap,
  DonutStat,
  ConversionJourney,
  StatCard,
  StatCardSkeleton,
  RangeTabs,
  type RangeKey,
  RealtimeStrip,
  ReferrerIcon,
  getReferrerLabel,
  CHART_COLORS,
  MLInsights,
  LiveClickStream,
  RetentionCurve,
  DarkSocialCard,
  PerformanceCard,
  CohortHeatmap,
  ForecastCard,
  AlertsPanel,
  resolveCountryCode,
  InsightPills,
  // Moved out of this file so bio analytics can render the identical tab strip and
  // legend rather than growing its own near-copies.
  PageTab,
  ChartLegend,
} from "@/components/analytics/viz";
import { useRealtimeMount } from "@/components/analytics/viz/use-realtime-mount";
import { RawClickLog } from "@/components/analytics/raw-click-log";
import { TrafficQualityStrip } from "@/components/analytics/traffic-quality-strip";
import { UpgradeGate } from "@/components/shared/upgrade-gate";
import { useFeatureAccess, usePlanFeatures } from "@/lib/hooks/use-plan-features";
import { useAnalyticsExport } from "@/components/analytics/use-analytics-export";
import { useUpgrade } from "@/components/billing/premium-lock";
import { currentPlanLabel } from "@/lib/feature-min-plan";
import { cn } from "@/lib/utils";

function pctChange(curr?: number, prev?: number): number | undefined {
  if (curr === undefined || prev === undefined || prev === 0) return undefined;
  return Number((((curr - prev) / prev) * 100).toFixed(1));
}

function hostnameOf(url?: string | null): string | undefined {
  if (!url) return undefined;
  try {
    return new URL(url.startsWith("http") ? url : `https://${url}`).hostname.replace(
      /^www\./,
      "",
    );
  } catch {
    return url.length > 32 ? `${url.slice(0, 32)}…` : url;
  }
}

function tailSparkline(
  daily: { clicks: number; unique_visitors: number }[] | undefined,
  key: "clicks" | "unique_visitors",
  points = 14,
): number[] {
  if (!daily?.length) return [];
  return daily.slice(-points).map((d) => d[key] ?? 0);
}

/** Days the backend's parseDays maps each range to (null = unknown/custom). */
function rangeToDays(range: string): number | null {
  switch (range) {
    case "today":
      return 1;
    case "7d":
      return 7;
    case "30d":
      return 30;
    case "90d":
      return 90;
    case "12m":
      return 365;
    default:
      return null;
  }
}

/** Server-side cap on /api/analytics/recent-clicks. */
const RECENT_CLICKS_LIMIT = 100;

const DEFAULT_FILTERS: AnalyticsFilters = {
  dateRange: "30d",
  domains: [],
  campaigns: [],
  tags: [],
  countries: [],
  devices: [],
  referrerType: [],
};

export default function AnalyticsPage() {
  const [filters, setFilters] = useState<AnalyticsFilters>(DEFAULT_FILTERS);
  const [tab, setTab] = useState("traffic");
  const [drilldownCountry, setDrilldownCountry] = useState<GeoCountry | null>(null);
  const [showBots, setShowBots] = useState(false);
  const [selectedAlias, setSelectedAlias] = useState<string | null>(null);

  // Anchor sits right after the sticky tab strip; we scroll to it on tab
  // change so the new tab's first chart lands just below the strip instead
  // of leaving the user stranded mid-page with their previous scroll position.
  const tabAnchorRef = useRef<HTMLDivElement>(null);
  const handleTabChange = (next: string) => {
    setTab(next);
    // requestAnimationFrame so the new content has measured before we scroll.
    requestAnimationFrame(() => {
      tabAnchorRef.current?.scrollIntoView({ behavior: "smooth", block: "start" });
    });
  };

  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id ?? "";

  // Mount the realtime websocket for the workspace.
  useRealtimeMount(workspaceId || null);

  // Conversions + Insights are gated behind advanced_analytics server-side
  // (see analyticsRouter's advancedRoutes in the Go backend: ml, forecast,
  // cohorts, funnels, retention, dark-social, performance, alerts).
  //
  // "Should we render the lock?" and "should we fire the request?" must come
  // from the same value. Answered separately, they can disagree (billing still
  // in flight, no active workspace yet), and the tab would render unlocked with
  // every query disabled: a screen of "no data yet" cards with no lock and no
  // upgrade CTA, which reads as a broken page rather than a gated one.
  //
  // useFeatureAccess is tri-state, so UpgradeGate can show a placeholder while
  // entitlements load and the lock only once access is denied.
  const advancedAccess = useFeatureAccess("advanced_analytics");
  const canFetchAdvanced = advancedAccess === "granted";
  const { busy: exportBusy, locked: exportLocked, exportAnalytics } = useAnalyticsExport();
  const openUpgrade = useUpgrade();
  const { plan } = usePlanFeatures();

  // Core summary
  const { data: analytics, isLoading } = useQuery({
    queryKey: queryKeys.analytics.summary(filters.dateRange, {
      workspaceId,
      domains: filters.domains,
      campaigns: filters.campaigns,
      tags: filters.tags,
      countries: filters.countries,
      devices: filters.devices,
      referrerType: filters.referrerType,
    }),
    queryFn: () =>
      api.analytics.summary(filters.dateRange, {
        workspaceId,
        domains: filters.domains,
        campaigns: filters.campaigns,
        tags: filters.tags,
        countries: filters.countries,
        devices: filters.devices,
        referrerType: filters.referrerType,
      }),
    enabled: !!workspaceId,
  });

  const { data: topLinks = [], isLoading: topLinksLoading } = useQuery({
    queryKey: queryKeys.analytics.topLinks(workspaceId, filters.dateRange, 10),
    queryFn: () =>
      api.analytics.topLinks({
        period: filters.dateRange,
        limit: 10,
        workspaceId,
      }),
    enabled: !!workspaceId,
  });

  // Full link list for the Insights tab link picker (so every link is
  // selectable, not just the top 10 by traffic). Only loaded on the
  // Insights tab to avoid an extra request elsewhere.
  const { data: allLinksData } = useQuery({
    queryKey: ["links", "for-insights", workspaceId],
    queryFn: () => api.links.list({ workspaceId, limit: 1000 }),
    enabled: !!workspaceId && tab === "insights",
    staleTime: 60_000,
  });
  const allLinks = useMemo(
    () =>
      (allLinksData?.links ?? []).map((l) => ({
        alias: l.shortCode,
        originalUrl: l.originalUrl,
        clicks: l.clickCount,
      })),
    [allLinksData],
  );

  const { data: cityData = [], isLoading: citiesLoading } = useQuery({
    queryKey: queryKeys.analytics.cities(
      workspaceId,
      drilldownCountry?.name ?? "",
      filters.dateRange,
    ),
    queryFn: () =>
      api.analytics.cities({
        workspaceId,
        country: drilldownCountry?.name ?? "",
        period: filters.dateRange,
      }),
    // Not gated on a selected country. The endpoint treats `country` as optional
    // and returns the top cities worldwide when it is omitted, which is what the
    // "Top cities" panel needs in its default state.
    //
    // /api/analytics/geographic/cities is an advanced route server-side, so free
    // users would only get a 403 here.
    enabled: !!workspaceId && canFetchAdvanced,
  });

  const { data: domainsData } = useQuery({
    queryKey: queryKeys.domains.list(workspaceId),
    queryFn: () => api.domains.list(workspaceId),
    enabled: !!workspaceId,
    staleTime: 5 * 60 * 1000,
  });
  const { data: campaignsData } = useQuery({
    queryKey: queryKeys.campaigns.list(workspaceId),
    queryFn: () => api.campaigns.list(workspaceId),
    enabled: !!workspaceId,
  });
  const { data: tagsData } = useQuery({
    queryKey: queryKeys.tags.list(workspaceId),
    queryFn: () => api.tags.list(workspaceId),
    enabled: !!workspaceId,
  });

  // Tab-specific lazy queries
  // Live click feed, only when viewing the Live tab.
  // The backend caps recent-clicks at 100 and falls back to 20 for
  // anything larger, so ask for exactly the cap.
  const { data: recentClicksData, isLoading: recentClicksLoading } = useQuery({
    queryKey: queryKeys.analytics.recentClicks(workspaceId, filters.dateRange, RECENT_CLICKS_LIMIT),
    queryFn: () =>
      api.analytics.recentClicks({
        workspaceId,
        period: filters.dateRange,
        limit: RECENT_CLICKS_LIMIT,
      }),
    enabled: !!workspaceId && (tab === "live" || tab === "log"),
    refetchInterval: tab === "live" ? 15_000 : false,
  });
  const recentClicks = recentClicksData?.clicks ?? [];

  // Funnel + retention + cohorts: Conversions tab.
  const { data: funnelSteps = [], isLoading: funnelLoading } = useQuery({
    queryKey: queryKeys.analytics.funnels(workspaceId, filters.dateRange),
    queryFn: () =>
      api.analytics.funnels({
        workspaceId,
        period: filters.dateRange,
      }),
    enabled: !!workspaceId && tab === "conversions" && canFetchAdvanced,
  });

  const { data: retentionData, isLoading: retentionLoading } = useQuery({
    queryKey: queryKeys.analytics.retention(workspaceId, filters.dateRange),
    queryFn: () =>
      api.analytics.retention({
        workspaceId,
        period: filters.dateRange,
      }),
    enabled: !!workspaceId && tab === "conversions" && canFetchAdvanced,
  });

  const { data: cohortsData = [], isLoading: cohortsLoading } = useQuery({
    queryKey: queryKeys.analytics.cohorts(workspaceId, filters.dateRange),
    queryFn: () =>
      api.analytics.cohorts({
        workspaceId,
        period: filters.dateRange,
      }),
    enabled: !!workspaceId && tab === "conversions" && canFetchAdvanced,
  });

  // ML insights: the Insights tab is per-link (ML, dark social, performance,
  // forecast, alerts are all computed per short code). Default to the top link
  // but let the user switch to any of their links via the selector.
  const focusAlias = selectedAlias ?? topLinks[0]?.alias;
  // Whether the user explicitly picked a link (vs. the auto-selected top link).
  const isUserSelected = selectedAlias != null && selectedAlias !== topLinks[0]?.alias;

  const embeddedML = useMemo(() => {
    const raw = analytics?.raw as { ml_insights?: Record<string, unknown> } | undefined;
    return raw?.ml_insights ?? null;
  }, [analytics?.raw]);

  const { data: mlInsights, isLoading: mlLoading } = useQuery({
    queryKey: queryKeys.analytics.ml(focusAlias ?? "", workspaceId),
    queryFn: () =>
      api.analytics.ml(focusAlias ?? "", { workspaceId }),
    // Use the per-link endpoint when a focus alias exists and either the user
    // picked a specific link or there's no embedded workspace-level ML.
    enabled: !!workspaceId && !!focusAlias && tab === "insights" && canFetchAdvanced && (isUserSelected || !embeddedML),
  });

  // Use embedded ML data only when showing the default top link; a user-picked
  // link always uses its own per-link ML fetch.
  const resolvedML = isUserSelected ? (mlInsights ?? null) : (embeddedML ?? mlInsights ?? null);
  const mlIsLoading = isUserSelected ? mlLoading : (!embeddedML && mlLoading);

  // Dark social + performance: Insights tab, focused on top link.
  const { data: darkSocial, isLoading: darkSocialLoading } = useQuery({
    queryKey: queryKeys.analytics.darkSocial(focusAlias ?? "", filters.dateRange, workspaceId),
    queryFn: () =>
      api.analytics.darkSocial(focusAlias ?? "", {
        period: filters.dateRange,
        workspaceId,
      }),
    enabled: !!workspaceId && !!focusAlias && tab === "insights" && canFetchAdvanced,
  });

  const { data: performance, isLoading: performanceLoading } = useQuery({
    queryKey: queryKeys.analytics.performance(focusAlias ?? "", workspaceId),
    queryFn: () =>
      api.analytics.performance(focusAlias ?? "", { workspaceId }),
    enabled: !!workspaceId && !!focusAlias && tab === "insights" && canFetchAdvanced,
  });

  const { data: forecast, isLoading: forecastLoading } = useQuery({
    queryKey: queryKeys.analytics.forecast(focusAlias ?? "", 7, workspaceId),
    queryFn: () =>
      api.analytics.forecast(focusAlias ?? "", { days: 7, workspaceId }),
    enabled: !!workspaceId && !!focusAlias && tab === "insights" && canFetchAdvanced,
  });

  const { data: alerts, isLoading: alertsLoading, refetch: refetchAlerts } = useQuery({
    queryKey: queryKeys.analytics.alerts(focusAlias ?? ""),
    queryFn: () => api.analytics.alerts(focusAlias ?? ""),
    enabled: !!focusAlias && tab === "insights" && canFetchAdvanced,
    refetchInterval: 60_000,
  });

  const handleMarkAlertRead = async (id: string) => {
    try {
      await api.analytics.markAlertRead(id);
      refetchAlerts();
    } catch {
      // ignore
    }
  };

  // Derived data
  const hasDailyBots = useMemo(
    () =>
      (analytics?.daily ?? []).some((d) => {
        const row = d as typeof d & { bots?: unknown; bot_clicks?: unknown };
        return typeof row.bots === "number" || typeof row.bot_clicks === "number";
      }),
    [analytics?.daily],
  );

  const chartData: ClickPoint[] = useMemo(() => {
    const daily = analytics?.daily ?? [];
    if (!daily.length) return [];
    // Only plot bots when the response carries real per-day bot counts. The
    // summary's daily rows are (date, clicks, unique) today, so the series is
    // hidden and bot share is shown as a KPI instead of a line scaled from the
    // period average.
    return daily.map((d) => {
      const realBots = (d as typeof d & { bots?: number; bot_clicks?: number }).bots
        ?? (d as typeof d & { bot_clicks?: number }).bot_clicks;
      return {
        date: d.date,
        clicks: d.clicks,
        unique: d.unique_visitors,
        bots: showBots && hasDailyBots && typeof realBots === "number" ? realBots : undefined,
      };
    });
  }, [analytics?.daily, showBots, hasDailyBots]);

  const geoData: GeoCountry[] = useMemo(
    () =>
      (analytics?.countries ?? []).map((c) => ({
        name: c.country,
        code: resolveCountryCode(c.country_code || c.country),
        clicks: c.clicks,
        percentage: c.pct,
      })),
    [analytics?.countries],
  );

  // Plain numeric history for forecast / decay charts.
  const dailyHistory = useMemo(
    () => (analytics?.daily ?? []).map((d) => d.clicks ?? 0),
    [analytics?.daily],
  );

  const totalClicks = analytics?.totalClicks ?? 0;
  const uniqueVisitors = analytics?.uniqueVisitors ?? 0;
  const ctr = totalClicks > 0 ? (uniqueVisitors / totalClicks) * 100 : 0;
  const prevCtr =
    (analytics?.prevPeriod?.totalClicks ?? 0) > 0
      ? ((analytics?.prevPeriod?.uniqueVisitors ?? 0) /
          (analytics?.prevPeriod?.totalClicks ?? 1)) *
        100
      : 0;

  const totalDelta = pctChange(totalClicks, analytics?.prevPeriod?.totalClicks);
  const uniqueDelta = pctChange(
    uniqueVisitors,
    analytics?.prevPeriod?.uniqueVisitors,
  );
  const ctrDelta = pctChange(ctr, prevCtr);
  // No "Active links" delta: the backend reports prev_period.active_links as the
  // current link count, so the change was always 0%.

  // Plan retention clamp: the backend shortens the window to the plan's
  // retention and reports the window it used in period_days.
  const requestedDays = rangeToDays(filters.dateRange);
  const servedDays = analytics?.periodDays ?? 0;
  // activeLinks > 0: the no-links response hardcodes period_days to 30.
  // Prefer the backend's history_limited flag; derive only when it is absent.
  const historyLimited =
    typeof analytics?.historyLimited === "boolean"
      ? analytics.historyLimited
      : !!analytics &&
        (analytics.activeLinks ?? 0) > 0 &&
        requestedDays !== null &&
        servedDays > 0 &&
        servedDays < requestedDays;
  // Free plans get top-5 breakdowns and no `secondary` block (UTM, social...).
  const breakdownsTrimmed = advancedAccess === "denied";

  // Merged by label: the label is derived here, after the backend has grouped, so any
  // two rows that resolve to one host must be summed rather than shown twice with the
  // source's share split between them. See lib/breakdown-merge.ts.
  const referrerItems: BreakdownItem[] = mergeByLabel(
    (analytics?.referrers ?? []).map((r) => ({
      id: r.referrer || "direct",
      label: getReferrerLabel(r.referrer || "(direct)"),
      icon: <ReferrerIcon referrer={r.referrer} size={16} />,
      value: r.clicks,
      href:
        r.referrer && r.referrer !== "Direct" && r.referrer !== "(direct)"
          ? r.referrer.startsWith("http")
            ? r.referrer
            : `https://${r.referrer}`
          : undefined,
    })),
  );

  const utmItems: BreakdownItem[] = (analytics?.secondary?.utm_sources ?? []).map(
    (u) => ({
      id: (u.source || u.name || u.label) ?? "(none)",
      label: u.source || u.name || u.label || "Unknown",
      icon: <ReferrerIcon referrer={u.source ?? "(none)"} size={16} />,
      value: u.clicks ?? u.count ?? 0,
    }),
  );

  const utmMediumItems: BreakdownItem[] = (
    analytics?.secondary?.utm_mediums ?? []
  ).map((u) => ({
    id: (u.medium || u.name || u.label) ?? "(none)",
    label: u.medium || u.name || u.label || "Unknown",
    value: u.clicks ?? u.count ?? 0,
  }));

  const socialItems: BreakdownItem[] = (
    analytics?.secondary?.social_referrers ?? []
  ).map((s) => ({
    id: s.source || s.name || s.label || "(other)",
    label: s.source || s.name || s.label || "Other",
    icon: <ReferrerIcon referrer={s.source} size={16} />,
    value: s.clicks ?? s.count ?? 0,
  }));

  const searchItems: BreakdownItem[] = (
    analytics?.secondary?.search_referrers ?? []
  ).map((s) => ({
    id: s.source || s.name || s.label || "(other)",
    label: s.source || s.name || s.label || "Other",
    icon: <ReferrerIcon referrer={s.source} size={16} />,
    value: s.clicks ?? s.count ?? 0,
  }));

  const countryItems: BreakdownItem[] = geoData.map((c) => ({
    id: c.code,
    label: c.name,
    icon: <CountryFlag code={c.code} name={c.name} />,
    value: c.clicks,
    onClick: () => setDrilldownCountry(c),
  }));

  const topLinkItems: BreakdownItem[] = topLinks.map((l) => ({
    id: l.alias,
    label: `/${l.alias}`,
    secondary: hostnameOf(l.originalUrl),
    icon: (
      <span
        className="flex h-4 w-4 shrink-0 items-center justify-center rounded-[3px] bg-violet-500/15 font-mono text-[11px] font-bold text-[var(--accent)]"
        aria-hidden
      >
        /
      </span>
    ),
    value: l.clicks,
    href: `/analytics/${l.alias}`,
  }));

  // `||`, not `??`. `??` only falls back on null/undefined, so an empty-string
  // language rendered as an empty label: the live Languages panel drew its largest
  // bar, 57.9%, with no name against it. The backend now groups '' under "Unknown"
  // too; this keeps the panel readable against any older cached payload.
  const langItems: BreakdownItem[] = (analytics?.secondary?.languages ?? []).map(
    (l) => ({
      id: l.language || l.label || l.name || "unknown",
      label: (l.language || l.label || l.name || "Unknown").toUpperCase(),
      value: l.clicks ?? l.count ?? 0,
    }),
  );

  const humanClicks =
    analytics?.humanClicks ?? Math.max(totalClicks - (analytics?.botClicks ?? 0), 0);
  const botClicks = analytics?.botClicks ?? 0;
  const botPct =
    analytics?.botPercentage ??
    (totalClicks > 0 ? (botClicks / totalClicks) * 100 : 0);

  // Map backend funnel steps (Human -> Sessions -> Returners -> Conversions) onto
  // the FunnelChart shape. Only shows real data from the /api/analytics/funnels endpoint.
  const funnelStages = useMemo(() => {
    if (funnelSteps.length > 0) {
      return funnelSteps.map((s) => ({ name: s.name, value: s.value }));
    }
    return [];
  }, [funnelSteps]);

  // Export the whole filtered scope. A single link is only exported when the
  // user has explicitly focused one on the Insights tab.
  const exportAlias = tab === "insights" && selectedAlias ? selectedAlias : undefined;
  const handleExport = () => {
    if (!workspaceId) return;
    void exportAnalytics({
      alias: exportAlias,
      period: filters.dateRange,
      format: "csv",
      workspaceId,
      domains: filters.domains,
      campaigns: filters.campaigns,
      tags: filters.tags,
      countries: filters.countries,
      devices: filters.devices,
      referrerType: filters.referrerType,
    });
  };

  return (
    <motion.div
      initial={{ opacity: 0, y: 4 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.2 }}
      className="mx-auto max-w-[1280px] space-y-5"
    >
      {/* Header */}
      <header className="flex flex-col gap-3 md:flex-row md:items-end md:justify-between">
        <div className="min-w-0">
          <div className="hidden md:flex items-baseline gap-2 flex-wrap">
            <h1 className="text-2xl font-bold tracking-tight text-[var(--text-100)]">
              Analytics
            </h1>
            {activeWorkspace?.name && (
              <span className="hidden sm:inline font-mono text-[12px] text-[var(--text-400)] truncate max-w-[160px] md:max-w-none">
                · {activeWorkspace.name}
              </span>
            )}
          </div>
          <p className="hidden md:block mt-1 text-sm text-[var(--text-300)]">
            Performance across every link in this workspace.
          </p>
        </div>
        {/* Range tabs full row on mobile + small Export icon button.  Desktop: inline as before. */}
        <div className="flex items-center gap-2 md:shrink-0">
          <div className="flex-1 md:flex-initial overflow-x-auto -mx-1 px-1 md:overflow-visible md:mx-0 md:px-0 scrollbar-thin">
            <RangeTabs
              value={filters.dateRange as RangeKey}
              onChange={(v) => setFilters({ ...filters, dateRange: v })}
              className="shrink-0"
            />
          </div>
          <button
            type="button"
            onClick={handleExport}
            disabled={!!exportBusy}
            aria-label={exportLocked ? "Export CSV (upgrade required)" : "Export CSV"}
            title={
              exportLocked
                ? "Export is a paid feature: upgrade to unlock"
                : exportAlias
                  ? `Export /${exportAlias}`
                  : "Export all links with the current filters"
            }
            className="inline-flex h-7 items-center gap-1 rounded-md border border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)] px-2 font-mono text-[11px] uppercase tracking-wider text-[var(--text-300)] transition-colors hover:border-[var(--border-default)] hover:text-[var(--text-100)] shrink-0 whitespace-nowrap disabled:opacity-50"
          >
            {exportBusy ? (
              <IconLoader2 size={11} className="animate-spin" />
            ) : exportLocked ? (
              <IconLock size={11} />
            ) : (
              <IconDownload size={11} />
            )}
            <span className="hidden sm:inline">Export CSV</span>
          </button>
        </div>
      </header>

      {historyLimited && (
        <div className="flex flex-col gap-2 rounded-[10px] border border-amber-500/25 bg-amber-500/[0.06] px-4 py-2.5 sm:flex-row sm:items-center sm:justify-between">
          <p className="text-[12px] text-[var(--text-200)]">
            {currentPlanLabel(plan)} plan shows the last {servedDays} days: upgrade for full history.
          </p>
          <button
            type="button"
            onClick={() => openUpgrade({ feature: "advanced_analytics" })}
            className="inline-flex h-7 shrink-0 items-center gap-1 self-start rounded-[6px] border border-amber-500/30 bg-transparent px-2 font-mono text-[11px] uppercase tracking-wider text-[var(--warning)] transition-colors hover:bg-amber-500/10 sm:self-auto"
          >
            <IconSparkles size={11} /> Upgrade
          </button>
        </div>
      )}

      {/* Realtime strip, only show when connected and has events */}
      {/* Removed: was showing "OFFLINE 0 active" which is unnecessary noise */}

      {/* Filter bar */}
      <AnalyticsFilterBar
        filters={filters}
        onFiltersChange={setFilters}
        options={{
          domains: domainsData?.map((d) => d.domain) || [],
          campaigns: campaignsData?.map((c) => c.name) || [],
          tags: tagsData?.map((t) => t.name) || [],
          countries: geoData.map((c) => c.name) || [],
        }}
      />

      {/* KPI grid */}
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        {isLoading ? (
          [0, 1, 2, 3].map((i) => <StatCardSkeleton key={i} index={i} />)
        ) : (
          <>
            <StatCard
              label="Total clicks"
              value={totalClicks}
              delta={totalDelta}
              sparkline={tailSparkline(analytics?.daily, "clicks")}
              icon={IconClick}
              accent="var(--brand)"
              format="compact"
              index={0}
            />
            <StatCard
              label="Unique visitors"
              value={uniqueVisitors}
              delta={uniqueDelta}
              sparkline={tailSparkline(analytics?.daily, "unique_visitors")}
              icon={IconUsers}
              accent="var(--brand)"
              format="compact"
              index={1}
            />
            <StatCard
              label="Unique rate"
              hint="Unique visitors ÷ total clicks. 100% means every click came from a different visitor."
              value={ctr}
              delta={ctrDelta}
              icon={IconTarget}
              accent="var(--brand)"
              format="percent"
              index={2}
            />
            <StatCard
              label="Active links"
              value={analytics?.activeLinks ?? 0}
              icon={IconLink}
              accent="var(--brand)"
              format="number"
              index={3}
            />
          </>
        )}
      </div>

      {/* Insight pills: contextual auto-generated highlights */}
      {!isLoading && analytics && (
        <InsightPills
          analytics={analytics}
          topCountry={geoData[0]?.name}
        />
      )}

      {/* Tabs */}
      <Tabs value={tab} onValueChange={handleTabChange}>
        <TabsList className="sticky top-0 z-20 bg-[rgba(var(--bg-base-rgb),0.85)] backdrop-blur-md p-0 h-auto border-b border-[var(--border-subtle)] rounded-none w-full justify-start gap-0 overflow-x-auto -mx-1 px-1">
          <PageTab value="traffic" icon={IconChartArea}>Traffic</PageTab>
          <PageTab value="geo" icon={IconWorld}>Geography</PageTab>
          <PageTab value="devices" icon={IconDeviceMobile}>Devices</PageTab>
          <PageTab value="referrers" icon={IconTrendingUp}>Referrers</PageTab>
          <PageTab value="insights" icon={IconBrain}>Insights</PageTab>
          <PageTab value="live" icon={IconBolt}>Live</PageTab>
          <PageTab value="log" icon={IconClipboardList}>Click log</PageTab>
        </TabsList>

        {/* Scroll anchor: when a tab changes we land the viewport here so the
            new content's first chart sits right under the sticky tab strip. */}
        <div ref={tabAnchorRef} aria-hidden className="scroll-mt-12" />

        {/* Traffic tab */}
        <TabsContent value="traffic" className="mt-4 space-y-4">
          <div className="grid gap-4 lg:grid-cols-2">
          <ChartCard
            title="Click volume"
            subtitle="Total vs unique over the selected period"
            action={
              hasDailyBots ? (
                <div className="flex items-center gap-1.5">
                  <SeriesToggle
                    active={showBots}
                    color="#F87171"
                    label="Bots"
                    onClick={() => setShowBots((s) => !s)}
                  />
                </div>
              ) : !isLoading && totalClicks > 0 ? (
                // No per-day bot counts in the response: show the period share
                // as a figure rather than drawing an invented daily line.
                <span
                  className="inline-flex h-6 items-center gap-1 rounded-[6px] border border-[var(--border-subtle)] px-2 font-mono text-[11px] uppercase tracking-wider text-[var(--text-300)]"
                  title="Share of clicks filtered as bots in this period"
                >
                  <IconRobot size={11} />
                  Bots {botPct.toFixed(1)}%
                </span>
              ) : null
            }
          >
            <AnimatePresence mode="wait">
              <motion.div
                key={`${filters.dateRange}-${showBots}`}
                initial={{ opacity: 0 }}
                animate={{ opacity: 1 }}
                transition={{ duration: 0.2 }}
                className="relative"
              >
                {isLoading ? (
                  <Skeleton className="h-[240px] w-full" />
                ) : (
                  <ClickVolumeChart
                    data={chartData}
                    range={filters.dateRange}
                    showUnique
                    showBots={showBots && hasDailyBots}
                  />
                )}
                {!isLoading && (
                  <ChartLegend
                    series={[
                      { color: "var(--chart-primary)", label: "Total clicks" },
                      { color: CHART_COLORS.secondary, label: "Unique visitors" },
                      ...(showBots && hasDailyBots
                        ? [{ color: CHART_COLORS.danger, label: "Bots", dashed: true }]
                        : []),
                    ]}
                  />
                )}
              </motion.div>
            </AnimatePresence>
          </ChartCard>

          <ChartCard title="Top sources" subtitle="Where your clicks come from">
            {isLoading ? (
              <BreakdownListSkeleton rows={7} />
            ) : (
              <BreakdownList
                items={referrerItems}
                limit={7}
                searchable
                searchPlaceholder="Search sources…"
                emptyState="No referrer data yet"
              />
            )}
          </ChartCard>
          </div>

          {!isLoading && totalClicks > 0 && (
            <TrafficQualityStrip
              human={humanClicks}
              bots={botClicks}
              // The authoritative detection count, from the bot_detected column added in
              // migration 074. is_bot means "was filtered", not "is a bot".
              botsDetected={analytics?.botsDetected}
              // The detected share. Distinct from botPct below, which is the filtered
              // share; the two must not be mixed up, or the panel contradicts itself.
              botDetectedPct={analytics?.botsDetectedPercentage}
              // Kept as a fallback: rows older than 074 only have detection where its
              // backfill could recover it from these device labels, and a frontend deployed
              // ahead of the backend would otherwise go back to reporting 100% human.
              devices={analytics?.devices}
              vpn={analytics?.vpnClicks ?? 0}
              vpnPct={analytics?.vpnPercentage ?? 0}
              vpnEnabled={analytics?.vpnDetectionEnabled ?? false}
              vpnCoverage={analytics?.vpnCoverage ?? 0}
              botPct={botPct}
            />
          )}

          <div className="grid gap-4 lg:grid-cols-[2fr_1fr]">
            <ChartCard
              title="When do your links get clicked?"
              subtitle="Hourly traffic pattern across the week"
              badge={
                <span className="rounded-full border border-violet-500/30 bg-violet-500/10 px-1.5 py-px font-mono text-[11px] font-medium uppercase tracking-wider text-[var(--accent)]">
                  Clicks
                </span>
              }
            >
              {isLoading ? (
                <Skeleton className="h-[240px] w-full" />
              ) : (
                <HourlyHeatmap data={analytics?.hourlyDistribution} />
              )}
            </ChartCard>

            <ChartCard title="Top links" subtitle={`${topLinks.length} active`}>
              {topLinksLoading ? (
                <BreakdownListSkeleton rows={6} />
              ) : (
                <BreakdownList
                  items={topLinkItems}
                  limit={7}
                  emptyState="No clicks yet"
                />
              )}
            </ChartCard>
          </div>
        </TabsContent>

        {/* Geo tab */}
        <TabsContent value="geo" className="mt-4 space-y-4">
          <div className="grid gap-4 lg:grid-cols-[2fr_1fr]">
          <ChartCard
            title="Global reach"
            subtitle="Click distribution by country: click any country to drill down"
            action={
              <span className="inline-flex items-center gap-1.5 font-mono text-[12px] tabular-nums text-[var(--text-200)]">
                <IconWorld size={11} className="text-[var(--accent)]/70" />
                {geoData.length} active region{geoData.length !== 1 ? "s" : ""}
              </span>
            }
            flush
          >
            {isLoading ? (
              <Skeleton className="h-[380px] w-full" />
            ) : (
              <div className="px-2 pb-2">
                <GeoMap
                  data={geoData}
                  height={380}
                  onCountryClick={(c) => setDrilldownCountry(c)}
                />
              </div>
            )}
          </ChartCard>

            <ChartCard title="Top countries" subtitle="Click any row to drill down">
              {isLoading ? (
                <BreakdownListSkeleton rows={8} />
              ) : (
                <BreakdownList
                  items={countryItems}
                  limit={10}
                  searchable
                  searchPlaceholder="Search countries…"
                />
              )}
            </ChartCard>
          </div>

          <div className="grid gap-4 lg:grid-cols-2">
            <ChartCard
              title={
                drilldownCountry
                  ? `Cities in ${drilldownCountry.name}`
                  : "Top cities"
              }
              subtitle={
                drilldownCountry
                  ? "City-level breakdown"
                  : "Across every country · click a country to narrow"
              }
            >
              {/* Renders the list whether or not a country is selected, so the panel is useful on
                  arrival. The empty state is reserved for having no city data. */}
              <UpgradeGate feature="advanced_analytics" label="city-level analytics">
                {citiesLoading ? (
                  <BreakdownListSkeleton rows={6} />
                ) : cityData.length > 0 ? (
                  <BreakdownList
                    items={cityData.slice(0, 12).map((c) => ({
                      id: `${c.country}-${c.city}`,
                      label: c.city,
                      secondary: c.country,
                      value: c.clicks,
                    }))}
                  />
                ) : (
                  <div className="flex flex-col items-center justify-center py-14 text-center">
                    <div className="mb-3 flex h-10 w-10 items-center justify-center rounded-full border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.02)]">
                      <IconWorld size={16} className="text-[var(--text-300)]" />
                    </div>
                    <p className="text-[12px] font-medium text-[var(--text-200)]">
                      {drilldownCountry
                        ? `No city data for ${drilldownCountry.name}`
                        : "No city data yet"}
                    </p>
                    <p className="mt-1 max-w-[220px] text-[12px] text-[var(--text-300)]">
                      Cities appear once clicks arrive with a resolvable location.
                    </p>
                  </div>
                )}
              </UpgradeGate>
            </ChartCard>

            <ChartCard title="Languages" subtitle="Visitor language preferences">
              {isLoading ? (
                <BreakdownListSkeleton rows={6} />
              ) : (
                <BreakdownList
                  items={langItems}
                  limit={8}
                  emptyState={
                    breakdownsTrimmed ? (
                      <BreakdownUpgradeCue what="Language breakdowns" />
                    ) : (
                      "No language data yet"
                    )
                  }
                />
              )}
            </ChartCard>
          </div>
        </TabsContent>

        {/* Devices tab */}
        <TabsContent value="devices" className="mt-4 space-y-4">
          <div className="grid gap-4 sm:grid-cols-3">
            <ChartCard title="Device type">
              {isLoading ? (
                <Skeleton className="h-44 w-full" />
              ) : (
                <DonutStat
                  data={(analytics?.devices ?? []).map((d) => ({
                    name: d.device,
                    value: d.clicks,
                  }))}
                  centerLabel="Total"
                  size={140}
                />
              )}
            </ChartCard>
            <ChartCard title="Browser">
              {isLoading ? (
                <Skeleton className="h-44 w-full" />
              ) : (
                <DonutStat
                  data={(analytics?.browsers ?? []).slice(0, 6).map((b) => ({
                    name: b.browser,
                    value: b.clicks,
                  }))}
                  centerLabel="Unique"
                  size={140}
                />
              )}
            </ChartCard>
            <ChartCard title="Operating system">
              {isLoading ? (
                <Skeleton className="h-44 w-full" />
              ) : (
                <DonutStat
                  data={(analytics?.operating_systems ?? []).slice(0, 6).map(
                    (os) => ({
                      name: os.os,
                      value: os.clicks,
                    }),
                  )}
                  centerLabel="Sessions"
                  size={140}
                />
              )}
            </ChartCard>
          </div>

          <div className="grid gap-4 lg:grid-cols-2">
            <ChartCard title="Browser breakdown">
              {isLoading ? (
                <BreakdownListSkeleton rows={6} />
              ) : (
                <BreakdownList
                  items={(analytics?.browsers ?? []).map((b) => ({
                    id: b.browser,
                    label: b.browser,
                    icon: (
                      <span className="flex h-4 w-4 items-center justify-center rounded-[3px] bg-[rgba(var(--wash-rgb),0.05)] font-mono text-[11px] font-semibold text-[var(--text-200)]">
                        {b.browser.charAt(0)}
                      </span>
                    ),
                    value: b.clicks,
                  }))}
                  emptyState="No browser data yet"
                />
              )}
            </ChartCard>

            <ChartCard title="Languages" subtitle="Top spoken locales">
              {isLoading ? (
                <BreakdownListSkeleton rows={6} />
              ) : (
                <BreakdownList
                  items={langItems}
                  emptyState={
                    breakdownsTrimmed ? (
                      <BreakdownUpgradeCue what="Language breakdowns" />
                    ) : (
                      "No language data yet"
                    )
                  }
                />
              )}
            </ChartCard>
          </div>
        </TabsContent>

        {/* Referrers tab */}
        <TabsContent value="referrers" className="mt-4 space-y-4">
          {!!analytics?.darkSocialPercentage &&
            analytics.darkSocialPercentage > 5 && (
              <DarkSocialCallout
                percentage={analytics.darkSocialPercentage}
                clicks={analytics.darkSocialClicks ?? 0}
              />
            )}

          <div className="grid gap-4 lg:grid-cols-2">
            <ChartCard title="All sources" subtitle="Top referrers in this period">
              {isLoading ? (
                <BreakdownListSkeleton rows={8} />
              ) : (
                <BreakdownList
                  items={referrerItems}
                  limit={10}
                  searchable
                  searchPlaceholder="Search referrers…"
                />
              )}
            </ChartCard>
            <ChartCard title="Social" subtitle="Traffic from social platforms">
              {isLoading ? (
                <BreakdownListSkeleton rows={6} />
              ) : (
                <BreakdownList
                  items={socialItems}
                  emptyState={
                    breakdownsTrimmed ? (
                      <BreakdownUpgradeCue what="Social referrer breakdowns" />
                    ) : (
                      "No social referrers yet"
                    )
                  }
                />
              )}
            </ChartCard>
            <ChartCard title="Search" subtitle="Search engine traffic">
              {isLoading ? (
                <BreakdownListSkeleton rows={6} />
              ) : (
                <BreakdownList
                  items={searchItems}
                  emptyState={
                    breakdownsTrimmed ? (
                      <BreakdownUpgradeCue what="Search engine breakdowns" />
                    ) : (
                      "No search engine traffic"
                    )
                  }
                />
              )}
            </ChartCard>
            <ChartCard title="UTM sources" subtitle="Tagged traffic only">
              {isLoading ? (
                <BreakdownListSkeleton rows={6} />
              ) : (
                <BreakdownList
                  items={utmItems}
                  emptyState={
                    breakdownsTrimmed ? (
                      <BreakdownUpgradeCue what="UTM source breakdowns" />
                    ) : (
                      "Add UTM parameters to track campaigns"
                    )
                  }
                />
              )}
            </ChartCard>
          </div>
          <ChartCard title="UTM mediums" subtitle="Email, CPC, organic, …">
            {isLoading ? (
              <BreakdownListSkeleton rows={6} />
            ) : (
              <BreakdownList
                items={utmMediumItems}
                emptyState={
                  breakdownsTrimmed ? (
                    <BreakdownUpgradeCue what="UTM medium breakdowns" />
                  ) : (
                    "No UTM medium tags yet"
                  )
                }
              />
            )}
          </ChartCard>
        </TabsContent>

        {/* Conversions tab */}
        <TabsContent value="conversions" className="mt-4 space-y-4">
          <UpgradeGate feature="advanced_analytics" label="conversion analytics">
          <div className="space-y-4">
          <div className="grid gap-4 lg:grid-cols-[1.4fr_1fr]">
            <ChartCard
              title="From click to customer"
              subtitle="How clicks become people, and how many convert"
            >
              {funnelLoading || isLoading ? (
                <Skeleton className="h-[260px] w-full" />
              ) : (
                <ConversionJourney stages={funnelStages} />
              )}
            </ChartCard>

            <ChartCard
              title="Retention curves"
              subtitle="Visitors returning each week after their first click"
            >
              <RetentionCurve
                data={retentionData}
                loading={retentionLoading}
                height={260}
              />
            </ChartCard>
          </div>

          <ChartCard
            title="Cohort retention"
            subtitle="Each row is a cohort of visitors that arrived in that period"
            flush
          >
            <div className="px-5 py-4">
              <CohortHeatmap cohorts={cohortsData} loading={cohortsLoading} />
            </div>
          </ChartCard>
          </div>
          </UpgradeGate>
        </TabsContent>

        {/* Insights tab */}
        <TabsContent value="insights" className="mt-4 space-y-4">
          <UpgradeGate feature="advanced_analytics" label="smart insights">
          <div className="space-y-4">
          {!focusAlias && !topLinksLoading ? (
            <div className="rounded-[10px] border border-dashed border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-12 text-center">
              <IconBrain size={24} className="mx-auto text-[var(--text-400)]" />
              <p className="mt-3 text-[12px] font-medium text-[var(--text-200)]">
                Insights need at least one link with traffic
              </p>
              <p className="mt-1 text-[12px] text-[var(--text-300)]">
                Insights are shown one link at a time. Create a link and share
                it to see its trends, best times to post, and audience.
              </p>
            </div>
          ) : (
            <>
              {focusAlias && (
                <FocusLinkBanner
                  alias={focusAlias}
                  url={
                    (allLinks.length ? allLinks : topLinks).find((l) => l.alias === focusAlias)?.originalUrl ??
                    topLinks[0]?.originalUrl
                  }
                  links={allLinks.length ? allLinks : topLinks}
                  onSelect={(alias) => setSelectedAlias(alias)}
                />
              )}

              <div className="grid gap-4 lg:grid-cols-2">
                <DarkSocialCard
                  data={darkSocial}
                  loading={darkSocialLoading}
                />
                <PerformanceCard
                  data={performance}
                  loading={performanceLoading}
                />
              </div>

              <ForecastCard
                data={forecast}
                history={dailyHistory}
                loading={forecastLoading}
              />

              <ChartCard
                title="Smart insights"
                subtitle={focusAlias ? `Plain-language takeaways for /${focusAlias}` : "Plain-language takeaways for your workspace"}
                badge={
                  <span className="inline-flex items-center gap-1 rounded-full border border-violet-500/30 bg-violet-500/10 px-1.5 py-px font-mono text-[11px] font-medium uppercase tracking-wider text-[var(--accent)]">
                    <IconSparkles size={9} /> Beta
                  </span>
                }
                flush
              >
                <div className="px-5 py-4">
                  <MLInsights
                    data={resolvedML as any}
                    loading={mlIsLoading}
                    history={dailyHistory}
                  />
                </div>
              </ChartCard>

              <ChartCard
                title="Alerts"
                subtitle={`Spike, decay, bot surge & milestones for /${focusAlias}`}
                action={
                  alerts && alerts.length > 0 ? (
                    <span className="font-mono text-[12px] tabular-nums text-[var(--text-300)]">
                      {alerts.filter((a) => !a.is_read).length} unread
                    </span>
                  ) : null
                }
              >
                <AlertsPanel
                  alerts={alerts}
                  loading={alertsLoading}
                  onMarkRead={handleMarkAlertRead}
                />
              </ChartCard>
            </>
          )}
          </div>
          </UpgradeGate>
        </TabsContent>

        {/* Live tab */}
        <TabsContent value="live" className="mt-4 space-y-4">
          <div className="grid gap-4 lg:grid-cols-[1.4fr_1fr]">
            <ChartCard
              title="Live click stream"
              subtitle="Click events as they happen, fed by websocket + recent history"
              badge={
                <span className="inline-flex items-center gap-1 rounded-full border border-emerald-500/25 bg-emerald-500/10 px-1.5 py-px font-mono text-[11px] font-medium uppercase tracking-wider text-[var(--success)]">
                  <IconActivity size={9} /> Live
                </span>
              }
            >
              <LiveClickStream
                initialEvents={recentClicks}
                loading={recentClicksLoading}
              />
            </ChartCard>

            <div className="space-y-4">
              <ChartCard title="Right now" subtitle="Clicks and visitors in this period">
                <LiveSummary
                  totalClicks={totalClicks}
                  uniqueVisitors={uniqueVisitors}
                  topCountries={geoData.slice(0, 5)}
                />
              </ChartCard>
              <ChartCard title="Top links right now">
                {topLinksLoading ? (
                  <BreakdownListSkeleton rows={5} />
                ) : (
                  <BreakdownList
                    items={topLinkItems.slice(0, 5)}
                    limit={5}
                    emptyState="No active links"
                  />
                )}
              </ChartCard>
            </div>
          </div>
        </TabsContent>

        {/* Click log tab */}
        <TabsContent value="log" className="mt-4">
          {/* The count is stated once, in the subtitle, so on a phone the card header stays short. */}
          <ChartCard
            title="Click log"
            subtitle={`Latest ${recentClicks.length.toLocaleString()} clicks, with location, device and source`}
          >
            <RawClickLog
              events={recentClicks}
              loading={recentClicksLoading}
            />
          </ChartCard>
        </TabsContent>
      </Tabs>

      {/* Drilldown sheet */}
      <Sheet
        open={!!drilldownCountry}
        onOpenChange={(open) => !open && setDrilldownCountry(null)}
      >
        <SheetContent className="w-full sm:max-w-md bg-[var(--bg-base)] border-[var(--border-subtle)]">
          <SheetHeader>
            <SheetTitle className="flex items-center gap-2">
              {drilldownCountry && (
                <CountryFlag
                  code={drilldownCountry.code}
                  name={drilldownCountry.name}
                  size="md"
                />
              )}
              <span className="text-[14px] font-medium text-[var(--text-100)]">
                {drilldownCountry?.name}
              </span>
            </SheetTitle>
            <SheetDescription className="text-[12px] text-[var(--text-300)]">
              City-level breakdown for {filters.dateRange}
            </SheetDescription>
          </SheetHeader>

          <div className="mt-5 space-y-4">
            <div className="grid grid-cols-2 gap-2">
              <div className="rounded-[8px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-3">
                <div className="text-[11px] font-medium uppercase tracking-[0.07em] text-[var(--text-300)]">
                  Clicks
                </div>
                <div className="mt-1 font-mono text-[20px] font-semibold tabular-nums text-[var(--text-100)]">
                  {(drilldownCountry?.clicks ?? 0).toLocaleString()}
                </div>
              </div>
              <div className="rounded-[8px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-3">
                <div className="text-[11px] font-medium uppercase tracking-[0.07em] text-[var(--text-300)]">
                  Share
                </div>
                <div className="mt-1 font-mono text-[20px] font-semibold tabular-nums text-[var(--text-100)]">
                  {(drilldownCountry?.percentage ?? 0).toFixed(1)}%
                </div>
              </div>
            </div>

            <div>
              <div className="mb-2 text-[11px] font-medium uppercase tracking-[0.07em] text-[var(--text-300)]">
                Cities
              </div>
              <UpgradeGate feature="advanced_analytics" label="city-level analytics">
                {citiesLoading ? (
                  <BreakdownListSkeleton rows={6} />
                ) : cityData.length > 0 ? (
                  <BreakdownList
                    items={cityData.map((c) => ({
                      id: `${c.country}-${c.city}`,
                      label: c.city,
                      value: c.clicks,
                    }))}
                  />
                ) : (
                  <div className="py-6 text-center text-[12px] text-[var(--text-300)]">
                    No city data yet
                  </div>
                )}
              </UpgradeGate>
            </div>
          </div>
        </SheetContent>
      </Sheet>
    </motion.div>
  );
}

// Internal helpers. PageTab and ChartLegend come from components/analytics/viz, so the
// bio analytics screen renders the same tab strip and legend.

function SeriesToggle({
  active,
  color,
  label,
  onClick,
}: {
  active: boolean;
  color: string;
  label: string;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      className={cn(
        "inline-flex h-6 items-center gap-1.5 rounded-[6px] border px-2 font-mono text-[11px] uppercase tracking-wider transition-colors",
        active
          ? "border-[rgba(var(--wash-rgb),0.15)] bg-[rgba(var(--wash-rgb),0.04)] text-[var(--text-100)]"
          : "border-[var(--border-subtle)] bg-transparent text-[var(--text-300)] hover:text-[var(--text-200)]",
      )}
    >
      <span
        className="inline-block h-1.5 w-1.5 rounded-full"
        style={{ background: active ? color : "rgba(255,255,255,0.15)" }}
      />
      {label}
    </button>
  );
}

// BotQualityStrip and its Stat helper have moved to
// components/analytics/traffic-quality-strip.tsx, shared with analytics-view. There were two
// copies with different props and different copy, and only this one had ever grown the VPN
// section: the same trap as the duplicated product tour.

/** Shown in place of an empty breakdown when the plan trims it server-side. */
function BreakdownUpgradeCue({ what }: { what: string }) {
  const openUpgrade = useUpgrade();
  return (
    <div className="flex flex-col items-center gap-2 py-6 text-center">
      <IconLock size={14} className="text-[var(--text-300)]" />
      <p className="text-[12px] text-[var(--text-200)]">
        {what} are available on paid plans.
      </p>
      <button
        type="button"
        onClick={() => openUpgrade({ feature: "advanced_analytics" })}
        className="inline-flex h-7 items-center gap-1 rounded-[6px] border border-[var(--border-subtle)] bg-transparent px-2 font-mono text-[11px] uppercase tracking-wider text-[var(--text-200)] transition-colors hover:bg-[rgba(var(--wash-rgb),0.04)] hover:text-[var(--text-100)]"
      >
        <IconSparkles size={11} /> Upgrade to unlock
      </button>
    </div>
  );
}

function DarkSocialCallout({
  percentage,
  clicks,
}: {
  percentage: number;
  clicks: number;
}) {
  return (
    <div className="flex items-start gap-3 rounded-[10px] border border-amber-500/20 bg-amber-500/[0.06] px-4 py-3">
      <IconSparkles size={16} className="mt-0.5 shrink-0 text-[var(--warning)]" />
      <div>
        <div className="text-[12px] font-medium text-[var(--warning)]">
          {percentage.toFixed(0)}% dark social traffic detected
        </div>
        <div className="mt-0.5 text-[12px] text-[var(--warning)]/70">
          ~{clicks.toLocaleString()} clicks from private apps (WhatsApp,
          iMessage, Telegram) classified as direct.
        </div>
      </div>
    </div>
  );
}

function FocusLinkBanner({
  alias,
  url,
  links,
  onSelect,
}: {
  alias: string;
  url?: string;
  links: { alias: string; originalUrl?: string; clicks?: number }[];
  onSelect: (alias: string) => void;
}) {
  const [search, setSearch] = useState("");
  const hasChoices = links.length > 1;
  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return links;
    return links.filter(
      (l) =>
        l.alias.toLowerCase().includes(q) ||
        (l.originalUrl ?? "").toLowerCase().includes(q),
    );
  }, [links, search]);

  return (
    <div className="flex items-center justify-between gap-3 rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-4 py-2.5">
      <div className="flex items-center gap-2.5 min-w-0">
        <span
          className="flex h-7 w-7 shrink-0 items-center justify-center rounded-[7px]"
          style={{
            background: `${"var(--chart-primary)"}15`,
            boxShadow: `inset 0 0 0 1px ${"var(--chart-primary)"}25`,
          }}
        >
          <IconBrain size={13} style={{ color: "var(--chart-primary)" }} />
        </span>
        <div className="min-w-0">
          <div className="flex items-center gap-1.5 text-[12px] font-medium text-[var(--text-100)]">
            <span>Insights for</span>
            {hasChoices ? (
              <DropdownMenu onOpenChange={(open) => { if (!open) setSearch(""); }}>
                <DropdownMenuTrigger asChild>
                  <button
                    type="button"
                    className="inline-flex items-center gap-1 rounded-[5px] border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.03)] px-1.5 py-0.5 font-mono text-[var(--accent)] transition-colors hover:bg-[rgba(var(--wash-rgb),0.06)]"
                  >
                    /{alias}
                    <IconChevronDown size={11} className="text-[var(--text-300)]" />
                  </button>
                </DropdownMenuTrigger>
                <DropdownMenuContent
                  align="start"
                  className="w-72 p-0"
                >
                  <div className="sticky top-0 z-10 border-b border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-2">
                    <div className="relative">
                      <IconSearch className="absolute left-2 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-300)]" />
                      <input
                        autoFocus
                        value={search}
                        onChange={(e) => setSearch(e.target.value)}
                        onKeyDown={(e) => e.stopPropagation()}
                        placeholder="Search links…"
                        className="h-8 w-full rounded-[6px] border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.02)] pl-7 pr-2 text-[12px] text-[var(--text-100)] placeholder:text-[var(--text-300)] focus:border-violet-500/40 focus:outline-none"
                      />
                    </div>
                  </div>
                  <div className="max-h-[280px] overflow-y-auto py-1">
                    {filtered.length === 0 ? (
                      <p className="px-3 py-4 text-center text-[12px] text-[var(--text-300)]">
                        No links match &ldquo;{search}&rdquo;
                      </p>
                    ) : (
                      filtered.map((l) => (
                        <DropdownMenuItem
                          key={l.alias}
                          onSelect={() => onSelect(l.alias)}
                          className="flex items-center gap-2"
                        >
                          <span className="flex h-4 w-4 shrink-0 items-center justify-center">
                            {l.alias === alias && (
                              <IconCheck size={13} className="text-[var(--accent)]" />
                            )}
                          </span>
                          <span className="min-w-0 flex-1">
                            <span className="block font-mono text-[12px] text-[var(--text-100)]">/{l.alias}</span>
                            {l.originalUrl && (
                              <span className="block truncate text-[11px] text-[var(--text-300)]">
                                {l.originalUrl}
                              </span>
                            )}
                          </span>
                          {typeof l.clicks === "number" && (
                            <span className="shrink-0 font-mono text-[11px] tabular-nums text-[var(--text-300)]">
                              {l.clicks.toLocaleString()}
                            </span>
                          )}
                        </DropdownMenuItem>
                      ))
                    )}
                  </div>
                </DropdownMenuContent>
              </DropdownMenu>
            ) : (
              <a
                href={`/analytics/${alias}`}
                className="font-mono text-[var(--accent)] hover:underline"
              >
                /{alias}
              </a>
            )}
          </div>
          {url && (
            <p className="truncate font-mono text-[11px] text-[var(--text-300)]">
              → {url}
            </p>
          )}
        </div>
      </div>
      <a
        href={`/analytics/${alias}`}
        className="inline-flex h-6 shrink-0 items-center rounded-[5px] border border-[var(--border-subtle)] bg-transparent px-2 font-mono text-[11px] uppercase tracking-wider text-[var(--text-200)] transition-colors hover:bg-[rgba(var(--wash-rgb),0.04)] hover:text-[var(--text-100)]"
      >
        Deep dive
      </a>
    </div>
  );
}

function LiveSummary({
  totalClicks,
  uniqueVisitors,
  topCountries,
}: {
  totalClicks: number;
  uniqueVisitors: number;
  topCountries: GeoCountry[];
}) {
  return (
    <div className="space-y-3">
      <div className="grid grid-cols-2 gap-2">
        <div className="rounded-[8px] border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.015)] p-3">
          <div className="font-mono text-[11px] uppercase tracking-wider text-[var(--text-300)]">
            Period clicks
          </div>
          <div className="mt-1 font-mono text-[20px] font-semibold tabular-nums leading-none text-[var(--text-100)]">
            {totalClicks.toLocaleString()}
          </div>
        </div>
        <div className="rounded-[8px] border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.015)] p-3">
          <div className="font-mono text-[11px] uppercase tracking-wider text-[var(--text-300)]">
            Unique
          </div>
          <div className="mt-1 font-mono text-[20px] font-semibold tabular-nums leading-none text-[var(--text-100)]">
            {uniqueVisitors.toLocaleString()}
          </div>
        </div>
      </div>

      {topCountries.length > 0 && (
        <div>
          <div className="mb-1.5 font-mono text-[11px] uppercase tracking-wider text-[var(--text-300)]">
            Active regions
          </div>
          <div className="space-y-1">
            {topCountries.map((c) => (
              <div
                key={c.code}
                className="flex items-center gap-2 text-[12px]"
              >
                <CountryFlag code={c.code} name={c.name} size="sm" />
                <span className="flex-1 truncate text-[var(--text-200)]">{c.name}</span>
                <span className="font-mono tabular-nums text-[var(--text-300)]">
                  {c.clicks.toLocaleString()}
                </span>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
