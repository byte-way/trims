import type { Metadata } from "next";

// One source for canonical URLs, social cards and structured data on public pages.
// Every public page gets: a unique title and description, a canonical URL (so
// trims.app/pricing and trims.app/pricing?ref=x are one page to a search engine),
// and matching Open Graph / Twitter tags.

export const SITE_ORIGIN = (process.env.NEXT_PUBLIC_SITE_ORIGIN || "https://trims.app").replace(/\/+$/, "");
/** The host short links use when they have no custom domain. */
export const SITE_HOST = SITE_ORIGIN.replace(/^[a-z]+:\/\//i, "");
export const SITE_NAME = "TRIMS";

export function absoluteUrl(path = ""): string {
  if (!path || path === "/") return SITE_ORIGIN;
  return `${SITE_ORIGIN}${path.startsWith("/") ? path : `/${path}`}`;
}

export function pageMetadata({
  title, description, path, type = "website", noindex = false, publishedTime,
}: {
  title: string;
  description: string;
  path: string;
  type?: "website" | "article";
  noindex?: boolean;
  publishedTime?: string;
}): Metadata {
  const url = absoluteUrl(path);
  return {
    title,
    description,
    alternates: { canonical: url },
    openGraph: {
      type,
      url,
      title: `${title} | ${SITE_NAME}`,
      description,
      siteName: SITE_NAME,
      locale: "en_US",
      ...(publishedTime ? { publishedTime } : {}),
    },
    twitter: { card: "summary_large_image", title: `${title} | ${SITE_NAME}`, description },
    ...(noindex ? { robots: { index: false, follow: true } } : {}),
  };
}

/** Organization + WebSite + SoftwareApplication, for the homepage. */
export function siteJsonLd() {
  return {
    "@context": "https://schema.org",
    "@graph": [
      {
        "@type": "Organization",
        "@id": `${SITE_ORIGIN}/#organization`,
        name: SITE_NAME,
        url: SITE_ORIGIN,
        logo: absoluteUrl("/icon.svg"),
        email: "support@trims.app",
      },
      {
        "@type": "WebSite",
        "@id": `${SITE_ORIGIN}/#website`,
        url: SITE_ORIGIN,
        name: SITE_NAME,
        publisher: { "@id": `${SITE_ORIGIN}/#organization` },
        inLanguage: "en",
      },
      {
        "@type": "SoftwareApplication",
        name: SITE_NAME,
        url: SITE_ORIGIN,
        applicationCategory: "BusinessApplication",
        operatingSystem: "Web",
        description:
          "URL shortener and link management platform with branded domains, dynamic QR codes, geo and device routing, and link analytics.",
        offers: { "@type": "Offer", price: "0", priceCurrency: "USD", description: "Free plan" },
        publisher: { "@id": `${SITE_ORIGIN}/#organization` },
      },
    ],
  };
}

/** Parses the blog's "Jun 28, 2026" dates; undefined when unparseable. */
export function isoDate(human: string): string | undefined {
  const t = Date.parse(human);
  return Number.isNaN(t) ? undefined : new Date(t).toISOString();
}

/** Safe for a <script type="application/ld+json">: no "</script>" break-out. */
export function jsonLdString(data: unknown): string {
  return JSON.stringify(data).replace(/</g, "\\u003c");
}
