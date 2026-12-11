"use client";

import { useMemo } from "react";
import {
  AreaChart,
  Area,
  XAxis,
  YAxis,
  CartesianGrid,
  Tooltip,
  ResponsiveContainer,
  Line,
  ReferenceLine,
} from "recharts";
import { motion } from "framer-motion";
import { ChartTooltip } from "./chart-tooltip";
import {
  CHART_COLORS,
  formatAxisDate,
  formatCompactNumber,
} from "./tokens";

export interface ClickPoint {
  date: string;
  clicks: number;
  unique?: number;
  bots?: number;
  /** Optional comparison value (previous period) plotted as dashed overlay */
  prev?: number;
}

interface ClickVolumeChartProps {
  data: ClickPoint[];
  range: string;
  /** Show the unique visitors line */
  showUnique?: boolean;
  /** Show the bot traffic line (dashed red) */
  showBots?: boolean;
  /** Show the previous period as a dashed overlay */
  showPrev?: boolean;
  /** Vertical reference markers, e.g. spike events */
  markers?: { date: string; label?: string; color?: string }[];
  /** Height in px */
  height?: number;
  /**
   * Series names shown in the tooltip, and the empty-state wording.
   *
   * Defaults describe short-link traffic. Bio Pages reuses this chart for page views, where
   * "Clicks" would name the wrong thing entirely: a bio page view is not a click, and the
   * page shows both numbers side by side, so mislabelling one makes the pair unreadable.
   */
  primaryLabel?: string;
  uniqueLabel?: string;
  emptyHint?: string;
  className?: string;
  /**
   * IANA zone the server bucketed the days in (the summary's `timezone`).
   * Used to work out which day is "today" when filling empty days.
   */
  timeZone?: string;
}

const DATE_ONLY = /^\d{4}-\d{2}-\d{2}$/;

/**
 * Tooltip heading. Daily buckets arrive as "yyyy-MM-dd" calendar dates (already
 * in the workspace's analytics time zone). `new Date("yyyy-MM-dd")` is UTC
 * midnight, which printed the previous day for everyone west of UTC, so a
 * date-only key is formatted as a calendar date, in UTC, as-is.
 */
const fmtFullDate = (iso: string) => {
  const dateOnly = DATE_ONLY.test(iso);
  const d = new Date(dateOnly ? `${iso}T00:00:00Z` : iso);
  if (Number.isNaN(d.getTime())) return iso;
  const thisYear = new Date().getFullYear();
  return d.toLocaleDateString("en-US", {
    weekday: "short",
    month: "short",
    day: "numeric",
    year: (dateOnly ? d.getUTCFullYear() : d.getFullYear()) !== thisYear ? "numeric" : undefined,
    ...(dateOnly ? { timeZone: "UTC" } : { hour: "numeric", minute: "2-digit" }),
  });
};

/** Number of daily buckets a range string represents (0 = leave as-is). */
function rangeToDays(range: string): number {
  switch (range) {
    case "24h":
    case "1d":
    case "today":
      return 0; // intraday: the server returns the one or two dates the window touches
    case "7d":
      return 7;
    case "30d":
      return 30;
    case "90d":
      return 90;
    case "12m":
    case "365d":
      // The summary returns daily rows for 12m too, so gaps are filled the
      // same way. Without this, a quiet month was bridged by a straight line
      // as if traffic had continued.
      return 365;
    default:
      return 0;
  }
}

/** Today's calendar date ("yyyy-MM-dd") in `timeZone`, or in the browser's zone. */
function todayKey(timeZone?: string): string {
  const now = new Date();
  if (timeZone) {
    try {
      const parts = new Intl.DateTimeFormat("en-US", {
        timeZone, year: "numeric", month: "2-digit", day: "2-digit",
      }).formatToParts(now);
      const get = (t: string) => parts.find((p) => p.type === t)?.value ?? "";
      const key = `${get("year")}-${get("month")}-${get("day")}`;
      if (DATE_ONLY.test(key)) return key;
    } catch {
      /* unknown zone name: fall back to the browser's zone */
    }
  }
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`;
}

/**
 * Fills every day in the range with a real value or a genuine zero. The backend
 * only returns days that had clicks, so a low-traffic link yields 1–2 sparse
 * points and the line can't render. Filling the gaps (these days truly had 0
 * clicks, not fabricated data) makes the chart read as a clean, full line.
 */
function densify(data: ClickPoint[], range: string, timeZone?: string): ClickPoint[] {
  const days = rangeToDays(range);
  if (days === 0 || data.length === 0) return data;

  const lookup = new Map<string, ClickPoint>();
  for (const d of data) {
    lookup.set(d.date.slice(0, 10), d);
  }

  // Keys are built by date arithmetic from "today" in the same zone the server
  // bucketed in. Local midnight passed through toISOString() would give the UTC
  // date, the previous day everywhere east of UTC: the series would be labelled
  // a day early and today's clicks would drop off the chart while the KPI cards
  // counted them.
  const [y, m, dd] = todayKey(timeZone).split("-").map(Number);
  const base = Date.UTC(y, m - 1, dd);
  const out: ClickPoint[] = [];
  for (let i = days - 1; i >= 0; i--) {
    const key = new Date(base - i * 86_400_000).toISOString().slice(0, 10);
    const hit = lookup.get(key);
    out.push({
      date: key,
      clicks: hit?.clicks ?? 0,
      unique: hit?.unique ?? 0,
      bots: hit?.bots,
      prev: hit?.prev,
    });
  }
  return out;
}

/**
 * Hero click-volume chart. Two overlapping area series (total + unique) with
 * optional dashed bot/prev lines. Custom tooltip from ChartTooltip.
 *
 * Matches the spec in section 3: gradient fills, hidden axis lines, mono
 * tick labels, smooth monotone curves, no dots except on hover.
 */
export function ClickVolumeChart({
  data,
  range,
  showUnique = true,
  showBots,
  showPrev,
  markers,
  height = 240,
  primaryLabel = "Clicks",
  uniqueLabel = "Unique",
  emptyHint = "Clicks will plot here as visitors arrive.",
  className,
  timeZone,
}: ClickVolumeChartProps) {
  // Fill gaps so low-traffic links still render a continuous line.
  const series = useMemo(() => densify(data, range, timeZone), [data, range, timeZone]);

  const yDomain = useMemo<[number | "auto", number | "auto"]>(() => {
    if (!series.length) return [0, 10];
    const max = Math.max(
      ...series.map((d) =>
        Math.max(d.clicks ?? 0, d.unique ?? 0, d.bots ?? 0, d.prev ?? 0),
      ),
    );
    // Keep a tiny series readable: small fixed headroom for <=4 clicks.
    if (max === 0) return [0, 10];
    if (max <= 4) return [0, 5];
    // "auto" lets recharts round the top to a nice tick. A fixed max*1.12
    // produced an odd top gridline (0 / 30 / 60 / 112).
    return [0, "auto"];
  }, [series]);

  // Text alternative for screen readers: the chart itself is not readable.
  const summary = useMemo(() => {
    const total = series.reduce((s, d) => s + (d.clicks ?? 0), 0);
    const peak = series.reduce<ClickPoint | null>((best, d) => (!best || (d.clicks ?? 0) > (best.clicks ?? 0) ? d : best), null);
    return `${primaryLabel} over time: ${total.toLocaleString()} in total` +
      (peak && (peak.clicks ?? 0) > 0 ? `, highest on ${fmtFullDate(peak.date)} with ${(peak.clicks ?? 0).toLocaleString()}.` : ".");
  }, [series, primaryLabel]);

  const pointsWithClicks = useMemo(
    () => series.filter((d) => (d.clicks ?? 0) > 0 || (d.unique ?? 0) > 0).length,
    [series],
  );
  // When data is sparse, render dots so single points are visible.
  const sparse = pointsWithClicks > 0 && pointsWithClicks <= 5;

  const isEmpty = !series.length || series.every((d) => !d.clicks && !d.unique);

  // Compact empty state: don't reserve full 240px for an empty chart
  if (isEmpty) {
    return (
      <motion.div
        initial={{ opacity: 0 }}
        animate={{ opacity: 1 }}
        transition={{ duration: 0.3 }}
        className={className}
        style={{ height: 140, position: "relative" }}
      >
        <div className="absolute inset-0 flex flex-col items-center justify-center gap-1.5 text-center">
          <span className="flex h-8 w-8 items-center justify-center rounded-full bg-[var(--bg-overlay)] ring-1 ring-[var(--border-subtle)]">
            <span className="h-1.5 w-1.5 rounded-full bg-[var(--text-400)]" />
          </span>
          <p className="text-xs font-medium text-[var(--text-300)]">No traffic in this period</p>
          <p className="max-w-[220px] text-[11px] leading-relaxed text-[var(--text-400)]">
            {emptyHint}
          </p>
        </div>
      </motion.div>
    );
  }

  return (
    <motion.div
      initial={{ opacity: 0 }}
      animate={{ opacity: 1 }}
      transition={{ duration: 0.4 }}
      className={className}
      style={{ height, position: "relative" }}
      role="img"
      aria-label={summary}
    >
      <ResponsiveContainer width="100%" height="100%">
        <AreaChart
          data={series}
          margin={{ top: 8, right: 12, left: -8, bottom: 0 }}
        >
          <defs>
            <linearGradient id="cv-clicks" x1="0" y1="0" x2="0" y2="1">
              <stop
                offset="0%"
                stopColor={"var(--chart-primary)"}
                stopOpacity={0.28}
              />
              <stop
                offset="50%"
                stopColor={"var(--chart-primary)"}
                stopOpacity={0.08}
              />
              <stop
                offset="100%"
                stopColor={"var(--chart-primary)"}
                stopOpacity={0}
              />
            </linearGradient>
            <linearGradient id="cv-unique" x1="0" y1="0" x2="0" y2="1">
              <stop
                offset="0%"
                stopColor={CHART_COLORS.secondary}
                stopOpacity={0.20}
              />
              <stop
                offset="50%"
                stopColor={CHART_COLORS.secondary}
                stopOpacity={0.05}
              />
              <stop
                offset="100%"
                stopColor={CHART_COLORS.secondary}
                stopOpacity={0}
              />
            </linearGradient>
          </defs>

          {/* Theme token. White at 2.5% was invisible on the light card, so
              the chart had no horizontal reference lines at all. */}
          <CartesianGrid
            horizontal
            vertical={false}
            stroke={CHART_COLORS.grid}
            strokeWidth={1}
          />

          <XAxis
            dataKey="date"
            axisLine={false}
            tickLine={false}
            interval="preserveStartEnd"
            minTickGap={24}
            tick={{
              fill: CHART_COLORS.tickText,
              fontSize: 11,
              fontFamily: "var(--font-geist-mono)",
            }}
            tickFormatter={(v) => formatAxisDate(v, range)}
          />

          <YAxis
            axisLine={false}
            tickLine={false}
            width={40}
            domain={yDomain}
            allowDecimals={false}
            tick={{
              fill: CHART_COLORS.tickText,
              fontSize: 11,
              fontFamily: "var(--font-geist-mono)",
            }}
            tickFormatter={(v) => formatCompactNumber(Number(v))}
          />

          <Tooltip
            content={
              <ChartTooltip
                labelFormatter={(label) => fmtFullDate(String(label))}
              />
            }
            cursor={{
              stroke: "rgba(var(--wash-rgb),0.18)",
              strokeWidth: 1,
            }}
            isAnimationActive={false}
          />

          {markers?.map((m) => (
            <ReferenceLine
              key={`${m.date}-${m.label}`}
              x={m.date}
              stroke={m.color ?? CHART_COLORS.warning}
              strokeWidth={1}
              strokeDasharray="2 4"
              label={
                m.label
                  ? {
                      value: m.label,
                      position: "top",
                      fill: m.color ?? CHART_COLORS.warning,
                      fontSize: 10,
                      fontFamily: "var(--font-geist-mono)",
                    }
                  : undefined
              }
            />
          ))}

          {showPrev && (
            <Line
              type="monotone"
              dataKey="prev"
              name="Prev period"
              stroke="rgba(var(--wash-rgb),0.35)"
              strokeWidth={1}
              strokeDasharray="3 3"
              dot={false}
              isAnimationActive={false}
            />
          )}

          <Area
            type="monotone"
            dataKey="clicks"
            name={primaryLabel}
            stroke={"var(--chart-primary)"}
            strokeWidth={2}
            fill="url(#cv-clicks)"
            dot={sparse ? { r: 3, fill: "var(--chart-primary)", stroke: "var(--bg-elevated)", strokeWidth: 1.5 } : false}
            // No violet glow: it was left over from the old palette, under a teal line.
            activeDot={{
              r: 5,
              fill: "var(--chart-primary)",
              stroke: "var(--bg-elevated)",
              strokeWidth: 2.5,
            }}
            animationDuration={700}
            animationEasing="ease-out"
          />

          {showUnique && (
            <Area
              type="monotone"
              dataKey="unique"
              name={uniqueLabel}
              stroke={CHART_COLORS.secondary}
              strokeWidth={1.5}
              fill="url(#cv-unique)"
              dot={sparse ? { r: 2.5, fill: CHART_COLORS.secondary, stroke: "var(--bg-elevated)", strokeWidth: 1.5 } : false}
              activeDot={{
                r: 4,
                fill: CHART_COLORS.secondary,
                stroke: "var(--bg-elevated)",
                strokeWidth: 2,
              }}
              animationDuration={700}
              animationEasing="ease-out"
            />
          )}

          {showBots && (
            <Line
              type="monotone"
              dataKey="bots"
              name="Bots"
              stroke={CHART_COLORS.danger}
              strokeWidth={1}
              strokeDasharray="4 3"
              dot={false}
              isAnimationActive={false}
            />
          )}
        </AreaChart>
      </ResponsiveContainer>
    </motion.div>
  );
}
