import { NextRequest, NextResponse } from "next/server";
import { jwtVerify } from "jose";
import { isPlatformHost, shortCodeFor, scanCodeFor, SCAN_PREFIX } from "@/lib/shortlink-routes";
import { acceptsMarkdown, HOME_MARKDOWN, varyAccept } from "@/lib/agent-content";
import { applySecurityHeaders } from "@/lib/security-headers";
import { HEADER_CLIENT_IP, HEADER_EDGE_SECRET } from "@/lib/edge-forward";
import { SERVER_API_ORIGIN } from "@/lib/server-api";

// Every route rendered by the (dashboard) layout, plus onboarding. Keep it in
// sync with src/app/(dashboard)/ when routes are added, or the new page is
// reachable without a session.
const PROTECTED = [
  "/dashboard", "/links", "/analytics", "/campaigns", "/qr", "/reports", "/team",
  "/clients", "/settings", "/notifications", "/customers", "/conversions",
  "/pixels", "/dashboards", "/integrations", "/billing", "/audit-logs",
  "/api-tokens", "/webhooks", "/workflows", "/embed", "/onboarding",
  // These three are (dashboard) routes too.
  "/attribution", "/connect", "/help",
  // The operator console. Its API is enforced server-side; gating the page too
  // keeps a signed-out visitor from loading the console bundle at all.
  "/admin",
];
const AUTH_ONLY = ["/login", "/signup", "/forgot-password", "/verify-2fa"];

// The Go server, which owns the short-link redirect. On trims.app it is
// api.trims.app, behind Cloudflare.
const BACKEND = SERVER_API_ORIGIN;

// Self-hosted builds (web/Dockerfile) share one origin with the server, which
// sits on the private network behind them.
const SAME_ORIGIN = process.env.NEXT_PUBLIC_API_SAME_ORIGIN === "true";

// HEADER_EDGE_SECRET / HEADER_CLIENT_IP: see src/lib/edge-forward.ts.

// Resolved at build time by Next's DefinePlugin when the variable is present in
// the build environment (a plain text variable on Pages). A static
// member expression so it can be inlined.
const BUILD_TIME_EDGE_SECRET = process.env.EDGE_FORWARD_SECRET;

/**
 * Shared secret proving to the backend that a forwarded client IP came from us.
 *
 * Read at build time (inlined above, for a plain text variable) and at runtime
 * through nodejs_compat's process.env (for an encrypted secret), so it works
 * whichever way the variable was added on Pages. Without it, short links fall
 * back to a plain redirect: an unauthenticated proxy would corrupt visitor IP,
 * geo and VPN data, which is worse than one extra round trip.
 */
function edgeForwardSecret(): string {
  const env = process.env as Record<string, string | undefined>;
  return (BUILD_TIME_EDGE_SECRET || env["EDGE_FORWARD_SECRET"] || "").trim();
}

/**
 * Proxies a request to the Go origin so the response renders under this hostname.
 *
 * A self-hosted build always proxies; its server reads the visitor's address from
 * the X-Forwarded-For header set by the proxy in front of this app. On trims.app
 * the request is proxied when the shared secret is present, and otherwise falls
 * back to a redirect. `allowBody` is for the password form: non-GET methods
 * redirect with 307 so browsers keep the method and the body.
 */
function proxyToBackend(req: NextRequest, target: URL, allowBody = false): NextResponse {
  if (SAME_ORIGIN) return NextResponse.rewrite(target);
  const secret = edgeForwardSecret();
  // CF-Connecting-IP only. Cloudflare sets it on every request and overwrites a
  // value sent by the client. X-Real-IP is not a fallback: nothing in front of
  // this app sets it, so off Cloudflare it would be whatever the caller sent.
  const visitor = req.headers.get("cf-connecting-ip") || "";
  const isRead = req.method === "GET" || req.method === "HEAD";

  if (secret && visitor && (isRead || allowBody)) {
    const headers = new Headers(req.headers);
    // set(), not append(): overwrites anything a caller tried to inject.
    headers.set(HEADER_EDGE_SECRET, secret);
    headers.set(HEADER_CLIENT_IP, visitor);
    return NextResponse.rewrite(target, { request: { headers } });
  }

  return NextResponse.redirect(target, isRead ? 302 : 307);
}

/**
 * Pages the Go backend renders itself, proxied like short links. The backend
 * redirects to them with a relative Location (`/password/<code>`, `/warning?...`),
 * which resolves on this host, and proxying keeps the brand domain in the address
 * bar while a visitor types a password.
 */
const BACKEND_PAGES: RegExp[] = [
  /^\/password\/[A-Za-z0-9_-]{1,128}$/,
  /^\/warning$/,
  // The analytics report, also rendered by the backend. Proxying keeps it, and its
  // relative `?format=` download links, on this domain instead of the API host.
  // The id must look like a UUID: this pattern decides which paths are forwarded
  // with the edge secret, so a looser one would make the proxy a relay for
  // /api/reports/.
  /^\/api\/reports\/[0-9a-fA-F-]{8,64}\/download$/,
];

function backendPage(req: NextRequest, pathname: string, search: string, host: string): NextResponse | null {
  if (!BACKEND_PAGES.some((re) => re.test(pathname))) return null;
  const target = new URL(`${BACKEND}${pathname}${search}`);
  setDomainHint(target, host);
  // The password form POSTs back to its own URL, so bodies must pass through.
  return proxyToBackend(req, target, true);
}

/**
 * The edge, not the visitor, decides the `__d` domain hint. The backend trusts
 * the hint because it arrives with the edge secret, so any `__d` in the query is
 * dropped, and on a customer domain it is set to the host the request came in on.
 */
function setDomainHint(target: URL, host: string): void {
  target.searchParams.delete("__d");
  if (!isPlatformHost(host)) target.searchParams.set("__d", host);
}

/**
 * Short-link handling. With the secret configured, the request is rewritten to
 * the Go origin, so the visitor sees one redirect instead of two. Returns null for
 * a normal app route.
 */
function resolveShortLink(req: NextRequest, pathname: string, host: string, searchParams: URLSearchParams): NextResponse | null {
  // QR scans first. `/q/<alias>` has two segments, which shortCodeFor rejects, so
  // scans need this branch. The /q/ prefix is kept on the target, because it is how
  // the backend knows the request was a scan (channel='qr').
  const scanCode = scanCodeFor(pathname, host);
  const code = scanCode ?? shortCodeFor(pathname, host);
  if (!code) return null;

  const path = scanCode
    ? `${SCAN_PREFIX}/${encodeURIComponent(code)}`
    : encodeURIComponent(code);
  const target = new URL(`${BACKEND}/${path}`);
  searchParams.forEach((v, k) => target.searchParams.set(k, v));
  // On a custom domain, tell the backend which domain namespace to resolve against.
  // The rewrite forwards the original Host, but Host alone is ambiguous once a
  // customer domain is served through Pages, so keep the explicit hint.
  setDomainHint(target, host);

  return proxyToBackend(req, target);
}

/**
 * Request headers Next 14 reads a CSP nonce from.
 *
 * The App Router copies the nonce from the request's Content-Security-Policy
 * header into every script tag, and a crafted value breaks out of that attribute
 * (GHSA-ffhc-5mcf-pf4q, fixed in Next 15.5.16). This app uses no nonces, so the
 * headers are blanked. Blanked, not deleted: a header left out of middleware's
 * list would still reach the page, while next-on-pages and Next drop an empty one.
 */
const INBOUND_CSP_HEADERS = ["content-security-policy", "content-security-policy-report-only"];

function nextWithoutInboundCsp(req: NextRequest): NextResponse {
  if (!INBOUND_CSP_HEADERS.some((h) => req.headers.has(h))) return NextResponse.next();
  const headers = new Headers(req.headers);
  for (const h of INBOUND_CSP_HEADERS) {
    if (headers.has(h)) headers.set(h, "");
  }
  return NextResponse.next({ request: { headers } });
}

export async function middleware(req: NextRequest) {
  const { pathname, searchParams } = req.nextUrl;
  const host = (req.headers.get("host") || "").split(":")[0].toLowerCase();

  // acceptmarkdown.com negotiation for the public homepage. The ordinary HTML
  // response is unchanged; agents that explicitly prefer Markdown receive a
  // concise, fully linked representation with no JavaScript dependency.
  if (
    pathname === "/" && isPlatformHost(host) && !searchParams.has("login") &&
    acceptsMarkdown(req.headers.get("accept"))
  ) {
    return new NextResponse(HOME_MARKDOWN, {
      status: 200,
      headers: {
        "Content-Type": "text/markdown; charset=utf-8",
        "Cache-Control": "public, max-age=300",
        Vary: varyAccept(null),
      },
    });
  }

  // Short-link fast path: highest-volume traffic, handled before any auth work.
  const shortLink = resolveShortLink(req, pathname, host, searchParams);
  if (shortLink) return shortLink;

  // Interstitials the backend renders (password gate, malware warning). Checked
  // after short links because they are rarer, but before auth: a visitor opening
  // someone else's protected link has no session and must not be sent to /login.
  const fromBackend = backendPage(req, pathname, req.nextUrl.search, host);
  if (fromBackend) return fromBackend;

  // Fast cookie check: no network call, zero latency.
  const loggedOutMarker = req.cookies.get("trims_logged_out")?.value;
  if (loggedOutMarker && pathname === "/login") {
    const response = NextResponse.next();
    response.cookies.set("trims_logged_out", "", { path: "/", maxAge: 0 });
    return response;
  }
  // The Go backend sets "auth_token" (short-lived access token) on login, plus a
  // long-lived "refresh_token". Treat either as "logged in" for route gating: the
  // access token may have expired while the refresh token is still valid, and the
  // client refreshes. Real auth is always enforced by the backend.
  const token = loggedOutMarker
    ? undefined
    : (req.cookies.get("auth_token")?.value || req.cookies.get("refresh_token")?.value);

  // After OAuth callback: /?login=success -> redirect to dashboard
  if (pathname === "/" && searchParams.get("login") === "success") {
    if (token) {
      return NextResponse.redirect(new URL("/dashboard", req.url));
    }
    return NextResponse.redirect(new URL("/", req.url));
  }

  // Protect dashboard routes: validate JWT and redirect to login if invalid
  const isProtected = PROTECTED.some((p) => pathname === p || pathname.startsWith(p + "/"));
  if (isProtected) {
    if (!token) {
      const loginUrl = new URL("/login", req.url);
      // The query too, so a deep link such as /reports?open=<id> survives sign-in.
      // The login page passes it through safeNextPath, which keeps the query and
      // still refuses anything that leaves this origin.
      loginUrl.searchParams.set("next", pathname + req.nextUrl.search);
      return NextResponse.redirect(loginUrl);
    }

    // Check the JWT signature only when JWT_SECRET is set (same-origin deploys);
    // otherwise check that the cookie exists. The backend enforces real auth on every
    // /api and /auth request, so this is only UX gating.
    //
    // Only auth_token is a JWT, and the cookie outlives its 15-minute token. So a
    // failed check redirects only when there is no refresh token; with one, the page
    // loads and the client refreshes. Redirecting anyway would loop between /login
    // and /dashboard.
    const jwtSecret = process.env.JWT_SECRET;
    if (jwtSecret) {
      const access = req.cookies.get("auth_token")?.value;
      let accessValid = false;
      if (access) {
        try {
          // HS256 is what the backend signs with (internal/auth/handlers.go).
          await jwtVerify(access, new TextEncoder().encode(jwtSecret), { algorithms: ["HS256"] });
          accessValid = true;
        } catch {
          // expired, or signed with another key: handled below
        }
      }
      if (!accessValid && !req.cookies.get("refresh_token")?.value) {
        const loginUrl = new URL("/login", req.url);
        loginUrl.searchParams.set("next", pathname + req.nextUrl.search);
        const response = NextResponse.redirect(loginUrl);
        response.cookies.delete("auth_token");
        return response;
      }
    }
  }

  // Redirect signed-in users away from auth pages, unless the request has ?next=.
  // A cookie can outlive its session, and then this rule and the dashboard's guard
  // would bounce the visitor between /login and /dashboard forever.
  const isAuthOnly = AUTH_ONLY.some((p) => pathname === p || pathname.startsWith(p + "/"));
  if (isAuthOnly && token && !searchParams.has("next")) {
    return NextResponse.redirect(new URL("/dashboard", req.url));
  }

  const response = nextWithoutInboundCsp(req);
  if (pathname === "/" && isPlatformHost(host)) {
    response.headers.set("Vary", varyAccept(response.headers.get("Vary")));
  }
  // Worker-rendered pages do not get public/_headers on Cloudflare Pages, so the
  // security headers are set here as well.
  applySecurityHeaders(response.headers);
  return response;
}

export const config = {
  matcher: [
    // Image files are skipped only at the top level, where every static image lives.
    // Skipping any path ending in an image extension would let /d/x.png render
    // without this middleware, so without security headers and with the inbound CSP
    // header.
    "/((?!_next/static|_next/image|favicon.ico|[^/]+\\.(?:svg|png|jpg|jpeg|gif|webp)$).*)",
  ],
};
