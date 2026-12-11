/**
 * Origin that server-side code (the middleware, server components) uses to
 * reach the Go server. A self-hosted build reaches it over the private network
 * at BACKEND_URL, which next.config.mjs inlines at build time. Kept out of
 * backend.ts so that address never ships in the browser bundle.
 */
export const SERVER_API_ORIGIN = (
  (process.env.NEXT_PUBLIC_API_SAME_ORIGIN === "true" ? process.env.BACKEND_URL : process.env.NEXT_PUBLIC_API_URL) ||
  "https://api.trims.app"
).replace(/\/+$/, "");
