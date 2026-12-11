import { create } from "zustand";
import { useWorkspaceStore } from "@/lib/store/workspace-store";

type TimeRange = "24h" | "7d" | "30d" | "90d" | "custom";

interface AnalyticsFilter {
  id: string;
  field: string;
  operator: "eq" | "neq" | "gt" | "gte" | "lt" | "lte" | "contains" | "starts_with" | "in" | "between";
  value: string | number | boolean | string[];
}

interface AppState {
  sidebarOpen: boolean;
  setSidebarOpen: (open: boolean) => void;
  toggleSidebar: () => void;

  commandOpen: boolean;
  setCommandOpen: (open: boolean) => void;

  // activeWorkspace delegates to useWorkspaceStore (single source of truth)
  activeWorkspace: ReturnType<typeof useWorkspaceStore.getState>["activeWorkspace"];
  setActiveWorkspace: (workspace: any) => void;

  // Analytics state
  analyticsFilters: AnalyticsFilter[];
  setAnalyticsFilters: (filters: AnalyticsFilter[]) => void;
  addAnalyticsFilter: (filter: AnalyticsFilter) => void;
  removeAnalyticsFilter: (filterId: string) => void;
  clearAnalyticsFilters: () => void;

  timeRange: TimeRange;
  setTimeRange: (range: TimeRange) => void;
}

export const useAppStore = create<AppState>((set, get) => ({
  sidebarOpen: true,
  setSidebarOpen: (open) => set({ sidebarOpen: open }),
  toggleSidebar: () => set((s) => ({ sidebarOpen: !s.sidebarOpen })),

  commandOpen: false,
  setCommandOpen: (open) => set({ commandOpen: open }),

  // Delegate workspace to useWorkspaceStore so there's a single source of truth
  get activeWorkspace() {
    return useWorkspaceStore.getState().activeWorkspace;
  },
  setActiveWorkspace: (workspace) => {
    useWorkspaceStore.getState().setActiveWorkspace(workspace);
    // Also notify AppStore subscribers so existing selectors re-render
    set({ activeWorkspace: workspace });
  },

  // Analytics state
  analyticsFilters: [],
  setAnalyticsFilters: (filters) => set({ analyticsFilters: filters }),
  addAnalyticsFilter: (filter) => set((s) => ({ analyticsFilters: [...s.analyticsFilters, filter] })),
  removeAnalyticsFilter: (filterId) =>
    set((s) => ({ analyticsFilters: s.analyticsFilters.filter((f) => f.id !== filterId) })),
  clearAnalyticsFilters: () => set({ analyticsFilters: [] }),

  timeRange: "30d",
  setTimeRange: (range) => set({ timeRange: range }),
}));
