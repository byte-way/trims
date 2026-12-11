/**
 * Cloudflare Pages compatibility check against the real build artifacts.
 *
 * Why not just run the adapter
 * @cloudflare/next-on-pages cannot run on Windows: it drives the Vercel CLI through
 * `shellac`, which fails on `npm --version` before the build even starts, and the adapter
 * prints its own warning saying Windows is unsupported. So the adapter itself only runs
 * on Linux, as in the Pages build.
 *
 * This script reproduces the adapter's main rule from the same facts, using the
 * artifacts `next build` leaves behind:
 *
 *   every app route must be either fully prerendered (a static asset) or an edge function
 *
 * Sources of truth, all under .next/:
 *   app-path-routes-manifest.json  -> every app-router route that exists
 *   server/middleware-manifest.json -> `functions` keys are the edge routes
 *   prerender-manifest.json        -> `routes` are prerendered at build time
 *   server/app/**.html             -> statically emitted pages
 *
 * A route present in neither the edge set nor the static set is a Node.js serverless
 * function, which Pages cannot host, and the adapter aborts the whole deployment for it.
 *
 * This is a derived check, not the adapter. It is a fast local gate; CI runs the adapter.
 *
 * Run: node scripts/check-pages-compat.mjs   (after `next build`)
 */

import { existsSync, readFileSync, readdirSync, statSync } from "node:fs";
import { join, relative } from "node:path";

const NEXT_DIR = join(process.cwd(), ".next");

function readJson(rel) {
  const full = join(NEXT_DIR, rel);
  if (!existsSync(full)) return null;
  try {
    return JSON.parse(readFileSync(full, "utf8"));
  } catch (err) {
    console.log(`FAIL cannot parse .next/${rel}: ${err.message}`);
    return null;
  }
}

const appRoutes = readJson("app-path-routes-manifest.json");
const middleware = readJson("server/middleware-manifest.json");
const prerender = readJson("prerender-manifest.json");

if (!appRoutes || !middleware || !prerender) {
  console.log("");
  console.log("RESULT: FAIL (missing build manifests; run `npx next build` first)");
  process.exit(1);
}

/**
 * Edge routes. Keys in middleware-manifest `functions` look like "/bio/[id]/page" or
 * "/api/x/route"; the middleware itself lives under `middleware`, not `functions`.
 */
const edgeKeys = new Set(Object.keys(middleware.functions ?? {}));

/** Prerendered dynamic-but-cached routes, plus the statically emitted HTML files. */
const prerenderedPaths = new Set(Object.keys(prerender.routes ?? {}));

/** Statically emitted HTML: .next/server/app/**.html mirrors the route path. */
const staticHtml = new Set();
const serverApp = join(NEXT_DIR, "server", "app");
function collectHtml(dir) {
  if (!existsSync(dir)) return;
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry);
    if (statSync(full).isDirectory()) collectHtml(full);
    else if (entry.endsWith(".html")) {
      const p = "/" + relative(serverApp, full).replace(/\\/g, "/").replace(/\.html$/, "");
      staticHtml.add(p === "/index" ? "/" : p);
    }
  }
}
collectHtml(serverApp);

const offenders = [];
let edgeCount = 0;
let staticCount = 0;

for (const [appPath, routePath] of Object.entries(appRoutes)) {
  // appPath: "/(dashboard)/bio/[id]/page"   routePath: "/bio/[id]"
  const fnKey = appPath.replace(/\/\([^)]+\)/g, "");
  if (edgeKeys.has(fnKey) || edgeKeys.has(appPath)) {
    edgeCount++;
    continue;
  }
  if (prerenderedPaths.has(routePath) || staticHtml.has(routePath)) {
    staticCount++;
    continue;
  }
  offenders.push({ routePath, appPath });
}

for (const o of offenders.sort((a, b) => a.routePath.localeCompare(b.routePath))) {
  console.log(`FAIL ${o.routePath}`);
  console.log(`     neither edge nor prerendered, so Pages cannot host it`);
  console.log(`     fix: export const runtime = "edge";  (source of ${o.appPath})`);
}

console.log("");
console.log(`app routes total : ${Object.keys(appRoutes).length}`);
console.log(`edge functions   : ${edgeCount}`);
console.log(`prerendered      : ${staticCount}`);
console.log(`unhostable       : ${offenders.length}`);

// Control assertion: a manifest with no routes at all would report a vacuous pass.
if (Object.keys(appRoutes).length === 0) {
  console.log("RESULT: FAIL (app-path-routes-manifest is empty, so the check did not run)");
  process.exit(1);
}
console.log(offenders.length === 0 ? "RESULT: PASS" : "RESULT: FAIL");
process.exit(offenders.length === 0 ? 0 : 1);
