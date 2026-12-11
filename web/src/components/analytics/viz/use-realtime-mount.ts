"use client";

import { useEffect } from "react";
import { useRealtime } from "@/lib/hooks/useRealtime";

/**
 * Mounts the websocket connection for the active workspace. The connection
 * is shared via the realtime store so multiple components on the page can
 * subscribe to events without opening multiple sockets.
 *
 * Call this once at the top of any page that displays realtime data.
 */
export function useRealtimeMount(workspaceId: string | null | undefined) {
  // useRealtime opens a single WS keyed by workspaceId; the store fans out.
  const { events, activeCount, status, isConnected } = useRealtime(
    workspaceId ?? null,
  );
  // Just consuming the hook is enough: nothing else to do here.
  useEffect(() => {
    // no-op placeholder for future side effects
  }, [workspaceId]);

  return { events, activeCount, status, isConnected };
}
