"use client";

/**
 * Health.
 *
 * Every check on this page is a failure that produces no error anywhere a human
 * would see it. The Paddle webhook answered 503 for weeks: money would have
 * been taken with no workspace upgraded, and the only symptom was silence. The
 * malware toggle shipped doing nothing for the same reason. So this page is
 * biased toward "prove it is working" over "no news is good news".
 */

import { useCallback, useEffect, useState } from "react";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { EmptyState, HealthRow, LoadingBlock, Panel, Pill, relativeTime } from "@/components/admin/ui";

type Health = Awaited<ReturnType<typeof api.admin.health>>;

export default function AdminHealthPage() {
  const [data, setData] = useState<Health | null>(null);
  const [loading, setLoading] = useState(true);
  const [checkedAt, setCheckedAt] = useState<string | null>(null);

  const load = useCallback(() => {
    setLoading(true);
    api.admin
      .health()
      .then((d) => {
        setData(d);
        setCheckedAt(new Date().toISOString());
      })
      .catch((e) => toast.error(e instanceof Error ? e.message : "Failed to load health"))
      .finally(() => setLoading(false));
  }, []);

  useEffect(() => {
    load();
  }, [load]);

  const blocklistDomains =
    (data?.urlBlocklists.malware_domains ?? 0) + (data?.urlBlocklists.phishing_domains ?? 0);

  // Lists are refreshed twice a day by a systemd timer on the host. Past a day
  // the process is reading a file nothing is updating any more.
  const blocklistStale = (data?.urlBlocklists.age_seconds ?? 0) > 60 * 60 * 26;

  return (
    <div className="space-y-6">
      <div className="flex items-end justify-between gap-4">
        <div>
          <h1 className="text-[17px] font-medium text-[#EDEDED]">Health</h1>
          <p className="mt-0.5 text-[12px] text-[#8F8F8F]">
            Checks for the failures that are otherwise silent.
            {checkedAt && ` Last checked ${relativeTime(checkedAt)}.`}
          </p>
        </div>
        <Button size="sm" variant="outline" onClick={load} disabled={loading}>
          Re-check
        </Button>
      </div>

      {loading && !data ? (
        <LoadingBlock label="Checking" />
      ) : !data ? (
        <EmptyState title="Health is unavailable" description="The endpoint itself failed, which is its own answer." />
      ) : (
        <div className="grid gap-3 md:grid-cols-2">
          <Panel title="Datastores">
            <HealthRow
              label="PostgreSQL"
              ok={data.database.ok}
              detail={data.database.ok ? `${data.database.latencyMs}ms` : (data.database.error ?? "down")}
            />
            {data.database.connections && (
              <HealthRow
                label="Connection pool"
                ok={null}
                detail={`${data.database.connections.acquired} in use · ${data.database.connections.idle} idle · max ${data.database.connections.maxConns}`}
              />
            )}
            <HealthRow
              label="Redis"
              ok={data.redis.configured ? (data.redis.ok ?? null) : null}
              detail={
                !data.redis.configured
                  ? "not configured"
                  : data.redis.ok
                    ? `${data.redis.latencyMs}ms`
                    : (data.redis.error ?? "down")
              }
            />
            {data.redis.configured && data.redis.ok === false && (
              <p className="pt-2 text-[12px] leading-relaxed text-amber-400">
                Step-up fails closed without Redis, so no operator can perform a privileged action
                until this recovers. Rate limits and the plan cache degrade too.
              </p>
            )}
          </Panel>

          <Panel
            title="Billing"
            description="Configured is necessary but not sufficient: a wrong webhook secret still answers 401 on every delivery."
          >
            <HealthRow
              label="Paddle webhook secret"
              ok={data.billing.webhookSecretConfigured}
              detail={data.billing.webhookSecretConfigured ? "set" : "missing"}
            />
            <HealthRow
              label="Monthly price id"
              ok={data.billing.monthlyPriceConfigured}
              detail={data.billing.monthlyPriceConfigured ? "set" : "missing"}
            />
            <HealthRow
              label="Annual price id"
              ok={data.billing.annualPriceConfigured}
              detail={data.billing.annualPriceConfigured ? "set" : "missing"}
            />
            <HealthRow
              label="Last subscription write"
              ok={null}
              detail={relativeTime(data.billing.lastSubscriptionWriteAt)}
            />
            <p className="pt-2 text-[12px] leading-relaxed text-[#6B6B6B]">
              A recent write is the only local evidence a real delivery was accepted. Paddle →
              Notifications → Logs is authoritative: a 200 there proves the secret is right.
            </p>
          </Panel>

          <Panel title="URL blocklists" description="Backs the per-link malware scan and the shorten-time check.">
            <HealthRow
              label="Lists loaded"
              ok={data.urlBlocklists.enabled}
              detail={data.urlBlocklists.enabled ? `${blocklistDomains.toLocaleString()} domains` : "none"}
            />
            <HealthRow
              label="Malware"
              ok={null}
              detail={(data.urlBlocklists.malware_domains ?? 0).toLocaleString()}
            />
            <HealthRow
              label="Phishing"
              ok={null}
              detail={(data.urlBlocklists.phishing_domains ?? 0).toLocaleString()}
            />
            <HealthRow
              label="Loaded"
              ok={blocklistStale ? false : null}
              detail={relativeTime(data.urlBlocklists.loaded_at)}
            />
            <HealthRow
              label="Checks / blocks"
              ok={null}
              detail={`${(data.urlBlocklists.checks ?? 0).toLocaleString()} / ${(data.urlBlocklists.blocks ?? 0).toLocaleString()}`}
            />
            {!data.urlBlocklists.enabled && (
              <p className="pt-2 text-[12px] leading-relaxed text-amber-400">
                With no lists loaded, every URL is treated as clean and the customer-facing
                &ldquo;Malware scan&rdquo; toggle does nothing.
              </p>
            )}
            {blocklistStale && (
              <p className="pt-2 text-[12px] leading-relaxed text-amber-400">
                These lists are more than a day old. The refresh timer on the host has probably
                stopped; the process only re-reads local files, it never downloads.
              </p>
            )}
          </Panel>

          <Panel title="Traffic (24h)" description="Zero clicks on a live platform is a broken pipeline, not a quiet day.">
            <HealthRow label="Links created" ok={null} detail={data.activity.linksCreated24h.toLocaleString()} />
            <HealthRow label="Clicks recorded" ok={null} detail={data.activity.clicks24h.toLocaleString()} />
            <HealthRow
              label="Flagged links still live"
              ok={data.activity.flaggedLive === 0}
              detail={data.activity.flaggedLive.toLocaleString()}
            />
            <HealthRow
              label="Expired links still live"
              ok={null}
              detail={data.activity.expiredStillLive.toLocaleString()}
            />
          </Panel>

          <Panel title="Outbound webhooks" description="Customer integrations. Sustained failures mean their automations are silently dead.">
            <HealthRow label="Deliveries" ok={null} detail={data.outboundWebhooks.deliveries24h.toLocaleString()} />
            <HealthRow
              label="Failures"
              ok={data.outboundWebhooks.failed24h === 0}
              detail={data.outboundWebhooks.failed24h.toLocaleString()}
            />
            {data.outboundWebhooks.lastError && (
              <div className="pt-2">
                <p className="text-[12px] uppercase tracking-wide text-[#6B6B6B]">
                  Last error · {relativeTime(data.outboundWebhooks.lastErrorAt)}
                </p>
                <p className="mt-1 break-all font-mono text-[12px] text-[#A1A1A1]">
                  {data.outboundWebhooks.lastError}
                </p>
              </div>
            )}
          </Panel>

          <Panel title="Email" description="Password resets, magic links and verification all die quietly without a provider.">
            <HealthRow
              label="Provider"
              ok={data.email.senderConfigured}
              detail={data.email.senderConfigured ? "configured" : "missing"}
            />
            <HealthRow
              label="Security alert address"
              ok={data.email.alertAddressSet ? true : null}
              detail={data.email.alertAddressSet ? "set" : "not set"}
            />
            {!data.email.alertAddressSet && (
              <p className="pt-2 text-[12px] leading-relaxed text-[#6B6B6B]">
                Without SECURITY_ALERT_EMAIL, privileged-action alerts (impersonation, 2FA resets)
                are logged but nobody is notified.
              </p>
            )}
          </Panel>
        </div>
      )}

      <div className="flex items-center gap-2 text-[12px] text-[#6B6B6B]">
        <Pill tone="neutral">note</Pill>
        This page reflects the process serving this request. It cannot see a second instance.
      </div>
    </div>
  );
}
