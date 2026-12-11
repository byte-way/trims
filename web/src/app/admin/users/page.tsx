"use client";

import { useEffect, useState, useCallback } from "react";
import Link from "next/link";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { useAuth } from "@/lib/auth-context";
import { ensureStepUp } from "@/lib/store/step-up-store";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  AlertDialog,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { IconLoader2, IconSearch, IconLogin2, IconBan, IconLockOpen } from "@tabler/icons-react";
import { ErrorState } from "@/components/admin/ui";

type AdminUser = Awaited<ReturnType<typeof api.admin.users>>["users"][number];

export default function AdminUsersPage() {
  const { user } = useAuth();
  const isSuper = user?.platformRole === "superadmin";
  const [search, setSearch] = useState("");
  const [users, setUsers] = useState<AdminUser[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [lastQuery, setLastQuery] = useState("");

  const [banTarget, setBanTarget] = useState<AdminUser | null>(null);
  const [banReason, setBanReason] = useState("");
  // The account being banned. The dialog closes before the request, so the
  // row's own button has to show it is busy (and can't be clicked twice).
  const [banningId, setBanningId] = useState<string | null>(null);
  const [impersonating, setImpersonating] = useState<string | null>(null);
  const [unbanning, setUnbanning] = useState<string | null>(null);

  const load = useCallback(async (q: string) => {
    setLoading(true);
    setLastQuery(q);
    try {
      const res = await api.admin.users(q);
      setUsers(res.users);
      setLoadError(null);
    } catch (e) {
      // A failure says so, rather than "No users found." like a real empty
      // search.
      const msg = e instanceof Error ? e.message : "Failed to load users";
      setUsers([]);
      setLoadError(msg);
      toast.error(msg);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    load("");
  }, [load]);

  const handleImpersonate = async (u: AdminUser) => {
    // Set before step-up, so a second click while the prompt is open can't mint
    // a second impersonation link.
    if (impersonating) return;
    setImpersonating(u.id);
    try {
      if (!(await ensureStepUp())) return;
      const res = await api.admin.impersonate({ userId: u.id });
      // Opening a tab after these awaits is usually blocked (and with noopener
      // there's no way to tell), so the one-time link opens from the toast.
      toast.success(`Impersonation link ready for ${u.email} (valid ${res.expiresIn})`, {
        duration: 60_000,
        action: { label: "Open", onClick: () => window.open(res.impersonateUrl, "_blank", "noopener,noreferrer") },
      });
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Impersonation failed");
    } finally {
      setImpersonating(null);
    }
  };

  const handleBan = async () => {
    if (!banTarget) return;
    // The confirm dialog is closed before the 2FA prompt is raised.
    //
    // Both are Radix modals. Leaving this one mounted puts the step-up dialog
    // inside an active focus trap, with `pointer-events: none` on the body from
    // the outer layer: the same combination that made the Paddle checkout
    // overlay completely inert. The code would be visible and untypeable.
    // Values are snapshotted first so closing does not lose them.
    const target = banTarget;
    const reason = banReason.trim();
    setBanTarget(null);
    setBanReason("");

    setBanningId(target.id);
    try {
      if (!(await ensureStepUp())) return;
      await api.admin.banUser({ userId: target.id, reason: reason || undefined });
      toast.success(`${target.email} banned`);
      load(search);
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Ban failed");
    } finally {
      setBanningId(null);
    }
  };

  const handleUnban = async (u: AdminUser) => {
    setUnbanning(u.id);
    try {
      await api.admin.unban(u.email);
      toast.success(`${u.email} un-banned`);
      load(search);
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Un-ban failed");
    } finally {
      setUnbanning(null);
    }
  };

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-xl font-semibold">Users</h1>
        <p className="text-sm text-[var(--text-300)]">Search accounts, impersonate for support, or ban abusers.</p>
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
          <Input value={search} onChange={(e) => setSearch(e.target.value)} placeholder="Search by email or name" aria-label="Search users" className="pl-9" />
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
            <ErrorState title="Couldn't load users" message={loadError} onRetry={() => load(lastQuery)} />
          </CardContent>
        </Card>
      ) : (
        <Card>
          <CardContent className="p-0">
            <div className="divide-y divide-white/5">
              {users.length === 0 && <p className="p-6 text-center text-sm text-[var(--text-300)]">No users found.</p>}
              {users.map((u) => (
                <div key={u.id} className="flex flex-col gap-3 p-4 sm:flex-row sm:items-center sm:gap-4">
                  <Link href={`/admin/users/${u.id}`} className="min-w-0 flex-1 group">
                    <div className="flex items-center gap-2">
                      <p className="truncate text-sm font-medium group-hover:text-indigo-300">{u.name || "—"}</p>
                      {u.platformRole && (
                        <span className="rounded-full bg-indigo-500/15 px-2 py-0.5 text-[11px] font-semibold uppercase text-indigo-300">
                          {u.platformRole}
                        </span>
                      )}
                      {u.banned && (
                        <span className="rounded-full bg-destructive/15 px-2 py-0.5 text-[11px] font-semibold uppercase text-destructive">
                          banned
                        </span>
                      )}
                    </div>
                    <p className="truncate text-xs text-[var(--text-300)]">{u.email}</p>
                    <p className="mt-0.5 text-xs text-[var(--text-300)]">
                      {u.workspaceCount} workspaces · {u.linkCount} links
                    </p>
                  </Link>
                  {isSuper && (
                    <div className="flex flex-wrap gap-2 sm:shrink-0">
                      <Button
                        size="sm"
                        variant="outline"
                        className="gap-1.5"
                        onClick={() => handleImpersonate(u)}
                        disabled={impersonating !== null}
                      >
                        {impersonating === u.id ? <IconLoader2 className="h-3.5 w-3.5 animate-spin" /> : <IconLogin2 className="h-3.5 w-3.5" />}
                        Impersonate
                      </Button>
                      {u.banned ? (
                        <Button
                          size="sm"
                          variant="outline"
                          className="gap-1.5 border-emerald-500/40 text-emerald-400 hover:bg-emerald-500/10"
                          onClick={() => handleUnban(u)}
                          disabled={unbanning === u.id}
                        >
                          {unbanning === u.id ? <IconLoader2 className="h-3.5 w-3.5 animate-spin" /> : <IconLockOpen className="h-3.5 w-3.5" />}
                          Un-ban
                        </Button>
                      ) : (
                        <Button
                          size="sm"
                          variant="outline"
                          className="gap-1.5 border-destructive/40 text-destructive hover:bg-destructive/10"
                          onClick={() => setBanTarget(u)}
                          disabled={!!u.platformRole || banningId === u.id}
                        >
                          {banningId === u.id ? <IconLoader2 className="h-3.5 w-3.5 animate-spin" /> : <IconBan className="h-3.5 w-3.5" />}
                          Ban
                        </Button>
                      )}
                    </div>
                  )}
                </div>
              ))}
            </div>
          </CardContent>
        </Card>
      )}

      <AlertDialog open={!!banTarget} onOpenChange={(o) => { if (!o) { setBanTarget(null); setBanReason(""); } }}>
        {/* `admin-shell`: Radix portals this outside the console layout. */}
        <AlertDialogContent className="admin-shell border-white/[0.1] bg-black">
          <AlertDialogHeader>
            <AlertDialogTitle className="text-destructive">Ban {banTarget?.email}?</AlertDialogTitle>
            <AlertDialogDescription>
              This revokes their sessions, soft-deletes their links and owned workspaces, removes their
              memberships, and blocklists the email so it can&apos;t re-register. This is hard to reverse.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <Input placeholder="Reason (optional)" aria-label="Reason for the ban (optional)" value={banReason} onChange={(e) => setBanReason(e.target.value)} />
          <AlertDialogFooter>
            <Button variant="outline" onClick={() => setBanTarget(null)}>Cancel</Button>
            <Button variant="destructive" onClick={handleBan} className="gap-2">
              Ban user
            </Button>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
