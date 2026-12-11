"use client";

import { useEffect, useState } from "react";
import { usePathname, useRouter } from "next/navigation";
import Link from "next/link";
import { useAuth } from "@/lib/auth-context";
import { Logo } from "@/components/brand/logo";
import { cn } from "@/lib/utils";
import {
  IconLayoutDashboard,
  IconUsers,
  IconBuildingSkyscraper,
  IconHistory,
  IconShieldLock,
  IconArrowLeft,
  IconLoader2,
  IconCurrencyDollar,
  IconLink,
  IconActivityHeartbeat,
  IconTrendingUp,
  IconToggleLeft,
  IconGift,
  IconMenu2,
  IconSpeakerphone,
} from "@tabler/icons-react";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetTitle, SheetTrigger } from "@/components/ui/sheet";
import { StepUpModal } from "@/components/admin/step-up-modal";

// Grouped so the sidebar reads as three jobs rather than one flat list:
// what is happening, who it is happening to, and what I did about it.
const NAV_GROUPS: { label: string; items: { href: string; label: string; icon: any }[] }[] = [
  {
    label: "Platform",
    items: [
      { href: "/admin", label: "Overview", icon: IconLayoutDashboard },
      { href: "/admin/growth", label: "Growth", icon: IconTrendingUp },
      { href: "/admin/revenue", label: "Revenue", icon: IconCurrencyDollar },
      { href: "/admin/promos", label: "Promo codes", icon: IconGift },
      { href: "/admin/health", label: "Health", icon: IconActivityHeartbeat },
    ],
  },
  {
    label: "Manage",
    items: [
      { href: "/admin/users", label: "Users", icon: IconUsers },
      // Write once to every user: website notification, email, or both.
      { href: "/admin/messages", label: "Messages", icon: IconSpeakerphone },
      { href: "/admin/workspaces", label: "Workspaces", icon: IconBuildingSkyscraper },
      { href: "/admin/links", label: "Links & abuse", icon: IconLink },
    ],
  },
  {
    label: "Govern",
    items: [
      { href: "/admin/controls", label: "Controls", icon: IconToggleLeft },
      { href: "/admin/operators", label: "Operators", icon: IconShieldLock },
      { href: "/admin/audit", label: "Audit log", icon: IconHistory },
    ],
  },
];

// "Overview" is /admin itself, so it must match exactly; every other item also
// stays highlighted on its sub-pages (e.g. /admin/users/<id>).
function isActiveItem(pathname: string, href: string) {
  return href === "/admin" ? pathname === "/admin" : pathname === href || pathname.startsWith(href + "/");
}

// The sidebar's contents, shared by the fixed desktop sidebar and the phone menu.
function SidebarBody({ pathname, role, onNavigate }: { pathname: string; role: string; onNavigate?: () => void }) {
  return (
    <>
      <div className="flex h-14 items-center gap-2 border-b border-white/[0.07] px-4">
        <Logo />
      </div>
      <div className="flex items-center gap-2 px-4 py-3">
        <IconShieldLock className="h-3.5 w-3.5 text-[#8F8F8F]" aria-hidden="true" />
        <span className="text-[12px] font-medium text-[#A1A1A1]">Operator</span>
        <span className="ml-auto rounded-full border border-white/[0.12] px-2 py-0.5 text-[11px] font-medium uppercase tracking-wide text-[#A1A1A1]">
          {role}
        </span>
      </div>
      <nav aria-label="Admin" className="flex-1 space-y-4 overflow-y-auto px-2 py-1">
        {NAV_GROUPS.map((group) => (
          <div key={group.label}>
            {/* #757575 on black is 4.6:1; the old #4A4A4A was about 2.3:1. */}
            <p className="px-2 pb-1 text-[11px] font-medium uppercase tracking-wide text-[#757575]">
              {group.label}
            </p>
            <div className="space-y-0.5">
              {group.items.map((item) => {
                const active = isActiveItem(pathname, item.href);
                const Icon = item.icon;
                return (
                  <Link
                    key={item.href}
                    href={item.href}
                    onClick={onNavigate}
                    aria-current={active ? "page" : undefined}
                    className={cn(
                      "flex items-center gap-2.5 rounded-md px-2 py-1.5 text-[12.5px] transition-colors",
                      active
                        ? "bg-white/[0.07] text-[#EDEDED]"
                        : "text-[#8F8F8F] hover:bg-white/[0.035] hover:text-[#EDEDED]"
                    )}
                  >
                    <Icon className="h-4 w-4" aria-hidden="true" />
                    {item.label}
                  </Link>
                );
              })}
            </div>
          </div>
        ))}
      </nav>
      <div className="border-t border-white/[0.07] p-2">
        <Link
          href="/dashboard"
          onClick={onNavigate}
          className="flex items-center gap-2 rounded-md px-2 py-1.5 text-[12.5px] text-[#8F8F8F] hover:bg-white/[0.035] hover:text-[#EDEDED]"
        >
          <IconArrowLeft className="h-4 w-4" aria-hidden="true" />
          Back to app
        </Link>
      </div>
    </>
  );
}

export default function AdminLayout({ children }: { children: React.ReactNode }) {
  const { user, loading, refetch } = useAuth();
  const router = useRouter();
  const pathname = usePathname() ?? "";
  const [menuOpen, setMenuOpen] = useState(false);

  const isAdmin = !!user && (user.platformRole === "support" || user.platformRole === "superadmin");
  const needs2FA = isAdmin && !user!.totpEnabled;

  // Close the phone menu whenever the route changes (also covers back/forward).
  useEffect(() => {
    setMenuOpen(false);
  }, [pathname]);

  // Force a fresh /auth/me on entry. The auth context caches the user for 60s,
  // so after an operator enables 2FA (or is granted a role) elsewhere, the
  // cached copy would keep the console gated with a stale totpEnabled=false.
  // Refetching here guarantees the gate reflects the current DB state.
  useEffect(() => {
    refetch();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    // Hide the portal's existence from non-operators: bounce to the app.
    if (!loading && !isAdmin) router.replace("/dashboard");
  }, [loading, isAdmin, router]);

  if (loading || !isAdmin) {
    return (
      <div className="admin-shell flex min-h-screen items-center justify-center bg-black">
        <IconLoader2 className="h-5 w-5 animate-spin text-[#6B6B6B]" />
      </div>
    );
  }

  // Operators must have 2FA enabled: the API enforces this too (403); this is
  // the friendly UI that tells them how to fix it.
  if (needs2FA) {
    return (
      <div className="admin-shell flex min-h-screen items-center justify-center bg-black px-6">
        <div className="max-w-md rounded-lg border border-white/[0.08] bg-black p-8 text-center">
          <div className="mx-auto mb-4 flex h-11 w-11 items-center justify-center rounded-full border border-white/[0.1]">
            <IconShieldLock className="h-5 w-5 text-[#EDEDED]" />
          </div>
          <h1 className="text-[15px] font-medium text-[#EDEDED]">Two-factor authentication required</h1>
          <p className="mt-2 text-[12px] leading-relaxed text-[#8F8F8F]">
            The operator console handles account impersonation, bans, and plan changes. To protect it,
            every operator must have two-factor authentication enabled. Turn on 2FA, then return here.
          </p>
          <div className="mt-6 flex flex-wrap justify-center gap-2">
            <Button size="sm" onClick={() => router.push("/settings/security")}>Enable 2FA</Button>
            <Button size="sm" variant="outline" onClick={() => refetch()}>I&apos;ve enabled it: recheck</Button>
            <Button size="sm" variant="ghost" onClick={() => router.push("/dashboard")}>Back to app</Button>
          </div>
        </div>
      </div>
    );
  }

  const role = user!.platformRole ?? "";

  return (
    <div className="admin-shell min-h-screen bg-black text-[#EDEDED]">
      {/* Fixed sidebar from md up only; below that it would leave a phone about 72px for the page. */}
      <aside className="fixed inset-y-0 left-0 z-30 hidden w-56 flex-col border-r border-white/[0.07] bg-black md:flex">
        <SidebarBody pathname={pathname} role={role} />
      </aside>

      {/* Phone and small tablet: a top bar with the same menu in a sheet. */}
      <div className="sticky top-0 z-30 flex h-14 items-center gap-3 border-b border-white/[0.07] bg-black px-4 md:hidden">
        <Sheet open={menuOpen} onOpenChange={setMenuOpen}>
          <SheetTrigger asChild>
            <Button variant="ghost" size="icon" className="h-9 w-9 shrink-0" aria-label="Open admin menu">
              <IconMenu2 className="h-5 w-5" />
            </Button>
          </SheetTrigger>
          {/* `admin-shell` again: Radix portals the sheet outside this layout. */}
          <SheetContent side="left" className="admin-shell flex w-64 flex-col border-white/[0.07] bg-black p-0 text-[#EDEDED]">
            <SheetTitle className="sr-only">Admin menu</SheetTitle>
            <SidebarBody pathname={pathname} role={role} onNavigate={() => setMenuOpen(false)} />
          </SheetContent>
        </Sheet>
        <Logo />
        <span className="ml-auto rounded-full border border-white/[0.12] px-2 py-0.5 text-[11px] font-medium uppercase tracking-wide text-[#A1A1A1]">
          {role}
        </span>
      </div>

      <main className="min-h-screen bg-black md:ml-56">
        <div className="mx-auto max-w-6xl px-4 py-6 md:px-8 md:py-8">{children}</div>
      </main>
      <StepUpModal />
    </div>
  );
}
