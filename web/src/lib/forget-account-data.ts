import type { QueryClient } from "@tanstack/react-query";

/**
 * Drops everything this tab holds for an account that is no longer the one
 * signed in.
 *
 * Moving between accounts does not reload the page. The dashboard's session
 * guard sends a dead session to /login with router.replace, and the login page
 * enters the dashboard with router.push, so the React Query cache and the client
 * stores would outlive the session that filled them. On a shared computer the
 * next person to sign in in that tab would see the previous account's
 * workspaces, links and live clicks.
 *
 * The stores are imported lazily, the way api.ts loads its own. This runs from
 * the root provider on every page, and a static import would pull the whole API
 * client into the marketing bundle. A store that was never loaded holds nothing.
 */
export async function forgetAccountData(queryClient: QueryClient): Promise<void> {
  queryClient.clear();
  try {
    // workspace-store persists the active workspace id under this key.
    window.localStorage.removeItem("workspace-store");
  } catch {
    /* storage disabled, so nothing was persisted */
  }
  await Promise.all(
    [
      import("@/lib/store/workspace-store").then(({ useWorkspaceStore }) => {
        useWorkspaceStore.setState({
          activeWorkspace: null,
          workspaces: [],
          members: [],
          invitations: [],
          usageByWorkspace: {},
        });
        // setState persists again; clear once more so no id is left behind.
        useWorkspaceStore.persist.clearStorage();
      }),
      // useAppStore keeps its own copy of the active workspace once it is set.
      import("@/lib/store").then(({ useAppStore }) => {
        useAppStore.setState({ activeWorkspace: null, analyticsFilters: [] });
      }),
      import("@/lib/store/realtime-store").then(({ useRealtimeStore }) => {
        const realtime = useRealtimeStore.getState();
        realtime.clearEvents();
        realtime.setActiveCount(0);
      }),
      // The previous operator's 2FA step-up window is theirs, not the next account's.
      import("@/lib/store/step-up-store").then(({ useStepUpStore }) => {
        useStepUpStore.getState().invalidate();
      }),
    ].map((p) => p.catch(() => undefined)),
  );
}
