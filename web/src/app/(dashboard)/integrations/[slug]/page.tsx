"use client";

// Cloudflare Pages (next-on-pages) requires dynamic routes to run on the edge runtime.
export const runtime = "edge";

import { useEffect } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { IconArrowLeft, IconClock } from "@tabler/icons-react";

/**
 * Integration detail: gated while integrations are upcoming. A typed
 * /integrations/<slug> bounces back to the catalogue, so nobody can start a
 * connection that cannot be completed. The install machinery in
 * lib/integrations/{flows,use-installed}.ts and components/integrations/* stays
 * in place for when this ships; it has no entry point.
 */
export default function IntegrationDetailUpcomingPage() {
  const router = useRouter();

  useEffect(() => {
    router.replace("/integrations");
  }, [router]);

  return (
    <div className="flex min-h-[50vh] flex-col items-center justify-center text-center">
      <span className="mb-3 flex h-10 w-10 items-center justify-center rounded-full border border-[var(--border-subtle)] bg-[var(--bg-overlay)]">
        <IconClock className="h-4 w-4 text-[var(--text-300)]" />
      </span>
      <p className="text-[13px] font-medium text-[var(--text-100)]">Integrations are coming soon</p>
      <p className="mt-1 max-w-sm text-[12px] leading-relaxed text-[var(--text-300)]">
        Individual integrations cannot be connected yet. Taking you back to the catalogue.
      </p>
      <Link
        href="/integrations"
        className="mt-4 inline-flex items-center gap-1.5 rounded-[7px] border border-[var(--border-default)] bg-[var(--bg-elevated)] px-3 py-1.5 text-[12px] font-medium text-[var(--text-100)] transition-colors hover:bg-[var(--bg-overlay)]"
      >
        <IconArrowLeft className="h-3.5 w-3.5" /> Back to integrations
      </Link>
    </div>
  );
}
