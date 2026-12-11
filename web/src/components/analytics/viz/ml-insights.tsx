"use client";

import { useMemo } from "react";
import {
  Area,
  AreaChart,
  Line,
  LineChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import { motion } from "framer-motion";
import {
  IconActivity,
  IconAlertTriangle,
  IconArrowDownRight,
  IconArrowUpRight,
  IconBolt,
  IconBrain,
  IconCalendarStats,
  IconChartLine,
  IconClock,
  IconHelpCircle,
  IconHourglass,
  IconMapPin,
  IconMessageCircle2,
  IconMinus,
  IconRobot,
  IconSparkles,
  IconTrendingDown,
  IconTrendingUp,
  IconUsers,
} from "@tabler/icons-react";
import {
  type MLInsightsResponse,
  type MLInsightsPending,
  type MLInsightsFeatures,
  isMLPending,
  type MLTrendBlock,
  type MLAnomalyBlock,
  type MLForecastBlock,
  type MLSegmentRow,
  type MLDecayBlock,
  type MLPatternBlock,
  type MLAudienceBlock,
} from "@/lib/api";
import { CHART_COLORS } from "./tokens";
import { ChartTooltip } from "./chart-tooltip";
import { cn } from "@/lib/utils";

interface MLInsightsProps {
  data?: MLInsightsResponse | Record<string, unknown> | null;
  loading?: boolean;
  /** Daily click history (used to draw the trend / forecast chart). */
  history?: number[];
  /** Match the backend's history start date: used to label x axis. */
  historyStart?: string;
  className?: string;
  /** Leave out the forecast chart (when the page renders ForecastCard next to it). */
  hideForecast?: boolean;
}

const DAYS_FULL = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
const DAYS_SHORT = ["S", "M", "T", "W", "T", "F", "S"];

const formatHour = (h: number) =>
  h === 0 ? "12am" : h === 12 ? "12pm" : h > 12 ? `${h - 12}pm` : `${h}am`;

/**
 * InfoTip: a small "?" that reveals a plain-language explanation on hover.
 * Lets us keep cards clean while still offering a definition for anyone curious.
 */
function InfoTip({ text }: { text: string }) {
  return (
    <span className="group/tip relative inline-flex">
      <IconHelpCircle
        size={12}
        className="cursor-help text-[var(--text-300)] transition-colors hover:text-[var(--text-200)]"
      />
      <span
        role="tooltip"
        className="pointer-events-none absolute bottom-full right-0 z-50 mb-1.5 w-52 rounded-lg border border-[rgba(var(--wash-rgb),0.1)] bg-[var(--bg-overlay)] px-2.5 py-2 text-[12px] font-normal leading-relaxed text-[var(--text-200)] opacity-0 shadow-xl transition-opacity duration-150 group-hover/tip:opacity-100"
      >
        {text}
      </span>
    </span>
  );
}

/**
 * Normalizes the ML data from either the pre-computed GetLatestMLFeatures
 * shape or the fallback computeMLInsights shape into a unified structure.
 */
function normalizeMLData(raw: unknown): MLInsightsFeatures | null {
  if (!raw || typeof raw !== "object") return null;
  const obj = raw as Record<string, unknown>;

  // Check if it's already in the expected shape (has "trend" with "r2" or "growth_rate_pct")
  const trend = obj.trend as Record<string, unknown> | undefined;
  if (trend && ("r2" in trend || "growth_rate_pct" in trend)) {
    // Already in GetLatestMLFeatures shape
    return raw as unknown as MLInsightsFeatures;
  }

  // It's the computeMLInsights fallback shape: normalize it
  const result: MLInsightsFeatures = {};

  // Normalize trend
  if (trend) {
    result.trend = {
      slope: Number(trend.slope ?? 0),
      r2: Number(trend.r_squared ?? trend.r2 ?? 0),
      // NaN, not an invented 0.5, when the payload has no p-value: a made-up
      // value would print "Not significant" about a test that was never run.
      p_value: Number(trend.p_value ?? NaN),
      direction: (trend.direction === "increasing" ? "rising" : trend.direction === "decreasing" ? "falling" : (trend.direction as string) ?? "stable") as "rising" | "falling" | "stable",
      growth_rate_pct: Number(trend.growth_rate_percentage ?? trend.growth_rate_pct ?? 0),
    };
  }

  // Normalize patterns -> pattern
  const patterns = obj.patterns as Record<string, unknown> | undefined;
  const pattern = obj.pattern as Record<string, unknown> | undefined;
  if (patterns || pattern) {
    const p = patterns ?? pattern ?? {};
    const weekdayVsWeekend = (p.weekday_vs_weekend ?? {}) as Record<string, unknown>;
    const dayNames = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];
    const bestDayName = String(p.best_day ?? p.best_day_of_week ?? "");
    const worstDayName = String(p.worst_day ?? p.worst_day_of_week ?? "");
    const bestDayIdx = typeof p.best_day_of_week === "number" ? p.best_day_of_week : dayNames.indexOf(bestDayName);
    const worstDayIdx = typeof p.worst_day_of_week === "number" ? p.worst_day_of_week : dayNames.indexOf(worstDayName);

    // Only a measured pattern is shown. Without a peak hour and a busiest day
    // the card shows its "needs more data" state rather than stating defaults
    // as findings.
    const peakHour = p.peak_hour === null || p.peak_hour === undefined || p.peak_hour === "" ? NaN : Number(p.peak_hour);
    if (Number.isFinite(peakHour) && bestDayIdx >= 0) {
      result.pattern = {
        peak_hour: peakHour,
        best_day_of_week: Number(bestDayIdx),
        // -1 = not measured; no day is marked as the quietest.
        worst_day_of_week: Number(worstDayIdx >= 0 ? worstDayIdx : -1),
        weekend_boost_pct: Number(weekdayVsWeekend.weekend_boost ?? p.weekend_boost_pct ?? 0),
      };
    }
  }

  // Normalize geographic_insights into audience.
  //
  // Each rate is carried through only when the payload contains it. A
  // payload with a geographic block but no audience block (what the computeMLInsights
  // fallback produces) must not yield bot_pct 0 and human_click_pct 100, or the "N%
  // real people" insight below would call the traffic clean when it is not.
  const geo = obj.geographic_insights as Record<string, unknown> | undefined;
  const audience = obj.audience as Record<string, unknown> | undefined;
  if (geo || audience) {
    const a = audience ?? {};
    const measured = (v: unknown): number | null =>
      v === null || v === undefined || v === "" || Number.isNaN(Number(v)) ? null : Number(v);
    result.audience = {
      return_visitor_rate: measured(a.return_visitor_rate),
      dark_social_pct: measured(a.dark_social_pct),
      bot_pct: measured(a.bot_pct),
      human_click_pct: measured(a.human_click_pct),
      geographic_reach: Number(geo?.total_countries ?? a.geographic_reach ?? 0),
      geographic_diversity: String(geo?.geographic_diversity ?? a.geographic_diversity ?? "unknown"),
    };
  }

  // Pass through other fields if they exist in the expected shape
  if (obj.anomaly) result.anomaly = obj.anomaly as MLAnomalyBlock;
  if (obj.forecast) result.forecast = obj.forecast as MLForecastBlock;
  if (obj.segments) result.segments = obj.segments as MLSegmentRow[];
  if (obj.decay) result.decay = obj.decay as MLDecayBlock;
  if (obj.computed_at) result.computed_at = String(obj.computed_at);

  // Only return if we have at least one meaningful block
  const hasData = result.trend || result.pattern || result.audience || result.anomaly || result.forecast || result.segments || result.decay;
  return hasData ? result : null;
}

/**
 * ML insights panel: every block the backend ML job computes (trend, anomaly,
 * forecast, segments, decay, pattern, audience) plus a short summary.
 */
export function MLInsights({
  data,
  loading,
  history,
  className,
  hideForecast = false,
}: MLInsightsProps) {
  if (loading) {
    return (
      <div className={cn("space-y-3", className)}>
        <div className="h-24 rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] animate-pulse" />
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {Array.from({ length: 7 }).map((_, i) => (
            <div
              key={i}
              className="h-44 rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] animate-pulse"
            />
          ))}
        </div>
      </div>
    );
  }

  if (!data) {
    return <MLEmptyState />;
  }

  // Handle the pending state from the per-link ML endpoint
  if (typeof data === "object" && "status" in data && isMLPending(data as MLInsightsResponse)) {
    const pending = data as MLInsightsPending;
    return (
      <PendingState
        message={pending.message}
        currentClicks={pending.current_clicks}
        requiredClicks={pending.required_clicks}
      />
    );
  }

  // Normalize the data (handles both GetLatestMLFeatures and computeMLInsights shapes)
  const features = normalizeMLData(data);

  if (!features) {
    return <MLEmptyState />;
  }

  return (
    <div className={cn("space-y-3", className)}>
      {/* Insight feed: the headline signal for the section */}
      <InsightFeed features={features} />

      {/* Forecast (full-width hero). Hidden where the page already shows the
          forecast card: the two come from different models and showed two
          different 7-day totals on one screen. */}
      {!hideForecast && <ForecastChart forecast={features.forecast} history={history} />}

      {/* Feature cards grid */}
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
        <TrendCard trend={features.trend} />
        <AnomalyCard anomaly={features.anomaly} />
        <DecayCard decay={features.decay} />
        <PatternCard pattern={features.pattern} />
        <SegmentsCard segments={features.segments} />
        <AudienceCard audience={features.audience} />
      </div>

      {features.computed_at && (
        <p className="text-right text-[11px] text-[var(--text-300)]">
          Last updated {new Date(features.computed_at).toLocaleString()} · refreshes hourly
        </p>
      )}
    </div>
  );
}

// Insight feed.
//
// Presented as a stack of message cards. Two rules beyond styling:
//
//   * the list is not truncated, so every finding the model computed is shown.
//   * blocks that have not computed yet (unusual activity, staying power) render
//     as explicit "collecting data" cards instead of vanishing, so an absent
//     finding is distinguishable from a finding of "nothing".

type InsightTone = "good" | "warn" | "bad" | "info";

interface FeedInsight {
  id: string;
  icon: typeof IconBolt;
  tone: InsightTone;
  badge: string;
  title: string;
  detail: string;
  meta: string;
  pending?: boolean;
}

// Blue informational, green positive, amber warning, red critical: taken from the
// shared chart palette so the feed cannot drift from the rest of the dashboard.
const TONE_STYLE: Record<InsightTone, { accent: string; tint: string; edge: string; edgeStrong: string }> = {
  good: { accent: CHART_COLORS.secondary, tint: "rgba(52,211,153,0.06)", edge: "rgba(52,211,153,0.18)", edgeStrong: "rgba(52,211,153,0.42)" },
  warn: { accent: CHART_COLORS.warning, tint: "rgba(251,191,36,0.06)", edge: "rgba(251,191,36,0.18)", edgeStrong: "rgba(251,191,36,0.42)" },
  bad: { accent: CHART_COLORS.danger, tint: "rgba(248,113,113,0.07)", edge: "rgba(248,113,113,0.20)", edgeStrong: "rgba(248,113,113,0.45)" },
  info: { accent: CHART_COLORS.tertiary, tint: "rgba(96,165,250,0.05)", edge: "rgba(96,165,250,0.16)", edgeStrong: "rgba(96,165,250,0.40)" },
};

function InsightFeed({
  features,
}: {
  features: MLInsightsFeatures;
}) {
  const insights = useMemo(() => {
    const out: FeedInsight[] = [];

    if (features.trend) {
      const t = features.trend;
      const sig = t.p_value < 0.05;
      // No p-value in the payload: say nothing about significance.
      const sigKnown = Number.isFinite(t.p_value);
      // Copy rule for every card below:
      //   title  = the measurement, with its number
      //   detail = the qualifier or the method, stated factually
      //   never  = advice, praise, or a conclusion the statistic cannot support
      //
      // The cards do not grade the user's results or recommend actions from a
      // single correlation. They name the method (EWMA, z-score, the decay curve)
      // and lead with the figure.
      if (t.direction === "rising") {
        out.push({
          id: "trend",
          icon: IconTrendingUp,
          tone: "good",
          badge: "Trend",
          title: `Clicks up ${Math.abs(t.growth_rate_pct).toFixed(0)}%`,
          detail: !sigKnown
            ? ""
            : sig
              ? "Significant at p < 0.05."
              : "Not significant at p < 0.05; treat as provisional.",
          meta: "Linear fit over daily clicks",
        });
      } else if (t.direction === "falling") {
        out.push({
          id: "trend",
          icon: IconTrendingDown,
          tone: "bad",
          badge: "Trend",
          title: `Clicks down ${Math.abs(t.growth_rate_pct).toFixed(0)}%`,
          detail: !sigKnown
            ? ""
            : sig
              ? "Significant at p < 0.05."
              : "Not significant at p < 0.05; treat as provisional.",
          meta: "Linear fit over daily clicks",
        });
      } else {
        // A flat trend is a measured result, so it gets a card; nothing at all
        // would read as "no trend was measured".
        out.push({
          id: "trend",
          icon: IconMinus,
          tone: "info",
          badge: "Trend",
          title: "No trend",
          detail: "No significant rise or fall across the window.",
          meta: "Linear fit over daily clicks",
        });
      }
    }

    if (!features.anomaly) {
      out.push({
        id: "anomaly",
        icon: IconAlertTriangle,
        tone: "info",
        badge: "Anomaly",
        title: "Anomaly detection",
        detail: "",
        meta: "Needs a few more days of clicks",
        pending: true,
      });
    } else if (features.anomaly.count > 0) {
      out.push({
        id: "anomaly",
        icon: IconAlertTriangle,
        tone: features.anomaly.latest_score > 3 ? "bad" : "warn",
        badge: "Anomaly",
        title: `${features.anomaly.count} anomalous day${features.anomaly.count === 1 ? "" : "s"}`,
        detail: "Daily clicks outside the expected range.",
        // Naming the method is the difference between a panel that looks
        // instrumented and one that looks like it is guessing.
        meta: "EWMA with z-score threshold",
      });
    } else {
      out.push({
        id: "anomaly",
        icon: IconAlertTriangle,
        tone: "good",
        badge: "Anomaly",
        title: "No anomalies",
        detail: "Every day fell within the expected range.",
        meta: "EWMA with z-score threshold",
      });
    }

    if (features.audience) {
      const a = features.audience;
      // Both branches require a measured value, so the "clean audience" claim never
      // fires when the audience block is absent and nothing is known about the
      // audience.
      if (a.bot_pct !== null && a.bot_pct > 25) {
        out.push({
          id: "bots",
          icon: IconRobot,
          tone: "bad",
          badge: "Quality",
          title: `${a.bot_pct.toFixed(0)}% automated clicks`,
          // Says what the product does with the number, which is useful, instead of
          // telling the reader to "consider extra filtering", which is not.
          detail: "Excluded from unique visitor and conversion counts.",
          meta: "Based on all recorded clicks",
        });
      } else if (
        a.bot_pct !== null &&
        a.bot_pct < 5 &&
        a.human_click_pct !== null &&
        a.human_click_pct > 0
      ) {
        out.push({
          id: "humans",
          icon: IconBolt,
          tone: "good",
          badge: "Quality",
          title: `${a.human_click_pct.toFixed(0)}% human clicks`,
          detail: "Automated share below 5%.",
          meta: "Based on all recorded clicks",
        });
      }
      if (a.dark_social_pct !== null && a.dark_social_pct > 30) {
        out.push({
          id: "dark-social",
          icon: IconMessageCircle2,
          tone: "info",
          badge: "Attribution",
          title: `${a.dark_social_pct.toFixed(0)}% no referrer`,
          detail: "Typically DMs, chat apps and email clients, which strip the referrer.",
          meta: "Bots excluded from both sides of the ratio",
        });
      }
      if (a.geographic_reach > 0) {
        out.push({
          id: "reach",
          icon: IconMapPin,
          tone: "info",
          badge: "Reach",
          title: `${a.geographic_reach} countr${a.geographic_reach === 1 ? "y" : "ies"}`,
          // The count is the finding; the detail says where it comes from.
          detail: "Country resolved locally from a GeoIP database.",
          meta: "Based on all recorded clicks",
        });
      }
    }

    if (features.pattern) {
      out.push({
        id: "pattern",
        icon: IconClock,
        tone: "info",
        badge: "Timing",
        title: `Peak hour ${formatHour(features.pattern.peak_hour)}`,
        // The busiest day, not advice: when clicks arrived is not evidence of when
        // publishing works.
        detail: `Busiest day ${DAYS_FULL[features.pattern.best_day_of_week] ?? "unknown"}.`,
        meta: "Based on hourly click pattern",
      });
    }

    const decayReady =
      features.decay && features.decay.half_life_days > 0 && features.decay.half_life_days < 999;
    if (decayReady) {
      const halfLife = features.decay!.half_life_days;
      out.push({
        id: "decay",
        icon: IconHourglass,
        tone: halfLife < 7 ? "warn" : "info",
        badge: "Retention",
        // The half-life itself is the title.
        title: `Half-life ${halfLife.toFixed(0)} day${halfLife.toFixed(0) === "1" ? "" : "s"}`,
        detail: "Time for clicks to fall to half their peak rate.",
        meta: "Exponential fit to the post-peak curve",
      });
    } else {
      out.push({
        id: "decay",
        icon: IconHourglass,
        tone: "info",
        badge: "Retention",
        title: "Click half-life",
        detail: "",
        meta: "Needs a longer click history",
        pending: true,
      });
    }

    // Not truncated: see the note above this component.
    return out;
  }, [features]);

  if (!insights.length) return null;

  const ready = insights.filter((i) => !i.pending).length;

  return (
    <section
      aria-label="ML insights"
      className="rounded-[12px] border border-[var(--border-subtle)] bg-[var(--bg-base)] p-4"
    >
      {/* Panel header: treated as the page's headline signal, with a count so the
          reader knows how many findings exist before scanning. */}
      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
        <div className="flex items-center gap-2.5">
          <span
            className="flex h-8 w-8 shrink-0 items-center justify-center rounded-[9px]"
            style={{
              background: `${CHART_COLORS.primary}18`,
              boxShadow: `inset 0 0 0 1px ${CHART_COLORS.primary}30`,
            }}
          >
            <IconSparkles size={15} style={{ color: CHART_COLORS.primary }} />
          </span>
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <h3 className="text-[14px] font-semibold tracking-[-0.01em] text-[var(--text-100)]">
                ML Insights
              </h3>
              <span
                className="rounded-full px-2 py-[1px] font-mono text-[11px] font-semibold tabular-nums"
                style={{
                  background: `${CHART_COLORS.primary}16`,
                  color: CHART_COLORS.primary,
                  boxShadow: `inset 0 0 0 1px ${CHART_COLORS.primary}2E`,
                }}
              >
                {insights.length}
              </span>
            </div>
            <p className="text-[11px] text-[var(--text-300)]">
              What the model noticed about this link
            </p>
          </div>
        </div>

        {insights.length > ready && (
          <span className="text-[11px] text-[var(--text-300)]">
            {ready} ready · {insights.length - ready} still collecting
          </span>
        )}
      </div>

      {/* Vertical stack, all cards visible: no tabs, accordion or overflow. */}
      <div className="mt-3.5 flex flex-col gap-[11px]">
        {insights.map((insight, i) => {
          const tone = TONE_STYLE[insight.tone];
          const Icon = insight.icon;
          const accent = insight.pending ? "var(--text-400)" : tone.accent;

          return (
            <article
              key={insight.id}
              className="ml-insight rounded-[12px] border border-l-4 p-3.5"
              style={{
                background: insight.pending ? "var(--bg-elevated)" : tone.tint,
                borderLeftColor: accent,
                // Consumed by .ml-insight / .ml-insight:hover in globals.css so the
                // hover state can deepen the edge without a transform.
                ["--ml-edge" as string]: insight.pending ? "var(--border-subtle)" : tone.edge,
                ["--ml-edge-strong" as string]: insight.pending ? "var(--border-default)" : tone.edgeStrong,
                ["--ml-accent" as string]: accent,
                animationDelay: `${i * 100}ms`,
              }}
            >
              <div className="flex items-start justify-between gap-3">
                <div className="flex min-w-0 items-start gap-2.5">
                  <Icon size={17} stroke={1.7} style={{ color: accent, marginTop: 1, flexShrink: 0 }} />
                  <div className="min-w-0">
                    <h4
                      className={cn(
                        "text-[13.5px] font-semibold leading-snug tracking-[-0.01em]",
                        insight.pending ? "text-[var(--text-200)]" : "text-[var(--text-100)]",
                      )}
                    >
                      {insight.title}
                    </h4>

                    {insight.pending ? (
                      <div className="mt-2 max-w-[280px]">
                        <div className="h-2 w-full animate-pulse rounded-full bg-[var(--bg-overlay)]" />
                        <div className="mt-1.5 h-2 w-2/3 animate-pulse rounded-full bg-[var(--bg-overlay)]" />
                      </div>
                    ) : (
                      <p className="mt-1.5 text-[12px] leading-relaxed text-[var(--text-200)]">
                        {insight.detail}
                      </p>
                    )}
                  </div>
                </div>

                <span
                  className="shrink-0 rounded-full px-2 py-[2px] text-[11px] font-semibold uppercase tracking-[0.08em]"
                  style={{
                    color: accent,
                    background: insight.pending ? "var(--bg-overlay)" : tone.tint,
                    boxShadow: `inset 0 0 0 1px ${insight.pending ? "var(--border-subtle)" : tone.edge}`,
                  }}
                >
                  {insight.pending ? "Collecting" : insight.badge}
                </span>
              </div>

              <p className="mt-2.5 border-t border-[var(--border-subtle)] pt-2 text-[11px] text-[var(--text-300)]">
                {insight.pending ? `Collecting data… ${insight.meta}` : insight.meta}
              </p>
            </article>
          );
        })}
      </div>
    </section>
  );
}

// Forecast chart (hero, full width)

function ForecastChart({
  forecast,
  history,
}: {
  forecast?: MLForecastBlock;
  history?: number[];
}) {
  const chartData = useMemo(() => {
    const out: {
      idx: number;
      label: string;
      historical?: number;
      forecast?: number;
      upper?: number;
      lower?: number;
    }[] = [];

    const tail = history?.slice(-21) ?? [];
    tail.forEach((v, i) => {
      out.push({
        idx: i,
        label: i === tail.length - 1 ? "today" : `-${tail.length - 1 - i}d`,
        historical: v,
      });
    });

    if (forecast?.next_7_days?.length) {
      // Anchor forecast at the last historical point so the line connects
      // smoothly into the prediction.
      const lastHist = tail.length > 0 ? tail[tail.length - 1] : 0;
      out.push({
        idx: tail.length,
        label: "today",
        historical: lastHist,
        forecast: lastHist,
        upper: lastHist,
        lower: lastHist,
      });
      forecast.next_7_days.forEach((v, i) => {
        out.push({
          idx: tail.length + 1 + i,
          label: `+${i + 1}d`,
          forecast: v,
          upper: forecast.upper?.[i] ?? v,
          lower: forecast.lower?.[i] ?? v,
        });
      });
    }
    return out;
  }, [forecast, history]);

  if (!forecast?.next_7_days?.length) {
    return null;
  }

  const conf = Math.round(forecast.confidence * 100);
  const totalPredicted = forecast.next_7_days.reduce((s, n) => s + n, 0);

  return (
    <div className="relative overflow-hidden rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4">
      <div className="flex items-start justify-between">
        <div className="flex items-center gap-2">
          <span
            className="flex h-7 w-7 items-center justify-center rounded-[7px]"
            style={{
              background: `${CHART_COLORS.primary}15`,
              boxShadow: `inset 0 0 0 1px ${CHART_COLORS.primary}25`,
            }}
          >
            <IconChartLine size={13} style={{ color: CHART_COLORS.primary }} />
          </span>
          <div>
            <p className="text-[12px] font-medium text-[var(--text-100)]">
              Next 7 days
            </p>
            <p className="text-[11px] text-[var(--text-300)]">
              How many clicks we expect, based on your recent history
            </p>
          </div>
        </div>
        <div className="flex items-center gap-2">
          <Badge label={`${conf}% sure`} color={CHART_COLORS.primary} />
          <Badge
            label={`~${totalPredicted.toLocaleString()} clicks`}
            color={CHART_COLORS.tick}
          />
        </div>
      </div>

      <div className="mt-3" style={{ height: 200 }}>
        <ResponsiveContainer width="100%" height="100%">
          <AreaChart
            data={chartData}
            margin={{ top: 8, right: 12, left: -8, bottom: 0 }}
          >
            <defs>
              <linearGradient id="ml-fc-band" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor={CHART_COLORS.primary} stopOpacity={0.18} />
                <stop offset="100%" stopColor={CHART_COLORS.primary} stopOpacity={0} />
              </linearGradient>
              <linearGradient id="ml-hist" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor={CHART_COLORS.secondary} stopOpacity={0.16} />
                <stop offset="100%" stopColor={CHART_COLORS.secondary} stopOpacity={0} />
              </linearGradient>
            </defs>
            <XAxis
              dataKey="label"
              axisLine={false}
              tickLine={false}
              interval="preserveStartEnd"
              minTickGap={20}
              tick={{
                fill: CHART_COLORS.tick,
                fontSize: 10,
                fontFamily: "var(--font-geist-mono)",
              }}
            />
            <YAxis
              axisLine={false}
              tickLine={false}
              width={36}
              tick={{
                fill: CHART_COLORS.tick,
                fontSize: 10,
                fontFamily: "var(--font-geist-mono)",
              }}
            />
            <Tooltip
              content={<ChartTooltip />}
              cursor={{ stroke: "rgba(var(--wash-rgb),0.06)", strokeWidth: 1 }}
            />
            {/* Confidence band */}
            <Area
              type="monotone"
              dataKey="upper"
              stroke="none"
              fill="url(#ml-fc-band)"
              fillOpacity={1}
              isAnimationActive={false}
              activeDot={false}
              legendType="none"
              tooltipType="none"
            />
            {/* Masks the band below "lower" with the card colour. */}
            <Area
              type="monotone"
              dataKey="lower"
              stroke="none"
              fill="var(--bg-elevated)"
              fillOpacity={1}
              isAnimationActive={false}
              activeDot={false}
              legendType="none"
              tooltipType="none"
            />
            {/* Historical area */}
            <Area
              type="monotone"
              dataKey="historical"
              name="Historical"
              stroke={CHART_COLORS.secondary}
              strokeWidth={1.5}
              fill="url(#ml-hist)"
              dot={false}
              activeDot={{ r: 4, fill: CHART_COLORS.secondary, stroke: "var(--bg-elevated)", strokeWidth: 2 }}
              animationDuration={600}
            />
            {/* Forecast line (dashed) */}
            <Line
              type="monotone"
              dataKey="forecast"
              name="Forecast"
              stroke={CHART_COLORS.primary}
              strokeWidth={1.5}
              strokeDasharray="4 3"
              dot={false}
              activeDot={{ r: 4, fill: CHART_COLORS.primary, stroke: "var(--bg-elevated)", strokeWidth: 2 }}
              isAnimationActive
              animationDuration={700}
            />
          </AreaChart>
        </ResponsiveContainer>
      </div>

      <div className="mt-2 flex flex-wrap items-center gap-3 text-[11px] text-[var(--text-200)]">
        <LegendItem color={CHART_COLORS.secondary} label="What happened" />
        <LegendItem color={CHART_COLORS.primary} label="What we expect" dashed />
        <LegendItem
          color={CHART_COLORS.primary}
          label="Likely range"
          asBox
        />
      </div>
    </div>
  );
}

function LegendItem({
  color,
  label,
  dashed,
  asBox,
}: {
  color: string;
  label: string;
  dashed?: boolean;
  asBox?: boolean;
}) {
  return (
    <span className="inline-flex items-center gap-1.5">
      <span
        className={cn(
          asBox ? "h-2 w-3 rounded-[2px]" : "h-[5px] w-[16px] rounded-full",
        )}
        style={{
          background: asBox
            ? `linear-gradient(to bottom, ${color}40, ${color}10)`
            : dashed
              ? `repeating-linear-gradient(90deg, ${color} 0 4px, transparent 4px 7px)`
              : color,
        }}
      />
      {label}
    </span>
  );
}

function Badge({ label, color }: { label: string; color: string }) {
  return (
    <span
      className="rounded-full border px-1.5 py-px font-mono text-[11px] font-medium uppercase tracking-wider"
      style={{
        color,
        borderColor: `${color}40`,
        background: `${color}10`,
      }}
    >
      {label}
    </span>
  );
}

// Cards

function MLCard({
  icon: Icon,
  title,
  subtitle,
  accent,
  badge,
  info,
  children,
}: {
  icon: typeof IconBrain;
  title: string;
  subtitle: string;
  accent: string;
  badge?: React.ReactNode;
  info?: string;
  children: React.ReactNode;
}) {
  return (
    <div
      className={cn(
        "relative overflow-hidden rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-4",
        "transition-colors hover:border-[var(--border-default)]",
        "before:pointer-events-none before:absolute before:inset-x-0 before:top-0 before:h-[60px]",
        "before:bg-gradient-to-b before:from-[rgba(var(--wash-rgb),0.02)] before:to-transparent",
      )}
    >
      <div className="relative flex items-start justify-between gap-2">
        <div className="flex items-center gap-2.5 min-w-0">
          <span
            className="flex h-8 w-8 shrink-0 items-center justify-center rounded-[8px]"
            style={{
              background: `${accent}15`,
              boxShadow: `inset 0 0 0 1px ${accent}25`,
            }}
          >
            <Icon size={14} style={{ color: accent }} />
          </span>
          <div className="min-w-0">
            <p className="flex items-center gap-1 text-[12px] font-medium leading-tight text-[var(--text-100)]">
              {title}
              {info && <InfoTip text={info} />}
            </p>
            <p className="text-[11px] leading-tight text-[var(--text-300)]">
              {subtitle}
            </p>
          </div>
        </div>
        {badge}
      </div>
      <div className="relative mt-3.5">{children}</div>
    </div>
  );
}

function TrendCard({ trend }: { trend?: MLTrendBlock }) {
  if (!trend)
    return (
      <MLCard
        icon={IconTrendingUp}
        title="Direction"
        subtitle="Are clicks going up or down?"
        accent={CHART_COLORS.tertiary}
        info="We look at your daily clicks over time to see whether they're trending up, down, or holding steady."
      >
        <NeedMoreData />
      </MLCard>
    );

  const significant = trend.p_value < 0.05;
  const significanceKnown = Number.isFinite(trend.p_value);
  const TrendIcon =
    trend.direction === "rising"
      ? IconTrendingUp
      : trend.direction === "falling"
        ? IconTrendingDown
        : IconMinus;
  const color =
    trend.direction === "rising"
      ? CHART_COLORS.secondary
      : trend.direction === "falling"
        ? CHART_COLORS.danger
        : CHART_COLORS.tick;

  const directionWord =
    trend.direction === "rising" ? "Going up" : trend.direction === "falling" ? "Going down" : "Holding steady";
  const reliability = Math.round(trend.r2 * 100);

  return (
    <MLCard
      icon={TrendIcon}
      title="Direction"
      subtitle="Are clicks going up or down?"
      accent={color}
      info="We look at your daily clicks over time to see whether they're trending up, down, or holding steady, and how confident we are in that pattern."
      badge={
        !significanceKnown ? undefined : significant ? (
          <Badge label="Reliable" color={CHART_COLORS.secondary} />
        ) : (
          <Badge label="Early days" color={CHART_COLORS.tickText} />
        )
      }
    >
      <div className="flex items-baseline gap-2">
        <span
          className="font-mono text-[26px] font-semibold tabular-nums leading-none tracking-[-0.04em]"
          style={{ color }}
        >
          {trend.growth_rate_pct >= 0 ? "+" : ""}
          {trend.growth_rate_pct.toFixed(1)}%
        </span>
        <span className="text-[12px] text-[var(--text-300)]">
          {directionWord}
        </span>
      </div>
      <div className="mt-3 space-y-2">
        <Bar label="How clear this pattern is" value={reliability} accent={color} />
        <p className="text-[11px] leading-relaxed text-[var(--text-300)]">
          {significant
            ? "This trend is steady enough to trust."
            : "We need a bit more history to be sure this is a real trend."}
        </p>
      </div>
    </MLCard>
  );
}

function AnomalyCard({ anomaly }: { anomaly?: MLAnomalyBlock }) {
  if (!anomaly)
    return (
      <MLCard
        icon={IconAlertTriangle}
        title="Unusual activity"
        subtitle="Spikes & drops out of the ordinary"
        accent={CHART_COLORS.warning}
        info="We flag days where clicks were much higher or lower than your usual pattern: handy for spotting a viral moment or a problem."
      >
        <NeedMoreData />
      </MLCard>
    );

  const has = anomaly.count > 0;
  const score = anomaly.latest_score;
  const sev = score > 3 ? "Big" : score > 2 ? "Moderate" : "Minor";
  const sevColor =
    score > 3
      ? CHART_COLORS.danger
      : score > 2
        ? CHART_COLORS.warning
        : CHART_COLORS.secondary;

  if (!has) {
    return (
      <MLCard
        icon={IconAlertTriangle}
        title="Unusual activity"
        subtitle="Spikes & drops out of the ordinary"
        accent={CHART_COLORS.secondary}
        info="We flag days where clicks were much higher or lower than your usual pattern: handy for spotting a viral moment or a problem."
        badge={<Badge label="All normal" color={CHART_COLORS.secondary} />}
      >
        <div className="flex items-center gap-2.5 rounded-[8px] border border-[rgba(var(--wash-rgb),0.05)] bg-[rgba(var(--wash-rgb),0.02)] px-3 py-3">
          <IconBolt size={16} style={{ color: CHART_COLORS.secondary }} />
          <p className="text-[12px] leading-relaxed text-[var(--text-200)]">
            Nothing out of the ordinary. Your clicks are following their normal
            pattern.
          </p>
        </div>
      </MLCard>
    );
  }

  return (
    <MLCard
      icon={IconAlertTriangle}
      title="Unusual activity"
      subtitle="Spikes & drops out of the ordinary"
      accent={CHART_COLORS.danger}
      info="We flag days where clicks were much higher or lower than your usual pattern: handy for spotting a viral moment or a problem."
      badge={
        <Badge label={`${anomaly.count} day${anomaly.count === 1 ? "" : "s"}`} color={CHART_COLORS.danger} />
      }
    >
      <div className="flex items-baseline gap-2">
        <span
          className="font-mono text-[26px] font-semibold tabular-nums leading-none tracking-[-0.04em]"
          style={{ color: sevColor }}
        >
          {anomaly.count}
        </span>
        <span className="text-[12px] text-[var(--text-300)]">
          unusual day{anomaly.count === 1 ? "" : "s"} recently
        </span>
      </div>
      <div className="mt-3">
        <div className="flex items-center justify-between text-[11px] text-[var(--text-300)]">
          <span>How unusual the latest one was</span>
          <span className="font-mono uppercase tracking-wider" style={{ color: sevColor }}>
            {sev}
          </span>
        </div>
        <div className="mt-1 h-1 overflow-hidden rounded-full bg-[rgba(var(--wash-rgb),0.05)]">
          <motion.div
            initial={{ width: 0 }}
            animate={{ width: `${Math.min(100, (score / 4) * 100)}%` }}
            transition={{ duration: 0.6 }}
            className="h-full rounded-full"
            style={{ background: sevColor }}
          />
        </div>
      </div>
      {anomaly.dates && anomaly.dates.length > 0 && (
        <div className="mt-3 border-t border-[rgba(var(--wash-rgb),0.04)] pt-2.5">
          <div className="text-[11px] text-[var(--text-300)]">When it happened</div>
          <div className="mt-1 flex flex-wrap gap-1">
            {anomaly.dates.slice(-4).map((d) => (
              <span
                key={d}
                className="inline-flex h-5 items-center rounded-[3px] border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.03)] px-1.5 font-mono text-[11px] tabular-nums text-[var(--text-200)]"
              >
                {new Date(d).toLocaleDateString("en-US", {
                  month: "short",
                  day: "numeric",
                })}
              </span>
            ))}
          </div>
        </div>
      )}
    </MLCard>
  );
}

function DecayCard({ decay }: { decay?: MLDecayBlock }) {
  if (!decay)
    return (
      <MLCard
        icon={IconHourglass}
        title="Staying power"
        subtitle="How long interest lasts"
        accent={CHART_COLORS.warning}
        info="After a link peaks, clicks usually taper off. This shows how quickly interest fades so you know when to re-share."
      >
        <NeedMoreData />
      </MLCard>
    );

  const hl = decay.half_life_days;
  // 0 means "not computed yet", as the insight feed above already treats it.
  // This card showed "∞ Going strong" for the same value, so the panel
  // contradicted itself.
  if (!Number.isFinite(hl) || hl <= 0)
    return (
      <MLCard
        icon={IconHourglass}
        title="Staying power"
        subtitle="How long interest lasts"
        accent={CHART_COLORS.warning}
        info="After a link peaks, clicks usually taper off. This shows how quickly interest fades."
      >
        <NeedMoreData />
      </MLCard>
    );
  const noDecay = hl >= 999;
  const tier = noDecay
    ? { label: "Going strong", color: CHART_COLORS.secondary }
    : hl < 3
      ? { label: "Fades fast", color: CHART_COLORS.danger }
      : hl < 14
        ? { label: "Fades slowly", color: CHART_COLORS.warning }
        : { label: "Long-lasting", color: CHART_COLORS.secondary };

  // Build a synthetic decay curve to visualize the half-life. Cheap to compute
  // on each render, so no memo (which would violate rules-of-hooks after the
  // early return above).
  const curveData = noDecay
    ? Array.from({ length: 30 }, (_, i) => ({ day: i, val: 100 }))
    : Array.from({ length: 30 }, (_, i) => ({
        day: i,
        val: 100 * Math.exp(-decay.decay_rate * i),
      }));

  return (
    <MLCard
      icon={IconHourglass}
      title="Staying power"
      subtitle="How long interest lasts"
      accent={tier.color}
      info="After a link peaks, clicks usually taper off. This shows how quickly interest fades so you know when to re-share."
      badge={<Badge label={tier.label} color={tier.color} />}
    >
      <div className="flex items-baseline gap-2">
        <span
          className="font-mono text-[26px] font-semibold tabular-nums leading-none tracking-[-0.04em]"
          style={{ color: tier.color }}
        >
          {noDecay ? "∞" : `${hl.toFixed(0)}d`}
        </span>
        <span className="text-[12px] text-[var(--text-300)]">
          {noDecay ? "still going strong" : "for clicks to halve"}
        </span>
      </div>

      <div className="mt-3 h-12">
        <ResponsiveContainer width="100%" height="100%">
          <LineChart data={curveData}>
            <Line
              type="monotone"
              dataKey="val"
              stroke={tier.color}
              strokeWidth={1.5}
              dot={false}
              isAnimationActive
              animationDuration={500}
            />
            <YAxis hide domain={[0, 100]} />
          </LineChart>
        </ResponsiveContainer>
      </div>

      <p className="mt-1 border-t border-[rgba(var(--wash-rgb),0.04)] pt-2 text-[11px] leading-relaxed text-[var(--text-300)]">
        {/* Describes the measurement, without advice (the copy rule above). */}
        {noDecay
          ? "Clicks have not started to fall off."
          : hl < 7
            ? "Clicks fall off quickly after the peak."
            : "Clicks hold for a while before falling off."}
      </p>
    </MLCard>
  );
}

function PatternCard({ pattern }: { pattern?: MLPatternBlock }) {
  if (!pattern)
    return (
      <MLCard
        icon={IconActivity}
        title="Best time to share"
        subtitle="When your visitors click most"
        accent={CHART_COLORS.warning}
        info="Based on when people actually click, this is the hour and day that tend to get the most engagement."
      >
        <NeedMoreData />
      </MLCard>
    );

  return (
    <MLCard
      icon={IconActivity}
      title="Best time to share"
      subtitle="When your visitors click most"
      accent={CHART_COLORS.warning}
      info="Based on when people actually click, this is the hour and day that tend to get the most engagement."
    >
      <div className="grid grid-cols-2 gap-3">
        <div>
          <div className="flex items-center gap-1 text-[11px] text-[var(--text-300)]">
            <IconClock size={10} /> Busiest hour
          </div>
          <div className="mt-0.5 font-mono text-[20px] font-semibold tabular-nums leading-none text-[var(--text-100)]">
            {formatHour(pattern.peak_hour)}
          </div>
        </div>
        <div>
          <div className="flex items-center gap-1 text-[11px] text-[var(--text-300)]">
            <IconCalendarStats size={10} /> Best day
          </div>
          <div className="mt-0.5 font-mono text-[20px] font-semibold tabular-nums leading-none text-[var(--text-100)]">
            {DAYS_FULL[pattern.best_day_of_week] ?? "—"}
          </div>
        </div>
      </div>

      {/* Day-of-week strip. Only the busiest and quietest days are measured here, so only those are
          marked; bars for the other days would read as a real weekday distribution. */}
      <div className="mt-3 flex gap-1" role="list" aria-label="Busiest and quietest day of the week">
        {DAYS_SHORT.map((d, i) => {
          const isBest = i === pattern.best_day_of_week;
          const isWorst = i === pattern.worst_day_of_week;
          return (
            <div
              key={i}
              role="listitem"
              aria-label={`${DAYS_FULL[i]}${isBest ? ", busiest" : isWorst ? ", quietest" : ""}`}
              className={cn(
                "flex h-6 flex-1 items-center justify-center rounded-[4px] border font-mono text-[11px]",
                isBest
                  ? "border-transparent bg-[var(--chart-secondary-dim)] font-semibold text-[var(--text-100)]"
                  : isWorst
                    ? "border-dashed border-[var(--border-default)] text-[var(--text-300)]"
                    : "border-[var(--border-subtle)] text-[var(--text-300)]",
              )}
            >
              {d}
            </div>
          );
        })}
      </div>
      {pattern.worst_day_of_week >= 0 && (
        <p className="mt-1 text-[11px] text-[var(--text-300)]">
          Quietest day: {DAYS_FULL[pattern.worst_day_of_week]}
        </p>
      )}

      {pattern.weekend_boost_pct !== 0 && (
        <div className="mt-3 flex items-center justify-between border-t border-[rgba(var(--wash-rgb),0.04)] pt-2 text-[12px]">
          <span className="text-[var(--text-300)]">
            {pattern.weekend_boost_pct > 0 ? "Weekends do better" : "Weekdays do better"}
          </span>
          <span
            className={cn(
              "inline-flex items-center gap-0.5 font-mono tabular-nums",
              pattern.weekend_boost_pct > 0
                ? "text-[var(--success)]"
                : "text-[var(--danger)]",
            )}
          >
            {pattern.weekend_boost_pct > 0 ? (
              <IconArrowUpRight size={11} />
            ) : (
              <IconArrowDownRight size={11} />
            )}
            {Math.abs(pattern.weekend_boost_pct).toFixed(0)}%
          </span>
        </div>
      )}
    </MLCard>
  );
}

function SegmentsCard({ segments }: { segments?: MLSegmentRow[] }) {
  if (!segments?.length)
    return (
      <MLCard
        icon={IconUsers}
        title="Types of visitors"
        subtitle="Who's clicking your link"
        accent={CHART_COLORS.tertiary}
        info="We group your visitors by how they behave: regulars who come back, one-time clickers, and likely bots."
      >
        <NeedMoreData />
      </MLCard>
    );

  const labels: Record<string, string> = {
    power_user: "Regulars",
    casual: "One-time visitors",
    bot_risk: "Likely bots",
  };
  const sublabels: Record<string, string> = {
    power_user: "Come back often and click a lot",
    casual: "Clicked once, light engagement",
    bot_risk: "Look automated, not real people",
  };
  const colors: Record<string, string> = {
    power_user: CHART_COLORS.secondary,
    casual: CHART_COLORS.tertiary,
    bot_risk: CHART_COLORS.danger,
  };
  const icons: Record<string, typeof IconUsers> = {
    power_user: IconUsers,
    casual: IconUsers,
    bot_risk: IconRobot,
  };

  const total = segments.reduce((s, x) => s + x.count, 0);

  return (
    <MLCard
      icon={IconUsers}
      title="Types of visitors"
      subtitle={`${total.toLocaleString()} visitors grouped`}
      accent={CHART_COLORS.tertiary}
      info="We group your visitors by how they behave: regulars who come back, one-time clickers, and likely bots."
    >
      <div className="space-y-2">
        {segments.map((s) => {
          const SegIcon = icons[s.label] ?? IconUsers;
          return (
            <div key={s.label}>
              <div className="flex items-center justify-between gap-2 text-[12px]">
                <span className="flex min-w-0 items-center gap-1.5 text-[var(--text-200)]">
                  <SegIcon
                    size={11}
                    style={{ color: colors[s.label] ?? CHART_COLORS.tick }}
                  />
                  <span className="truncate">{labels[s.label] ?? s.label}</span>
                </span>
                <span className="font-mono tabular-nums text-[var(--text-300)]">
                  <span className="text-[var(--text-100)]">{s.count}</span>
                  <span className="mx-1 text-[var(--text-400)]">·</span>
                  {s.pct.toFixed(0)}%
                </span>
              </div>
              <div className="mt-1 h-1.5 overflow-hidden rounded-full bg-[rgba(var(--wash-rgb),0.04)]">
                <motion.div
                  initial={{ width: 0 }}
                  animate={{ width: `${s.pct}%` }}
                  transition={{ duration: 0.6, ease: [0.16, 1, 0.3, 1] }}
                  className="h-full rounded-full"
                  style={{ background: colors[s.label] ?? CHART_COLORS.tick }}
                />
              </div>
              {sublabels[s.label] && (
                <p className="mt-0.5 text-[11px] text-[var(--text-300)]">
                  {sublabels[s.label]}
                </p>
              )}
            </div>
          );
        })}
      </div>
    </MLCard>
  );
}

/** A metric that has not been measured. Not a 0% bar. */
function UnmeasuredRow({ label }: { label: string }) {
  return (
    <div className="flex items-center justify-between text-[12px]">
      <span className="text-[var(--text-300)]">{label}</span>
      <span className="font-mono text-[var(--text-400)]" title="Not measured yet">
        —
      </span>
    </div>
  );
}

function AudienceCard({ audience }: { audience?: MLAudienceBlock }) {
  if (!audience)
    return (
      <MLCard
        icon={IconUsers}
        title="Audience quality"
        subtitle="Real people vs. bots & reach"
        accent={CHART_COLORS.secondary}
        info="A quick health check of your traffic: how many are real people, how many come back, and how far your link travels."
      >
        <NeedMoreData />
      </MLCard>
    );

  const reachLabel =
    audience.geographic_reach > 10 ? "Wide reach" : audience.geographic_reach > 3 ? "Growing" : "Local";

  return (
    <MLCard
      icon={IconUsers}
      title="Audience quality"
      subtitle="Real people vs. bots & reach"
      accent={CHART_COLORS.secondary}
      info="A quick health check of your traffic: how many are real people, how many come back, and how far your link travels."
      badge={
        audience.geographic_reach > 0 ? (
          <Badge label={reachLabel} color={CHART_COLORS.tertiary} />
        ) : null
      }
    >
      {/* An unmeasured rate renders as an em dash, never as 0% or 100%. */}
      {audience.return_visitor_rate !== null ? (
        <Bar
          label="Visitors who came back"
          value={audience.return_visitor_rate}
          accent={CHART_COLORS.secondary}
        />
      ) : (
        <UnmeasuredRow label="Visitors who came back" />
      )}
      <div className="mt-2.5">
        {audience.human_click_pct !== null ? (
          <Bar
            label="Real people (not bots)"
            value={audience.human_click_pct}
            accent={CHART_COLORS.tertiary}
          />
        ) : (
          <UnmeasuredRow label="Real people (not bots)" />
        )}
      </div>
      <div className="mt-3 grid grid-cols-3 gap-2 border-t border-[rgba(var(--wash-rgb),0.04)] pt-2.5 text-center">
        <Mini
          label="Bots"
          value={audience.bot_pct !== null ? `${audience.bot_pct.toFixed(0)}%` : "—"}
          color={
            audience.bot_pct === null
              ? undefined
              : audience.bot_pct > 25
                ? CHART_COLORS.danger
                : audience.bot_pct > 10
                  ? CHART_COLORS.warning
                  : CHART_COLORS.secondary
          }
          icon={<IconRobot size={9} />}
        />
        <Mini
          label="Privately shared"
          value={audience.dark_social_pct !== null ? `${audience.dark_social_pct.toFixed(0)}%` : "—"}
          icon={<IconMessageCircle2 size={9} />}
        />
        <Mini
          label="Countries"
          value={`${audience.geographic_reach}`}
          icon={<IconMapPin size={9} />}
        />
      </div>
    </MLCard>
  );
}

function Bar({
  label,
  value,
  accent,
}: {
  label: string;
  value: number;
  accent: string;
}) {
  const clamped = Math.max(0, Math.min(100, value));
  return (
    <div>
      <div className="flex items-center justify-between text-[11px]">
        <span className="text-[var(--text-300)]">{label}</span>
        <span className="font-mono tabular-nums text-[var(--text-100)]">
          {clamped.toFixed(1)}%
        </span>
      </div>
      <div className="mt-1 h-1 overflow-hidden rounded-full bg-[rgba(var(--wash-rgb),0.05)]">
        <motion.div
          initial={{ width: 0 }}
          animate={{ width: `${clamped}%` }}
          transition={{ duration: 0.6, ease: [0.16, 1, 0.3, 1] }}
          className="h-full rounded-full"
          style={{ background: accent }}
        />
      </div>
    </div>
  );
}

function Mini({
  label,
  value,
  color,
  icon,
}: {
  label: string;
  value: string;
  color?: string;
  icon?: React.ReactNode;
}) {
  return (
    <div>
      <div
        className="font-mono text-[14px] font-semibold tabular-nums leading-none text-[var(--text-100)]"
        style={color ? { color } : undefined}
      >
        {value}
      </div>
      <div className="mt-0.5 inline-flex items-center justify-center gap-0.5 font-mono text-[11px] uppercase tracking-wider text-[var(--text-300)]">
        {icon}
        {label}
      </div>
    </div>
  );
}

// Empty / pending states

/** Friendly inline placeholder shown inside a card when its metric isn't ready. */
function NeedMoreData() {
  return (
    <div className="flex items-center gap-2.5 rounded-[8px] border border-dashed border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.015)] px-3 py-3">
      <IconHourglass size={14} className="shrink-0 text-[var(--text-300)]" />
      <p className="text-[12px] leading-relaxed text-[var(--text-300)]">
        We need a few more clicks before we can show this. Check back soon.
      </p>
    </div>
  );
}

function MLEmptyState() {
  return (
    <div className="flex flex-col items-center justify-center rounded-[10px] border border-dashed border-[var(--border-subtle)] bg-[var(--bg-elevated)] py-12 text-center">
      <span
        className="flex h-11 w-11 items-center justify-center rounded-[12px]"
        style={{
          background: `${CHART_COLORS.primary}12`,
          boxShadow: `inset 0 0 0 1px ${CHART_COLORS.primary}25`,
        }}
      >
        <IconSparkles size={20} style={{ color: CHART_COLORS.primary }} />
      </span>
      <p className="mt-3 text-[13px] font-medium text-[var(--text-100)]">
        Insights are on the way
      </p>
      <p className="mt-1 max-w-sm text-[12px] leading-relaxed text-[var(--text-300)]">
        Once your link gets a handful of real clicks, we&apos;ll start spotting
        trends, your best times to post, and what kind of visitors you&apos;re
        attracting. The more clicks, the sharper the insights.
      </p>
    </div>
  );
}

function PendingState({
  message,
  currentClicks,
  requiredClicks,
}: {
  message: string;
  currentClicks?: number;
  requiredClicks?: number;
}) {
  const hasProgress =
    currentClicks !== undefined &&
    requiredClicks !== undefined &&
    requiredClicks > 0;
  const pct = hasProgress
    ? Math.min(100, ((currentClicks ?? 0) / (requiredClicks ?? 1)) * 100)
    : 0;
  const remaining =
    hasProgress && requiredClicks !== undefined && currentClicks !== undefined
      ? Math.max(0, requiredClicks - currentClicks)
      : 0;
  return (
    <div className="flex items-start gap-3 rounded-[10px] border border-amber-500/20 bg-amber-500/[0.05] p-4">
      <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-[8px] bg-amber-500/10 ring-1 ring-amber-500/20">
        <IconSparkles size={15} className="text-[var(--warning)]" />
      </span>
      <div className="flex-1">
        <p className="text-[12px] font-medium text-[var(--warning)]">
          Gathering data
        </p>
        <p className="mt-0.5 text-[12px] leading-relaxed text-[var(--warning)]/70">
          {hasProgress && remaining > 0
            ? `Just ${remaining} more click${remaining === 1 ? "" : "s"} and your insights will appear here.`
            : message || "Your insights will appear here once this link gets a few more clicks."}
        </p>
        {hasProgress && (
          <div className="mt-3">
            <div className="h-1.5 overflow-hidden rounded-full bg-amber-500/15">
              <motion.div
                initial={{ width: 0 }}
                animate={{ width: `${pct}%` }}
                transition={{ duration: 0.6 }}
                className="h-full rounded-full bg-amber-400"
              />
            </div>
            <div className="mt-1.5 flex justify-between font-mono text-[11px] tabular-nums text-[var(--warning)]/70">
              <span>{currentClicks} clicks so far</span>
              <span>{requiredClicks} needed</span>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
