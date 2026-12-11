"use client";

import { SettingsShell } from "@/components/settings/settings-shell";

// Billing sits at /billing (many links point there) but is a settings section, so
// it gets the same frame and keeps the settings nav on screen.
export default function BillingLayout({ children }: { children: React.ReactNode }) {
  return <SettingsShell>{children}</SettingsShell>;
}
