/**
 * Decides whether a path is a short link.
 *
 * src/middleware.ts proxies matches to the Go redirect origin, so the visitor sees
 * one 302 instead of two. The lists must be exact: the Go backend also answers
 * /pricing, /docs and /login with fallback pages, so a list one segment too broad
 * would serve those from the backend instead of the Next app.
 */

/** Platform-owned hosts. On these, only non-reserved single-segment paths are short links. */
const PLATFORM_HOSTS = [
  "trims.app",
  "www.trims.app",
  "api.trims.app",
  "localhost",
  "127.0.0.1",
] as const;

/**
 * Every top-level route the Next app owns. A single-segment path matching one of
 * these is a page, never a short link. Add new top-level routes here, or they
 * will resolve as short codes.
 */
const RESERVED_SEGMENTS = [
  // marketing / static
  "about", "admin", "api-reference", "blog", "careers", "contact", "d", "docs",
  "features", "gdpr", "invite", "onboarding", "pricing", "privacy", "refunds",
  "security", "terms",
  // auth
  "2fa-recover", "forgot-password", "login", "magic-link", "reset-password",
  "signup", "verify-2fa", "verify-email",
  // dashboard
  "analytics", "api-tokens", "attribution", "audit-logs", "billing", "campaigns",
  "connect", "conversions", "customers", "dashboard", "dashboards", "embed", "help",
  "integrations", "links", "notifications", "pixels", "qr", "reports", "settings",
  "team", "webhooks", "workflows",
  // share + infra
  "s", "api", "_next", "_vercel", "cdn-cgi", "t.js",
  // Interstitials rendered by the Go backend and proxied by src/middleware.ts.
  // Without "warning" here, /warning would be treated as a short code. "password"
  // mirrors the backend's own reserved words.
  "password", "warning",
] as const;

/**
 * Routes that are never a short link, on any hostname.
 *
 * Reserved segments apply only on PLATFORM_HOSTS; every other host is treated as
 * a customer domain where any single-segment path is a short link. A host that
 * serves this app but is not listed (a Pages deployment URL, a preview alias)
 * would then send /signup to /link/not-found. No custom domain needs an alias
 * called "login" or "signup", so these win everywhere. Marketing segments stay
 * host-scoped so a customer can still use /blog or /pricing on their own domain.
 */
const ALWAYS_RESERVED = new Set<string>([
  "2fa-recover", "forgot-password", "login", "magic-link", "reset-password",
  "signup", "verify-2fa", "verify-email",
  "dashboard", "onboarding", "settings",
  "api", "_next", "_vercel", "cdn-cgi",
]);

const RESERVED = new Set<string>(RESERVED_SEGMENTS);
const PLATFORM = new Set<string>(PLATFORM_HOSTS);

/**
 * Shape a short code or custom alias may take: permissive, since users pick their
 * own aliases, but no dots (robots.txt, *.png) and no path separators.
 */
const SHORT_CODE_PATTERN = /^[A-Za-z0-9_-]{1,64}$/;

function hostnameOf(origin: string | undefined): string {
  try {
    return origin ? new URL(origin).hostname.toLowerCase() : "";
  } catch {
    return "";
  }
}

// A self-hosted build's own hostname: PUBLIC_URL, baked in by web/Dockerfile.
const SITE_HOSTNAME = hostnameOf(process.env.NEXT_PUBLIC_SITE_ORIGIN);

export function isPlatformHost(host: string): boolean {
  const h = host.split(":")[0].toLowerCase();
  if (PLATFORM.has(h) || (SITE_HOSTNAME !== "" && h === SITE_HOSTNAME)) return true;
  // Hostnames that serve this app but are not listed above: any trims.app
  // subdomain, and Cloudflare Pages deployment and preview URLs, whose subdomain is
  // a build hash.
  return h === "trims.app" || h.endsWith(".trims.app") || h.endsWith(".pages.dev");
}

function isReservedSegment(segment: string): boolean {
  return RESERVED.has(segment.toLowerCase());
}

/**
 * Returns the short code for a request path, or null for an app route or a path
 * that is not short-link shaped. On a platform host reserved segments are pages;
 * on a custom domain every single-segment path is a short link.
 */
export function shortCodeFor(pathname: string, host: string): string | null {
  const segments = pathname.split("/").filter(Boolean);
  if (segments.length !== 1) return null;

  const seg = segments[0];
  if (seg.includes(".")) return null; // asset-like
  if (!SHORT_CODE_PATTERN.test(seg)) return null;
  // Auth and app-shell routes first, so an unrecognised Host can never turn
  // /signup or /login into a short-code lookup.
  if (ALWAYS_RESERVED.has(seg.toLowerCase())) return null;
  if (isPlatformHost(host) && isReservedSegment(seg)) return null;

  return seg;
}

/**
 * The path prefix a QR code encodes. The parser, the middleware target and the Go
 * redirect handler must all agree on it, or scans 404 while clicks keep working.
 */
export const SCAN_PREFIX = "q";

/**
 * Returns the short code for a QR scan path (`/q/<alias>`), or null.
 *
 * shortCodeFor rejects anything longer than one segment, so scan paths need their
 * own parser. A scan carries no referrer and looks like a typed address, so the
 * prefix is the only signal and must reach the backend intact. Reserved segments
 * are not checked on the inner alias: `/q/help` is a scan of a link called "help".
 */
export function scanCodeFor(pathname: string, _host: string): string | null {
  const segments = pathname.split("/").filter(Boolean);
  if (segments.length !== 2) return null;
  if (segments[0].toLowerCase() !== SCAN_PREFIX) return null;

  const seg = segments[1];
  if (seg.includes(".")) return null; // asset-like
  if (!SHORT_CODE_PATTERN.test(seg)) return null;

  return seg;
}
