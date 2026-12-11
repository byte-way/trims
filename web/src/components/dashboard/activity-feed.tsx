"use client";

import { cn } from "@/lib/utils";
import { motion } from "framer-motion";
import { formatDistanceToNow } from "date-fns";
import { IconClick, IconLink, IconShield, IconTrash, IconUserPlus } from "@tabler/icons-react";

interface ActivityItem {
  id: string;
  type: "click" | "link_created" | "member_joined" | "link_deleted" | "password_set";
  label: string;
  detail?: string;
  time: string;
}

const ACTIVITY_ICONS: Record<string, { icon: any; color: string }> = {
  click: { icon: IconClick, color: "text-[var(--text-100)] bg-[rgba(255,255,255,0.04)]" },
  link_created: { icon: IconLink, color: "text-[#A78BFA] bg-[var(--brand-subtle)]" },
  member_joined: { icon: IconUserPlus, color: "text-[#A78BFA] bg-[var(--brand-subtle)]" },
  link_deleted: { icon: IconTrash, color: "text-[#EF4444] bg-[rgba(239,68,68,0.1)]" },
  password_set: { icon: IconShield, color: "text-[#F59E0B] bg-[rgba(245,158,11,0.1)]" },
};

interface ActivityFeedProps {
  items?: ActivityItem[];
  loading?: boolean;
  /** The request failed and there is nothing to show. */
  error?: boolean;
  retrying?: boolean;
  onRetry?: () => void;
}

export function ActivityFeed({ items, loading, error, retrying, onRetry }: ActivityFeedProps) {
  const displayItems = items || [];

  // The header said "Live" with a pulsing dot, but the list is fetched once and
  // refreshed at most every 30 seconds when the page is revisited.
  return (
    <div className="bg-[rgba(var(--bg-elevated-rgb),0.6)] border border-[var(--border-subtle)] rounded-[var(--r-lg)]">
      <div className="flex items-center justify-between px-4 py-3 border-b border-[var(--border-subtle)]">
        <div>
          <h3 className="text-sm font-semibold text-[var(--text-100)]">Recent activity</h3>
          <p className="text-[12px] text-[var(--text-300)] mt-0.5">Latest link events in this workspace</p>
        </div>
      </div>
      <div className="px-[16px]">
        {error ? (
          // A failed request read "No recent activity".
          <div role="alert" className="flex flex-col items-center justify-center py-8 text-center">
            <p className="text-[12px] text-[var(--text-200)]">Couldn&apos;t load recent activity.</p>
            {onRetry && (
              <button
                type="button"
                onClick={onRetry}
                disabled={retrying}
                className="focus-ring mt-2 rounded-md border border-[var(--border-default)] px-2.5 py-1 text-[12px] font-medium text-[var(--text-100)] hover:bg-[var(--bg-overlay)] disabled:opacity-50"
              >
                {retrying ? "Retrying…" : "Try again"}
              </button>
            )}
          </div>
        ) : loading ? (
          Array.from({ length: 4 }).map((_, i) => (
            <div key={i} className="flex items-center gap-3 py-2.5 border-t border-[var(--border-subtle)] first:border-0">
              <div className="h-6 w-6 rounded-[var(--r-md)] bg-[var(--bg-overlay)] shimmer" />
              <div className="flex-1 space-y-1">
                <div className="h-2.5 w-40 rounded bg-[var(--bg-overlay)] shimmer" />
                <div className="h-2 w-20 rounded bg-[var(--bg-overlay)] shimmer" />
              </div>
            </div>
          ))
        ) : displayItems.length > 0 ? (
          displayItems.map((item, i) => {
            const cfg = ACTIVITY_ICONS[item.type] ?? ACTIVITY_ICONS.click;
            const Icon = cfg.icon;
            return (
              <motion.div
                key={item.id}
                initial={{ opacity: 0, y: 6 }}
                animate={{ opacity: 1, y: 0 }}
                transition={{ delay: i * 0.05, duration: 0.3, ease: [0.16, 1, 0.3, 1] }}
                className="flex items-center gap-2.5 py-2.5 border-t border-[var(--border-subtle)] first:border-0"
              >
                <div className={cn("flex h-6 w-6 items-center justify-center rounded-[var(--r-md)] shrink-0", cfg.color)}>
                  <Icon size={12} stroke={1.5} />
                </div>
                <div className="flex-1 min-w-0">
                  <p className="text-[12px] font-medium text-[var(--text-100)] truncate">{item.label}</p>
                  {item.detail && (
                    <p className="text-[11px] text-[var(--text-400)] truncate">{item.detail}</p>
                  )}
                </div>
                <span className="text-[11px] font-mono text-[var(--text-400)] shrink-0">
                  {Number.isFinite(new Date(item.time).getTime())
                    ? formatDistanceToNow(new Date(item.time), { addSuffix: true })
                    : ""}
                </span>
              </motion.div>
            );
          })
        ) : (
          <div className="flex flex-col items-center justify-center py-8 text-center">
            <p className="text-[12px] text-[var(--text-300)]">No recent activity</p>
          </div>
        )}
      </div>
    </div>
  );
}
