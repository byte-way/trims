// Analytics chart tokens: single source of truth for colors used by viz/*
// These mirror the CSS variables defined in globals.css so they can be passed
// to recharts / react-simple-maps / d3 directly without parsing CSS.

/**
 * These are plain strings handed to d3, recharts and react-simple-maps, so no
 * CSS class reaches them.
 *
 * A value written straight into an SVG attribute or a CSS property can be a
 * var() and follows the theme. `primary` and `mapEmpty` cannot: d3's
 * interpolateRgb parses the colour to do maths on it, and a var() string gives
 * NaN. Those stay literal hex, tuned for the light theme, which is the default;
 * in dark mode the map ramp is a little bright.
 *
 * Reading the variables with getComputedStyle on the client would fix that, but
 * a module-level const is evaluated once, before any theme class is applied, so
 * it needs its own change.
 */
export const CHART_COLORS = {
  // Teal leads: data is teal, interactive is blue (--accent), so a series colour
  // is never mistaken for a link.
  primary: "#0D9488",           // teal-600: total clicks, main metric
  primaryDim: "rgba(13,148,136,0.10)",
  primaryGlow: "rgba(13,148,136,0.18)",
  // teal-700, for TEXT in the primary colour. teal-600 is about 3.7:1 on white,
  // below AA for the 11-18px labels it was used on; this is about 5.5:1.
  primaryText: "#0F766E",

  secondary: "#2563EB",         // blue-600: unique visitors
  secondaryDim: "rgba(37,99,235,0.10)",

  tertiary: "#7C3AED",          // violet-600: third metric
  tertiaryDim: "rgba(124,58,237,0.10)",

  danger: "#DC2626",            // red-600: bots, errors
  dangerDim: "rgba(220,38,38,0.10)",

  warning: "#D97706",           // amber-600

  // Alpha-based values follow the wash token, so they invert with the theme
  // instead of being white-on-white.
  neutral: "rgba(var(--wash-rgb),0.15)",

  grid: "rgba(var(--wash-rgb),0.06)",
  axis: "transparent",
  // Neutral fill (e.g. the "Other" donut slice). Too faint for text: the light
  // value #A1A1AA is about 2.6:1 on white.
  tick: "var(--chart-tick)",
  // Axis labels and other small chart TEXT. Same token the overview chart
  // (shared/click-chart) uses, and it passes AA on white.
  tickText: "var(--text-300)",

  tooltipBg: "var(--tooltip-bg)",
  tooltipBorder: "var(--tooltip-border)",

  // Choropleth endpoints. Must be literal hex: d3 interpolates between them.
  // A light neutral to teal ramp, rather than black to violet.
  mapEmpty: "#E8EDF2",
  mapMin: "rgba(13,148,136,0.18)",
  mapMax: "rgba(13,148,136,0.92)",
  mapStroke: "rgba(var(--wash-rgb),0.10)",
  mapHover: "#0F766E",
} as const;

// Curated palette for multi-line / multi-bar charts (campaigns, etc.)
export const SERIES_COLORS = [
  // Kept as a resolved literal, not var(--chart-primary). The header of this file
  // is explicit that these values go straight to recharts, react-simple-maps and
  // d3 without any CSS parsing, and some of those consumers do colour maths on
  // the value. A var() string survives being written to an SVG attribute but
  // breaks the moment anything tries to interpolate or lighten it.
  //
  // Outstanding: these literals are all tuned for dark (#A78BFA is a pastel that
  // carries on black and is far too pale on white). Making them theme-aware needs
  // the values read from CSS at runtime rather than a find-and-replace, so the
  // light chart palette currently applies only where var() is used directly.
  CHART_COLORS.primary,
  CHART_COLORS.secondary,
  CHART_COLORS.tertiary,
  CHART_COLORS.warning,
  CHART_COLORS.danger,
  "#F472B6", // pink-400
  "#22D3EE", // cyan-400
  "#A3E635", // lime-400
] as const;

// Device -> color mapping kept stable across donuts.
export const DEVICE_COLORS: Record<string, string> = {
  Mobile: CHART_COLORS.primary,
  Desktop: CHART_COLORS.secondary,
  Tablet: CHART_COLORS.tertiary,
  Bot: CHART_COLORS.danger,
  Other: CHART_COLORS.tick,
};

// Smart axis date formatter: picks granularity from the active range.
export function formatAxisDate(value: string | Date, range: string): string {
  if (!value) return "";
  const r = (range || "").toLowerCase();

  // Daily buckets are "yyyy-MM-dd" calendar dates. new Date("yyyy-MM-dd") is
  // UTC midnight, and formatting that in the browser's zone printed the
  // previous day for everyone west of UTC (and "7 PM" as a tick on the
  // intraday range). Format them as the calendar date they already are.
  if (typeof value === "string" && /^\d{4}-\d{2}-\d{2}$/.test(value)) {
    const day = new Date(`${value}T00:00:00Z`);
    if (Number.isNaN(day.getTime())) return value;
    if (r === "7d") return day.toLocaleDateString("en-US", { weekday: "short", timeZone: "UTC" });
    return day.toLocaleDateString("en-US", { month: "short", day: "numeric", timeZone: "UTC" });
  }

  const d = value instanceof Date ? value : new Date(value);
  if (Number.isNaN(d.getTime())) {
    return typeof value === "string" ? value : "";
  }

  if (r === "today" || r === "1d" || r === "24h") {
    return d.toLocaleTimeString("en-US", {
      hour: "numeric",
      hour12: true,
    });
  }
  if (r === "7d") {
    return d.toLocaleDateString("en-US", { weekday: "short" });
  }
  if (r === "30d" || r === "90d") {
    return d.toLocaleDateString("en-US", { month: "short", day: "numeric" });
  }
  if (r === "12m" || r === "1y") {
    return d.toLocaleDateString("en-US", { month: "short" });
  }
  return d.toLocaleDateString("en-US", { month: "short", day: "numeric" });
}

export function formatCompactNumber(n: number): string {
  if (!Number.isFinite(n)) return "0";
  const abs = Math.abs(n);
  if (abs >= 1_000_000) return `${(n / 1_000_000).toFixed(abs >= 10_000_000 ? 0 : 1)}M`;
  if (abs >= 1_000) return `${(n / 1_000).toFixed(abs >= 10_000 ? 0 : 1)}k`;
  return n.toLocaleString();
}
