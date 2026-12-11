"use client";

import { useEffect, useState, useCallback } from "react";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { useAuth } from "@/lib/auth-context";
import { ensureStepUp } from "@/lib/store/step-up-store";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { IconLoader2, IconSearch, IconLogin2 } from "@tabler/icons-react";
import { planLabelFor } from "@/lib/feature-min-plan";
import { ConfirmDialog, ErrorState } from "@/components/admin/ui";

type AdminWorkspace = Awaited<ReturnType<typeof api.admin.workspaces>>["workspaces"][number];

const PLANS = ["free", "basic", "pro", "intermediate", "advanced"];
// The customer-facing name plus the id the API uses: "intermediate" is sold as
// Business and "advanced" as Premium, and both "free" and "basic" read as Free.
const planName = (p: string) => `${planLabelFor(p)} · ${p}`;

export default function AdminWorkspacesPage() {
  const { user } = useAuth();
  const isSuper = user?.platformRole === "superadmin";
  const [search, setSearch] = useState("");
  const [workspaces, setWorkspaces] = useState<AdminWorkspace[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [savingId, setSavingId] = useState<string | null>(null);
  const [impersonatingId, setImpersonatingId] = useState<string | null>(null);
  // A plan pick waits here for confirmation instead of applying on selection,
  // even within the step-up window.
  const [pendingPlan, setPendingPlan] = useState<{ ws: AdminWorkspace; plan: string } | null>(null);
  const [lastQuery, setLastQuery] = useState("");

  const load = useCallback(async (q: string) => {
    setLoading(true);
    setLastQuery(q);
    try {
      const res = await api.admin.workspaces(q);
      setWorkspaces(res.workspaces);
      setLoadError(null);
    } catch (e) {
      // A failure says so, rather than "No workspaces found." like a real empty
      // search.
      const msg = e instanceof Error ? e.message : "Failed to load workspaces";
      setWorkspaces([]);
      setLoadError(msg);
      toast.error(msg);
    } finally {
      setLoading(false);
    }
  }, []);

  // Accept ?search= so other screens can deep-link a specific workspace (the
  // revenue table links here per subscription). Read from window rather than
  // useSearchParams: that hook forces a Suspense boundary during prerender, and
  // this is a client-only page anyway.
  useEffect(() => {
    const initial =
      typeof window !== "undefined"
        ? (new URLSearchParams(window.location.search).get("search") ?? "")
        : "";
    if (initial) setSearch(initial);
    load(initial);
  }, [load]);

  const handlePlanChange = async (ws: AdminWorkspace, plan: string) => {
    if (plan === ws.plan) return;
    if (!(await ensureStepUp())) return;
    setSavingId(ws.id);
    try {
      await api.admin.grantPlan(ws.id, plan);
      toast.success(`${ws.name} set to ${planName(plan)}`);
      setWorkspaces((prev) => prev.map((w) => (w.id === ws.id ? { ...w, plan } : w)));
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Failed to change plan");
    } finally {
      setSavingId(null);
    }
  };

  const handleImpersonate = async (ws: AdminWorkspace) => {
    // Set before step-up, so a second click while the prompt is open can't mint
    // a second impersonation link.
    if (impersonatingId) return;
    setImpersonatingId(ws.id);
    try {
      if (!(await ensureStepUp())) return;
      const res = await api.admin.impersonateWorkspace(ws.id);
      // Opening a tab after these awaits is usually blocked (and with noopener
      // there's no way to tell), so the link opens from the toast's own click.
      toast.success(`Impersonation link ready for ${res.ownerEmail} (owner of ${ws.name}), valid ${res.expiresIn}`, {
        duration: 60_000,
        action: { label: "Open", onClick: () => window.open(res.impersonateUrl, "_blank", "noopener,noreferrer") },
      });
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Impersonation failed");
    } finally {
      setImpersonatingId(null);
    }
  };

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-xl font-semibold">Workspaces</h1>
        <p className="text-sm text-[var(--text-300)]">Search workspaces and override subscription plans.</p>
      </div>

      <form
        onSubmit={(e) => {
          e.preventDefault();
          load(search);
        }}
        className="flex gap-2"
      >
        <div className="relative flex-1">
          <IconSearch className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-[var(--text-300)]" />
          <Input value={search} onChange={(e) => setSearch(e.target.value)} placeholder="Search by name, slug, or owner email" aria-label="Search workspaces" className="pl-9" />
        </div>
        <Button type="submit" variant="outline">Search</Button>
      </form>

      {loading ? (
        <div className="flex h-40 items-center justify-center">
          <IconLoader2 className="h-6 w-6 animate-spin text-muted-foreground" />
        </div>
      ) : loadError ? (
        <Card>
          <CardContent className="p-0">
            <ErrorState title="Couldn't load workspaces" message={loadError} onRetry={() => load(lastQuery)} />
          </CardContent>
        </Card>
      ) : (
        <Card>
          <CardContent className="p-0">
            <div className="divide-y divide-white/5">
              {workspaces.length === 0 && <p className="p-6 text-center text-sm text-[var(--text-300)]">No workspaces found.</p>}
              {workspaces.map((ws) => (
                <div key={ws.id} className="flex flex-col gap-3 p-4 sm:flex-row sm:items-center sm:gap-4">
                  <div className="min-w-0 flex-1">
                    <p className="truncate text-sm font-medium">{ws.name}</p>
                    <p className="truncate text-xs text-[var(--text-300)]" title={`/${ws.slug} · ${ws.ownerEmail}`}>/{ws.slug} · {ws.ownerEmail}</p>
                    <p className="mt-0.5 text-xs text-[var(--text-300)]">
                      {ws.memberCount} members · {ws.linkCount} links
                    </p>
                  </div>
                  <div className="flex flex-wrap items-center gap-2 sm:shrink-0">
                    {savingId === ws.id && <IconLoader2 className="h-4 w-4 animate-spin text-muted-foreground" />}
                    <Select
                      value={ws.plan}
                      onValueChange={(v) => { if (v !== ws.plan) setPendingPlan({ ws, plan: v }); }}
                      disabled={!isSuper || savingId === ws.id}
                    >
                      <SelectTrigger className="w-44" aria-label={`Plan for ${ws.name}`}>
                        <SelectValue>{planName(ws.plan)}</SelectValue>
                      </SelectTrigger>
                      {/* `admin-shell`: Radix portals this list outside the console layout. */}
                      <SelectContent className="admin-shell">
                        {PLANS.map((p) => (
                          <SelectItem key={p} value={p}>{planName(p)}</SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                    {isSuper && (
                      <Button
                        size="sm"
                        variant="outline"
                        className="gap-1.5"
                        onClick={() => handleImpersonate(ws)}
                        disabled={impersonatingId !== null}
                      >
                        {impersonatingId === ws.id ? <IconLoader2 className="h-3.5 w-3.5 animate-spin" /> : <IconLogin2 className="h-3.5 w-3.5" />}
                        Impersonate
                      </Button>
                    )}
                  </div>
                </div>
              ))}
            </div>
          </CardContent>
        </Card>
      )}

      <ConfirmDialog
        open={!!pendingPlan}
        onOpenChange={(o) => { if (!o) setPendingPlan(null); }}
        title={`Change ${pendingPlan?.ws.name ?? ""}'s plan?`}
        description={
          pendingPlan && (
            <>
              <p>
                /{pendingPlan.ws.slug} · owner {pendingPlan.ws.ownerEmail}
              </p>
              <p className="mt-2">
                From {planName(pendingPlan.ws.plan)} to {planName(pendingPlan.plan)}. Applies right away
                with a 30-day period. Nothing is charged, refunded or changed in Paddle.
              </p>
            </>
          )
        }
        confirmLabel="Change plan"
        onConfirm={() => { if (pendingPlan) void handlePlanChange(pendingPlan.ws, pendingPlan.plan); }}
      />
    </div>
  );
}
