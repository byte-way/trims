"use client";

import { createContext, useContext, useEffect, useRef, useState, useCallback } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { backendUrl } from "@/lib/backend";
import { forgetAccountData } from "@/lib/forget-account-data";

export interface AuthUser {
  id: string;
  email: string;
  name: string;
  picture: string;
  emailVerified: boolean;
  platformRole: "" | "support" | "superadmin";
  totpEnabled: boolean;
  /**
   * Whether the account has a password at all.
   *
   * False for accounts created through Google sign-in, which have no password_hash.
   * The security page needs this to avoid offering a "change password" form whose
   * required "Current password" field can never be filled: every submit came back
   * "This account uses Google sign-in", which is a correct answer to a question that
   * should not have been asked.
   *
   * Defaults to true when the field is absent, so a frontend deployed ahead of the
   * backend keeps showing the change-password form to everyone rather than telling
   * every existing password user that they do not have a password. The wrong default
   * here is user-visible either way; this is the direction that degrades to today's
   * behaviour instead of to a false claim.
   */
  hasPassword: boolean;
  /**
   * IANA zone the user chose for rendering dates, or "" when they have not
   * chosen one: in which case the browser's zone is used. See @/lib/datetime.
   */
  timezone: string;
}

interface AuthContextValue {
  user: AuthUser | null;
  loading: boolean;
  /**
   * True while /auth/me is failing transiently (network error or 5xx) and a
   * retry is scheduled. The session is kept; the UI shows "Reconnecting…".
   */
  reconnecting: boolean;
  refetch: () => Promise<void>;
  logout: () => Promise<void>;
  /**
   * Expires the session cookies without navigating anywhere.
   *
   * Needed by route guards: middleware gates on the mere presence of a cookie,
   * so a cookie left behind by a failed or cross-origin sign-out makes the
   * middleware think there is a session while /auth/me disagrees. A guard that
   * redirected to /login in that state would be bounced straight back to
   * /dashboard by the "already authenticated" rule: an infinite loop. Clearing
   * first removes the disagreement instead of papering over it.
   */
  clearSession: () => Promise<void>;
}

const AuthContext = createContext<AuthContextValue>({
  user: null,
  loading: true,
  reconnecting: false,
  refetch: async () => {},
  logout: async () => {},
  clearSession: async () => {},
});

// Module-level cache: survives client-side navigations, avoids re-fetching
let cachedUser: AuthUser | null = null;
let cacheTime = 0;
const CACHE_TTL = 60_000; // 60 seconds
// Backoff state for transient /auth/me failures (network error or 5xx).
let retryTimer: ReturnType<typeof setTimeout> | null = null;
let retryAttempt = 0;
// The account this tab last showed data for. Unlike cachedUser it survives a
// signed-out check, so the next sign-in can tell whether the account changed.
let lastUserId: string | null = null;

export function AuthProvider({ children }: { children: React.ReactNode }) {
  const queryClient = useQueryClient();
  const [user, setUser] = useState<AuthUser | null>(cachedUser);
  const [loading, setLoading] = useState(cachedUser === null);
  const [reconnecting, setReconnecting] = useState(false);
  const refetchRef = useRef<((force?: boolean) => Promise<void>) | null>(null);

  const refetch = useCallback(async (force = false) => {
    const now = Date.now();
    if (!force && cachedUser && now - cacheTime < CACHE_TTL) {
      setUser(cachedUser);
      setLoading(false);
      return;
    }
    // Only a definitive 401 means "signed out". A network error, a timeout or a
    // 5xx is transient: keep whatever user we already have, stay in the loading
    // state when we have none, and retry with backoff, so an API restart does
    // not sign people out.
    const transient = () => {
      if (retryTimer) clearTimeout(retryTimer);
      const delay = Math.min(30_000, 1_000 * 2 ** retryAttempt);
      retryAttempt += 1;
      retryTimer = setTimeout(() => {
        retryTimer = null;
        void refetchRef.current?.(true);
      }, delay);
      setReconnecting(true);
      if (cachedUser) {
        setUser(cachedUser);
        setLoading(false);
      } else {
        setLoading(true);
      }
    };
    try {
      let res = await fetch(backendUrl("/auth/me"), { credentials: "include" });
      // Access token expired (15 min) but the refresh token (30 days) may still
      // be valid. Rotate it and retry once instead of logging the user
      // out: the standard short-access + long-refresh session pattern.
      if (res.status === 401) {
        let rf: Response;
        try {
          rf = await fetch(backendUrl("/auth/refresh"), {
            method: "POST",
            credentials: "include",
          });
        } catch {
          transient();
          return;
        }
        if (rf.status >= 500) {
          transient();
          return;
        }
        if (rf.ok) {
          res = await fetch(backendUrl("/auth/me"), { credentials: "include" });
        }
      }
      if (!res.ok && res.status !== 401 && res.status !== 403) {
        transient();
        return;
      }
      retryAttempt = 0;
      setReconnecting(false);
      const data = res.ok ? await res.json() : null;
      const u: AuthUser | null = data
        ? {
            id: data.id,
            email: data.email,
            name: data.name,
            picture: data.picture,
            // Server always returns email_verified; treat missing as verified so
            // a stale/older response never accidentally walls a valid session.
            emailVerified: data.email_verified !== false,
            platformRole: (data.platform_role || "") as AuthUser["platformRole"],
            totpEnabled: data.totp_enabled === true,
            // Note the asymmetry with totpEnabled above, which is deliberate:
            // `=== true` there means an absent field reads as "no 2FA", the safe
            // default for a control that gates access. Here an absent field must read
            // as "has a password", because the alternative tells every existing user
            // their password does not exist. `!== false` gives that.
            hasPassword: data.has_password !== false,
            timezone: typeof data.timezone === "string" ? data.timezone : "",
          }
        : null;
      // Another account than the one this tab last showed (signed in after an
      // expired session, or in another tab): drop the old account's cached data
      // before anything renders for the new one. See lib/forget-account-data.
      if (u && lastUserId && lastUserId !== u.id) await forgetAccountData(queryClient);
      if (u) lastUserId = u.id;
      cachedUser = u;
      cacheTime = Date.now();
      setUser(u);
      setLoading(false);
    } catch {
      // Network failure (or an unparsable body): transient, never a sign-out.
      transient();
    }
  }, [queryClient]);

  useEffect(() => {
    refetchRef.current = refetch;
  }, [refetch]);
  useEffect(() => () => {
    if (retryTimer) clearTimeout(retryTimer);
    retryTimer = null;
  }, []);

  const clearSession = useCallback(async () => {
    // Revoke server-side, but do not wait for this request before clearing the
    // browser UI, so a cross-origin/CORS stall cannot leave the sign-out button
    // spinning.
    void fetch(backendUrl("/auth/logout"), { method: "POST", credentials: "include" }).catch(() => {
      /* best effort: local sign-out must still complete */
    });
    cachedUser = null;
    cacheTime = 0;
    lastUserId = null;
    setUser(null);
    // The guard leaves for /login without a reload, so nothing else would clear it.
    void forgetAccountData(queryClient);
  }, [queryClient]);

  const logout = useCallback(async () => {
    await clearSession();
    try {
      const secure = window.location.protocol === "https:" ? "; Secure" : "";
      document.cookie = `trims_logged_out=1; Path=/; Max-Age=300; SameSite=Lax${secure}`;
    } catch {
      /* browser cookie access can be restricted */
    }
    window.location.replace("/login");
  }, [clearSession]);

  useEffect(() => {
    refetch();
  }, [refetch]);

  // Re-check the session when the page comes back into use.
  //
  // The back/forward cache restores a page's whole JS heap without issuing a
  // request, so `cachedUser` comes back holding the user who was signed in when
  // the snapshot was taken. Sign out, browse elsewhere, then press Back and the
  // dashboard would repaint as though still authenticated. `pageshow` with
  // persisted=true is the only event that fires in that case, and it forces past
  // the 60s cache because that cache is exactly what is stale.
  //
  // The visibility handler is not forced: it respects the TTL, so
  // ordinary tab switching does not add an /auth/me call per focus.
  useEffect(() => {
    const onPageShow = (e: PageTransitionEvent) => {
      if (e.persisted) refetch(true);
    };
    const onVisibility = () => {
      if (document.visibilityState === "visible") refetch();
    };
    window.addEventListener("pageshow", onPageShow);
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      window.removeEventListener("pageshow", onPageShow);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [refetch]);

  // Proactively rotate the access token before it expires (JWT TTL is 15 min),
  // so an actively-used session never lapses. Only runs while a user is present.
  useEffect(() => {
    if (!user) return;
    const id = setInterval(() => {
      fetch(backendUrl("/auth/refresh"), { method: "POST", credentials: "include" }).catch(() => {});
    }, 10 * 60 * 1000); // every 10 minutes
    return () => clearInterval(id);
  }, [user]);

  return (
    <AuthContext.Provider value={{ user, loading, reconnecting, refetch: () => refetch(true), logout, clearSession }}>
      {children}
    </AuthContext.Provider>
  );
}

export const useAuth = () => useContext(AuthContext);
