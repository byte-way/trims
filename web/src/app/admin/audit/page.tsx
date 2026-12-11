"use client";

/**
 * Audit log.
 *
 * Was a flat "most recent 200 rows". An audit trail you cannot filter is one
 * nobody reads, which defeats the point of keeping it, and 200 rows is about a
 * week once the console is in use.
 *
 * CSV export runs server-side over the whole filtered set, not the current page.
 * An export that stops at the page boundary is worse than none, because
 * it looks complete.
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { API_ORIGIN } from "@/lib/backend";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  EmptyState, LoadingBlock, Panel, Pill, Segmented, relativeTime, ErrorState,
} from "@/components/admin/ui";
import { useDateFormat } from "@/lib/hooks/use-date-format";
import { IconLoader2 } from "@tabler/icons-react";

type AuditResponse = Awaited<ReturnType<typeof api.admin.auditSearch>>;
type AuditEntry = AuditResponse["logs"][number];

const PAGE = 100;

// Tone by action family rather than an exact-match table, so new actions get a
// sensible colour instead of falling through to grey.
function actionTone(action: string): "bad" | "warn" | "info" | "neutral" {
  // Checked first: /ban/ also matches "unban", which reverses a ban.
  if (/unban/.test(action)) return "warn";
  if (/ban|takedown|reset_2fa|revoke|control_on/.test(action)) return "bad";
  if (/impersonate|role_change|plan|restore|control_off/.test(action)) return "warn";
  if (/step_up|verify/.test(action)) return "info";
  return "neutral";
}

export default function AdminAuditPage() {
  const fmt = useDateFormat();
  const [data, setData] = useState<AuditResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [actor, setActor] = useState("");
  const [target, setTarget] = useState("");
  const [action, setAction] = useState("");
  const [days, setDays] = useState<"7" | "30" | "90" | "all">("30");
  const [offset, setOffset] = useState(0);
  const [loadError, setLoadError] = useState<string | null>(null);

  const load = useCallback(() => {
    setLoading(true);
    api.admin
      .auditSearch({
        actor: actor.trim() || undefined,
        target: target.trim() || undefined,
        action: action || undefined,
        days: days === "all" ? undefined : Number(days),
        limit: PAGE,
        offset,
      })
      .then((d) => { setData(d); setLoadError(null); })
      .catch((e) => {
        // New filters drop rows loaded under the old ones, and a first-load
        // failure is an error, not "0 matching actions", which would look like
        // a clean log.
        const msg = e instanceof Error ? e.message : "Failed to load audit log";
        setData(null);
        setLoadError(msg);
        toast.error(msg);
      })
      .finally(() => setLoading(false));
  }, [actor, target, action, days, offset]);

  // Debounced: the two text filters are typed into.
  useEffect(() => {
    const t = setTimeout(load, 250);
    return () => clearTimeout(t);
  }, [load]);

  // Any filter change resets paging. Without this, narrowing a filter while on
  // page 3 shows an empty screen that looks like "no results".
  useEffect(() => {
    setOffset(0);
  }, [actor, target, action, days]);

  const csvUrl = useMemo(() => {
    const qs = new URLSearchParams({ format: "csv" });
    if (actor.trim()) qs.set("actor", actor.trim());
    if (target.trim()) qs.set("target", target.trim());
    if (action) qs.set("action", action);
    if (days !== "all") qs.set("days", days);
    return `${API_ORIGIN}/api/admin/audit?${qs}`;
  }, [actor, target, action, days]);

  const total = data?.total ?? 0;
  const shown = data?.logs.length ?? 0;

  return (
    <div className="space-y-6">
      <div className="flex items-end justify-between gap-4">
        <div>
          <h1 className="text-[17px] font-medium text-[#EDEDED]">Audit log</h1>
          <p className="mt-0.5 text-[12px] text-[#8F8F8F]">
            Every privileged operator action, most recent first.
          </p>
        </div>
        <div className="flex items-center gap-2">
          {/* A plain link, not fetch: the response is a file download and the
              browser handles that better than blob juggling. Cookies ride along
              because the backend is same-site. */}
          <Button asChild size="sm" variant="outline">
            <a href={csvUrl} target="_blank" rel="noreferrer">Export CSV</a>
          </Button>
          <Button size="sm" variant="outline" onClick={load} disabled={loading} className="gap-1.5">
            {loading && data && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
            Refresh
          </Button>
        </div>
      </div>

      <Panel bodyClassName="px-5 py-4">
        <div className="flex flex-wrap items-center gap-2">
          <Input
            placeholder="Filter by operator email"
            aria-label="Filter by operator email"
            value={actor}
            onChange={(e) => setActor(e.target.value)}
            className="h-8 w-full text-[12px] sm:w-52"
          />
          <Input
            placeholder="Filter by target (email, slug, code)"
            aria-label="Filter by target (email, slug or code)"
            value={target}
            onChange={(e) => setTarget(e.target.value)}
            className="h-8 w-full text-[12px] sm:w-60"
          />
          <select
            aria-label="Filter by action"
            value={action}
            onChange={(e) => setAction(e.target.value)}
            className="h-8 rounded-md border border-white/[0.11] bg-black px-2 text-[12px] text-[#EDEDED]"
          >
            <option value="">All actions</option>
            {/* Populated from what the log contains, so the list cannot
                drift from the actions the code records. */}
            {(data?.actions ?? []).map((a) => (
              <option key={a} value={a}>
                {a}
              </option>
            ))}
          </select>
          <Segmented<"7" | "30" | "90" | "all">
            value={days}
            onChange={setDays}
            options={[
              { value: "7", label: "7d" },
              { value: "30", label: "30d" },
              { value: "90", label: "90d" },
              { value: "all", label: "All" },
            ]}
          />
          {(actor || target || action || days !== "30") && (
            <Button
              size="sm"
              variant="ghost"
              className="h-8 text-[12px]"
              onClick={() => {
                setActor("");
                setTarget("");
                setAction("");
                setDays("30");
              }}
            >
              Clear
            </Button>
          )}
        </div>
      </Panel>

      {loading && !data ? (
        <LoadingBlock label="Loading audit log" />
      ) : !data ? (
        <Panel bodyClassName="px-0 py-0">
          <ErrorState title="Couldn't load the audit log" message={loadError ?? undefined} onRetry={load} />
        </Panel>
      ) : (
        <Panel
          title={`${total.toLocaleString()} matching action${total === 1 ? "" : "s"}`}
          description={total > shown ? `Showing ${offset + 1}–${offset + shown}.` : undefined}
          bodyClassName="px-0 py-0"
        >
          {shown === 0 ? (
            <EmptyState
              title="Nothing matches"
              description="No operator action in this window matches these filters."
            />
          ) : (
            <div>
              {data!.logs.map((log) => (
                <Row key={log.id} log={log} precise={fmt.precise} />
              ))}
            </div>
          )}

          {total > PAGE && (
            <div className="flex items-center justify-between border-t border-white/[0.06] px-5 py-3">
              <Button
                size="sm"
                variant="outline"
                disabled={offset === 0 || loading}
                onClick={() => setOffset(Math.max(0, offset - PAGE))}
              >
                Previous
              </Button>
              <span className="tabnum text-[12px] text-[#6B6B6B]">
                page {Math.floor(offset / PAGE) + 1} of {Math.max(1, Math.ceil(total / PAGE))}
              </span>
              <Button
                size="sm"
                variant="outline"
                disabled={offset + PAGE >= total || loading}
                onClick={() => setOffset(offset + PAGE)}
              >
                Next
              </Button>
            </div>
          )}
        </Panel>
      )}
    </div>
  );
}

function Row({ log, precise }: { log: AuditEntry; precise: (iso: string) => string }) {
  const [open, setOpen] = useState(false);
  const hasMeta =
    !!log.metadata && typeof log.metadata === "object" && Object.keys(log.metadata as object).length > 0;

  // Only rows with metadata expand, so only they are buttons.
  const RowTag = hasMeta ? "button" : "div";
  return (
    <div className="border-b border-white/[0.04] last:border-0">
      <RowTag
        {...(hasMeta
          ? { type: "button" as const, onClick: () => setOpen((v) => !v), "aria-expanded": open }
          : {})}
        className={cn(
          "flex w-full items-center gap-3 px-5 py-3 text-left",
          hasMeta && "hover:bg-white/[0.02]",
        )}
      >
        <Pill tone={actionTone(log.action)} className="shrink-0 normal-case">
          {log.action}
        </Pill>
        <div className="min-w-0 flex-1">
          <p className="truncate text-[12px] text-[#EDEDED]">
            <span className="text-[#6B6B6B]">{log.targetType}:</span>{" "}
            {log.targetLabel || log.targetId || "—"}
          </p>
          <p className="truncate text-[12px] text-[#6B6B6B]">
            {log.actorEmail || "unknown operator"}
            {log.ip ? ` · ${log.ip}` : ""}
          </p>
        </div>
        <span className="shrink-0 text-right text-[12px] text-[#6B6B6B]">
          <span className="block">{relativeTime(log.createdAt)}</span>
          <span className="block">{precise(log.createdAt)}</span>
        </span>
      </RowTag>
      {open && hasMeta && (
        <pre className="overflow-x-auto border-t border-white/[0.04] bg-white/[0.015] px-5 py-3 font-mono text-[12px] text-[#A1A1A1]">
          {JSON.stringify(log.metadata, null, 2)}
        </pre>
      )}
    </div>
  );
}
