/**
 * Edge-runtime guard for the Cloudflare Pages build.
 *
 * Why this exists
 * `next build` compiles this app happily whether or not a route declares the edge
 * runtime. The @cloudflare/next-on-pages adapter does not: any route it cannot serve
 * from the static asset bundle must export `runtime = "edge"`, and if one does not the
 * adapter aborts the entire deployment. The site keeps serving the previous commit and
 * nothing in a normal local build tells you.
 *
 * The adapter build is the real gate, but it takes minutes; this takes
 * milliseconds and catches the same mistake while you are still editing.
 *
 * What counts as "must be edge"
 * Deciding statically whether Next will prerender a route is not tractable, so this
 * checks the two shapes that break:
 *
 *   1. Any route file under a dynamic segment, such as [id], [slug] or [...rest]. These are
 *      never fully static unless generateStaticParams covers them, which is why the
 *      adapter singles them out.
 *   2. Metadata routes (sitemap.ts, robots.ts) and any route that fetches, reads
 *      headers/cookies, or opts out of caching at request time.
 *
 * A route with `dynamic = "force-static"` is exempt: it ends up in the asset
 * bundle. So is anything with generateStaticParams and force-static.
 *
 * Run: node scripts/check-edge-runtime.mjs
 * Exit 0 = clean, 1 = at least one route would fail the Pages build.
 */

import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative, sep } from "node:path";

const APP_DIR = join(process.cwd(), "src", "app");
const ROUTE_FILES = new Set([
  "page.tsx",
  "page.ts",
  "route.ts",
  "route.tsx",
  "sitemap.ts",
  "robots.ts",
]);

/**
 * Request-time signals for server routes.
 *
 * `await fetch` counts for server routes only, not for client components. A
 * "use client" page that fetches inside an onSubmit handler still prerenders to a
 * static shell and needs no edge runtime. What matters is whether the fetch happens
 * while the HTML is being produced.
 */
const SERVER_DYNAMIC_SIGNALS = [
  { re: /\bfrom\s+["']next\/headers["']/, why: "reads headers()/cookies()" },
  { re: /\bawait\s+fetch\s*\(/, why: "fetches while rendering" },
  { re: /\bunstable_noStore\b/, why: "opts out of caching" },
  { re: /export\s+const\s+dynamic\s*=\s*["']force-dynamic["']/, why: 'dynamic = "force-dynamic"' },
];

const EDGE_EXPORT = /export\s+const\s+runtime\s*=\s*["']edge["']/;
const FORCE_STATIC = /export\s+const\s+dynamic\s*=\s*["']force-static["']/;
/** Only the first non-comment lines can carry the directive, but a loose test is fine here. */
const USE_CLIENT = /^\s*(?:\/\/.*|\/\*[\s\S]*?\*\/|\s)*["']use client["']/;

function walk(dir, out = []) {
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry);
    if (statSync(full).isDirectory()) {
      // Next excludes underscore-prefixed folders from routing entirely.
      if (entry.startsWith("_")) continue;
      walk(full, out);
    } else if (ROUTE_FILES.has(entry)) {
      out.push(full);
    }
  }
  return out;
}

function reasonsToRequireEdge(relPath, source) {
  const reasons = [];
  const segments = relPath.split(sep);

  // The rule that broke two deploys: a dynamic segment is a server route unless
  // generateStaticParams enumerates it, and the adapter refuses it without edge.
  const dynamicSegment = segments.find((s) => s.startsWith("[") && s.endsWith("]"));
  if (dynamicSegment) reasons.push(`dynamic segment ${dynamicSegment}`);

  if (!USE_CLIENT.test(source)) {
    for (const signal of SERVER_DYNAMIC_SIGNALS) {
      if (signal.re.test(source)) reasons.push(signal.why);
    }
  }
  return reasons;
}

let failures = 0;
let checked = 0;

let files;
try {
  files = walk(APP_DIR);
} catch (err) {
  console.error(`FAIL: cannot read ${APP_DIR}: ${err.message}`);
  process.exit(1);
}

for (const file of files.sort()) {
  const rel = relative(process.cwd(), file);
  const source = readFileSync(file, "utf8");
  const reasons = reasonsToRequireEdge(relative(APP_DIR, file), source);

  if (reasons.length === 0) continue;
  checked++;

  if (EDGE_EXPORT.test(source)) continue;
  if (FORCE_STATIC.test(source)) {
    console.log(`SKIP ${rel} (force-static)`);
    continue;
  }

  failures++;
  console.log(`FAIL ${rel}`);
  console.log(`     needs: export const runtime = "edge";`);
  console.log(`     because: ${reasons.join(", ")}`);
}

console.log("");
console.log(`routes requiring edge runtime: ${checked}`);
console.log(`missing the export:            ${failures}`);
// Control assertion: if the walk found nothing at all the check "passed"
// without checking anything, which is the failure mode this guard exists to prevent.
if (files.length === 0) {
  console.log("RESULT: FAIL (no route files found, so the guard did not run)");
  process.exit(1);
}
console.log(`route files scanned:           ${files.length}`);
console.log(failures === 0 ? "RESULT: PASS" : "RESULT: FAIL");
process.exit(failures === 0 ? 0 : 1);
