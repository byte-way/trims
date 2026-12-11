import type { Metadata } from "next";
import Link from "next/link";
import HomePage from "@/components/marketing/homepage";
import { absoluteUrl, jsonLdString, siteJsonLd } from "@/lib/seo";

// Canonical only; title, description and social cards come from the root layout.
export const metadata: Metadata = { alternates: { canonical: absoluteUrl("/") } };

// The homepage is client-rendered in places. This block gives crawlers and agents
// that do not run JavaScript a real description and the machine-readable entry points.
// Browsers with JavaScript never render it.
export default function Page() {
  return (
    <>
      {/* Organization, WebSite and SoftwareApplication structured data. */}
      <script type="application/ld+json" dangerouslySetInnerHTML={{ __html: jsonLdString(siteJsonLd()) }} />
      <HomePage />
      <noscript>
        <section className="mx-auto mb-12 max-w-3xl rounded-2xl border border-[var(--border-subtle)] bg-[var(--bg-overlay)] p-6 text-left">
          <h2 className="text-2xl font-bold">Link management that works without JavaScript</h2>
          <p className="mt-3 leading-relaxed text-[var(--text-200)]">
            TRIMS creates branded short links and dynamic QR codes, then measures the visits, leads, and sales they
            produce. Teams can organize campaigns in separate workspaces, use custom domains, inspect country, device,
            referrer, funnel, and traffic-quality analytics, and share client-ready reports. Destinations can change
            without reprinting a QR code, while the public scan URL remains stable. Scoped API keys, outbound webhooks,
            and workflow automation connect that data to existing tools. Human and detected-bot traffic are reported
            separately so automated visits do not masquerade as customer interest.
          </p>
          <h3 className="mt-5 text-lg font-semibold">Documentation and machine-readable resources</h3>
          <p className="mt-2 text-[var(--text-200)]">
            Read the <Link href="/docs">documentation</Link>, inspect the <Link href="/api-reference">API reference</Link>,
            download the <a href="https://api.trims.app/openapi.json">OpenAPI specification</a>, or browse the{" "}
            <Link href="/sitemap.xml">public sitemap</Link>.
          </p>
        </section>
      </noscript>
    </>
  );
}
