import { cn } from "@/lib/utils";

/**
 * TRIMS brand mark.
 *
 * Concept: "the shorten stack": three descending indigo bars that step down
 * in width (long URL -> short link). Geometric, unique, reads at 16px
 * (favicon) and 512px (splash), and pairs with the wordmark. The same
 * three-bar glyph is redrawn with HTML/CSS in the transactional emails so
 * the identity is consistent in the inbox.
 */
export function LogoMark({
  size = 32,
  className,
  decorative = false,
}: {
  size?: number;
  className?: string;
  /**
   * Set when the "TRIMS" wordmark sits next to the mark. The mark is otherwise named
   * "TRIMS" too, so a screen reader read every header link as "TRIMS TRIMS".
   */
  decorative?: boolean;
}) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 48 48"
      fill="none"
      xmlns="http://www.w3.org/2000/svg"
      className={className}
      aria-hidden={decorative || undefined}
      role={decorative ? undefined : "img"}
      aria-label={decorative ? undefined : "TRIMS"}
    >
      {/* Descending "shorten" bars in --brand, so the mark is ink on white and off-white on black,
          and follows the theme with the rest of the product. */}
      <rect x="6" y="12" width="36" height="7" rx="3.5" fill="var(--brand)" />
      <rect x="6" y="23.5" width="24" height="7" rx="3.5" fill="var(--brand)" />
      <rect x="6" y="35" width="13" height="7" rx="3.5" fill="var(--brand)" />
    </svg>
  );
}

/**
 * Full lockup: mark + "TRIMS" wordmark. Use in headers, auth screens, nav.
 */
export function Logo({
  size = 30,
  className,
  wordmarkClassName,
  showWordmark = true,
}: {
  size?: number;
  className?: string;
  wordmarkClassName?: string;
  showWordmark?: boolean;
}) {
  return (
    <span className={cn("inline-flex items-center gap-2.5", className)}>
      <LogoMark size={size} decorative={showWordmark} />
      {showWordmark && (
        <span
          className={cn(
            "font-bold tracking-[0.16em] text-[var(--text-100)] select-none",
            wordmarkClassName
          )}
          style={{ fontSize: Math.round(size * 0.56) }}
        >
          TRIMS
        </span>
      )}
    </span>
  );
}
