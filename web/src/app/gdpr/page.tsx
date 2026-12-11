import { LegalShell, LP, LH, LUL, LLi, LStrong, LTable, LCallout, type LegalSection } from "@/components/legal/legal-shell";

const sections: LegalSection[] = [
  { id: "commitment", title: "Our GDPR commitment", body: (
    <>
      <LP>The General Data Protection Regulation (GDPR) and the UK GDPR give people in the EEA and UK strong rights over their personal data. TRIMS is committed to honoring those rights and to processing personal data lawfully, fairly, and transparently.</LP>
      <LP>This page explains our roles, the data we process, the lawful bases we rely on, how to exercise your rights, and the safeguards we apply to international transfers. It complements our <a href="/privacy" className="font-semibold text-[var(--brand-soft)] hover:underline">Privacy Policy</a>.</LP>
    </>
  )},
  { id: "roles", title: "Controller & processor roles", body: (
    <>
      <LP>Your relationship with us determines who is the &ldquo;controller&rdquo; (who decides why and how data is processed) and who is the &ldquo;processor&rdquo; (who processes on the controller&apos;s instructions).</LP>
      <LTable head={["Scenario", "TRIMS acts as"]} rows={[
        ["Your account & billing data", "Controller"],
        ["Click/visitor data for links you create", "Processor (you are the controller)"],
        ["Customers & conversion events you send us", "Processor"],
        ["Our own product analytics & security", "Controller"],
      ]} />
      <LCallout title="For business customers">Where we act as processor, our Data Processing Agreement (DPA) governs the processing. Request it at any time: see the DPA section below.</LCallout>
    </>
  )},
  { id: "data", title: "Personal data we process", body: (
    <LUL>
      <LLi><LStrong>Identity &amp; contact</LStrong>: name, email, and profile details.</LLi>
      <LLi><LStrong>Technical</LStrong>: IP address (truncated/hashed after use), device, OS, and browser.</LLi>
      <LLi><LStrong>Location</LStrong>: coarse country/city derived from IP; never precise GPS.</LLi>
      <LLi><LStrong>Usage</LStrong>: clicks, sessions, and feature usage.</LLi>
      <LLi><LStrong>Conversion</LStrong>: customer identifiers and event values you choose to send.</LLi>
    </LUL>
  )},
  { id: "lawful-bases", title: "Lawful bases", body: (
    <>
      <LP>We only process personal data where we have a lawful basis under Article 6 GDPR:</LP>
      <LTable head={["Processing", "Lawful basis"]} rows={[
        ["Delivering the Services you request", "Contract (Art. 6(1)(b))"],
        ["Security, anti-abuse, fraud prevention", "Legitimate interests (Art. 6(1)(f))"],
        ["Product analytics & improvement", "Legitimate interests"],
        ["Marketing communications", "Consent (Art. 6(1)(a))"],
        ["Legal, tax & accounting obligations", "Legal obligation (Art. 6(1)(c))"],
      ]} />
      <LP>Where we rely on legitimate interests, we balance them against your rights and freedoms. You can object at any time.</LP>
    </>
  )},
  { id: "rights", title: "Your rights & how to exercise them", body: (
    <>
      <LP>Under the GDPR you have the right to:</LP>
      <LUL>
        <LLi><LStrong>Access</LStrong>: obtain confirmation and a copy of your personal data.</LLi>
        <LLi><LStrong>Rectification</LStrong>: correct inaccurate or incomplete data.</LLi>
        <LLi><LStrong>Erasure</LStrong>: request deletion (&ldquo;right to be forgotten&rdquo;).</LLi>
        <LLi><LStrong>Restriction</LStrong>: limit how we process your data in certain cases.</LLi>
        <LLi><LStrong>Portability</LStrong>: receive your data in a structured, machine-readable format.</LLi>
        <LLi><LStrong>Objection</LStrong>: object to processing based on legitimate interests or to direct marketing.</LLi>
        <LLi><LStrong>Withdraw consent</LStrong>: where processing is based on consent, without affecting prior processing.</LLi>
        <LLi><LStrong>Not be subject to solely automated decisions</LStrong> that produce legal or similarly significant effects.</LLi>
      </LUL>
      <LCallout title="Self-serve where possible">Account holders can export or delete their data in <LStrong>Settings → Danger Zone</LStrong>. For anything else, email <a href="mailto:info@trims.app" className="font-semibold text-[var(--brand-soft)] hover:underline">info@trims.app</a>. We verify your identity and respond within one month (extendable by two months for complex requests, with notice).</LCallout>
      <LP>If you clicked a link and want to exercise rights over that click data, contact the organization that created the link (the controller); as processor we will support them.</LP>
    </>
  )},
  { id: "transfers", title: "International transfers", body: (
    <>
      <LP>Where we transfer personal data outside the EEA, UK, or Switzerland, we use appropriate safeguards, including:</LP>
      <LUL>
        <LLi>The European Commission&apos;s <LStrong>Standard Contractual Clauses (SCCs)</LStrong>.</LLi>
        <LLi>The <LStrong>UK International Data Transfer Addendum</LStrong> for UK transfers.</LLi>
        <LLi>Transfer impact assessments and supplementary technical measures (encryption, access controls) where needed.</LLi>
      </LUL>
    </>
  )},
  { id: "subprocessors", title: "Subprocessors", body: (
    <>
      <LP>We engage a limited set of subprocessors to deliver the Services (hosting/CDN, payment processing, email, and geolocation). Each is bound by data-protection terms consistent with the GDPR.</LP>
      <LP>We maintain a current subprocessor list and provide reasonable prior notice of changes to business customers under a DPA. Request the list at <a href="mailto:info@trims.app" className="font-semibold text-[var(--brand-soft)] hover:underline">info@trims.app</a>.</LP>
    </>
  )},
  { id: "retention", title: "Retention & deletion", body: (
    <>
      <LP>We keep personal data only as long as necessary for the purposes it was collected, then delete or anonymize it.</LP>
      <LUL>
        <LLi>Account data, for the life of the account plus a limited legal-retention period.</LLi>
        <LLi>Analytics, for the life of the account; your plan sets how far back you can view it.</LLi>
        <LLi>Backups: encrypted and purged on a rolling schedule.</LLi>
      </LUL>
      <LP>On a valid erasure request or account deletion, we remove personal data except where retention is legally required.</LP>
    </>
  )},
  { id: "dpa", title: "Data Processing Agreement (DPA)", body: (
    <>
      <LP>Business customers who act as controllers can enter into our DPA, which incorporates the SCCs and sets out our obligations as processor, including confidentiality, security, subprocessing, assistance with data-subject requests, and breach notification.</LP>
      <LCallout title="Request a DPA">Email <a href="mailto:info@trims.app" className="font-semibold text-[var(--brand-soft)] hover:underline">info@trims.app</a> to receive our DPA for signature.</LCallout>
    </>
  )},
  { id: "security", title: "Security measures", body: (
    <LP>We implement appropriate technical and organizational measures under Article 32 GDPR, including encryption in transit and at rest, access controls, audit logging, and continuous monitoring. Details are on our <a href="/security" className="font-semibold text-[var(--brand-soft)] hover:underline">Security page</a>.</LP>
  )},
  { id: "breach", title: "Breach notification", body: (
    <LP>If a personal-data breach is likely to result in a risk to your rights and freedoms, we will notify the relevant supervisory authority within 72 hours where required, and affected individuals or controllers without undue delay.</LP>
  )},
  { id: "representative", title: "DPO & representative", body: (
    <>
      <LP>You can reach our data-protection contact at <a href="mailto:info@trims.app" className="font-semibold text-[var(--brand-soft)] hover:underline">info@trims.app</a>. Where required, we maintain an EU/UK representative for data-protection matters; contact us for their details.</LP>
    </>
  )},
  { id: "complaints", title: "Complaints", body: (
    <LP>If you believe we have not handled your personal data lawfully, we&apos;d like the chance to resolve it: contact <a href="mailto:info@trims.app" className="font-semibold text-[var(--brand-soft)] hover:underline">info@trims.app</a>. You also have the right to lodge a complaint with your local supervisory authority (for example, your national data-protection authority in the EEA, or the ICO in the UK).</LP>
  )},
  { id: "contact", title: "Contact", body: (
    <LP>Data-protection enquiries: <a href="mailto:info@trims.app" className="font-semibold text-[var(--brand-soft)] hover:underline">info@trims.app</a>.</LP>
  )},
];

export default function GdprPage() {
  return (
    <LegalShell
      eyebrow="Legal"
      title="GDPR"
      intro="Your data-protection rights under the EU and UK GDPR, and how TRIMS honors them."
      updated="November 18, 2026"
      sections={sections}
    />
  );
}
