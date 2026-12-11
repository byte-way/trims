import type { Metadata } from "next";

// The page is a client component and cannot export metadata, so without this
// layout the tab showed the generic site title. Not for search results: the
// URL is personal or carries a one-time token.
export const metadata: Metadata = {
  title: "Recover two-factor access",
  description: "Remove two-factor authentication from your account by email when you have lost your authenticator.",
  robots: { index: false, follow: false },
};

export default function Layout({ children }: { children: React.ReactNode }) {
  return children;
}
