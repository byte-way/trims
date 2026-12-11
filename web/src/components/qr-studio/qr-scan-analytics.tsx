"use client";

// QR scan analytics for one link: scans next to clicks, the device split, a
// daily series and the scan geo map. Scans are requests that arrived on the /q/
// path (or carried ?qr=1, or came from a known scanner app); bots are excluded.

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { IconDeviceDesktop, IconDeviceMobile, IconQrcode, IconClick, IconUsers } from "@tabler/icons-react";
import { KpiStrip, SectionCard } from "@/components/shared/page-shell";
import { GeoMap, type GeoCountry } from "@/components/analytics/viz/geo-map";
import { qrStudioApi } from "@/lib/qr-studio";
import { cn } from "@/lib/utils";

const RANGES = [7, 30, 90, 365] as const;

let regionNames: Intl.DisplayNames | null = null;
function countryName(code: string): string {
  try {
    regionNames ??= new Intl.DisplayNames(["en"], { type: "region" });
    return regionNames.of(code.toUpperCase()) ?? code.toUpperCase();
  } catch {
    return code.toUpperCase();
  }
}

export function QRScanAnalytics({ code }: { code: string }) {
  const [days, setDays] = useState<number>(30);
  const { data, isLoading, isError } = useQuery({
    queryKey: ["qr-analytics", code, days],
    queryFn: () => qrStudioApi.analytics(code, days),
    staleTime: 60_000,
  });

  const total = data ? data.scans + data.clicks : 0;
  const split = data?.device_split ?? { mobile: 0, desktop: 0, other: 0 };
  const splitTotal = split.mobile + split.desktop + split.other;
  const pct = (n: number, of: number) => (of > 0 ? Math.round((n / of) * 100) : 0);

  const geo: GeoCountry[] = (data?.countries ?? [])
    .filter((c) => c.key !== "unknown" && c.key.length === 2)
    .map((c) => ({
      code: c.key.toUpperCase(),
      name: countryName(c.key),
      clicks: c.count,
      percentage: data && data.scans > 0 ? (c.count / data.scans) * 100 : 0,
    }));

  const maxDay = Math.max(1, ...(data?.series ?? []).map((d) => Math.max(d.scans, d.clicks)));

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-[15px] font-semibold text-[var(--text-100)]">QR scan analytics</h2>
        <div role="group" aria-label="Date range" className="inline-flex rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-base)] p-0.5">
          {RANGES.map((r) => (
            <button
              key={r}
              type="button"
              aria-pressed={days === r}
              onClick={() => setDays(r)}
              className={cn(
                "h-8 rounded-[6px] px-3 text-[12px] font-medium transition-colors",
                days === r ? "bg-[var(--bg-overlay)] text-[var(--text-100)] shadow-sm" : "text-[var(--text-300)] hover:text-[var(--text-100)]",
              )}
            >
              {r === 365 ? "1y" : `${r}d`}
            </button>
          ))}
        </div>
      </div>

      {isError ? (
        <p className="rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4 text-[13px] text-[var(--text-300)]">
          QR analytics could not be loaded. Try again in a moment.
        </p>
      ) : (
        <>
          <KpiStrip
            loading={isLoading}
            items={[
              { label: "QR scans", value: (data?.scans ?? 0).toLocaleString(), icon: <IconQrcode size={14} />, hint: `${pct(data?.scans ?? 0, total)}% of all visits` },
              { label: "Unique scanners", value: (data?.unique_scans ?? 0).toLocaleString(), icon: <IconUsers size={14} />, hint: "Distinct visitors" },
              { label: "Link clicks", value: (data?.clicks ?? 0).toLocaleString(), icon: <IconClick size={14} />, hint: "Same link, not scanned" },
              { label: "Scanned on mobile", value: `${pct(split.mobile, splitTotal)}%`, icon: <IconDeviceMobile size={14} />, hint: `${split.mobile.toLocaleString()} of ${splitTotal.toLocaleString()} scans` },
            ]}
          />

          <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_320px]">
            <SectionCard title="Scans vs clicks" description={`Daily, last ${days} days`}>
              {isLoading ? (
                <div className="h-40 rounded bg-[var(--bg-overlay)] shimmer" />
              ) : (
                <>
                  <div className="flex h-40 items-end gap-[2px]" role="img" aria-label="Daily scans and clicks">
                    {(data?.series ?? []).map((d) => (
                      <div key={d.date} className="group relative flex h-full min-w-0 flex-1 items-end gap-px" title={`${d.date}: ${d.scans} scans, ${d.clicks} clicks`}>
                        <div className="w-1/2 rounded-t-[2px] bg-[var(--brand)]" style={{ height: `${(d.scans / maxDay) * 100}%`, minHeight: d.scans ? 2 : 0 }} />
                        <div className="w-1/2 rounded-t-[2px] bg-[var(--text-400)] opacity-40" style={{ height: `${(d.clicks / maxDay) * 100}%`, minHeight: d.clicks ? 2 : 0 }} />
                      </div>
                    ))}
                  </div>
                  <div className="mt-3 flex items-center gap-4 text-[12px] text-[var(--text-300)]">
                    <span className="inline-flex items-center gap-1.5"><span className="h-2 w-2 rounded-sm bg-[var(--brand)]" /> QR scans</span>
                    <span className="inline-flex items-center gap-1.5"><span className="h-2 w-2 rounded-sm bg-[var(--text-400)] opacity-40" /> Link clicks</span>
                  </div>
                </>
              )}
            </SectionCard>

            <SectionCard title="Scan devices" description="Where codes were scanned">
              <div className="space-y-3">
                {[
                  { k: "Mobile", n: split.mobile, icon: <IconDeviceMobile size={15} /> },
                  { k: "Desktop", n: split.desktop, icon: <IconDeviceDesktop size={15} /> },
                  { k: "Other / unknown", n: split.other, icon: <IconQrcode size={15} /> },
                ].map((row) => (
                  <div key={row.k}>
                    <div className="flex items-center justify-between text-[12px]">
                      <span className="inline-flex items-center gap-1.5 text-[var(--text-200)]">{row.icon}{row.k}</span>
                      <span className="font-mono tabular-nums text-[var(--text-100)]">{row.n.toLocaleString()} · {pct(row.n, splitTotal)}%</span>
                    </div>
                    <div className="mt-1.5 h-2 overflow-hidden rounded-full bg-[var(--bg-overlay)]">
                      <div className="h-full rounded-full bg-[var(--brand)]" style={{ width: `${pct(row.n, splitTotal)}%` }} />
                    </div>
                  </div>
                ))}
                {(data?.os ?? []).length > 0 && (
                  <div className="border-t border-[var(--border-subtle)] pt-3">
                    <p className="mb-2 text-[12px] font-semibold uppercase tracking-wider text-[var(--text-400)]">Operating system</p>
                    <ul className="space-y-1">
                      {data!.os.slice(0, 5).map((o) => (
                        <li key={o.key} className="flex justify-between text-[12px] capitalize text-[var(--text-200)]">
                          <span>{o.key}</span><span className="font-mono tabular-nums">{o.count.toLocaleString()}</span>
                        </li>
                      ))}
                    </ul>
                  </div>
                )}
              </div>
            </SectionCard>
          </div>

          <SectionCard title="Where it was scanned" description={geo.length ? `${geo.length} countr${geo.length === 1 ? "y" : "ies"}` : "No located scans yet"} flush>
            <GeoMap data={geo} loading={isLoading} height={320} />
          </SectionCard>
        </>
      )}
    </div>
  );
}
