"use client";

import { useEffect, useState, Suspense } from "react";
import { useQuery } from "@tanstack/react-query";
import { useSearchParams } from "next/navigation";
import { motion } from "framer-motion";
import Link from "next/link";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { KpiCard, KpiSkeleton } from "@/components/dashboard/kpi-card";
import { ActivityFeed } from "@/components/dashboard/activity-feed";
import { RealtimeStrip } from "@/components/dashboard/realtime-strip";
import { ClickChart } from "@/components/shared/click-chart";
import { EmptyState } from "@/components/shared/empty-state";
import { NewLinkSheet } from "@/components/links/new-link-sheet";
import { DashboardTourStarter } from "@/components/onboarding/dashboard-tour-starter";
import { useTour } from "@/components/onboarding/tour-provider";
import { productTour, PRODUCT_TOUR_ID } from "@/components/onboarding/product-tour";
import { CountryFlag } from "@/components/analytics/country-flag";
import { useUpgrade } from "@/components/billing/premium-lock";
import { api, queryKeys } from "@/lib/api";
import { useAppStore } from "@/lib/store";
import { usePlanFeatures } from "@/lib/hooks/use-plan-features";
import { currentPlanLabel } from "@/lib/feature-min-plan";
import {
  IconArrowRight, IconBolt, IconChartLine, IconClick, IconKey,
  IconLink, IconMapPin, IconPlug, IconPlus, IconRefresh, IconStar, IconTrendingUp,
} from "@tabler/icons-react";

type DashboardPeriod = "7d" | "30d" | "90d" | "12m";

const PERIOD_OPTIONS: DashboardPeriod[] = ["7d", "30d", "90d", "12m"];

/** Days the backend's parseDays maps each period to. */
const PERIOD_DAYS: Record<DashboardPeriod, number> = {
  "7d": 7,
  "30d": 30,
  "90d": 90,
  "12m": 365,
};

function pctChange(curr?: number, prev?: number): number | undefined {
  if (curr === undefined || prev === undefined || prev === 0) return undefined;
  return Number((((curr - prev) / prev) * 100).toFixed(1));
}

// Isolated so useSearchParams() lives inside a Suspense boundary.
function TourStarter() {
  const searchParams = useSearchParams();
  const { startTour } = useTour();

  useEffect(() => {
    if (searchParams.get("tour") !== "true") return;
    // The same config the automatic starter uses (dashboard-tour-starter.tsx), imported
    // rather than restated, so ?tour=true shows the same content as the first-run tour.
    //
    // `once: true` is honoured by startTour, so an explicit ?tour=true replay clears the
    // completion first; otherwise "run the tour again" would do nothing for anyone who had
    // already seen it.
    const timer = setTimeout(() => {
      try {
        const seen = JSON.parse(localStorage.getItem("trims-completed-tours") ?? "[]") as string[];
        localStorage.setItem(
          "trims-completed-tours",
          JSON.stringify(seen.filter((t) => t !== PRODUCT_TOUR_ID)),
        );
      } catch {
        // Storage unavailable. The tour still starts if it has never been completed.
      }
      startTour(productTour);
    }, 500);
    return () => clearTimeout(timer);
  }, [searchParams, startTour]);

  return null;
}

export default function DashboardPage() {
  const { activeWorkspace } = useAppStore();
  const [period, setPeriod] = useState<DashboardPeriod>("30d");
  const workspaceId = activeWorkspace?.id;
  const { plan } = usePlanFeatures();
  const openUpgrade = useUpgrade();

  const {
    data: analytics,
    isLoading: analyticsLoading,
    isError: analyticsError,
    refetch: refetchAnalytics,
    isFetching: analyticsFetching,
  } = useQuery({
    queryKey: queryKeys.analytics.summary(period, { workspaceId }),
    queryFn: () => api.analytics.summary(period, { workspaceId }),
    enabled: !!workspaceId,
    staleTime: 60 * 1000,
  });

  const { data: linksData, isLoading: linksLoading } = useQuery({
    queryKey: queryKeys.links.list({ workspaceId, limit: 1 }),
    queryFn: () => api.links.list({ limit: 1, workspaceId }),
    enabled: !!workspaceId,
  });

  const { data: activityItems, isLoading: activityLoading } = useQuery({
    queryKey: queryKeys.activity.list(20),
    queryFn: () => api.activity.list({ limit: 20, workspaceId: activeWorkspace?.id ?? "" }),
    enabled: !!activeWorkspace?.id,
    staleTime: 30_000,
  });

  const hasLinks = (linksData?.total ?? 0) > 0;
  const chartData = analytics?.daily?.length
    ? analytics.daily.map((d) => ({ date: d.date, clicks: d.clicks, unique: d.unique_visitors }))
    : [];
  const topCountry = analytics?.countries?.[0]?.country || "—";
  // Deltas only when the response carried a previous period with traffic.
  const clicksDelta = pctChange(analytics?.totalClicks, analytics?.prevPeriod?.totalClicks);
  const uniqueDelta = pctChange(analytics?.uniqueVisitors, analytics?.prevPeriod?.uniqueVisitors);
  // The backend clamps the window to the plan's retention (period_days).
  // activeLinks > 0: the no-links response hardcodes period_days to 30.
  const servedDays = analytics?.periodDays ?? 0;
  // Prefer the backend's history_limited flag; derive it from period_days only
  // when an older backend omits the flag.
  const historyLimited =
    typeof analytics?.historyLimited === "boolean"
      ? analytics.historyLimited
      : !!analytics &&
        (analytics.activeLinks ?? 0) > 0 &&
        servedDays > 0 &&
        servedDays < PERIOD_DAYS[period];

  // Empty state
  if (!hasLinks && !linksLoading) {
    return (
      <>
        <div className="max-w-2xl mx-auto py-12">
          <EmptyState
            variant="links"
            title="Welcome to TRIMS"
            description="Create your first short link to start tracking clicks and measuring performance."
          >
            <NewLinkSheet>
              <Button className="gap-2 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] font-medium mt-2">
                <IconPlus className="h-4 w-4" />
                Create your first link
              </Button>
            </NewLinkSheet>
          </EmptyState>
          <DashboardTourStarter />
        </div>
        <Suspense fallback={null}>
          <TourStarter />
        </Suspense>
      </>
    );
  }

  return (
    <motion.div
      initial={{ opacity: 0, y: 4 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.2 }}
      className="space-y-5"
    >
      {/* Page header. On a phone the title and the New link button live in the top bar, so this row
          is just the period picker: full width, four equal segments. */}
      <header className="flex flex-col gap-3 md:flex-row md:items-end md:justify-between">
        <div className="hidden min-w-0 md:block">
          <h1 className="text-2xl font-bold tracking-tight text-[var(--text-100)]">Overview</h1>
          <p className="text-sm text-[var(--text-300)] mt-1">
            A pulse of your workspace: clicks, links, and where the traffic is coming from.
          </p>
        </div>
        <div className="flex items-center gap-2 md:shrink-0">
          {/* The period applies to every card on the page, so it lives here
              rather than inside the click chart. */}
          <div
            role="radiogroup"
            aria-label="Period"
            className="grid h-10 w-full grid-cols-4 items-stretch rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-overlay)] p-1 md:inline-flex md:h-9 md:w-auto md:rounded-md md:bg-transparent md:p-0.5"
          >
            {PERIOD_OPTIONS.map((option) => (
              <button
                key={option}
                type="button"
                role="radio"
                aria-checked={period === option}
                onClick={() => setPeriod(option)}
                className={
                  // Phone: the product's segmented-control convention, a raised white
                  // pill in a recessed track. Desktop keeps its existing look.
                  "rounded-[6px] px-2.5 text-[13px] font-medium transition-colors md:h-full md:rounded-[5px] md:text-xs " +
                  (period === option
                    ? "bg-[var(--bg-elevated)] text-[var(--text-100)] shadow-sm md:bg-[var(--bg-overlay)] md:shadow-none"
                    : "text-[var(--text-300)] hover:text-[var(--text-100)]")
                }
              >
                {option}
              </button>
            ))}
          </div>
          <NewLinkSheet>
            <Button
              data-tour="new-link"
              size="sm"
              className="hidden h-9 gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] font-medium shrink-0 px-3 md:inline-flex"
            >
              <IconPlus className="h-4 w-4" />
              New link
            </Button>
          </NewLinkSheet>
        </div>
      </header>

      {/* Realtime strip */}
      <RealtimeStrip workspaceId={activeWorkspace?.id} />

      {analyticsError && !analyticsLoading && (
        <div
          role="alert"
          className="flex flex-col gap-2 rounded-[10px] border border-red-500/25 bg-red-500/[0.06] px-4 py-3 sm:flex-row sm:items-center sm:justify-between"
        >
          <p className="text-[12px] text-[var(--text-200)]">
            Couldn&apos;t load workspace analytics. The numbers below may be missing.
          </p>
          <Button
            variant="outline"
            size="sm"
            onClick={() => void refetchAnalytics()}
            disabled={analyticsFetching}
            className="h-7 gap-1 self-start text-[12px] sm:self-auto"
          >
            <IconRefresh className="h-3.5 w-3.5" />
            {analyticsFetching ? "Retrying…" : "Retry"}
          </Button>
        </div>
      )}

      {historyLimited && (
        <div className="flex flex-col gap-2 rounded-[10px] border border-amber-500/25 bg-amber-500/[0.06] px-4 py-2.5 sm:flex-row sm:items-center sm:justify-between">
          <p className="text-[12px] text-[var(--text-200)]">
            {currentPlanLabel(plan)} plan shows the last {servedDays} days: upgrade for full history.
          </p>
          {/* Opens the plan picker, as on the Analytics page, rather than the billing page. */}
          <button
            type="button"
            onClick={() => openUpgrade({ feature: "advanced_analytics" })}
            className="inline-flex h-7 shrink-0 items-center gap-1 self-start rounded-[6px] border border-amber-500/30 px-2 font-mono text-[11px] uppercase tracking-wider text-[var(--warning)] transition-colors hover:bg-amber-500/10 sm:self-auto"
          >
            Upgrade
          </button>
        </div>
      )}

      {/* KPI Cards: mobile-first 2 cols, then 4 on lg */}
      <div className="grid gap-3 grid-cols-2 lg:grid-cols-4" data-tour="kpi-cards">
        {analyticsLoading ? (
          <>
            <KpiSkeleton />
            <KpiSkeleton />
            <KpiSkeleton />
            <KpiSkeleton />
          </>
        ) : (
          <>
            <KpiCard
              title="Total clicks"
              value={analyticsError ? "—" : analytics?.totalClicks ?? 0}
              icon={IconClick}
              delta={clicksDelta}
              deltaLabel="vs last period"
              index={0}
            />
            <KpiCard
              title="Links created"
              value={linksData?.total ?? 0}
              icon={IconLink}
              deltaLabel="total"
              index={1}
            />
            <KpiCard
              title="Unique visitors"
              value={analyticsError ? "—" : analytics?.uniqueVisitors ?? 0}
              icon={IconTrendingUp}
              delta={uniqueDelta}
              deltaLabel="vs last period"
              index={2}
            />
            <KpiCard
              title="Top country"
              value={topCountry}
              icon={IconMapPin}
              leading={
                // A flag only for a real country; "Unknown" or a blank row would
                // otherwise get the two-letter fallback tile.
                analytics?.countries?.[0]?.country &&
                !/^(unknown|—|-)$/i.test(analytics.countries[0].country.trim()) ? (
                  <CountryFlag
                    code={analytics.countries[0].country_code}
                    name={analytics.countries[0].country}
                    size="sm"
                  />
                ) : undefined
              }
              subtitle={analytics?.countries?.[0] ? `${analytics.countries[0].pct}% of traffic` : "No data yet"}
              index={3}
            />
          </>
        )}
      </div>

      {/* Chart + Top Links side-by-side on lg */}
      <div className="grid gap-3 lg:grid-cols-5">
        {/* Click Chart */}
        <Card className="lg:col-span-3 border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
          <CardContent className="p-5">
            <div className="flex items-start justify-between gap-3 mb-2">
              <div className="flex items-center gap-2.5 min-w-0">
                <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                  <IconChartLine className="h-4 w-4" />
                </div>
                <div className="min-w-0">
                  <h3 className="text-sm font-semibold text-[var(--text-100)]">Click trends</h3>
                  <p className="text-[12px] text-[var(--text-300)] mt-0.5">Real click and visitor activity</p>
                </div>
              </div>
            </div>
            <div className="h-[240px]">
              <ClickChart data={chartData} period={period} />
            </div>
          </CardContent>
        </Card>

        <TopLinksCard workspaceId={workspaceId} period={period} className="lg:col-span-2" />
      </div>

      {/* Activity + Discover */}
      <div className="grid gap-3 lg:grid-cols-5">
        <div className="lg:col-span-3">
          <ActivityFeed items={activityItems as any} loading={activityLoading} />
        </div>
        <div className="lg:col-span-2">
          <DiscoverList />
        </div>
      </div>

      <DashboardTourStarter />
      <Suspense fallback={null}>
        <TourStarter />
      </Suspense>
    </motion.div>
  );
}

// Top Links card

function TopLinksCard({
  workspaceId, period, className,
}: {
  workspaceId?: string;
  period: "7d" | "30d" | "90d" | "12m";
  className?: string;
}) {
  const { data: topLinks, isLoading } = useQuery({
    queryKey: queryKeys.analytics.topLinks(workspaceId, period, 5),
    queryFn: () => api.analytics.topLinks({ period, limit: 5, workspaceId }),
    enabled: !!workspaceId,
    staleTime: 60_000,
  });

  return (
    <Card className={`border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)] ${className ?? ""}`}>
      <CardContent className="p-5">
        <div className="flex items-center gap-2.5 mb-3">
          <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
            <IconStar className="h-4 w-4" />
          </div>
          <div className="min-w-0">
            <h3 className="text-sm font-semibold text-[var(--text-100)]">Top links</h3>
            <p className="text-[12px] text-[var(--text-300)] mt-0.5">Most clicked this period</p>
          </div>
        </div>

        <div className="divide-y divide-[var(--border-subtle)]">
          {isLoading ? (
            Array.from({ length: 5 }).map((_, i) => (
              <div key={i} className="flex items-center justify-between py-2">
                <div className="h-3 w-32 rounded bg-[var(--bg-overlay)] shimmer" />
                <div className="h-3 w-12 rounded bg-[var(--bg-overlay)] shimmer" />
              </div>
            ))
          ) : topLinks && topLinks.length > 0 ? (
            topLinks.map((link, i) => (
              <div key={link.alias} className="flex items-center justify-between gap-3 py-2">
                <div className="flex items-center gap-2.5 min-w-0">
                  <span className="text-[11px] font-mono text-[var(--text-400)] w-3 shrink-0">{i + 1}</span>
                  <Link
                    href={`/analytics/${link.alias}`}
                    className="text-sm font-medium text-[var(--text-100)] hover:text-[var(--brand)] transition-colors truncate"
                  >
                    /{link.alias}
                  </Link>
                </div>
                <span className="text-xs text-[var(--text-300)] tabular-nums shrink-0">
                  {link.clicks.toLocaleString()}
                </span>
              </div>
            ))
          ) : (
            <p className="text-xs text-[var(--text-300)] py-6 text-center">No link data yet</p>
          )}
        </div>
      </CardContent>
    </Card>
  );
}

// Discover list (compact, side-column)

const DISCOVER_TILES = [
  {
    title: "Send events to your stack",
    description: "Signed webhooks for link, lead and sale events, delivered to any HTTPS endpoint you run.",
    href: "/webhooks",
    icon: IconPlug,
  },
  {
    title: "Build with the API",
    description: "Issue scoped tokens and shorten links from your own apps.",
    href: "/api-tokens",
    icon: IconKey,
  },
  {
    title: "Automate with workflows",
    description: "Run actions when a link is created or a lead or sale is tracked.",
    href: "/workflows",
    icon: IconBolt,
  },
] as const;

function DiscoverList() {
  return (
    <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)] h-full">
      <CardContent className="p-5">
        <div className="flex items-start justify-between gap-3 mb-3">
          <div className="min-w-0">
            <h3 className="text-sm font-semibold text-[var(--text-100)]">Get more from TRIMS</h3>
            <p className="text-[12px] text-[var(--text-300)] mt-0.5">Extend your workspace.</p>
          </div>
          <Link
            href="/connect"
            className="text-[12px] text-[var(--text-300)] hover:text-[var(--text-100)] inline-flex items-center gap-0.5 shrink-0"
          >
            All <IconArrowRight className="h-3 w-3" />
          </Link>
        </div>

        <div className="divide-y divide-[var(--border-subtle)]">
          {DISCOVER_TILES.map((tile) => (
            <Link
              key={tile.href}
              href={tile.href}
              className="group flex items-center gap-3 py-2.5 first:pt-0 last:pb-0"
            >
              <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-md bg-[var(--bg-overlay)] text-[var(--text-200)] group-hover:bg-[rgba(var(--brand-rgb),0.1)] group-hover:text-[var(--brand)] transition-colors">
                <tile.icon className="h-4 w-4" />
              </div>
              <div className="min-w-0 flex-1">
                <p className="text-sm font-medium text-[var(--text-100)]">{tile.title}</p>
                <p className="text-[12px] text-[var(--text-300)] leading-snug line-clamp-2">{tile.description}</p>
              </div>
              <IconArrowRight className="h-3.5 w-3.5 text-[var(--text-400)] group-hover:text-[var(--brand)] group-hover:translate-x-0.5 transition-all shrink-0" />
            </Link>
          ))}
        </div>
      </CardContent>
    </Card>
  );
}
