"use client";

import { useMemo, useState } from "react";
import Link from "next/link";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { motion } from "framer-motion";
import { formatDistanceToNow } from "date-fns";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/skeleton";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger,
} from "@/components/ui/dialog";
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent,
  AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import {
  IconAlertTriangle, IconBolt, IconCheck, IconClock, IconCode, IconCopy,
  IconExternalLink, IconKey, IconLoader2, IconPlus, IconShield, IconTrash,
} from "@tabler/icons-react";
import { cn } from "@/lib/utils";
import { api, queryKeys } from "@/lib/api";
import { useWorkspaceStore } from "@/lib/store/workspace-store";
import { useFeature } from "@/lib/hooks/use-plan-features";
import { ProBadge, useUpgrade } from "@/components/billing/premium-lock";
import { useDateFormat } from "@/lib/hooks/use-date-format";
import { PUBLIC_API_BASE } from "@/lib/backend";

// Scope catalog

const AVAILABLE_SCOPES = [
  { id: "links.read",        label: "Links Read",        desc: "View links" },
  { id: "links.write",       label: "Links Write",       desc: "Create, update, delete links" },
  { id: "analytics.read",    label: "Analytics Read",    desc: "View analytics data" },
  { id: "domains.read",      label: "Domains Read",      desc: "View domains" },
  { id: "domains.write",     label: "Domains Write",     desc: "Manage domains" },
  { id: "tags.read",         label: "Tags Read",         desc: "View tags" },
  { id: "tags.write",        label: "Tags Write",        desc: "Manage tags" },
  { id: "folders.read",      label: "Folders Read",      desc: "View folders" },
  { id: "folders.write",     label: "Folders Write",     desc: "Manage folders" },
  { id: "webhooks.read",     label: "Webhooks Read",     desc: "View webhook configs" },
  { id: "webhooks.write",    label: "Webhooks Write",    desc: "Manage webhooks" },
];

// KPI tile

function KpiTile({ label, value, icon: Icon, accent }: {
  label: string; value: string | number; icon: React.ComponentType<{ className?: string }>; accent: string;
}) {
  return (
    <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
      <CardContent className="p-4">
        <div className="flex items-center justify-between gap-2">
          <span className="text-[11px] font-medium uppercase tracking-[0.07em] leading-tight text-[var(--text-300)] min-w-0 flex-1">{label}</span>
          <Icon className={cn("h-4 w-4 shrink-0", accent)} />
        </div>
        <div className="mt-1.5 text-[22px] font-semibold tabular-nums leading-tight text-[var(--text-100)]">{value}</div>
      </CardContent>
    </Card>
  );
}

// Same rule as the server (internal/apitokens): "*" or "full" means every scope,
// and a blank value is how full access was stored before migration 047.
function isFullAccess(scopes?: string | null) {
  const s = (scopes ?? "").trim();
  return s === "" || s === "*" || s.toLowerCase() === "full";
}

export default function ApiTokensPage() {
  const fmt = useDateFormat();
  const activeWorkspace = useWorkspaceStore((s) => s.activeWorkspace);
  const workspaceId = activeWorkspace?.id ?? "";
  const queryClient = useQueryClient();
  const canTokens = useFeature("api_access");
  const openUpgrade = useUpgrade();

  const [dialogOpen, setDialogOpen] = useState(false);
  const [name, setName] = useState("");
  const [nameError, setNameError] = useState<string | null>(null);
  const [selectedScopes, setSelectedScopes] = useState<string[]>([]);
  const [createdKey, setCreatedKey] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  // `copied` flips back after 2 s; this remembers whether the key was ever copied.
  const [keyCopied, setKeyCopied] = useState(false);
  const [confirmCloseKey, setConfirmCloseKey] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<{ id: string; name: string } | null>(null);

  const { data, isLoading: queryLoading, isError, error, refetch, isFetching } = useQuery({
    queryKey: queryKeys.tokens.list(workspaceId),
    queryFn: () => api.tokens.list(workspaceId),
    enabled: !!workspaceId,
  });
  // Disabled until the workspace hydrates; TanStack v5 reports isLoading=false
  // then, so the empty state is not shown before the data could arrive.
  const isLoading = !workspaceId || queryLoading;
  const tokens = data?.tokens ?? [];
  const usage = data?.usage;

  // Trust the server's percentage when it sends one: it is the same figure the
  // enforcer warns on, so the bar and the 429 agree. Fall back to computing it
  // only when a quota is present without one.
  const quotaPercent = useMemo(() => {
    if (!usage) return null;
    if (typeof usage.percentUsed === "number") return usage.percentUsed;
    if (!usage.quota) return null;
    return Math.round((usage.requestsThisMonth / usage.quota) * 100);
  }, [usage]);

  const stats = useMemo(() => {
    const total = tokens.length;
    const recentlyUsed = tokens.filter((t) => {
      if (!t.lastUsedAt) return false;
      const diff = Date.now() - new Date(t.lastUsedAt).getTime();
      return diff <= 7 * 24 * 60 * 60 * 1000;
    }).length;
    // Full access has been stored as "*" since migration 047; blank is the old form.
    const fullAccess = tokens.filter((t) => isFullAccess(t.scopes)).length;
    return { total, recentlyUsed, fullAccess };
  }, [tokens]);

  const createMutation = useMutation({
    mutationFn: (payload: { name: string; scopes: string }) =>
      api.tokens.create({ ...payload, workspaceId }),
    onSuccess: (res) => {
      setCreatedKey(res.key);
      queryClient.invalidateQueries({ queryKey: queryKeys.tokens.list(workspaceId) });
      toast.success("API token created");
    },
    onError: (err: unknown) => {
      if (err && typeof err === "object" && "body" in err && (((err as { body?: { code?: string } }).body)?.code === "upgrade_required")) return;
      toast.error(err instanceof Error ? err.message : "Failed to create token");
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) => api.tokens.delete(id, workspaceId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: queryKeys.tokens.list(workspaceId) });
      toast.success("Token revoked");
      setDeleteTarget(null);
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : "Failed to revoke token"),
  });

  const handleCreateClick = () => {
    if (!canTokens) { openUpgrade({ feature: "api_access", requiredPlan: "pro" }); return; }
    setDialogOpen(true);
  };

  const handleCreate = () => {
    if (!name.trim()) { setNameError("Give the token a name."); return; }
    setNameError(null);
    createMutation.mutate({ name: name.trim(), scopes: selectedScopes.join(" ") });
  };

  const handleCopy = async () => {
    if (!createdKey) return;
    try {
      await navigator.clipboard.writeText(createdKey);
      setCopied(true);
      setKeyCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      toast.error("Couldn't copy. Select the token and copy it manually.");
    }
  };

  const resetDialog = () => {
    setName("");
    setNameError(null);
    setSelectedScopes([]);
    setCreatedKey(null);
    setCopied(false);
    setKeyCopied(false);
    setDialogOpen(false);
  };

  // The token is shown once. Outside clicks and Escape are blocked while it is
  // on screen, so a close here is the X or Done: ask first if it was never copied.
  const requestClose = () => {
    if (createdKey && !keyCopied) { setConfirmCloseKey(true); return; }
    resetDialog();
  };

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex items-end justify-between gap-3">
        <div className="min-w-0">
          <h1 className="hidden md:flex text-2xl font-bold tracking-tight items-center gap-2">
            API Tokens
            {!canTokens && <ProBadge />}
          </h1>
          <p className="hidden md:block text-sm text-[var(--text-300)] mt-1">
            Create scoped tokens to access the TRIMS public API from your own apps and scripts.
          </p>
        </div>
        <Dialog open={dialogOpen} onOpenChange={(o) => (o ? setDialogOpen(true) : requestClose())}>
          {canTokens ? (
            <DialogTrigger asChild>
              <Button aria-label="New token" className="h-9 gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] px-3 shrink-0">
                <IconPlus className="h-4 w-4" />
                <span className="hidden sm:inline">New Token</span>
              </Button>
            </DialogTrigger>
          ) : (
            <Button onClick={handleCreateClick} aria-label="New token (Pro plan required)" className="h-9 gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] px-3 shrink-0">
              <IconPlus className="h-4 w-4" />
              <span className="hidden sm:inline">New Token</span>
              <ProBadge tone="onBrand" className="ml-1" />
            </Button>
          )}
          <CreateDialogContent
            createdKey={createdKey}
            copied={copied}
            onCopy={handleCopy}
            onDone={requestClose}
            name={name}
            setName={(v) => { setName(v); if (nameError) setNameError(null); }}
            nameError={nameError}
            selectedScopes={selectedScopes}
            setSelectedScopes={setSelectedScopes}
            onCreate={handleCreate}
            isPending={createMutation.isPending}
          />
        </Dialog>
      </div>

      {/* Stats */}
      {!isLoading && !isError && tokens.length > 0 && (
        <div className="grid gap-3 grid-cols-2 lg:grid-cols-3">
          <KpiTile label="Total tokens" value={stats.total} icon={IconKey} accent="text-[var(--brand)]" />
          <KpiTile label="Used (7d)" value={stats.recentlyUsed} icon={IconBolt} accent="text-[var(--success)]" />
          <KpiTile label="Full-access" value={stats.fullAccess} icon={IconShield} accent="text-[var(--warning)]" />
        </div>
      )}

      {/* Monthly consumption. The quota is a cliff: showing it here is how a
          customer notices before their integration starts getting 429s. */}
      {!isLoading && usage && (
        <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.4)]">
          <CardContent className="p-5">
            <div className="flex flex-wrap items-baseline justify-between gap-2">
              <p className="text-sm font-medium text-[var(--text-100)]">API usage this month</p>
              <p className="text-xs text-[var(--text-300)]">
                Resets {fmt.date(usage.resetsAt)}
                {usage.ratePerMinute ? ` · ${usage.ratePerMinute.toLocaleString()}/min limit` : ""}
              </p>
            </div>

            <p className="mt-2 text-2xl font-bold tabular-nums text-[var(--text-100)]">
              {usage.requestsThisMonth.toLocaleString()}
              {usage.quota ? (
                <span className="text-sm font-medium text-[var(--text-300)]">
                  {" "}/ {usage.quota.toLocaleString()} requests
                </span>
              ) : (
                <span className="text-sm font-medium text-[var(--text-300)]"> requests</span>
              )}
            </p>

            {quotaPercent !== null && (
              <>
                <div
                  className="mt-3 h-1.5 w-full overflow-hidden rounded-full bg-[var(--bg-elevated)]"
                  role="progressbar"
                  aria-valuenow={quotaPercent}
                  aria-valuemin={0}
                  aria-valuemax={100}
                  aria-label="Monthly API quota used"
                >
                  <div
                    className={`h-full rounded-full transition-all ${
                      quotaPercent >= 100 ? "bg-red-500" : quotaPercent >= 80 ? "bg-amber-400" : "bg-[var(--brand)]"
                    }`}
                    style={{ width: `${Math.min(100, quotaPercent)}%` }}
                  />
                </div>
                {quotaPercent >= 80 && (
                  <p className={`mt-2 text-xs ${quotaPercent >= 100 ? "text-[var(--danger)]" : "text-[var(--warning)]"}`}>
                    {quotaPercent >= 100
                      ? `Monthly quota used up. API requests are refused until ${fmt.date(usage.resetsAt)}.`
                      : `You've used ${quotaPercent}% of this month's quota. It resets ${fmt.date(usage.resetsAt)}.`}
                    {" "}
                    <Link href="/billing" className="font-medium underline underline-offset-2">Compare plans</Link>
                  </p>
                )}
              </>
            )}
          </CardContent>
        </Card>
      )}

      {/* Reference card */}
      <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.4)]">
        <CardContent className="flex flex-col gap-3 p-5 sm:flex-row sm:items-center sm:justify-between">
          <div className="flex items-center gap-3 min-w-0">
            <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-lg bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
              <IconCode className="h-5 w-5" />
            </div>
            <div className="min-w-0">
              <p className="text-sm font-medium text-[var(--text-100)]">Public API Documentation</p>
              {/* Wraps instead of truncating, so the auth half is readable on a phone. */}
              <p className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs text-[var(--text-300)]">
                <span>Base URL <code className="break-all font-mono text-[var(--brand)]">{PUBLIC_API_BASE}</code></span>
                <span aria-hidden="true">·</span>
                <span>Auth <code className="font-mono">Bearer trims_xxx</code></span>
              </p>
            </div>
          </div>
          <Button variant="outline" size="sm" asChild className="gap-1.5 shrink-0">
            {/* The spec is a static file (public/openapi.json, also served by the
                backend at /openapi.json). /api/v1/openapi.json doesn't exist. */}
            <a href="/openapi.json" target="_blank" rel="noreferrer">
              <IconExternalLink className="h-3.5 w-3.5" /> OpenAPI Spec
            </a>
          </Button>
        </CardContent>
      </Card>

      {/* Token list */}
      {isLoading ? (
        <ListSkeleton />
      ) : isError && !data ? (
        /* A failed request must not read "No API tokens yet". */
        <Card role="alert" className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.4)]">
          <CardContent className="flex flex-col items-center gap-3 px-6 py-10 text-center">
            <p className="text-sm font-semibold text-[var(--text-100)]">Couldn&apos;t load API tokens.</p>
            {error instanceof Error && error.message && (
              <p className="max-w-md text-xs text-[var(--text-300)]">{error.message}</p>
            )}
            <Button variant="outline" size="sm" onClick={() => refetch()} disabled={isFetching} className="gap-1.5">
              {isFetching && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
              Retry
            </Button>
          </CardContent>
        </Card>
      ) : tokens.length === 0 ? (
        <EmptyState onCreate={handleCreateClick} locked={!canTokens} />
      ) : (
        <div className="space-y-3">
          {tokens.map((token, idx) => (
            <motion.div
              key={token.id}
              initial={{ opacity: 0, y: 4 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ delay: Math.min(idx * 0.025, 0.2) }}
            >
              <TokenCard token={token} onDelete={() => setDeleteTarget({ id: token.id, name: token.name })} />
            </motion.div>
          ))}
        </div>
      )}

      {/* Confirm closing the new token before it was copied */}
      <AlertDialog open={confirmCloseKey} onOpenChange={setConfirmCloseKey}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Close without copying the token?</AlertDialogTitle>
            <AlertDialogDescription>
              You won&apos;t be able to see this token again. If you lose it, revoke it and create a new one.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Keep open</AlertDialogCancel>
            <AlertDialogAction onClick={() => { setConfirmCloseKey(false); resetDialog(); }}>Close without copying</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* Delete dialog */}
      <AlertDialog
        open={!!deleteTarget}
        onOpenChange={(open) => { if (!open && !deleteMutation.isPending) setDeleteTarget(null); }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Revoke token?</AlertDialogTitle>
            <AlertDialogDescription>
              Apps using &ldquo;{deleteTarget?.name}&rdquo; will immediately stop being able to authenticate.
              This cannot be undone.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleteMutation.isPending}>Cancel</AlertDialogCancel>
            <AlertDialogAction
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
              disabled={deleteMutation.isPending}
              onClick={(e) => {
                // Stay open until the request finishes; onSuccess closes it.
                e.preventDefault();
                if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
              }}
            >
              {deleteMutation.isPending && <IconLoader2 className="mr-2 h-4 w-4 animate-spin" />}
              Revoke
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

// Token card

function TokenCard({ token, onDelete }: {
  token: { id: string; name: string; partialKey?: string | null; scopes?: string | null; createdAt: string; lastUsedAt?: string | null; expiresAt?: string | null };
  onDelete: () => void;
}) {
  // "*" (or the old blank value) is full access, not a scope named "*".
  const scopeList = isFullAccess(token.scopes) ? [] : (token.scopes ?? "").split(/\s+/).filter(Boolean);
  const lastUsed = token.lastUsedAt
    ? `Used ${formatDistanceToNow(new Date(token.lastUsedAt), { addSuffix: true })}`
    : "Never used";
  const expires = token.expiresAt ? `Expires ${formatDistanceToNow(new Date(token.expiresAt), { addSuffix: true })}` : null;

  return (
    <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)] transition-colors hover:border-[var(--border-default)]">
      <CardContent className="flex items-center gap-3 p-4">
        <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
          <IconKey className="h-4 w-4" />
        </div>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <p className="text-sm font-medium text-[var(--text-100)] truncate">{token.name}</p>
            <code className="rounded bg-[var(--bg-overlay)] px-1.5 py-px text-[11px] font-mono text-[var(--text-300)]">
              trims_…{token.partialKey ?? ""}
            </code>
          </div>
          <div className="mt-1 flex flex-wrap items-center gap-1.5">
            {scopeList.length === 0 ? (
              <Badge variant="outline" className="text-[11px] border-amber-500/30 text-[var(--warning)] bg-amber-500/10 gap-1">
                <IconShield className="h-2.5 w-2.5" /> Full access
              </Badge>
            ) : (
              <>
                {scopeList.slice(0, 4).map((scope) => (
                  <Badge key={scope} variant="secondary" className="text-[11px] font-mono">{scope}</Badge>
                ))}
                {scopeList.length > 4 && (
                  <Badge variant="secondary" className="text-[11px]">+{scopeList.length - 4}</Badge>
                )}
              </>
            )}
          </div>
          <p className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[12px] text-[var(--text-300)]">
            <span className="inline-flex items-center gap-1">
              <IconClock className="h-3 w-3" />
              Created {formatDistanceToNow(new Date(token.createdAt), { addSuffix: true })}
            </span>
            <span>{lastUsed}</span>
            {expires && <span>{expires}</span>}
          </p>
        </div>
        <Button
          variant="ghost"
          size="icon"
          className="h-8 w-8 shrink-0 text-[var(--text-300)] hover:text-destructive"
          onClick={onDelete}
          aria-label={`Revoke token ${token.name}`}
        >
          <IconTrash className="h-4 w-4" />
        </Button>
      </CardContent>
    </Card>
  );
}

// Create dialog

function CreateDialogContent({
  createdKey, copied, onCopy, onDone, name, setName, nameError, selectedScopes, setSelectedScopes, onCreate, isPending,
}: {
  createdKey: string | null; copied: boolean; onCopy: () => void; onDone: () => void;
  name: string; setName: (v: string) => void; nameError: string | null;
  selectedScopes: string[]; setSelectedScopes: React.Dispatch<React.SetStateAction<string[]>>;
  onCreate: () => void; isPending: boolean;
}) {
  return (
    <DialogContent
      className="sm:max-w-lg max-h-[90vh] overflow-y-auto"
      // Shown once: an outside click or Escape must not discard it.
      onInteractOutside={(e) => { if (createdKey) e.preventDefault(); }}
      onEscapeKeyDown={(e) => { if (createdKey) e.preventDefault(); }}
    >
      <DialogHeader>
        <DialogTitle>{createdKey ? "Token created" : "Create API token"}</DialogTitle>
        <DialogDescription>
          {createdKey
            ? "Copy this key now. For security, you won't be able to view it again."
            : "Issue a scoped token your application can use as a Bearer credential against the TRIMS API."}
        </DialogDescription>
      </DialogHeader>

      {createdKey ? (
        <div className="space-y-4">
          <div className="flex items-start gap-2 rounded-lg border border-amber-500/20 bg-amber-500/5 p-3">
            <IconAlertTriangle className="h-5 w-5 shrink-0 text-amber-500 mt-0.5" />
            <p className="text-xs text-amber-700 dark:text-[var(--warning)] leading-relaxed">
              Treat this token like a password. Anyone with it can act on your workspace within its scopes.
            </p>
          </div>
          <div className="flex items-center gap-2 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-base)] p-3">
            <code className="flex-1 break-all text-xs font-mono text-[var(--text-100)]">{createdKey}</code>
            <Button variant="ghost" size="sm" onClick={onCopy} className="gap-1.5 shrink-0">
              {copied ? <IconCheck className="h-4 w-4 text-[var(--success)]" /> : <IconCopy className="h-4 w-4" />}
              {copied ? "Copied" : "Copy"}
            </Button>
          </div>
          <DialogFooter>
            <Button onClick={onDone} className="bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]">Done</Button>
          </DialogFooter>
        </div>
      ) : (
        <div className="space-y-5">
          <div className="space-y-2">
            <Label htmlFor="token-name">Name</Label>
            <Input
              id="token-name"
              placeholder="e.g. Production backend"
              value={name}
              onChange={(e) => setName(e.target.value)}
              aria-invalid={!!nameError}
              aria-describedby={nameError ? "token-name-error token-name-hint" : "token-name-hint"}
              autoFocus
            />
            {nameError && <p id="token-name-error" role="alert" className="text-[12px] text-[var(--danger)]">{nameError}</p>}
            <p id="token-name-hint" className="text-[12px] text-[var(--text-300)]">A label so you can recognise this token later.</p>
          </div>

          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <Label>Scopes</Label>
              <span className="text-[12px] text-[var(--text-300)]">
                {selectedScopes.length === 0 ? "Full access" : `${selectedScopes.length} selected`}
              </span>
            </div>
            <p className="text-[12px] text-[var(--text-300)]">
              Leave empty for full access, or pick the minimum permissions this token needs.
            </p>
            <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2 max-h-[260px] overflow-y-auto rounded-lg border border-[var(--border-subtle)] p-2">
              {AVAILABLE_SCOPES.map((scope) => {
                const active = selectedScopes.includes(scope.id);
                return (
                  <label
                    key={scope.id}
                    className={cn(
                      "flex items-start gap-2 rounded-md border p-2 cursor-pointer text-left transition-colors",
                      active
                        ? "border-[rgba(var(--brand-rgb),0.4)] bg-[rgba(var(--brand-rgb),0.05)]"
                        : "border-transparent hover:bg-[rgba(var(--bg-overlay-rgb),0.5)]"
                    )}
                  >
                    <Checkbox
                      checked={active}
                      onCheckedChange={(checked) =>
                        setSelectedScopes((prev) =>
                          checked ? [...prev, scope.id] : prev.filter((s) => s !== scope.id)
                        )
                      }
                      className="mt-0.5"
                    />
                    <div className="min-w-0">
                      <p className="text-xs font-mono text-[var(--text-100)]">{scope.label}</p>
                      <p className="text-[11px] text-[var(--text-300)] leading-tight">{scope.desc}</p>
                    </div>
                  </label>
                );
              })}
            </div>
          </div>

          <DialogFooter>
            <Button onClick={onCreate} disabled={isPending} className="bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]">
              {isPending && <IconLoader2 className="h-4 w-4 mr-2 animate-spin" />}
              Create token
            </Button>
          </DialogFooter>
        </div>
      )}
    </DialogContent>
  );
}

// Empty state

function EmptyState({ onCreate, locked }: { onCreate: () => void; locked: boolean }) {
  return (
    <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.4)]">
      <CardContent className="px-6 py-12">
        <div className="mx-auto max-w-md text-center space-y-4">
          <div className="mx-auto h-12 w-12 rounded-2xl bg-[rgba(var(--brand-rgb),0.1)] flex items-center justify-center">
            <IconKey className="h-6 w-6 text-[var(--brand)]" />
          </div>
          <div className="space-y-1.5">
            <h3 className="text-base font-semibold">No API tokens yet</h3>
            <p className="text-sm text-[var(--text-300)]">
              Issue scoped tokens for your scripts, server code, and integrations. Each token can be revoked at any time.
            </p>
          </div>
          <Button onClick={onCreate} className="bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] gap-1.5">
            <IconPlus className="h-4 w-4" /> Create your first token
            {locked && <ProBadge tone="onBrand" className="ml-1" />}
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}

function ListSkeleton() {
  return (
    <div className="space-y-3">
      {Array.from({ length: 3 }).map((_, i) => (
        <Card key={i} className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
          <CardContent className="flex items-center gap-3 py-4">
            <Skeleton className="h-9 w-9 rounded-lg" />
            <div className="flex-1 space-y-2">
              <Skeleton className="h-3.5 w-40" />
              <Skeleton className="h-2.5 w-56" />
            </div>
            <Skeleton className="h-8 w-8" />
          </CardContent>
        </Card>
      ))}
    </div>
  );
}
