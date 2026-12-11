"use client";

import { useEffect, useState } from "react";
import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import { useQuery } from "@tanstack/react-query";
import { IconBell, IconLogout, IconPlus, IconSearch, IconSettings, IconUser } from "@tabler/icons-react";
import { useAppStore } from "@/lib/store";
import { useAuth } from "@/lib/auth-context";
import { api, queryKeys } from "@/lib/api";
import { NewLinkSheet } from "@/components/links/new-link-sheet";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem,
  DropdownMenuSeparator, DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";

// Every top-level dashboard route. On a phone the pages hide their own <h1> (it
// would repeat this bar), so a route missing here left the screen with no title at
// all: Embed, Webhooks, Pixels and the rest showed an empty bar.
const PAGE_LABELS: Record<string, string> = {
  "/dashboard": "Overview",
  "/links": "Links",
  "/qr": "QR Codes",
  "/campaigns": "Campaigns",
  "/analytics": "Analytics",
  "/attribution": "Attribution",
  "/customers": "Customers",
  "/reports": "Reports",
  "/dashboards": "Dashboards",
  "/connect": "Connect site",
  "/pixels": "Pixels",
  "/conversions": "Conversions",
  "/team": "Team",
  "/audit-logs": "Audit Logs",
  "/workflows": "Workflows",
  "/api-tokens": "API Tokens",
  "/webhooks": "Webhooks",
  "/embed": "Embed",
  "/integrations": "Integrations",
  "/billing": "Billing",
  "/settings": "Settings",
  "/notifications": "Notifications",
  "/help": "Help",
};

/**
 * The label for the route, matched on whole path segments. A key matches only
 * itself or a sub-path, and the longest match wins, so /dashboards is
 * "Dashboards" and not "/dashboard"'s "Overview".
 */
function pageLabelFor(pathname: string): string {
  let matched = "";
  for (const key of Object.keys(PAGE_LABELS)) {
    if ((pathname === key || pathname.startsWith(`${key}/`)) && key.length > matched.length) {
      matched = key;
    }
  }
  return matched ? PAGE_LABELS[matched] : "";
}

export function Header() {
  const { setCommandOpen, activeWorkspace } = useAppStore();
  const { user, logout } = useAuth();
  const pathname = usePathname();
  const router = useRouter();
  const [isMac, setIsMac] = useState(true);
  useEffect(() => {
    setIsMac(/Mac|iPhone|iPad|iPod/i.test(navigator.platform || navigator.userAgent));
  }, []);

  const pageLabel = pageLabelFor(pathname);
  const workspaceName = activeWorkspace?.name?.trim() || "";

  // Same query (and key) the notifications page uses, so reading there clears
  // the dot here. The dot shows only when something is unread.
  const { data: notifications } = useQuery({
    queryKey: queryKeys.notifications.list(),
    queryFn: () => api.notifications.list(),
    enabled: !!user,
    staleTime: 30_000,
    refetchInterval: 60_000,
  });
  const unreadCount = (notifications ?? []).filter((n) => !n.read).length;

  return (
    <header className="flex h-[44px] items-center justify-between border-b border-[var(--border-subtle)] bg-[var(--bg-base)] pl-12 pr-3 md:pl-5 md:pr-5 sticky top-0 z-30 gap-2">
      {/* Left: Breadcrumb */}
      <div className="flex items-center gap-1.5 min-w-0">
        {workspaceName && (
          <>
            <span className="text-[12px] text-[var(--text-300)] hidden sm:inline max-w-[160px] truncate" title={workspaceName}>{workspaceName}</span>
            <span className="text-[12px] text-[var(--text-400)] hidden sm:inline" aria-hidden>/</span>
          </>
        )}
        {pageLabel && (
          // On a phone this is the page title (pages hide their own <h1> there), so it
          // gets a title's weight; on desktop it is a breadcrumb beside the workspace.
          <span className="truncate text-[15px] font-semibold text-[var(--text-100)] md:text-[13px] md:font-medium">{pageLabel}</span>
        )}
      </div>

      {/* Right actions */}
      <div className="flex items-center gap-1.5 md:gap-2 shrink-0">
        {/* Search trigger: full pill on desktop, icon-only on mobile */}
        <button
          type="button"
          data-tour="command-palette"
          onClick={() => setCommandOpen(true)}
          aria-keyshortcuts={isMac ? "Meta+K" : "Control+K"}
          className="hidden md:flex items-center w-[200px] h-[28px] rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-2.5 gap-2 text-[12px] text-[var(--text-400)] hover:border-[var(--border-default)] transition-colors"
        >
          <IconSearch size={12} stroke={1.5} aria-hidden />
          <span className="flex-1 text-left">Search or jump to... {isMac ? "⌘K" : "Ctrl K"}</span>
        </button>
        <button
          type="button"
          data-tour="command-palette-mobile"
          aria-label="Search"
          onClick={() => setCommandOpen(true)}
          className="md:hidden flex h-[28px] w-[28px] items-center justify-center rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-overlay)] hover:border-[var(--border-default)] transition-colors"
        >
          <IconSearch size={14} stroke={1.5} className="text-[var(--text-300)]" />
        </button>

        {/* Notifications. data-tour lives here, on the bell that is rendered, so the
            tour's "Alerts" step highlights it. */}
        <Link
          href="/notifications"
          data-tour="notifications"
          aria-label={unreadCount > 0 ? `Notifications, ${unreadCount} unread` : "Notifications"}
          className="relative flex h-[28px] w-[28px] items-center justify-center rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-overlay)] hover:border-[var(--border-default)] transition-colors"
        >
          <IconBell size={14} stroke={1.5} className="text-[var(--text-300)]" />
          {unreadCount > 0 && (
            <span aria-hidden className="absolute top-1 right-1 h-[5px] w-[5px] rounded-full bg-[var(--brand)]" />
          )}
        </Link>

        {/* New Link */}
        <NewLinkSheet>
          <button
            type="button"
            data-tour="new-link"
            aria-label="New link"
            className="flex items-center gap-1.5 h-[28px] px-3 rounded-[var(--r-md)] bg-[var(--brand)] text-[var(--brand-ink)] text-[12px] font-medium hover:bg-[var(--brand-hover)] active:scale-[0.99] transition-all"
          >
            <IconPlus size={13} stroke={2} aria-hidden />
            <span className="hidden sm:inline">New Link</span>
          </button>
        </NewLinkSheet>

        {/* User avatar with dropdown */}
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <button
              aria-label={user?.name ? `Account menu for ${user.name}` : "Account menu"}
              className="flex h-6 w-6 items-center justify-center rounded-full overflow-hidden border border-[var(--border-default)] hover:border-[var(--brand-border)] outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand)] transition-all">
              {user?.picture ? (
                <img src={user.picture} alt="" className="h-6 w-6 rounded-full" referrerPolicy="no-referrer" />
              ) : (
                <div className="flex h-6 w-6 items-center justify-center rounded-full bg-[var(--bg-overlay)] text-[11px] font-medium text-[var(--text-100)]" aria-hidden>
                  {user?.name?.charAt(0)?.toUpperCase() ?? "?"}
                </div>
              )}
            </button>
          </DropdownMenuTrigger>
          {/* Default popover surface: the --bg-overlay override matched the
              item focus colour, so the keyboard highlight was invisible. */}
          <DropdownMenuContent align="end" className="w-52 border-[var(--border-default)]">
            {user && (
              <>
                <div className="px-3 py-2">
                  <p className="text-[12px] font-medium text-[var(--text-100)] truncate">{user.name}</p>
                  <p className="text-[12px] text-[var(--text-300)] truncate">{user.email}</p>
                </div>
                <DropdownMenuSeparator className="bg-[var(--border-subtle)]" />
              </>
            )}
            {/* /settings is the Profile page; workspace-wide settings live at /settings/workspace. */}
            <DropdownMenuItem className="gap-2 text-[12px] text-[var(--text-200)]" onSelect={() => router.push("/settings")}>
              <IconUser size={14} stroke={1.5} /> Profile
            </DropdownMenuItem>
            <DropdownMenuItem className="gap-2 text-[12px] text-[var(--text-200)]" onSelect={() => router.push("/settings/workspace")}>
              <IconSettings size={14} stroke={1.5} /> Workspace settings
            </DropdownMenuItem>
            <DropdownMenuSeparator className="bg-[var(--border-subtle)]" />
            <DropdownMenuItem
              className="gap-2 text-[12px] text-[var(--danger)]"
              onSelect={() => { void logout(); }}
            >
              <IconLogout size={14} stroke={1.5} /> Sign out
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </header>
  );
}
