import type { Metadata } from "next";
import { pageMetadata } from "@/lib/seo";

export const metadata: Metadata = pageMetadata({
  title: "Careers",
  description: "Work on TRIMS: open roles building fast, measurable link infrastructure.",
  path: "/careers",
});

export default function Layout({ children }: { children: React.ReactNode }) {
  return children;
}
