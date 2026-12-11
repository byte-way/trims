/**
 * useRealtime: WebSocket hook for live event streaming
 *
 * Connects to wss://api.trims.io/ws?workspace=:id&token=:sessionToken
 * Features:
 *   - Exponential backoff reconnection (1s -> 2s -> 4s -> ... -> 30s cap)
 *   - Ping/pong heartbeat every 30s
 *   - Feeds parsed events into Zustand realtimeStore
 *   - Falls back to simulated events in dev mode for UI demonstration
 */

'use client';

import { useEffect, useRef, useCallback } from 'react';
import { useRealtimeStore } from '@/lib/store/realtime-store';
import type { RealtimeEvent, ActiveCountEvent, SpikeEvent } from '@/lib/types/realtime';
import { backendWsUrl } from '@/lib/backend';

// Configuration
// Derived from the backend origin: wss://api.trims.app/ws in production,
// ws://localhost:8080/ws locally. Honors NEXT_PUBLIC_WS_URL if explicitly set.
const WS_BASE = backendWsUrl('/ws');
const HEARTBEAT_INTERVAL = 30_000; // 30s
const RECONNECT_BASE = 1_000;      // 1s initial
const RECONNECT_MAX = 30_000;      // 30s cap
const RECONNECT_MULTIPLIER = 2;
const MAX_RECONNECT_ATTEMPTS = Infinity; // never stop reconnecting

export function useRealtime(workspaceId: string | null) {
  const wsRef = useRef<WebSocket | null>(null);
  const heartbeatRef = useRef<ReturnType<typeof setInterval> | null>(null);
  const reconnectRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const reconnectAttempt = useRef(0);
  const unmountedRef = useRef(false);

  const { pushEvent, setActiveCount, setStatus, clearEvents } = useRealtimeStore.getState();

  // Stable reference to store actions
  const pushEventRef = useRef(pushEvent);
  const setActiveCountRef = useRef(setActiveCount);
  const setStatusRef = useRef(setStatus);
  pushEventRef.current = pushEvent;
  setActiveCountRef.current = setActiveCount;
  setStatusRef.current = setStatus;

  const cleanup = useCallback(() => {
    if (heartbeatRef.current) {
      clearInterval(heartbeatRef.current);
      heartbeatRef.current = null;
    }
    if (reconnectRef.current) {
      clearTimeout(reconnectRef.current);
      reconnectRef.current = null;
    }
    if (wsRef.current) {
      wsRef.current.onopen = null;
      wsRef.current.onclose = null;
      wsRef.current.onerror = null;
      wsRef.current.onmessage = null;
      if (wsRef.current.readyState === WebSocket.OPEN || wsRef.current.readyState === WebSocket.CONNECTING) {
        wsRef.current.close(1000, 'Component unmounted');
      }
      wsRef.current = null;
    }
  }, []);

  const scheduleReconnect = useCallback(() => {
    if (unmountedRef.current) return;

    if (reconnectAttempt.current >= MAX_RECONNECT_ATTEMPTS) {
      setStatusRef.current('disconnected');
      return;
    }

    const delay = Math.min(
      RECONNECT_BASE * Math.pow(RECONNECT_MULTIPLIER, reconnectAttempt.current),
      RECONNECT_MAX
    );
    reconnectAttempt.current += 1;

    setStatusRef.current('reconnecting');
    reconnectRef.current = setTimeout(() => {
      if (!unmountedRef.current) {
        connect(); // eslint-disable-line @typescript-eslint/no-use-before-define
      }
    }, delay);
  }, []); // eslint-disable-line react-hooks/exhaustive-deps

  const startHeartbeat = useCallback(() => {
    if (heartbeatRef.current) clearInterval(heartbeatRef.current);
    heartbeatRef.current = setInterval(() => {
      if (wsRef.current?.readyState === WebSocket.OPEN) {
        wsRef.current.send(JSON.stringify({ type: 'ping' }));
      }
    }, HEARTBEAT_INTERVAL);
  }, []);

  const handleMessage = useCallback((data: string) => {
    try {
      const event = JSON.parse(data) as RealtimeEvent;
      if (!event || typeof event !== 'object' || typeof event.type !== 'string') return;

      if (event.type === 'click') {
        // Backend sends {shortCode, alias, timestamp (RFC3339), country, city, device, referrer}.
        if (!event.shortCode) return;
        if (!event.timestamp) event.timestamp = new Date().toISOString();
      }

      if (event.type === 'active_count') {
        setActiveCountRef.current((event as ActiveCountEvent).count);
      }

      // The spike broadcast nests {short_code, count, ts} under `payload`, which is
      // not the SpikeEvent shape the strip renders (it would show NaNx). Skip
      // anything without the fields the card needs.
      if (event.type === 'spike') {
        const s = event as Partial<SpikeEvent>;
        if (typeof s.current_rate !== 'number' || typeof s.avg_rate !== 'number' || !s.avg_rate || !s.alias) return;
      }

      pushEventRef.current(event);
    } catch {
      // Ignore malformed messages (pong responses, etc.)
    }
  }, []);

  const connect = useCallback(() => {
    if (!workspaceId || unmountedRef.current) return;

    cleanup();
    setStatusRef.current('connecting');

    try {
      // Build ws URL: in prod use session token from cookie
      const url = `${WS_BASE}?workspace=${workspaceId}`;
      const ws = new WebSocket(url);
      wsRef.current = ws;

      ws.onopen = () => {
        if (unmountedRef.current) return;
        reconnectAttempt.current = 0;
        setStatusRef.current('connected');
        startHeartbeat();
      };

      ws.onmessage = (ev) => {
        if (typeof ev.data === 'string') {
          handleMessage(ev.data);
        }
      };

      ws.onclose = (ev) => {
        if (unmountedRef.current) return;
        // Don't reconnect on intentional close
        if (ev.code === 1000) {
          setStatusRef.current('disconnected');
          return;
        }
        scheduleReconnect();
      };

      ws.onerror = () => {
        // onclose will fire after onerror, which handles reconnection
      };
    } catch {
      // WebSocket constructor can throw if URL is invalid
      scheduleReconnect();
    }
  }, [workspaceId, cleanup, startHeartbeat, handleMessage, scheduleReconnect]);

  useEffect(() => {
    unmountedRef.current = false;

    if (!workspaceId) {
      setStatusRef.current('disconnected');
      return;
    }

    // Connect to real WebSocket server
    connect();

    return () => {
      unmountedRef.current = true;
      cleanup();
      clearEvents();
      setStatusRef.current('disconnected');
    };
  }, [workspaceId]); // eslint-disable-line react-hooks/exhaustive-deps

  // Return store selectors for convenience
  return {
    events: useRealtimeStore((s) => s.events),
    activeCount: useRealtimeStore((s) => s.activeCount),
    isConnected: useRealtimeStore((s) => s.status === 'connected'),
    status: useRealtimeStore((s) => s.status),
  };
}
