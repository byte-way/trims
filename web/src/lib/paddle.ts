// Paddle.js (Billing v2) checkout helper.
//
// Checkout runs client-side in an overlay; the Paddle webhook
// (/api/billing/paddle/webhook) confirms the subscription and sets the workspace
// plan.
//
// Env, all optional:
//   NEXT_PUBLIC_PADDLE_ENV           "sandbox" | "production" (default: from the
//                                    hostname, see resolvePaddleEnv)
//   NEXT_PUBLIC_PADDLE_CLIENT_TOKEN  client-side token (test_... / live_...)
//   NEXT_PUBLIC_PADDLE_PRICE_{PRO,INT,ADV}_{MONTHLY,ANNUAL}  price overrides
//   NEXT_PUBLIC_PADDLE_DISCOUNT_FOUNDING  dsc_... for the founding offer
//   NEXT_PUBLIC_FOUNDING_PRICE            monthly figure that discount produces
//
// NEXT_PUBLIC_* values are inlined at build time, and the hosted Pages build gets
// no build-time variables, so the trims.app values are defaults in source and the
// env vars override them. That is safe only for publishable values like the
// client token and price ids. The API key and the webhook secret must never
// appear in a NEXT_PUBLIC_ variable or in this file.

/* eslint-disable @typescript-eslint/no-explicit-any */

// Live Pro price IDs (public identifiers, safe to ship). Env overrides still win.
// $19/month and $180/year - the amounts the pricing page advertises.
export const PADDLE_PRICES = {
  proMonthly: process.env.NEXT_PUBLIC_PADDLE_PRICE_PRO_MONTHLY || "pri_01kxx6ygmk3d0bfnakwqxtbm85",
  proAnnual: process.env.NEXT_PUBLIC_PADDLE_PRICE_PRO_ANNUAL || "pri_01kxx70vde36ht7fbg671xp99n",
  businessMonthly: process.env.NEXT_PUBLIC_PADDLE_PRICE_INT_MONTHLY || "pri_01m7wfme5sdjyat066s3batjrw",
  businessAnnual: process.env.NEXT_PUBLIC_PADDLE_PRICE_INT_ANNUAL || "pri_01m7wfpkkkr8j351vn5n92s5cb",
  premiumMonthly: process.env.NEXT_PUBLIC_PADDLE_PRICE_ADV_MONTHLY || "pri_01m7wfvjz1sdgfc7ptpesqekn2",
  premiumAnnual: process.env.NEXT_PUBLIC_PADDLE_PRICE_ADV_ANNUAL || "pri_01m7wfxvb2vtg8cyk330k43ayf",
} as const;

// Live client-side token. Publishable by design: Paddle.js needs it in the
// browser, so it ships in the bundle whatever we do. It can only open a checkout
// - it cannot read or modify the account.
const PADDLE_CLIENT_TOKEN_FALLBACK = "live_75c219889b8014893c6b473329f";

/** The client-side token this build will use. Env override wins. */
function paddleClientToken(): string {
  return (
    (process.env.NEXT_PUBLIC_PADDLE_CLIENT_TOKEN || "").trim() ||
    PADDLE_CLIENT_TOKEN_FALLBACK
  );
}

declare global {
  interface Window {
    Paddle?: any;
  }
}

/**
 * Which Paddle environment to talk to, derived from the hostname like
 * resolveApiOrigin() in src/lib/backend.ts. A fixed "sandbox" default would break
 * live checkouts, and a fixed "production" default would take real money from a
 * local test. The env var still wins when set.
 */
function resolvePaddleEnv(): "sandbox" | "production" {
  const explicit = (process.env.NEXT_PUBLIC_PADDLE_ENV || "").trim().toLowerCase();
  if (explicit === "production" || explicit === "sandbox") return explicit;
  if (typeof window !== "undefined") {
    const h = window.location.hostname;
    if (h === "localhost" || h === "127.0.0.1") return "sandbox";
    return "production";
  }
  // Server-side render: nothing opens a checkout here, and the real decision is
  // made in the browser.
  return "sandbox";
}

let scriptPromise: Promise<void> | null = null;
let initialized = false;

function loadPaddleScript(): Promise<void> {
  if (typeof window === "undefined") return Promise.resolve();
  if (window.Paddle) return Promise.resolve();
  if (scriptPromise) return scriptPromise;
  scriptPromise = new Promise<void>((resolve, reject) => {
    const s = document.createElement("script");
    s.src = "https://cdn.paddle.com/paddle/v2/paddle.js";
    s.async = true;
    s.onload = () => resolve();
    s.onerror = () => reject(new Error("Failed to load Paddle.js"));
    document.head.appendChild(s);
  });
  return scriptPromise;
}

/** True when a client token is configured (billing is enabled). */
export function isPaddleConfigured(): boolean {
  return paddleClientToken().length > 0;
}

async function ensurePaddle(): Promise<any> {
  const token = paddleClientToken();
  if (!token) throw new Error("Billing is not configured yet.");
  await loadPaddleScript();
  const Paddle = window.Paddle;
  if (!Paddle) throw new Error("Paddle failed to load.");
  if (!initialized) {
    if (resolvePaddleEnv() !== "production") Paddle.Environment.set("sandbox");
    Paddle.Initialize({ token });
    initialized = true;
  }
  return Paddle;
}

export interface CheckoutOptions {
  priceId: string;
  workspaceId: string;
  plan: string;
  email?: string;
  /**
   * Paddle discount id (dsc_...) to pre-apply, for the founding-user offer (see
   * src/lib/founding-offer.ts). Omitted when none is configured, so checkout uses
   * list price.
   */
  discountId?: string;
}

/** Opens the Paddle overlay checkout for a single subscription price. */
export async function openPaddleCheckout(opts: CheckoutOptions): Promise<void> {
  const Paddle = await ensurePaddle();
  Paddle.Checkout.open({
    items: [{ priceId: opts.priceId, quantity: 1 }],
    ...(opts.email ? { customer: { email: opts.email } } : {}),
    ...(opts.discountId ? { discountId: opts.discountId } : {}),
    customData: { workspace_id: opts.workspaceId, plan: opts.plan },
    settings: {
      displayMode: "overlay",
      theme: "dark",
      // /billing reads ?upgraded=1, shows a confirmation and refetches the plan.
      successUrl:
        typeof window !== "undefined"
          ? `${window.location.origin}/billing?upgraded=1`
          : undefined,
    },
  });
}
