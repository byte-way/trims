// Realtime WebSocket Types
// Message types received from the backend /ws endpoint.

/**
 * Click event as broadcast by the backend:
 * {type:"click", shortCode, alias, timestamp (RFC3339), country, city, device, referrer}
 */
export interface ClickEvent {
  type: 'click';
  shortCode: string;
  alias?: string;
  /** RFC3339 timestamp of the click */
  timestamp: string;
  country?: string;
  city?: string;
  device?: string;
  referrer?: string;
}

export interface SpikeEvent {
  type: 'spike';
  link_id: string;
  alias: string;
  current_rate: number;
  avg_rate: number;
}

export interface ActiveCountEvent {
  type: 'active_count';
  count: number;
}

export interface CampaignUpdateEvent {
  type: 'campaign_update';
  campaign_id: string;
  total_clicks: number;
}

export type RealtimeEvent = ClickEvent | SpikeEvent | ActiveCountEvent | CampaignUpdateEvent;

export type ConnectionStatus = 'connected' | 'connecting' | 'disconnected' | 'reconnecting';

/** Display label for a click: alias, falling back to the shortCode. */
export function clickLabel(e: ClickEvent): string {
  return e.alias || e.shortCode || '';
}

/**
 * Composite dedupe key for a click event. The payload has no event id, so every
 * field the backend sends is part of the key: two real clicks on the same link
 * in the same second from different places stay distinct.
 */
export function clickKey(e: ClickEvent): string {
  return [e.shortCode, e.timestamp, e.country, e.city, e.device, e.referrer]
    .map((v) => v ?? '')
    .join('|');
}
