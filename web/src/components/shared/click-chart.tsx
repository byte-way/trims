"use client";

import { useMemo } from "react";
import {
  addDays,
  addMonths,
  format,
  parseISO,
  startOfDay,
  startOfMonth,
  subDays,
  subMonths,
} from "date-fns";
import {
  Area,
  CartesianGrid,
  ComposedChart,
  Line,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import { IconChartLine } from "@tabler/icons-react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

interface DataPoint {
  date: string;
  clicks: number;
  unique: number;
}

type ChartPeriod = "7d" | "30d" | "90d" | "12m";

interface ClickChartProps {
  data: DataPoint[];
  period?: ChartPeriod;
  onPeriodChange?: (period: ChartPeriod) => void;
}

const PERIOD_OPTIONS: ChartPeriod[] = ["7d", "30d", "90d", "12m"];

const PERIOD_DAYS: Record<ChartPeriod, number> = {
  "7d": 7,
  "30d": 30,
  "90d": 90,
  "12m": 365,
};

const compactNumberFormatter = new Intl.NumberFormat("en-US", {
  notation: "compact",
  maximumFractionDigits: 1,
});

function formatYAxis(value: number) {
  return compactNumberFormatter.format(value);
}

/**
 * Builds a continuous, gap-free series spanning the whole selected period.
 *
 * The backend only returns days (or months) that had clicks, so a
 * link with a handful of clicks produces 1–2 sparse points and the line can't
 * form: the chart looks empty. Here we fill every bucket in the range with the
 * real value or a genuine zero (these days truly had no clicks; this is not
 * synthetic data). The result always renders as a clean, full-width line.
 */
function useDensifiedData(data: DataPoint[], period: ChartPeriod) {
  return useMemo(() => {
    const lookup = new Map<string, DataPoint>();
    for (const d of data) {
      // Normalize the key to yyyy-MM-dd / yyyy-MM so lookups are stable.
      const key = d.date.length >= 10 ? d.date.slice(0, 10) : d.date.slice(0, 7);
      lookup.set(key, d);
    }

    const out: DataPoint[] = [];
    const isMonthly = period === "12m";

    if (isMonthly) {
      const end = startOfMonth(new Date());
      const start = subMonths(end, 11);
      for (let i = 0; i < 12; i++) {
        const cursor = addMonths(start, i);
        const key = format(cursor, "yyyy-MM");
        // Sum every row in the month: a yyyy-MM bucket, or the daily rows the
        // summary endpoint returns. This took the first matching day only, so
        // each month showed one day's clicks and disagreed with the totals.
        const rows = data.filter((d) => d.date.slice(0, 7) === key);
        out.push({
          date: format(cursor, "yyyy-MM-dd"),
          clicks: rows.reduce((sum, d) => sum + (d.clicks ?? 0), 0),
          unique: rows.reduce((sum, d) => sum + (d.unique ?? 0), 0),
        });
      }
      return out;
    }

    const days = PERIOD_DAYS[period];
    const end = startOfDay(new Date());
    const start = subDays(end, days - 1);
    for (let i = 0; i < days; i++) {
      const cursor = addDays(start, i);
      const key = format(cursor, "yyyy-MM-dd");
      const hit = lookup.get(key);
      out.push({
        date: key,
        clicks: hit?.clicks ?? 0,
        unique: hit?.unique ?? 0,
      });
    }
    return out;
  }, [data, period]);
}

export function ClickChart({ data, period = "30d", onPeriodChange }: ClickChartProps) {
  const series = useDensifiedData(data, period);

  // How many buckets carry clicks. Drives the "sparse" treatment:
  // when there's little data we show dots so single points are visible.
  const pointsWithClicks = useMemo(
    () => series.filter((d) => d.clicks > 0 || d.unique > 0).length,
    [series],
  );
  const totalClicks = useMemo(
    () => series.reduce((sum, d) => sum + d.clicks, 0),
    [series],
  );
  const maxClicks = useMemo(
    () => Math.max(0, ...series.map((d) => d.clicks)),
    [series],
  );

  const isMonthly = period === "12m";
  const isSparse = pointsWithClicks > 0 && pointsWithClicks <= 5;
  const hasAnyData = totalClicks > 0;

  // Keep the y-axis from collapsing to a flat line at the top when counts are
  // tiny: a small headroom makes a single click read nicely.
  const yMax = maxClicks <= 4 ? 5 : "auto";

  // Twelve months always spans two calendar years, so the year is shown.
  const formatDateLabel = (value: string) =>
    format(parseISO(value), isMonthly ? "MMM yy" : "MMM d");
  // Daily unique visitors can't be added up into a monthly unique count (the
  // same person counts once per day), so the 12-month view shows clicks only.
  const showUnique = !isMonthly;

  const PERIOD_NAMES: Record<ChartPeriod, string> = {
    "7d": "Last 7 days",
    "30d": "Last 30 days",
    "90d": "Last 90 days",
    "12m": "Last 12 months",
  };

  const periodTabs = onPeriodChange ? (
    <div className="flex items-center justify-end gap-1" role="group" aria-label="Chart period">
      {PERIOD_OPTIONS.map((option) => (
        <Button
          key={option}
          variant="ghost"
          size="sm"
          aria-pressed={period === option}
          aria-label={PERIOD_NAMES[option]}
          title={PERIOD_NAMES[option]}
          className={cn(
            "h-7 px-2.5 text-xs",
            period === option && "bg-secondary text-foreground",
          )}
          onClick={() => onPeriodChange(option)}
        >
          {option}
        </Button>
      ))}
    </div>
  ) : null;

  return (
    <div className="relative h-full flex flex-col gap-2">
      {periodTabs}

      {/* Clean empty state: no axes/flat-line behind it, so the card reads
          intentionally rather than looking like a broken chart. */}
      {!hasAnyData ? (
        <div className="flex-1 min-h-0 flex flex-col items-center justify-center gap-2 text-center py-8">
          <span className="flex h-11 w-11 items-center justify-center rounded-full bg-[var(--brand-subtle)]">
            <IconChartLine size={18} className="text-[var(--brand)]" />
          </span>
          {/* "No clicks yet" would be wrong for a quiet week on a link with older clicks, and
              "share your links" is wrong on the public share page. */}
          <p className="text-sm font-medium text-[var(--text-200)]">No clicks in this period</p>
          <p className="max-w-[240px] text-xs leading-relaxed text-[var(--text-400)]">
            {onPeriodChange ? "Try a longer range, or check back once clicks come in." : "Clicks will show here as they come in."}
          </p>
        </div>
      ) : (
      <div className="relative flex-1 min-h-0">
        <ResponsiveContainer width="100%" height="100%">
          <ComposedChart data={series} margin={{ top: 8, right: 8, left: 4, bottom: 0 }}>
            <defs>
              {/* Fill follows the series colour, so under a light theme the area matches the line
                  above it. */}
              <linearGradient id="clicksAreaGrad" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor="var(--chart-primary)" stopOpacity={0.20} />
                <stop offset="60%" stopColor="var(--chart-primary)" stopOpacity={0.05} />
                <stop offset="100%" stopColor="var(--chart-primary)" stopOpacity={0} />
              </linearGradient>
              {/* Kept only so the id resolves if anything still references it; the line applies no
                  glow. */}
              <filter id="clicksLineGlow" x="-20%" y="-20%" width="140%" height="140%">
                <feGaussianBlur stdDeviation="3" result="blur" />
                <feMerge>
                  <feMergeNode in="blur" />
                  <feMergeNode in="SourceGraphic" />
                </feMerge>
              </filter>
            </defs>
            {/* Solid hairline gridlines, visible over white, so the plot area has a horizontal
                reference. No dashes: on a dense daily series they add noise without adding
                information. */}
            <CartesianGrid stroke="rgba(var(--wash-rgb),0.07)" vertical={false} />
            <XAxis
              dataKey="date"
              tickFormatter={formatDateLabel}
              // Was #71717A hardcoded. Token, so it follows the theme and picks up
              // the darkened text scale.
              tick={{ fill: "var(--text-300)", fontSize: 11 }}
              axisLine={false}
              tickLine={false}
              minTickGap={isMonthly ? 12 : 24}
              interval="preserveStartEnd"
            />
            <YAxis
              tickFormatter={formatYAxis}
              tick={{ fill: "var(--text-300)", fontSize: 11 }}
              axisLine={false}
              tickLine={false}
              width={40}
              allowDecimals={false}
              domain={[0, yMax]}
            />
            <Tooltip
              formatter={(value: number, name: string) => [
                value.toLocaleString(),
                name === "clicks" ? "Total clicks" : "Unique visitors",
              ]}
              labelFormatter={(label) =>
                format(parseISO(label), isMonthly ? "MMMM yyyy" : "MMM d, yyyy")
              }
              contentStyle={{
                background: "var(--tooltip-bg)",
                border: "1px solid var(--tooltip-border)",
                borderRadius: "10px",
                fontSize: "12px",
                color: "var(--text-100)",
                boxShadow: "var(--tooltip-shadow)",
              }}
              cursor={{ stroke: "rgba(var(--wash-rgb),0.18)", strokeWidth: 1 }}
            />
            {/* type="linear", not "monotone", on both series.
                Monotone fits a smooth spline through the points, and on a single-day
                spike it overshoots into a flat-topped mesa: the chart showed a
                three-day plateau at ~290 where the data is one day at 290 and its
                neighbours near zero. That is not a styling preference, it is the
                chart asserting traffic that never happened. Linear joins the actual
                values. */}
            {/* tooltipType="none": the fill shares dataKey "clicks" with the
                line, so the tooltip listed "Total clicks" twice. */}
            <Area
              type="linear"
              dataKey="clicks"
              fill="url(#clicksAreaGrad)"
              stroke="none"
              activeDot={false}
              tooltipType="none"
              isAnimationActive
              animationDuration={500}
            />
            {/* The primary series uses the chart primary, not hsl(var(--primary)).
                --primary is the brand token, near-black in light mode, which would
                draw the headline metric in body-text ink. Total clicks are teal and
                unique visitors blue. No glow filter: on white it smears the stroke. */}
            <Line
              type="linear"
              dataKey="clicks"
              stroke="var(--chart-primary)"
              strokeWidth={2.25}
              // Markers always on, not only when the series is sparse. A visible
              // point at every reading is what makes a chart feel precise rather
              // than decorative, and it gives the eye something to hit for a
              // tooltip. Small enough not to crowd a 90-day range.
              dot={{ r: isSparse ? 3 : 2, fill: "var(--chart-primary)", strokeWidth: 0 }}
              activeDot={{ r: 4.5, fill: "var(--chart-primary)", strokeWidth: 2, stroke: "var(--bg-elevated)" }}
              isAnimationActive
              animationDuration={600}
            />
            {showUnique && (
              <Line
                type="linear"
                dataKey="unique"
                stroke="var(--chart-secondary)"
                strokeWidth={1.75}
                dot={{ r: isSparse ? 2.5 : 1.75, fill: "var(--chart-secondary)", strokeWidth: 0 }}
                activeDot={{ r: 4, fill: "var(--chart-secondary)", strokeWidth: 2, stroke: "var(--bg-elevated)" }}
                isAnimationActive
                animationDuration={700}
              />
            )}
          </ComposedChart>
        </ResponsiveContainer>
      </div>
      )}

      {/* Legend: anchors the chart visually even with a single data point. Round swatches matched
          to the series, and a readable label tier. */}
      {hasAnyData && (
        <div className="flex items-center gap-4 px-1 text-[12px] font-medium text-[var(--text-300)]">
          <span className="inline-flex items-center gap-1.5">
            <span className="h-2 w-2 rounded-full bg-[var(--chart-primary)]" />
            Total clicks
          </span>
          {showUnique ? (
            <span className="inline-flex items-center gap-1.5">
              <span className="h-2 w-2 rounded-full bg-[var(--chart-secondary)]" />
              Unique visitors
            </span>
          ) : (
            <span className="text-[var(--text-400)] font-normal">Monthly totals</span>
          )}
        </div>
      )}
    </div>
  );
}
