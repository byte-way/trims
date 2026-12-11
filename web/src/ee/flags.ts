// White-label client dashboards are a commercial feature (see LICENSE.md in
// this folder). Their pages and menu entries exist only in builds made with
// NEXT_PUBLIC_WHITE_LABEL_ENABLED=true.
export const whiteLabelEnabled = process.env.NEXT_PUBLIC_WHITE_LABEL_ENABLED === "true";

const WHITE_LABEL_PATHS = ["/dashboards", "/settings/branding"];

/** Drops menu entries that point at white-label pages when the feature is off. */
export function withoutWhiteLabel<T extends { href: string }>(items: readonly T[]): T[] {
  if (whiteLabelEnabled) return [...items];
  return items.filter((item) => !WHITE_LABEL_PATHS.includes(item.href));
}
