"use client";

import { useMemo } from "react";
import { motion } from "framer-motion";
import {
  IconArrowUpRight,
  IconArrowDownRight,
  IconClock,
  IconMapPin,
  IconRobot,
  IconTrendingUp,
  IconTrendingDown,
  IconUsers,
} from "@tabler/icons-react";
import type { AnalyticsSummary } from "@/lib/api";
import { cn } from "@/lib/utils";

interface InsightPillsProps {
  analytics?: AnalyticsSummary | null;
  topCountry?: string;
  className?: string;
}

interface Insight {
  icon: typeof IconTrendingUp;
  text: string;
  tone: "good" | "warn" | "neutral";
}

/**
 * Auto-generated contextual insight pills. These appear above the chart
 * and give the user immediate meaning from their data: the #1 thing that
 * separates "analytics product" from "admin dashboard."
 */
export function InsightPills({
  analytics,
  topCountry,
  className,
}: InsightPillsProps) {
  const insights = useMemo<Insight[]>(() => {
    if (!analytics) return [];
    const out: Insight[] = [];

    // Trend insight
    const prev = analytics.prevPeriod;
    if (prev && prev.totalClicks > 0) {
      const change =
        ((analytics.totalClicks - prev.totalClicks) / prev.totalClicks) * 100;
      if (Math.abs(change) > 5) {
        out.push({
          icon: change > 0 ? IconTrendingUp : IconTrendingDown,
          text: `Traffic ${change > 0 ? "up" : "down"} ${Math.abs(change).toFixed(0)}% vs previous period`,
          tone: change > 0 ? "good" : "warn",
        });
      }
    }

    // Bot insight
    //
    // Reads the detected share, falling back to the filtered one.
    //
    // botPercentage counts only the bots that were filtered out, which is 0 on a
    // link with filtering off, however many bots it gets. So the pill uses the
    // detected share and says "detected". Filtering is a separate fact, shown in
    // the traffic-quality strip.
    const botPct = analytics.botsDetectedPercentage ?? analytics.botPercentage ?? 0;
    if (botPct > 15) {
      out.push({
        icon: IconRobot,
        text: `${botPct.toFixed(0)}% of clicks came from bots`,
        tone: "warn",
      });
    } else if (
      analytics.humanClicks &&
      analytics.totalClicks > 100 &&
      botPct < 5
    ) {
      out.push({
        icon: IconUsers,
        // The figure only, no grade: a link can be 100% human and still perform
        // badly. The copy also avoids "bots filtered", because this branch only
        // knows how many bots were detected.
        text: `${(100 - botPct).toFixed(0)}% human traffic`,
        tone: "good",
      });
    }

    // Geographic insight
    if (topCountry && analytics.countries?.length > 3) {
      out.push({
        icon: IconMapPin,
        text: `Top traffic from ${topCountry} across ${analytics.countries.length} countries`,
        tone: "neutral",
      });
    }

    // Peak time insight (from hourly distribution)
    if (analytics.hourlyDistribution?.length) {
      const hourTotals = Array.from({ length: 24 }, (_, h) =>
        analytics.hourlyDistribution!.reduce(
          (sum, day) => sum + (day[h] ?? 0),
          0,
        ),
      );
      const peakHour = hourTotals.indexOf(Math.max(...hourTotals));
      if (Math.max(...hourTotals) > 0) {
        const h = peakHour;
        const label =
          h === 0
            ? "12am"
            : h === 12
              ? "12pm"
              : h > 12
                ? `${h - 12}pm`
                : `${h}am`;
        out.push({
          icon: IconClock,
          // The measured hour, not advice: when people clicked is not evidence of
          // when posting works best.
          text: `Busiest hour ${label}`,
          tone: "neutral",
        });
      }
    }

    return out.slice(0, 3);
  }, [analytics, topCountry]);

  if (!insights.length) return null;

  return (
    <div className={cn("flex flex-wrap items-center gap-2", className)}>
      {insights.map((insight, i) => {
        const Icon = insight.icon;
        const toneStyles =
          insight.tone === "good"
            ? "border-[rgba(var(--success-rgb),0.2)] bg-[var(--success-subtle)] text-[var(--success)]"
            : insight.tone === "warn"
              ? "border-[rgba(var(--warning-rgb),0.2)] bg-[var(--warning-subtle)] text-[var(--warning)]"
              : "border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.02)] text-[var(--text-200)]";

        return (
          <motion.div
            key={i}
            initial={{ opacity: 0, y: 6, scale: 0.97 }}
            animate={{ opacity: 1, y: 0, scale: 1 }}
            transition={{
              delay: 0.3 + i * 0.1,
              duration: 0.4,
              ease: [0.16, 1, 0.3, 1],
            }}
            className={cn(
              "inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[12px] font-medium",
              toneStyles,
            )}
          >
            <Icon size={12} className="shrink-0 opacity-80" />
            <span>{insight.text}</span>
          </motion.div>
        );
      })}
    </div>
  );
}
