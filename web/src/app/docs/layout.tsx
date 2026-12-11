import type { Metadata } from "next";
import { pageMetadata } from "@/lib/seo";

export const metadata: Metadata = pageMetadata({
  title: "Documentation",
  description: "Guides for TRIMS: branded short links, custom domains, dynamic QR codes, routing, campaigns and the developer API.",
  path: "/docs",
});

export default function Layout({ children }: { children: React.ReactNode }) {
  return children;
}
