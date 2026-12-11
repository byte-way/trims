import type { Metadata } from "next";
import { pageMetadata } from "@/lib/seo";

// The page is a client component and cannot export metadata, so without this
// layout the tab showed the generic site title on every step of the flow.
export const metadata: Metadata = pageMetadata({
  title: "Sign in",
  description: "Sign in to TRIMS to manage your short links, QR codes and analytics.",
  path: "/login",
});

export default function Layout({ children }: { children: React.ReactNode }) {
  return children;
}
