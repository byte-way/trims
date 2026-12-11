import type { Metadata } from "next";
import { pageMetadata } from "@/lib/seo";

export const metadata: Metadata = pageMetadata({
  title: "GDPR",
  description: "How TRIMS processes personal data under the GDPR, including data subject rights and our sub-processors.",
  path: "/gdpr",
});

export default function Layout({ children }: { children: React.ReactNode }) {
  return children;
}
