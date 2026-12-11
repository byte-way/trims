"use client";

// Cloudflare Pages (next-on-pages) requires dynamic routes to run on the edge runtime.
export const runtime = "edge";

import { useCallback, useEffect, useState } from "react";
import { useParams, useRouter } from "next/navigation";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { useAuth } from "@/lib/auth-context";
import { ensureStepUp } from "@/lib/store/step-up-store";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { ConfirmDialog, ErrorState, Panel, Pill, Table, Td, Th, Tr, relativeTime } from "@/components/admin/ui";
import { MessageUserDialog } from "@/components/admin/message-user-dialog";
import { IconLoader2, IconArrowLeft, IconLogin2, IconSend } from "@tabler/icons-react";
import { useDateFormat } from "@/lib/hooks/use-date-format";

type Detail = Awaited<ReturnType<typeof api.admin.userDetail>>;

export default function AdminUserDetailPage() {
  const fmt = useDateFormat();
  const { user } = useAuth();
  const isSuper = user?.platformRole === "superadmin";
  const params = useParams();
  const router = useRouter();
  const id = String(params.id);
  const [data, setData] = useState<Detail | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [impersonating, setImpersonating] = useState(false);
  const [busy, setBusy] = useState<"2fa" | "verify" | "signout" | null>(null);
  const [sessions, setSessions] = useState<Awaited<ReturnType<typeof api.admin.userSessions>> | null>(null);
  const [sessionsError, setSessionsError] = useState(false);
  // Reset 2FA and Sign out everywhere wait here for a confirmation that names the account.
  const [confirm, setConfirm] = useState<"2fa" | "signout" | null>(null);
  const [messageOpen, setMessageOpen] = useState(false);

  const reload = useCallback(() => {
    api.admin
      .userDetail(id)
      .then((d) => { setData(d); setLoadError(null); })
      .catch((e) => {
        const msg = e instanceof Error ? e.message : "Failed to load user";
        setLoadError(msg);
        toast.error(msg);
      })
      .finally(() => setLoading(false));
    // Sessions are a separate request and a separate failure: a user whose
    // session list errors should still render their account.
    api.admin
      .userSessions(id)
      .then((s) => { setSessions(s); setSessionsError(false); })
      .catch(() => { setSessions(null); setSessionsError(true); });
  }, [id]);

  useEffect(() => {
    reload();
  }, [reload]);

  // Account unblock actions. Both go through the api client, which raises the
  // 2FA prompt on a step_up_required response and replays the request, so no
  // per-call wiring is needed.
  const handleReset2FA = async () => {
    setBusy("2fa");
    try {
      const res = await api.admin.resetUser2FA({ userId: id });
      toast.success(res.message);
      reload();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Reset failed");
    } finally {
      setBusy(null);
    }
  };

  const handleForceVerify = async () => {
    setBusy("verify");
    try {
      await api.admin.verifyUserEmail({ userId: id });
      toast.success("Email marked verified");
      reload();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Failed to verify");
    } finally {
      setBusy(null);
    }
  };

  const handleSignOutEverywhere = async () => {
    setBusy("signout");
    try {
      const res = await api.admin.revokeUserSessions({ userId: id });
      toast.success(res.message);
      reload();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Failed to sign the user out");
    } finally {
      setBusy(null);
    }
  };

  const handleImpersonate = async () => {
    // Set before step-up, so a second click while the prompt is open can't mint
    // a second impersonation link.
    if (impersonating) return;
    setImpersonating(true);
    try {
      if (!(await ensureStepUp())) return;
      const res = await api.admin.impersonate({ userId: id });
      // Opening a tab after these awaits is usually blocked (and with noopener
      // there's no way to tell), so the one-time link opens from the toast.
      toast.success(`Impersonation link ready (valid ${res.expiresIn})`, {
        duration: 60_000,
        action: { label: "Open", onClick: () => window.open(res.impersonateUrl, "_blank", "noopener,noreferrer") },
      });
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Impersonation failed");
    } finally {
      setImpersonating(false);
    }
  };

  if (loading) {
    return (
      <div className="flex h-60 items-center justify-center">
        <IconLoader2 className="h-6 w-6 animate-spin text-muted-foreground" />
      </div>
    );
  }
  const backLink = (
    <button onClick={() => router.push("/admin/users")} className="flex items-center gap-1.5 text-sm text-[var(--text-300)] hover:text-[var(--text-100)]">
      <IconArrowLeft className="h-4 w-4" /> Back to users
    </button>
  );

  // A bad id or a failed request shows an error with a way back, not a blank
  // page.
  if (!data) {
    return (
      <div className="space-y-6">
        {backLink}
        <Panel>
          <ErrorState
            title="Couldn't load this user"
            message={loadError ?? undefined}
            onRetry={() => { setLoading(true); reload(); }}
          />
        </Panel>
      </div>
    );
  }

  return (
    <div className="space-y-6">
      {backLink}

      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <h1 className="text-xl font-semibold">{data.name || "—"}</h1>
            {data.platformRole && (
              <span className="rounded-full bg-indigo-500/15 px-2 py-0.5 text-[11px] font-semibold uppercase text-indigo-300">{data.platformRole}</span>
            )}
            {data.banned && (
              <span className="rounded-full bg-destructive/15 px-2 py-0.5 text-[11px] font-semibold uppercase text-destructive">banned</span>
            )}
          </div>
          <p className="break-all text-sm text-[var(--text-300)]">{data.email}</p>
          <p className="mt-1 text-xs text-[var(--text-300)]">
            Joined {fmt.date(data.createdAt)} · {data.emailVerified ? "email verified" : "email unverified"} · {data.linkCount} links
          </p>
        </div>
        {isSuper && (
          <div className="flex flex-wrap items-center gap-2">
            {/* Superadmin only, like the server: email from TRIMS is trusted. */}
            <Button variant="outline" className="gap-1.5" onClick={() => setMessageOpen(true)}>
              <IconSend className="h-4 w-4" />
              Message
            </Button>
            <Button variant="outline" className="gap-1.5" onClick={handleImpersonate} disabled={impersonating}>
              {impersonating ? <IconLoader2 className="h-4 w-4 animate-spin" /> : <IconLogin2 className="h-4 w-4" />}
              Impersonate
            </Button>
          </div>
        )}
      </div>

      <Panel
        title="Unblock this account"
        description="For a customer who cannot get in. Both actions require your 2FA code and are written to the audit log."
      >
        <div className="flex flex-wrap items-center gap-2">
          <Button
            size="sm"
            variant="outline"
            onClick={handleForceVerify}
            disabled={busy !== null || data.emailVerified}
            title={data.emailVerified ? "Already verified" : "Mark the email address verified"}
            className="gap-1.5"
          >
            {busy === "verify" && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
            {data.emailVerified ? "Email already verified" : "Force email verification"}
          </Button>

          <Button
            size="sm"
            variant="outline"
            onClick={() => setConfirm("signout")}
            disabled={busy !== null}
            title="Kills every access token and revokes all refresh families"
            className="gap-1.5"
          >
            {busy === "signout" && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
            Sign out everywhere
            {sessions && sessions.activeCount > 0 && (
              <span className="tabnum text-[#6B6B6B]">({sessions.activeCount})</span>
            )}
          </Button>

          <Button
            size="sm"
            variant="outline"
            onClick={() => setConfirm("2fa")}
            disabled={!isSuper || busy !== null || !!data.platformRole}
            title={
              !isSuper
                ? "Requires superadmin"
                : data.platformRole
                  ? "Another operator's 2FA cannot be reset from here"
                  : "Remove the authenticator so they can re-enrol"
            }
            className="gap-1.5 border-red-500/30 text-red-400 hover:bg-red-500/10"
          >
            {busy === "2fa" && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
            Reset 2FA
          </Button>
        </div>
        <p className="mt-3 text-[12px] leading-relaxed text-[#6B6B6B]">
          Resetting 2FA lowers the account&apos;s security and cannot be undone from here. The
          customer has to re-enrol. Confirm who you are talking to through a channel other than the
          account itself first.
        </p>
      </Panel>

      <Card>
        <CardHeader><CardTitle className="text-base">Workspaces ({data.workspaces.length})</CardTitle></CardHeader>
        <CardContent className="p-0">
          <div className="divide-y divide-white/5">
            {data.workspaces.length === 0 && <p className="p-6 text-center text-sm text-[var(--text-300)]">No workspaces.</p>}
            {data.workspaces.map((w) => (
              <div key={w.id} className="flex items-center gap-3 px-6 py-3">
                <div className="min-w-0 flex-1">
                  <p className="truncate text-sm font-medium">{w.name}</p>
                  <p className="truncate text-xs text-[var(--text-300)]">/{w.slug}</p>
                </div>
                <span className="rounded-full bg-white/5 px-2 py-0.5 text-[11px] font-medium uppercase text-[var(--text-200)]">
                  {w.isOwner ? "owner" : w.role || "member"}
                </span>
                <span className="rounded-full bg-indigo-500/10 px-2 py-0.5 text-[11px] font-medium capitalize text-indigo-300">{w.plan}</span>
              </div>
            ))}
          </div>
        </CardContent>
      </Card>

      <Panel
        title={`Sessions${sessions ? ` · ${sessions.activeCount} active` : ""}`}
        description="Devices signed in to this account. Answers the 'someone else is in my account' ticket."
        bodyClassName="px-0 py-0"
      >
        {sessionsError ? (
          /* "No session records" here would wrongly answer the ticket. */
          <ErrorState title="Couldn't load sessions" onRetry={reload} />
        ) : !sessions || sessions.sessions.length === 0 ? (
          <p className="px-5 py-6 text-center text-[12px] text-[#6B6B6B]">
            No session records for this account.
          </p>
        ) : (
          <Table
            head={
              <>
                <Th>Device</Th>
                <Th>Location</Th>
                <Th>IP</Th>
                <Th>Last active</Th>
                <Th />
              </>
            }
          >
            {sessions.sessions.map((s) => (
              <Tr key={s.id}>
                <Td className="max-w-[200px]">
                  <div className="truncate">{s.browser || s.deviceName || s.deviceType || "Unknown"}</div>
                  <div className="truncate text-[12px] text-[#6B6B6B]">{s.os}</div>
                </Td>
                <Td className="text-[#8F8F8F]">
                  {[s.city, s.country].filter(Boolean).join(", ") || "—"}
                </Td>
                <Td className="font-mono text-[12px] text-[#8F8F8F]">{s.ip || "—"}</Td>
                <Td className="whitespace-nowrap text-[#8F8F8F]">{relativeTime(s.lastActiveAt)}</Td>
                <Td>
                  {s.active ? <Pill tone="good">active</Pill> : <Pill tone="neutral">ended</Pill>}
                </Td>
              </Tr>
            ))}
          </Table>
        )}
      </Panel>

      <Card>
        <CardHeader><CardTitle className="text-base">Recent links</CardTitle></CardHeader>
        <CardContent className="p-0">
          <div className="divide-y divide-white/5">
            {data.recentLinks.length === 0 && <p className="p-6 text-center text-sm text-[var(--text-300)]">No links.</p>}
            {data.recentLinks.map((l) => (
              <div key={l.shortCode} className="flex items-center gap-3 px-6 py-3">
                <div className="min-w-0 flex-1">
                  <p className="text-sm font-medium">/{l.shortCode}</p>
                  <p className="truncate text-xs text-[var(--text-300)]">{l.url}</p>
                </div>
                <span className="shrink-0 text-xs text-[var(--text-300)]">{l.clicks.toLocaleString()} clicks</span>
              </div>
            ))}
          </div>
        </CardContent>
      </Card>

      <ConfirmDialog
        open={!!confirm}
        onOpenChange={(o) => { if (!o) setConfirm(null); }}
        title={confirm === "2fa" ? `Remove 2FA for ${data.email}?` : `Sign ${data.email} out everywhere?`}
        description={
          confirm === "2fa" ? (
            <p>
              Their authenticator stops being asked for at sign-in until they set it up again. This
              lowers the account&apos;s security and can&apos;t be undone from here.
            </p>
          ) : (
            <p>
              Every device signed in to this account is signed out
              {sessions && sessions.activeCount > 0 ? ` (${sessions.activeCount} active)` : ""}. They can sign in again.
            </p>
          )
        }
        confirmLabel={confirm === "2fa" ? "Remove 2FA" : "Sign out everywhere"}
        destructive={confirm === "2fa"}
        onConfirm={() => { if (confirm === "2fa") void handleReset2FA(); else void handleSignOutEverywhere(); }}
      />

      {isSuper && (
        <MessageUserDialog
          open={messageOpen}
          onOpenChange={setMessageOpen}
          userId={id}
          email={data.email}
          emailVerified={data.emailVerified}
        />
      )}
    </div>
  );
}
