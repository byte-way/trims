import type { Metadata } from "next";

// The page is a client component and cannot export metadata, so without this
// layout the tab showed the generic site title. Not for search results: the
// URL is personal or carries a one-time token.
export const metadata: Metadata = {
  title: "Set up your workspace",
  description: "Name your workspace and create your first short link.",
  robots: { index: false, follow: false },
};

export default function Layout({ children }: { children: React.ReactNode }) {
  return children;
}
