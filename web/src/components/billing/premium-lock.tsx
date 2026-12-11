"use client";

import { IconSparkles } from "@tabler/icons-react";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";
import { useUpgradeStore } from "@/lib/store/upgrade-store";

/**
 * Small "Pro"/"Business" pill used to mark premium controls.
 *
 * `tone` exists because the default styling is brand-on-brand: brand text on a
 * 10% brand fill. Inside a filled `bg-[var(--brand)]` button that renders as an
 * empty outline, so use tone="onBrand" whenever the badge sits on a brand-filled
 * surface.
 */
export function ProBadge({
  plan = "Pro",
  tone = "default",
  className,
}: {
  plan?: string;
  tone?: "default" | "onBrand";
  className?: string;
}) {
  return (
    <Badge
      // variant="outline" so the Badge's default `bg-primary
      // text-primary-foreground` never participates. Those are brand-coloured
      // too, and relying on tailwind-merge to strip them left the pill one
      // override away from being indigo-on-indigo again.
      variant="outline"
      className={cn(
        "gap-1 whitespace-nowrap text-[11px] font-semibold leading-none",
        tone === "onBrand"
          // Solid ink pill on the brand fill: white on the black button in light
          // mode, dark on the light button in dark mode.
          //
          // This was `bg-[var(--brand)] text-[var(--brand)]`: brand text on a brand
          // pill on a brand button, so the badge was invisible and every locked
          // create button (Embed's New Token, Workflows, Webhooks, QR) showed as a
          // black block with an unexplained empty space after the "+".
          ? "border-transparent bg-[var(--brand-ink)] text-[var(--brand)]"
          : "border-[rgba(var(--brand-rgb),0.3)] bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]",
        className
      )}
    >
      <IconSparkles size={11} stroke={2} />
      {plan}
    </Badge>
  );
}

// Hook to open the global upgrade modal with context.
export function useUpgrade() {
  const openUpgrade = useUpgradeStore((s) => s.openUpgrade);
  return openUpgrade;
}
