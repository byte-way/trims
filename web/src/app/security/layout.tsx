import type { Metadata } from "next";
import { pageMetadata } from "@/lib/seo";

export const metadata: Metadata = pageMetadata({
  title: "Security",
  description: "How TRIMS protects your links and data: encryption, access control, malware and phishing scanning, and responsible disclosure.",
  path: "/security",
});

export default function Layout({ children }: { children: React.ReactNode }) {
  return children;
}
