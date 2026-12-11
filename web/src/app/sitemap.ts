import type { MetadataRoute } from "next";
import { POSTS } from "@/lib/blog/posts";
import { absoluteUrl, isoDate } from "@/lib/seo";

/**
 * sitemap.xml
 *
 * Public marketing, documentation and blog pages that exist in this deployment. A
 * sitemap listing a URL that 404s teaches a crawler to distrust the whole document,
 * so every entry maps to a route in src/app.
 *
 * Absent: dashboard routes and the auth flow (they need a session),
 * /admin (internal), /onboarding (meaningless without an account), and short links
 * themselves (they are redirects, not pages).
 *
 * Blog posts carry their own publish date as lastModified. Static pages carry a
 * fixed content date rather than "now": a lastmod that changes on every request is
 * a signal crawlers learn to ignore.
 *
 * Edge runtime: on Cloudflare Pages this route only serves as an edge function (the
 * prerendered variant 404'd; see scripts/assert-edge-fix.mjs).
 */
export const runtime = "edge";

const CONTENT_DATE = new Date("2026-10-20T00:00:00Z");

const ROUTES: {
  path: string;
  priority: number;
  changeFrequency: MetadataRoute.Sitemap[number]["changeFrequency"];
}[] = [
  { path: "/", priority: 1.0, changeFrequency: "weekly" },
  { path: "/pricing", priority: 0.9, changeFrequency: "weekly" },
  { path: "/features", priority: 0.9, changeFrequency: "monthly" },
  { path: "/docs", priority: 0.8, changeFrequency: "weekly" },
  { path: "/api-reference", priority: 0.8, changeFrequency: "weekly" },
  { path: "/blog", priority: 0.7, changeFrequency: "weekly" },
  { path: "/about", priority: 0.5, changeFrequency: "monthly" },
  { path: "/contact", priority: 0.5, changeFrequency: "monthly" },
  { path: "/careers", priority: 0.4, changeFrequency: "monthly" },
  { path: "/security", priority: 0.4, changeFrequency: "monthly" },
  { path: "/privacy", priority: 0.3, changeFrequency: "yearly" },
  { path: "/terms", priority: 0.3, changeFrequency: "yearly" },
  { path: "/gdpr", priority: 0.3, changeFrequency: "yearly" },
  { path: "/refunds", priority: 0.3, changeFrequency: "yearly" },
];

export default async function sitemap(): Promise<MetadataRoute.Sitemap> {
  const latestPost = POSTS.map((p) => isoDate(p.date)).filter(Boolean).sort().pop();
  const pages = ROUTES.map((r) => ({
    url: absoluteUrl(r.path),
    lastModified: r.path === "/blog" && latestPost ? new Date(latestPost) : CONTENT_DATE,
    changeFrequency: r.changeFrequency,
    priority: r.priority,
  }));
  const posts = POSTS.map((p) => ({
    url: absoluteUrl(`/blog/${p.slug}`),
    lastModified: isoDate(p.date) ? new Date(isoDate(p.date)!) : CONTENT_DATE,
    changeFrequency: "monthly" as const,
    priority: 0.6,
  }));
  return [...pages, ...posts];
}
