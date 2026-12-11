"use client";

/**
 * Revenue.
 *
 * The point of this screen is not the MRR number, that is one line. It is the
 * at-risk list: a failed renewal puts a subscription into `past_due`, the
 * customer keeps their access through the dunning grace, and unless somebody
 * looks, the first anyone hears about it is the cancellation. Those rows are
 * pinned to the top for that reason.
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  EmptyState, LoadingBlock, Panel, Pill, Segmented, StatTile, Table, Td, Th, Tr,
  relativeTime, subscriptionTone,
} from "@/components/admin/ui";

// One format for every dollar figure ("$1,240" sat next to "$1240/mo").
const usd = new Intl.NumberFormat("en-US", { style: "currency", currency: "USD", maximumFractionDigits: 0 });

type Revenue = Awaited<ReturnType<typeof api.admin.revenue>>;
type Row = Revenue["subscriptions"][number];
type Filter = "atrisk" | "paying" | "all";

export default function AdminRevenuePage() {
  const [data, setData] = useState<Revenue | null>(null);
  const [loading, setLoading] = useState(true);
  const [filter, setFilter] = useState<Filter>("paying");
  const [search, setSearch] = useState("");

  const load = useCallback(() => {
    setLoading(true);
    api.admin
      .revenue()
      .then(setData)
      .catch((e) => toast.error(e instanceof Error ? e.message : "Failed to load revenue"))
      .finally(() => setLoading(false));
  }, []);

  useEffect(() => {
    load();
  }, [load]);

  const rows = useMemo(() => {
    const all = data?.subscriptions ?? [];
    const q = search.trim().toLowerCase();
    const matched = q
      ? all.filter(
          (s) =>
            s.ownerEmail.toLowerCase().includes(q) ||
            s.workspaceName.toLowerCase().includes(q) ||
            s.workspaceSlug.toLowerCase().includes(q) ||
            s.subscriptionId.toLowerCase().includes(q)
        )
      : all;
    const byFilter =
      filter === "atrisk"
        ? matched.filter((s) => s.atRisk)
        : filter === "paying"
          ? matched.filter((s) => s.entitled)
          : matched;
    // At-risk first, then largest, so the rows that need action are never below
    // the fold.
    return [...byFilter].sort((a, b) => {
      if (a.atRisk !== b.atRisk) return a.atRisk ? -1 : 1;
      return b.monthlyUsd - a.monthlyUsd;
    });
  }, [data, filter, search]);

  const counts = useMemo(() => {
    const all = data?.subscriptions ?? [];
    return {
      atrisk: all.filter((s) => s.atRisk).length,
      paying: all.filter((s) => s.entitled).length,
      all: all.length,
    };
  }, [data]);

  return (
    <div className="space-y-6">
      <div className="flex items-end justify-between gap-4">
        <div>
          <h1 className="text-[17px] font-medium text-[#EDEDED]">Revenue</h1>
          <p className="mt-0.5 text-[12px] text-[#8F8F8F]">{data?.basis ?? "Subscriptions and recurring revenue."}</p>
        </div>
        <Button size="sm" variant="outline" onClick={load} disabled={loading}>
          Refresh
        </Button>
      </div>

      {loading ? (
        <LoadingBlock label="Loading revenue" />
      ) : !data ? (
        <EmptyState title="Revenue is unavailable" description="The endpoint returned an error. Check Health." />
      ) : (
        <>
          <div className="grid grid-cols-2 gap-3 md:grid-cols-5">
            <StatTile label="MRR (est.)" value={usd.format(data.mrr)} hint="list price, pre-tax" />
            <StatTile label="ARR (est.)" value={usd.format(data.arr)} />
            <StatTile label="Paying" value={counts.paying} />
            <StatTile
              label="At risk"
              value={data.atRiskCount}
              tone={data.atRiskCount > 0 ? "warn" : "default"}
              hint={data.atRiskMrr > 0 ? `${usd.format(data.atRiskMrr)}/mo exposed` : undefined}
            />
            <StatTile
              label="Churned 30d"
              value={data.churned30d}
              tone={data.churned30d > 0 ? "bad" : "default"}
              hint={`+${data.newPaid30d} new`}
            />
          </div>

          {data.atRiskCount > 0 && (
            <Panel
              tone="warn"
              title="Payments needing attention"
              description="past_due keeps access through the dunning grace, so these customers do not know anything is wrong yet. A card that failed once usually succeeds on a nudge."
            >
              <ul className="space-y-1.5">
                {data.subscriptions
                  .filter((s) => s.atRisk)
                  .map((s) => (
                    <li key={s.workspaceId} className="flex items-center justify-between gap-3 text-[12px]">
                      <span className="truncate text-[#EDEDED]">
                        {s.ownerEmail || s.workspaceName || s.workspaceId}
                      </span>
                      <span className="flex shrink-0 items-center gap-2">
                        <Pill tone={subscriptionTone(s.status)}>{s.status.replace("_", " ")}</Pill>
                        {s.cancelAtPeriodEnd && <Pill tone="bad">cancels at period end</Pill>}
                        <span className="tabnum text-[#8F8F8F]">${s.monthlyUsd}/mo</span>
                      </span>
                    </li>
                  ))}
              </ul>
            </Panel>
          )}

          <Panel
            title="Subscriptions"
            actions={
              <div className="flex items-center gap-2">
                <Input
                  placeholder="Search email, workspace, sub id"
                  aria-label="Search subscriptions"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  className="h-8 w-full text-[12px] sm:w-56"
                />
                <Segmented<Filter>
                  value={filter}
                  onChange={setFilter}
                  options={[
                    { value: "atrisk", label: "At risk", count: counts.atrisk },
                    { value: "paying", label: "Paying", count: counts.paying },
                    { value: "all", label: "All", count: counts.all },
                  ]}
                />
              </div>
            }
            bodyClassName="px-0 py-0"
          >
            {rows.length === 0 ? (
              <EmptyState
                title="No subscriptions here"
                description={
                  counts.all === 0
                    ? "Nobody has subscribed yet. Once Paddle sends its first subscription.created webhook, the row appears here."
                    : "Nothing matches this filter."
                }
              />
            ) : (
              <Table
                head={
                  <>
                    <Th>Customer</Th>
                    <Th>Plan</Th>
                    <Th>Status</Th>
                    <Th>Cycle</Th>
                    <Th className="text-right">MRR</Th>
                    <Th>Renews</Th>
                    <Th />
                  </>
                }
              >
                {rows.map((s) => (
                  <SubRow key={`${s.workspaceId}-${s.subscriptionId}`} s={s} />
                ))}
              </Table>
            )}
          </Panel>

          <Panel title="Breakdown">
            <div className="grid gap-6 md:grid-cols-2">
              <div>
                <p className="mb-2 text-[12px] uppercase tracking-wide text-[#6B6B6B]">By plan</p>
                {Object.keys(data.countByPlan).length === 0 ? (
                  <p className="text-[12px] text-[#6B6B6B]">No paid plans active.</p>
                ) : (
                  Object.entries(data.countByPlan).map(([plan, n]) => (
                    <div key={plan} className="flex justify-between border-b border-white/[0.04] py-1.5 last:border-0">
                      <span className="text-[12px] capitalize text-[#EDEDED]">{plan}</span>
                      <span className="tabnum text-[12px] text-[#8F8F8F]">
                        {n} · {usd.format(data.mrrByPlan[plan] ?? 0)}/mo
                      </span>
                    </div>
                  ))
                )}
              </div>
              <div>
                <p className="mb-2 text-[12px] uppercase tracking-wide text-[#6B6B6B]">By status</p>
                {Object.keys(data.countByStatus).length === 0 ? (
                  <p className="text-[12px] text-[#6B6B6B]">No subscription rows.</p>
                ) : (
                  Object.entries(data.countByStatus).map(([status, n]) => (
                    <div key={status} className="flex justify-between border-b border-white/[0.04] py-1.5 last:border-0">
                      <span className="text-[12px] text-[#EDEDED]">{status.replace("_", " ")}</span>
                      <span className="tabnum text-[12px] text-[#8F8F8F]">{n}</span>
                    </div>
                  ))
                )}
              </div>
            </div>
          </Panel>
        </>
      )}
    </div>
  );
}

function SubRow({ s }: { s: Row }) {
  return (
    <Tr>
      <Td className="max-w-[240px]">
        <div className="truncate text-[#EDEDED]">{s.ownerEmail || "—"}</div>
        <div className="truncate text-[12px] text-[#6B6B6B]">{s.workspaceName || s.workspaceSlug}</div>
      </Td>
      <Td>
        <span className="capitalize">{s.plan}</span>
        {/* A row with no provider subscription id was written by a script, not
            paid for. Marking it stops a free grant being read as revenue. */}
        {s.synthetic && (
          <Pill tone="neutral" className="ml-2">
            granted
          </Pill>
        )}
      </Td>
      <Td>
        <Pill tone={subscriptionTone(s.status)}>{s.status.replace("_", " ")}</Pill>
        {s.cancelAtPeriodEnd && (
          <Pill tone="bad" className="ml-1.5">
            ending
          </Pill>
        )}
      </Td>
      <Td className="text-[#8F8F8F]">{s.billingCycle}</Td>
      <Td className="tabnum text-right">{s.entitled ? usd.format(s.monthlyUsd) : "—"}</Td>
      <Td className="text-[#8F8F8F]">
        {s.currentPeriodEnd
          ? typeof s.daysToRenewal === "number" && s.daysToRenewal >= 0
            ? `in ${s.daysToRenewal}d`
            : relativeTime(s.currentPeriodEnd)
          : "—"}
      </Td>
      <Td>
        <Link
          href={`/admin/workspaces?search=${encodeURIComponent(s.workspaceSlug || s.workspaceName)}`}
          className="text-[12px] text-[#8F8F8F] underline-offset-2 hover:text-[#EDEDED] hover:underline"
        >
          Workspace
        </Link>
      </Td>
    </Tr>
  );
}
