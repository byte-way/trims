"use client";

import { useEffect, useMemo, useState } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { motion } from "framer-motion";
import { format, formatDistanceToNow, isPast } from "date-fns";
import { useAppStore } from "@/lib/store";
import { apiFetch } from "@/lib/api";
import { toast } from "sonner";
import {
  IconAlertTriangle, IconBolt, IconCheck, IconClock, IconCode, IconCopy,
  IconKey, IconLoader2, IconPlus, IconTrash,
} from "@tabler/icons-react";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/skeleton";
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent,
  AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger,
} from "@/components/ui/dialog";
import { cn } from "@/lib/utils";
import { useFeatureAccess } from "@/lib/hooks/use-plan-features";
import { UpgradeGate } from "@/components/shared/upgrade-gate";
import { useUpgrade, ProBadge } from "@/components/billing/premium-lock";

interface EmbedToken {
  id: string;
  linkId?: string;
  expiresAt: string;
  createdAt: string;
  active: boolean;
}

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

// Snippet builder + copy

// Lifetimes offered on create; sent to the backend as expiresInDays. Tokens do
// not expire by default, so "never" omits the field.
const EXPIRY_OPTIONS = ["never", 30, 90, 365] as const;
type ExpiryDays = (typeof EXPIRY_OPTIONS)[number];

/**
 * A token's expiry, or null when it never expires. Blank, unparseable and Go
 * zero-time ("0001-01-01…") values all mean "no expiry".
 */
function expiryDate(value: string | null | undefined): Date | null {
  if (!value) return null;
  const d = new Date(value);
  if (!Number.isFinite(d.getTime()) || d.getUTCFullYear() < 1971) return null;
  return d;
}

// public/embed.js finds every [data-trims-embed] element and renders the widget
// into it. The origin defaults to production so the server render and the
// first client render agree; it switches to the current origin after mount.
function useEmbedOrigin() {
  const [origin, setOrigin] = useState("https://trims.app");
  useEffect(() => { setOrigin(window.location.origin); }, []);
  return origin;
}

function buildSnippet(origin: string, token: string | null) {
  return `<div data-trims-embed="${token ?? "YOUR_EMBED_TOKEN"}" data-height="420"></div>
<script src="${origin}/embed.js" async></script>`;
}

async function copyText(text: string, label: string) {
  try {
    await navigator.clipboard.writeText(text);
    toast.success(`${label} copied`);
  } catch {
    toast.error("Could not copy to clipboard");
  }
}

export default function EmbedTokensPage() {
  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id;
  const queryClient = useQueryClient();
  const openUpgrade = useUpgrade();

  // /api/embed-tokens is gated behind advanced analytics on the server, so the
  // UI says so up front instead of firing a request that 403s and rendering an
  // empty list that looks like a bug.
  const access = useFeatureAccess("advanced_analytics");

  const [showCreate, setShowCreate] = useState(false);
  const [newToken, setNewToken] = useState<string | null>(null);
  const [newTokenExpiry, setNewTokenExpiry] = useState<string | null>(null);
  const [expiryDays, setExpiryDays] = useState<ExpiryDays>("never");
  const [deleteTarget, setDeleteTarget] = useState<string | null>(null);
  const origin = useEmbedOrigin();
  const closeCreate = () => { setShowCreate(false); setNewToken(null); setNewTokenExpiry(null); };

  const { data, isLoading } = useQuery({
    queryKey: ["embed-tokens", workspaceId],
    queryFn: async () => {
      const res = await apiFetch<{ tokens?: Array<EmbedToken & { expires_at?: string }> }>(
        `/api/embed-tokens?workspaceId=${encodeURIComponent(workspaceId ?? "")}`,
      );
      // Accept expires_at as well as expiresAt.
      return { tokens: (res?.tokens ?? []).map((t) => ({ ...t, expiresAt: t.expiresAt ?? t.expires_at ?? "" })) };
    },
    // Derived from the same value that drives the render, so the fetch and the
    // lock can never disagree.
    enabled: !!workspaceId && access === "granted",
  });
  const tokens = data?.tokens || [];

  const stats = useMemo(() => {
    const total = tokens.length;
    const active = tokens.filter((t) => {
      const exp = expiryDate(t.expiresAt);
      return t.active && !(exp && isPast(exp));
    }).length;
    const expiringSoon = tokens.filter((t) => {
      const exp = expiryDate(t.expiresAt);
      if (!t.active || !exp || isPast(exp)) return false;
      const diff = exp.getTime() - Date.now();
      return diff > 0 && diff < 7 * 24 * 60 * 60 * 1000; // < 7 days
    }).length;
    return { total, active, expiringSoon };
  }, [tokens]);

  const createMutation = useMutation({
    mutationFn: (days: ExpiryDays) =>
      apiFetch<{ id: string; token: string; expiresAt?: string; expires_at?: string }>("/api/embed-tokens", {
        method: "POST",
        body: JSON.stringify(days === "never" ? { workspaceId } : { workspaceId, expiresInDays: days }),
      }),
    onSuccess: (data) => {
      setNewToken(data.token);
      setNewTokenExpiry(data.expiresAt ?? data.expires_at ?? null);
      queryClient.invalidateQueries({ queryKey: ["embed-tokens"] });
      toast.success("Embed token created");
    },
    onError: () => toast.error("Failed to create embed token"),
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) => apiFetch(`/api/embed-tokens/${id}`, { method: "DELETE" }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["embed-tokens"] });
      toast.success("Token revoked");
      setDeleteTarget(null);
    },
    onError: () => toast.error("Failed to revoke token"),
  });

  return (
    <div className="space-y-6">
      {/* Header.
          On a phone the title is in the top bar, so this row holds only the action.
          When the feature is locked there is no action worth a row: the lock card
          below already carries the upgrade button, and repeating it here as a bare
          black "+" (its Pro badge was invisible) is what made the top of the page
          look broken. */}
      <div className={cn("items-end justify-between gap-3", access === "denied" ? "hidden md:flex" : "flex")}>
        <div className="hidden min-w-0 md:block">
          <h1 className="text-2xl font-bold tracking-tight">Embed</h1>
          <p className="text-sm text-[var(--text-300)] mt-1">
            Generate expiring tokens that authenticate the analytics widget on your own pages.
          </p>
        </div>
        {access === "denied" ? (
          <Button
            className="h-9 gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] px-3 shrink-0"
            onClick={() => openUpgrade({
              feature: "advanced_analytics",
              message: "Embeddable analytics widgets are part of the Pro plan.",
            })}
          >
            <IconPlus className="h-4 w-4" />
            New token
            <ProBadge tone="onBrand" />
          </Button>
        ) : (
          <Dialog open={showCreate} onOpenChange={(open) => { if (open) setShowCreate(true); else closeCreate(); }}>
            <DialogTrigger asChild>
              <Button className="h-10 w-full gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] px-3 shrink-0 md:h-9 md:w-auto">
                <IconPlus className="h-4 w-4" />
                New token
              </Button>
            </DialogTrigger>
            <CreateDialog
              origin={origin}
              newToken={newToken}
              newTokenExpiry={newTokenExpiry}
              expiryDays={expiryDays}
              onExpiryChange={setExpiryDays}
              isPending={createMutation.isPending}
              onGenerate={() => createMutation.mutate(expiryDays)}
              onClose={closeCreate}
            />
          </Dialog>
        )}
      </div>

      {/* Stats */}
      {!isLoading && tokens.length > 0 && (
        <div className="grid gap-3 grid-cols-2 lg:grid-cols-3">
          <KpiTile label="Total Tokens" value={stats.total} icon={IconKey} accent="text-[var(--brand)]" />
          <KpiTile label="Active" value={stats.active} icon={IconBolt} accent="text-[var(--success)]" />
          <KpiTile label="Expiring soon" value={stats.expiringSoon} icon={IconClock} accent="text-[var(--warning)]" />
        </div>
      )}

      {/* Snippet reference.
          Copy sits in the heading row instead of as a full-width bar between the
          text and the code, and the code wraps: on a phone it ran off the right
          edge, so the one thing this card exists to show was cut in half. */}
      <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.4)]">
        <CardContent className="space-y-3 p-4 sm:p-5">
          <div className="flex items-center justify-between gap-3">
            <h3 className="flex min-w-0 items-center gap-2 text-sm font-semibold">
              <IconCode className="h-4 w-4 shrink-0 text-[var(--brand)]" /> Embed snippet
            </h3>
            <Button
              variant="outline"
              size="sm"
              className="h-8 shrink-0 gap-1.5"
              onClick={() => copyText(buildSnippet(origin, null), "Snippet")}
            >
              <IconCopy className="h-3.5 w-3.5" /> Copy
            </Button>
          </div>
          <p className="text-xs leading-relaxed text-[var(--text-300)]">
            Paste this where the widget should appear and replace the placeholder with a token. Each element
            with <code className="font-mono">data-trims-embed</code> becomes a widget; <code className="font-mono">data-height</code> sets
            its height in pixels. Tokens never expire unless you give them a lifetime (30, 90 or 365 days), and
            you can revoke one here at any time.
          </p>
          <pre className="whitespace-pre-wrap rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-base)] p-3 font-mono text-[12px] leading-relaxed text-[var(--text-200)] [overflow-wrap:anywhere] sm:p-4 sm:text-xs">
{buildSnippet(origin, null)}
          </pre>
        </CardContent>
      </Card>

      {/* List. UpgradeGate handles all three states: granted renders the list,
          loading renders a skeleton, denied renders the lock + upgrade CTA. */}
      <UpgradeGate feature="advanced_analytics" label="embeddable widgets">
        {isLoading ? (
          <ListSkeleton />
        ) : tokens.length === 0 ? (
          <EmptyState onCreate={() => setShowCreate(true)} />
        ) : (
          <div className="space-y-3">
            {tokens.map((token, idx) => (
              <motion.div
                key={token.id}
                initial={{ opacity: 0, y: 4 }}
                animate={{ opacity: 1, y: 0 }}
                transition={{ delay: Math.min(idx * 0.025, 0.2) }}
              >
                <TokenCard token={token} onDelete={() => setDeleteTarget(token.id)} />
              </motion.div>
            ))}
          </div>
        )}
      </UpgradeGate>

      {/* Delete dialog */}
      <AlertDialog open={!!deleteTarget} onOpenChange={(open) => !open && setDeleteTarget(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Revoke embed token?</AlertDialogTitle>
            <AlertDialogDescription>
              Widgets using this token will stop loading immediately. You can issue a new one any time.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
              onClick={() => deleteTarget && deleteMutation.mutate(deleteTarget)}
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

function TokenCard({ token, onDelete }: { token: EmbedToken; onDelete: () => void }) {
  const expiry = expiryDate(token.expiresAt);
  const expired = !!expiry && isPast(expiry);
  const active = token.active && !expired;
  const expiresIn = expiry ? formatDistanceToNow(expiry, { addSuffix: true }) : "";
  const expiresOn = expiry ? format(expiry, "PP") : "";
  const created = formatDistanceToNow(new Date(token.createdAt), { addSuffix: true });

  return (
    <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)] transition-colors hover:border-[var(--border-default)]">
      <CardContent className="flex items-center gap-3 p-4">
        <div className={cn(
          "flex h-9 w-9 shrink-0 items-center justify-center rounded-lg",
          active ? "bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]" : "bg-[var(--bg-overlay)] text-[var(--text-400)]"
        )}>
          <IconCode className="h-4 w-4" />
        </div>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2 flex-wrap">
            <code className="rounded bg-[var(--bg-overlay)] px-1.5 py-px text-[12px] font-mono text-[var(--text-200)]">
              Token …{token.id.slice(-8)}
            </code>
            <Badge
              variant="outline"
              className={cn(
                "text-[11px] gap-1",
                expired
                  ? "text-destructive border-destructive/30 bg-destructive/10"
                  : active
                  ? "text-[var(--success)] border-emerald-500/30 bg-emerald-500/10"
                  : "text-[var(--text-400)] border-[var(--border-subtle)]"
              )}
            >
              {expired ? "Expired" : active ? "Active" : "Inactive"}
            </Badge>
            {token.linkId && (
              <Badge variant="secondary" className="text-[11px] font-mono">
                link: {token.linkId.slice(0, 8)}…
              </Badge>
            )}
          </div>
          <p className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[12px] text-[var(--text-300)]">
            <span className="inline-flex items-center gap-1">
              <IconClock className="h-3 w-3" /> Created {created}
            </span>
            {expiry ? (
              <span title={expiry.toISOString()}>
                {expired ? "Expired" : "Expires"} {expiresOn} ({expiresIn})
              </span>
            ) : (
              <span>Never expires</span>
            )}
          </p>
        </div>
        <Button
          variant="ghost"
          size="icon"
          className="h-8 w-8 shrink-0 text-[var(--text-300)] hover:text-destructive"
          onClick={onDelete}
          aria-label="Revoke token"
        >
          <IconTrash className="h-4 w-4" />
        </Button>
      </CardContent>
    </Card>
  );
}

// Create dialog

function CreateDialog({ origin, newToken, newTokenExpiry, expiryDays, onExpiryChange, isPending, onGenerate, onClose }: {
  origin: string;
  newToken: string | null;
  newTokenExpiry: string | null;
  expiryDays: ExpiryDays;
  onExpiryChange: (days: ExpiryDays) => void;
  isPending: boolean;
  onGenerate: () => void;
  onClose: () => void;
}) {
  return (
    <DialogContent className="sm:max-w-lg max-w-[calc(100vw-1.5rem)] overflow-hidden">
      <DialogHeader>
        <DialogTitle>{newToken ? "Token generated" : "New embed token"}</DialogTitle>
        <DialogDescription>
          {newToken
            ? "Copy this token now. For security, you won't be able to view it again."
            : "Generates a token that authenticates the TRIMS analytics widget on any page."}
        </DialogDescription>
      </DialogHeader>

      {newToken ? (
        <div className="space-y-4 min-w-0">
          <div className="flex items-start gap-2 rounded-lg border border-amber-500/20 bg-amber-500/5 p-3">
            <IconAlertTriangle className="h-5 w-5 shrink-0 text-amber-500 mt-0.5" />
            <p className="text-xs text-amber-700 dark:text-[var(--warning)] leading-relaxed min-w-0">
              You can revoke this token any time, but you cannot view it again, so copy it now.
              {(() => {
                const exp = expiryDate(newTokenExpiry);
                return exp ? <> It expires on {format(exp, "PP")}.</> : <> It does not expire.</>;
              })()}
            </p>
          </div>

          <div className="space-y-2 min-w-0">
            <div className="flex items-center justify-between">
              <span className="text-[12px] font-medium uppercase tracking-wide text-[var(--text-300)]">Token</span>
              <Button variant="ghost" size="sm" className="h-6 gap-1.5 text-[12px]" onClick={() => copyText(newToken, "Token")}>
                <IconCopy className="h-3 w-3" /> Copy
              </Button>
            </div>
            <code className="block rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-base)] p-3 text-xs font-mono text-[var(--text-100)] break-all">
              {newToken}
            </code>
          </div>

          <div className="space-y-2 min-w-0">
            <div className="flex items-center justify-between">
              <span className="text-[12px] font-medium uppercase tracking-wide text-[var(--text-300)]">Embed snippet</span>
              <Button variant="ghost" size="sm" className="h-6 gap-1.5 text-[12px]" onClick={() => copyText(buildSnippet(origin, newToken), "Snippet")}>
                <IconCopy className="h-3 w-3" /> Copy
              </Button>
            </div>
            <pre className="max-w-full overflow-x-auto rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-base)] p-3 text-[12px] font-mono text-[var(--text-200)] leading-relaxed">
{buildSnippet(origin, newToken)}
            </pre>
          </div>

          <DialogFooter>
            <Button onClick={onClose} className="bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]">
              <IconCheck className="h-4 w-4 mr-1.5" /> Done
            </Button>
          </DialogFooter>
        </div>
      ) : (
        <div className="space-y-4">
          <p className="text-sm text-[var(--text-300)]">
            Embed tokens authenticate the read-only analytics widget on external sites. They cannot be used to
            create or modify resources. The token sits in your page&apos;s HTML, so anyone viewing the page can read
            the totals it shows.
          </p>
          <div className="space-y-2">
            <span id="embed-expiry-label" className="text-[12px] font-medium uppercase tracking-wide text-[var(--text-300)]">Expires after</span>
            <div role="radiogroup" aria-labelledby="embed-expiry-label" className="grid grid-cols-2 gap-2 sm:grid-cols-4">
              {EXPIRY_OPTIONS.map((days) => (
                <Button
                  key={days}
                  type="button"
                  role="radio"
                  aria-checked={expiryDays === days}
                  variant={expiryDays === days ? "default" : "outline"}
                  className={cn("h-9", expiryDays === days && "bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]")}
                  onClick={() => onExpiryChange(days)}
                >
                  {days === "never" ? "Never" : `${days} days`}
                </Button>
              ))}
            </div>
            <p className="text-[12px] text-[var(--text-300)]">
              Tokens don&apos;t expire unless you pick a lifetime. You can revoke one at any time.
            </p>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={onClose}>Cancel</Button>
            <Button onClick={onGenerate} disabled={isPending} className="bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]">
              {isPending && <IconLoader2 className="h-4 w-4 mr-2 animate-spin" />}
              Generate token
            </Button>
          </DialogFooter>
        </div>
      )}
    </DialogContent>
  );
}

// Empty state

function EmptyState({ onCreate }: { onCreate: () => void }) {
  return (
    <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.4)]">
      <CardContent className="px-6 py-12">
        <div className="mx-auto max-w-md text-center space-y-4">
          <div className="mx-auto h-12 w-12 rounded-2xl bg-[rgba(var(--brand-rgb),0.1)] flex items-center justify-center">
            <IconCode className="h-6 w-6 text-[var(--brand)]" />
          </div>
          <div className="space-y-1.5">
            <h3 className="text-base font-semibold">No embed tokens yet</h3>
            <p className="text-sm text-[var(--text-300)]">
              Generate an expiring token to render your analytics widget anywhere on the web.
            </p>
          </div>
          <Button onClick={onCreate} className="bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] gap-1.5">
            <IconPlus className="h-4 w-4" /> Generate your first token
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
              <Skeleton className="h-3.5 w-48" />
              <Skeleton className="h-2.5 w-32" />
            </div>
            <Skeleton className="h-8 w-8" />
          </CardContent>
        </Card>
      ))}
    </div>
  );
}
