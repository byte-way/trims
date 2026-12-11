"use client";

import Link from "next/link";
import { motion } from "framer-motion";
import { Button } from "@/components/ui/button";
import { PageHeader } from "@/components/shared/page-shell";

export default function ConnectSitePage() {
  return (
    <motion.div
      initial={{ opacity: 0, y: 4 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.2 }}
      className="space-y-5"
    >
      <PageHeader
        eyebrow="Tracking"
        title="Connect site"
        description="Website tracking, signup capture, and sale reporting are upcoming."
      />
      <section className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-6 py-14 text-center">
        <span className="inline-flex rounded-full border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-2.5 py-1 text-[11px] font-semibold uppercase tracking-wide text-[var(--text-300)]">
          Upcoming
        </span>
        <h2 className="mt-4 text-[20px] font-semibold text-[var(--text-100)]">
          Website connection is not available yet
        </h2>
        <p className="mx-auto mt-2 max-w-xl text-[13px] leading-relaxed text-[var(--text-300)]">
          Browser tracking snippets, signup capture, and server-side sale reporting
          are under development. No tracking script or conversion endpoint is available now.
        </p>
        <Button asChild variant="outline" className="mt-5 h-9 text-[13px]">
          <Link href="/analytics">View available analytics</Link>
        </Button>
      </section>
    </motion.div>
  );
}
