"use client";

/**
 * Operators.
 *
 * Roles are granted and revoked here rather than in a database session, because
 * revoking access from someone who has just left is when speed matters most.
 *
 * The guardrails are enforced server-side; this screen mirrors them so the
 * disabled state explains itself rather than failing on submit:
 *
 *   - you cannot change your own role (self-demotion has no path back)
 *   - the last superadmin cannot be demoted
 *   - a role without 2FA is inert, and is labelled as such rather than hidden
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { useAuth } from "@/lib/auth-context";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  ConfirmDialog, EmptyState, ErrorState, LoadingBlock, Panel, Pill, Table, Td, Th, Tr,
} from "@/components/admin/ui";
import { IconLoader2 } from "@tabler/icons-react";

type Operators = Awaited<ReturnType<typeof api.admin.operators>>;
type Role = "support" | "superadmin" | "none";

// A role change waiting for confirmation. Revoking signs the account out of
// every device, and promotions hand out the console itself, so none of these
// run on a single click.
interface PendingRole {
  payload: { userId?: string; email?: string };
  role: Role;
  tag: string;
  email: string;
  from?: string;
}

export default function AdminOperatorsPage() {
  const { user } = useAuth();
  const isSuper = user?.platformRole === "superadmin";

  const [data, setData] = useState<Operators | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [grantEmail, setGrantEmail] = useState("");
  const [grantRole, setGrantRole] = useState<Role>("support");
  const [pending, setPending] = useState<PendingRole | null>(null);

  const load = useCallback(() => {
    setRefreshing(true);
    api.admin
      .operators()
      .then((d) => { setData(d); setLoadError(null); })
      .catch((e) => {
        const msg = e instanceof Error ? e.message : "Failed to load operators";
        setLoadError(msg);
        toast.error(msg);
      })
      .finally(() => { setLoading(false); setRefreshing(false); });
  }, []);

  useEffect(() => {
    load();
  }, [load]);

  const superadminCount = useMemo(
    () => (data?.operators ?? []).filter((o) => o.platformRole === "superadmin").length,
    [data]
  );

  const setRole = async (payload: { userId?: string; email?: string }, role: Role, tag: string) => {
    setBusy(tag);
    try {
      const res = await api.admin.setOperatorRole({ ...payload, role });
      toast.success(
        role === "none" ? `Operator access removed from ${res.email}` : `${res.email} is now ${role}`
      );
      if (res.warning) toast.warning(res.warning);
      // Only a grant came from the email box; a row action must not wipe it.
      if (tag === "grant") setGrantEmail("");
      load();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Failed to change role");
    } finally {
      setBusy(null);
    }
  };

  return (
    <div className="space-y-6">
      <div className="flex items-end justify-between gap-4">
        <div>
          <h1 className="text-[17px] font-medium text-[#EDEDED]">Operators</h1>
          <p className="mt-0.5 text-[12px] text-[#8F8F8F]">
            Who can reach this console. support is read-only plus safety actions; superadmin adds
            impersonate, ban, plan override and these controls.
          </p>
        </div>
        <Button size="sm" variant="outline" onClick={load} disabled={loading || refreshing} className="gap-1.5">
          {refreshing && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
          Refresh
        </Button>
      </div>

      {!isSuper && (
        <Panel tone="warn" title="Read-only">
          <p className="text-[12px] text-[#A1A1A1]">
            Changing operator roles requires superadmin. This endpoint hands out access to the
            console itself.
          </p>
        </Panel>
      )}

      {loading ? (
        <LoadingBlock label="Loading operators" />
      ) : (
        <>
          <Panel
            title="Grant access"
            description="The account must have signed in at least once. Tell them to enable 2FA in Settings → Security: without it the console answers 403 and the role does nothing."
          >
            <div className="flex flex-col gap-2 sm:flex-row">
              <Input
                placeholder="person@example.com"
                aria-label="Email of the account to grant access to"
                type="email"
                value={grantEmail}
                onChange={(e) => setGrantEmail(e.target.value)}
                disabled={!isSuper}
                className="h-8 text-[12px]"
              />
              <select
                aria-label="Role to grant"
                value={grantRole}
                onChange={(e) => setGrantRole(e.target.value as Role)}
                disabled={!isSuper}
                className="h-8 rounded-md border border-white/[0.11] bg-black px-2 text-[12px] text-[#EDEDED] disabled:opacity-50"
              >
                <option value="support">support</option>
                <option value="superadmin">superadmin</option>
              </select>
              <Button
                size="sm"
                disabled={!isSuper || busy !== null || !grantEmail.trim()}
                onClick={() => setPending({ payload: { email: grantEmail.trim() }, role: grantRole, tag: "grant", email: grantEmail.trim() })}
                className="shrink-0 gap-1.5"
              >
                {busy === "grant" && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
                Grant
              </Button>
            </div>
          </Panel>

          <Panel title={data ? `Current operators (${data.operators.length})` : "Current operators"} bodyClassName="px-0 py-0">
            {!data ? (
              /* A failed load shows an error, not "(0)" and "No operators". */
              <ErrorState title="Couldn't load operators" message={loadError ?? undefined} onRetry={load} retrying={refreshing} />
            ) : data.operators.length === 0 ? (
              <EmptyState
                title="No operators"
                description="Nobody can reach this console, which should be impossible while you are reading it."
              />
            ) : (
              <Table
                head={
                  <>
                    <Th>Account</Th>
                    <Th>Role</Th>
                    <Th>2FA</Th>
                    <Th />
                  </>
                }
              >
                {data.operators.map((o) => {
                  const lastSuper = o.platformRole === "superadmin" && superadminCount <= 1;
                  const locked = o.isSelf || lastSuper;
                  const reason = o.isSelf
                    ? "You cannot change your own role"
                    : lastSuper
                      ? "The only superadmin: promote someone else first"
                      : undefined;
                  return (
                    <Tr key={o.id}>
                      <Td className="max-w-[260px]">
                        <div className="truncate">
                          {o.email}
                          {o.isSelf && (
                            <Pill tone="info" className="ml-2">
                              you
                            </Pill>
                          )}
                        </div>
                        {o.name && <div className="truncate text-[12px] text-[#6B6B6B]">{o.name}</div>}
                      </Td>
                      <Td>
                        <Pill tone={o.platformRole === "superadmin" ? "good" : "neutral"}>
                          {o.platformRole}
                        </Pill>
                      </Td>
                      <Td>
                        {o.consoleReachable ? (
                          <Pill tone="good">on</Pill>
                        ) : (
                          <Pill tone="bad">off · role inert</Pill>
                        )}
                      </Td>
                      <Td>
                        <div className="flex justify-end gap-1.5">
                          {o.platformRole !== "superadmin" && (
                            <Button
                              size="sm"
                              variant="outline"
                              disabled={!isSuper || locked || busy !== null}
                              title={reason}
                              onClick={() => setPending({ payload: { userId: o.id }, role: "superadmin", tag: `${o.id}:superadmin`, email: o.email, from: o.platformRole })}
                              className="h-7 gap-1 text-[12px]"
                            >
                              {busy === `${o.id}:superadmin` && <IconLoader2 className="h-3 w-3 animate-spin" />}
                              Make superadmin
                            </Button>
                          )}
                          {o.platformRole !== "support" && (
                            <Button
                              size="sm"
                              variant="outline"
                              disabled={!isSuper || locked || busy !== null}
                              title={reason}
                              onClick={() => setPending({ payload: { userId: o.id }, role: "support", tag: `${o.id}:support`, email: o.email, from: o.platformRole })}
                              className="h-7 gap-1 text-[12px]"
                            >
                              {busy === `${o.id}:support` && <IconLoader2 className="h-3 w-3 animate-spin" />}
                              Downgrade to support
                            </Button>
                          )}
                          <Button
                            size="sm"
                            variant="outline"
                            className="h-7 border-red-500/30 text-[12px] text-red-400 hover:bg-red-500/10"
                            disabled={!isSuper || locked || busy !== null}
                            title={reason}
                            onClick={() => setPending({ payload: { userId: o.id }, role: "none", tag: `${o.id}:none`, email: o.email, from: o.platformRole })}
                          >
                            {busy === `${o.id}:none` && <IconLoader2 className="mr-1 h-3 w-3 animate-spin" />}
                            Revoke
                          </Button>
                        </div>
                      </Td>
                    </Tr>
                  );
                })}
              </Table>
            )}
          </Panel>

          <p className="text-[12px] leading-relaxed text-[#6B6B6B]">
            Revoking a role also signs that account out of every device. Without that the removed
            operator would keep console access until their access token expired, which is precisely
            the window that matters.
          </p>
        </>
      )}

      <ConfirmDialog
        open={!!pending}
        onOpenChange={(o) => { if (!o) setPending(null); }}
        title={
          pending?.role === "none"
            ? `Revoke ${pending.email}'s operator access?`
            : `Make ${pending?.email ?? ""} ${pending?.role ?? ""}?`
        }
        description={
          pending?.role === "none" ? (
            <p>They lose console access and are signed out of every device. Their customer account is unchanged.</p>
          ) : (
            <p>
              {pending?.from ? <>Changes their role from {pending.from} to {pending.role}. </> : null}
              {pending?.role === "superadmin"
                ? "Superadmins can impersonate users, ban accounts, override plans and change these roles."
                : "Support can read the console and take safety actions such as link takedowns."}
            </p>
          )
        }
        confirmLabel={pending?.role === "none" ? "Revoke access" : pending?.tag === "grant" ? "Grant access" : "Change role"}
        destructive={pending?.role === "none"}
        onConfirm={() => { if (pending) void setRole(pending.payload, pending.role, pending.tag); }}
      />
    </div>
  );
}
