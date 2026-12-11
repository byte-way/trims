import { create } from "zustand";

// Global, imperatively-openable upgrade modal. Any code (including the low-level
// API client) can call useUpgradeStore.getState().openUpgrade({...}) to surface
// the plan picker with context about which premium feature was requested.
interface UpgradeState {
  open: boolean;
  feature?: string;
  requiredPlan?: string;
  message?: string;
  openUpgrade: (ctx?: { feature?: string; requiredPlan?: string; message?: string }) => void;
  setOpen: (open: boolean) => void;
}

export const useUpgradeStore = create<UpgradeState>((set) => ({
  open: false,
  feature: undefined,
  requiredPlan: undefined,
  message: undefined,
  openUpgrade: (ctx) =>
    set({
      open: true,
      feature: ctx?.feature,
      requiredPlan: ctx?.requiredPlan,
      message: ctx?.message,
    }),
  setOpen: (open) => set({ open }),
}));

// Convenience for non-React modules (e.g. the fetch wrapper).
export function triggerUpgrade(ctx?: { feature?: string; requiredPlan?: string; message?: string }) {
  useUpgradeStore.getState().openUpgrade(ctx);
}
