/**
 * Returns `raw` when it is safe to use as an href or to pass to window.open,
 * otherwise undefined.
 *
 * Safe means the browser will treat it as an http(s), mailto: or tel: link.
 * Anything that parses to another scheme (javascript:, data:, vbscript:, blob:,
 * file:) is refused. React 18 renders a javascript: href as given, and clicking
 * it runs the script on this origin with the signed-in user's session, so a URL
 * that a teammate, an import or an integration stored must not reach an href
 * unchecked. The server validates most of these fields; this is the last check
 * before the browser.
 *
 * Relative paths resolve to https: and pass, so a value that was harmless before
 * renders exactly as it did.
 *
 * Parsed with the whatwg URL parser rather than a prefix match: the parser drops
 * leading spaces and control characters and removes tabs and newlines anywhere,
 * so " javascript:", "java\tscript:" and "JAVASCRIPT:" all reach the protocol a
 * browser would see. The admin console has its own stricter safeHref
 * (components/admin/ui.tsx) that also refuses relative values.
 */
const SAFE_PROTOCOLS = new Set(["http:", "https:", "mailto:", "tel:"]);

export function safeHref(raw: string | null | undefined): string | undefined {
  const s = (raw ?? "").trim();
  if (!s) return undefined;
  try {
    return SAFE_PROTOCOLS.has(new URL(s, "https://placeholder.invalid/").protocol) ? s : undefined;
  } catch {
    return undefined;
  }
}
