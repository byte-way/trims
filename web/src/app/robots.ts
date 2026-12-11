import type { MetadataRoute } from "next";
import { SITE_ORIGIN } from "@/lib/seo";

// robots.txt: public pages crawlable, private app surfaces not, sitemap declared.
// Edge runtime for the same Cloudflare Pages reason as sitemap.ts.
//
// Cloudflare's managed robots.txt (if switched on for the zone) prepends its own
// AI-crawler rules to this file; that is a dashboard setting, not code.
export const runtime = "edge";

export default function robots(): MetadataRoute.Robots {
  return {
    rules: [
      {
        userAgent: "*",
        allow: "/",
        // Signed-in app routes that exist under src/app. "/qr-codes" was listed
        // here but the page is /qr, so the real QR page was crawlable.
        disallow: [
          "/api/", "/admin", "/onboarding", "/invite", "/login", "/signup",
          "/dashboard", "/dashboards", "/links", "/analytics", "/campaigns", "/customers",
          "/attribution", "/pixels", "/conversions", "/settings", "/billing", "/qr",
          "/webhooks", "/api-tokens", "/workflows", "/audit-logs", "/team", "/reports",
          "/integrations", "/notifications", "/connect", "/embed", "/help",
        ],
      },
    ],
    sitemap: `${SITE_ORIGIN}/sitemap.xml`,
    host: SITE_ORIGIN,
  };
}
