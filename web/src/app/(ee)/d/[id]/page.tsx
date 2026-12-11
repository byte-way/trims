import type { Metadata } from "next";
import PublicDashboardClient from "./client";
import { SERVER_API_ORIGIN as API_ORIGIN } from "@/lib/server-api";

export const runtime = "edge";

type PublicMeta = {
  branding?: { workspace_name?: string; favicon?: string; white_label?: boolean };
  dashboard?: { name?: string; do_index?: boolean };
};

export async function generateMetadata({ params }: { params: { id: string } }): Promise<Metadata> {
  let data: PublicMeta | null = null;
  try {
    const response = await fetch(`${API_ORIGIN}/d/${encodeURIComponent(params.id)}?meta=1`, {
      next: { revalidate: 30 },
    });
    if (response.ok) data = await response.json();
  } catch {
    // The client renders a recoverable error; metadata stays brand-neutral.
  }

  const whiteLabel = !!data?.branding?.white_label;
  const workspaceName = data?.branding?.workspace_name?.trim();
  const dashboardName = data?.dashboard?.name?.trim();
  const title = dashboardName || (whiteLabel && workspaceName ? `${workspaceName} Analytics` : "Shared Analytics");
  const description = "Live link performance and audience analytics.";

  return {
    title: whiteLabel ? { absolute: title } : `${title} | TRIMS`,
    description,
    authors: whiteLabel && workspaceName ? [{ name: workspaceName }] : undefined,
    creator: whiteLabel ? workspaceName : "TRIMS",
    icons: data?.branding?.favicon ? { icon: data.branding.favicon } : undefined,
    robots: data?.dashboard?.do_index ? { index: true, follow: true } : { index: false, follow: false },
    openGraph: { title, description, siteName: whiteLabel ? workspaceName || title : "TRIMS" },
    twitter: { card: "summary", title, description },
  };
}

export default function PublicDashboardPage() {
  return <PublicDashboardClient />;
}
