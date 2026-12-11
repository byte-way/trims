import { SCAN_PREFIX } from "./shortlink-routes";

/**
 * The part of a short link a user sees and types.
 *
 * A link has two identifiers:
 *
 *   shortCode  internal and globally unique, the key every analytics table is
 *              indexed on. Random, never changed.
 *   alias      the user-facing slug after the domain, and the only thing
 *              redirects match. Unique per (domain, alias).
 *
 * Without a custom alias they are equal. Use this for anything a user reads, and
 * shortCode for analytics routes and API calls keyed on it.
 */
function linkSlug(link: { alias?: string | null; shortCode?: string | null }): string {
  const alias = link.alias?.trim();
  if (alias) return alias;
  return link.shortCode?.trim() ?? "";
}

/**
 * The slug with a leading slash, for the `/my-alias` label used in list rows.
 */
export function linkSlugPath(link: { alias?: string | null; shortCode?: string | null }): string {
  const slug = linkSlug(link);
  return slug ? `/${slug}` : "";
}

/**
 * The user-facing slug of the link a QR code points at. In the QR list,
 * `shortCode` is the attached link's analytics key and `linkSlug` is its alias.
 */
export function attachedLinkSlug(qr: { linkSlug?: string | null; shortCode?: string | null }): string {
  return linkSlug({ alias: qr.linkSlug, shortCode: qr.shortCode });
}

/** Fields of a QR record (or link) that determine its public URL. */
export interface QRUrlSource {
  linkSlug?: string | null;
  shortCode?: string | null;
  url?: string | null;
  /** Attached link's custom-domain host from the QR list; "" for the platform domain. */
  linkDomain?: string | null;
  /** Same thing under the name the links list uses. */
  domain?: string | null;
}

/**
 * The origin a link is served from. A custom-domain link resolves only on its own
 * host, and aliases are unique per domain, so trims.app/<slug> could open someone
 * else's link.
 */
function linkOrigin(qr: Pick<QRUrlSource, "linkDomain" | "domain">, fallback = "https://trims.app"): string {
  const host = (qr.linkDomain ?? qr.domain ?? "").trim().replace(/^https?:\/\//i, "").replace(/\/+$/, "");
  return host ? `https://${host}` : fallback;
}

/**
 * The full short URL for a QR code: the attached link if there is one, otherwise the
 * QR's own destination. Uses the record's custom domain when it has one; `origin` is
 * only the platform fallback.
 */
export function qrTargetUrl(qr: QRUrlSource, origin = "https://trims.app"): string {
  const slug = attachedLinkSlug(qr);
  if (slug) return `${linkOrigin(qr, origin)}/${slug}`;
  return qr.url || origin;
}

/**
 * Converts a short link into the URL a QR code should encode.
 *
 *   https://trims.app/spring    ->  https://trims.app/q/spring
 *   https://go.acme.com/spring  ->  https://go.acme.com/q/spring
 *
 * Both reach the same destination; the backend records /q/ requests with
 * channel='qr'. That is the only way to tell a scan from a click, since a scan
 * carries no referrer. Idempotent, so /q/q/spring never happens, and an
 * unparseable value comes back unchanged rather than throwing.
 */
export function toScanUrl(shortUrl: string): string {
  const s = (shortUrl ?? "").trim();
  if (!s) return "";
  try {
    const u = new URL(s);
    const path = u.pathname.replace(/^\/+/, "");
    if (!path) return s;
    if (path === SCAN_PREFIX || path.startsWith(`${SCAN_PREFIX}/`)) return s;
    u.pathname = `/${SCAN_PREFIX}/${path}`;
    return u.toString();
  } catch {
    return s;
  }
}

/**
 * The URL a saved QR code's image should encode, as opposed to the URL to show or
 * copy. qrTargetUrl is for display and the clipboard, since a pasted /q/ link
 * would count web clicks as scans. Everything that renders a saved code (the
 * builder, list thumbnails, the ZIP export) should use this one.
 */
export function qrEncodedUrl(qr: QRUrlSource, origin = "https://trims.app"): string {
  return toScanUrl(qrTargetUrl(qr, origin));
}
