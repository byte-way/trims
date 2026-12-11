"use client";

/**
 * Platform controls.
 *
 * Kill switches a person can flip in seconds, without a deploy or a restart:
 * for example when automated abuse arrives through the public homepage
 * shortener at 2am.
 *
 * Every switch here gates creation only. Redirects are never gated: taking
 * customers' existing traffic down is never the right answer to abuse.
 */

import { useCallback, useEffect, useState } from "react";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { useAuth } from "@/lib/auth-context";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ConfirmDialog, ErrorState, LoadingBlock, Panel, Pill, relativeTime } from "@/components/admin/ui";
import { IconLoader2 } from "@tabler/icons-react";

// What a confirmation is about to do. Turning a pause off restores service and
// stays one click; turning one ON, or changing what every visitor sees, asks.
type Pending =
  | { kind: "switch"; key: string; label: string; description: string }
  | { kind: "banner"; enabled: boolean };

type Controls = Awaited<ReturnType<typeof api.admin.controls>>;

const SWITCHES: {
  key: string;
  label: string;
  description: string;
  danger?: boolean;
}[] = [
  {
    key: "anonymous_shorten_off",
    label: "Disable anonymous shortening",
    description:
      "Turns off link creation for visitors who are not signed in. Reach for this first during an abuse wave: the public homepage shortener is where automated abuse arrives, and signed-in customers lose nothing.",
  },
  {
    key: "link_creation_paused",
    label: "Pause all link creation",
    description:
      "Blocks new links for everyone, including paying customers and the API. Existing links keep redirecting. This is the big hammer: expect support tickets.",
    danger: true,
  },
  {
    key: "signups_paused",
    label: "Pause new sign-ups",
    description:
      "Registration returns 503 with your reason and a Retry-After. Existing accounts are unaffected. Use during a fake-signup flood.",
    danger: true,
  },
];

export default function AdminControlsPage() {
  const { user } = useAuth();
  const isSuper = user?.platformRole === "superadmin";

  const [data, setData] = useState<Controls | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [saving, setSaving] = useState<string | null>(null);
  const [reasons, setReasons] = useState<Record<string, string>>({});
  const [banner, setBanner] = useState({ message: "", level: "info" });
  const [pending, setPending] = useState<Pending | null>(null);

  // `keepInputs` is for the reload after a save: it refreshes state and "last
  // changed by", but must not wipe a reason or banner text still being typed.
  const load = useCallback((keepInputs = false) => {
    setRefreshing(true);
    api.admin
      .controls()
      .then((d) => {
        setData(d);
        setLoadError(null);
        if (!keepInputs) {
          setReasons(
            Object.fromEntries(Object.entries(d.settings).map(([k, v]) => [k, v.reason ?? ""]))
          );
          const b = d.settings["status_banner"];
          setBanner({ message: b?.message ?? "", level: b?.level ?? "info" });
        }
      })
      .catch((e) => {
        const msg = e instanceof Error ? e.message : "Failed to load controls";
        setLoadError(msg);
        toast.error(msg);
      })
      .finally(() => { setLoading(false); setRefreshing(false); });
  }, []);

  useEffect(() => {
    load();
  }, [load]);

  const toggle = async (key: string, enabled: boolean) => {
    setSaving(key);
    try {
      const res = await api.admin.setControl({ key, enabled, reason: reasons[key] ?? "" });
      setData((prev) => (prev ? { ...prev, settings: res.settings } : prev));
      toast.success(enabled ? "Switch is ON" : "Switch is OFF");
      load(true);
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Failed to save");
    } finally {
      setSaving(null);
    }
  };

  const saveBanner = async (enabled: boolean) => {
    setSaving("status_banner");
    try {
      const res = await api.admin.setControl({
        key: "status_banner",
        enabled,
        message: banner.message,
        level: banner.level,
      });
      setData((prev) => (prev ? { ...prev, settings: res.settings } : prev));
      toast.success(enabled ? "Banner is live" : "Banner cleared");
      load(true);
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Failed to save");
    } finally {
      setSaving(null);
    }
  };

  const confirmPending = () => {
    const p = pending;
    if (!p) return;
    if (p.kind === "switch") void toggle(p.key, true);
    else void saveBanner(p.enabled);
  };

  const anyOn =
    data && SWITCHES.some((s) => data.settings[s.key]?.enabled);

  return (
    <div className="space-y-6">
      <div className="flex items-end justify-between gap-4">
        <div>
          <h1 className="text-[17px] font-medium text-[#EDEDED]">Platform controls</h1>
          <p className="mt-0.5 text-[12px] text-[#8F8F8F]">
            Kill switches and the status banner. Changes persist across restarts and reach other
            instances within {data?.propagationSeconds ?? 10} seconds.
          </p>
        </div>
        <Button size="sm" variant="outline" onClick={() => load()} disabled={loading || refreshing} className="gap-1.5">
          {refreshing && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
          Refresh
        </Button>
      </div>

      {!isSuper && (
        <Panel tone="warn" title="Read-only">
          <p className="text-[12px] text-[#A1A1A1]">
            Flipping a switch affects every visitor, so it requires superadmin. You can see the
            current state but not change it.
          </p>
        </Panel>
      )}

      {loading ? (
        <LoadingBlock label="Loading controls" />
      ) : !data ? (
        <ErrorState title="Couldn't load the controls" message={loadError ?? undefined} onRetry={() => load()} retrying={refreshing} />
      ) : (
        <>
          {anyOn && (
            <Panel tone="warn" title="A switch is currently ON">
              <p className="text-[12px] text-[#A1A1A1]">
                Part of the product is deliberately disabled right now. A pause left on is a silent
                outage. Nothing will remind you except this line.
              </p>
            </Panel>
          )}

          {SWITCHES.map((s) => {
            const setting = data.settings[s.key];
            const on = !!setting?.enabled;
            const meta = data.meta[s.key];
            return (
              <Panel
                key={s.key}
                tone={on ? "danger" : "default"}
                title={
                  <span className="flex items-center gap-2">
                    {s.label}
                    {on ? <Pill tone="bad">on</Pill> : <Pill tone="neutral">off</Pill>}
                  </span>
                }
                description={s.description}
                actions={
                  <Button
                    size="sm"
                    variant={on ? "outline" : s.danger ? "destructive" : "default"}
                    disabled={!isSuper || saving === s.key}
                    onClick={() =>
                      on
                        ? toggle(s.key, false)
                        : setPending({ kind: "switch", key: s.key, label: s.label, description: s.description })
                    }
                    className="gap-1.5 whitespace-nowrap"
                  >
                    {saving === s.key && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
                    {on ? "Turn off" : "Turn on"}
                  </Button>
                }
              >
                <Input
                  placeholder="Message shown to blocked users (optional)"
                  aria-label={`Message shown to blocked users: ${s.label}`}
                  value={reasons[s.key] ?? ""}
                  onChange={(e) => setReasons((p) => ({ ...p, [s.key]: e.target.value }))}
                  disabled={!isSuper}
                  className="h-8 text-[12px]"
                />
                {meta?.updatedBy && (
                  <p className="mt-2 text-[12px] text-[#6B6B6B]">
                    Last changed by {meta.updatedBy} · {relativeTime(meta.updatedAt)}
                  </p>
                )}
              </Panel>
            );
          })}

          <Panel
            title={
              <span className="flex items-center gap-2">
                Status banner
                {data.settings["status_banner"]?.enabled ? (
                  <Pill tone="warn">live</Pill>
                ) : (
                  <Pill tone="neutral">off</Pill>
                )}
              </span>
            }
            description="Shown to every visitor, including on the login page, which is where it matters during an incident. Use it for planned maintenance or to get ahead of a support queue."
            actions={
              <div className="flex gap-2">
                <Button
                  size="sm"
                  variant="outline"
                  disabled={!isSuper || saving === "status_banner" || !data.settings["status_banner"]?.enabled}
                  onClick={() => setPending({ kind: "banner", enabled: false })}
                >
                  Clear
                </Button>
                <Button
                  size="sm"
                  disabled={!isSuper || saving === "status_banner" || !banner.message.trim()}
                  onClick={() => setPending({ kind: "banner", enabled: true })}
                  className="gap-1.5"
                >
                  {saving === "status_banner" && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
                  Publish
                </Button>
              </div>
            }
          >
            <div className="flex flex-col gap-2 sm:flex-row">
              <Input
                placeholder="Scheduled maintenance at 02:00 UTC. Redirects are unaffected."
                aria-label="Banner message"
                value={banner.message}
                onChange={(e) => setBanner((p) => ({ ...p, message: e.target.value }))}
                disabled={!isSuper}
                className="h-8 text-[12px]"
              />
              <select
                aria-label="Banner level"
                value={banner.level}
                onChange={(e) => setBanner((p) => ({ ...p, level: e.target.value }))}
                disabled={!isSuper}
                className="h-8 rounded-md border border-white/[0.11] bg-black px-2 text-[12px] text-[#EDEDED] disabled:opacity-50"
              >
                <option value="info">info</option>
                <option value="warn">warn</option>
                <option value="critical">critical</option>
              </select>
            </div>
          </Panel>

          <p className="text-[12px] leading-relaxed text-[#6B6B6B]">
            Every change here is written to the audit log and emailed to the security address, because
            a switch left on is easy to forget and the person who finds it may not be the one who set
            it. None of these switches affect redirects.
          </p>
        </>
      )}

      <ConfirmDialog
        open={!!pending}
        onOpenChange={(o) => { if (!o) setPending(null); }}
        title={
          pending?.kind === "switch"
            ? `Turn on "${pending.label}"?`
            : pending?.enabled
              ? "Publish the status banner?"
              : "Clear the status banner?"
        }
        description={
          pending?.kind === "switch" ? (
            <>
              <p>{pending.description}</p>
              <p className="mt-2">
                Takes effect for every visitor within {data?.propagationSeconds ?? 10} seconds.
                {(reasons[pending.key] ?? "").trim()
                  ? <> Blocked users see: &ldquo;{reasons[pending.key].trim()}&rdquo;.</>
                  : " No message is set for blocked users."}
              </p>
            </>
          ) : pending?.enabled ? (
            <>
              <p>Every visitor, including on the sign-in page, will see this {banner.level} banner:</p>
              <p className="mt-2 break-words text-[#EDEDED]">&ldquo;{banner.message.trim()}&rdquo;</p>
            </>
          ) : (
            <p>The banner disappears for every visitor within {data?.propagationSeconds ?? 10} seconds.</p>
          )
        }
        confirmLabel={pending?.kind === "switch" ? "Turn on" : pending?.enabled ? "Publish" : "Clear banner"}
        destructive={pending?.kind === "switch" && !!SWITCHES.find((s) => s.key === pending.key)?.danger}
        onConfirm={confirmPending}
      />
    </div>
  );
}
