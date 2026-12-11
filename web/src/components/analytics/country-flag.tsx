"use client";

import { useState } from "react";
import { cn } from "@/lib/utils";

const COUNTRY_NAME_TO_CODE: Record<string, string> = {
  "United States": "us",
  "United Kingdom": "gb",
  Germany: "de",
  France: "fr",
  Canada: "ca",
  Australia: "au",
  Japan: "jp",
  India: "in",
  Brazil: "br",
  Singapore: "sg",
  Netherlands: "nl",
  Spain: "es",
  Italy: "it",
  Mexico: "mx",
  "United Arab Emirates": "ae",
  China: "cn",
  Russia: "ru",
  "South Korea": "kr",
  Sweden: "se",
  Norway: "no",
  Denmark: "dk",
  Finland: "fi",
  Poland: "pl",
  Belgium: "be",
  Switzerland: "ch",
  Austria: "at",
  Ireland: "ie",
  Portugal: "pt",
  Greece: "gr",
  Turkey: "tr",
  Israel: "il",
  "South Africa": "za",
  Argentina: "ar",
  Chile: "cl",
  Colombia: "co",
  Indonesia: "id",
  Thailand: "th",
  Vietnam: "vn",
  Philippines: "ph",
  Malaysia: "my",
  "New Zealand": "nz",
  "Saudi Arabia": "sa",
  Egypt: "eg",
  Pakistan: "pk",
  Bangladesh: "bd",
  Nigeria: "ng",
  Kenya: "ke",
  Ukraine: "ua",
  Romania: "ro",
  "Czech Republic": "cz",
  Hungary: "hu",
};

interface CountryFlagProps {
  /** ISO 3166-1 alpha-2 code (case insensitive) */
  code?: string;
  /** Country display name (used as fallback to derive code) */
  name?: string;
  /** Tile size: defaults to small */
  size?: "sm" | "md";
  className?: string;
}

/**
 * Renders a country flag SVG from flagcdn.com: works on every OS, including
 * Windows where the unicode regional-indicator emoji renders as bare letters.
 * Falls back to a tinted ISO-code badge when the country can't be resolved.
 */
export function CountryFlag({
  code,
  name,
  size = "sm",
  className,
}: CountryFlagProps) {
  const [errored, setErrored] = useState(false);

  // `code` is meant to be an ISO alpha-2 code, but callers sometimes pass a full
  // country name (e.g. "Netherlands") instead. Only treat it as a code when it's
  // exactly two letters; otherwise resolve it as a name. This prevents bugs like
  // "Netherlands" -> "ne" (Niger's flag).
  const rawCode = (code || "").trim();
  const isAlpha2 = /^[A-Za-z]{2}$/.test(rawCode);
  const resolved = (
    (isAlpha2 ? rawCode : "") ||
    (!isAlpha2 && COUNTRY_NAME_TO_CODE[rawCode]) ||
    (name && COUNTRY_NAME_TO_CODE[name]) ||
    ""
  )
    .toLowerCase()
    .trim()
    .slice(0, 2);

  // flagcdn uses 4:3 aspect ratio with specific allowed sizes
  const dims = size === "md"
    ? { w: 24, h: 18, srcSize: "48x36", srcSet: "96x72" }
    : { w: 18, h: 14, srcSize: "36x27", srcSet: "72x54" };
  const wrapperCls = size === "md" ? "h-[18px] w-6" : "h-[14px] w-[18px]";

  if (!resolved || errored) {
    return (
      <div
        className={cn(
          "flex items-center justify-center rounded-sm bg-[var(--bg-overlay)] text-[11px] font-bold uppercase text-[var(--text-200)] ring-1 ring-[var(--border-subtle)]",
          wrapperCls,
          className,
        )}
      >
        {(code || name || "??").slice(0, 2)}
      </div>
    );
  }

  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center justify-center overflow-hidden rounded-sm ring-1 ring-[var(--border-subtle)]",
        wrapperCls,
        className,
      )}
    >
      {/* eslint-disable-next-line @next/next/no-img-element */}
      <img
        src={`https://flagcdn.com/${dims.srcSize}/${resolved}.png`}
        srcSet={`https://flagcdn.com/${dims.srcSet}/${resolved}.png 2x`}
        width={dims.w}
        height={dims.h}
        alt=""
        className="block h-full w-full object-cover"
        loading="lazy"
        onError={() => setErrored(true)}
      />
    </span>
  );
}
