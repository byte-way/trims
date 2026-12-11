import type { Metadata } from "next";
import { pageMetadata } from "@/lib/seo";

// The page is a client component and cannot export metadata, so without this
// layout the tab showed the generic site title on every step of the flow.
export const metadata: Metadata = pageMetadata({
  title: "Create your account",
  description: "Create a free TRIMS account: unlimited short links, one custom domain and 30 days of analytics history. No card required.",
  path: "/signup",
});

export default function Layout({ children }: { children: React.ReactNode }) {
  return children;
}
