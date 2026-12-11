"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { motion, AnimatePresence } from "framer-motion";
import {
  IconActivity,
  IconDeviceDesktop,
  IconDeviceMobile,
  IconDeviceTablet,
  IconLink,
  IconMapPin,
  IconPlayerPause,
  IconPlayerPlay,
  IconRobot,
} from "@tabler/icons-react";
import { LivePulseDot } from "./live-pulse-dot";
import { ReferrerIcon } from "./referrer-icons";
import { CountryFlag } from "../country-flag";
import { useRealtimeStore } from "@/lib/store/realtime-store";
import type { ClickEvent } from "@/lib/types/realtime";
import { clickKey, clickLabel } from "@/lib/types/realtime";
import type { RecentClickEvent } from "@/lib/api";
import { cn } from "@/lib/utils";

interface LiveClickStreamProps {
  /** Initial click history pulled from /api/analytics/recent-clicks */
  initialEvents?: RecentClickEvent[];
  loading?: boolean;
  /** Max rows to retain in memory */
  maxRows?: number;
  className?: string;
}

interface UnifiedEvent {
  id: string;
  ts: string;
  /** Internal short code: the dedupe identity (REST `url` is the short code too). */
  code: string;
  /** Display label: alias, falling back to the short code. */
  alias: string;
  country?: string;
  city?: string;
  device?: string;
  browser?: string;
  os?: string;
  referrer?: string;
  isLive?: boolean;
  isBot?: boolean;
}

function recentToEvent(c: RecentClickEvent, idx: number): UnifiedEvent {
  return {
    id: `recent-${c.time}-${c.url}-${idx}`,
    ts: c.time,
    code: c.url,
    alias: c.url,
    country: c.country || undefined,
    city: c.city || undefined,
    device: c.device || undefined,
    browser: c.browser || undefined,
    os: c.os || undefined,
    referrer: c.referer || undefined,
  };
}

function liveToEvent(c: ClickEvent): UnifiedEvent {
  return {
    id: `live-${clickKey(c)}`,
    ts: c.timestamp,
    code: c.shortCode,
    alias: clickLabel(c),
    country: c.country || undefined,
    city: c.city || undefined,
    device: c.device || undefined,
    referrer: c.referrer || undefined,
    isLive: true,
  };
}

/**
 * Composite key: shortCode + second-precision time + country + city + device.
 * Referrer is left out: REST and WS format it differently, so including it
 * would stop a live event from matching its REST copy.
 */
function dedupeKey(ev: UnifiedEvent): string {
  const t = new Date(ev.ts).getTime();
  const sec = Number.isFinite(t) ? Math.floor(t / 1000) : ev.ts;
  const rest = [ev.country, ev.city, ev.device].map((v) => (v ?? "").toLowerCase());
  return [ev.code, sec, ...rest].join("|");
}

function timeAgo(iso: string, now: number): string {
  const then = new Date(iso).getTime();
  if (!Number.isFinite(then)) return "";
  const diff = Math.max(0, Math.floor((now - then) / 1000));
  if (diff < 5) return "just now";
  if (diff < 60) return `${diff}s ago`;
  if (diff < 3600) return `${Math.floor(diff / 60)}m ago`;
  if (diff < 86400) return `${Math.floor(diff / 3600)}h ago`;
  return `${Math.floor(diff / 86400)}d ago`;
}

function DeviceIcon({ device }: { device?: string }) {
  if (!device) return <IconDeviceDesktop size={11} className="text-[var(--text-300)]" />;
  const lower = device.toLowerCase();
  if (lower.includes("mobile"))
    return <IconDeviceMobile size={11} className="text-[var(--text-200)]" />;
  if (lower.includes("tablet"))
    return <IconDeviceTablet size={11} className="text-[var(--text-200)]" />;
  return <IconDeviceDesktop size={11} className="text-[var(--text-200)]" />;
}

/**
 * Live click stream: merges initial recent-clicks history (REST) with live
 * websocket events. Each row slides in from the top with a violet flash for
 * the freshest event, then fades to neutral as it ages.
 */
export function LiveClickStream({
  initialEvents,
  loading,
  maxRows = 50,
  className,
}: LiveClickStreamProps) {
  const liveEvents = useRealtimeStore((s) => s.events);
  const status = useRealtimeStore((s) => s.status);
  // Pause freezes the rows on screen, so the live clicks you paused to read
  // stay put.
  const [frozen, setFrozen] = useState<UnifiedEvent[] | null>(null);
  const paused = frozen !== null;
  const [now, setNow] = useState(Date.now());
  const tickRef = useRef<ReturnType<typeof setInterval> | null>(null);
  const seenIds = useRef(new Set<string>());

  // Tick every 5s so "time ago" labels stay fresh.
  useEffect(() => {
    tickRef.current = setInterval(() => setNow(Date.now()), 5000);
    return () => {
      if (tickRef.current) clearInterval(tickRef.current);
    };
  }, []);

  const merged = useMemo<UnifiedEvent[]>(() => {
    const recent = (initialEvents ?? []).map((e, i) => recentToEvent(e, i));

    const live = liveEvents
      .filter((e): e is ClickEvent => e.type === "click")
      .map(liveToEvent);

    // Merge live first (newest), then historical, dedupe by alias+ts.
    const out: UnifiedEvent[] = [];
    const seen = new Set<string>();
    for (const ev of [...live, ...recent]) {
      const key = dedupeKey(ev);
      if (seen.has(key)) continue;
      seen.add(key);
      out.push(ev);
      if (out.length >= maxRows) break;
    }
    return out;
  }, [liveEvents, initialEvents, maxRows]);
  const events = frozen ?? merged;

  // Track which IDs have already been shown so we can color new ones.
  useEffect(() => {
    for (const e of events) {
      if (!seenIds.current.has(e.id)) {
        seenIds.current.add(e.id);
      }
    }
  }, [events]);

  if (loading && !events.length) {
    return (
      <div className={cn("space-y-1", className)}>
        {Array.from({ length: 6 }).map((_, i) => (
          <div
            key={i}
            className="h-9 rounded bg-[rgba(var(--wash-rgb),0.025)] animate-pulse"
            style={{ width: `${100 - i * 8}%` }}
          />
        ))}
      </div>
    );
  }

  if (!events.length) {
    return (
      <div className={cn("py-12 text-center", className)}>
        <div className="mx-auto mb-3 flex h-9 w-9 items-center justify-center rounded-full border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.02)]">
          <IconActivity size={14} className="text-[var(--text-300)]" />
        </div>
        <p className="text-[12px] text-[var(--text-200)]">No click events yet</p>
        <p className="mt-1 text-[12px] text-[var(--text-300)]">
          Events will appear here as they happen
        </p>
      </div>
    );
  }

  return (
    <div className={cn("space-y-2", className)}>
      <div className="flex items-center justify-between">
        <div className="flex items-center gap-2">
          <LivePulseDot
            color={status === "connected" ? "#34D399" : "#71717A"}
            paused={status !== "connected" || paused}
            size={6}
          />
          <span className="font-mono text-[11px] font-semibold uppercase tracking-[0.08em] text-[var(--text-200)]">
            {status === "connected" ? (paused ? "Paused" : "Streaming") : "Offline"}
          </span>
          <span className="font-mono text-[11px] tabular-nums text-[var(--text-300)]">
            · {events.length} event{events.length === 1 ? "" : "s"}
          </span>
        </div>
        <button
          type="button"
          onClick={() => setFrozen((f) => (f ? null : merged))}
          aria-pressed={paused}
          className="focus-ring inline-flex h-6 items-center gap-1 rounded-[5px] border border-[var(--border-subtle)] bg-transparent px-2 font-mono text-[11px] uppercase tracking-wider text-[var(--text-200)] transition-colors hover:bg-[rgba(var(--wash-rgb),0.04)] hover:text-[var(--text-100)]"
        >
          {paused ? <IconPlayerPlay size={11} /> : <IconPlayerPause size={11} />}
          {paused ? "Resume" : "Pause"}
        </button>
      </div>

      <div className="max-h-[440px] space-y-px overflow-y-auto pr-1">
        <AnimatePresence initial={false} mode="popLayout">
          {events.map((event) => {
            return (
              <motion.div
                key={event.id}
                layout
                initial={{ opacity: 0, y: -8, backgroundColor: "rgba(167,139,250,0.12)" }}
                animate={{
                  opacity: 1,
                  y: 0,
                  backgroundColor: "rgba(167,139,250,0)",
                }}
                exit={{ opacity: 0, x: -16 }}
                transition={{
                  duration: 0.35,
                  ease: [0.16, 1, 0.3, 1],
                  backgroundColor: { duration: 1.2, delay: 0.2 },
                }}
                className={cn(
                  "group flex items-center gap-3 rounded-[6px] border border-transparent px-2.5 py-2 text-[12px] transition-colors hover:border-[var(--border-subtle)] hover:bg-[rgba(var(--wash-rgb),0.02)]",
                )}
              >
                <CountryFlag
                  code={event.country}
                  name={event.country}
                  size="sm"
                />

                <div className="flex min-w-0 flex-1 items-center gap-1.5">
                  {/* var(--accent) is not a colour in this theme. */}
                  <span className="shrink-0 font-mono text-[12px] text-[var(--text-100)]">
                    /{event.alias}
                  </span>
                  {(event.city || event.country) && (
                    <>
                      <IconMapPin size={9} className="text-[var(--text-400)]" />
                      <span className="truncate text-[var(--text-200)]">
                        {event.city ?? event.country}
                      </span>
                    </>
                  )}
                </div>

                <div className="hidden shrink-0 items-center gap-2 text-[var(--text-300)] sm:flex">
                  <DeviceIcon device={event.device} />
                  {event.referrer && (
                    <span className="inline-flex items-center gap-1">
                      <ReferrerIcon referrer={event.referrer} size={11} />
                      <span className="hidden truncate md:inline max-w-[80px]">
                        {event.referrer === "direct" || !event.referrer
                          ? "Direct"
                          : event.referrer}
                      </span>
                    </span>
                  )}
                  {event.isBot && (
                    <span className="inline-flex h-4 items-center gap-1 rounded-[3px] border border-rose-400/25 bg-rose-400/10 px-1 font-mono text-[11px] font-medium uppercase tracking-wider text-[var(--danger)]">
                      <IconRobot size={9} /> Bot
                    </span>
                  )}
                  {event.isLive && (
                    <span className="font-mono text-[11px] font-semibold uppercase tracking-wider text-[var(--success)]">
                      Live
                    </span>
                  )}
                </div>

                <span className="shrink-0 font-mono text-[11px] tabular-nums text-[var(--text-300)]">
                  {timeAgo(event.ts, now)}
                </span>
              </motion.div>
            );
          })}
        </AnimatePresence>
      </div>
    </div>
  );
}
