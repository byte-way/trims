"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { motion, AnimatePresence } from "framer-motion";
import { IconBolt } from "@tabler/icons-react";
import { LivePulseDot } from "./live-pulse-dot";
import { useRealtimeStore } from "@/lib/store/realtime-store";
import type { ClickEvent, RealtimeEvent } from "@/lib/types/realtime";
import { clickKey, clickLabel } from "@/lib/types/realtime";
import { cn } from "@/lib/utils";

interface RealtimeStripProps {
  /** Show even when no events / WS not connected (renders demo pulse) */
  alwaysVisible?: boolean;
  className?: string;
}

const FLAGS: Record<string, string> = {
  US: "🇺🇸", GB: "🇬🇧", DE: "🇩🇪", FR: "🇫🇷", JP: "🇯🇵",
  CN: "🇨🇳", IN: "🇮🇳", BR: "🇧🇷", CA: "🇨🇦", AU: "🇦🇺",
  IT: "🇮🇹", ES: "🇪🇸", NL: "🇳🇱", SE: "🇸🇪", NO: "🇳🇴",
  KR: "🇰🇷", MX: "🇲🇽", AR: "🇦🇷", SG: "🇸🇬", AE: "🇦🇪",
  ZA: "🇿🇦", RU: "🇷🇺", PL: "🇵🇱", TR: "🇹🇷", IL: "🇮🇱",
};

function getFlag(country?: string): string {
  if (!country) return "";
  // Country could already be a code or a name: try code first
  const code = country.length === 2 ? country.toUpperCase() : "";
  return FLAGS[code] ?? "";
}

function timeAgo(iso: string, now: number): string {
  const then = new Date(iso).getTime();
  if (!Number.isFinite(then)) return "now";
  const diff = Math.max(0, Math.floor((now - then) / 1000));
  if (diff < 5) return "now";
  if (diff < 60) return `${diff}s`;
  if (diff < 3600) return `${Math.floor(diff / 60)}m`;
  return `${Math.floor(diff / 3600)}h`;
}

interface DisplayEvent {
  id: string;
  alias: string;
  countryFlag: string;
  ts: string;
  isSpike?: boolean;
}

function eventsToDisplay(events: RealtimeEvent[]): DisplayEvent[] {
  const out: DisplayEvent[] = [];
  const seen = new Set<string>();
  for (const ev of events) {
    if (ev.type === "click") {
      const click = ev as ClickEvent;
      const id = `click-${clickKey(click)}`;
      if (seen.has(id)) continue;
      seen.add(id);
      out.push({
        id,
        alias: clickLabel(click),
        countryFlag: getFlag(click.country),
        ts: click.timestamp,
      });
    } else if (ev.type === "spike") {
      out.push({
        id: `spike-${ev.alias}-${ev.current_rate}`,
        alias: ev.alias,
        countryFlag: "⚡",
        ts: new Date().toISOString(),
        isSpike: true,
      });
    }
  }
  return out.slice(0, 8);
}

/**
 * Realtime strip: sliding event pills that appear at the top of the
 * analytics page. Powered by the realtime websocket store.
 *
 * If the WS isn't connected, the strip still renders with a ": " state so the
 * page layout doesn't shift.
 */
export function RealtimeStrip({
  alwaysVisible,
  className,
}: RealtimeStripProps) {
  const events = useRealtimeStore((s) => s.events);
  const status = useRealtimeStore((s) => s.status);

  const [now, setNow] = useState(Date.now());
  const tickRef = useRef<ReturnType<typeof setInterval> | null>(null);

  useEffect(() => {
    tickRef.current = setInterval(() => setNow(Date.now()), 1000);
    return () => {
      if (tickRef.current) clearInterval(tickRef.current);
    };
  }, []);

  const displayEvents = useMemo(() => eventsToDisplay(events), [events]);

  const hasSpike = displayEvents.some((e) => e.isSpike);
  const isConnected = status === "connected";
  const showDisconnected = !isConnected && !alwaysVisible;

  if (showDisconnected && displayEvents.length === 0) {
    return null;
  }

  return (
    <div
      className={cn(
        "relative flex h-[42px] items-center gap-3 overflow-hidden rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-base)] px-4",
        // Subtle ambient glow to make it feel alive
        "shadow-[inset_0_1px_0_rgba(255,255,255,0.03),0_0_30px_-10px_rgba(52,211,153,0.08)]",
        className,
      )}
    >
      {/* Live indicator */}
      <div className="flex shrink-0 items-center gap-2">
        <LivePulseDot
          color={isConnected ? "#34D399" : "#71717A"}
          paused={!isConnected}
        />
        <span
          className={cn(
            "font-mono text-[11px] font-semibold uppercase tracking-[0.08em]",
            isConnected ? "text-[var(--success)]" : "text-[var(--text-300)]",
          )}
        >
          {isConnected ? "Live" : "Offline"}
        </span>
      </div>

      {/* No active-visitor count: the backend does not emit one. */}

      {/* Spike alert */}
      {hasSpike && (
        <div className="hidden items-center gap-1 rounded-full border border-amber-500/30 bg-amber-500/10 px-2 py-0.5 sm:flex">
          <IconBolt size={11} className="text-[var(--warning)]" />
          <span className="font-mono text-[11px] font-medium uppercase tracking-wider text-[var(--warning)]">
            Spike
          </span>
        </div>
      )}

      <div className="h-4 w-px shrink-0 bg-[rgba(var(--wash-rgb),0.06)]" />

      {/* Sliding event pills */}
      <div className="relative flex flex-1 items-center gap-1.5 overflow-hidden">
        <div
          aria-hidden
          className="pointer-events-none absolute right-0 top-0 z-10 h-full w-12 bg-gradient-to-l from-[var(--bg-base)] to-transparent"
        />
        <AnimatePresence mode="popLayout" initial={false}>
          {displayEvents.length === 0 ? (
            <motion.span
              key="waiting"
              initial={{ opacity: 0 }}
              animate={{ opacity: 1 }}
              exit={{ opacity: 0 }}
              className="font-mono text-[12px] text-[var(--text-300)]"
            >
              Waiting for events…
            </motion.span>
          ) : (
            displayEvents.map((event, idx) => (
              <motion.div
                key={event.id}
                layout
                initial={{ opacity: 0, x: 24, scale: 0.96 }}
                animate={{ opacity: 1, x: 0, scale: 1 }}
                exit={{ opacity: 0, x: -16, scale: 0.96 }}
                transition={{
                  duration: 0.28,
                  ease: [0.16, 1, 0.3, 1],
                }}
                style={{ opacity: 1 - idx * 0.06 }}
                className={cn(
                  "flex shrink-0 items-center gap-1.5 rounded-full border px-2 py-0.5 font-mono text-[12px]",
                  event.isSpike
                    ? "border-amber-500/30 bg-amber-500/10 text-[var(--warning)]"
                    : "border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.04)] text-[var(--text-200)]",
                )}
              >
                <span className="text-[12px] leading-none">
                  {event.countryFlag}
                </span>
                <span className="text-[var(--text-100)]">/{event.alias}</span>
                <span className="text-[var(--text-300)]">{timeAgo(event.ts, now)}</span>
              </motion.div>
            ))
          )}
        </AnimatePresence>
      </div>
    </div>
  );
}
