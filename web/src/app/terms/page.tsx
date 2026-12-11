import { LegalShell, LP, LH, LUL, LLi, LStrong, LTable, LCallout, type LegalSection } from "@/components/legal/legal-shell";

const sections: LegalSection[] = [
  { id: "acceptance", title: "Acceptance of terms", body: (
    <>
      <LP>These Terms of Service (&ldquo;Terms&rdquo;) are a binding agreement between you and TRIMS (&ldquo;TRIMS&rdquo;, &ldquo;we&rdquo;, &ldquo;us&rdquo;) governing your access to and use of our link management platform, websites, APIs, and related services (the &ldquo;Services&rdquo;).</LP>
      <LP>By creating an account, clicking &ldquo;I agree&rdquo;, or using the Services, you accept these Terms. If you are using the Services on behalf of an organization, you represent that you have authority to bind that organization, and &ldquo;you&rdquo; refers to that organization.</LP>
      <LCallout title="Please read carefully">These Terms include important provisions such as limitations of liability and how disputes are resolved. If you do not agree, do not use the Services.</LCallout>
    </>
  )},
  { id: "definitions", title: "Definitions", body: (
    <LTable head={["Term", "Meaning"]} rows={[
      ["Account", "Your registered login and associated profile."],
      ["Workspace", "A container for links, domains, members, and billing."],
      ["Content", "URLs, aliases, QR designs, files, and other material you submit."],
      ["Link", "A short link created through the Services."],
      ["End user", "A person who clicks a link or otherwise interacts with your Content."],
      ["Plan", "The subscription tier that determines your features and limits."],
    ]} />
  )},
  { id: "accounts", title: "Accounts & eligibility", body: (
    <>
      <LP>You must be at least 16 years old (or the age of digital consent in your country) to use the Services.</LP>
      <LUL>
        <LLi>Provide accurate registration information and keep it up to date.</LLi>
        <LLi>You are responsible for safeguarding your credentials and all activity under your account.</LLi>
        <LLi>Enable two-factor authentication for sensitive workspaces; notify us promptly of any unauthorized use.</LLi>
        <LLi>One person or entity may not maintain multiple free accounts to circumvent plan limits.</LLi>
      </LUL>
    </>
  )},
  { id: "billing", title: "Plans, billing & renewals", body: (
    <>
      <LP>Paid plans are billed in advance on a monthly or annual cycle. Paddle acts as our Merchant of Record: they take the payment, issue the invoice, handle sales tax, and appear on your statement as the seller.</LP>
      <LUL>
        <LLi><LStrong>Renewal</LStrong>: subscriptions renew automatically until cancelled. You authorize us to charge your payment method each cycle.</LLi>
        <LLi><LStrong>Upgrades &amp; downgrades</LStrong>: changes take effect immediately; upgrades are prorated, and downgrades apply credit to future cycles.</LLi>
        <LLi><LStrong>Cancellation</LStrong>: cancel any time from billing settings; you keep access until the end of the paid period.</LLi>
        {/* Matches the 30-day money-back guarantee on the pricing page and the homepage. The terms
            must not disclaim a promise made in the buying flow. */}
        <LLi><LStrong>Refunds (30-day money-back guarantee)</LStrong>: if you are not happy with a paid plan, contact us within 30 days of the charge and we will refund it in full, no questions asked. This covers your first payment on a plan; later renewals are not refundable, though you can cancel at any time to stop future charges. Nothing here limits refund rights you have under local consumer law.</LLi>
        <LLi><LStrong>Taxes</LStrong>: prices exclude taxes, which are added where applicable.</LLi>
        <LLi><LStrong>Price changes</LStrong>: we may change prices with at least 30 days&apos; notice; changes apply at your next renewal.</LLi>
      </LUL>
      <LP>If a payment fails we do not cut you off straight away. The payment is retried over roughly two weeks and your plan stays active throughout, so an expired card or a bank hold does not interrupt your work. If every retry fails the subscription ends and the workspace returns to the Free plan. Your links keep redirecting either way.</LP>
    </>
  )},
  { id: "acceptable-use", title: "Acceptable use", body: (
    <>
      <LP>You agree not to use the Services to create, host, or link to content or to engage in conduct that is illegal or harmful. Prohibited uses include:</LP>
      <LUL>
        <LLi>Phishing, malware, spyware, or deceptive links designed to defraud or harm.</LLi>
        <LLi>Spam, unsolicited bulk messaging, or evading anti-abuse systems.</LLi>
        <LLi>Content that is illegal, infringing, defamatory, or that sexualizes minors.</LLi>
        <LLi>Harassment, hate speech, or incitement of violence.</LLi>
        <LLi>Cloaking links to disguise a malicious or policy-violating destination.</LLi>
        <LLi>Interfering with, overloading, or attempting to breach the Services or other users.</LLi>
        <LLi>Reverse engineering except to the extent permitted by applicable law.</LLi>
        <LLi>Reselling or white-labeling the Services except as expressly permitted by your plan.</LLi>
      </LUL>
      <LCallout title="Enforcement">We scan destinations for malware and may disable links or suspend accounts that violate this section, with or without notice depending on severity.</LCallout>
    </>
  )},
  { id: "content", title: "Your content & license", body: (
    <>
      <LP>You retain all rights to your Content. You grant us a worldwide, non-exclusive license to host, process, transmit, and display your Content solely to operate and improve the Services (for example, to resolve redirects and render analytics).</LP>
      <LP>You represent that you have the rights to your Content and that it does not violate these Terms or the rights of others. You are solely responsible for your Content and the destinations your links point to.</LP>
    </>
  )},
  { id: "ip", title: "Intellectual property", body: (
    <>
      <LP>The Services, including all software, designs, text, and trademarks (such as the TRIMS name and logo), are owned by us or our licensors and are protected by intellectual-property laws. We grant you a limited, revocable, non-transferable license to use the Services per these Terms.</LP>
      <LP>Feedback you send us may be used without restriction or obligation to you.</LP>
    </>
  )},
  { id: "api", title: "API & developer terms", body: (
    <>
      <LP>If you use our API, you additionally agree to:</LP>
      <LUL>
        <LLi>Keep API tokens confidential and rotate them if exposed.</LLi>
        <LLi>Respect rate limits and back off when you receive a <LStrong>429</LStrong> response.</LLi>
        <LLi>Not use the API to replicate the Services or build a competing product.</LLi>
        <LLi>Comply with scopes; request only the permissions your integration needs.</LLi>
      </LUL>
      <LP>We may change, deprecate, or version the API. We aim to give reasonable notice of breaking changes via the versioned path and changelog.</LP>
    </>
  )},
  { id: "third-party", title: "Third-party services", body: (
    <LP>The Services integrate with third parties (e.g. payment, analytics, and marketing tools) and may link to third-party sites. We are not responsible for third-party services or content, and your use of them is governed by their own terms.</LP>
  )},
  { id: "availability", title: "Availability & support", body: (
    <>
      <LP>We work hard to keep the Services fast and available, but we do not guarantee uninterrupted operation. We may perform maintenance and will aim to minimize disruption.</LP>
      <LP>Support levels vary by plan: email support on Free, priority email support on Pro and Business, and a dedicated success manager on Premium once it launches.</LP>
    </>
  )},
  { id: "disclaimers", title: "Disclaimers", body: (
    <LP>THE SERVICES ARE PROVIDED &ldquo;AS IS&rdquo; AND &ldquo;AS AVAILABLE&rdquo; WITHOUT WARRANTIES OF ANY KIND, WHETHER EXPRESS, IMPLIED, OR STATUTORY, INCLUDING IMPLIED WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE, AND NON-INFRINGEMENT. WE DO NOT WARRANT THAT THE SERVICES WILL BE ERROR-FREE OR UNINTERRUPTED, OR THAT ANALYTICS WILL BE COMPLETELY ACCURATE.</LP>
  )},
  { id: "liability", title: "Limitation of liability", body: (
    <>
      <LP>TO THE MAXIMUM EXTENT PERMITTED BY LAW, TRIMS WILL NOT BE LIABLE FOR ANY INDIRECT, INCIDENTAL, SPECIAL, CONSEQUENTIAL, OR PUNITIVE DAMAGES, OR ANY LOSS OF PROFITS, REVENUE, DATA, OR GOODWILL.</LP>
      <LP>OUR TOTAL LIABILITY FOR ANY CLAIM ARISING OUT OF OR RELATING TO THE SERVICES WILL NOT EXCEED THE GREATER OF (A) THE AMOUNTS YOU PAID US IN THE 12 MONTHS BEFORE THE EVENT GIVING RISE TO THE CLAIM, OR (B) USD $100.</LP>
    </>
  )},
  { id: "indemnification", title: "Indemnification", body: (
    <LP>You will defend, indemnify, and hold harmless TRIMS from claims, damages, and expenses (including reasonable legal fees) arising from your Content, your use of the Services, or your violation of these Terms or applicable law.</LP>
  )},
  { id: "termination", title: "Suspension & termination", body: (
    <>
      <LP>You may stop using the Services and delete your account at any time. We may suspend or terminate access if you violate these Terms, create risk or legal exposure, or fail to pay.</LP>
      <LP>On termination, your right to use the Services ends. We will make your data available for export for a limited period, after which it may be deleted per our Privacy Policy. Provisions that by their nature should survive (e.g. IP, disclaimers, liability) will survive.</LP>
    </>
  )},
  { id: "changes", title: "Changes to these terms", body: (
    <LP>We may update these Terms from time to time. For material changes we will provide notice by email or in-app before they take effect. Continued use after the effective date constitutes acceptance of the updated Terms.</LP>
  )},
  { id: "governing-law", title: "Governing law & disputes", body: (
    <>
      <LP>These Terms are governed by the laws of the jurisdiction in which TRIMS is established, without regard to conflict-of-law rules. You agree to resolve disputes in the courts of that jurisdiction, except where mandatory local law grants you rights to your local courts.</LP>
      <LP>Before filing a claim, you agree to contact us at <a href="mailto:info@trims.app" className="font-semibold text-[var(--brand-soft)] hover:underline">info@trims.app</a> so we can try to resolve it informally.</LP>
    </>
  )},
  { id: "contact", title: "Contact", body: (
    <LP>Questions about these Terms? Email <a href="mailto:info@trims.app" className="font-semibold text-[var(--brand-soft)] hover:underline">info@trims.app</a>.</LP>
  )},
];

export default function TermsPage() {
  return (
    <LegalShell
      eyebrow="Legal"
      title="Terms of Service"
      intro="The rules for using TRIMS. Your rights, your responsibilities, and ours."
      updated="November 18, 2026"
      sections={sections}
    />
  );
}
