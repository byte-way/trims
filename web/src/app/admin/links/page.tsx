"use client";

/**
 * Links & abuse.
 *
 * 1. Find a link from the console: search by account, domain or destination,
 *    not only by a short code somebody emailed you, so you can answer "what has
 *    this account been publishing".
 *
 * 2. Re-check live links. The malware/phishing lists refresh twice a day, so a
 *    destination can be listed after its link was created. The "Blocklist
 *    rescan" filter runs the current lists over live links and returns the hits.
 *
 * For a link shortener this is the existential risk: enough phishing served from
 * the domain and browsers blocklist it, at which point every customer's links
 * stop resolving.
 */

import { useCallback, useEffect, useState } from "react";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { useAuth } from "@/lib/auth-context";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent,
  AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import {
  EmptyState, ErrorState, LoadingBlock, Panel, Pill, Segmented, Table, Td, Th, Tr,
  relativeTime, safeHref, shortenUrl,
} from "@/components/admin/ui";
import { IconExternalLink, IconLoader2 } from "@tabler/icons-react";

type LinkList = Awaited<ReturnType<typeof api.admin.links>>;
type LinkRow = LinkList["links"][number];
type Filter = "recent" | "top" | "flagged" | "blocklist" | "removed";

const FILTERS: { value: Filter; label: string }[] = [
  { value: "recent", label: "Recent" },
  { value: "top", label: "Top" },
  { value: "flagged", label: "Flagged" },
  { value: "blocklist", label: "Blocklist rescan" },
  { value: "removed", label: "Removed" },
];

export default function AdminLinksPage() {
  const { user } = useAuth();
  const isSuper = user?.platformRole === "superadmin";

  const [data, setData] = useState<LinkList | null>(null);
  const [loading, setLoading] = useState(true);
  const [filter, setFilter] = useState<Filter>("recent");
  const [search, setSearch] = useState("");
  const [debounced, setDebounced] = useState("");
  const [target, setTarget] = useState<{ row: LinkRow; mode: "takedown" | "restore" } | null>(null);
  const [reason, setReason] = useState("");
  // The row whose takedown/restore is running. The dialog closes first, so the
  // row's own button shows it, and can't be pressed again meanwhile.
  const [workingId, setWorkingId] = useState<string | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);

  useEffect(() => {
    const t = setTimeout(() => setDebounced(search.trim()), 250);
    return () => clearTimeout(t);
  }, [search]);

  const load = useCallback(() => {
    setLoading(true);
    api.admin
      .links({ search: debounced || undefined, filter })
      .then((d) => { setData(d); setLoadError(null); })
      .catch((e) => {
        // Drop the previous tab's rows, so they never sit under the new filter
        // and an empty blocklist rescan cannot read as "all clear" by mistake.
        const msg = e instanceof Error ? e.message : "Failed to load links";
        setData(null);
        setLoadError(msg);
        toast.error(msg);
      })
      .finally(() => setLoading(false));
  }, [debounced, filter]);

  useEffect(() => {
    load();
  }, [load]);

  const confirmAction = async () => {
    if (!target) return;
    // Close this dialog before the request runs.
    //
    // The api client raises the 2FA step-up prompt on a step_up_required
    // response, and that prompt is another Radix modal. Nesting it inside this
    // one puts it behind an active focus trap with `pointer-events: none` on the
    // body: visible but impossible to type into, exactly how the Paddle overlay
    // froze. Snapshot first so nothing is lost by closing.
    const { row, mode } = target;
    const why = reason.trim();
    setTarget(null);
    setReason("");

    setWorkingId(row.id);
    try {
      if (mode === "takedown") {
        await api.admin.takedownLink(row.shortCode, why || undefined);
        toast.success(`/${row.alias || row.shortCode} taken down`);
      } else {
        await api.admin.restoreLink(row.shortCode, why || undefined);
        toast.success(`/${row.alias || row.shortCode} restored`);
      }
      load();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Action failed");
    } finally {
      setWorkingId(null);
    }
  };

  const rows = data?.links ?? [];

  return (
    <div className="space-y-6">
      <div className="flex items-end justify-between gap-4">
        <div>
          <h1 className="text-[17px] font-medium text-[#EDEDED]">Links &amp; abuse</h1>
          <p className="mt-0.5 text-[12px] text-[#8F8F8F]">
            Platform-wide link lookup, blocklist rescan, takedown and reversal.
          </p>
        </div>
        <Button size="sm" variant="outline" onClick={load} disabled={loading} className="gap-1.5">
          {loading && data && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
          Refresh
        </Button>
      </div>

      {filter === "blocklist" && data && data.blocklistEnabled === false && (
        <Panel tone="warn" title="No blocklists are loaded">
          <p className="text-[12px] text-[#A1A1A1]">
            The rescan found nothing because there is nothing to compare against. The malware and
            phishing lists are empty in this process. That is not the same as &ldquo;no bad
            links&rdquo;. Check Health, then the refresh timer on the host.
          </p>
        </Panel>
      )}

      <Panel
        title="Links"
        description={
          filter === "blocklist" && data
            ? `Re-checked ${data.scanned?.toLocaleString() ?? 0} live links against the current lists.`
            : undefined
        }
        actions={
          <div className="flex w-full items-center gap-2 sm:w-auto">
            <Input
              placeholder="Search slug, URL, title, owner email"
              aria-label="Search links"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              className="h-8 w-full text-[12px] sm:w-64"
            />
          </div>
        }
        bodyClassName="px-0 py-0"
      >
        <div className="border-b border-white/[0.06] px-5 py-3">
          <Segmented<Filter> value={filter} onChange={setFilter} options={FILTERS} />
        </div>

        {loading ? (
          <LoadingBlock label={filter === "blocklist" ? "Rescanning" : "Loading links"} />
        ) : loadError ? (
          <ErrorState
            title={filter === "blocklist" ? "The blocklist rescan failed" : "Couldn't load links"}
            message={loadError}
            onRetry={load}
          />
        ) : rows.length === 0 ? (
          <EmptyState
            title={filter === "blocklist" ? "No live link matches a blocklist" : "No links match"}
            description={
              filter === "blocklist"
                ? "Absence of a match means nothing on the lists we hold, not that every destination is safe: these lists are reactive."
                : undefined
            }
          />
        ) : (
          <Table
            head={
              <>
                <Th>Link</Th>
                <Th>Destination</Th>
                <Th>Owner</Th>
                <Th className="text-right">Clicks</Th>
                <Th>Created</Th>
                <Th>Flags</Th>
                <Th />
              </>
            }
          >
            {rows.map((row) => (
              <Tr key={row.id}>
                <Td className="max-w-[170px]">
                  <div className="truncate font-mono text-[12px] text-[#EDEDED]">
                    {row.domain ? `${row.domain}/` : "/"}
                    {row.alias || row.shortCode}
                  </div>
                  {row.title && <div className="truncate text-[12px] text-[#6B6B6B]">{row.title}</div>}
                </Td>
                <Td className="max-w-[240px]">
                  {(() => {
                    // A destination with a non-http(s) scheme is shown as plain
                    // text, never as a link. See safeHref: this is the one screen
                    // that renders tenant-controlled URLs on the operator origin.
                    const href = safeHref(row.originalUrl);
                    if (!href) {
                      return (
                        <span
                          className="truncate text-[12px] text-amber-400"
                          title={`Unsafe scheme, not linked: ${row.originalUrl}`}
                        >
                          {shortenUrl(row.originalUrl, 42)}
                        </span>
                      );
                    }
                    return (
                      <a
                        href={href}
                        target="_blank"
                        rel="noreferrer noopener nofollow"
                        className="inline-flex items-center gap-1 truncate text-[12px] text-[#8F8F8F] hover:text-[#EDEDED]"
                        title={row.originalUrl}
                      >
                        {shortenUrl(row.originalUrl, 42)}
                        <IconExternalLink className="h-3 w-3 shrink-0" />
                      </a>
                    );
                  })()}
                </Td>
                <Td className="max-w-[170px]">
                  <div className="truncate text-[12px]">{row.ownerEmail || "—"}</div>
                  <div className="truncate text-[12px] text-[#6B6B6B]">{row.workspaceName}</div>
                </Td>
                <Td className="tabnum text-right">{row.clicks.toLocaleString()}</Td>
                <Td className="whitespace-nowrap text-[#8F8F8F]">{relativeTime(row.createdAt)}</Td>
                <Td>
                  <div className="flex flex-wrap gap-1">
                    {row.blocklistHit && (
                      <Pill tone="bad" className="normal-case">
                        {(row.blocklistCategories ?? []).join(", ") || "listed"}
                      </Pill>
                    )}
                    {row.isMalicious && !row.blocklistHit && <Pill tone="warn">flagged</Pill>}
                    {row.removed && <Pill tone="neutral">removed</Pill>}
                    {row.archived && <Pill tone="neutral">archived</Pill>}
                  </div>
                  {row.blocklistMatchedHost && row.blocklistMatchedHost !== row.originalUrl && (
                    <div className="mt-1 font-mono text-[11px] text-[#6B6B6B]">
                      matched {row.blocklistMatchedHost}
                    </div>
                  )}
                </Td>
                <Td>
                  {row.removed ? (
                    <Button
                      size="sm"
                      variant="outline"
                      className="h-7 gap-1 text-[12px]"
                      disabled={!isSuper || workingId === row.id}
                      title={isSuper ? undefined : "Restoring a link requires superadmin"}
                      onClick={() => {
                        setReason("");
                        setTarget({ row, mode: "restore" });
                      }}
                    >
                      {workingId === row.id && <IconLoader2 className="h-3 w-3 animate-spin" />}
                      Restore
                    </Button>
                  ) : (
                    <Button
                      size="sm"
                      variant="outline"
                      className="h-7 gap-1 border-red-500/30 text-[12px] text-red-400 hover:bg-red-500/10"
                      disabled={workingId === row.id}
                      onClick={() => {
                        setReason("");
                        setTarget({ row, mode: "takedown" });
                      }}
                    >
                      {workingId === row.id && <IconLoader2 className="h-3 w-3 animate-spin" />}
                      Take down
                    </Button>
                  )}
                </Td>
              </Tr>
            ))}
          </Table>
        )}
      </Panel>

      <AlertDialog open={!!target} onOpenChange={(o) => !o && setTarget(null)}>
        <AlertDialogContent className="admin-shell border-white/[0.1] bg-black">
          <AlertDialogHeader>
            <AlertDialogTitle>
              {target?.mode === "restore" ? "Restore this link?" : "Take down this link?"}
            </AlertDialogTitle>
            <AlertDialogDescription asChild>
              <div className="space-y-2 text-[12px] text-[#8F8F8F]">
                <p className="font-mono text-[12px] text-[#EDEDED]">
                  {target?.row.domain ? `${target.row.domain}/` : "/"}
                  {target?.row.alias || target?.row.shortCode}
                </p>
                <p className="break-all">{target?.row.originalUrl}</p>
                {target?.mode === "restore" ? (
                  <p>
                    This puts the link back into service and clears the cached 404. Only links an
                    operator took down can be restored: a link its owner deleted stays deleted.
                  </p>
                ) : (
                  <p>
                    The link stops redirecting immediately and is evicted from the redirect cache.
                    This is reversible from the Removed tab.
                  </p>
                )}
              </div>
            </AlertDialogDescription>
          </AlertDialogHeader>
          <Input
            placeholder="Reason (recorded in the audit log)"
            aria-label="Reason (recorded in the audit log)"
            value={reason}
            onChange={(e) => setReason(e.target.value)}
            className="h-8 text-[12px]"
          />
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              onClick={(e) => {
                // confirmAction closes this dialog itself, before the request,
                // so the 2FA prompt it may raise never sits behind this one.
                e.preventDefault();
                void confirmAction();
              }}
              className={target?.mode === "restore" ? undefined : "bg-red-600 text-white hover:bg-red-500"}
            >
              {target?.mode === "restore" ? "Restore" : "Take down"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
