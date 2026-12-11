/**
 * Browser safety headers for every page of the website.
 *
 * The Go API sent these but the website sent none, so another site could load the
 * dashboard in a hidden frame and trick a signed-in user into clicking
 * (clickjacking), while the public /security page promised CSP and X-Frame-Options.
 *
 * Kept narrow so nothing breaks:
 *   - frame-ancestors 'self' / SAMEORIGIN: only our own pages may frame us.
 *   - No script-src: Next's inline bootstrap scripts would need nonces first.
 *
 * Cloudflare Pages honours a different mechanism per kind of response, so the
 * same list lives in three places. Keep them identical:
 *   - next.config.mjs headers()      (next start, routed responses)
 *   - src/middleware.ts via this file (responses that pass through middleware)
 *   - public/_headers                 (static files served directly by Pages)
 */
export const SECURITY_HEADERS: ReadonlyArray<readonly [string, string]> = [
  ["X-Frame-Options", "SAMEORIGIN"],
  ["Content-Security-Policy", "frame-ancestors 'self'; base-uri 'self'; object-src 'none'"],
  ["X-Content-Type-Options", "nosniff"],
  ["Referrer-Policy", "strict-origin-when-cross-origin"],
  ["Permissions-Policy", "camera=(), microphone=(), geolocation=()"],
  ["Strict-Transport-Security", "max-age=31536000"],
];

/** Sets every security header on a response, keeping any value already there. */
export function applySecurityHeaders(headers: Headers): void {
  for (const [key, value] of SECURITY_HEADERS) {
    if (!headers.has(key)) headers.set(key, value);
  }
}
