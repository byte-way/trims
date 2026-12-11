"use client";

import { usePathname } from "next/navigation";
import Link from "next/link";
import { cn } from "@/lib/utils";
import { useState } from "react";
import { IconBell, IconBuilding, IconChartBar, IconChevronRight, IconCreditCard, IconDots, IconFileText, IconHelp, IconHistory, IconLayoutDashboard, IconLink, IconLogout, IconQrcode, IconSettings, IconSpeakerphone, IconUsers } from "@tabler/icons-react";
import { useAuth } from "@/lib/auth-context";
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
  SheetTrigger,
} from "@/components/ui/sheet";

const MAIN_NAV = [
  { href: "/dashboard", icon: IconLayoutDashboard, label: "Home" },
  { href: "/links", icon: IconLink, label: "Links" },
  { href: "/analytics", icon: IconChartBar, label: "Analytics" },
  { href: "/qr", icon: IconQrcode, label: "QR" },
];

const MORE_NAV = [
  { href: "/campaigns", icon: IconSpeakerphone, label: "Campaigns" },
  { href: "/reports", icon: IconFileText, label: "Reports" },
  { href: "/team", icon: IconUsers, label: "Team" },
  { href: "/notifications", icon: IconBell, label: "Notifications" },
  { href: "/settings", icon: IconSettings, label: "Settings" },
  { href: "/billing", icon: IconCreditCard, label: "Billing" },
  { href: "/audit-logs", icon: IconHistory, label: "Audit Logs" },
  { href: "/help", icon: IconHelp, label: "Help" },
];

export function MobileNav() {
  const pathname = usePathname();
  const { logout } = useAuth();
  const [moreOpen, setMoreOpen] = useState(false);

  const isActive = (href: string) =>
    href === "/dashboard" ? pathname === "/dashboard" : pathname.startsWith(href);
  // On a page listed under More, no bottom tab looked selected.
  const moreActive = MORE_NAV.some((item) => isActive(item.href));

  return (
    // safe-area-pb keeps the bar above the iPhone home indicator.
    <nav data-tour="mobile-nav" aria-label="Main" className="md:hidden fixed bottom-0 left-0 right-0 z-50 border-t border-border bg-background/95 backdrop-blur-lg pb-[env(safe-area-inset-bottom)]">
      <div className="flex items-center justify-around h-16 px-2">
        {MAIN_NAV.map((item) => {
          const active = isActive(item.href);
          return (
            <Link
              key={item.href}
              href={item.href}
              aria-current={active ? "page" : undefined}
              className={cn(
                "flex flex-col items-center justify-center gap-1 py-2 px-3 rounded-lg transition-colors min-w-[64px]",
                active
                  ? "text-primary"
                  : "text-muted-foreground hover:text-foreground"
              )}
            >
              <item.icon size={20} stroke={1.5} className={cn(active && "text-[var(--brand)]")} />
              <span className="text-[11px] font-medium whitespace-nowrap">{item.label}</span>
            </Link>
          );
        })}

        {/* More menu */}
        <Sheet open={moreOpen} onOpenChange={setMoreOpen}>
          <SheetTrigger asChild>
            <button
              type="button"
              data-tour="mobile-more"
              aria-label={moreActive ? "More (current section)" : "More"}
              className={cn(
                "flex flex-col items-center justify-center gap-1 py-2 px-3 rounded-lg transition-colors min-w-[64px]",
                moreOpen || moreActive
                  ? "text-[var(--brand)]"
                  : "text-[var(--text-300)] hover:text-[var(--text-100)]"
              )}
            >
              <IconDots size={20} stroke={1.5} />
              <span className="text-[11px] font-medium whitespace-nowrap">More</span>
            </button>
          </SheetTrigger>
          <SheetContent side="bottom" className="flex flex-col h-auto max-h-[80vh] rounded-t-2xl px-4 pb-[max(16px,env(safe-area-inset-bottom))]">
            <SheetHeader className="py-3 shrink-0">
              <SheetTitle className="text-left text-base">Menu</SheetTitle>
            </SheetHeader>
            <div className="flex-1 overflow-y-auto scrollbar-thin -mx-1 px-1">
              <div className="rounded-xl border border-[var(--border-subtle)] overflow-hidden divide-y divide-[var(--border-subtle)] mb-2">
                {MORE_NAV.map((item) => {
                  const active = isActive(item.href);
                  return (
                    <Link
                      key={item.href}
                      href={item.href}
                      onClick={() => setMoreOpen(false)}
                      aria-current={active ? "page" : undefined}
                      className={cn(
                        "flex items-center gap-3 px-3.5 h-12 transition-colors",
                        active
                          ? "bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]"
                          : "text-[var(--text-200)] hover:bg-[var(--bg-overlay)]"
                      )}
                    >
                      <span className={cn(
                        "flex h-8 w-8 shrink-0 items-center justify-center rounded-lg",
                        active ? "bg-[rgba(var(--brand-rgb),0.15)] text-[var(--brand)]" : "bg-[var(--bg-overlay)] text-[var(--text-300)]"
                      )}>
                        <item.icon size={17} stroke={1.5} />
                      </span>
                      <span className="text-sm font-medium flex-1">{item.label}</span>
                      <IconChevronRight size={15} stroke={1.5} className="text-[var(--text-400)]" />
                    </Link>
                  );
                })}
                <button
                  type="button"
                  onClick={() => {
                    setMoreOpen(false);
                    void logout();
                  }}
                  className="flex w-full items-center gap-3 px-3.5 h-12 text-[var(--danger)] transition-colors hover:bg-[var(--bg-overlay)]"
                >
                  <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-[rgba(var(--danger-rgb,239,68,68),0.08)]">
                    <IconLogout size={17} stroke={1.5} />
                  </span>
                  <span className="text-sm font-medium flex-1 text-left">Sign out</span>
                  <IconChevronRight size={15} stroke={1.5} className="text-[var(--danger)]" />
                </button>
              </div>
            </div>
          </SheetContent>
        </Sheet>
      </div>
    </nav>
  );
}
