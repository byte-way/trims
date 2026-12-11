import { safeNextPath } from "@/lib/safe-next";

/**
 * Where a new user wanted to go before they had an account (for example an
 * /invite/<token> page). Sign-up stores it here so it survives the email
 * verification round trip, which usually opens in a new tab, and the Google
 * OAuth redirect, which lands on /onboarding.
 *
 * localStorage rather than sessionStorage: the verification link is opened from
 * the mail client, which starts a fresh tab with an empty sessionStorage.
 */
const KEY = "trims.pending_next";
/** Ignore anything older than this; a stale invite link should not hijack a later sign-in. */
const MAX_AGE_MS = 7 * 24 * 60 * 60 * 1000;

export function setPendingNext(path: string | null | undefined): void {
  if (typeof window === "undefined") return;
  const safe = safeNextPath(path, "");
  try {
    if (!safe) {
      window.localStorage.removeItem(KEY);
      return;
    }
    window.localStorage.setItem(KEY, JSON.stringify({ path: safe, at: Date.now() }));
  } catch {
    /* storage disabled: the flow still works, it just loses the return path */
  }
}

export function getPendingNext(): string | null {
  if (typeof window === "undefined") return null;
  try {
    const raw = window.localStorage.getItem(KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as { path?: string; at?: number };
    if (!parsed.path || !parsed.at || Date.now() - parsed.at > MAX_AGE_MS) {
      window.localStorage.removeItem(KEY);
      return null;
    }
    return safeNextPath(parsed.path, "") || null;
  } catch {
    return null;
  }
}

export function clearPendingNext(): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.removeItem(KEY);
  } catch {
    /* ignore */
  }
}

/** True when the stored destination is a team invite. */
export function isInvitePath(path: string | null | undefined): boolean {
  return Boolean(path && path.startsWith("/invite/"));
}
