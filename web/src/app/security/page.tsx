import { LegalShell, LP, LH, LUL, LLi, LStrong, LTable, LCallout, LCode, type LegalSection } from "@/components/legal/legal-shell";

const sections: LegalSection[] = [
  { id: "program", title: "Our security program", body: (
    <>
      <LP>Security is built into TRIMS at every layer, not bolted on afterward. We combine strong encryption, least-privilege access, continuous monitoring, and automated abuse protection to keep your links, analytics, and customer data safe.</LP>
      <LP>This page describes the technical and organizational measures we use. If you have a specific security question or need documentation for a vendor review, contact <a href="mailto:info@trims.app" className="font-semibold text-[var(--brand-soft)] hover:underline">info@trims.app</a>.</LP>
      <LCallout title="Shared responsibility">We secure the platform; you secure your account. Use a strong password, enable two-factor authentication, and keep API tokens secret.</LCallout>
    </>
  )},
  { id: "encryption", title: "Encryption", body: (
    <>
      <LUL>
        <LLi><LStrong>In transit</LStrong>: all traffic is encrypted with TLS 1.3. HSTS is enforced and insecure protocols are disabled.</LLi>
        <LLi><LStrong>At rest</LStrong>: sensitive fields are encrypted with AES-256. Databases and backups are encrypted at the storage layer.</LLi>
        <LLi><LStrong>Passwords</LStrong>: never stored in plaintext; they are hashed with bcrypt, a salted algorithm designed to be slow to crack.</LLi>
        <LLi><LStrong>Secrets</LStrong>: API tokens and integration credentials are stored encrypted and shown only once at creation.</LLi>
        <LLi><LStrong>Custom domains</LStrong>: every domain you connect receives an automatically managed SSL certificate.</LLi>
      </LUL>
    </>
  )},
  { id: "access", title: "Authentication & access control", body: (
    <>
      <LUL>
        <LLi><LStrong>Session security</LStrong>: signed, HTTP-only session cookies with CSRF protection; you can view and revoke active sessions.</LLi>
        <LLi><LStrong>Role-based access control</LStrong>: Owner, Admin, Editor, Viewer, and Client roles scope what each member can do in a workspace.</LLi>
        <LLi><LStrong>Scoped API tokens</LStrong>: tokens carry least-privilege scopes and are bound to a single workspace.</LLi>
        {/* SSO / SAML claimed centralized identity management on Premium. No SAML
            implementation exists, and a security page is the last place to overstate
            a control. It is read by the people who verify them. */}
        <LLi><LStrong>Two-factor authentication</LStrong>: TOTP with an authenticator app, single-use recovery codes, and step-up re-authentication for sensitive operator actions.</LLi>
        <LLi><LStrong>Tenant isolation</LStrong>: every query is scoped to the authorized workspace to prevent cross-tenant access.</LLi>
      </LUL>
    </>
  )},
  { id: "app-security", title: "Application security", body: (
    <>
      <LUL>
        <LLi>Input validation and parameterized queries to prevent injection attacks.</LLi>
        <LLi>Output encoding and a strict Content Security Policy to mitigate XSS.</LLi>
        <LLi>Anti-CSRF tokens on state-changing requests.</LLi>
        <LLi>Rate limiting on authentication and sensitive endpoints to blunt brute-force and abuse.</LLi>
        <LLi>Security headers including <LCode>X-Content-Type-Options</LCode>, <LCode>X-Frame-Options</LCode>, and <LCode>Content-Security-Policy</LCode>.</LLi>
        <LLi>SSRF and dangerous-URL protections on destinations and integrations.</LLi>
        <LLi>Dependency scanning and prompt patching of known vulnerabilities.</LLi>
      </LUL>
    </>
  )},
  { id: "infrastructure", title: "Infrastructure & network", body: (
    <>
      <LP>The Services run on hardened cloud infrastructure with defense-in-depth networking.</LP>
      <LUL>
        <LLi>Traffic reaches the Services through Cloudflare&apos;s network, with DDoS protection at the network edge.</LLi>
        <LLi>Private networking between application and data tiers; databases are not publicly exposed.</LLi>
        <LLi>Least-privilege infrastructure access, protected by strong authentication and audited.</LLi>
        <LLi>Encrypted, regularly tested backups with defined recovery objectives.</LLi>
      </LUL>
    </>
  )},
  { id: "abuse", title: "Abuse, bot & malware protection", body: (
    <>
      <LP>Because short links can be a vector for abuse, we protect both link owners and end users:</LP>
      <LUL>
        <LLi><LStrong>Malware scanning</LStrong>: destinations are checked so your brand never fronts a malicious link.</LLi>
        <LLi><LStrong>Bot &amp; VPN detection</LStrong>: automated and anonymized traffic is flagged so your analytics stay honest.</LLi>
        <LLi><LStrong>Rate limits &amp; quotas</LStrong>: protect the platform from spam and enumeration.</LLi>
        <LLi><LStrong>Interstitial warnings</LStrong>: suspected malicious links show a warning before redirecting.</LLi>
      </LUL>
    </>
  )},
  { id: "monitoring", title: "Monitoring & audit logs", body: (
    <>
      <LUL>
        <LLi>Every privileged workspace action (invites, role changes, deletions, token creation) is recorded in a timestamped, searchable audit log (Pro and above).</LLi>
        <LLi>API requests are logged per token for traceability.</LLi>
        <LLi>Application and infrastructure metrics are monitored with alerting on anomalies.</LLi>
      </LUL>
    </>
  )},
  { id: "privacy", title: "Data privacy & retention", body: (
    <LP>We collect the minimum data needed to operate the Services, truncate or hash IP addresses after use, and retain analytics per your plan&apos;s window. See our <a href="/privacy" className="font-semibold text-[var(--brand-soft)] hover:underline">Privacy Policy</a> and <a href="/gdpr" className="font-semibold text-[var(--brand-soft)] hover:underline">GDPR</a> pages for full detail.</LP>
  )},
  { id: "disclosure", title: "Vulnerability disclosure", body: (
    <>
      <LP>We welcome reports from security researchers. If you believe you&apos;ve found a vulnerability:</LP>
      <LUL>
        <LLi>Email <a href="mailto:info@trims.app" className="font-semibold text-[var(--brand-soft)] hover:underline">info@trims.app</a> with details and reproduction steps.</LLi>
        <LLi>Give us reasonable time to investigate and remediate before public disclosure.</LLi>
        <LLi>Do not access or modify other users&apos; data, degrade the Services, or run automated scans that cause harm.</LLi>
      </LUL>
      <LP>We will acknowledge your report, keep you updated, and credit good-faith researchers where appropriate.</LP>
    </>
  )},
  { id: "incident", title: "Incident response", body: (
    <LP>We maintain an incident-response process to detect, contain, and remediate security events. In the event of a breach affecting your personal data, we will notify affected customers and, where required, regulators within the timeframes mandated by applicable law.</LP>
  )},
  { id: "compliance", title: "Compliance", body: (
    <>
      <LP>Our controls are designed to align with recognized frameworks and privacy laws:</LP>
      <LTable head={["Area", "Approach"]} rows={[
        ["GDPR / UK GDPR", "Lawful bases, data-subject rights, SCCs for transfers: see the GDPR page."],
        ["SOC 2 principles", "Controls aligned to security, availability, and confidentiality."],
        ["Data processing", "DPA available for business customers on request."],
        ["Subprocessors", "Bound by contractual data-protection terms."],
      ]} />
      <LCallout title="Documentation">Need a DPA, subprocessor list, or security questionnaire completed? Contact <a href="mailto:info@trims.app" className="font-semibold text-[var(--brand-soft)] hover:underline">info@trims.app</a>.</LCallout>
    </>
  )},
  { id: "your-responsibilities", title: "Your responsibilities", body: (
    <LUL>
      <LLi>Use a strong, unique password and enable two-factor authentication.</LLi>
      <LLi>Grant workspace roles on a least-privilege basis and review members periodically.</LLi>
      <LLi>Keep API tokens server-side and rotate them if exposed.</LLi>
      <LLi>Report suspicious activity to us promptly.</LLi>
    </LUL>
  )},
  { id: "contact", title: "Contact", body: (
    <LP>Security questions or reports: <a href="mailto:info@trims.app" className="font-semibold text-[var(--brand-soft)] hover:underline">info@trims.app</a>.</LP>
  )},
];

export default function SecurityPage() {
  return (
    <LegalShell
      eyebrow="Trust"
      title="Security"
      intro="How we protect your data: encryption, access controls, monitoring, and abuse prevention."
      updated="November 18, 2026"
      sections={sections}
    />
  );
}
