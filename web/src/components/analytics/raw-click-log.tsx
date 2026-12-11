"use client";

import { useMemo, useState, useCallback } from "react";
import { motion } from "framer-motion";
import {
  Table, TableBody, TableCell, TableHead, TableHeader, TableRow,
} from "@/components/ui/table";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Select, SelectContent, SelectItem, SelectTrigger, SelectValue,
} from "@/components/ui/select";
import { Pagination } from "@/components/shared/pagination";
import { CountryFlag } from "./country-flag";
import { ReferrerIcon, getReferrerLabel } from "./viz/referrer-icons";
import type { RecentClickEvent } from "@/lib/api";
import { cn } from "@/lib/utils";
import {
  IconDeviceDesktop, IconDeviceMobile, IconDeviceTablet, IconDownload,
  IconFilter, IconGlobe, IconSearch,
} from "@tabler/icons-react";

/* RawClickLog: searchable, paginated raw click event log.

   Backed by real /api/analytics/recent-clicks data (RecentClickEvent), passed in via `events`.
   Client-side search, device filter, pagination, and CSV export over the provided events.

   Two layouts over the same rows: on a phone, one card per click (link and time, then where, then
   how); on desktop, the full eight-column table, which would not fit in ~330px. */

interface RawClickLogProps {
  events?: RecentClickEvent[];
  loading?: boolean;
  className?: string;
  pageSize?: number;
}

const PAGE_SIZE = 25;

function DeviceGlyph({ device }: { device?: string }) {
  const lower = (device || "").toLowerCase();
  if (lower.includes("mobile")) return <IconDeviceMobile className="h-3.5 w-3.5 shrink-0" />;
  if (lower.includes("tablet")) return <IconDeviceTablet className="h-3.5 w-3.5 shrink-0" />;
  if (lower) return <IconDeviceDesktop className="h-3.5 w-3.5 shrink-0" />;
  return <IconGlobe className="h-3.5 w-3.5 shrink-0" />;
}

function formatTimestamp(iso: string) {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString(undefined, {
    month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", second: "2-digit",
  });
}

/** Card time: relative while recent, then a short date. The full stamp is the title. */
function formatTimeShort(iso: string) {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const secs = Math.max(0, Math.floor((Date.now() - d.getTime()) / 1000));
  if (secs < 60) return "just now";
  if (secs < 3600) return `${Math.floor(secs / 60)}m ago`;
  if (secs < 86400) return `${Math.floor(secs / 3600)}h ago`;
  return d.toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

function csvCell(v: string) {
  let s = v ?? "";
  // The referrer comes from the visitor's own Referer header, so anyone can make
  // a cell start with "=HYPERLINK(…)". Spreadsheets run a cell that starts with
  // = + - @, tab or CR as a formula; a leading apostrophe keeps it as text.
  if (/^[=+\-@\t\r]/.test(s)) s = `'${s}`;
  return /[",\n\r]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
}

export function RawClickLog({ events, loading, className, pageSize = PAGE_SIZE }: RawClickLogProps) {
  const [page, setPage] = useState(0);
  const [filter, setFilter] = useState("");
  const [deviceFilter, setDeviceFilter] = useState("all");

  const all = useMemo(() => events ?? [], [events]);

  const filtered = useMemo(() => {
    const q = filter.trim().toLowerCase();
    return all.filter((e) => {
      if (deviceFilter !== "all" && !(e.device || "").toLowerCase().includes(deviceFilter)) return false;
      if (!q) return true;
      return (
        (e.country || "").toLowerCase().includes(q) ||
        (e.city || "").toLowerCase().includes(q) ||
        (e.browser || "").toLowerCase().includes(q) ||
        (e.os || "").toLowerCase().includes(q) ||
        (e.referer || "").toLowerCase().includes(q) ||
        (e.url || "").toLowerCase().includes(q)
      );
    });
  }, [all, filter, deviceFilter]);

  const total = filtered.length;
  const totalPages = Math.max(1, Math.ceil(total / pageSize));
  const safePage = Math.min(page, totalPages - 1);
  const pageRows = filtered.slice(safePage * pageSize, safePage * pageSize + pageSize);

  const handleExportCSV = useCallback(() => {
    const headers = "Timestamp,Link,Country,City,Device,OS,Browser,Referrer\n";
    const rows = filtered.map((e) =>
      [e.time, e.url, e.country, e.city, e.device, e.os, e.browser, e.referer || "Direct"]
        .map((c) => csvCell(String(c ?? "")))
        .join(",")
    ).join("\n");
    const blob = new Blob([headers + rows], { type: "text/csv" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `click-log-${new Date().toISOString().slice(0, 10)}.csv`;
    a.click();
    URL.revokeObjectURL(url);
  }, [filtered]);

  if (loading) {
    return (
      <div className={cn("space-y-1.5", className)}>
        {Array.from({ length: 8 }).map((_, i) => (
          <div key={i} className="h-9 rounded bg-[rgba(var(--wash-rgb),0.025)] animate-pulse" style={{ width: `${100 - i * 5}%` }} />
        ))}
      </div>
    );
  }

  const narrowed = total !== all.length;

  return (
    <div className={cn("space-y-3", className)}>
      {/* Toolbar. Phone: search on its own full-width row, then the device filter and Export side
          by side. The card heading already states how many clicks this is. */}
      <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
        <div className="relative min-w-0 flex-1 sm:max-w-xs">
          <IconSearch className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-[var(--text-400)] sm:left-2.5 sm:h-3.5 sm:w-3.5" />
          <Input
            value={filter}
            onChange={(e) => { setFilter(e.target.value); setPage(0); }}
            placeholder="Search country, city, browser…"
            aria-label="Search clicks"
            className="h-10 pl-9 text-[13px] sm:h-8 sm:pl-8 sm:text-xs"
          />
        </div>
        <div className="flex items-center gap-2">
          <Select value={deviceFilter} onValueChange={(v) => { setDeviceFilter(v); setPage(0); }}>
            <SelectTrigger aria-label="Device" className="h-10 flex-1 text-[13px] sm:h-8 sm:w-36 sm:flex-none sm:text-xs">
              <IconFilter className="mr-1 h-3.5 w-3.5 shrink-0 text-[var(--text-400)]" />
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">All devices</SelectItem>
              <SelectItem value="desktop">Desktop</SelectItem>
              <SelectItem value="mobile">Mobile</SelectItem>
              <SelectItem value="tablet">Tablet</SelectItem>
            </SelectContent>
          </Select>
          <Button
            variant="outline"
            size="sm"
            className="h-10 shrink-0 gap-1.5 px-3 text-[13px] sm:h-8 sm:text-xs"
            onClick={handleExportCSV}
            disabled={total === 0}
          >
            <IconDownload className="h-3.5 w-3.5" />
            Export<span className="hidden sm:inline"> CSV</span>
          </Button>
        </div>
      </div>

      {narrowed && total > 0 && (
        <p className="text-[12px] text-[var(--text-300)]" aria-live="polite">
          {total.toLocaleString()} of {all.length.toLocaleString()} clicks match
        </p>
      )}

      {total === 0 ? (
        <div className="py-12 text-center text-[12px] text-muted-foreground">
          {all.length === 0 ? "No click events yet" : "No clicks match your search"}
        </div>
      ) : (
        <>
          {/* Phone: one card per click */}
          <ul className="divide-y divide-[var(--border-subtle)] overflow-hidden rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-elevated)] md:hidden">
            {pageRows.map((event, i) => {
              const place = [event.city, event.country].filter(Boolean).join(", ");
              const client = [event.browser, event.os].filter(Boolean).join(" · ");
              return (
                <li key={`m-${event.time}-${event.url}-${i}`} className="px-3.5 py-3">
                  <div className="flex items-baseline justify-between gap-3">
                    <span className="min-w-0 truncate font-mono text-[13px] font-semibold text-[var(--text-100)]">
                      /{event.url}
                    </span>
                    <time
                      dateTime={event.time}
                      title={formatTimestamp(event.time)}
                      className="shrink-0 text-[12px] tabular-nums text-[var(--text-300)]"
                    >
                      {formatTimeShort(event.time)}
                    </time>
                  </div>
                  <div className="mt-1.5 flex min-w-0 items-center gap-1.5 text-[13px] text-[var(--text-200)]">
                    {event.country ? (
                      <CountryFlag code={event.country} name={event.country} size="sm" />
                    ) : (
                      <IconGlobe size={14} className="shrink-0 text-[var(--text-400)]" />
                    )}
                    <span className="truncate">{place || "Unknown location"}</span>
                  </div>
                  <div className="mt-1 flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-[var(--text-300)]">
                    <span className="inline-flex items-center gap-1">
                      <DeviceGlyph device={event.device} />
                      {event.device_name || event.device || "Unknown device"}
                    </span>
                    {client && <span>{client}</span>}
                    <span className="inline-flex min-w-0 max-w-full items-center gap-1">
                      <ReferrerIcon referrer={event.referer} size={12} />
                      <span className="truncate">{getReferrerLabel(event.referer || "(direct)")}</span>
                    </span>
                  </div>
                </li>
              );
            })}
          </ul>

          {/* Desktop: the full table */}
          <div className="hidden overflow-x-auto rounded-lg border border-border/50 md:block">
            <Table>
              <TableHeader>
                <TableRow className="bg-secondary/30">
                  <TableHead className="text-[11px] font-semibold w-44">Timestamp</TableHead>
                  <TableHead className="text-[11px] font-semibold">Link</TableHead>
                  <TableHead className="text-[11px] font-semibold">Country</TableHead>
                  <TableHead className="text-[11px] font-semibold">City</TableHead>
                  <TableHead className="text-[11px] font-semibold">Device</TableHead>
                  <TableHead className="text-[11px] font-semibold">OS</TableHead>
                  <TableHead className="text-[11px] font-semibold">Browser</TableHead>
                  <TableHead className="text-[11px] font-semibold">Referrer</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {pageRows.map((event, i) => (
                  <motion.tr key={`${event.time}-${event.url}-${i}`}
                    initial={{ opacity: 0 }} animate={{ opacity: 1 }}
                    transition={{ delay: Math.min(i * 0.01, 0.15) }}
                    className="border-b border-border/30 hover:bg-secondary/20 transition-colors text-xs">
                    <TableCell className="whitespace-nowrap text-[12px] tabular-nums text-muted-foreground">
                      {formatTimestamp(event.time)}
                    </TableCell>
                    <TableCell className="whitespace-nowrap"><span className="font-mono text-[12px] text-[var(--accent)]">/{event.url}</span></TableCell>
                    <TableCell>
                      <span className="inline-flex items-center gap-1.5 whitespace-nowrap">
                        {event.country ? <CountryFlag code={event.country} name={event.country} size="sm" /> : <IconGlobe size={12} className="text-[var(--text-400)]" />}
                        <span className="text-muted-foreground">{event.country || "—"}</span>
                      </span>
                    </TableCell>
                    <TableCell className="text-muted-foreground">{event.city || "—"}</TableCell>
                    <TableCell>
                      <span className="inline-flex items-center gap-1 whitespace-nowrap text-muted-foreground">
                        <DeviceGlyph device={event.device} />
                        <span>{event.device_name || event.device || "—"}</span>
                      </span>
                    </TableCell>
                    <TableCell className="text-muted-foreground">{event.os || "—"}</TableCell>
                    <TableCell className="text-muted-foreground">{event.browser || "—"}</TableCell>
                    <TableCell>
                      <span className="inline-flex items-center gap-1.5 text-muted-foreground max-w-[180px]">
                        <ReferrerIcon referrer={event.referer} size={12} />
                        <span className="truncate">{getReferrerLabel(event.referer || "(direct)")}</span>
                      </span>
                    </TableCell>
                  </motion.tr>
                ))}
              </TableBody>
            </Table>
          </div>

          {/* The shared pagination control, so it matches the Links page and
              collapses to one row on a phone. Shown only when there is a second page. */}
          {totalPages > 1 && (
            <Pagination
              currentPage={safePage + 1}
              totalPages={totalPages}
              totalItems={total}
              pageSize={pageSize}
              onPageChange={(p) => setPage(Math.min(Math.max(0, p - 1), totalPages - 1))}
            />
          )}
        </>
      )}
    </div>
  );
}

