/**
 * RealtimeStrip: Horizontal live event ticker
 *
 * Connects via useRealtime hook and shows the last 8 events in a
 * horizontal sliding queue. New events slide in from the right,
 * old ones fade out to the left.
 *
 * - Pulsing green dot when connected
 * - Gray dot when reconnecting / disconnected
 */

'use client';

import { useMemo } from 'react';
import { cn } from '@/lib/utils';
import { motion, AnimatePresence } from 'framer-motion';
import { IconBolt, IconClick, IconDeviceDesktop, IconDeviceMobile, IconDeviceTablet, IconTrendingUp, IconUsers, IconWorld } from "@tabler/icons-react";
import { useRealtime } from '@/lib/hooks/useRealtime';
import type { RealtimeEvent, ClickEvent, SpikeEvent, CampaignUpdateEvent, ActiveCountEvent } from '@/lib/types/realtime';
import { clickKey, clickLabel } from '@/lib/types/realtime';

function clickTime(iso: string): string {
  const d = new Date(iso);
  if (!Number.isFinite(d.getTime())) return '';
  return d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit' });
}

function eventKey(event: RealtimeEvent, i: number): string {
  switch (event.type) {
    case 'click':
      return `click-${clickKey(event)}`;
    case 'campaign_update':
      return `campaign-${event.campaign_id}-${event.total_clicks}`;
    case 'spike':
      return `spike-${event.link_id}-${event.current_rate}-${i}`;
    case 'active_count':
      return `active-${event.count}-${i}`;
    default:
      return `event-${i}`;
  }
}

// Country flag emoji helper
function countryFlag(code: string): string {
  if (!code || code.length !== 2) return '';
  const upper = code.toUpperCase();
  const codePoints = Array.from(upper).map(
    (c) => 0x1f1e6 + c.charCodeAt(0) - 65
  );
  return String.fromCodePoint(...codePoints);
}

// Device icon mapping
function DeviceIcon({ device, className }: { device: string; className?: string }) {
  switch (device) {
    case 'mobile':
      return <IconDeviceMobile size={10} stroke={1.5} className={className} />;
    case 'tablet':
      return <IconDeviceTablet size={10} stroke={1.5} className={className} />;
    default:
      return <IconDeviceDesktop size={10} stroke={1.5} className={className} />;
  }
}

// Individual event card

interface EventCardProps {
  event: RealtimeEvent;
}

function EventCard({ event }: EventCardProps) {
  const content = useMemo(() => {
    switch (event.type) {
      case 'click': {
        const e = event as ClickEvent;
        return {
          icon: <IconClick size={12} stroke={1.5} />,
          iconBg: 'bg-primary/15 text-primary',
          label: `/${clickLabel(e)}`,
          detail: (
            <span className="flex items-center gap-1">
              <span>{countryFlag(e.country ?? '')}</span>
              {e.city && <span>{e.city}</span>}
              <span className="text-muted-foreground/50">·</span>
              <DeviceIcon device={(e.device ?? '').toLowerCase()} className="h-2.5 w-2.5 text-muted-foreground" />
              <span className="text-muted-foreground/50">·</span>
              <span className="tabular-nums">{clickTime(e.timestamp)}</span>
            </span>
          ),
          accent: 'border-primary/20 hover:border-primary/40',
        };
      }
      case 'spike': {
        const e = event as SpikeEvent;
        const multiplier = (e.current_rate / e.avg_rate).toFixed(1);
        return {
          icon: <IconBolt size={12} stroke={1.5} />,
          iconBg: 'bg-amber-500/15 text-[var(--warning)]',
          label: `/${e.alias}`,
          detail: (
            <span className="text-[var(--warning)]">
              ⚡ {multiplier}× spike ({e.current_rate}/min)
            </span>
          ),
          accent: 'border-amber-500/20 hover:border-amber-500/40',
        };
      }
      case 'active_count': {
        const e = event as ActiveCountEvent;
        return {
          icon: <IconUsers size={12} stroke={1.5} />,
          iconBg: 'bg-blue-500/15 text-[var(--accent)]',
          label: `${e.count} active`,
          detail: <span>visitors right now</span>,
          accent: 'border-blue-500/20 hover:border-blue-500/40',
        };
      }
      case 'campaign_update': {
        const e = event as CampaignUpdateEvent;
        return {
          icon: <IconTrendingUp size={12} stroke={1.5} />,
          iconBg: 'bg-violet-500/15 text-[var(--accent)]',
          label: `Campaign`,
          detail: (
            <span>
              {e.total_clicks.toLocaleString()} total clicks
            </span>
          ),
          accent: 'border-violet-500/20 hover:border-violet-500/40',
        };
      }
      default:
        return {
          icon: <IconWorld size={12} stroke={1.5} />,
          iconBg: 'bg-secondary text-muted-foreground',
          label: 'Event',
          detail: null,
          accent: 'border-border',
        };
    }
  }, [event]);

  return (
    <motion.div
      layout
      initial={{ opacity: 0, x: 60, scale: 0.9 }}
      animate={{ opacity: 1, x: 0, scale: 1 }}
      exit={{ opacity: 0, x: -40, scale: 0.9 }}
      transition={{ type: 'spring', stiffness: 400, damping: 30 }}
      className={cn(
        'flex items-center gap-2 px-3 py-1.5 rounded-lg border bg-card/60 backdrop-blur-sm',
        'shrink-0 min-w-[140px] max-w-[200px]',
        'transition-colors duration-200',
        content.accent
      )}
    >
      <div className={cn('flex h-6 w-6 items-center justify-center rounded-md shrink-0', content.iconBg)}>
        {content.icon}
      </div>
      <div className="min-w-0 flex-1">
        <p className="text-[12px] font-semibold truncate leading-tight">{content.label}</p>
        {content.detail && (
          <p className="text-[11px] text-muted-foreground truncate leading-tight mt-0.5">
            {content.detail}
          </p>
        )}
      </div>
    </motion.div>
  );
}

// Connection status dot

function StatusDot({ status }: { status: string }) {
  const isConnected = status === 'connected';
  const isReconnecting = status === 'reconnecting' || status === 'connecting';

  return (
    <div className="flex items-center gap-1.5 shrink-0">
      <div className="relative flex items-center justify-center">
        <div
          className={cn(
            'h-2 w-2 rounded-full transition-colors duration-300',
            isConnected
              ? 'bg-emerald-400'
              : isReconnecting
                ? 'bg-amber-400'
                : 'bg-zinc-500'
          )}
        />
        {isConnected && (
          <div className="absolute inset-0 h-2 w-2 rounded-full bg-emerald-400 animate-ping opacity-40" />
        )}
        {isReconnecting && (
          <div className="absolute inset-0 h-2 w-2 rounded-full bg-amber-400 animate-pulse opacity-60" />
        )}
      </div>
      <span className="text-[11px] font-medium text-muted-foreground uppercase tracking-wider">
        {isConnected ? 'Live' : isReconnecting ? 'Reconnecting' : 'Offline'}
      </span>
    </div>
  );
}

interface RealtimeStripProps {
  workspaceId?: string | null;
  className?: string;
}

export function RealtimeStrip({ workspaceId, className }: RealtimeStripProps) {
  // Only connect when a real workspace ID is available
  const { events, status } = useRealtime(workspaceId ?? null);

  // Show only last 8 events
  const visibleEvents = useMemo(() => events.slice(0, 8), [events]);

  return (
    <div
      className={cn(
        'relative overflow-hidden rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)]',
        className
      )}
    >
      {/* Subtle gradient overlay on edges */}
      <div className="absolute left-0 top-0 bottom-0 w-8 bg-gradient-to-r from-[var(--bg-elevated)] to-transparent z-10 pointer-events-none" />
      <div className="absolute right-0 top-0 bottom-0 w-8 bg-gradient-to-l from-[var(--bg-elevated)] to-transparent z-10 pointer-events-none" />

      <div className="flex items-center gap-3 px-4 py-2">
        {/* Status indicator */}
        <StatusDot status={status} />

        {/* No active-visitor badge: the backend does not emit an active count. */}

        {/* Divider */}
        <div className="h-4 w-px bg-border/50 shrink-0" />

        {/* Scrolling event queue */}
        <div className="flex-1 overflow-hidden">
          <div className="flex items-center gap-2">
            <AnimatePresence mode="popLayout" initial={false}>
              {visibleEvents.length > 0 ? (
                visibleEvents.map((event, i) => (
                  <EventCard
                    key={eventKey(event, i)}
                    event={event}
                  />
                ))
              ) : (
                <motion.p
                  initial={{ opacity: 0 }}
                  animate={{ opacity: 1 }}
                  className="text-[11px] text-muted-foreground italic"
                >
                  Waiting for events…
                </motion.p>
              )}
            </AnimatePresence>
          </div>
        </div>
      </div>
    </div>
  );
}
