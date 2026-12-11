// Every URL our discovery files advertise must be a route this deployment
// serves. llms.txt, the homepage's markdown representation and the 404 recovery bodies
// can name a URL that answers 404 while every file still looks valid, and the only way
// to find out is to request it. A discovery file that names a dead URL is worse than one
// that stays quiet.
//
// Run from the tree being published, so what is validated is what will be served.

import { readFileSync, existsSync, readdirSync, statSync } from "node:fs";
import { join } from "node:path";

let failed = false;
const fail = (m) => { console.error(`FAIL ${m}`); failed = true; };
const pass = (m) => console.log(`PASS ${m}`);

// What the tree serves
const served = new Set(["/"]);

// public/ files are served verbatim at their own path.
if (existsSync("public")) {
  for (const entry of readdirSync("public")) {
    if (statSync(join("public", entry)).isFile()) served.add("/" + entry);
  }
}

// Top-level app routes. Route groups contribute nothing to the URL, so their children are
// hoisted; dynamic and private segments cannot be advertised as fixed URLs.
function collect(dir, prefix) {
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry);
    if (!statSync(full).isDirectory()) continue;
    if (entry.startsWith("[") || entry.startsWith("_") || entry.startsWith("@")) continue;
    if (entry.startsWith("(") && entry.endsWith(")")) {
      collect(full, prefix);
      continue;
    }
    const path = `${prefix}/${entry}`;
    for (const f of ["page.tsx", "page.ts", "route.ts", "route.tsx"]) {
      if (existsSync(join(full, f))) { served.add(path); break; }
    }
    collect(full, path);
  }
}
collect("src/app", "");

// Metadata routes are files, not directories, and serve a different path than their name.
if (existsSync("src/app/sitemap.ts")) served.add("/sitemap.xml");
if (existsSync("src/app/robots.ts")) served.add("/robots.txt");

// What we advertise
const sources = [
  "public/llms.txt",
  "src/lib/agent-content.ts",
  "src/app/link/not-found/route.ts",
];

const advertised = new Map(); // path -> the files that name it
for (const file of sources) {
  if (!existsSync(file)) { fail(`${file} is missing`); continue; }
  const text = readFileSync(file, "utf8");
  for (const m of text.matchAll(/https:\/\/trims\.app(\/[A-Za-z0-9._/-]*)?/g)) {
    let path = m[1] ?? "/";
    // A trailing ")" or "." belongs to the surrounding markdown, not the URL.
    path = path.replace(/[).,]+$/, "");
    if (path === "") path = "/";
    if (!advertised.has(path)) advertised.set(path, []);
    advertised.get(path).push(file);
  }
}

if (advertised.size === 0) fail("no advertised URLs found; the extractor is broken, not the files");

for (const [path, files] of [...advertised].sort()) {
  if (served.has(path)) {
    console.log(`  ok  ${path}  (${files.length} reference${files.length === 1 ? "" : "s"})`);
  } else {
    fail(`${path} is advertised by ${files.join(", ")} but no route serves it`);
  }
}
if (!failed) pass(`all ${advertised.size} advertised URLs resolve to a route in this tree`);

// The extractor must reject a path that is not served, otherwise the
// pass above is meaningless.
if (served.has("/definitely-not-a-route-xyz")) {
  fail("route collection is too permissive; it claims to serve a path that does not exist");
} else {
  pass("control: an unserved path is not reported as served");
}

// The sitemap must not advertise auth-gated or internal routes.
if (existsSync("src/app/sitemap.ts")) {
  const sitemap = readFileSync("src/app/sitemap.ts", "utf8");

  // On Cloudflare Pages this route is served only as an edge function. Without the
  // export the build still passes and check-pages-compat counts the route as
  // prerendered, but /sitemap.xml returns 404. This catches it in the source, before
  // a deploy.
  if (!/export\s+const\s+runtime\s*=\s*["']edge["']/.test(sitemap)) {
    fail('src/app/sitemap.ts must export runtime = "edge"; without it Pages does not serve /sitemap.xml');
  } else {
    pass('sitemap is an edge route, which is what Pages actually serves');
  }

  const listed = [...sitemap.matchAll(/path:\s*"([^"]*)"/g)].map((m) => m[1]);
  if (listed.length === 0) fail("sitemap lists no routes");
  for (const p of listed) {
    const path = p === "" ? "/" : p;
    if (!served.has(path)) fail(`sitemap lists ${path}, which this tree does not serve`);
  }
  for (const forbidden of ["/login", "/signup", "/dashboard", "/onboarding", "/admin", "/help"]) {
    if (listed.includes(forbidden)) fail(`sitemap lists ${forbidden}, which requires a session or is internal`);
  }
  if (!failed) pass(`sitemap lists ${listed.length} public routes, all served, none auth-gated`);
}

console.log("");
console.log(`RESULT: ${failed ? "FAIL" : "PASS"}`);
if (failed) process.exit(1);
