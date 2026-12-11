"use client";

import { motion, AnimatePresence } from "framer-motion";
import { formatDistanceToNow } from "date-fns";
import {
  IconActivity,
  IconAlertTriangle,
  IconBolt,
  IconCheck,
  IconRobot,
  IconTrendingDown,
  IconTrophy,
} from "@tabler/icons-react";
import { CHART_COLORS } from "./tokens";
import { InsightError } from "./insight-error";
import type { ClickAlert } from "@/lib/api";
import { cn } from "@/lib/utils";

interface AlertsPanelProps {
  alerts?: ClickAlert[];
  loading?: boolean;
  /** The request failed; shown instead of "No alerts". */
  error?: boolean;
  onRetry?: () => void;
  retrying?: boolean;
  onMarkRead?: (id: string) => void;
  className?: string;
}

interface AlertMeta {
  icon: typeof IconBolt;
  label: string;
  color: string;
}

const ALERT_META: Record<string, AlertMeta> = {
  spike: {
    icon: IconBolt,
    label: "Traffic spike",
    color: CHART_COLORS.warning,
  },
  decay: {
    icon: IconTrendingDown,
    label: "Decay detected",
    color: CHART_COLORS.danger,
  },
  bot_surge: {
    icon: IconRobot,
    label: "Bot surge",
    color: CHART_COLORS.danger,
  },
  milestone: {
    icon: IconTrophy,
    label: "Milestone reached",
    color: CHART_COLORS.secondary,
  },
};

const SEVERITY_COLORS: Record<string, string> = {
  low: CHART_COLORS.tick,
  medium: CHART_COLORS.warning,
  high: CHART_COLORS.danger,
  critical: CHART_COLORS.danger,
};

// Text colours for the severity chip. The tick grey and #D97706 are 2.6:1 and
// 3.2:1 on the light theme, too faint for 11px text.
const SEVERITY_TEXT: Record<string, string> = {
  low: "var(--text-300)",
  medium: "var(--warning)",
  high: "var(--danger)",
  critical: "var(--danger)",
};

/**
 * Click alerts feed: shows spike/decay/bot/milestone events emitted by the
 * MLJob. Unread alerts get a violet accent and a "mark read" affordance.
 */
export function AlertsPanel({
  alerts,
  loading,
  error,
  onRetry,
  retrying,
  onMarkRead,
  className,
}: AlertsPanelProps) {
  if (loading) {
    return (
      <div className={cn("space-y-2", className)}>
        {Array.from({ length: 3 }).map((_, i) => (
          <div
            key={i}
            className="h-14 rounded-[8px] bg-[rgba(var(--wash-rgb),0.025)] animate-pulse"
          />
        ))}
      </div>
    );
  }

  if (error && !alerts) {
    return <InsightError bare what="alerts" onRetry={onRetry} retrying={retrying} className={className} />;
  }

  if (!alerts || alerts.length === 0) {
    return (
      <div className={cn("py-10 text-center", className)}>
        <div className="mx-auto mb-3 flex h-9 w-9 items-center justify-center rounded-full border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.02)]">
          <IconActivity size={14} className="text-[var(--text-300)]" />
        </div>
        <p className="text-[12px] text-[var(--text-200)]">No alerts</p>
        <p className="mt-1 text-[12px] text-[var(--text-300)]">
          Spikes, decay, bot surges, and milestones will appear here
        </p>
      </div>
    );
  }

  return (
    <div className={cn("space-y-1.5", className)}>
      <AnimatePresence initial={false}>
        {alerts.map((alert, i) => {
          const meta = ALERT_META[alert.alert_type] ?? {
            icon: IconAlertTriangle,
            label: alert.alert_type,
            color: CHART_COLORS.tick,
          };
          const Icon = meta.icon;
          const sevColor = alert.severity
            ? SEVERITY_COLORS[alert.severity] ?? meta.color
            : meta.color;
          const isUnread = !alert.is_read;

          return (
            <motion.div
              key={alert.id}
              layout
              initial={{ opacity: 0, x: -8 }}
              animate={{ opacity: 1, x: 0 }}
              exit={{ opacity: 0, x: 8 }}
              transition={{
                delay: Math.min(i * 0.03, 0.15),
                duration: 0.25,
              }}
              className={cn(
                "group flex items-start gap-3 rounded-[8px] border px-3 py-2.5 transition-colors",
                isUnread
                  ? "border-violet-500/20 bg-violet-500/[0.03] hover:bg-violet-500/[0.05]"
                  : "border-[var(--border-subtle)] bg-transparent hover:bg-[rgba(var(--wash-rgb),0.02)]",
              )}
            >
              {/* Icon */}
              <span
                className="flex h-7 w-7 shrink-0 items-center justify-center rounded-[7px]"
                style={{
                  background: `${meta.color}15`,
                  boxShadow: `inset 0 0 0 1px ${meta.color}25`,
                }}
              >
                <Icon size={13} style={{ color: meta.color }} />
              </span>

              {/* Body */}
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-2">
                  <p className="text-[12px] font-medium leading-tight text-[var(--text-100)]">
                    {meta.label}
                  </p>
                  {alert.severity && (
                    <span
                      className="rounded-[3px] border px-1 py-px font-mono text-[11px] font-medium uppercase tracking-wider"
                      style={{
                        color: SEVERITY_TEXT[alert.severity] ?? "var(--text-200)",
                        borderColor: `${sevColor}40`,
                        background: `${sevColor}10`,
                      }}
                    >
                      {alert.severity}
                    </span>
                  )}
                  {isUnread && (
                    <>
                      <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-violet-400" aria-hidden="true" />
                      <span className="sr-only">Unread</span>
                    </>
                  )}
                </div>
                <p className="mt-0.5 truncate text-[12px] text-[var(--text-200)]">
                  {alert.message}
                </p>
                <p className="mt-1 font-mono text-[11px] tabular-nums text-[var(--text-300)]">
                  {formatDistanceToNow(new Date(alert.created_at), {
                    addSuffix: true,
                  })}
                </p>
              </div>

              {/* Mark-read button: visible without hover, so it stays in the tab order and on touch
                  screens. */}
              {isUnread && onMarkRead && (
                <button
                  type="button"
                  onClick={() => onMarkRead(alert.id)}
                  className="focus-ring inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-[5px] text-[var(--text-300)] transition hover:bg-[rgba(var(--wash-rgb),0.05)] hover:text-[var(--text-100)] md:opacity-0 md:group-hover:opacity-100 md:group-focus-within:opacity-100 [@media(hover:none)]:opacity-100"
                  aria-label={`Mark "${meta.label}" as read`}
                >
                  <IconCheck size={11} />
                </button>
              )}
            </motion.div>
          );
        })}
      </AnimatePresence>
    </div>
  );
}
