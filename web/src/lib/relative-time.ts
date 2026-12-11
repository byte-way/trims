/**
 * Bounded relative time for fixed-width table cells.
 *
 * Why this exists
 * date-fns formatDistanceToNow is the right function for prose and the wrong one for a
 * fixed-width cell. Its output length swings from "2d ago" to "less than a minute ago",
 * and the widest string it can produce is more than twice the narrowest. So a column
 * sized for the common case is overflowed by a row created seconds earlier, and because
 * these cells are right-aligned and nowrap, the overflow spills LEFT over the neighbouring
 * number. On the links table that rendered as "0ess than a minute ago" across the Clicks
 * column, with the clock icon pushed out of the cell entirely.
 *
 * Widening the column only moves the failure: "about 1 month ago" is nearly as long, and
 * any fixed width is a guess about a string this function does not bound.
 *
 * So the string is bounded instead. The longest output here is "12mo ago", which fits the
 * 100px cell with room over. Callers should still clip the cell (overflow-hidden) as a
 * second line of defence, because the bound is a promise this module makes rather than one
 * the type system enforces.
 *
 * The QR table solved this first with a local copy of this function. Two tables with the
 * same fixed-width column and the same data need the same answer, so it lives here now and
 * both import it: a second copy is how one of them drifts back.
 */
export function compactAge(iso: string): string {
  const then = new Date(iso).getTime();
  if (!Number.isFinite(then)) return "";
  const secs = Math.max(0, Math.round((Date.now() - then) / 1000));
  if (secs < 60) return "just now";
  const mins = Math.round(secs / 60);
  if (mins < 60) return `${mins}m ago`;
  const hours = Math.round(mins / 60);
  if (hours < 24) return `${hours}h ago`;
  const days = Math.round(hours / 24);
  if (days < 30) return `${days}d ago`;
  const months = Math.round(days / 30);
  if (months < 12) return `${months}mo ago`;
  return `${Math.round(months / 12)}y ago`;
}

/**
 * The same value without the "ago" suffix, for inline meta lines that already read as a
 * list of facts ("example.com · 12 clicks · 3d"). Kept beside compactAge so the two cannot
 * disagree about where a boundary falls.
 */
export function compactAgeShort(iso: string): string {
  const full = compactAge(iso);
  if (full === "just now") return "now";
  return full.replace(/ ago$/, "");
}
