import type { Metadata } from "next";
import { pageMetadata } from "@/lib/seo";

export const metadata: Metadata = pageMetadata({
  title: "API reference",
  description: "REST API reference for TRIMS: links, campaigns, analytics, QR codes and webhooks, with request and response examples.",
  path: "/api-reference",
});

export default function Layout({ children }: { children: React.ReactNode }) {
  return children;
}
