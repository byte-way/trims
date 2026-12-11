"use client";

import { type ReactNode } from "react";
import { motion, AnimatePresence } from "framer-motion";
import {
  IconActivity,
  IconBolt,
  IconBrain,
  IconChartArea,
  IconClick,
  IconClipboardList,
  IconDeviceMobile,
  IconLink,
  IconPercentage,
  // IconShield went with BotQualityStrip to traffic-quality-strip.tsx.
  IconSparkles,
  IconTarget,
  IconTrendingUp,
  IconUsers,
  IconWorld,
} from "@tabler/icons-react";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Skeleton } from "@/components/ui/skeleton";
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
  CHART_COLORS,
  MLInsights,
  LiveClickStream,
  RetentionCurve,
  DarkSocialCard,
  PerformanceCard,
  CohortHeatmap,
  ForecastCard,
  AlertsPanel,
  InsightPills,
} from "@/components/analytics/viz";
import { RawClickLog } from "@/components/analytics/raw-click-log";
import { TrafficQualityStrip } from "@/components/analytics/traffic-quality-strip";
import { cn } from "@/lib/utils";

/*
   SharedAnalyticsView. The single source of truth for the analytics
   KPI grid + insight pills + tabbed sections. Rendered by both the
   authenticated /analytics page and the public white-label dashboard so the
   two never drift. Purely presentational: every dataset arrives as props and
   page-specific/interactive bits (country drilldown, per-link focus banner,
   live summary, conversion tiles) are injected as React nodes.
*/

export interface AnalyticsViewData {
  isLoading?: boolean;

  // KPIs
  totalClicks: number;
  uniqueVisitors: number;
  ctr: number;
  activeLinks: number;
  totalDelta?: number;
  uniqueDelta?: number;
  ctrDelta?: number;
  linksDelta?: number;
  sparkClicks?: number[];
  sparkUnique?: number[];

  // Insight pills
  insightsAnalytics?: unknown;
  topCountryName?: string;

  // Traffic
  chartData: ClickPoint[];
  range: string;
  humanClicks: number;
  botClicks: number;
  botPct: number;
  hourly?: number[][];

  // Geography
  geoData: GeoCountry[];
  countryItems: BreakdownItem[];
  citiesNode?: ReactNode;

  // Top links (shared between Traffic + Live tabs)
  topLinkItems: BreakdownItem[];
  topLinksCount: number;
  topLinksLoading?: boolean;

  // Devices
  devices: { device: string; clicks: number }[];
  browsers: { browser: string; clicks: number }[];
  operatingSystems: { os: string; clicks: number }[];
  browserItems: BreakdownItem[];
  langItems: BreakdownItem[];

  // Referrers
  referrerItems: BreakdownItem[];
  socialItems: BreakdownItem[];
  searchItems: BreakdownItem[];
  utmItems: BreakdownItem[];
  utmMediumItems: BreakdownItem[];
  darkSocialCallout?: ReactNode;

  // Conversions
  conversionsNode?: ReactNode;
  funnelStages: { name: string; value: number }[];
  funnelLoading?: boolean;
  retentionData?: unknown;
  retentionLoading?: boolean;
  cohortsData?: unknown[];
  cohortsLoading?: boolean;

  // Insights
  focusBanner?: ReactNode;
  focusAlias?: string;
  darkSocial?: unknown;
  darkSocialLoading?: boolean;
  performance?: unknown;
  performanceLoading?: boolean;
  forecast?: unknown;
  forecastLoading?: boolean;
  dailyHistory?: number[];
  resolvedML?: unknown;
  mlIsLoading?: boolean;
  alerts?: unknown[];
  alertsLoading?: boolean;
  onMarkAlertRead?: (id: string) => void;

  // Live + log
  recentClicks?: unknown[];
  recentClicksLoading?: boolean;
  liveSummaryNode?: ReactNode;
}

export interface AnalyticsViewOptions {
  /** "full" = authenticated page (all tabs, interactive). "public" = white-label. */
  variant: "full" | "public";
  /** Section visibility map (public only). Missing keys default to enabled. */
  sections?: Record<string, boolean>;
  showBots?: boolean;
  onToggleBots?: () => void;
  onCountryClick?: (c: GeoCountry) => void;
  /** Controlled active tab (auth uses it for scroll anchoring). */
  tab: string;
  onTabChange: (v: string) => void;
}

const TAB_DEFS: { key: string; label: string; icon: typeof IconChartArea; sections: string[] }[] = [
  { key: "traffic", label: "Traffic", icon: IconChartArea, sections: ["traffic", "quality", "hourly", "top_links"] },
  { key: "geo", label: "Geography", icon: IconWorld, sections: ["geo", "cities"] },
  { key: "devices", label: "Devices", icon: IconDeviceMobile, sections: ["devices", "browsers", "os", "languages"] },
  { key: "referrers", label: "Referrers", icon: IconTrendingUp, sections: ["referrers", "social", "search", "utm"] },
  { key: "conversions", label: "Conversions", icon: IconPercentage, sections: ["conversions", "funnel", "retention", "cohorts"] },
  { key: "insights", label: "Insights", icon: IconBrain, sections: ["dark_social", "performance", "forecast", "smart_insights"] },
  { key: "live", label: "Live", icon: IconBolt, sections: ["live"] },
  { key: "log", label: "Click log", icon: IconClipboardList, sections: ["click_log"] },
];

/** Tab keys visible for the given variant/sections, in display order. */
export function getVisibleAnalyticsTabs(
  variant: "full" | "public",
  sections?: Record<string, boolean>,
): string[] {
  if (variant === "full") return TAB_DEFS.map((t) => t.key);
  const show = (key: string) => (sections ?? {})[key] !== false;
  return TAB_DEFS.filter((t) => t.sections.some((s) => show(s))).map((t) => t.key);
}

export function SharedAnalyticsView({
  data,
  options,
}: {
  data: AnalyticsViewData;
  options: AnalyticsViewOptions;
}) {
  const isPublic = options.variant === "public";
  const sec = options.sections ?? {};
  // Card-level gate: full variant shows everything; public hides only explicit false.
  const show = (key: string) => (isPublic ? sec[key] !== false : true);

  const visibleTabs = TAB_DEFS.filter((t) => !isPublic || t.sections.some((s) => show(s)));

  const {
    isLoading,
    totalClicks,
    uniqueVisitors,
    ctr,
    activeLinks,
    totalDelta,
    uniqueDelta,
    ctrDelta,
    sparkClicks,
    sparkUnique,
    insightsAnalytics,
    topCountryName,
    chartData,
    range,
    humanClicks,
    botClicks,
    botPct,
    hourly,
    geoData,
    countryItems,
    citiesNode,
    topLinkItems,
    topLinksCount,
    topLinksLoading,
    devices,
    browsers,
    operatingSystems,
    browserItems,
    langItems,
    referrerItems,
    socialItems,
    searchItems,
    utmItems,
    utmMediumItems,
    darkSocialCallout,
    conversionsNode,
    funnelStages,
    funnelLoading,
    retentionData,
    retentionLoading,
    cohortsData,
    cohortsLoading,
    focusBanner,
    focusAlias,
    darkSocial,
    darkSocialLoading,
    performance,
    performanceLoading,
    forecast,
    forecastLoading,
    dailyHistory,
    resolvedML,
    mlIsLoading,
    alerts,
    alertsLoading,
    onMarkAlertRead,
    recentClicks,
    recentClicksLoading,
    liveSummaryNode,
  } = data;

  const showOverview = show("overview");

  return (
    <div className="space-y-5">
      {/* KPI grid */}
      {showOverview && (
        <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
          {isLoading ? (
            [0, 1, 2, 3].map((i) => <StatCardSkeleton key={i} index={i} />)
          ) : (
            <>
              <StatCard label="Total clicks" value={totalClicks} delta={totalDelta} sparkline={sparkClicks} icon={IconClick} accent="var(--brand)" format="compact" index={0} />
              <StatCard label="Unique visitors" value={uniqueVisitors} delta={uniqueDelta} sparkline={sparkUnique} icon={IconUsers} accent="var(--brand)" format="compact" index={1} />
              <StatCard label="Unique rate" hint="Unique visitors ÷ total clicks. 100% means every click came from a different visitor." value={ctr} delta={ctrDelta} icon={IconTarget} accent="var(--brand)" format="percent" index={2} />
              {/* No change badge: the backend's previous-period link count is the current count. */}
              <StatCard label="Active links" value={activeLinks} icon={IconLink} accent="var(--brand)" format="number" index={3} />
            </>
          )}
        </div>
      )}

      {/* Insight pills */}
      {showOverview && !isLoading && insightsAnalytics != null && totalClicks > 0 && (
        <InsightPills analytics={insightsAnalytics as never} topCountry={topCountryName} />
      )}

      <Tabs value={options.tab} onValueChange={options.onTabChange}>
        <TabsList className="sticky top-0 z-20 bg-[rgba(var(--bg-base-rgb),0.85)] backdrop-blur-md p-0 h-auto border-b border-[var(--border-subtle)] rounded-none w-full justify-start gap-0 overflow-x-auto -mx-1 px-1">
          {visibleTabs.map((t) => (
            <PageTab key={t.key} value={t.key} icon={t.icon}>{t.label}</PageTab>
          ))}
        </TabsList>

        {/* Traffic */}
        <TabsContent value="traffic" className="mt-4 space-y-4">
          {show("traffic") && (
            <ChartCard
              title="Click volume"
              subtitle="Total vs unique over the selected period"
              action={
                options.onToggleBots ? (
                  <SeriesToggle active={!!options.showBots} color={CHART_COLORS.danger} label="Bots" onClick={options.onToggleBots} />
                ) : undefined
              }
            >
              <AnimatePresence mode="wait">
                <motion.div key={`${range}-${options.showBots}`} initial={{ opacity: 0 }} animate={{ opacity: 1 }} transition={{ duration: 0.2 }} className="relative">
                  {isLoading ? (
                    <Skeleton className="h-[240px] w-full" />
                  ) : (
                    <ClickVolumeChart data={chartData} range={range} showUnique showBots={options.showBots} />
                  )}
                  {!isLoading && (
                    <ChartLegend
                      series={[
                        { color: "var(--chart-primary)", label: "Total clicks" },
                        { color: CHART_COLORS.secondary, label: "Unique visitors" },
                        ...(options.showBots ? [{ color: CHART_COLORS.danger, label: "Bots", dashed: true }] : []),
                      ]}
                    />
                  )}
                </motion.div>
              </AnimatePresence>
            </ChartCard>
          )}

          {show("quality") && !isLoading && totalClicks > 0 && (
            <TrafficQualityStrip
              human={humanClicks}
              bots={botClicks}
              botPct={botPct}
              devices={devices}
            />
          )}

          {show("hourly") || show("top_links") ? (
            <div className="grid gap-4 lg:grid-cols-[2fr_1fr]">
              {show("hourly") && (
                <ChartCard title="When do your links get clicked?" subtitle="Hourly traffic pattern across the week"
                  badge={<span className="rounded-full border border-[rgba(var(--brand-rgb),0.3)] bg-[rgba(var(--brand-rgb),0.1)] px-1.5 py-px font-mono text-[11px] font-medium uppercase tracking-wider text-[var(--brand)]">Clicks</span>}>
                  {isLoading ? <Skeleton className="h-[240px] w-full" /> : <HourlyHeatmap data={hourly} />}
                </ChartCard>
              )}
              {show("top_links") && (
                <ChartCard title="Top links" subtitle={`${topLinksCount} active`}>
                  {topLinksLoading ? <BreakdownListSkeleton rows={6} /> : <BreakdownList items={topLinkItems} limit={7} emptyState="No clicks yet" />}
                </ChartCard>
              )}
            </div>
          ) : null}
        </TabsContent>

        {/* Geography */}
        <TabsContent value="geo" className="mt-4 space-y-4">
          {show("geo") && (
            <ChartCard
              title="Global reach"
              subtitle={options.onCountryClick ? "Click distribution by country: click any country to drill down" : "Click distribution by country"}
              action={
                <span className="inline-flex items-center gap-1.5 font-mono text-[12px] tabular-nums text-[var(--text-200)]">
                  <IconWorld size={11} className="text-[rgba(var(--brand-rgb),0.7)]" />
                  {geoData.length} active region{geoData.length !== 1 ? "s" : ""}
                </span>
              }
              flush
            >
              {isLoading ? (
                <Skeleton className="h-[380px] w-full" />
              ) : (
                <div className="px-2 pb-2">
                  <GeoMap data={geoData} height={380} onCountryClick={options.onCountryClick} />
                </div>
              )}
            </ChartCard>
          )}

          <div className="grid gap-4 lg:grid-cols-2">
            {show("geo") && (
              <ChartCard title="Top countries" subtitle={options.onCountryClick ? "Click any row to drill down" : "Geographic breakdown"}>
                {isLoading ? <BreakdownListSkeleton rows={8} /> : <BreakdownList items={countryItems} limit={10} searchable searchPlaceholder="Search countries…" />}
              </ChartCard>
            )}
            {show("cities") && citiesNode}
          </div>
        </TabsContent>

        {/* Devices */}
        <TabsContent value="devices" className="mt-4 space-y-4">
          <div className="grid gap-4 sm:grid-cols-3">
            {show("devices") && (
              <ChartCard title="Device type">
                {isLoading ? <Skeleton className="h-44 w-full" /> : <DonutStat data={devices.map((d) => ({ name: d.device, value: d.clicks }))} centerLabel="Total" size={140} />}
              </ChartCard>
            )}
            {show("browsers") && (
              <ChartCard title="Browser">
                {isLoading ? <Skeleton className="h-44 w-full" /> : <DonutStat data={browsers.slice(0, 6).map((b) => ({ name: b.browser, value: b.clicks }))} centerLabel="Unique" size={140} />}
              </ChartCard>
            )}
            {show("os") && (
              <ChartCard title="Operating system">
                {isLoading ? <Skeleton className="h-44 w-full" /> : <DonutStat data={operatingSystems.slice(0, 6).map((o) => ({ name: o.os, value: o.clicks }))} centerLabel="Sessions" size={140} />}
              </ChartCard>
            )}
          </div>

          <div className="grid gap-4 lg:grid-cols-2">
            {show("browsers") && (
              <ChartCard title="Browser breakdown">
                {isLoading ? <BreakdownListSkeleton rows={6} /> : <BreakdownList items={browserItems} emptyState="No browser data yet" />}
              </ChartCard>
            )}
            {show("languages") && (
              <ChartCard title="Languages" subtitle="Top spoken locales">
                {isLoading ? <BreakdownListSkeleton rows={6} /> : <BreakdownList items={langItems} emptyState="No language data yet" />}
              </ChartCard>
            )}
          </div>
        </TabsContent>

        {/* Referrers */}
        <TabsContent value="referrers" className="mt-4 space-y-4">
          {show("referrers") && darkSocialCallout}
          <div className="grid gap-4 lg:grid-cols-2">
            {show("referrers") && (
              <ChartCard title="All sources" subtitle="Top referrers in this period">
                {isLoading ? <BreakdownListSkeleton rows={8} /> : <BreakdownList items={referrerItems} limit={10} searchable searchPlaceholder="Search referrers…" />}
              </ChartCard>
            )}
            {show("social") && (
              <ChartCard title="Social" subtitle="Traffic from social platforms">
                {isLoading ? <BreakdownListSkeleton rows={6} /> : <BreakdownList items={socialItems} emptyState="No social referrers yet" />}
              </ChartCard>
            )}
            {show("search") && (
              <ChartCard title="Search" subtitle="Search engine traffic">
                {isLoading ? <BreakdownListSkeleton rows={6} /> : <BreakdownList items={searchItems} emptyState="No search engine traffic" />}
              </ChartCard>
            )}
            {show("utm") && (
              <ChartCard title="UTM sources" subtitle="Tagged traffic only">
                {isLoading ? <BreakdownListSkeleton rows={6} /> : <BreakdownList items={utmItems} emptyState="Add UTM parameters to track campaigns" />}
              </ChartCard>
            )}
          </div>
          {show("utm") && (
            <ChartCard title="UTM mediums" subtitle="Email, CPC, organic, …">
              {isLoading ? <BreakdownListSkeleton rows={6} /> : <BreakdownList items={utmMediumItems} emptyState="No UTM medium tags yet" />}
            </ChartCard>
          )}
        </TabsContent>

        {/* Conversions */}
        <TabsContent value="conversions" className="mt-4 space-y-4">
          {conversionsNode}
          {(show("funnel") || show("retention")) && (
            <div className="grid gap-4 lg:grid-cols-[1.4fr_1fr]">
              {show("funnel") && (
                <ChartCard title="From click to customer" subtitle="How clicks become people, and how many convert">
                  {funnelLoading || isLoading ? (
                    <Skeleton className="h-[260px] w-full" />
                  ) : (
                    <ConversionJourney stages={funnelStages} />
                  )}
                </ChartCard>
              )}
              {show("retention") && (
                <ChartCard title="Retention curves" subtitle="Visitors returning each week after their first click">
                  <RetentionCurve data={retentionData as never} loading={retentionLoading} height={260} />
                </ChartCard>
              )}
            </div>
          )}
          {show("cohorts") && (
            <ChartCard title="Cohort retention" subtitle="Each row is a cohort of visitors that arrived in that period" flush>
              <div className="px-5 py-4">
                <CohortHeatmap cohorts={cohortsData as never} loading={cohortsLoading} />
              </div>
            </ChartCard>
          )}
        </TabsContent>

        {/* Insights */}
        <TabsContent value="insights" className="mt-4 space-y-4">
          {focusBanner}
          {(show("dark_social") || show("performance")) && (
            <div className="grid gap-4 lg:grid-cols-2">
              {show("dark_social") && <DarkSocialCard data={darkSocial as never} loading={darkSocialLoading} />}
              {show("performance") && <PerformanceCard data={performance as never} loading={performanceLoading} />}
            </div>
          )}
          {show("forecast") && (
            <ForecastCard data={forecast as never} history={dailyHistory} loading={forecastLoading} />
          )}
          {show("smart_insights") && (
            <ChartCard
              title="Smart insights"
              subtitle={focusAlias ? `Plain-language takeaways for /${focusAlias}` : "Plain-language takeaways for your workspace"}
              badge={<span className="inline-flex items-center gap-1 rounded-full border border-[rgba(var(--brand-rgb),0.3)] bg-[rgba(var(--brand-rgb),0.1)] px-1.5 py-px font-mono text-[11px] font-medium uppercase tracking-wider text-[var(--brand)]"><IconSparkles size={9} /> Beta</span>}
              flush
            >
              <div className="px-5 py-4">
                <MLInsights data={resolvedML as never} loading={mlIsLoading} history={dailyHistory} hideForecast />
              </div>
            </ChartCard>
          )}
          {!isPublic && (
            <ChartCard
              title="Alerts"
              subtitle={`Spike, decay, bot surge & milestones${focusAlias ? ` for /${focusAlias}` : ""}`}
              action={alerts && alerts.length > 0 ? (
                <span className="font-mono text-[12px] tabular-nums text-[var(--text-300)]">
                  {(alerts as { is_read?: boolean }[]).filter((a) => !a.is_read).length} unread
                </span>
              ) : null}
            >
              <AlertsPanel alerts={alerts as never} loading={alertsLoading} onMarkRead={onMarkAlertRead} />
            </ChartCard>
          )}
        </TabsContent>

        {/* Live */}
        <TabsContent value="live" className="mt-4 space-y-4">
          <div className="grid gap-4 lg:grid-cols-[1.4fr_1fr]">
            <ChartCard
              title="Live click stream"
              subtitle="Click events as they happen, fed by websocket + recent history"
              badge={<span className="inline-flex items-center gap-1 rounded-full border border-emerald-500/25 bg-emerald-500/10 px-1.5 py-px font-mono text-[11px] font-medium uppercase tracking-wider text-[var(--success)]"><IconActivity size={9} /> Live</span>}
            >
              <LiveClickStream initialEvents={recentClicks as never} loading={recentClicksLoading} />
            </ChartCard>
            <div className="space-y-4">
              {liveSummaryNode}
              <ChartCard title="Top links right now">
                {topLinksLoading ? <BreakdownListSkeleton rows={5} /> : <BreakdownList items={topLinkItems.slice(0, 5)} limit={5} emptyState="No active links" />}
              </ChartCard>
            </div>
          </div>
        </TabsContent>

        {/* Click log */}
        <TabsContent value="log" className="mt-4">
          <ChartCard
            title="Click log"
            subtitle="Recent click events with full metadata"
            action={<span className="font-mono text-[12px] tabular-nums text-[var(--text-300)]">{(recentClicks ?? []).length} events</span>}
          >
            <RawClickLog events={recentClicks as never} loading={recentClicksLoading} />
          </ChartCard>
        </TabsContent>
      </Tabs>
    </div>
  );
}

// Internal presentational helpers (shared by both variants)

function PageTab({
  value,
  icon: Icon,
  children,
}: {
  value: string;
  icon: typeof IconChartArea;
  children: ReactNode;
}) {
  return (
    <TabsTrigger
      value={value}
      className="data-[state=active]:bg-[rgba(var(--brand-rgb),0.06)] data-[state=active]:text-[var(--text-100)] data-[state=active]:border-[var(--brand)] rounded-none border-b-2 border-transparent px-3 py-2 text-xs font-medium text-[var(--text-300)] hover:text-[var(--text-200)] hover:bg-[rgba(var(--wash-rgb),0.02)] transition-all duration-200 whitespace-nowrap shrink-0"
    >
      <Icon size={13} className="mr-1.5 opacity-70" />
      {children}
    </TabsTrigger>
  );
}

function ChartLegend({
  series,
}: {
  series: { color: string; label: string; dashed?: boolean }[];
}) {
  return (
    <div className="mt-2 flex flex-wrap items-center gap-3 px-1 text-[12px] text-[var(--text-200)]">
      {series.map((s) => (
        <span key={s.label} className="inline-flex items-center gap-1.5">
          <span
            className={cn("inline-block h-[6px] w-[18px] rounded-full", s.dashed && "opacity-70")}
            style={{
              background: s.dashed
                ? `repeating-linear-gradient(90deg, ${s.color} 0 4px, transparent 4px 7px)`
                : s.color,
            }}
          />
          {s.label}
        </span>
      ))}
    </div>
  );
}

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
      <span className="inline-block h-1.5 w-1.5 rounded-full" style={{ background: active ? color : "rgba(255,255,255,0.15)" }} />
      {label}
    </button>
  );
}
