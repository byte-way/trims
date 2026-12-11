"use client";

// Cloudflare Pages (next-on-pages) requires dynamic routes to run on the edge runtime.
export const runtime = "edge";

import { useMemo, useState } from "react";
import Link from "next/link";
import { useParams, notFound } from "next/navigation";
import { useQuery } from "@tanstack/react-query";
import { parseAsStringLiteral, useQueryState } from "nuqs";
import { toast } from "sonner";
import { motion, AnimatePresence } from "framer-motion";
import { formatDistanceToNow } from "date-fns";
import {
  IconAlertTriangle,
  IconArrowLeft,
  IconLoader2,
  IconRefresh,
  IconBolt,
  IconBrain,
  IconCalendar,
  IconCheck,
  IconClick,
  IconClipboardList,
  IconCopy,
  IconDownload,
  IconExternalLink,
  IconLink,
  IconShield,
  IconSparkles,
  IconTarget,
  IconTrendingUp,
  IconUsers,
} from "@tabler/icons-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { CountryFlag } from "@/components/analytics/country-flag";
import { useCopy } from "@/lib/hooks/use-copy";
import { api, queryKeys } from "@/lib/api";
import { useAppStore } from "@/lib/store";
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
  StatCard,
  StatCardSkeleton,
  RangeTabs,
  type RangeKey,
  ReferrerIcon,
  getReferrerLabel,
  CHART_COLORS,
  MLInsights,
  DarkSocialCard,
  PerformanceCard,
  LiveClickStream,
  ClickLog,
  ForecastCard,
  AlertsPanel,
  resolveCountryCode,
  PageTab,
} from "@/components/analytics/viz";
import { useRealtimeMount } from "@/components/analytics/viz/use-realtime-mount";
import { downloadAnalyticsExport } from "@/components/analytics/export-csv";
import { UpgradeGate } from "@/components/shared/upgrade-gate";
import { useFeatureAccess } from "@/lib/hooks/use-plan-features";
import { cn } from "@/lib/utils";
import { safeHref } from "@/lib/safe-url";

// In the URL, so /analytics?range=7d -> a link's page opens on the same range
// and Back keeps it. Module scope keeps the parser stable across renders.
const rangeParser = parseAsStringLiteral(["today", "7d", "30d", "90d", "12m"] as const).withDefault("30d");

function pctChange(curr?: number, prev?: number): number | undefined {
  if (curr === undefined || prev === undefined || prev === 0) return undefined;
  return Number((((curr - prev) / prev) * 100).toFixed(1));
}

function tailSparkline(
  daily: { clicks: number; unique_visitors: number }[] | undefined,
  key: "clicks" | "unique_visitors",
  points = 14,
): number[] {
  if (!daily?.length) return [];
  return daily.slice(-points).map((d) => d[key] ?? 0);
}

export default function LinkAnalyticsPage() {
  const params = useParams();
  const shortCode = params.shortCode as string;
  const [copied, setCopied] = useState(false);
  const [exporting, setExporting] = useState(false);

  const [range, setRangeParam] = useQueryState("range", rangeParser);
  const setRange = (next: RangeKey) => {
    if (next !== "custom") void setRangeParam(next);
  };
  const [tab, setTab] = useState("overview");

  // Insights are advanced (paid) routes. Without this gate a free plan fired
  // five requests that each answered 403, popped the upgrade dialog, and left
  // empty cards behind. Same tri-state check as /analytics.
  const advancedAccess = useFeatureAccess("advanced_analytics");
  const canFetchAdvanced = advancedAccess === "granted";

  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id ?? "";

  useRealtimeMount(workspaceId || null);

  const { data: link, isLoading: linkLoading } = useQuery({
    queryKey: queryKeys.links.detail(shortCode),
    queryFn: () => api.links.get(shortCode),
  });

  const { data: analytics, isLoading, isError: analyticsError, error: analyticsErr, refetch: refetchAnalytics, isFetching: analyticsFetching } = useQuery({
    queryKey: queryKeys.analytics.link(shortCode, range),
    queryFn: () => api.analytics.link(shortCode, range),
    enabled: !!shortCode,
    retry: false,
  });

  // Access control: the backend returns 403/404 for links the user doesn't own
  // and isn't a workspace member of. Show a clear denied state instead of an
  // empty dashboard so it never looks like another account's link "opened".
  const accessDenied = analyticsError && (() => {
    const s = (analyticsErr as { status?: number } | null)?.status;
    return s === 403 || s === 404;
  })();

  // Recent clicks scoped to this alias.
  const { data: recentClicksData, isLoading: recentClicksLoading } = useQuery({
    queryKey: queryKeys.analytics.recentClicks(workspaceId, range, 50, shortCode),
    queryFn: () =>
      api.analytics.recentClicks({
        workspaceId,
        period: range,
        limit: 50,
        alias: shortCode,
      }),
    enabled: !!workspaceId && !!shortCode && (tab === "log" || tab === "live"),
    refetchInterval: tab === "live" ? 15_000 : false,
  });
  const recentClicks = recentClicksData?.clicks ?? [];

  // Insights bundle.
  const { data: mlInsights, isLoading: mlLoading } = useQuery({
    queryKey: queryKeys.analytics.ml(shortCode, workspaceId),
    queryFn: () => api.analytics.ml(shortCode, { workspaceId }),
    enabled: !!shortCode && tab === "insights" && canFetchAdvanced,
  });

  // isError/refetch go to each card, which had no failed state of its own.
  const { data: darkSocial, isLoading: darkSocialLoading, isError: darkSocialError, isFetching: darkSocialFetching, refetch: refetchDarkSocial } = useQuery({
    queryKey: queryKeys.analytics.darkSocial(shortCode, range, workspaceId),
    queryFn: () =>
      api.analytics.darkSocial(shortCode, { period: range, workspaceId }),
    enabled: !!shortCode && tab === "insights" && canFetchAdvanced,
  });

  const { data: performance, isLoading: performanceLoading, isError: performanceError, isFetching: performanceFetching, refetch: refetchPerformance } = useQuery({
    queryKey: queryKeys.analytics.performance(shortCode, workspaceId),
    queryFn: () =>
      api.analytics.performance(shortCode, { workspaceId }),
    enabled: !!shortCode && tab === "insights" && canFetchAdvanced,
  });

  const { data: forecast, isLoading: forecastLoading, isError: forecastError, isFetching: forecastFetching, refetch: refetchForecast } = useQuery({
    queryKey: queryKeys.analytics.forecast(shortCode, 7, workspaceId),
    queryFn: () => api.analytics.forecast(shortCode, { days: 7, workspaceId }),
    enabled: !!shortCode && tab === "insights" && canFetchAdvanced,
  });

  const { data: alerts, isLoading: alertsLoading, isError: alertsError, isFetching: alertsFetching, refetch: refetchAlerts } = useQuery({
    queryKey: queryKeys.analytics.alerts(shortCode),
    queryFn: () => api.analytics.alerts(shortCode),
    enabled: !!shortCode && tab === "insights" && canFetchAdvanced,
    refetchInterval: 60_000,
  });

  const handleMarkAlertRead = async (id: string) => {
    try {
      await api.analytics.markAlertRead(id);
      refetchAlerts();
    } catch {
      // There is no global error toast.
      toast.error("Couldn't mark the alert as read");
    }
  };

  const totalClicks = analytics?.totalClicks ?? 0;
  const uniqueVisitors = analytics?.uniqueVisitors ?? 0;
  const repeatClicks = Math.max(totalClicks - uniqueVisitors, 0);
  const ctr = totalClicks > 0 ? (uniqueVisitors / totalClicks) * 100 : 0;

  const chartData: ClickPoint[] = useMemo(
    () =>
      (analytics?.daily ?? []).map((d) => ({
        date: d.date,
        clicks: d.clicks,
        unique: d.unique_visitors,
      })),
    [analytics?.daily],
  );

  // Plain numeric history for forecast / decay charts.
  const dailyHistory = useMemo(
    () => (analytics?.daily ?? []).map((d) => d.clicks ?? 0),
    [analytics?.daily],
  );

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

  const referrerItems: BreakdownItem[] = (analytics?.referrers ?? []).map(
    (r) => ({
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
    }),
  );

  const countryItems: BreakdownItem[] = geoData.map((c) => ({
    id: c.code,
    label: c.name,
    icon: <CountryFlag code={c.code} name={c.name} />,
    value: c.clicks,
  }));

  // `||`, not `??`: an empty-string source rendered as a blank row
  // (the workspace page already does this).
  const utmItems: BreakdownItem[] = (
    analytics?.secondary?.utm_sources ?? []
  ).map((u) => ({
    id: (u.source || u.name || u.label) || "(none)",
    label: u.source || u.name || u.label || "Unknown",
    icon: <ReferrerIcon referrer={u.source} size={16} />,
    value: u.clicks ?? u.count ?? 0,
  }));

  const linkData = link;
  // The link's real short URL, so a link on a custom domain shows, opens and
  // copies its own address.
  const shortHref = linkData?.shortUrl || `https://trims.app/${shortCode}`;
  const shortUrl = shortHref.replace(/^https?:\/\//, "");
  const dest = linkData?.destination ?? linkData?.originalUrl ?? "";
  const analyticsTimeZone = (analytics?.raw as { summary?: { timezone?: string } } | undefined)?.summary?.timezone;
  const loadFailed = analyticsError && !accessDenied && !analytics;

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(shortHref);
      setCopied(true);
      toast.success("Short link copied");
      setTimeout(() => setCopied(false), 1500);
    } catch {
      toast.error("Couldn't access the clipboard", { description: shortHref });
    }
  };

  const handleExport = async () => {
    if (exporting) return;
    setExporting(true);
    try {
      await downloadAnalyticsExport({ workspaceId, period: range, alias: shortCode });
    } finally {
      setExporting(false);
    }
  };

  // Links the user can't access return 404 from the API (existence is never
  // disclosed). Render the standard not-found page so a non-owner sees a clean
  // 404 rather than an empty dashboard.
  if (accessDenied) {
    notFound();
  }

  return (
    <div className="mx-auto max-w-[1280px] space-y-5">
      {/* Breadcrumb */}
      <Link
        href="/analytics"
        className="inline-flex items-center gap-1.5 text-[12px] text-[var(--text-300)] transition-colors hover:text-[var(--text-100)]"
      >
        <IconArrowLeft size={12} /> All analytics
      </Link>

      {/* Header */}
      <div className="flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
        <div className="min-w-0">
          {linkLoading ? (
            <div className="space-y-2">
              <Skeleton className="h-5 w-48" />
              <Skeleton className="h-3 w-72" />
            </div>
          ) : (
            <>
              <div className="flex min-w-0 items-center gap-2">
                <h1 className="min-w-0 truncate text-[18px] font-semibold leading-none tracking-tight text-[var(--text-100)]">
                  {linkData?.title || `/${shortCode}`}
                </h1>
                {linkData?.status && (
                  <Badge
                    variant="outline"
                    className={cn(
                      "h-4 shrink-0 border-0 px-1.5 text-[11px] font-medium uppercase tracking-wider",
                      linkData.status === "active"
                        ? "bg-emerald-500/10 text-[var(--success)]"
                        : "bg-[var(--bg-overlay)] text-[var(--text-200)]",
                    )}
                  >
                    {linkData.status}
                  </Badge>
                )}
              </div>
              <div className="mt-1.5 flex min-w-0 items-center gap-2 font-mono text-[12px]">
                <a
                  href={shortHref}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="shrink-0 text-[rgb(var(--accent-rgb))] hover:underline"
                >
                  {shortUrl}
                </a>
                <button
                  type="button"
                  onClick={() => { void handleCopy(); }}
                  className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded text-[var(--text-300)] hover:bg-[rgba(var(--wash-rgb),0.05)] hover:text-[var(--text-100)]"
                  aria-label="Copy short URL"
                >
                  {copied ? (
                    <IconCheck size={11} className="text-[var(--success)]" />
                  ) : (
                    <IconCopy size={11} />
                  )}
                </button>
                <span className="shrink-0 text-[var(--text-400)]" aria-hidden>→</span>
                {/* min-w-0, or a long destination widened the page instead of truncating. */}
                <span className="min-w-0 truncate text-[var(--text-300)]" title={dest}>
                  {dest}
                </span>
              </div>
              {linkData?.createdAt && (
                <p className="mt-1 text-[12px] text-[var(--text-300)]">
                  Created{" "}
                  {formatDistanceToNow(new Date(linkData.createdAt), {
                    addSuffix: true,
                  })}
                </p>
              )}
            </>
          )}
        </div>

        {/* Wraps on a phone: range tabs, Export and Visit were ~380px in one row. */}
        <div className="flex flex-wrap items-center gap-2">
          <div className="max-w-full overflow-x-auto scrollbar-thin">
            <RangeTabs value={range} onChange={setRange} className="shrink-0" />
          </div>
          <button
            type="button"
            onClick={() => { void handleExport(); }}
            disabled={exporting}
            title="Download this link's analytics for the selected range"
            className="inline-flex h-7 items-center gap-1 rounded-[6px] border border-[var(--border-subtle)] bg-transparent px-2 font-mono text-[11px] uppercase tracking-wider text-[var(--text-200)] transition-colors hover:bg-[rgba(var(--wash-rgb),0.04)] hover:text-[var(--text-100)] disabled:opacity-60"
          >
            {exporting ? <IconLoader2 size={11} className="animate-spin" /> : <IconDownload size={11} />} Export
          </button>
          {/* Only an http(s) destination becomes the Visit link; see lib/safe-url. */}
          {safeHref(dest) && (
            <Button
              variant="outline"
              size="sm"
              asChild
              className="h-7 gap-1 border-[var(--border-subtle)] bg-transparent text-[12px] text-[var(--text-200)] hover:bg-[rgba(var(--wash-rgb),0.04)]"
            >
              <a href={safeHref(dest)} target="_blank" rel="noopener noreferrer">
                <IconExternalLink size={12} /> Visit
              </a>
            </Button>
          )}
        </div>
      </div>

      {/* Errors other than 403/404 show an error state, not zeros. */}
      {loadFailed && (
        <div role="alert" className="flex flex-wrap items-center gap-3 rounded-[10px] border border-[rgba(var(--danger-rgb),0.3)] bg-[rgba(var(--danger-rgb),0.06)] px-4 py-3">
          <IconAlertTriangle size={16} className="shrink-0 text-[var(--danger)]" aria-hidden />
          <p className="min-w-0 flex-1 text-[13px] text-[var(--text-100)]">
            Couldn&apos;t load this link&apos;s analytics. Empty charts below don&apos;t mean there were no clicks.
          </p>
          <button
            type="button"
            onClick={() => { void refetchAnalytics(); }}
            disabled={analyticsFetching}
            className="inline-flex h-7 items-center gap-1.5 rounded-md border border-[var(--border-default)] bg-[var(--bg-elevated)] px-2.5 text-[12px] font-medium text-[var(--text-100)] hover:bg-[var(--bg-overlay)] disabled:opacity-60"
          >
            {analyticsFetching ? <IconLoader2 size={12} className="animate-spin" /> : <IconRefresh size={12} />}
            Try again
          </button>
        </div>
      )}

      {/* KPI grid: 6 cards */}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
        {isLoading ? (
          [0, 1, 2, 3, 4, 5].map((i) => <StatCardSkeleton key={i} index={i} />)
        ) : loadFailed ? null : (
          <>
            <StatCard
              label="Total clicks"
              value={totalClicks}
              icon={IconClick}
              accent="var(--brand)"
              format="compact"
              sparkline={tailSparkline(analytics?.daily, "clicks")}
              index={0}
            />
            <StatCard
              label="Unique"
              value={uniqueVisitors}
              icon={IconUsers}
              accent="var(--brand)"
              format="compact"
              sparkline={tailSparkline(analytics?.daily, "unique_visitors")}
              index={1}
            />
            <StatCard
              label="Repeat"
              value={repeatClicks}
              icon={IconLink}
              accent="var(--brand)"
              format="compact"
              index={2}
            />
            <StatCard
              label="Avg / day"
              value={analytics?.avgClicksPerDay ?? 0}
              icon={IconTrendingUp}
              accent="var(--brand)"
              format="decimal"
              index={3}
            />
            <StatCard
              label="Active days"
              value={analytics?.activeDays ?? 0}
              icon={IconCalendar}
              accent="var(--brand)"
              format="number"
              index={4}
            />
            {/* Unique visitors / clicks. "CTR" implied impressions that don't exist. */}
            <StatCard
              label="Unique rate"
              value={ctr}
              icon={IconTarget}
              accent="var(--brand)"
              format="percent"
              index={5}
            />
          </>
        )}
      </div>

      {/* Click timeline, always visible above tabs */}
      <ChartCard
        title="Click timeline"
        subtitle="Total vs unique over the selected period"
      >
        <AnimatePresence mode="wait">
          <motion.div
            key={range}
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            transition={{ duration: 0.2 }}
          >
            {isLoading ? (
              <Skeleton className="h-[220px] w-full" />
            ) : (
              <ClickVolumeChart data={chartData} range={range} height={220} timeZone={analyticsTimeZone} />
            )}
          </motion.div>
        </AnimatePresence>
      </ChartCard>

      {/* Tabs */}
      <Tabs value={tab} onValueChange={setTab}>
        <TabsList className="bg-transparent p-0 h-auto border-b border-[var(--border-subtle)] rounded-none w-full justify-start gap-1 overflow-x-auto">
          <PageTab value="overview" icon={IconClick}>Overview</PageTab>
          <PageTab value="insights" icon={IconBrain}>Insights</PageTab>
          <PageTab value="hourly" icon={IconCalendar}>Hour of day</PageTab>
          <PageTab value="live" icon={IconBolt}>Live</PageTab>
          <PageTab value="log" icon={IconClipboardList}>Click log</PageTab>
        </TabsList>

        {/* Overview */}
        <TabsContent value="overview" className="mt-4 space-y-4">
          <div className="grid gap-4 lg:grid-cols-[3fr_2fr]">
            <ChartCard title="Where clicks come from" flush>
              {isLoading ? (
                <Skeleton className="h-[320px] w-full" />
              ) : (
                <div className="px-2 pb-2">
                  <GeoMap data={geoData} height={320} />
                </div>
              )}
            </ChartCard>
            <ChartCard title="Top countries">
              {isLoading ? (
                <BreakdownListSkeleton rows={8} />
              ) : (
                <BreakdownList items={countryItems} limit={10} searchable />
              )}
            </ChartCard>
          </div>

          <div className="grid gap-4 lg:grid-cols-2">
            <ChartCard title="Referrers">
              {isLoading ? (
                <BreakdownListSkeleton rows={8} />
              ) : (
                <BreakdownList items={referrerItems} limit={10} searchable />
              )}
            </ChartCard>
            <ChartCard title="UTM sources">
              {isLoading ? (
                <BreakdownListSkeleton rows={6} />
              ) : (
                <BreakdownList
                  items={utmItems}
                  emptyState="No UTM-tagged traffic yet"
                />
              )}
            </ChartCard>
          </div>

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
                  centerLabel="Clicks"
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
                  centerLabel="Clicks"
                  size={140}
                />
              )}
            </ChartCard>
            <ChartCard title="Operating system">
              {isLoading ? (
                <Skeleton className="h-44 w-full" />
              ) : (
                <DonutStat
                  data={(analytics?.operating_systems ?? [])
                    .slice(0, 6)
                    .map((os) => ({ name: os.os, value: os.clicks }))}
                  centerLabel="Clicks"
                  size={140}
                />
              )}
            </ChartCard>
          </div>
        </TabsContent>

        {/* Insights */}
        <TabsContent value="insights" className="mt-4 space-y-4">
          <UpgradeGate feature="advanced_analytics" label="smart insights">
          <div className="space-y-4">
          <div className="grid gap-4 lg:grid-cols-2">
            <DarkSocialCard
              data={darkSocial}
              loading={darkSocialLoading}
              error={darkSocialError}
              retrying={darkSocialFetching}
              onRetry={() => { void refetchDarkSocial(); }}
            />
            <PerformanceCard
              data={performance}
              loading={performanceLoading}
              error={performanceError}
              retrying={performanceFetching}
              onRetry={() => { void refetchPerformance(); }}
            />
          </div>

          <ForecastCard
            data={forecast}
            history={dailyHistory}
            loading={forecastLoading}
            error={forecastError}
            retrying={forecastFetching}
            onRetry={() => { void refetchForecast(); }}
          />

          <ChartCard
            title="Smart insights"
            subtitle={`Plain-language takeaways for /${shortCode}`}
            badge={
              <span className="inline-flex items-center rounded-full border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-1.5 py-px font-mono text-[11px] font-medium uppercase tracking-wider text-[var(--text-300)]">
                Beta
              </span>
            }
            flush
          >
            <div className="px-5 py-4">
              <MLInsights
                data={mlInsights}
                loading={mlLoading}
                history={dailyHistory}
                hideForecast
              />
            </div>
          </ChartCard>

          <ChartCard
            title="Alerts"
            subtitle="Spike, decay, bot surge & milestone events"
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
              error={alertsError}
              retrying={alertsFetching}
              onRetry={() => { void refetchAlerts(); }}
              onMarkRead={handleMarkAlertRead}
            />
          </ChartCard>
          </div>
          </UpgradeGate>
        </TabsContent>

        {/* Hourly */}
        <TabsContent value="hourly" className="mt-4">
          <ChartCard
            title="When does this link get clicked?"
            subtitle={`Hourly distribution across the week${analyticsTimeZone ? ` · times in ${analyticsTimeZone}` : ""}`}
          >
            {isLoading ? (
              <Skeleton className="h-[240px] w-full" />
            ) : (
              <HourlyHeatmap data={analytics?.hourlyDistribution} />
            )}
          </ChartCard>
        </TabsContent>

        {/* Live */}
        <TabsContent value="live" className="mt-4">
          <ChartCard
            title="Live click stream"
            subtitle={`Real-time events for /${shortCode}`}
            badge={
              <span className="inline-flex items-center gap-1 rounded-full border border-emerald-500/25 bg-emerald-500/10 px-1.5 py-px font-mono text-[11px] font-medium uppercase tracking-wider text-[var(--success)]">
                <IconBolt size={9} /> Live
              </span>
            }
          >
            <LiveClickStream
              initialEvents={recentClicks}
              loading={recentClicksLoading}
            />
          </ChartCard>
        </TabsContent>

        {/* Click log */}
        <TabsContent value="log" className="mt-4">
          <ChartCard
            title="Click log"
            subtitle={`Recent clicks on /${shortCode}`}
            action={
              <span className="font-mono text-[12px] tabular-nums text-[var(--text-300)]">
                {/* Capped at 50 by the request; say so when there are more. */}
                {(recentClicksData?.total ?? 0) > recentClicks.length
                  ? `Latest ${recentClicks.length} of ${(recentClicksData?.total ?? 0).toLocaleString()} clicks`
                  : `${recentClicks.length} click${recentClicks.length === 1 ? "" : "s"}`}
              </span>
            }
          >
            <ClickLog
              events={recentClicks}
              loading={recentClicksLoading}
            />
          </ChartCard>
        </TabsContent>
      </Tabs>
    </div>
  );
}
