import { create } from "zustand";

// Global step-up ("sudo mode") gate for the operator console. Sensitive actions
// call `ensureStepUp()`; if the operator hasn't re-verified 2FA within the
// window, a modal opens and the promise resolves once they do (or false if they
// cancel). The server is the real enforcer: this just drives the UX and avoids
// re-prompting on every click within the window.
//
// `force` opens the prompt even when this store thinks the window is open. The
// client's window is a timestamp; the server's is a Redis key with a TTL. They
// disagree when Redis restarts or is flushed, or when the operator has two tabs
// open. The server then answers 403 `step_up_required` while this store still
// believes it is verified, so a non-forced prompt would return `true` at once
// and the retry would fail the same way. The api-client interceptor passes
// `force`, because it runs only after the server said the window is closed.

const WINDOW_MS = 9 * 60 * 1000; // slightly under the server's 10-min TTL

interface StepUpState {
  open: boolean;
  verifiedAt: number;
  _resolve: ((ok: boolean) => void) | null;
  ensureStepUp: (force?: boolean) => Promise<boolean>;
  markVerified: () => void;
  /** Drop the local window: call when the server says step-up is required. */
  invalidate: () => void;
  resolve: (ok: boolean) => void;
  setOpen: (open: boolean) => void;
}

export const useStepUpStore = create<StepUpState>((set, get) => ({
  open: false,
  verifiedAt: 0,
  _resolve: null,

  ensureStepUp: (force = false) => {
    const { verifiedAt, open, _resolve } = get();
    if (!force && Date.now() - verifiedAt < WINDOW_MS) return Promise.resolve(true);

    // A prompt is already on screen (two actions raced, or an interceptor fired
    // while the operator was mid-typing). Chain onto the existing one instead of
    // replacing its resolver, which would leave the first caller hanging forever.
    if (open && _resolve) {
      return new Promise<boolean>((resolve) => {
        const prev = _resolve;
        set({
          _resolve: (ok: boolean) => {
            prev(ok);
            resolve(ok);
          },
        });
      });
    }

    return new Promise<boolean>((resolve) => {
      set({ open: true, _resolve: resolve });
    });
  },

  markVerified: () => set({ verifiedAt: Date.now() }),

  invalidate: () => set({ verifiedAt: 0 }),

  // Called by the modal on success/cancel.
  resolve: (ok) => {
    const r = get()._resolve;
    if (ok) set({ verifiedAt: Date.now() });
    set({ open: false, _resolve: null });
    if (r) r(ok);
  },

  setOpen: (open) => {
    if (!open) get().resolve(false);
    else set({ open });
  },
}));

export function ensureStepUp(force = false): Promise<boolean> {
  return useStepUpStore.getState().ensureStepUp(force);
}
