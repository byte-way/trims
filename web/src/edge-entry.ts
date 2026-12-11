/**
 * Worker entrypoint for the Cloudflare Pages build, used only when next-on-pages
 * runs with --custom-entrypoint=./src/edge-entry.ts.
 *
 * It answers short links before the Next.js runtime starts, since a cold Next
 * isolate can add hundreds of milliseconds to a click the origin answers in
 * about 2 ms. It uses the same shortCodeFor / scanCodeFor checks and the same
 * proxy request as the middleware, and anything it does not handle (no secret,
 * a non-GET method, an error) falls through to the middleware.
 */
import nextOnPagesHandler from "@cloudflare/next-on-pages/fetch-handler";
// Relative imports on purpose: this file is bundled by next-on-pages' own
// esbuild step, not by Next.js.
import { HEADER_CLIENT_IP, HEADER_EDGE_SECRET } from "./lib/edge-forward";
import { isPlatformHost, scanCodeFor, shortCodeFor, SCAN_PREFIX } from "./lib/shortlink-routes";

// Same default as src/middleware.ts.
const DEFAULT_BACKEND = "https://api.trims.app";

type PagesEnv = {
  ASSETS: { fetch: (request: Request) => Promise<Response> };
  EDGE_FORWARD_SECRET?: string;
  NEXT_PUBLIC_API_URL?: string;
};

type WorkerContext = {
  waitUntil(promise: Promise<unknown>): void;
  passThroughOnException(): void;
};

// Pages variables are on `env`; with nodejs_compat_populate_process_env they are
// also on process.env. Either is accepted, as the middleware does.
function readVar(env: PagesEnv, name: "EDGE_FORWARD_SECRET" | "NEXT_PUBLIC_API_URL"): string {
  const proc = (globalThis as { process?: { env?: Record<string, string | undefined> } }).process;
  return (env[name] || proc?.env?.[name] || "").trim();
}

async function shortLinkFastPath(request: Request, env: PagesEnv): Promise<Response | null> {
  // Only reads are proxied, like the middleware's short-link branch.
  if (request.method !== "GET" && request.method !== "HEAD") return null;

  const url = new URL(request.url);
  const host = (request.headers.get("host") || url.host).split(":")[0].toLowerCase();
  const scanCode = scanCodeFor(url.pathname, host);
  const code = scanCode ?? shortCodeFor(url.pathname, host);
  if (!code) return null;

  const secret = readVar(env, "EDGE_FORWARD_SECRET");
  // CF-Connecting-IP only, as in middleware: Cloudflare sets it on every request and
  // overwrites a client-sent value. X-Real-IP is whatever the visitor chose to send.
  const visitor = request.headers.get("cf-connecting-ip") || "";
  // Without the secret the middleware's redirect fallback applies; keep that in one place.
  if (!secret || !visitor) return null;

  const backend = (readVar(env, "NEXT_PUBLIC_API_URL") || DEFAULT_BACKEND).replace(/\/+$/, "");
  const path = scanCode ? `${SCAN_PREFIX}/${encodeURIComponent(code)}` : encodeURIComponent(code);
  const target = new URL(`${backend}/${path}`);
  url.searchParams.forEach((v, k) => target.searchParams.set(k, v));
  // The edge, not the visitor, decides the __d domain hint (same rule as middleware):
  // drop any __d the query carried, and on a custom domain name the host it came in on.
  target.searchParams.delete("__d");
  if (!isPlatformHost(host)) target.searchParams.set("__d", host);

  const headers = new Headers(request.headers);
  // set(), not append(): overwrites anything a caller tried to inject.
  headers.set(HEADER_EDGE_SECRET, secret);
  headers.set(HEADER_CLIENT_IP, visitor);

  // The origin's redirect must reach the visitor as a redirect. Following it here
  // would fetch the destination and serve it under trims.app.
  return fetch(target.toString(), { method: request.method, headers, redirect: "manual" });
}

const handler = {
  async fetch(request: Request, env: PagesEnv, ctx: WorkerContext): Promise<Response> {
    try {
      const fast = await shortLinkFastPath(request, env);
      if (fast) return fast;
    } catch {
      // Any failure here falls through to the normal site, which handles short links too.
    }
    return nextOnPagesHandler.fetch(request, env, ctx);
  },
};

export default handler;
