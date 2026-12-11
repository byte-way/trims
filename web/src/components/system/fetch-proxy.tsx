"use client";

import { API_ORIGIN } from "@/lib/backend";

// On Cloudflare Pages (next-on-pages) Next.js rewrites can't proxy /api and
// /auth to an external backend. Since the app has many relative fetch("/api/...")
// and fetch("/auth/...") calls, we install a single client-side fetch shim that
// rewrites those relative paths to the backend origin (NEXT_PUBLIC_API_URL) and
// includes credentials so the shared .trims.app cookie is sent cross-subdomain.
//
// No-op in local dev (API_ORIGIN === "") where same-origin rewrites work.
if (typeof window !== "undefined" && API_ORIGIN) {
  const w = window as Window & { __trimsFetchPatched?: boolean };
  if (!w.__trimsFetchPatched) {
    w.__trimsFetchPatched = true;
    const original = window.fetch.bind(window);
    window.fetch = (input: RequestInfo | URL, init?: RequestInit) => {
      if (typeof input === "string" && (input.startsWith("/api/") || input.startsWith("/auth/"))) {
        return original(API_ORIGIN + input, { credentials: "include", ...init });
      }
      return original(input, init);
    };
  }
}

/** Mounted once in the root layout to guarantee the shim is in the client bundle. */
export function FetchProxy() {
  return null;
}
