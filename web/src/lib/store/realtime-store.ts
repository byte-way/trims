/**
 * Realtime store: Zustand state for WebSocket events
 * Keeps a rolling buffer of events, connection status, and active visitor count.
 * Dashboard components read from this store; the useRealtime hook writes to it.
 */

import { create } from 'zustand';
import type { RealtimeEvent, ConnectionStatus } from '@/lib/types/realtime';
import { clickKey } from '@/lib/types/realtime';

const MAX_EVENTS = 50; // keep memory bounded

interface RealtimeStore {
  // State
  events: RealtimeEvent[];
  activeCount: number;
  status: ConnectionStatus;
  lastEventAt: string | null;

  // Actions
  pushEvent: (event: RealtimeEvent) => void;
  setActiveCount: (count: number) => void;
  setStatus: (status: ConnectionStatus) => void;
  clearEvents: () => void;
}

export const useRealtimeStore = create<RealtimeStore>((set) => ({
  events: [],
  activeCount: 0,
  status: 'disconnected',
  lastEventAt: null,

  pushEvent: (event) =>
    set((state) => {
      // Drop duplicate click broadcasts (same composite key, see clickKey).
      if (event.type === 'click') {
        const key = clickKey(event);
        if (state.events.some((e) => e.type === 'click' && clickKey(e) === key)) {
          return state;
        }
      }
      return {
        events: [event, ...state.events].slice(0, MAX_EVENTS),
        lastEventAt: new Date().toISOString(),
      };
    }),

  setActiveCount: (count) => set({ activeCount: count }),

  setStatus: (status) => set({ status }),

  clearEvents: () => set({ events: [], lastEventAt: null }),
}));
