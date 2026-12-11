/**
 * One place that turns a timestamp into text.
 *
 * Before this, dates were formatted at ~26 call sites with either a hardcoded
 * `"en-US"` or no locale at all, and never with a time zone. Two consequences:
 *
 *   - The timezone picker in settings did nothing. It wrote
 *     localStorage["pref:timezone"] and no code read it back, so an analytics
 *     timestamp was rendered in whatever zone the visitor's OS happened to be in.
 *     Times looking wrong is indistinguishable from the data being wrong, which is
 *     the worst kind of cosmetic bug.
 *   - `toLocaleDateString()` with no argument uses the browser's locale,
 *     so the same account showed different date orders (03/04 vs 04/03) on
 *     different machines while the interface stayed English.
 *
 * The zone comes from the user's saved preference and falls back to the browser's.
 * Formatting is centralised so a future locale preference has exactly one seam to
 * plug into.
 */

/** Locale used for date text. Fixed until the interface itself is translated. */
const DATE_LOCALE = "en-GB";

/**
 * The zone to use when the user has expressed no preference.
 *
 * Resolved from the browser rather than hardcoded: the old settings page
 * defaulted its dropdown to America/New_York, which quietly told every user
 * outside the US that their times were Eastern.
 */
function browserTimeZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}

/** Reports whether the runtime can format in this zone. */
function isSupportedTimeZone(tz: string): boolean {
  if (!tz) return false;
  try {
    new Intl.DateTimeFormat("en", { timeZone: tz });
    return true;
  } catch {
    return false;
  }
}

/**
 * Resolves the effective zone.
 *
 * An unsupported saved value falls back rather than throwing: a zone removed from
 * the IANA database, or one saved by a newer browser than the current one, must
 * not take the dashboard down with an uncaught RangeError from Intl.
 */
export function resolveTimeZone(preferred?: string | null): string {
  const tz = (preferred || "").trim();
  if (tz && isSupportedTimeZone(tz)) return tz;
  return browserTimeZone();
}

function toDate(value: Date | string | number | null | undefined): Date | null {
  if (value === null || value === undefined || value === "") return null;
  const d = value instanceof Date ? value : new Date(value);
  return Number.isNaN(d.getTime()) ? null : d;
}

/** Placeholder for a missing or unparseable timestamp. */
const EMPTY = "—";

type Fmt = (value: Date | string | number | null | undefined) => string;

/**
 * Formatters bound to one zone.
 *
 * Intl.DateTimeFormat instances are created once per zone and reused, because
 * constructing one is comparatively expensive and these run inside table rows.
 */
export interface DateFormatters {
  timeZone: string;
  /** 4 Aug 2026 */
  date: Fmt;
  /** 4 Aug 2026, 14:05 */
  dateTime: Fmt;
  /** 14:05 */
  time: Fmt;
  /** 4 Aug 2026, 14:05:09, for audit trails, where seconds matter */
  precise: Fmt;
  /** "3 hours ago"; falls back to an absolute date beyond a week */
  relative: Fmt;
}

const cache = new Map<string, DateFormatters>();

export function formattersFor(preferred?: string | null): DateFormatters {
  const timeZone = resolveTimeZone(preferred);
  const hit = cache.get(timeZone);
  if (hit) return hit;

  const date = new Intl.DateTimeFormat(DATE_LOCALE, {
    day: "numeric", month: "short", year: "numeric", timeZone,
  });
  const dateTime = new Intl.DateTimeFormat(DATE_LOCALE, {
    day: "numeric", month: "short", year: "numeric",
    hour: "2-digit", minute: "2-digit", hour12: false, timeZone,
  });
  const time = new Intl.DateTimeFormat(DATE_LOCALE, {
    hour: "2-digit", minute: "2-digit", hour12: false, timeZone,
  });
  const precise = new Intl.DateTimeFormat(DATE_LOCALE, {
    day: "numeric", month: "short", year: "numeric",
    hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false, timeZone,
  });

  const wrap = (f: Intl.DateTimeFormat): Fmt => (value) => {
    const d = toDate(value);
    return d ? f.format(d) : EMPTY;
  };

  const formatters: DateFormatters = {
    timeZone,
    date: wrap(date),
    dateTime: wrap(dateTime),
    time: wrap(time),
    precise: wrap(precise),
    relative: (value) => {
      const d = toDate(value);
      if (!d) return EMPTY;
      const diffMs = Date.now() - d.getTime();
      // Beyond a week "42 days ago" stops being useful; show the date instead.
      if (Math.abs(diffMs) > 7 * 86_400_000) return date.format(d);
      const rtf = new Intl.RelativeTimeFormat(DATE_LOCALE, { numeric: "auto" });
      const units: Array<[Intl.RelativeTimeFormatUnit, number]> = [
        ["day", 86_400_000], ["hour", 3_600_000], ["minute", 60_000], ["second", 1_000],
      ];
      for (const [unit, ms] of units) {
        if (Math.abs(diffMs) >= ms || unit === "second") {
          return rtf.format(-Math.round(diffMs / ms), unit);
        }
      }
      return date.format(d);
    },
  };

  cache.set(timeZone, formatters);
  return formatters;
}

/**
 * Sentinel for "follow the browser" in the settings dropdown.
 *
 * The stored value for this is an empty string, but Radix's SelectItem rejects
 * `value=""` at runtime (it reserves it for clearing the selection) so the
 * option needs a non-empty placeholder that the page maps back to "".
 */
export const TIMEZONE_AUTO = "auto";

/**
 * Zones offered in settings.
 *
 * A short, ordered list rather than the full ~400-entry IANA set:
 * a searchable picker over every zone is a bigger UI change, and these cover the
 * overwhelming majority of users.
 */
export const TIMEZONE_OPTIONS: Array<{ value: string; label: string }> = [
  { value: TIMEZONE_AUTO, label: "Automatic (browser)" },
  { value: "UTC", label: "UTC" },
  { value: "America/Los_Angeles", label: "Los Angeles" },
  { value: "America/Denver", label: "Denver" },
  { value: "America/Chicago", label: "Chicago" },
  { value: "America/New_York", label: "New York" },
  { value: "America/Sao_Paulo", label: "São Paulo" },
  { value: "Europe/London", label: "London" },
  { value: "Europe/Paris", label: "Paris" },
  { value: "Europe/Berlin", label: "Berlin" },
  { value: "Africa/Lagos", label: "Lagos" },
  { value: "Africa/Johannesburg", label: "Johannesburg" },
  { value: "Asia/Dubai", label: "Dubai" },
  { value: "Asia/Kolkata", label: "Kolkata" },
  { value: "Asia/Singapore", label: "Singapore" },
  { value: "Asia/Shanghai", label: "Shanghai" },
  { value: "Asia/Tokyo", label: "Tokyo" },
  { value: "Australia/Sydney", label: "Sydney" },
  { value: "Pacific/Auckland", label: "Auckland" },
];

/** Current UTC offset of a zone, e.g. "GMT+5:30", for labelling the picker. */
export function timeZoneOffsetLabel(tz: string): string {
  const zone = resolveTimeZone(tz);
  try {
    const parts = new Intl.DateTimeFormat("en", {
      timeZone: zone, timeZoneName: "shortOffset",
    }).formatToParts(new Date());
    return parts.find((p) => p.type === "timeZoneName")?.value ?? "";
  } catch {
    return "";
  }
}
