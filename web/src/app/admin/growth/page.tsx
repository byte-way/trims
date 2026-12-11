"use client";

/**
 * Growth.
 *
 * The overview's totals say how much has accumulated. These say whether it is
 * still happening: signups over time, activation, and free-to-paid conversion.
 *
 * Activation is defined as "has created at least one link that still exists".
 * For a link shortener that is the only useful definition of a user who got
 * value; an account with no links signed up and left. The rate is the number to
 * watch, because it is the one a founder can move.
 */

import { useCallback, useEffect, useState } from "react";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { Button } from "@/components/ui/button";
import {
  EmptyState, LoadingBlock, Panel, Pill, Segmented, StatTile, Table, Td, Th, Tr,
} from "@/components/admin/ui";

type Growth = Awaited<ReturnType<typeof api.admin.growth>>;

export default function AdminGrowthPage() {
  const [data, setData] = useState<Growth | null>(null);
  const [loading, setLoading] = useState(true);
  const [days, setDays] = useState<30 | 60 | 90>(30);

  const load = useCallback((d: number) => {
    setLoading(true);
    api.admin
      .growth(d)
      .then(setData)
      .catch((e) => toast.error(e instanceof Error ? e.message : "Failed to load growth"))
      .finally(() => setLoading(false));
  }, []);

  useEffect(() => {
    load(days);
  }, [load, days]);

  const wowDelta =
    data && data.signupsPrev7d > 0
      ? Math.round(((data.signups7d - data.signupsPrev7d) / data.signupsPrev7d) * 100)
      : null;

  const peak = data ? Math.max(1, ...data.signupSeries.map((p) => p.count)) : 1;

  return (
    <div className="space-y-6">
      <div className="flex items-end justify-between gap-4">
        <div>
          <h1 className="text-[17px] font-medium text-[#EDEDED]">Growth</h1>
          <p className="mt-0.5 text-[12px] text-[#8F8F8F]">
            {data?.excludes ?? "Signups, activation and conversion."}
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Segmented<"30" | "60" | "90">
            value={String(days) as "30" | "60" | "90"}
            onChange={(v) => setDays(Number(v) as 30 | 60 | 90)}
            options={[
              { value: "30", label: "30d" },
              { value: "60", label: "60d" },
              { value: "90", label: "90d" },
            ]}
          />
          <Button size="sm" variant="outline" onClick={() => load(days)} disabled={loading}>
            Refresh
          </Button>
        </div>
      </div>

      {loading && !data ? (
        <LoadingBlock label="Loading growth" />
      ) : !data ? (
        <EmptyState title="Growth is unavailable" />
      ) : (
        <>
          <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
            <StatTile
              label="Signups (7d)"
              value={data.signups7d}
              hint={
                wowDelta === null
                  ? `vs ${data.signupsPrev7d} prior week`
                  : `${wowDelta >= 0 ? "+" : ""}${wowDelta}% vs prior week`
              }
              tone={wowDelta === null ? "default" : wowDelta >= 0 ? "good" : "warn"}
            />
            <StatTile
              label="Activation"
              value={`${data.activationRate.toFixed(0)}%`}
              hint={`${data.activatedUsers} of ${data.totalUsers} made a link`}
              tone={data.activationRate >= 40 ? "good" : data.activationRate >= 20 ? "warn" : "bad"}
            />
            <StatTile
              label="Free → paid"
              value={`${data.paidConversionRate.toFixed(1)}%`}
              hint={`${data.paidWorkspaces} of ${data.totalWorkspaces} workspaces`}
            />
            <StatTile
              label="Active workspaces"
              value={data.workspacesWithLinks}
              hint={`of ${data.totalWorkspaces} total`}
            />
          </div>

          <Panel
            title={`Signups per day · last ${data.days} days`}
            description="Gap-filled, so a day with no signups is drawn as zero rather than skipped."
          >
            {data.signupSeries.length === 0 ? (
              <EmptyState title="No signup data in this window" />
            ) : (
              <>
                <div className="flex h-32 items-end gap-[2px]">
                  {data.signupSeries.map((p) => (
                    <div
                      key={p.date}
                      className="group relative flex-1"
                      title={`${p.date}: ${p.count} signup${p.count === 1 ? "" : "s"}`}
                    >
                      <div
                        className={
                          p.count > 0
                            ? "w-full rounded-t-[2px] bg-white/70 transition-colors group-hover:bg-white"
                            : "w-full rounded-t-[2px] bg-white/[0.06]"
                        }
                        style={{ height: `${Math.max(2, (p.count / peak) * 100)}%` }}
                      />
                    </div>
                  ))}
                </div>
                <div className="mt-2 flex justify-between text-[11px] text-[#6B6B6B]">
                  <span>{data.signupSeries[0]?.date}</span>
                  <span className="tabnum">peak {peak}/day</span>
                  <span>{data.signupSeries[data.signupSeries.length - 1]?.date}</span>
                </div>
              </>
            )}
          </Panel>

          <Panel
            title="Activation"
            description={data.activationDefinition}
          >
            <div className="space-y-3">
              <Bar
                label="Signed up"
                value={data.totalUsers}
                total={data.totalUsers}
                caption="every real account"
              />
              <Bar
                label="Created a link"
                value={data.activatedUsers}
                total={data.totalUsers}
                caption="got some value from the product"
              />
              <Bar
                label="Paying workspace"
                value={data.paidWorkspaces}
                total={data.totalWorkspaces}
                caption="of all workspaces"
              />
            </div>
            <p className="mt-4 text-[12px] leading-relaxed text-[#6B6B6B]">
              The gap between the first two rows is the one worth attacking. Someone who signed up and
              never made a link did not bounce off pricing. They bounced off the first screen.
            </p>
          </Panel>

          <Panel
            title="Busiest workspaces"
            description="Worth reading twice: these are the accounts worth talking to, and an outlier here is as often abuse as it is success."
            bodyClassName="px-0 py-0"
          >
            {data.topWorkspaces.length === 0 ? (
              <EmptyState title="No workspace has any links yet" />
            ) : (
              <Table
                head={
                  <>
                    <Th>Workspace</Th>
                    <Th>Owner</Th>
                    <Th>Plan</Th>
                    <Th className="text-right">Links</Th>
                    <Th className="text-right">Clicks</Th>
                  </>
                }
              >
                {data.topWorkspaces.map((w) => (
                  <Tr key={`${w.slug}-${w.ownerEmail}`}>
                    <Td className="max-w-[200px]">
                      <div className="truncate">{w.name || "—"}</div>
                      <div className="truncate text-[12px] text-[#6B6B6B]">/{w.slug}</div>
                    </Td>
                    <Td className="max-w-[200px] truncate text-[#8F8F8F]">{w.ownerEmail || "—"}</Td>
                    <Td>
                      <Pill tone={w.plan === "free" ? "neutral" : "good"}>{w.plan}</Pill>
                    </Td>
                    <Td className="tabnum text-right">{w.links.toLocaleString()}</Td>
                    <Td className="tabnum text-right">{w.clicks.toLocaleString()}</Td>
                  </Tr>
                ))}
              </Table>
            )}
          </Panel>
        </>
      )}
    </div>
  );
}

function Bar({
  label,
  value,
  total,
  caption,
}: {
  label: string;
  value: number;
  total: number;
  caption: string;
}) {
  const pct = total > 0 ? (value / total) * 100 : 0;
  return (
    <div>
      <div className="flex items-baseline justify-between text-[12px]">
        <span className="text-[#EDEDED]">{label}</span>
        <span className="tabnum text-[#8F8F8F]">
          {value.toLocaleString()} · {pct.toFixed(0)}%
        </span>
      </div>
      <div className="mt-1 h-1.5 w-full overflow-hidden rounded-full bg-white/[0.06]">
        <div className="h-full rounded-full bg-white/70" style={{ width: `${Math.min(100, pct)}%` }} />
      </div>
      <p className="mt-1 text-[11px] text-[#6B6B6B]">{caption}</p>
    </div>
  );
}
