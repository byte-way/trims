"use client";

import { usePathname, useRouter } from "next/navigation";
import Link from "next/link";
import { cn } from "@/lib/utils";
import { withoutWhiteLabel } from "@/ee/flags";
import {
  IconAlertTriangle, IconArrowsRightLeft, IconBell, IconBuilding, IconCreditCard, IconGlobe, IconKey,
  IconPalette, IconShield, IconUser,
} from "@tabler/icons-react";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";

// The settings frame: header, left nav and content column.
//
// Shared by /settings/* (its layout) and /billing (its own layout). Billing lives
// outside the /settings route group, so it renders this frame itself to keep the
// settings nav, and a way back, on screen.
const SETTINGS_NAV = withoutWhiteLabel([
  { href: "/settings", label: "Profile", icon: IconUser, exact: true },
  { href: "/settings/workspace", label: "Workspace", icon: IconBuilding },
  { href: "/billing", label: "Billing", icon: IconCreditCard },
  { href: "/settings/branding", label: "Brand & White-Label", icon: IconPalette },
  { href: "/settings/security", label: "Security", icon: IconShield },
  // API keys are managed in one place, /api-tokens (also in the sidebar).
  // /settings/api only forwards there.
  { href: "/api-tokens", label: "API Tokens", icon: IconKey },
  { href: "/settings/postbacks", label: "Postbacks", icon: IconArrowsRightLeft },
  { href: "/settings/domains", label: "Domains", icon: IconGlobe },
  { href: "/settings/notifications", label: "Notifications", icon: IconBell },
  { href: "/settings/danger", label: "Danger Zone", icon: IconAlertTriangle, danger: true },
] as const);

export function SettingsShell({ children }: { children: React.ReactNode }) {
  const pathname = usePathname() ?? "";
  const router = useRouter();
  const isActive = (href: string, exact?: boolean) =>
    exact ? pathname === href : pathname === href || pathname.startsWith(href + "/");
  const currentNav = SETTINGS_NAV.find((item) => isActive(item.href, "exact" in item ? item.exact : false));

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-2xl font-bold tracking-tight">Settings</h1>
        <p className="text-sm text-muted-foreground">Manage your account and workspace preferences</p>
      </div>

      <div className="flex flex-col gap-6 md:flex-row">
        <nav aria-label="Settings" className="hidden w-56 shrink-0 md:block">
          <div className="sticky top-4 space-y-1">
            {SETTINGS_NAV.map((item) => {
              const active = isActive(item.href, "exact" in item ? item.exact : false);
              const danger = "danger" in item && item.danger;
              return (
                <Link
                  key={item.href}
                  href={item.href}
                  aria-current={active ? "page" : undefined}
                  className={cn(
                    "flex items-center gap-3 rounded-lg px-3 py-2 text-sm font-medium transition-colors",
                    active ? "bg-secondary text-foreground" : "text-muted-foreground hover:bg-secondary/50 hover:text-foreground",
                    danger && !active && "text-[var(--danger)] hover:text-[var(--danger)]",
                  )}
                >
                  <item.icon className={cn("h-4 w-4", active && "text-primary")} />
                  {item.label}
                </Link>
              );
            })}
          </div>
        </nav>

        <div className="md:hidden">
          <Select value={currentNav?.href ?? "/settings"} onValueChange={(value) => router.push(value)}>
            <SelectTrigger className="w-full" aria-label="Settings section">
              <SelectValue>
                <div className="flex items-center gap-2">
                  {currentNav && <currentNav.icon className="h-4 w-4" />}
                  {currentNav?.label ?? "Settings"}
                </div>
              </SelectValue>
            </SelectTrigger>
            <SelectContent>
              {SETTINGS_NAV.map((item) => (
                <SelectItem key={item.href} value={item.href}>
                  <div className="flex items-center gap-2">
                    <item.icon className="h-4 w-4" />
                    {item.label}
                  </div>
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>

        <div className="min-w-0 flex-1">{children}</div>
      </div>
    </div>
  );
}
