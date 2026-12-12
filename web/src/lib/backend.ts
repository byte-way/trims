import { SITE_ORIGIN } from "./seo";

// Origin of the Go backend that the browser talks to.
//
// Resolution order (evaluated in the browser at module load):
//   1. NEXT_PUBLIC_API_URL if set (explicit override, baked at build time).
//   2. NEXT_PUBLIC_API_SAME_ORIGIN=true, or localhost/127.0.0.1 -> "" (same
//      origin; next.config.mjs rewrites forward /api and /auth to the server).
//      Self-hosted builds (web/Dockerfile) set the flag.
//   3. any other host (trims.app) -> https://api.trims.app
//
// next-on-pages (Cloudflare Pages) can't proxy Next.js rewrites to an external
// origin, so in production the browser must call the backend directly. This
// works cross-subdomain because auth cookies use COOKIE_DOMAIN=.trims.app and
// the backend CORS allows the frontend origin.
const PROD_API_ORIGIN = "https://api.trims.app";

const EXPLICIT_API_ORIGIN = (process.env.NEXT_PUBLIC_API_URL ?? "").replace(/\/+$/, "");
const SAME_ORIGIN = process.env.NEXT_PUBLIC_API_SAME_ORIGIN === "true";

/** Absolute URLs for links and examples that users copy out of the app. */
export const PUBLIC_API_ORIGIN = EXPLICIT_API_ORIGIN || (SAME_ORIGIN ? SITE_ORIGIN : PROD_API_ORIGIN);
export const PUBLIC_API_BASE = `${PUBLIC_API_ORIGIN}/api/v1`;

function resolveApiOrigin(): string {
  if (EXPLICIT_API_ORIGIN) return EXPLICIT_API_ORIGIN;
  if (SAME_ORIGIN) return "";
  if (typeof window !== "undefined") {
    const h = window.location.hostname;
    if (h === "localhost" || h === "127.0.0.1") return "";
    return PROD_API_ORIGIN;
  }
  // Server-side render: same-origin placeholder (real fetches run in browser).
  return "";
}

export const API_ORIGIN = resolveApiOrigin();

/** Build an absolute backend URL for a path (e.g. "/auth/google"). */
export function backendUrl(path: string): string {
  return `${API_ORIGIN}${path}`;
}

/** WebSocket origin for the realtime stream, derived from the API origin. */
export function backendWsUrl(path = "/ws"): string {
  const envWs = (process.env.NEXT_PUBLIC_WS_URL ?? "").replace(/\/+$/, "");
  if (envWs) return envWs;
  if (API_ORIGIN) return API_ORIGIN.replace(/^http/, "ws") + path;
  if (typeof window !== "undefined") {
    const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
    return `${proto}//${window.location.host}${path}`;
  }
  return `ws://localhost:8080${path}`;
}
