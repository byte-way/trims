"use client";

// Small form primitives for the QR Studio panels.

import type { ReactNode } from "react";
import { IconInfoCircle } from "@tabler/icons-react";
import { cn } from "@/lib/utils";

const HEX = /^#(?:[0-9a-f]{3}|[0-9a-f]{6})$/i;

export function ColorField({ label, value, onChange, disabled, compact = false }: {
  label: string; value: string | undefined; onChange: (v: string) => void; disabled?: boolean; compact?: boolean;
}) {
  const v = value && HEX.test(value) ? value : "#000000";
  return (
    <label className={cn("flex items-center gap-2", disabled && "pointer-events-none opacity-50")}>
      <span className={cn("relative shrink-0 overflow-hidden rounded-[var(--r-md)] border border-[var(--border-default)]", compact ? "h-8 w-8" : "h-9 w-9")}>
        <input
          type="color"
          aria-label={label}
          value={v.length === 4 ? `#${v[1]}${v[1]}${v[2]}${v[2]}${v[3]}${v[3]}` : v}
          onChange={(e) => onChange(e.target.value.toUpperCase())}
          className="absolute -inset-2 h-[calc(100%+16px)] w-[calc(100%+16px)] cursor-pointer border-0 p-0"
        />
      </span>
      <input
        type="text"
        aria-label={`${label} hex`}
        defaultValue={value ?? ""}
        key={value}
        maxLength={7}
        spellCheck={false}
        onBlur={(e) => {
          const t = e.target.value.trim();
          const hex = t.startsWith("#") ? t : `#${t}`;
          if (HEX.test(hex)) onChange(hex.toUpperCase());
          else e.target.value = value ?? "";
        }}
        onKeyDown={(e) => { if (e.key === "Enter") (e.target as HTMLInputElement).blur(); }}
        className={cn(
          "w-full min-w-0 rounded-[var(--r-md)] border border-[var(--border-default)] bg-[var(--bg-base)] px-2.5 font-mono text-base uppercase text-[var(--text-100)] focus:border-[var(--brand)] focus:outline-none",
          compact ? "h-8 sm:text-[12px]" : "h-9 sm:text-[12.5px]",
        )}
      />
    </label>
  );
}
