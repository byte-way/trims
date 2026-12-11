/**
 * One palette for the marketing surface. Most entries point at the app's design
 * tokens in globals.css. The four accent colours are literals, because inline
 * styles and arbitrary Tailwind values use them with an alpha modifier, which a
 * CSS variable cannot carry.
 */
export const C = {
  paper: "var(--bg-base)",
  paper2: "var(--bg-elevated)",
  card: "var(--bg-overlay)",
  ink: "var(--text-100)",
  ink2: "var(--text-200)",
  ink3: "var(--text-300)",
  line: "var(--border-strong)",
  /** Hairline borders and dividers. */
  hairline: "var(--border-subtle)",
  brand: "var(--brand)",
  brandD: "var(--brand-hover)",
  /** Lighter brand tint used for accents on dark panels. */
  brandL: "var(--brand-soft)",
  coral: "#F0603B",
  mint: "#12B886",
  amber: "#EBA53B",
  sky: "#2CA9E1",
} as const;

/**
 * Display and UI type for the marketing surface. Both resolve to Plus Jakarta
 * Sans, the one text face for the whole product. The two names stay because
 * about 200 places on the marketing pages use them.
 */
export const serif = { fontFamily: "var(--font-jakarta), ui-sans-serif, system-ui" } as const;
export const grotesk = { fontFamily: "var(--font-jakarta), ui-sans-serif, system-ui" } as const;
