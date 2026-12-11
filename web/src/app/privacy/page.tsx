import { LegalShell, LP, LH, LUL, LLi, LStrong, LTable, LCallout, type LegalSection } from "@/components/legal/legal-shell";

const sections: LegalSection[] = [
  { id: "overview", title: "Overview", body: (
    <>
      <LP>This Privacy Policy explains how TRIMS (&ldquo;TRIMS&rdquo;, &ldquo;we&rdquo;, &ldquo;us&rdquo;) collects, uses, shares, and protects information when you use our link management platform, websites, APIs, and related services (the &ldquo;Services&rdquo;).</LP>
      <LP>We built TRIMS to be privacy-respecting by default. We collect the minimum data needed to operate a fast, reliable link and analytics product, we never sell your personal information, and we give you clear controls over your data.</LP>
      <LCallout title="Who this applies to">This policy applies to account holders, members of a workspace, and visitors who click a TRIMS-powered short link. Where you use TRIMS on behalf of an organization, that organization is the controller of end-user data and this policy describes our role as processor.</LCallout>
    </>
  )},
  { id: "collect", title: "Information we collect", body: (
    <>
      <LP>We collect information in three ways: information you provide, information collected automatically, and information from third parties.</LP>
      <LH>Information you provide</LH>
      <LUL>
        <LLi><LStrong>Account data</LStrong>: name, email address, password (stored only as a salted hash), and profile details.</LLi>
        <LLi><LStrong>Workspace data</LStrong>: workspace names, custom domains, team member invitations, and billing contact details.</LLi>
        <LLi><LStrong>Content</LStrong>: the destination URLs, aliases, titles, tags, and QR designs you create.</LLi>
        <LLi><LStrong>Payment data</LStrong>: handled by our payment processor; we store only a token, card brand, and last four digits, never full card numbers.</LLi>
        <LLi><LStrong>Support communications</LStrong>: messages you send us and their contents.</LLi>
      </LUL>
      <LH>Information collected automatically</LH>
      <LUL>
        <LLi><LStrong>Click events</LStrong>: when someone opens a short link we record a timestamp, coarse geolocation (country/city from IP), device, operating system, browser, and referrer.</LLi>
        <LLi><LStrong>Usage data</LStrong>: pages viewed, features used, and diagnostic logs to keep the Services reliable.</LLi>
        <LLi><LStrong>Device &amp; connection</LStrong>: IP address (used for geolocation and abuse prevention, then truncated/hashed), and user-agent.</LLi>
      </LUL>
      <LH>Information from third parties</LH>
      <LUL>
        <LLi><LStrong>Authentication providers</LStrong>: if you sign in with Google, we receive your basic profile and email.</LLi>
        <LLi><LStrong>Integrations</LStrong>: data you choose to connect (e.g. Shopify orders, Stripe events) for conversion attribution.</LLi>
      </LUL>
    </>
  )},
  { id: "use", title: "How we use information", body: (
    <>
      <LP>We use the information we collect to provide, secure, and improve the Services:</LP>
      <LUL>
        <LLi>Create and manage your account, workspaces, and short links.</LLi>
        <LLi>Resolve link redirects and record click analytics for you.</LLi>
        <LLi>Detect and prevent fraud, abuse, malware, and bot traffic.</LLi>
        <LLi>Provide customer support and respond to your requests.</LLi>
        <LLi>Send transactional messages (receipts, security alerts, product notices).</LLi>
        <LLi>Improve reliability, performance, and features through aggregated analytics.</LLi>
        <LLi>Comply with legal obligations and enforce our Terms.</LLi>
      </LUL>
      <LCallout title="No sale of personal data">We do not sell your personal information, and we do not use the contents of your links to build advertising profiles.</LCallout>
    </>
  )},
  { id: "legal-bases", title: "Legal bases for processing", body: (
    <>
      <LP>Where the GDPR or similar laws apply, we rely on the following legal bases:</LP>
      <LTable head={["Purpose", "Legal basis"]} rows={[
        ["Providing the Services you request", "Performance of a contract"],
        ["Security, fraud, and abuse prevention", "Legitimate interests"],
        ["Product analytics and improvement", "Legitimate interests"],
        ["Marketing emails (where required)", "Consent"],
        ["Legal and tax compliance", "Legal obligation"],
      ]} />
      <LP>You may object to processing based on legitimate interests or withdraw consent at any time: see <LStrong>Your rights</LStrong> below.</LP>
    </>
  )},
  { id: "cookies", title: "Cookies & similar technologies", body: (
    <>
      <LP>We use a small number of cookies and local storage keys, categorized as follows:</LP>
      <LTable head={["Type", "Purpose"]} rows={[
        ["Essential", "Authentication session, CSRF protection, and workspace selection. Required for the app to function."],
        ["Preferences", "Remember UI choices, such as which sidebar sections are open, and where to continue after sign-up."],
        ["Analytics", "First-party, privacy-friendly product analytics. No third-party ad cookies."],
      ]} />
      <LP>Short-link redirects do not set advertising cookies on visitors. You can control cookies through your browser settings; disabling essential cookies will prevent you from signing in.</LP>
    </>
  )},
  { id: "analytics", title: "Link clicks & visitor analytics", body: (
    <>
      <LP>When a visitor opens a TRIMS short link, we process the request to redirect them and to give the link owner analytics. This is a core function of the Services.</LP>
      <LUL>
        <LLi>We derive <LStrong>coarse geolocation</LStrong> (country and city) from the IP address using a maintained database; we do not store precise location.</LLi>
        <LLi>We parse the <LStrong>user-agent</LStrong> for device, OS, and browser to power breakdowns.</LLi>
        <LLi>IP addresses are used transiently for geolocation and abuse detection and are then truncated or hashed for storage.</LLi>
        <LLi>Click data is scoped to the workspace that owns the link; other customers cannot see it.</LLi>
      </LUL>
      <LP>If you are an end user who clicked a link and wish to exercise rights over this data, contact the organization that created the link (the controller); we will assist them as processor.</LP>
    </>
  )},
  { id: "sharing", title: "Sharing & subprocessors", body: (
    <>
      <LP>We share information only as needed to run the Services, and never with data brokers. Categories of recipients:</LP>
      <LTable head={["Recipient", "Purpose"]} rows={[
        ["Cloud hosting & CDN", "Run the application and serve redirects"],
        ["Payment processor", "Process subscriptions and store card tokens"],
        ["Email provider", "Send transactional and account emails"],
        ["Geolocation database", "Map IP addresses to country/city"],
        // The contact form posts straight to Formspree, and with VPN detection on,
        // internal/ipintel looks visitor IPs up at ip-api.com, so both are listed.
        ["IP intelligence service", "Classify visitor IP addresses as VPN or proxy, when VPN detection is on"],
        ["Contact form provider", "Receive the messages you send through the contact form"],
        ["Integrations you enable", "Only the data required for that integration"],
      ]} />
      <LP>Each subprocessor is bound by data-processing terms. We may also disclose information to comply with the law, protect our rights, or in connection with a merger or acquisition (with notice where required).</LP>
    </>
  )},
  { id: "retention", title: "Data retention", body: (
    <>
      <LP>We keep personal data only as long as necessary for the purposes described here.</LP>
      <LUL>
        <LLi><LStrong>Account data</LStrong>: retained while your account is active and for a limited period afterward for legal and accounting reasons.</LLi>
        <LLi><LStrong>Analytics history</LStrong>: kept while your account exists. Your plan sets how far back you can view it (30 days on Free, 2 years on Pro); older data is not deleted when the window ends, and becomes visible again if you upgrade.</LLi>
        <LLi><LStrong>Backups</LStrong>: deleted data may persist in encrypted backups for a short rolling window before permanent deletion.</LLi>
      </LUL>
      <LP>When you delete your account we remove or anonymize your personal data, except where retention is legally required.</LP>
    </>
  )},
  { id: "transfers", title: "International data transfers", body: (
    <>
      <LP>TRIMS operates globally, so your information may be processed in countries other than your own. Where we transfer personal data out of the EEA, UK, or Switzerland, we rely on appropriate safeguards such as the European Commission&apos;s Standard Contractual Clauses and, where applicable, the UK Addendum.</LP>
    </>
  )},
  { id: "rights", title: "Your rights & choices", body: (
    <>
      <LP>Depending on where you live, you may have the right to:</LP>
      <LUL>
        <LLi>Access the personal data we hold about you and receive a copy.</LLi>
        <LLi>Correct inaccurate or incomplete data.</LLi>
        <LLi>Delete your data (&ldquo;right to be forgotten&rdquo;).</LLi>
        <LLi>Restrict or object to certain processing.</LLi>
        <LLi>Port your data to another service in a machine-readable format.</LLi>
        <LLi>Withdraw consent where processing is based on consent.</LLi>
      </LUL>
      <LP>You can exercise most rights directly in <LStrong>Settings → Danger Zone</LStrong> (export or delete), or by emailing <a href="mailto:info@trims.app" className="font-semibold text-[var(--brand-soft)] hover:underline">info@trims.app</a>. We respond within the timeframes required by law and never charge for reasonable requests.</LP>
    </>
  )},
  { id: "security", title: "How we protect your data", body: (
    <>
      <LP>Security is foundational. We apply layered technical and organizational measures, including TLS 1.3 in transit, AES-256 encryption at rest for sensitive fields, hashed passwords, two-factor authentication, scoped API tokens, audit logging, and continuous bot and malware detection. See our <a href="/security" className="font-semibold text-[var(--brand-soft)] hover:underline">Security page</a> for details.</LP>
    </>
  )},
  { id: "children", title: "Children's privacy", body: (
    <LP>The Services are not directed to children under 16, and we do not knowingly collect their personal data. If you believe a child has provided us information, contact us and we will delete it.</LP>
  )},
  { id: "changes", title: "Changes to this policy", body: (
    <LP>We may update this policy as the Services evolve or the law changes. We will post the new version here with an updated date and, for material changes, notify you by email or in-app. Continued use after changes take effect constitutes acceptance.</LP>
  )},
  { id: "contact", title: "Contact us", body: (
    <>
      <LP>For privacy questions or to exercise your rights, contact our privacy team:</LP>
      <LUL>
        <LLi>Email, including data-protection requests: <a href="mailto:info@trims.app" className="font-semibold text-[var(--brand-soft)] hover:underline">info@trims.app</a></LLi>
      </LUL>
      <LP>If you are in the EEA/UK and believe we have not resolved your concern, you may lodge a complaint with your local supervisory authority.</LP>
    </>
  )},
];

export default function PrivacyPage() {
  return (
    <LegalShell
      eyebrow="Legal"
      title="Privacy Policy"
      intro="How we collect, use, and protect your data, in plain language, with the detail you need."
      updated="November 18, 2026"
      sections={sections}
    />
  );
}
