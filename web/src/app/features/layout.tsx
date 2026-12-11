import type { Metadata } from "next";
import { pageMetadata } from "@/lib/seo";

export const metadata: Metadata = pageMetadata({
  title: "Features",
  description: "Branded short links, custom domains, dynamic QR codes, geo and device routing, A/B tests, campaigns and analytics.",
  path: "/features",
});

export default function Layout({ children }: { children: React.ReactNode }) {
  return children;
}
