"use client";

import { useState } from "react";
import Link from "next/link";
import { useQuery } from "@tanstack/react-query";
import {
  IconBrain,
  IconDownload,
  IconLoader2,
  IconRefresh,
} from "@tabler/icons-react";
import { Skeleton } from "@/components/ui/skeleton";
import { UpgradeGate } from "@/components/shared/upgrade-gate";
import { ProBadge } from "@/components/billing/premium-lock";
import { downloadAnalyticsExport } from "@/components/analytics/export-csv";
import { useAppStore } from "@/lib/store";
import { useFeatureAccess } from "@/lib/hooks/use-plan-features";
import { api, queryKeys } from "@/lib/api";
import {
  ChartCard,
  CohortHeatmap,
  RetentionCurve,
  RangeTabs,
  type RangeKey,
  BreakdownList,
  BreakdownListSkeleton,
  type BreakdownItem,
  CHART_COLORS,
  ReferrerIcon,
  FunnelChart,
} from "@/components/analytics/viz";

// The cohort, retention and funnel endpoints take no filters yet, so this page
// offers none.

export default function AdvancedAnalyticsPage() {
  const [range, setRange] = useState<RangeKey>("30d");
  const [isExporting, setIsExporting] = useState(false);

  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id ?? "";

  // The whole page sits behind UpgradeGate, and cohorts/retention/funnels are
  // advanced routes server-side. The fetch gate derives from the same access
  // value as the render gate, so a free user fires no requests that could only
  // 403 (each would pop the global upgrade modal and leave empty cards behind
  // the lock).
  const advancedAccess = useFeatureAccess("advanced_analytics");
  const canFetch = advancedAccess === "granted" && !!workspaceId;

  // Real backend data: cohorts, retention, funnels, summary.
  const cohortsQuery = useQuery({
    queryKey: queryKeys.analytics.cohorts(workspaceId, range),
    queryFn: () =>
      api.analytics.cohorts({
        workspaceId,
        period: range,
      }),
    enabled: canFetch,
  });
  const cohortsData = cohortsQuery.data ?? [];
  const cohortsLoading = cohortsQuery.isLoading;

  const retentionQuery = useQuery({
    queryKey: queryKeys.analytics.retention(workspaceId, range),
    queryFn: () =>
      api.analytics.retention({
        workspaceId,
        period: range,
      }),
    enabled: canFetch,
  });
  const retentionData = retentionQuery.data;
  const retentionLoading = retentionQuery.isLoading;

  const funnelQuery = useQuery({
    queryKey: queryKeys.analytics.funnels(workspaceId, range),
    queryFn: () =>
      api.analytics.funnels({
        workspaceId,
        period: range,
      }),
    enabled: canFetch,
  });
  const funnelSteps = funnelQuery.data ?? [];
  const funnelLoading = funnelQuery.isLoading;

  // Summary still drives UTM source breakdown.
  const summaryQuery = useQuery({
    queryKey: queryKeys.analytics.summary(range, { workspaceId }),
    queryFn: () => api.analytics.summary(range, { workspaceId }),
    enabled: canFetch,
  });
  const summary = summaryQuery.data;
  const summaryLoading = summaryQuery.isLoading;

  // A failed card says so rather than "No conversion data yet" or "No UTM
  // sources yet".
  const failed = (q: { isError: boolean; data: unknown }) => q.isError && !q.data;
  const anyFetching = cohortsQuery.isFetching || retentionQuery.isFetching || funnelQuery.isFetching || summaryQuery.isFetching;
  // Refresh reloaded the cohort card only.
  const refreshAll = () => {
    void cohortsQuery.refetch();
    void retentionQuery.refetch();
    void funnelQuery.refetch();
    void summaryQuery.refetch();
  };

  const utmSourceItems: BreakdownItem[] = (summary?.secondary?.utm_sources ?? [])
    .slice(0, 12)
    .map((u) => ({
      id: (u.source ?? u.name ?? u.label) ?? "(none)",
      label: u.source ?? u.name ?? u.label ?? "Unknown",
      icon: <ReferrerIcon referrer={u.source ?? "(none)"} size={16} />,
      value: u.clicks ?? u.count ?? 0,
    }));

  const utmMediumItems: BreakdownItem[] = (
    summary?.secondary?.utm_mediums ?? []
  )
    .slice(0, 12)
    .map((u) => ({
      id: (u.medium ?? u.name ?? u.label) ?? "(none)",
      label: u.medium ?? u.name ?? u.label ?? "Unknown",
      value: u.clicks ?? u.count ?? 0,
    }));

  // The shared export helper: it sends the workspace and reports failures. This
  // opened the URL in a new tab with no workspace and said "Export started"
  // whatever happened.
  const handleExport = async () => {
    if (!workspaceId || isExporting) return;
    setIsExporting(true);
    try {
      await downloadAnalyticsExport({ workspaceId, period: range });
    } finally {
      setIsExporting(false);
    }
  };

  return (
    <UpgradeGate feature="advanced_analytics" label="Advanced analytics">
      <div className="mx-auto max-w-[1280px] space-y-5">
        {/* Header */}
        <header className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div>
            <div className="flex items-center gap-2">
              <h1 className="text-[20px] font-semibold leading-none tracking-tight text-[var(--text-100)]">
                Advanced analytics
              </h1>
              {/* The shared badge. The hand-made one coloured its text with
                  var(--accent), which is not a colour in this theme. */}
              <ProBadge />
            </div>
            <p className="mt-1 text-[12px] text-[var(--text-300)]">
              Funnel, retention and cohort analysis, with UTM breakdowns
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <RangeTabs value={range} onChange={setRange} />
            <button
              type="button"
              onClick={refreshAll}
              disabled={anyFetching}
              className="inline-flex h-7 w-7 items-center justify-center rounded-[6px] border border-[var(--border-subtle)] bg-transparent text-[var(--text-300)] transition-colors hover:bg-[rgba(var(--wash-rgb),0.04)] hover:text-[var(--text-100)] disabled:opacity-60"
              aria-label="Refresh all charts"
            >
              <IconRefresh size={12} className={anyFetching ? "animate-spin" : undefined} />
            </button>
            <button
              type="button"
              onClick={handleExport}
              disabled={isExporting}
              className="inline-flex h-7 items-center gap-1 rounded-[6px] border border-[var(--border-subtle)] bg-transparent px-2 font-mono text-[11px] uppercase tracking-wider text-[var(--text-200)] transition-colors hover:bg-[rgba(var(--wash-rgb),0.04)] hover:text-[var(--text-100)] disabled:opacity-50"
            >
              {isExporting ? (
                <IconLoader2 size={11} className="animate-spin" />
              ) : (
                <IconDownload size={11} />
              )}
              Export CSV
            </button>
          </div>
        </header>

        {/* Aggregate funnel + retention */}
        <div className="grid gap-4 lg:grid-cols-[1.4fr_1fr]">
          <ChartCard
            title="Workspace conversion funnel"
            subtitle="Human clicks → unique sessions → returners → conversions"
          >
            {funnelLoading ? (
              <Skeleton className="h-[260px] w-full" />
            ) : failed(funnelQuery) ? (
              <CardError what="the funnel" onRetry={() => { void funnelQuery.refetch(); }} retrying={funnelQuery.isFetching} />
            ) : funnelSteps.length > 0 ? (
              <FunnelChart
                stages={funnelSteps.map((s) => ({
                  name: s.name,
                  value: s.value,
                }))}
              />
            ) : (
              <div className="py-10 text-center text-[12px] text-[var(--text-300)]">
                No conversion data yet
              </div>
            )}
          </ChartCard>

          <ChartCard
            title="Retention curves"
            subtitle="Visitors returning each week after their first click"
          >
            {failed(retentionQuery) ? (
              <CardError what="retention" onRetry={() => { void retentionQuery.refetch(); }} retrying={retentionQuery.isFetching} />
            ) : (
              <RetentionCurve
                data={retentionData}
                loading={retentionLoading}
                height={260}
              />
            )}
          </ChartCard>
        </div>

        {/* Cohort retention. The "Live" badge is gone: the table is fetched
            once per range, not streamed. */}
        <ChartCard
          title="Cohort retention"
          subtitle="Each row is a cohort of visitors that arrived in that period"
          flush
        >
          <div className="px-5 py-4">
            {failed(cohortsQuery) ? (
              <CardError what="cohorts" onRetry={() => { void cohortsQuery.refetch(); }} retrying={cohortsQuery.isFetching} />
            ) : (
              <CohortHeatmap cohorts={cohortsData} loading={cohortsLoading} />
            )}
          </div>
        </ChartCard>

        {/* UTM breakdowns */}
        <div className="grid gap-4 lg:grid-cols-2">
          <ChartCard
            title="UTM sources"
            subtitle="Source parameter from tagged links"
          >
            {summaryLoading ? (
              <BreakdownListSkeleton rows={8} />
            ) : failed(summaryQuery) ? (
              <CardError what="UTM sources" onRetry={() => { void summaryQuery.refetch(); }} retrying={summaryQuery.isFetching} />
            ) : (
              <BreakdownList
                items={utmSourceItems}
                limit={10}
                searchable
                emptyState="No UTM sources yet"
              />
            )}
          </ChartCard>
          <ChartCard
            title="UTM mediums"
            subtitle="Medium parameter (email, cpc, social, …)"
          >
            {summaryLoading ? (
              <BreakdownListSkeleton rows={8} />
            ) : failed(summaryQuery) ? (
              <CardError what="UTM mediums" onRetry={() => { void summaryQuery.refetch(); }} retrying={summaryQuery.isFetching} />
            ) : (
              <BreakdownList
                items={utmMediumItems}
                limit={10}
                searchable
                emptyState="No UTM mediums yet"
              />
            )}
          </ChartCard>
        </div>

        {/* Hint */}
        <div className="flex items-start gap-3 rounded-[10px] border border-dashed border-[var(--border-subtle)] bg-[var(--bg-overlay)] p-4">
          <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-[8px] bg-violet-500/10 ring-1 ring-violet-500/20">
            <IconBrain size={14} style={{ color: "var(--chart-primary)" }} />
          </span>
          <div>
            <p className="text-[12px] font-medium text-[var(--text-100)]">
              Looking for per-link ML insights?
            </p>
            <p className="mt-0.5 text-[12px] text-[var(--text-300)]">
              Open any link from{" "}
              <Link
                href="/analytics"
                className="font-medium text-[var(--text-100)] underline underline-offset-2 hover:text-[var(--brand)]"
              >
                Analytics
              </Link>
              {" "}and switch to its Insights tab for the trend, forecast,
              peer ranking and dark-social breakdown of that link.
            </p>
          </div>
        </div>
      </div>
    </UpgradeGate>
  );
}

function CardError({ what, onRetry, retrying }: { what: string; onRetry: () => void; retrying: boolean }) {
  return (
    <div role="alert" className="flex flex-col items-center justify-center gap-2 py-10 text-center">
      <p className="text-[12px] text-[var(--text-200)]">Couldn&apos;t load {what}.</p>
      <button
        type="button"
        onClick={onRetry}
        disabled={retrying}
        className="focus-ring inline-flex h-7 items-center gap-1 rounded-[6px] border border-[var(--border-subtle)] px-2 text-[12px] text-[var(--text-200)] hover:bg-[rgba(var(--wash-rgb),0.04)] hover:text-[var(--text-100)] disabled:opacity-60"
      >
        <IconRefresh size={12} className={retrying ? "animate-spin" : undefined} /> Try again
      </button>
    </div>
  );
}
