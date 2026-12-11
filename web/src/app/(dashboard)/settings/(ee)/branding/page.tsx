"use client";

import { motion } from "framer-motion";
import { BrandingPanel } from "@/ee/branding-panel";

// The form itself is BrandingPanel, which the Dashboards page also opens in its
// "Brand & domain" box, so the two can never drift apart.
export default function BrandingSettingsPage() {
  return (
    <motion.div
      initial={{ opacity: 0, y: 4 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.2 }}
      className="space-y-5"
    >
      <header>
        <h2 className="hidden md:block text-2xl font-bold tracking-tight text-[var(--text-100)]">Brand &amp; White-Label</h2>
        <p className="hidden md:block text-sm text-[var(--text-300)] mt-1">
          Customize how your workspace looks to team members and visitors, and serve dashboards on your own domain.
        </p>
      </header>

      <BrandingPanel />
    </motion.div>
  );
}
