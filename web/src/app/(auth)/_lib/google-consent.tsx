import Link from "next/link";

/**
 * Consent line shown under both Google buttons, matching production.
 *
 * A Google sign-in creates the account on first use, so the sign-in page needs the
 * same notice as sign-up. Continuing with Google is the agreement; the tick box on
 * the email form is never checked for it, so a Google sign-up never shows a
 * tick-box error.
 *
 * The button points at this line with aria-describedby, so a screen reader reads
 * the terms together with the button.
 */
export const GOOGLE_CONSENT_ID = "google-consent";

export function GoogleConsent() {
  return (
    <p id={GOOGLE_CONSENT_ID} className="text-center text-xs leading-relaxed text-[var(--text-300)]">
      By continuing with Google, you agree to the{" "}
      <Link href="/terms" className="text-[var(--text-100)] underline underline-offset-2 hover:no-underline">Terms of Service</Link>{" "}
      and{" "}
      <Link href="/privacy" className="text-[var(--text-100)] underline underline-offset-2 hover:no-underline">Privacy Policy</Link>.
    </p>
  );
}
