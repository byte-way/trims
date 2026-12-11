import { LegalShell, LP, LUL, LLi, LStrong, LCallout, type LegalSection } from "@/components/legal/legal-shell";
import { pageMetadata } from "@/lib/seo";

// Refund policy.
//
// Its own page rather than a clause inside /terms because payment processors ask
// for a dedicated, linkable refund policy URL during onboarding, and a buyer
// wondering "can I get my money back" should not have to read a terms document to
// find out.
//
// Keep in step with:
//   * the "Plans, billing & renewals" section of src/app/terms/page.tsx
//   * the guarantee advertised on /pricing, the homepage and the upgrade modal
// Those three disagreeing is worse than any one of them being ungenerous.

export const metadata = pageMetadata({
  title: "Refund policy",
  description:
    "30-day money-back guarantee on paid TRIMS plans. How to request a refund, what's covered, and how long it takes.",
  path: "/refunds",
});

const sections: LegalSection[] = [
  { id: "guarantee", title: "30-day money-back guarantee", body: (
    <>
      <LP>If you are not happy with a paid TRIMS plan, contact us within <LStrong>30 days</LStrong> of the charge and we will refund it in full. You do not need to give a reason.</LP>
      <LCallout title="How to ask">
        Email <a href="mailto:info@trims.app" className="font-semibold text-[var(--brand-soft)] hover:underline">info@trims.app</a> from the address on your account, or use the <a href="/contact" className="font-semibold text-[var(--brand-soft)] hover:underline">contact form</a>. Tell us the email you signed up with. That is all we need.
      </LCallout>
    </>
  )},
  { id: "covered", title: "What the guarantee covers", body: (
    <>
      <LUL>
        <LLi><LStrong>Your first payment on a plan</LStrong>: monthly or annual, refunded in full within 30 days.</LLi>
        <LLi><LStrong>Accidental duplicate charges</LStrong>: refunded whenever they happen, not only inside the 30 days.</LLi>
        <LLi><LStrong>Charges after a cancellation</LStrong>: if we billed you after you cancelled, that is our mistake and we refund it.</LLi>
      </LUL>
      <LP>Later renewals are not covered by the guarantee. You can cancel at any time from billing settings to stop future charges, and you keep access until the end of the period you have already paid for. If a renewal genuinely caught you out, write to us anyway. We would rather sort it out than argue about it.</LP>
      <LP>Nothing here limits refund or cancellation rights you have under the consumer law of your own country, including the EU and UK right of withdrawal.</LP>
    </>
  )},
  { id: "process", title: "How refunds are paid", body: (
    <>
      <LP>Paddle is our Merchant of Record. They take the payment, issue your invoice and process the refund, so the money returns to the same card, PayPal account or wallet you paid with, and Paddle is the name you will see on the statement.</LP>
      <LUL>
        <LLi>We respond to refund requests within <LStrong>2 business days</LStrong>.</LLi>
        <LLi>Once approved, the money typically lands in <LStrong>5 to 10 business days</LStrong>, depending on your bank.</LLi>
        <LLi>Any tax collected on the original payment is refunded with it.</LLi>
      </LUL>
    </>
  )},
  { id: "after", title: "What happens to your account", body: (
    <>
      <LP>A refund ends the paid subscription. The workspace moves to the Free plan rather than being deleted, so you keep everything Free includes.</LP>
      <LUL>
        <LLi><LStrong>Your links keep working.</LStrong> Every short link and QR code you have already shared carries on redirecting. We do not break links, on any plan, ever.</LLi>
        <LLi>Analytics history narrows to the Free window of 30 days. Older data is not deleted while your account exists, and it becomes visible again if you upgrade later.</LLi>
        <LLi>Paid-only features stop being available: advanced analytics, the API, team seats, and custom domains beyond the first.</LLi>
      </LUL>
      <LP>You are welcome back at any time. Subscribing again restores everything.</LP>
    </>
  )},
  { id: "limits", title: "Limits", body: (
    <>
      <LP>We will decline a refund where the account has been used in breach of our <a href="/terms" className="font-semibold text-[var(--brand-soft)] hover:underline">Terms of Service</a>: links used for phishing, malware or spam, for example. In those cases the account is suspended and the fee is not returned.</LP>
      <LP>We also do not refund the same customer repeatedly on the same plan. The guarantee exists so you can try TRIMS without risk, not as a way to use it for free.</LP>
    </>
  )},
  { id: "questions", title: "Questions", body: (
    <LP>Ask before you buy if anything here is unclear: <a href="mailto:info@trims.app" className="font-semibold text-[var(--brand-soft)] hover:underline">info@trims.app</a>. We would rather answer a question than process a refund.</LP>
  )},
];

export default function RefundsPage() {
  return (
    <LegalShell
      eyebrow="Legal"
      title="Refund policy"
      intro="A 30-day money-back guarantee on paid plans. If TRIMS is not right for you, tell us within 30 days and we refund the charge in full."
      updated="August 12, 2026"
      sections={sections}
    />
  );
}
