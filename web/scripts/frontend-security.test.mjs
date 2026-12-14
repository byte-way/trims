// Run with node --test scripts/frontend-security.test.mjs.
// Frontend security checks. They transpile the real TypeScript sources with the
// project's TypeScript and run them in a fresh context, so no test runner or
// browser is needed.
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import test from "node:test";
import vm from "node:vm";
import ts from "typescript";

function load(file, context = {}) {
  const output = ts.transpileModule(readFileSync(resolve(file), "utf8"), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText;
  const module = { exports: {} };
  vm.runInNewContext(output, {
    module,
    exports: module.exports,
    URL,
    URLSearchParams,
    Headers,
    Promise,
    require(id) {
      throw new Error(`unexpected require: ${id}`);
    },
    ...context,
  }, { filename: file });
  return module.exports;
}

const SITE = "https://trims.app";
// Values built inside the vm context have that realm's prototypes, which
// deepStrictEqual treats as different; compare plain copies instead.
const plain = (v) => JSON.parse(JSON.stringify(v));

// safeNextPath: ?next= after sign-in and 2FA

const { safeNextPath } = load("src/lib/safe-next.ts");

test("safeNextPath refuses paths that normalise to protocol-relative", () => {
  for (const raw of [
    "/.//evil.example",
    "/..//evil.example",
    "/%2e//evil.example",
    "/%2E%2E//evil.example",
    "/a/..//evil.example/x?y=1",
    "/.\\/evil.example",
    "/a/.%2e//evil.example",
  ]) {
    assert.equal(safeNextPath(raw), "/dashboard", raw);
  }
});

test("safeNextPath refuses absolute, protocol-relative and scheme values", () => {
  for (const raw of [
    "//evil.example",
    "/\\evil.example",
    "\\\\evil.example",
    "https://evil.example/",
    "javascript:alert(1)",
    "/\t/evil.example",
    "/\n/evil.example",
    "evil.example",
    "",
    null,
    undefined,
  ]) {
    assert.equal(safeNextPath(raw), "/dashboard", String(raw));
  }
  assert.equal(safeNextPath("//evil.example", "/login"), "/login");
});

test("safeNextPath output never resolves to another origin", () => {
  const prefixes = ["", "/", "/.", "/..", "/a/..", "/%2e", "/%2e%2e", "/./.", "/a/b/../.."];
  const middles = ["//", "/\\", "\\/", "/./", "/../"];
  for (const p of prefixes) {
    for (const m of middles) {
      const raw = `${p}${m}evil.example/path?q=1#h`;
      const out = safeNextPath(raw);
      assert.equal(new URL(out, `${SITE}/login`).origin, SITE, `${raw} -> ${out}`);
    }
  }
});

test("safeNextPath keeps same-site paths", () => {
  assert.equal(safeNextPath("/dashboard"), "/dashboard");
  assert.equal(safeNextPath("/links?tab=archived#top"), "/links?tab=archived#top");
  assert.equal(safeNextPath("/invite/abc123"), "/invite/abc123");
  assert.equal(safeNextPath("  /analytics/launch  "), "/analytics/launch");
  assert.equal(safeNextPath("/a/../links"), "/links");
});

// safeHref: stored URLs rendered as links

const { safeHref } = load("src/lib/safe-url.ts");

test("safeHref refuses script and other non-http schemes", () => {
  for (const raw of [
    "javascript:alert(1)",
    "JAVASCRIPT:alert(1)",
    " javascript:alert(1)",
    "\u00a0javascript:alert(1)",
    "\u0001javascript:alert(1)",
    "java\tscript:alert(1)",
    "java\nscript:alert(1)",
    "data:text/html,<script>alert(1)</script>",
    "vbscript:msgbox(1)",
    "blob:https://trims.app/2f1c",
    "file:///etc/passwd",
    "",
    "   ",
    null,
    undefined,
  ]) {
    assert.equal(safeHref(raw), undefined, JSON.stringify(raw));
  }
});

test("safeHref keeps http(s), mailto, tel and relative values unchanged", () => {
  for (const raw of [
    "https://example.com/a?b=c#d",
    "http://example.com",
    "mailto:team@example.com",
    "tel:+15551234567",
    "/links",
    "example.com/landing",
    "//cdn.example.com/x",
  ]) {
    assert.equal(safeHref(raw), raw);
  }
  assert.equal(safeHref("  https://example.com  "), "https://example.com");
});

test("whatever safeHref returns, a browser resolves to an allowed scheme", () => {
  const allowed = new Set(["http:", "https:", "mailto:", "tel:"]);
  const schemes = ["javascript", "JaVaScRiPt", "data", "vbscript", "blob", "file", "https", "mailto"];
  const noise = ["", " ", "\t", "\u0000", "\u001f", "\u00a0", "\n"];
  for (const s of schemes) {
    for (const n of noise) {
      const raw = `${n}${s.slice(0, 2)}${n}${s.slice(2)}:alert(1)`;
      const out = safeHref(raw);
      if (out !== undefined) {
        assert.ok(allowed.has(new URL(out, `${SITE}/links`).protocol), JSON.stringify(raw));
      }
    }
  }
});

// Security headers: the three copies must stay identical

const { SECURITY_HEADERS, applySecurityHeaders } = load("src/lib/security-headers.ts");

function pagesHeaders() {
  const out = [];
  let inAll = false;
  for (const line of readFileSync(resolve("public/_headers"), "utf8").split(/\r?\n/)) {
    if (/^\S/.test(line)) {
      inAll = line.trim() === "/*";
      continue;
    }
    const m = inAll && /^\s+([^:\s]+):\s*(.+?)\s*$/.exec(line);
    if (m) out.push([m[1], m[2]]);
  }
  return out;
}

test("security headers are identical in middleware, next.config.mjs and public/_headers", async () => {
  const fromLib = plain(SECURITY_HEADERS);
  const { default: nextConfig } = await import(new URL("../next.config.mjs", import.meta.url));
  const rule = (await nextConfig.headers()).find((r) => r.source === "/:path*");
  assert.ok(rule, "next.config.mjs has a /:path* headers rule");
  const fromNext = rule.headers.map(({ key, value }) => [key, value]);
  assert.deepEqual(fromNext, fromLib);
  assert.deepEqual(pagesHeaders(), fromLib);
});

test("anti-framing headers stay in place", () => {
  const map = new Map(SECURITY_HEADERS);
  assert.equal(map.get("X-Frame-Options"), "SAMEORIGIN");
  assert.match(map.get("Content-Security-Policy"), /(^|;\s*)frame-ancestors 'self'(;|$)/);
  assert.equal(map.get("X-Content-Type-Options"), "nosniff");
});

test("applySecurityHeaders fills gaps and keeps values already set", () => {
  const headers = new Headers({ "X-Frame-Options": "DENY" });
  applySecurityHeaders(headers);
  assert.equal(headers.get("X-Frame-Options"), "DENY");
  for (const [key, value] of SECURITY_HEADERS) {
    if (key !== "X-Frame-Options") assert.equal(headers.get(key), value);
  }
});

// forgetAccountData: nothing of the previous account survives

function fakeAccountState({ failing = [] } = {}) {
  const calls = [];
  const storage = new Map([["workspace-store", '{"state":{"activeWorkspaceId":"ws-a"},"version":0}']]);
  const modules = {
    "@/lib/store/workspace-store": {
      useWorkspaceStore: {
        setState: (s) => calls.push(["workspace.setState", s]),
        persist: { clearStorage: () => { calls.push(["workspace.clearStorage"]); storage.delete("workspace-store"); } },
      },
    },
    "@/lib/store": { useAppStore: { setState: (s) => calls.push(["app.setState", s]) } },
    "@/lib/store/realtime-store": {
      useRealtimeStore: {
        getState: () => ({
          clearEvents: () => calls.push(["realtime.clearEvents"]),
          setActiveCount: (n) => calls.push(["realtime.setActiveCount", n]),
        }),
      },
    },
    "@/lib/store/step-up-store": {
      useStepUpStore: { getState: () => ({ invalidate: () => calls.push(["stepUp.invalidate"]) }) },
    },
  };
  const context = {
    window: { localStorage: { removeItem: (k) => { calls.push(["localStorage.removeItem", k]); storage.delete(k); } } },
    require(id) {
      if (failing.includes(id)) throw new Error(`chunk failed: ${id}`);
      if (!(id in modules)) throw new Error(`unexpected require: ${id}`);
      return modules[id];
    },
  };
  const queryClient = { clear: () => calls.push(["queryClient.clear"]) };
  return { calls, storage, context, queryClient };
}

test("forgetAccountData clears the query cache, the stores and the persisted workspace", async () => {
  const { calls, storage, context, queryClient } = fakeAccountState();
  const { forgetAccountData } = load("src/lib/forget-account-data.ts", context);
  await forgetAccountData(queryClient);
  const names = calls.map((c) => c[0]);
  assert.equal(names[0], "queryClient.clear");
  assert.ok(names.includes("localStorage.removeItem"));
  assert.equal(storage.has("workspace-store"), false);
  const ws = calls.find((c) => c[0] === "workspace.setState")[1];
  assert.deepEqual(plain(ws), { activeWorkspace: null, workspaces: [], members: [], invitations: [], usageByWorkspace: {} });
  assert.ok(names.includes("workspace.clearStorage"));
  const app = calls.find((c) => c[0] === "app.setState")[1];
  assert.equal(app.activeWorkspace, null);
  assert.ok(names.includes("realtime.clearEvents"));
  assert.deepEqual(calls.find((c) => c[0] === "realtime.setActiveCount"), ["realtime.setActiveCount", 0]);
  assert.ok(names.includes("stepUp.invalidate"));
});

test("forgetAccountData resets what it can when one store fails to load", async () => {
  const { calls, context, queryClient } = fakeAccountState({ failing: ["@/lib/store"] });
  const { forgetAccountData } = load("src/lib/forget-account-data.ts", context);
  await forgetAccountData(queryClient);
  const names = calls.map((c) => c[0]);
  assert.ok(names.includes("queryClient.clear"));
  assert.ok(names.includes("workspace.setState"));
  assert.ok(names.includes("realtime.clearEvents"));
  assert.equal(names.includes("app.setState"), false);
});

// middleware

// Stand-in for next/server: records what the middleware asked for instead of
// running Next's router.
class FakeNextResponse {
  constructor(body, init = {}) {
    this.kind = "response";
    this.body = body;
    this.status = init.status ?? 200;
    this.headers = new Headers(init.headers);
    const deleted = [];
    this.cookies = { deleted, delete: (name) => deleted.push(name) };
  }
  static next(init) {
    return Object.assign(new FakeNextResponse(null), { kind: "next", init });
  }
  static redirect(url, status = 307) {
    return Object.assign(new FakeNextResponse(null, { status }), { kind: "redirect", url: String(url) });
  }
  static rewrite(url, init) {
    return Object.assign(new FakeNextResponse(null), { kind: "rewrite", url: String(url), init });
  }
}

function loadMiddlewareModule(env = {}, { jwtVerify = async () => ({}) } = {}) {
  const modules = {
    "next/server": { NextResponse: FakeNextResponse, NextRequest: class {} },
    jose: { jwtVerify },
    "@/lib/shortlink-routes": load("src/lib/shortlink-routes.ts", { process: { env } }),
    "@/lib/agent-content": load("src/lib/agent-content.ts"),
    "@/lib/security-headers": load("src/lib/security-headers.ts"),
    // Production keeps the edge header names in one module shared with src/edge-entry.ts.
    "@/lib/edge-forward": load("src/lib/edge-forward.ts"),
    "@/lib/server-api": load("src/lib/server-api.ts", { process: { env } }),
  };
  return load("src/middleware.ts", {
    process: { env },
    TextEncoder,
    require(id) {
      if (!(id in modules)) throw new Error(`unexpected require: ${id}`);
      return modules[id];
    },
  });
}

function loadMiddleware(env = {}) {
  return loadMiddlewareModule(env).middleware;
}

function fakeRequest(url, { method = "GET", headers = {}, cookies = {} } = {}) {
  const nextUrl = new URL(url);
  const h = new Headers(headers);
  if (!h.has("host")) h.set("host", nextUrl.host);
  return {
    method,
    url: nextUrl.href,
    nextUrl,
    headers: h,
    cookies: { get: (name) => (name in cookies ? { value: cookies[name] } : undefined) },
  };
}

// What the page renderer ends up seeing, applied the way next-on-pages 1.13
// applies middleware request headers: only listed headers change, and an empty
// value removes the header.
function headersAfterNextOnPages(original, init) {
  const out = new Headers(original);
  if (!init?.request?.headers) return out;
  for (const [key, value] of init.request.headers) {
    if (out.get(key) !== value) {
      if (value) out.set(key, value);
      else out.delete(key);
    }
  }
  return out;
}

const CRAFTED_CSP = `script-src 'nonce-a"src=//evil.example/x.js'`;

test("middleware blanks an inbound Content-Security-Policy before the page renders", async () => {
  const middleware = loadMiddleware();
  for (const header of ["content-security-policy", "content-security-policy-report-only"]) {
    const req = fakeRequest(`${SITE}/pricing`, { headers: { [header]: CRAFTED_CSP, "accept-language": "en" } });
    const res = await middleware(req);
    assert.equal(res.kind, "next");
    const forwarded = res.init.request.headers;
    // Listed with an empty value: Next's own server sets it to "" (no nonce) ...
    assert.equal(forwarded.get(header), "");
    // ... and next-on-pages deletes it.
    const seen = headersAfterNextOnPages(req.headers, res.init);
    assert.equal(seen.has(header), false, header);
    assert.equal(seen.get("accept-language"), "en");
    // The security headers still go on the response.
    assert.equal(res.headers.get("X-Frame-Options"), "SAMEORIGIN");
  }
});

test("middleware leaves ordinary requests alone", async () => {
  const middleware = loadMiddleware();
  const res = await middleware(fakeRequest(`${SITE}/pricing`, { headers: { accept: "text/html" } }));
  assert.equal(res.kind, "next");
  assert.equal(res.init, undefined);
});

test("short links forward only Cloudflare's client IP with the edge secret", async () => {
  const middleware = loadMiddleware({ EDGE_FORWARD_SECRET: "edge-secret-placeholder-0123456789" });

  // X-Real-IP is whatever the caller sent: no secret goes out, the visitor is redirected.
  const spoofed = await middleware(fakeRequest(`${SITE}/launch`, { headers: { "x-real-ip": "203.0.113.9" } }));
  assert.equal(spoofed.kind, "redirect");
  assert.equal(spoofed.status, 302);
  assert.equal(new URL(spoofed.url).pathname, "/launch");

  const real = await middleware(fakeRequest(`${SITE}/launch`, {
    headers: { "cf-connecting-ip": "198.51.100.7", "x-real-ip": "203.0.113.9", "x-trims-client-ip": "192.0.2.1" },
  }));
  assert.equal(real.kind, "rewrite");
  const sent = real.init.request.headers;
  assert.equal(sent.get("x-trims-client-ip"), "198.51.100.7");
  assert.equal(sent.get("x-trims-edge-secret"), "edge-secret-placeholder-0123456789");
});

test("a self-hosted build proxies short links to its own server", async () => {
  const middleware = loadMiddleware({
    NEXT_PUBLIC_API_SAME_ORIGIN: "true",
    BACKEND_URL: "http://server:8080",
    NEXT_PUBLIC_SITE_ORIGIN: "https://links.example.com",
  });
  // No edge secret and no Cloudflare header: still a rewrite, to the private address.
  const link = await middleware(fakeRequest("https://links.example.com/launch"));
  assert.equal(link.kind, "rewrite");
  assert.equal(new URL(link.url).origin, "http://server:8080");
  assert.equal(new URL(link.url).pathname, "/launch");
  // The password form posts through the same proxy.
  const post = await middleware(fakeRequest("https://links.example.com/password/abc", { method: "POST" }));
  assert.equal(post.kind, "rewrite");
  // The install's own domain is a platform host, so app pages stay app pages.
  const page = await middleware(fakeRequest("https://links.example.com/pricing"));
  assert.equal(page.kind, "next");
});

// Public API URLs in the documentation

test("documentation pages do not hard-code the hosted API", () => {
  for (const page of ["docs", "api-reference"]) {
    const source = readFileSync(resolve(`src/app/${page}/page.tsx`), "utf8");
    assert.doesNotMatch(source, /api\.trims\.app/, page);
  }
});

test("public API URLs use the configured installation", () => {
  const selfHosted = {
    NEXT_PUBLIC_API_SAME_ORIGIN: "true",
    NEXT_PUBLIC_SITE_ORIGIN: "https://links.example:8443/",
  };
  for (const [env, origin] of [
    [{}, "https://api.trims.app"],
    [selfHosted, "https://links.example:8443"],
    [{ ...selfHosted, NEXT_PUBLIC_API_URL: "https://api.example/" }, "https://api.example"],
  ]) {
    const seo = load("src/lib/seo.ts", { process: { env } });
    const backend = load("src/lib/backend.ts", {
      process: { env },
      require(id) {
        assert.equal(id, "./seo");
        return seo;
      },
    });
    assert.equal(backend.PUBLIC_API_ORIGIN, origin);
    assert.equal(backend.PUBLIC_API_BASE, `${origin}/api/v1`);
  }
});

// route params in API paths

test("campaign API paths keep a crafted id inside one path segment", async () => {
  const urls = [];
  const env = { NEXT_PUBLIC_API_URL: "https://api.example" };
  const seo = load("src/lib/seo.ts", { process: { env } });
  const backend = load("src/lib/backend.ts", {
    process: { env },
    require(id) {
      if (id === "./seo") return seo;
      throw new Error(`unexpected require: ${id}`);
    },
  });
  const { api } = load("src/lib/api.ts", {
    process: { env },
    FormData: class {},
    fetch: async (url) => {
      urls.push(url);
      return new Response(JSON.stringify({ campaign: {}, links: [], activity: [] }), { status: 200 });
    },
    Response,
    require(id) {
      if (id === "@/lib/backend") return backend;
      throw new Error(`unexpected require: ${id}`);
    },
  });
  const id = "../workspaces/ws-1";
  await api.campaigns.detail(id);
  await api.campaigns.update(id, { status: "paused" });
  await api.campaigns.delete(id);
  await api.campaigns.links(id);
  await api.campaigns.analytics(id);
  await api.campaigns.activity(id);
  await api.campaigns.attachLinks(id, ["l1"]);
  await api.campaigns.detachLink(id, "../../x");
  await api.campaigns.detachLinks(id, ["l1"]);
  urls.push(api.campaigns.exportUrl(id));
  assert.equal(urls.length, 10);
  for (const u of urls) {
    // The URL parser is what resolves "..": every request must still name a campaign.
    assert.match(new URL(u).pathname, /^\/api\/campaigns\/\.\.%2Fworkspaces%2Fws-1(\/|$)/, u);
  }
});

// Pages under a [param] folder must not put the raw param into a backend path.
// A static check, because these are React pages; the api.ts helpers they call
// are covered at runtime above.
function dynamicRoutePages(dir, inDynamic = false, out = []) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const p = join(dir, entry.name);
    if (entry.isDirectory()) {
      if (/^(bio|bio-render|og|link-in-bio)$/.test(entry.name)) continue; // out of scope
      dynamicRoutePages(p, inDynamic || entry.name.startsWith("["), out);
    } else if (inDynamic && /\.(tsx|ts)$/.test(entry.name)) {
      out.push(p);
    }
  }
  return out;
}

test("route params are encoded before they go into a backend path", () => {
  const files = dynamicRoutePages(resolve("src/app"));
  assert.ok(files.length >= 8, "found the dynamic route pages");
  const offenders = [];
  for (const file of files) {
    const src = readFileSync(file, "utf8");
    const names = [...src.matchAll(/const (\w+) = (?:String\()?\(?params\??\.\w+/g)].map((m) => m[1]);
    // An /api/ path, or anything handed to backendUrl(). Page paths such as
    // history.replaceState(`/d/${id}`) are navigation, not requests.
    const templates = [...src.matchAll(/(backendUrl\(\s*)?(`[^`]*`)/g)]
      .filter((m) => m[1] || m[2].includes("/api/"))
      .map((m) => m[2]);
    for (const name of names) {
      for (const t of templates) {
        if (t.includes("${" + name + "}")) offenders.push(`${file}: ${t}`);
      }
    }
  }
  assert.deepEqual(offenders, []);
});

// next.config.mjs

test("production builds do not let the image optimizer fetch localhost", async () => {
  const before = process.env.NODE_ENV;
  try {
    process.env.NODE_ENV = "production";
    const prod = (await import(new URL("../next.config.mjs?production", import.meta.url))).default;
    assert.equal(prod.images.remotePatterns.some((p) => p.hostname === "localhost"), false);
    process.env.NODE_ENV = "development";
    const dev = (await import(new URL("../next.config.mjs?development", import.meta.url))).default;
    assert.equal(dev.images.remotePatterns.some((p) => p.hostname === "localhost"), true);
  } finally {
    if (before === undefined) delete process.env.NODE_ENV;
    else process.env.NODE_ENV = before;
  }
});

test("a self-hosted build proxies OAuth to its own server", async () => {
  const before = process.env.CF_PAGES;
  delete process.env.CF_PAGES;
  try {
    const config = (await import(new URL("../next.config.mjs?self-hosted", import.meta.url))).default;
    const { beforeFiles } = await config.rewrites();
    const backend = (process.env.BACKEND_URL || "http://localhost:8080").replace(/\/+$/, "");
    const rule = beforeFiles.find((r) => r.source === "/oauth/:path*");
    assert.ok(rule, "next.config.mjs proxies /oauth/*");
    assert.equal(rule.destination, `${backend}/oauth/:path*`);
  } finally {
    if (before !== undefined) process.env.CF_PAGES = before;
  }
});

test("the API tokens page links to the spec the API serves", () => {
  const source = readFileSync(resolve("src/app/(dashboard)/api-tokens/page.tsx"), "utf8");
  assert.doesNotMatch(source, /href="\/openapi\.json"/);
  assert.match(source, /\$\{PUBLIC_API_BASE\}\/openapi\.json/);
});

// sign-in redirect keeps the query

test("a signed-out deep link keeps its query through sign-in, and stays on this site", async () => {
  const middleware = loadMiddleware();
  const res = await middleware(fakeRequest(`${SITE}/reports?open=rep-1&tab=sent`));
  assert.equal(res.kind, "redirect");
  const login = new URL(res.url);
  assert.equal(login.pathname, "/login");
  const next = login.searchParams.get("next");
  assert.equal(next, "/reports?open=rep-1&tab=sent");
  assert.equal(safeNextPath(next), "/reports?open=rep-1&tab=sent");

  // A query cannot turn the target into another origin.
  const odd = await middleware(fakeRequest(`${SITE}/links?u=//evil.example/x`));
  const oddNext = new URL(odd.url).searchParams.get("next");
  assert.equal(new URL(safeNextPath(oddNext), `${SITE}/login`).origin, SITE);

  // No query, no change.
  const plainRes = await middleware(fakeRequest(`${SITE}/links`));
  assert.equal(new URL(plainRes.url).searchParams.get("next"), "/links");
});

// __d domain hint comes from the edge only

const EDGE_ENV = { EDGE_FORWARD_SECRET: "edge-secret-placeholder-0123456789" };
const CF = { "cf-connecting-ip": "198.51.100.7" };
const hintOf = (res) => new URL(res.url).searchParams.get("__d");

test("a short link on a platform host drops a visitor-supplied __d", async () => {
  const middleware = loadMiddleware(EDGE_ENV);
  // Rewrite path: the request reaches the backend with the edge secret attached.
  const proxied = await middleware(fakeRequest(`${SITE}/launch?__d=brand.example&utm_source=news`, { headers: CF }));
  assert.equal(proxied.kind, "rewrite");
  assert.equal(proxied.init.request.headers.get("x-trims-edge-secret"), EDGE_ENV.EDGE_FORWARD_SECRET);
  assert.equal(hintOf(proxied), null);
  assert.equal(new URL(proxied.url).searchParams.get("utm_source"), "news");
  // QR scans take the same path.
  const scan = await middleware(fakeRequest(`${SITE}/q/launch?__d=brand.example`, { headers: CF }));
  assert.equal(new URL(scan.url).pathname, "/q/launch");
  assert.equal(hintOf(scan), null);
  // Fallback redirect (no secret configured) too.
  const redirected = await loadMiddleware()(fakeRequest(`${SITE}/launch?__d=brand.example`));
  assert.equal(redirected.kind, "redirect");
  assert.equal(hintOf(redirected), null);
});

test("on a customer domain, __d is the host the request came in on", async () => {
  const middleware = loadMiddleware(EDGE_ENV);
  const res = await middleware(fakeRequest("https://brand.example/launch?__d=other.example", { headers: CF }));
  assert.equal(res.kind, "rewrite");
  assert.deepEqual(new URL(res.url).searchParams.getAll("__d"), ["brand.example"]);
  const plainRes = await middleware(fakeRequest("https://brand.example/launch", { headers: CF }));
  assert.equal(hintOf(plainRes), "brand.example");
});

test("backend-rendered pages get the same __d rule", async () => {
  const middleware = loadMiddleware(EDGE_ENV);
  const onPlatform = await middleware(fakeRequest(`${SITE}/password/abc?__d=brand.example`, { headers: CF }));
  assert.equal(onPlatform.kind, "rewrite");
  assert.equal(new URL(onPlatform.url).pathname, "/password/abc");
  assert.equal(hintOf(onPlatform), null);

  // The password form posts back to its own URL on the customer's domain.
  const post = await middleware(fakeRequest("https://brand.example/password/abc?__d=other.example", { method: "POST", headers: CF }));
  assert.equal(post.kind, "rewrite");
  assert.deepEqual(new URL(post.url).searchParams.getAll("__d"), ["brand.example"]);

  // Other query parameters are untouched.
  const report = await middleware(fakeRequest(`${SITE}/api/reports/0123abcd-0000-4000-8000-0123456789ab/download?format=zip&__d=x.example`, { headers: CF }));
  assert.equal(new URL(report.url).searchParams.get("format"), "zip");
  assert.equal(hintOf(report), null);
});

// middleware matcher

test("middleware runs for every page path, skipping only static files", () => {
  const { config } = loadMiddlewareModule();
  assert.equal(config.matcher.length, 1);
  // Next compiles the matcher with path-to-regexp, which keeps a parenthesised
  // group as written; anchoring it gives the same test as Next's.
  const runs = (path) => new RegExp(`^${config.matcher[0]}$`).test(path);
  for (const skipped of ["/_next/static/chunks/main.js", "/_next/image", "/favicon.ico", "/icon.svg", "/apple-icon.png"]) {
    assert.equal(runs(skipped), false, skipped);
  }
  for (const page of ["/", "/links", "/launch", "/d/abc.png", "/blog/post.webp", "/analytics/x.svg", "/a.b/c.png"]) {
    assert.equal(runs(page), true, page);
  }
});

// JWT gating when JWT_SECRET is set

// Only "good.jwt" verifies, the way jose rejects an expired or foreign token.
const jwtCalls = [];
const fakeJwtVerify = async (token, _key, options) => {
  jwtCalls.push({ token, options });
  if (token !== "good.jwt") throw new Error("ERR_JWT_EXPIRED");
  return { payload: {} };
};
const loadJwtMiddleware = () =>
  loadMiddlewareModule({ JWT_SECRET: "jwt-secret-placeholder" }, { jwtVerify: fakeJwtVerify }).middleware;

test("an expired access token with a refresh token loads the page instead of looping", async () => {
  const middleware = loadJwtMiddleware();
  const cookies = { auth_token: "expired.jwt", refresh_token: "opaque-refresh-value" };
  // The refresh token is not a JWT, so verifying it can never succeed. A redirect
  // here would be bounced back by the "already signed in" rule on /login.
  const page = await middleware(fakeRequest(`${SITE}/dashboard`, { cookies }));
  assert.equal(page.kind, "next");
  const onlyRefresh = await middleware(fakeRequest(`${SITE}/links`, { cookies: { refresh_token: "opaque-refresh-value" } }));
  assert.equal(onlyRefresh.kind, "next");
  const valid = await middleware(fakeRequest(`${SITE}/links`, { cookies: { auth_token: "good.jwt" } }));
  assert.equal(valid.kind, "next");
  // Only the access token is ever verified, and only as HS256.
  assert.ok(jwtCalls.length > 0);
  for (const call of jwtCalls) {
    assert.notEqual(call.token, "opaque-refresh-value");
    assert.deepEqual(plain(call.options), { algorithms: ["HS256"] });
  }
});

test("an invalid access token with nothing to refresh it goes to sign-in, keeping the way back", async () => {
  const middleware = loadJwtMiddleware();
  const res = await middleware(fakeRequest(`${SITE}/reports?open=rep-1`, { cookies: { auth_token: "expired.jwt" } }));
  assert.equal(res.kind, "redirect");
  const login = new URL(res.url);
  assert.equal(login.pathname, "/login");
  assert.equal(login.searchParams.get("next"), "/reports?open=rep-1");
  assert.deepEqual(res.cookies.deleted, ["auth_token"]);
  // The login page is then shown, not bounced back to the dashboard.
  const next = await middleware(fakeRequest(res.url));
  assert.equal(next.kind, "next");
});
