import type { ReactNode } from "react";

/**
 * Collapses breakdown rows that render under the same label.
 *
 * Defence in depth for the referrer panels. The backend groups referrers by host, so
 * it should not emit two rows for one source, but the display label is derived in the
 * browser, and any dimension whose label is computed after grouping can produce
 * duplicates. Then the source's clicks would be split across rows, so no percentage
 * shown would be that source's real share.
 *
 * Rows are summed and re-sorted by value, keeping the first row's icon and href.
 */
export interface MergeableItem {
  id: string;
  label: string;
  value: number;
  icon?: ReactNode;
  href?: string;
  secondary?: string;
  onClick?: () => void;
}

export function mergeByLabel<T extends MergeableItem>(items: T[]): T[] {
  const byLabel = new Map<string, T>();

  for (const item of items) {
    const key = item.label.trim().toLowerCase();
    const existing = byLabel.get(key);
    if (existing) {
      // Sum, and keep the first row's presentation. Summing is correct because these
      // are disjoint counts of the same underlying source.
      existing.value += item.value;
      continue;
    }
    byLabel.set(key, { ...item });
  }

  return Array.from(byLabel.values()).sort((a, b) => b.value - a.value);
}
