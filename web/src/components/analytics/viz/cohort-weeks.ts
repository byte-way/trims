const DAY_MS = 24 * 60 * 60 * 1000;
const WEEK_MS = 7 * DAY_MS;

/**
 * The last week offset a cohort can have data for, worked out from its label.
 *
 * The cohort and retention endpoints return a full-length array for every
 * cohort, with 0 for the weeks it has not reached yet, so a cohort that started
 * last week would look as if it had lost every visitor in later weeks.
 *
 * Labels are the cohort's week start as YYYY-MM-DD (Postgres
 * DATE_TRUNC('week'), a Monday, on UTC days). Offset k has started once the
 * current UTC week is at least k weeks after it. Any other label returns null,
 * and callers then treat every week as reached.
 */
export function lastReachedWeek(label: string, now: Date = new Date()): number | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec((label ?? "").trim());
  if (!m) return null;
  const start = Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]));
  if (!Number.isFinite(start)) return null;
  const today = Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate());
  const mondayOffset = (new Date(today).getUTCDay() + 6) % 7; // 0 = Monday
  const thisWeek = today - mondayOffset * DAY_MS;
  if (start > thisWeek) return 0;
  return Math.floor((thisWeek - start) / WEEK_MS);
}
