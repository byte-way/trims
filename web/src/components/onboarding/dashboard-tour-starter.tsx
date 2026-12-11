"use client";

/**
 * Starts the product tour on a new workspace.
 *
 * The tour itself lives in product-tour.ts, the one definition both entry points import, so
 * an edit always reaches the tour that runs.
 *
 * The delay is not cosmetic: the first step points at the sidebar and the tour measures its
 * target with getBoundingClientRect, so it has to run after the shell has laid out. Without
 * it the spotlight lands on a zero-size box.
 */

import { useEffect } from "react";
import { useTour } from "@/components/onboarding/tour-provider";
import { productTour } from "@/components/onboarding/product-tour";

export function DashboardTourStarter() {
  const { startTour, isActive } = useTour();

  useEffect(() => {
    if (isActive) return;
    // startTour is a no-op when the tour is marked `once` and already completed, so this
    // does not need its own guard against re-running.
    const id = window.setTimeout(() => startTour(productTour), 600);
    return () => window.clearTimeout(id);
  }, [isActive, startTour]);

  return null;
}
