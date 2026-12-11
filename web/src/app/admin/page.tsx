"use client";

/**
 * Operator overview.
 *
 * Ordered by what an operator needs to know first: is anything broken, is the
 * money healthy, then the raw counts. The support-desk tools sit at the bottom
 * because they are used in response to a ticket, not on arrival.
 */

import { useCallback, useEffect, useState } from "react";
import Link from "next/link";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { useAuth } from "@/lib/auth-context";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  ConfirmDialog, EmptyState, ErrorState, HealthRow, LoadingBlock, Panel, Pill, StatTile, relativeTime,
} from "@/components/admin/ui";
import { IconArrowRight, IconLoader2 } from "@tabler/icons-react";

type Overview = Awaited<ReturnType<typeof api.admin.overview>>;
type Health = Awaited<ReturnType<typeof api.admin.health>>;
type Revenue = Awaited<ReturnType<typeof api.admin.revenue>>;

// One format for every dollar figure here; "$1,240" sat next to "$1240/mo".
const usd = new Intl.NumberFormat("en-US", { style: "currency", currency: "USD", maximumFractionDigits: 0 });

function reasonOf(r: PromiseSettledResult<unknown>): string {
  if (r.status !== "rejected") return "";
  return r.reason instanceof Error ? r.reason.message : "request failed";
}

export default function AdminOverviewPage() {
  const { user } = useAuth();
  const isSuper = user?.platformRole === "superadmin";

  const [data, setData] = useState<Overview | null>(null);
  const [health, setHealth] = useState<Health | null>(null);
  const [revenue, setRevenue] = useState<Revenue | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  // Each panel's failure, so a broken health check never reads as "all clear".
  const [statsError, setStatsError] = useState<string | null>(null);
  const [healthError, setHealthError] = useState<string | null>(null);
  const [revenueError, setRevenueError] = useState<string | null>(null);
  const [confirmAction, setConfirmAction] = useState<"takedown" | "reset2fa" | null>(null);

  // Support-desk state
  const [takedownInput, setTakedownInput] = useState("");
  const [takedownReason, setTakedownReason] = useState("");
  const [takingDown, setTakingDown] = useState(false);
  const [lastTakedown, setLastTakedown] = useState<{ shortCode: string; alias: string; domain: string } | null>(null);
  const [restoring, setRestoring] = useState(false);
  const [domain, setDomain] = useState("");
  const [verifying, setVerifying] = useState(false);
  const [lockEmail, setLockEmail] = useState("");
  const [resetting, setResetting] = useState(false);
  const [twoFaEmail, setTwoFaEmail] = useState("");
  const [resetting2fa, setResetting2fa] = useState(false);
  const [verifyEmail, setVerifyEmail] = useState("");
  const [forcingVerify, setForcingVerify] = useState(false);

  const load = useCallback(() => {
    setRefreshing(true);
    // Settled, not all: one failing panel must not blank the other two. A
    // console that shows nothing when a single query breaks is worse than one
    // that shows what it can and says which part failed.
    Promise.allSettled([api.admin.overview(), api.admin.health(), api.admin.revenue()])
      .then(([o, h, r]) => {
        if (o.status === "fulfilled") { setData(o.value); setStatsError(null); }
        else { setStatsError(reasonOf(o)); toast.error("Failed to load platform stats"); }
        // Health and revenue failures are shown, not hidden: a vanished attention
        // list and Systems panel would look like nothing was wrong.
        if (h.status === "fulfilled") { setHealth(h.value); setHealthError(null); }
        else setHealthError(reasonOf(h));
        if (r.status === "fulfilled") { setRevenue(r.value); setRevenueError(null); }
        else setRevenueError(reasonOf(r));
      })
      .finally(() => { setLoading(false); setRefreshing(false); });
  }, []);

  useEffect(() => {
    load();
  }, [load]);

  // Paste-and-remove. This is the fastest path for the common case: someone
  // emails you an abusive link and you kill it. Searching for it first, which is
  // what /admin/links does, is the wrong shape when you already have the URL.
  const handleTakedown = async () => {
    const input = takedownInput.trim();
    if (!input) return;
    setTakingDown(true);
    try {
      const res = await api.admin.takedownLink(input, takedownReason.trim() || undefined);
      const shown = res.domain ? `${res.domain}/${res.alias}` : `/${res.alias || res.shortCode}`;
      toast.success(`${shown} is no longer redirecting`);
      // Kept so the removal can be undone from here. With alias input the
      // operator never saw the short_code, so without this the only route back is
      // hunting through the Removed tab.
      setLastTakedown({ shortCode: res.shortCode, alias: res.alias, domain: res.domain });
      setTakedownInput("");
      setTakedownReason("");
      load();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Takedown failed");
    } finally {
      setTakingDown(false);
    }
  };

  const handleUndoTakedown = async () => {
    if (!lastTakedown) return;
    setRestoring(true);
    try {
      await api.admin.restoreLink(lastTakedown.shortCode, "undo from overview");
      toast.success("Link restored");
      setLastTakedown(null);
      load();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Restore failed");
    } finally {
      setRestoring(false);
    }
  };

  const handleVerifyDomain = async () => {
    const d = domain.trim().toLowerCase();
    if (!d) return;
    setVerifying(true);
    try {
      const res = await api.admin.verifyDomain(d);
      if (res.verified) {
        toast.success(`${d} verified`);
        setDomain("");
      } else {
        toast.error(`${d} still unverified: DNS TXT record not found`);
      }
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Verification failed");
    } finally {
      setVerifying(false);
    }
  };

  const handleResetLogin = async () => {
    const email = lockEmail.trim();
    if (!email) return;
    setResetting(true);
    try {
      const res = await api.admin.resetLoginAttempts(email);
      toast.success(res.wasLocked ? `Cleared lockout for ${email}` : `${email} had no active lockout`);
      setLockEmail("");
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Reset failed");
    } finally {
      setResetting(false);
    }
  };

  const handleReset2FA = async () => {
    const email = twoFaEmail.trim();
    if (!email) return;
    setResetting2fa(true);
    try {
      const res = await api.admin.resetUser2FA({ email });
      toast.success(res.message);
      setTwoFaEmail("");
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Reset failed");
    } finally {
      setResetting2fa(false);
    }
  };

  const handleForceVerify = async () => {
    const email = verifyEmail.trim();
    if (!email) return;
    setForcingVerify(true);
    try {
      await api.admin.verifyUserEmail({ email });
      toast.success(`${email} marked verified`);
      setVerifyEmail("");
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Failed to verify");
    } finally {
      setForcingVerify(false);
    }
  };

  // Anything worth interrupting the operator about.
  const problems: string[] = [];
  if (healthError) problems.push(`Health check failed: ${healthError}`);
  if (health && !healthError) {
    if (!health.database.ok) problems.push("Database is not responding");
    if (health.redis.configured && health.redis.ok === false)
      problems.push("Redis is down: step-up and rate limits fail closed");
    if (!health.urlBlocklists.enabled) problems.push("URL blocklists are not loaded");
    if (!health.billing.webhookSecretConfigured) problems.push("Paddle webhook secret is not configured");
    if (!health.email.senderConfigured) problems.push("Email provider is not configured");
    if (health.outboundWebhooks.failed24h > 0)
      problems.push(`${health.outboundWebhooks.failed24h} webhook deliveries failed in 24h`);
  }

  return (
    <div className="space-y-6">
      <div className="flex items-end justify-between gap-4">
        <div>
          <h1 className="text-[17px] font-medium text-[#EDEDED]">Platform overview</h1>
          <p className="mt-0.5 text-[12px] text-[#8F8F8F]">Service-wide metrics, health, and support tools.</p>
        </div>
        <Button size="sm" variant="outline" onClick={load} disabled={loading || refreshing} className="gap-1.5">
          {refreshing && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
          Refresh
        </Button>
      </div>

      {loading ? (
        <LoadingBlock label="Loading platform state" />
      ) : (
        <>
          {problems.length > 0 && (
            <Panel
              tone="warn"
              title={`${problems.length} thing${problems.length > 1 ? "s" : ""} need attention`}
              description="Each of these fails silently in normal operation, which is why it is listed here."
              actions={
                <Button asChild size="sm" variant="outline" className="gap-1.5">
                  <Link href="/admin/health">
                    Health <IconArrowRight className="h-3.5 w-3.5" />
                  </Link>
                </Button>
              }
            >
              <ul className="space-y-1.5">
                {problems.map((p) => (
                  <li key={p} className="flex items-start gap-2 text-[12px] text-[#EDEDED]">
                    <span className="mt-1.5 inline-block h-1.5 w-1.5 shrink-0 rounded-full bg-amber-500" />
                    {p}
                  </li>
                ))}
              </ul>
            </Panel>
          )}

          {!data && statsError && (
            <Panel title="Platform stats">
              <ErrorState title="Couldn't load platform stats" message={statsError} onRetry={load} retrying={refreshing} />
            </Panel>
          )}

          {data && (
            <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
              <StatTile label="Users" value={data.totalUsers.toLocaleString()} hint={`+${data.newUsers7d} in 7d`} />
              <StatTile label="Workspaces" value={data.totalWorkspaces.toLocaleString()} />
              <StatTile label="Links" value={data.totalLinks.toLocaleString()} />
              <StatTile label="Total clicks" value={data.totalClicks.toLocaleString()} />
            </div>
          )}

          {!revenue && revenueError && (
            <Panel title="Revenue">
              <ErrorState title="Revenue unavailable" message={revenueError} onRetry={load} retrying={refreshing} />
            </Panel>
          )}

          {revenue && (
            <Panel
              title="Revenue"
              description={revenue.basis}
              actions={
                <Button asChild size="sm" variant="outline" className="gap-1.5">
                  <Link href="/admin/revenue">
                    Details <IconArrowRight className="h-3.5 w-3.5" />
                  </Link>
                </Button>
              }
            >
              <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
                <StatTile label="MRR (est.)" value={usd.format(revenue.mrr)} hint="list price" />
                <StatTile label="Paying" value={Object.values(revenue.countByPlan).reduce((a, b) => a + b, 0)} />
                <StatTile
                  label="At risk"
                  value={revenue.atRiskCount}
                  tone={revenue.atRiskCount > 0 ? "warn" : "default"}
                  hint={revenue.atRiskMrr > 0 ? `${usd.format(revenue.atRiskMrr)}/mo` : "nothing failing"}
                />
                <StatTile
                  label="Churned 30d"
                  value={revenue.churned30d}
                  tone={revenue.churned30d > 0 ? "bad" : "default"}
                />
              </div>
            </Panel>
          )}

          {health && !healthError && (
            <div className="grid gap-3 md:grid-cols-2">
              <Panel title="Systems">
                <HealthRow label="Database" ok={health.database.ok} detail={`${health.database.latencyMs}ms`} />
                <HealthRow
                  label="Redis"
                  ok={health.redis.configured ? (health.redis.ok ?? null) : null}
                  detail={health.redis.configured ? `${health.redis.latencyMs ?? "?"}ms` : "not configured"}
                />
                <HealthRow
                  label="URL blocklists"
                  ok={health.urlBlocklists.enabled}
                  detail={
                    health.urlBlocklists.enabled
                      ? `${((health.urlBlocklists.malware_domains ?? 0) + (health.urlBlocklists.phishing_domains ?? 0)).toLocaleString()} domains`
                      : "off"
                  }
                />
                <HealthRow
                  label="Email provider"
                  ok={health.email.senderConfigured}
                  detail={health.email.senderConfigured ? "ready" : "missing"}
                />
              </Panel>

              <Panel title="Last 24 hours">
                <HealthRow
                  label="Links created"
                  ok={null}
                  detail={health.activity.linksCreated24h.toLocaleString()}
                />
                <HealthRow label="Clicks recorded" ok={null} detail={health.activity.clicks24h.toLocaleString()} />
                <HealthRow
                  label="Flagged links live"
                  ok={health.activity.flaggedLive === 0}
                  detail={health.activity.flaggedLive.toLocaleString()}
                />
                <HealthRow
                  label="Webhook failures"
                  ok={health.outboundWebhooks.failed24h === 0}
                  detail={`${health.outboundWebhooks.failed24h} / ${health.outboundWebhooks.deliveries24h}`}
                />
              </Panel>
            </div>
          )}

          {data && (
            <Panel title="Plan distribution" description="Active workspaces by plan.">
              <div className="flex flex-wrap gap-2">
                {Object.entries(data.planBreakdown).map(([plan, n]) => (
                  <div key={plan} className="rounded-md border border-white/[0.08] px-3 py-2">
                    <p className="tabnum text-[15px] font-medium text-[#EDEDED]">{n}</p>
                    <p className="text-[12px] capitalize text-[#6B6B6B]">{plan}</p>
                  </div>
                ))}
                {Object.keys(data.planBreakdown).length === 0 && (
                  <EmptyState title="No workspaces yet" />
                )}
              </div>
            </Panel>
          )}

          {/* Support desk */}
          <div className="pt-2">
            <h2 className="text-[13px] font-medium text-[#EDEDED]">Support desk</h2>
            <p className="mt-0.5 text-[12px] text-[#8F8F8F]">
              Every action here asks for your 2FA code and is written to the audit log.
            </p>
          </div>

          <Panel
            tone="danger"
            title="Take down a link"
            description="Paste the short link from the abuse report. Accepts a full URL (https://trims.app/scam, go.acme.com/promo), a bare slug, or the internal short code. It stops redirecting immediately and is evicted from the redirect cache."
            actions={
              <Button asChild size="sm" variant="outline" className="gap-1.5 whitespace-nowrap">
                <Link href="/admin/links">
                  Search links <IconArrowRight className="h-3.5 w-3.5" />
                </Link>
              </Button>
            }
          >
            <div className="flex flex-col gap-2 sm:flex-row">
              <Input
                placeholder="https://trims.app/abc123"
                aria-label="Short link to take down"
                value={takedownInput}
                onChange={(e) => setTakedownInput(e.target.value)}
                onKeyDown={(e) => {
                  // Enter asks first too, so paste + Enter does not take a link down at
                  // once.
                  if (e.key === "Enter" && takedownInput.trim() && !takingDown) setConfirmAction("takedown");
                }}
                className="h-8 text-[12px] sm:max-w-sm"
              />
              <Input
                placeholder="Reason (recorded in the audit log)"
                aria-label="Reason for the takedown"
                value={takedownReason}
                onChange={(e) => setTakedownReason(e.target.value)}
                className="h-8 text-[12px]"
              />
              <Button
                size="sm"
                variant="destructive"
                onClick={() => setConfirmAction("takedown")}
                disabled={takingDown || !takedownInput.trim()}
                className="shrink-0 gap-1.5 whitespace-nowrap"
              >
                {takingDown && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
                Take down
              </Button>
            </div>

            {lastTakedown && (
              <div className="mt-3 flex flex-wrap items-center gap-2 rounded-md border border-white/[0.08] px-3 py-2">
                <span className="text-[12px] text-[#8F8F8F]">Removed</span>
                <span className="font-mono text-[12px] text-[#EDEDED]">
                  {lastTakedown.domain ? `${lastTakedown.domain}/` : "/"}
                  {lastTakedown.alias || lastTakedown.shortCode}
                </span>
                {/* Restoring is superadmin-only on the server (adminLinkRestoreHandler),
                    so support operators were offered an Undo that always failed. */}
                {isSuper ? (
                  <Button
                    size="sm"
                    variant="outline"
                    className="ml-auto h-7 text-[12px]"
                    onClick={handleUndoTakedown}
                    disabled={restoring}
                  >
                    {restoring && <IconLoader2 className="mr-1 h-3 w-3 animate-spin" />}
                    Undo
                  </Button>
                ) : (
                  <span className="ml-auto text-[12px] text-[#8F8F8F]">Ask a superadmin to restore it.</span>
                )}
              </div>
            )}
          </Panel>

          <div className="grid gap-3 md:grid-cols-2">
            <Panel
              title="Re-verify a domain"
              description="Re-runs the trims-verify TXT lookup. Use when a customer's custom domain is stuck pending."
            >
              <div className="flex gap-2">
                <Input
                  placeholder="example.com"
                  aria-label="Domain to re-verify"
                  value={domain}
                  onChange={(e) => setDomain(e.target.value)}
                  className="h-8 text-[12px]"
                />
                <Button size="sm" onClick={handleVerifyDomain} disabled={verifying || !domain.trim()} className="shrink-0 gap-1.5">
                  {verifying && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
                  Verify
                </Button>
              </div>
            </Panel>

            <Panel
              title="Clear a login lockout"
              description="Ten wrong passwords blocks an address for 15 minutes. This releases it immediately."
            >
              <div className="flex gap-2">
                <Input
                  placeholder="user@example.com"
                  aria-label="Email to clear the lockout for"
                  value={lockEmail}
                  onChange={(e) => setLockEmail(e.target.value)}
                  className="h-8 text-[12px]"
                />
                <Button size="sm" onClick={handleResetLogin} disabled={resetting || !lockEmail.trim()} className="shrink-0 gap-1.5">
                  {resetting && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
                  Clear
                </Button>
              </div>
            </Panel>

            <Panel
              title="Force email verification"
              description="For a customer whose verification mail bounced or was filtered. The dashboard refuses to load until this is set, so it is a hard signup blocker."
            >
              <div className="flex gap-2">
                <Input
                  placeholder="user@example.com"
                  aria-label="Email to mark verified"
                  value={verifyEmail}
                  onChange={(e) => setVerifyEmail(e.target.value)}
                  className="h-8 text-[12px]"
                />
                <Button size="sm" onClick={handleForceVerify} disabled={forcingVerify || !verifyEmail.trim()} className="shrink-0 gap-1.5">
                  {forcingVerify && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
                  Verify
                </Button>
              </div>
            </Panel>

            <Panel
              tone="danger"
              title={
                <span className="flex items-center gap-2">
                  Reset a customer&apos;s 2FA
                  {!isSuper && <Pill tone="bad">superadmin only</Pill>}
                </span>
              }
              description="Removes the authenticator and its recovery codes so a locked-out customer can sign in with their password and re-enrol. Lowers their account security: confirm identity out of band first."
            >
              <div className="flex gap-2">
                <Input
                  placeholder="user@example.com"
                  aria-label="Email of the customer whose 2FA to reset"
                  value={twoFaEmail}
                  onChange={(e) => setTwoFaEmail(e.target.value)}
                  disabled={!isSuper}
                  className="h-8 text-[12px]"
                />
                <Button
                  size="sm"
                  variant="destructive"
                  onClick={() => setConfirmAction("reset2fa")}
                  disabled={!isSuper || resetting2fa || !twoFaEmail.trim()}
                  className="shrink-0 gap-1.5"
                >
                  {resetting2fa && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
                  Reset 2FA
                </Button>
              </div>
            </Panel>
          </div>

          {health?.billing.lastSubscriptionWriteAt && (
            <p className="text-[12px] text-[#6B6B6B]">
              Last subscription write from Paddle: {relativeTime(health.billing.lastSubscriptionWriteAt)}.
            </p>
          )}
        </>
      )}

      <ConfirmDialog
        open={!!confirmAction}
        onOpenChange={(o) => { if (!o) setConfirmAction(null); }}
        title={
          confirmAction === "takedown"
            ? `Take down ${takedownInput.trim()}?`
            : `Remove 2FA for ${twoFaEmail.trim()}?`
        }
        description={
          confirmAction === "takedown" ? (
            <>
              <p>It stops redirecting for everyone immediately and is evicted from the redirect cache.</p>
              <p className="mt-2">
                {takedownReason.trim() ? <>Reason recorded: &ldquo;{takedownReason.trim()}&rdquo;.</> : "No reason is set."}
                {!isSuper && " Only a superadmin can restore it."}
              </p>
            </>
          ) : (
            <p>
              Their authenticator and recovery codes are removed, so they can sign in with just their
              password and set up 2FA again. Check the email is the right account first.
            </p>
          )
        }
        confirmLabel={confirmAction === "takedown" ? "Take down" : "Remove 2FA"}
        destructive
        onConfirm={() => { if (confirmAction === "takedown") void handleTakedown(); else void handleReset2FA(); }}
      />
    </div>
  );
}
