"use client";

import { useMemo } from "react";
import { motion } from "framer-motion";
import {
  IconCalendar,
  IconDeviceDesktop,
  IconDeviceMobile,
  IconDeviceTablet,
  IconMapPin,
} from "@tabler/icons-react";
import { CountryFlag } from "../country-flag";
import { ReferrerIcon, getReferrerLabel } from "./referrer-icons";
import type { RecentClickEvent } from "@/lib/api";
import { cn } from "@/lib/utils";
import { useDateFormat } from "@/lib/hooks/use-date-format";

interface ClickLogProps {
  events?: RecentClickEvent[];
  loading?: boolean;
  className?: string;
}

function formatTime(iso: string, absolute: (d: Date) => string) {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const now = Date.now();
  const diff = Math.max(0, Math.floor((now - d.getTime()) / 1000));
  if (diff < 60) return `${diff}s ago`;
  if (diff < 3600) return `${Math.floor(diff / 60)}m ago`;
  if (diff < 86400) return `${Math.floor(diff / 3600)}h ago`;
  // Older than a day: an absolute timestamp, rendered in the reader's chosen zone,
  // so the click log agrees with the rest of the dashboard about when a click
  // happened.
  return absolute(d);
}

function DeviceGlyph({ device }: { device?: string }) {
  if (!device) return null;
  const lower = device.toLowerCase();
  if (lower.includes("mobile"))
    return <IconDeviceMobile size={11} className="text-[var(--text-200)]" />;
  if (lower.includes("tablet"))
    return <IconDeviceTablet size={11} className="text-[var(--text-200)]" />;
  return <IconDeviceDesktop size={11} className="text-[var(--text-200)]" />;
}

/**
 * Compact click log table: shows the latest click events with all metadata.
 */
export function ClickLog({ events, loading, className }: ClickLogProps) {
  const rows = useMemo(() => events ?? [], [events]);
  const fmt = useDateFormat();

  if (loading) {
    return (
      <div className={cn("space-y-1", className)}>
        {Array.from({ length: 8 }).map((_, i) => (
          <div
            key={i}
            className="h-9 rounded bg-[rgba(var(--wash-rgb),0.025)] animate-pulse"
            style={{ width: `${100 - i * 6}%` }}
          />
        ))}
      </div>
    );
  }

  if (!rows.length) {
    return (
      <div className="py-12 text-center text-[12px] text-[var(--text-300)]">
        No click events yet
      </div>
    );
  }

  return (
    <div className={cn(className)}>
      {/* Mobile card list (<=md) */}
      <div className="md:hidden divide-y divide-[var(--border-subtle)]">
        {rows.map((row, i) => (
          <motion.div
            key={`m-${row.time}-${row.url}-${i}`}
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            transition={{ delay: Math.min(i * 0.012, 0.15), duration: 0.2 }}
            className="py-2.5 first:pt-0 last:pb-0"
          >
            <div className="flex items-center justify-between gap-2">
              <span className="font-mono text-[13px] font-medium text-[var(--brand)] truncate">
                /{row.url}
              </span>
              <span className="font-mono text-[11px] tabular-nums text-[var(--text-400)] shrink-0">
                {formatTime(row.time, fmt.dateTime)}
              </span>
            </div>
            <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[12px] text-[var(--text-300)]">
              <span className="inline-flex items-center gap-1">
                {row.country && <CountryFlag code={row.country} name={row.country} size="sm" />}
                <span className="truncate max-w-[140px]">{[row.city, row.country].filter(Boolean).join(", ") || "—"}</span>
              </span>
              <span className="text-[var(--text-400)]">·</span>
              <span className="inline-flex items-center gap-1">
                <DeviceGlyph device={row.device} />
                {row.device_name || row.device || "—"}
              </span>
              <span className="text-[var(--text-400)]">·</span>
              <span className="truncate">
                {row.browser || "—"}{row.os ? ` / ${row.os}` : ""}
              </span>
              {row.referer && (
                <>
                  <span className="text-[var(--text-400)]">·</span>
                  <span className="inline-flex items-center gap-1 max-w-[140px]">
                    <ReferrerIcon referrer={row.referer} size={11} />
                    <span className="truncate">{getReferrerLabel(row.referer || "(direct)")}</span>
                  </span>
                </>
              )}
            </div>
          </motion.div>
        ))}
      </div>

      {/* Desktop table (>=md) */}
      <div className="hidden md:block overflow-x-auto">
        <table className="w-full">
          <thead>
            <tr>
              {[
                { key: "time", label: "Time" },
                { key: "link", label: "Link" },
                { key: "geo", label: "Location" },
                { key: "device", label: "Device" },
                { key: "browser", label: "Browser" },
                { key: "referrer", label: "Referrer" },
              ].map((col) => (
                <th
                  key={col.key}
                  className="border-b border-[var(--border-subtle)] py-2 text-left font-mono text-[11px] font-medium uppercase tracking-[0.08em] text-[var(--text-300)]"
                >
                  {col.label}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map((row, i) => (
              <motion.tr
                key={`${row.time}-${row.url}-${i}`}
                initial={{ opacity: 0 }}
                animate={{ opacity: 1 }}
                transition={{ delay: Math.min(i * 0.012, 0.15), duration: 0.2 }}
                className="border-b border-[rgba(var(--wash-rgb),0.04)] transition-colors hover:bg-[rgba(var(--wash-rgb),0.02)]"
              >
                <td className="py-2 pr-3 font-mono text-[12px] tabular-nums text-[var(--text-200)]">
                  {formatTime(row.time, fmt.dateTime)}
                </td>
                <td className="py-2 pr-3">
                  <span className="font-mono text-[12px] text-[var(--text-100)]">
                    /{row.url}
                  </span>
                </td>
                <td className="py-2 pr-3">
                  <div className="flex items-center gap-1.5 text-[12px]">
                    {row.country && (
                      <CountryFlag code={row.country} name={row.country} size="sm" />
                    )}
                    <span className="truncate text-[var(--text-200)]">
                      {[row.city, row.country].filter(Boolean).join(", ") || "—"}
                    </span>
                  </div>
                </td>
                <td className="py-2 pr-3">
                  <div className="flex items-center gap-1.5 text-[12px] text-[var(--text-200)]">
                    <DeviceGlyph device={row.device} />
                    <span>{row.device_name || row.device || "—"}</span>
                  </div>
                </td>
                <td className="py-2 pr-3 text-[12px] text-[var(--text-200)]">
                  {row.browser || "—"}
                  {row.os && (
                    <span className="ml-1 text-[var(--text-300)]">/ {row.os}</span>
                  )}
                </td>
                <td className="py-2 text-[12px]">
                  <div className="flex items-center gap-1.5 text-[var(--text-200)]">
                    <ReferrerIcon referrer={row.referer} size={11} />
                    <span className="max-w-[160px] truncate">
                      {getReferrerLabel(row.referer || "(direct)")}
                    </span>
                  </div>
                </td>
              </motion.tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
