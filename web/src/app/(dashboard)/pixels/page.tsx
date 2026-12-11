"use client";

import Link from "next/link";
import { motion } from "framer-motion";
import { Button } from "@/components/ui/button";
import { PageHeader } from "@/components/shared/page-shell";

export default function PixelsPage() {
  return (
    <motion.div
      initial={{ opacity: 0, y: 4 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.2 }}
      className="space-y-5"
    >
      <PageHeader
        eyebrow="Revenue"
        title="Pixels & ad platforms"
        description="Browser pixels and ad-platform connections are upcoming."
      />

      <section className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-6 py-14 text-center">
        <span className="inline-flex rounded-full border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-2.5 py-1 text-[11px] font-semibold uppercase tracking-wide text-[var(--text-300)]">
          Upcoming
        </span>
        <h2 className="mt-4 text-[20px] font-semibold text-[var(--text-100)]">
          Ad platform pixels are not available yet
        </h2>
        <p className="mx-auto mt-2 max-w-xl text-[13px] leading-relaxed text-[var(--text-300)]">
          Browser pixel setup, Meta and TikTok event delivery, and Google/LinkedIn
          connections are still under development. Conversion tracking through
          TRIMS conversion events remains available separately.
        </p>
        <Button asChild variant="outline" className="mt-5 h-9 text-[13px]">
          <Link href="/conversions">Go to conversions</Link>
        </Button>
      </section>
    </motion.div>
  );
}
