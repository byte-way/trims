// Founding-user offer: the first cohort of Pro subscribers pays a reduced rate.
//
// Paddle applies the discounts and enforces the redemption cap; checkout passes
// only a discount id. Each price has its own discount, because Paddle counts a
// recurring discount in billing periods, not months, and one 12-period discount
// would give annual subscribers twelve years off:
//
//   monthly  53% off $19/mo   for 12 billing periods  -> $8.93/mo
//   annual   40% off $180/yr  for 1 billing period    -> $108/yr = $9/mo
//
// The ids default in source, like the Paddle client token in src/lib/paddle.ts,
// because NEXT_PUBLIC_* values are inlined at build time. A discount id is public
// anyway: it travels from the browser to Paddle on every checkout.

/** Paddle discount for the monthly price. Empty disables the offer on monthly. */
const FOUNDING_DISCOUNT_MONTHLY =
  process.env.NEXT_PUBLIC_PADDLE_DISCOUNT_FOUNDING_MONTHLY ||
  "dsc_01kzv7pnva30qjz8nf30ygy084";

/** Paddle discount for the annual price. Empty disables the offer on annual. */
const FOUNDING_DISCOUNT_ANNUAL =
  process.env.NEXT_PUBLIC_PADDLE_DISCOUNT_FOUNDING_ANNUAL ||
  "dsc_01kzv80r8grmmwn995csqyb767";

/** Monthly figure both discounts produce, in USD. Keeps copy and charge in step. */
export const FOUNDING_MONTHLY_PRICE = Number(
  process.env.NEXT_PUBLIC_FOUNDING_PRICE || 9,
);

/** How many months the discounted rate lasts. */
export const FOUNDING_MONTHS = 12;
/**
 * Master switch for the founding offer. Off unless NEXT_PUBLIC_FOUNDING_OFFER=on.
 *
 * Off, every page shows list price and checkout charges the number on the card.
 * On, the plan picker, the sidebar hint, the /pricing banner and the checkout
 * discount all follow this one switch.
 */
const FOUNDING_OFFER_ENABLED =
  (process.env.NEXT_PUBLIC_FOUNDING_OFFER || "off").toLowerCase() === "on";

/**
 * The discount for a billing period. Paddle scopes each discount to one price and
 * refuses a mismatched id, so the wrong one is worse than none.
 */
export function foundingDiscountId(annual: boolean): string {
  return (annual ? FOUNDING_DISCOUNT_ANNUAL : FOUNDING_DISCOUNT_MONTHLY).trim();
}

/** True when the offer can be applied to the given billing period. */
export function isFoundingOfferActive(annual = false): boolean {
  return FOUNDING_OFFER_ENABLED && foundingDiscountId(annual).length > 0;
}

/** One-line offer label, e.g. "$9/mo for your first 12 months". */
export function foundingOfferLabel(): string {
  return `$${FOUNDING_MONTHLY_PRICE}/mo for your first ${FOUNDING_MONTHS} months`;
}
