"use client";

import type { ComponentType } from "react";
import { IconAlertTriangle, IconInfoCircle } from "@tabler/icons-react";
import { Input } from "@/components/ui/input";
import { analyzeDeviceRedirects } from "@/lib/device-redirects";

// Per-device destination overrides.
//
// Each row has a permanent label. Placeholders vanish once a field has a value, and the
// icons alone cannot tell the rows apart (Android and iOS share the phone icon, the three
// desktops share the monitor icon).
//
// It also explains the rule that is easy to miss: an override replaces the link's
// destination for that device. Fill all five with one URL and the destination is never
// used by a person, which this component warns about live, before the server refuses it.

export type DeviceRedirectRow = {
  label: string;
  icon: ComponentType<{ className?: string }>;
  placeholder: string;
  value: string;
  set: (v: string) => void;
};

export function DeviceRedirectFields({
  destination,
  rows,
}: {
  destination: string;
  rows: DeviceRedirectRow[];
}) {
  const analysis = analyzeDeviceRedirects(destination, rows.map((r) => r.value));

  return (
    <div className="space-y-2 pl-3">
      <p className="flex items-start gap-1.5 text-[12px] leading-snug text-[var(--text-300)]">
        <IconInfoCircle className="mt-px h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        A device redirect replaces the destination for that device. Leave a row empty to send it to the destination.
      </p>

      {rows.map((row, i) => {
        const Icon = row.icon;
        const id = `device-redirect-${row.label.toLowerCase().replace(/[^a-z]+/g, "-")}`;
        const redundant = analysis.redundant[i];
        return (
          <div key={row.label} className="space-y-1">
            <label htmlFor={id} className="flex items-center gap-1.5 text-[12px] font-medium text-[var(--text-200)]">
              <Icon className="h-3.5 w-3.5 text-[var(--brand)]" />
              {row.label}
            </label>
            <Input
              id={id}
              type="url"
              inputMode="url"
              placeholder={row.placeholder}
              value={row.value}
              onChange={(e) => row.set(e.target.value)}
              aria-describedby={redundant ? `${id}-note` : undefined}
              className="h-8 text-sm bg-[var(--bg-elevated)] border-[var(--border-subtle)]"
            />
            {redundant && (
              <p id={`${id}-note`} className="text-[11px] text-[var(--text-400)]">
                Same as the destination, so this row has no effect. It will be cleared on save.
              </p>
            )}
          </div>
        );
      })}

      {analysis.replacesDestination && (
        <div
          role="alert"
          className="flex items-start gap-2 rounded-md border border-[rgba(245,158,11,0.35)] bg-[rgba(245,158,11,0.08)] px-2.5 py-2"
        >
          <IconAlertTriangle className="mt-px h-3.5 w-3.5 shrink-0 text-[var(--warning)]" aria-hidden="true" />
          <p className="text-[12px] leading-snug text-[var(--text-200)]">
            Every device is sent to <span className="font-medium text-[var(--text-100)] break-all">{analysis.sharedTarget}</span>, so
            the destination would never be used. Make that URL the destination instead, or clear some rows.
          </p>
        </div>
      )}
    </div>
  );
}
