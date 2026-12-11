/**
 * "example.com/page" is how most people type a link, but the server accepts only
 * http(s) URLs and answered with `only http:// and https:// URLs are allowed (got "")`,
 * after the browser's own type="url" check had already refused it with "Please
 * enter a URL". A missing scheme now becomes https://.
 *
 * Anything that names a scheme is sent as typed, so the server still sees, and
 * rejects, javascript:, data: and the rest. "host:port/path" has no "//" after the
 * colon and is not a known scheme, so it is treated as a host and gets https://.
 *
 * Used by the homepage quick shortener and onboarding's first-link step.
 * Tested by with-scheme.test.mjs (node --test).
 */
export function withScheme(raw: string): string {
  const v = raw.trim();
  if (!v || /^[a-z][a-z0-9+.-]*:\/\//i.test(v) || /^(mailto|javascript|data|vbscript|tel|file|ftp|blob):/i.test(v)) return v;
  return `https://${v}`;
}
