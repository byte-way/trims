"use client";

/**
 * Promo codes.
 *
 * Built for watching a launch in real time: how many seats are gone, and how many
 * of that cohort are still inside their window. The gap between "claimed" and
 * "still entitled" is the number that matters afterwards: it is the cohort that
 * has already lapsed and is now a conversion opportunity.
 */

import { useCallback, useEffect, useState } from "react";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { useAuth } from "@/lib/auth-context";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  ConfirmDialog, EmptyState, ErrorState, LoadingBlock, Panel, Pill, StatTile, Table, Td, Th, Tr, relativeTime,
} from "@/components/admin/ui";
import { Label } from "@/components/ui/label";
import { IconLoader2 } from "@tabler/icons-react";

type Promos = Awaited<ReturnType<typeof api.adminPromos.list>>;

export default function AdminPromosPage() {
  const { user } = useAuth();
  const isSuper = user?.platformRole === "superadmin";

  const [data, setData] = useState<Promos | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  // Withdrawing a live code waits for a confirmation naming it.
  const [withdrawTarget, setWithdrawTarget] = useState<{ code: string; seatsLeft: number } | null>(null);

  const [code, setCode] = useState("");
  const [plan, setPlan] = useState("pro");
  const [days, setDays] = useState("30");
  const [seats, setSeats] = useState("50");
  const [note, setNote] = useState("");

  const load = useCallback(() => {
    setRefreshing(true);
    api.adminPromos
      .list()
      .then((d) => { setData(d); setLoadError(null); })
      .catch((e) => {
        const msg = e instanceof Error ? e.message : "Failed to load promo codes";
        setLoadError(msg);
        toast.error(msg);
      })
      .finally(() => { setLoading(false); setRefreshing(false); });
  }, []);

  // Whole numbers of at least 1; an empty box must not send Number("") = 0.
  const daysNum = Number(days);
  const seatsNum = Number(seats);
  const daysOk = days.trim() !== "" && Number.isInteger(daysNum) && daysNum >= 1;
  const seatsOk = seats.trim() !== "" && Number.isInteger(seatsNum) && seatsNum >= 1;

  useEffect(() => {
    load();
  }, [load]);

  const create = async () => {
    const c = code.trim().toUpperCase();
    if (!c) return;
    setBusy("create");
    try {
      await api.adminPromos.upsert({
        code: c,
        plan,
        durationDays: daysNum,
        maxRedemptions: seatsNum,
        note: note.trim() || undefined,
      });
      toast.success(`${c} saved`);
      setCode("");
      setNote("");
      load();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Failed to save code");
    } finally {
      setBusy(null);
    }
  };

  const toggle = async (c: string, active: boolean) => {
    setBusy(c);
    try {
      await api.adminPromos.upsert({ code: c, active });
      toast.success(active ? `${c} is live` : `${c} withdrawn`);
      load();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Failed to update code");
    } finally {
      setBusy(null);
    }
  };

  const promos = data?.promos ?? [];
  const totalClaimed = promos.reduce((a, p) => a + p.redemptionsUsed, 0);
  const totalEntitled = promos.reduce((a, p) => a + p.stillEntitled, 0);

  return (
    <div className="space-y-6">
      <div className="flex items-end justify-between gap-4">
        <div>
          <h1 className="text-[17px] font-medium text-[#EDEDED]">Promo codes</h1>
          <p className="mt-0.5 text-[12px] text-[#8F8F8F]">
            Time-boxed plan grants. No card is taken, and the plan ends by itself when the window
            closes.
          </p>
        </div>
        <Button size="sm" variant="outline" onClick={load} disabled={loading || refreshing} className="gap-1.5">
          {refreshing && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
          Refresh
        </Button>
      </div>

      {loading ? (
        <LoadingBlock label="Loading promo codes" />
      ) : !data ? (
        /* No data: show an error, since zero tiles would read as real numbers. */
        <Panel>
          <ErrorState title="Couldn't load promo codes" message={loadError ?? undefined} onRetry={load} retrying={refreshing} />
        </Panel>
      ) : (
        <>
          <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
            <StatTile label="Codes" value={promos.length} />
            <StatTile label="Seats claimed" value={totalClaimed} />
            <StatTile
              label="Still entitled"
              value={totalEntitled}
              hint="inside their window"
              tone={totalEntitled > 0 ? "good" : "default"}
            />
            <StatTile
              label="Lapsed"
              value={Math.max(0, totalClaimed - totalEntitled)}
              hint="conversion opportunity"
              tone={totalClaimed - totalEntitled > 0 ? "warn" : "default"}
            />
          </div>

          <Panel title="Codes" bodyClassName="px-0 py-0">
            {promos.length === 0 ? (
              <EmptyState title="No promo codes" />
            ) : (
              <Table
                head={
                  <>
                    <Th>Code</Th>
                    <Th>Grants</Th>
                    <Th className="text-right">Claimed</Th>
                    <Th className="text-right">Left</Th>
                    <Th className="text-right">Active now</Th>
                    <Th>Created</Th>
                    <Th />
                  </>
                }
              >
                {promos.map((p) => (
                  <Tr key={p.code}>
                    <Td>
                      <div className="font-mono text-[12px]">{p.code}</div>
                      {p.note && <div className="truncate text-[12px] text-[#6B6B6B]">{p.note}</div>}
                    </Td>
                    <Td className="capitalize text-[#8F8F8F]">
                      {p.plan} · {p.durationDays}d
                    </Td>
                    <Td className="tabnum text-right">
                      {p.redemptionsUsed}/{p.maxRedemptions}
                    </Td>
                    <Td className="tabnum text-right">{p.seatsLeft}</Td>
                    <Td className="tabnum text-right">{p.stillEntitled}</Td>
                    <Td className="whitespace-nowrap text-[#8F8F8F]">{relativeTime(p.createdAt)}</Td>
                    <Td>
                      <div className="flex items-center justify-end gap-2">
                        {p.active ? (
                          p.seatsLeft > 0 ? (
                            <Pill tone="good">live</Pill>
                          ) : (
                            <Pill tone="warn">full</Pill>
                          )
                        ) : (
                          <Pill tone="neutral">off</Pill>
                        )}
                        <Button
                          size="sm"
                          variant="outline"
                          className="h-7 text-[12px]"
                          disabled={!isSuper || busy !== null}
                          onClick={() =>
                            p.active ? setWithdrawTarget({ code: p.code, seatsLeft: p.seatsLeft }) : toggle(p.code, true)
                          }
                        >
                          {busy === p.code && <IconLoader2 className="mr-1 h-3 w-3 animate-spin" />}
                          {p.active ? "Withdraw" : "Activate"}
                        </Button>
                      </div>
                    </Td>
                  </Tr>
                ))}
              </Table>
            )}
          </Panel>

          <Panel
            title="Create or update a code"
            description="Saving an existing code updates it. The seat cap can be raised but never set below what has already been claimed."
          >
            <div className="flex flex-wrap items-end gap-2">
              <div className="space-y-1">
              <Label htmlFor="promo-code" className="text-[11px] text-[#8F8F8F]">Code</Label>
              <Input
                id="promo-code"
                // Not a real code. Placeholders are string literals compiled into
                // the client chunk for this route, so naming a live campaign here
                // ships it to anyone who fetches the file: the same leak the
                // customer-facing redeem box had. An obvious dummy shows the
                // expected shape without handing out anything redeemable.
                placeholder="EXAMPLE20"
                value={code}
                onChange={(e) => setCode(e.target.value.toUpperCase())}
                disabled={!isSuper}
                className="h-8 w-40 font-mono text-[12px]"
              />
              </div>
              <div className="space-y-1">
              <Label htmlFor="promo-plan" className="text-[11px] text-[#8F8F8F]">Plan</Label>
              <select
                id="promo-plan"
                value={plan}
                onChange={(e) => setPlan(e.target.value)}
                disabled={!isSuper}
                className="h-8 rounded-md border border-white/[0.11] bg-black px-2 text-[12px] text-[#EDEDED] disabled:opacity-50"
              >
                <option value="pro">pro</option>
                <option value="intermediate">business</option>
                <option value="advanced">premium</option>
              </select>
              </div>
              <div className="space-y-1">
              <Label htmlFor="promo-days" className="text-[11px] text-[#8F8F8F]">Days</Label>
              <Input
                id="promo-days"
                type="number"
                min={1}
                step={1}
                value={days}
                onChange={(e) => setDays(e.target.value)}
                disabled={!isSuper}
                aria-invalid={!daysOk}
                className="h-8 w-20 text-[12px]"
                title="Days the grant lasts"
              />
              </div>
              <div className="space-y-1">
              <Label htmlFor="promo-seats" className="text-[11px] text-[#8F8F8F]">Seats</Label>
              <Input
                id="promo-seats"
                type="number"
                min={1}
                step={1}
                value={seats}
                onChange={(e) => setSeats(e.target.value)}
                disabled={!isSuper}
                aria-invalid={!seatsOk}
                className="h-8 w-20 text-[12px]"
                title="Seat cap"
              />
              </div>
              <div className="min-w-[10rem] flex-1 space-y-1">
              <Label htmlFor="promo-note" className="text-[11px] text-[#8F8F8F]">Note</Label>
              <Input
                id="promo-note"
                placeholder="where it was posted"
                value={note}
                onChange={(e) => setNote(e.target.value)}
                disabled={!isSuper}
                className="h-8 w-full text-[12px]"
              />
              </div>
              <Button
                size="sm"
                onClick={create}
                disabled={!isSuper || busy !== null || !code.trim() || !daysOk || !seatsOk}
                className="shrink-0 gap-1.5"
              >
                {busy === "create" && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
                Save
              </Button>
            </div>
            {isSuper && (!daysOk || !seatsOk) && (
              <p role="alert" className="mt-2 text-[12px] text-amber-400">
                Days and seats must be whole numbers of 1 or more.
              </p>
            )}
            {!isSuper && (
              <p className="mt-2 text-[12px] text-amber-400">
                Creating codes gives away paid plans, so it requires superadmin.
              </p>
            )}
          </Panel>

          <p className="text-[12px] leading-relaxed text-[#6B6B6B]">
            One code per account, and one active grant per account across all campaigns. A verified
            email is required, only the workspace owner can redeem, and a workspace that already has
            a paid subscription is refused so a promo can never overwrite real billing.
          </p>
        </>
      )}

      <ConfirmDialog
        open={!!withdrawTarget}
        onOpenChange={(o) => { if (!o) setWithdrawTarget(null); }}
        title={`Withdraw ${withdrawTarget?.code ?? ""}?`}
        description={
          <p>
            No one else can redeem it
            {withdrawTarget ? ` (${withdrawTarget.seatsLeft} seat${withdrawTarget.seatsLeft === 1 ? "" : "s"} left)` : ""}.
            Accounts that already redeemed it keep their plan until their window ends. You can activate it again later.
          </p>
        }
        confirmLabel="Withdraw code"
        destructive
        onConfirm={() => { if (withdrawTarget) void toggle(withdrawTarget.code, false); }}
      />
    </div>
  );
}
