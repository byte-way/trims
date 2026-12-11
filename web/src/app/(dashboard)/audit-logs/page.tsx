"use client";

import { useState } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { apiFetch, ApiError, queryKeys } from "@/lib/api";
import { useWorkspaceStore } from "@/lib/store/workspace-store";
import { Card, CardContent } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import {
  IconHistory, IconUser, IconLink, IconWorld, IconUsers,
  IconSettings, IconLoader2, IconShieldLock, IconWebhook, IconLayoutDashboard, IconLock,
} from "@tabler/icons-react";
import { useDateFormat } from "@/lib/hooks/use-date-format";
import { useFeatureAccess } from "@/lib/hooks/use-plan-features";
import { useUpgrade } from "@/components/billing/premium-lock";
import { minPlanFor, planLabelFor } from "@/lib/feature-min-plan";

interface AuditEntry {
  id: string;
  action: string;
  resourceType: string;
  resourceId?: string | null;
  description?: string | null;
  userName?: string | null;
  userEmail?: string | null;
  createdAt: string;
}

// GET /api/audit-logs pages with limit (max 200) and offset and says whether
// more exist (internal/auditlog/auditlog.go). The old call ignored both, so only
// the newest 50 entries could ever be seen.
interface AuditPage {
  logs: AuditEntry[];
  total: number;
  limit?: number;
  offset?: number;
  has_more?: boolean;
}

const PAGE_SIZE = 50;

const RESOURCE_ICONS: Record<string, React.ElementType> = {
  link: IconLink,
  token: IconShieldLock,
  webhook: IconWebhook,
  dashboard: IconLayoutDashboard,
  workspace: IconSettings,
  // Older names, kept so any historical rows still get an icon.
  api_token: IconShieldLock,
  domain: IconWorld,
  member: IconUsers,
};

// The resource types the backend records (ResourceType in every
// auditlog.Record call). "domain", "member" and "api_token" were offered here
// but never written, so those filters always came back empty.
const RESOURCE_FILTERS = [
  { value: "link", label: "Links" },
  { value: "token", label: "API tokens" },
  { value: "webhook", label: "Webhooks" },
  { value: "dashboard", label: "Shared dashboards" },
  { value: "workspace", label: "Workspace" },
];

const RESOURCE_NAMES: Record<string, string> = {
  link: "Link", token: "API token", webhook: "Webhook", dashboard: "Dashboard", workspace: "Workspace",
};

const ACTION_COLORS: Record<string, string> = {
  created: "bg-emerald-500/10 text-[var(--success)] border-emerald-500/20",
  updated: "bg-blue-500/10 text-[var(--accent)] border-blue-500/20",
  deleted: "bg-red-500/10 text-[var(--danger)] border-red-500/20",
  revoked: "bg-red-500/10 text-[var(--danger)] border-red-500/20",
  invited: "bg-violet-500/10 text-[var(--accent)] border-violet-500/20",
  role_changed: "bg-amber-500/10 text-[var(--warning)] border-amber-500/20",
  rotated: "bg-amber-500/10 text-[var(--warning)] border-amber-500/20",
  ownership_transferred: "bg-amber-500/10 text-[var(--warning)] border-amber-500/20",
};

function getActionColor(action: string) {
  const verb = action.split(".").pop() ?? action;
  return ACTION_COLORS[verb] ?? "bg-[var(--bg-overlay)] text-[var(--text-300)] border-[var(--border-subtle)]";
}

// "token.revoked" -> "API token revoked"; the raw key stays in the tooltip.
function actionLabel(action: string) {
  const [resource, ...rest] = action.split(".");
  const verb = rest.join(" ").replace(/_/g, " ");
  const noun = RESOURCE_NAMES[resource] ?? resource.replace(/_/g, " ");
  const text = verb ? `${noun} ${verb}` : noun;
  return text.charAt(0).toUpperCase() + text.slice(1);
}

function isUpgradeError(e: unknown) {
  return e instanceof ApiError && e.status === 403 && (e.body as { code?: string } | null)?.code === "upgrade_required";
}

export default function AuditLogsPage() {
  const fmt = useDateFormat();
  const activeWorkspace = useWorkspaceStore((s) => s.activeWorkspace);
  const workspaceId = activeWorkspace?.id ?? "";
  const [resourceType, setResourceType] = useState("all");
  const openUpgrade = useUpgrade();

  // Audit logs are a Pro feature on the server. Checking first means Free
  // workspaces see a lock here instead of a request that 403s into an empty
  // "No audit logs yet" list (and pops the upgrade modal on page load).
  const access = useFeatureAccess("audit_logs");
  const planLabel = planLabelFor(minPlanFor("audit_logs"));

  const {
    data, isLoading: queryLoading, isError, error, refetch, isFetching,
    fetchNextPage, hasNextPage, isFetchingNextPage,
  } = useInfiniteQuery({
    queryKey: [...queryKeys.auditLogs.list(workspaceId), resourceType, "pages"],
    initialPageParam: 0,
    queryFn: ({ pageParam }) => {
      const params = new URLSearchParams({
        workspaceId,
        limit: String(PAGE_SIZE),
        offset: String(pageParam),
      });
      if (resourceType !== "all") params.set("resourceType", resourceType);
      return apiFetch<AuditPage>(`/api/audit-logs?${params.toString()}`);
    },
    getNextPageParam: (last: AuditPage) =>
      last.has_more ? (last.offset ?? 0) + last.logs.length : undefined,
    enabled: !!workspaceId && access === "granted",
  });

  // Disabled until the workspace and plan are known; TanStack v5 reports
  // isLoading=false while disabled, so the empty state waits for real data.
  const isLoading = !workspaceId || access === "loading" || queryLoading;
  const pages = data?.pages ?? [];
  const logs = pages.flatMap((p) => p.logs ?? []);
  const total = pages[0]?.total ?? logs.length;
  const locked = access === "denied" || isUpgradeError(error);

  return (
    <div className="space-y-5">
      {/* Header */}
      <div className="flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between">
        <div className="min-w-0">
          <h1 className="hidden md:block text-2xl font-bold tracking-tight text-[var(--text-100)]">Audit Logs</h1>
          <p className="hidden md:block text-sm text-[var(--text-300)] mt-1">
            Full activity trail for your workspace. Times are in {fmt.timeZone}.
          </p>
        </div>
        {!locked && (
          <Select value={resourceType} onValueChange={setResourceType}>
            <SelectTrigger className="h-9 w-full sm:w-[180px] shrink-0" aria-label="Filter by resource">
              <SelectValue placeholder="All resources" />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">All resources</SelectItem>
              {RESOURCE_FILTERS.map((f) => (
                <SelectItem key={f.value} value={f.value}>{f.label}</SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
      </div>

      {/* Logs */}
      {locked ? (
        <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
          <CardContent className="flex flex-col items-center justify-center py-10 px-6 text-center">
            <div className="mb-3 flex h-11 w-11 items-center justify-center rounded-full bg-[var(--bg-overlay)] border border-[var(--border-subtle)]">
              <IconLock className="h-5 w-5 text-[var(--text-300)]" aria-hidden="true" />
            </div>
            <h3 className="text-sm font-semibold text-[var(--text-100)]">Audit logs are on the {planLabel} plan</h3>
            <p className="text-xs text-[var(--text-300)] mt-1 max-w-xs leading-relaxed">
              They record who created, changed or deleted links, API tokens, webhooks and shared dashboards in this workspace.
            </p>
            <Button
              size="sm"
              className="mt-4 h-8 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]"
              onClick={() => openUpgrade({ feature: "audit_logs", requiredPlan: minPlanFor("audit_logs") })}
            >
              Upgrade to {planLabel}
            </Button>
          </CardContent>
        </Card>
      ) : isLoading ? (
        <div className="flex items-center justify-center py-12" aria-busy="true">
          <IconLoader2 className="h-5 w-5 animate-spin text-[var(--brand)]" />
          <span className="sr-only">Loading audit logs</span>
        </div>
      ) : isError && logs.length === 0 ? (
        /* A failed request must not read "No audit logs yet". */
        <Card role="alert" className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
          <CardContent className="flex flex-col items-center justify-center gap-3 py-10 px-6 text-center">
            <h3 className="text-sm font-semibold text-[var(--text-100)]">Couldn&apos;t load audit logs.</h3>
            {error instanceof Error && error.message && (
              <p className="max-w-md text-xs text-[var(--text-300)]">{error.message}</p>
            )}
            <Button variant="outline" size="sm" className="h-8 gap-1.5" onClick={() => refetch()} disabled={isFetching}>
              {isFetching && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
              Retry
            </Button>
          </CardContent>
        </Card>
      ) : logs.length === 0 ? (
        <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
          <CardContent className="flex flex-col items-center justify-center py-10 px-6 text-center">
            <div className="mb-3 flex h-11 w-11 items-center justify-center rounded-full bg-[var(--bg-overlay)] border border-[var(--border-subtle)]">
              <IconHistory className="h-5 w-5 text-[var(--text-300)]" />
            </div>
            {resourceType === "all" ? (
              <>
                <h3 className="text-sm font-semibold text-[var(--text-100)]">No audit logs yet</h3>
                <p className="text-xs text-[var(--text-300)] mt-1 max-w-xs leading-relaxed">
                  Actions in your workspace will be recorded here.
                </p>
              </>
            ) : (
              <>
                <h3 className="text-sm font-semibold text-[var(--text-100)]">No matching entries</h3>
                <Button variant="outline" size="sm" className="mt-3 h-8" onClick={() => setResourceType("all")}>
                  Show all
                </Button>
              </>
            )}
          </CardContent>
        </Card>
      ) : (
        <>
          <div className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)] overflow-hidden divide-y divide-[var(--border-subtle)]">
            {logs.map((log) => {
              const Icon = RESOURCE_ICONS[log.resourceType] ?? IconHistory;
              return (
                <div
                  key={log.id}
                  className="flex items-start gap-3 px-4 py-3 hover:bg-[rgba(var(--bg-overlay-rgb),0.5)] transition-colors"
                >
                  <div className="mt-0.5 h-8 w-8 shrink-0 rounded-lg bg-[var(--bg-overlay)] flex items-center justify-center">
                    <Icon className="h-4 w-4 text-[var(--text-300)]" aria-hidden="true" />
                  </div>
                  <div className="flex-1 min-w-0">
                    <div className="flex items-center gap-2 flex-wrap">
                      <Badge variant="outline" title={log.action} className={`text-[11px] font-medium ${getActionColor(log.action)}`}>
                        {actionLabel(log.action)}
                      </Badge>
                      {log.resourceId && (
                        <span className="text-[12px] text-[var(--text-400)] font-mono" title={log.resourceId}>
                          #{log.resourceId.slice(0, 8)}
                        </span>
                      )}
                    </div>
                    {log.description && (
                      <p className="text-sm text-[var(--text-200)] mt-1 line-clamp-2 break-words" title={log.description}>
                        {log.description}
                      </p>
                    )}
                    <div className="flex items-center gap-x-3 gap-y-0.5 mt-1 text-[12px] text-[var(--text-400)] flex-wrap">
                      <span className="flex items-center gap-1 min-w-0">
                        <IconUser className="h-3 w-3 shrink-0" aria-hidden="true" />
                        {/* No user on the row means the action came from the system or an API key. */}
                        <span className="truncate">{log.userName || log.userEmail || "System or API key"}</span>
                      </span>
                      <time className="whitespace-nowrap" dateTime={log.createdAt} title={log.createdAt}>
                        {fmt.precise(log.createdAt)}
                      </time>
                    </div>
                  </div>
                </div>
              );
            })}
          </div>

          <div className="flex flex-wrap items-center justify-between gap-3 text-[12px] text-[var(--text-300)]">
            <span aria-live="polite">Showing {logs.length.toLocaleString()} of {total.toLocaleString()}</span>
            {hasNextPage && (
              <Button variant="outline" size="sm" className="h-8 gap-1.5" onClick={() => fetchNextPage()} disabled={isFetchingNextPage}>
                {isFetchingNextPage && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
                Load more
              </Button>
            )}
          </div>
          {isError && (
            <p role="alert" className="text-[12px] text-[var(--danger)]">
              Couldn&apos;t load more entries. {error instanceof Error ? error.message : ""}
            </p>
          )}
        </>
      )}
    </div>
  );
}
