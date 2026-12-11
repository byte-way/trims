"use client";

/**
 * Global search / command palette (⌘K).
 *
 * Links are fetched from /api/links, which matches short code, alias, title and
 * destination URL server-side. Because the server can match on a field we do not
 * render, cmdk's own filter is turned off (shouldFilter={false}) or it would drop
 * those rows again on the client. Static entries are matched here, by label plus
 * a keyword list, so "domain", "2fa", "invoice" or "dns" find the right pages.
 *
 * Every app page is listed, and every href points at a real route.
 */

import { useEffect, useCallback, useMemo, useState } from "react";
import { format } from "date-fns";
import {
  IconApi, IconBell, IconBolt, IconBuildingStore, IconChartBar, IconChartDots3,
  IconCreditCard, IconFileText, IconHelp, IconHistory, IconLayoutDashboard,
  IconLink, IconLoader2, IconPalette, IconPlus, IconQrcode, IconSearch,
  IconSettings, IconShieldLock, IconShoppingCart, IconSpeakerphone, IconTag,
  IconTrash, IconUsers, IconWebhook, IconWorld,
} from "@tabler/icons-react";
import { useRouter } from "next/navigation";
import { useQuery } from "@tanstack/react-query";
import { useAppStore } from "@/lib/store";
import { useAuth } from "@/lib/auth-context";
import { useNewLinkStore } from "@/lib/store/new-link-store";
import { backendUrl } from "@/lib/backend";
import { toast } from "sonner";
import { withoutWhiteLabel } from "@/ee/flags";
import {
  CommandDialog, CommandEmpty, CommandGroup, CommandInput,
  CommandItem, CommandList, CommandSeparator, CommandShortcut,
} from "@/components/ui/command";

type NavEntry = {
  label: string;
  href: string;
  icon: any;
  shortcut?: string;
  /** Extra words that should match this entry. */
  keywords?: string[];
  /** Shown in the collapsed list when the query is empty. */
  primary?: boolean;
};

// Every href below corresponds to a real directory under web/src/app. Keep the
// two in step when adding an entry.
const PAGES: NavEntry[] = withoutWhiteLabel([
  { label: "Overview", href: "/dashboard", icon: IconLayoutDashboard, shortcut: "G D", keywords: ["home", "overview", "start"], primary: true },
  { label: "Links", href: "/links", icon: IconLink, shortcut: "G L", keywords: ["urls", "short links", "slugs"], primary: true },
  { label: "Analytics", href: "/analytics", icon: IconChartBar, shortcut: "G A", keywords: ["stats", "clicks", "traffic", "referrers"], primary: true },
  { label: "Advanced analytics", href: "/analytics/advanced", icon: IconChartDots3, keywords: ["cohorts", "retention", "funnels", "deep"] },
  { label: "QR Codes", href: "/qr", icon: IconQrcode, keywords: ["qr", "scan", "barcode"], primary: true },
  { label: "Campaigns", href: "/campaigns", icon: IconSpeakerphone, keywords: ["utm", "marketing"], primary: true },
  { label: "Dashboards", href: "/dashboards", icon: IconLayoutDashboard, keywords: ["custom dashboard", "widgets"] },
  { label: "Reports", href: "/reports", icon: IconFileText, keywords: ["export", "csv", "download", "scheduled"], primary: true },
  { label: "Team", href: "/team", icon: IconUsers, keywords: ["members", "invite", "seats", "roles", "permissions"], primary: true },
  { label: "Workflows", href: "/workflows", icon: IconBolt, keywords: ["automation", "rules", "triggers"] },
  { label: "Webhooks", href: "/webhooks", icon: IconWebhook, keywords: ["events", "callbacks", "payload"] },
  { label: "Embed", href: "/embed", icon: IconApi, keywords: ["iframe", "embed", "share stats"] },
  // The one place for API keys; /settings/api only points here.
  { label: "API tokens", href: "/api-tokens", icon: IconApi, keywords: ["api key", "api keys", "token", "developer", "secret", "api settings", "scopes", "rate limit"] },
  { label: "Audit logs", href: "/audit-logs", icon: IconHistory, keywords: ["history", "activity", "who changed"] },
  { label: "Notifications", href: "/notifications", icon: IconBell, keywords: ["alerts", "inbox"] },
  { label: "Billing", href: "/billing", icon: IconCreditCard, keywords: ["plan", "upgrade", "invoice", "subscription", "payment", "pro"], primary: true },
  { label: "Settings", href: "/settings", icon: IconSettings, keywords: ["preferences", "profile", "account"], primary: true },
  // Settings sub-pages. "Domains" is the one people search for most.
  { label: "Domains", href: "/settings/domains", icon: IconWorld, keywords: ["custom domain", "dns", "cname", "hostname", "vanity url"] },
  { label: "Workspace settings", href: "/settings/workspace", icon: IconSettings, keywords: ["workspace", "rename", "slug", "logo", "delete workspace", "transfer ownership", "new owner"] },
  { label: "Security", href: "/settings/security", icon: IconShieldLock, keywords: ["2fa", "two factor", "password", "sessions", "totp", "authenticator"] },
  { label: "Branding", href: "/settings/branding", icon: IconPalette, keywords: ["logo", "colours", "colors", "white label", "theme"] },
  { label: "Notification settings", href: "/settings/notifications", icon: IconBell, keywords: ["email preferences", "digest", "mute"] },
  { label: "Postbacks", href: "/settings/postbacks", icon: IconWebhook, keywords: ["postback", "s2s", "server to server"] },
  { label: "Danger zone", href: "/settings/danger", icon: IconTrash, keywords: ["delete account", "close account", "export data", "leave workspaces"] },
  // Help is the entry people reach for when something is wrong, so it carries the
  // words they type at that moment rather than only its own name.
  { label: "Help & troubleshooting", href: "/help", icon: IconHelp, keywords: ["help", "support", "faq", "docs", "how do i", "problem", "not working", "broken", "error", "guide", "contact"], primary: true },
]);

// Shortcut hints must match a handler below. Export has no single-key shortcut:
// a bare key would start a download whenever it was pressed outside a text
// field.
const ACTIONS: NavEntry[] = [
  { label: "Create new link", href: "/links", icon: IconPlus, shortcut: "N", keywords: ["shorten", "new url", "add link"] },
  { label: "Generate QR code", href: "/qr", icon: IconQrcode, shortcut: "Q", keywords: ["qr"] },
  { label: "New campaign", href: "/campaigns", icon: IconSpeakerphone, keywords: ["campaign"] },
  { label: "Export analytics as CSV", href: "/reports", icon: IconFileText, keywords: ["export", "download", "csv", "spreadsheet"] },
];

type LinkResult = {
  id: string;
  shortCode?: string;
  alias?: string;
  title?: string;
  shortUrl?: string;
  originalUrl?: string;
  clickCount?: number;
};

/**
 * Every whitespace-separated term in the query has to appear in the label or one
 * of the keywords. Substring rather than prefix matching, so "domai" finds
 * "Domains" and "dns" finds it too.
 */
function matchesQuery(query: string, entry: NavEntry): boolean {
  const q = query.trim().toLowerCase();
  if (!q) return true;
  const haystack = [entry.label, entry.href, ...(entry.keywords ?? [])].join(" ").toLowerCase();
  return q.split(/\s+/).every((term) => haystack.includes(term));
}

/** The visible search box of the current page, if it has one. */
function findPageSearchInput(): HTMLInputElement | null {
  const candidates = document.querySelectorAll<HTMLInputElement>(
    'main [data-page-search], main input[type="search"], main input[placeholder^="Search" i], main input[aria-label^="Search" i]',
  );
  for (const el of Array.from(candidates)) {
    if (!el.disabled && el.offsetParent !== null) return el;
  }
  return null;
}

async function exportWorkspaceData(workspaceId: string) {
  if (!workspaceId) {
    toast.error("No workspace selected");
    return;
  }

  try {
    // Absolute backend URL. A relative "/api/..." only worked because
    // components/system/fetch-proxy.tsx monkey-patches window.fetch to rewrite
    // string paths; relying on that global is fragile and it does not cover
    // Request objects.
    const response = await fetch(
      backendUrl(`/api/analytics-export?workspace=${encodeURIComponent(workspaceId)}&format=csv`),
      { credentials: "include" }
    );
    if (!response.ok) {
      // Free/lower-tier users hit the plan gate: surface the upgrade modal
      // instead of downloading a 403 error blob.
      if (response.status === 403) {
        const body = await response.json().catch(() => null);
        if (body && body.code === "upgrade_required") {
          const { triggerUpgrade } = await import("@/lib/store/upgrade-store");
          triggerUpgrade({ feature: body.feature, requiredPlan: body.requiredPlan, message: body.error });
          return;
        }
      }
      throw new Error("Export failed");
    }

    const blob = await response.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    // This is the analytics export, not the links list.
    a.download = `trims-analytics-${format(new Date(), "yyyy-MM-dd")}.csv`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    // Revoking straight after click() can cancel the download in Safari.
    setTimeout(() => URL.revokeObjectURL(url), 10_000);
    toast.success("Export downloaded");
  } catch {
    toast.error("Failed to export data");
  }
}

export function CommandPalette() {
  const { commandOpen, setCommandOpen, activeWorkspace } = useAppStore();
  const { user } = useAuth();
  const router = useRouter();
  const [gPressed, setGPressed] = useState(false);
  const [query, setQuery] = useState("");
  const [debouncedQuery, setDebouncedQuery] = useState("");

  const workspaceId = activeWorkspace?.id ?? "";
  const isOperator = user?.platformRole === "support" || user?.platformRole === "superadmin";

  // Reset on close so the next ⌘K starts clean rather than resuming a stale search.
  useEffect(() => {
    if (!commandOpen) {
      setQuery("");
      setDebouncedQuery("");
    }
  }, [commandOpen]);

  // Debounced so typing does not fire a request per keystroke.
  useEffect(() => {
    const t = setTimeout(() => setDebouncedQuery(query.trim()), 200);
    return () => clearTimeout(t);
  }, [query]);

  // An empty query fetches the newest links for the "Recent" group. Same request
  // either way, so the result is cached across both states.
  const { data: linkData, isFetching: linksFetching, isError: linksError } = useQuery<{ links: LinkResult[] }>({
    queryKey: ["command-palette-links", workspaceId, debouncedQuery],
    queryFn: async () => {
      const params = new URLSearchParams({
        workspace: workspaceId,
        limit: "6",
        offset: "0",
        sort: debouncedQuery ? "click_count" : "created_at",
        order: "desc",
      });
      if (debouncedQuery) params.set("search", debouncedQuery);
      const res = await fetch(backendUrl(`/api/links?${params}`), { credentials: "include" });
      if (!res.ok) throw new Error("Failed to search links");
      return res.json();
    },
    enabled: commandOpen && !!workspaceId,
    staleTime: 30_000,
    // A failed search must not blank the palette; the static entries still work.
    retry: false,
  });

  const links = linkData?.links ?? [];

  const visibleActions = useMemo(() => ACTIONS.filter((a) => matchesQuery(query, a)), [query]);
  const visiblePages = useMemo(() => {
    const q = query.trim();
    const matched = PAGES.filter((p) => matchesQuery(q, p));
    // With no query the full list is a wall of thirty rows, so show the common
    // ones. Once the user types, search the lot.
    if (!q) return matched.filter((p) => p.primary);
    return matched;
  }, [query]);

  const operatorEntry: NavEntry = { label: "Operator console", href: "/admin", icon: IconShieldLock, keywords: ["admin", "operator", "support", "impersonate", "ban"] };
  const showOperator = isOperator && matchesQuery(query, operatorEntry);

  // Keyboard shortcuts
  useEffect(() => {
    let gTimeout: ReturnType<typeof setTimeout>;

    function onKeyDown(e: KeyboardEvent) {
      // Don't capture if user is typing in an input
      const target = e.target as HTMLElement;
      if (target.tagName === "INPUT" || target.tagName === "TEXTAREA" || target.isContentEditable) return;

      // Cmd+K / Ctrl+K
      if ((e.metaKey || e.ctrlKey) && e.key === "k") {
        e.preventDefault();
        setCommandOpen(!commandOpen);
        return;
      }

      // Single-key shortcuts must not fire while the palette (or any dialog) is
      // open: "e" would kick off a CSV export from behind the overlay.
      if (commandOpen) return;

      // "G then X" navigation
      if (e.key === "g" && !e.metaKey && !e.ctrlKey) {
        setGPressed(true);
        gTimeout = setTimeout(() => setGPressed(false), 800);
        return;
      }

      if (gPressed) {
        setGPressed(false);
        clearTimeout(gTimeout);
        // Keep in step with the guide in components/shared/keyboard-shortcuts-modal.tsx.
        const map: Record<string, string> = {
          l: "/links", a: "/analytics", d: "/dashboard", s: "/settings", t: "/team", c: "/campaigns", q: "/qr",
        };
        if (map[e.key]) { e.preventDefault(); router.push(map[e.key]); return; }
      }

      if (e.altKey || e.metaKey || e.ctrlKey) return;
      if (e.key === "n") { e.preventDefault(); useNewLinkStore.getState().open(); return; }
      if (e.key === "q") { e.preventDefault(); router.push("/qr"); return; }
      // "/" focuses the current page's own search box when it has one, and
      // otherwise opens the palette, which searches everything.
      if (e.key === "/") {
        e.preventDefault();
        const pageSearch = findPageSearchInput();
        if (pageSearch) pageSearch.focus();
        else setCommandOpen(true);
        return;
      }
      if (e.key === "f") { e.preventDefault(); setCommandOpen(true); return; }
      // Export is not bound to a key: a single stray keypress should never
      // start a download.
    }

    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("keydown", onKeyDown);
      clearTimeout(gTimeout);
    };
  }, [workspaceId, commandOpen, setCommandOpen, gPressed, router]);

  const runCommand = useCallback(
    (command: () => void) => {
      setCommandOpen(false);
      command();
    },
    [setCommandOpen]
  );

  const runAction = useCallback((label: string, href: string) => {
    if (label === "Create new link") {
      useNewLinkStore.getState().open();
      return;
    }
    if (label === "Export analytics as CSV") {
      void exportWorkspaceData(workspaceId);
      return;
    }
    router.push(href);
  }, [router, workspaceId]);

  // "No results" only once the search for what was typed has finished, so it
  // does not flash during the debounce or show when the search failed.
  const searchSettled = query.trim() === debouncedQuery && !linksFetching;
  const nothingToShow =
    visibleActions.length === 0 && visiblePages.length === 0 && links.length === 0 && !showOperator;

  return (
    <CommandDialog
      open={commandOpen}
      onOpenChange={setCommandOpen}
      title="Search Trims"
      description="Search pages, links and actions, then press Enter."
      commandProps={{ shouldFilter: false, label: "Search Trims" }}
    >
      <CommandInput
        placeholder="Search links, pages and actions..."
        value={query}
        onValueChange={setQuery}
      />
      <CommandList className="max-h-[420px]">
        {nothingToShow && searchSettled && !linksError && (
          <CommandEmpty>No results for “{query}”.</CommandEmpty>
        )}

        {linksError && debouncedQuery && searchSettled && (
          <CommandGroup heading="Links">
            <CommandItem value="links-error" disabled>
              <IconSearch size={16} stroke={1.5} className="mr-2 text-[var(--text-400)]" />
              <span className="text-[var(--text-300)]">Couldn&apos;t search your links. Close and try again.</span>
            </CommandItem>
          </CommandGroup>
        )}

        {visibleActions.length > 0 && (
          <CommandGroup heading="Quick create">
            {visibleActions.map((action) => (
              <CommandItem
                key={action.label}
                value={`action-${action.label}`}
                onSelect={() => runCommand(() => runAction(action.label, action.href))}
              >
                <action.icon size={16} stroke={1.5} className="mr-2 text-[var(--text-300)]" />
                <span>{action.label}</span>
                {action.shortcut && <CommandShortcut>{action.shortcut}</CommandShortcut>}
              </CommandItem>
            ))}
          </CommandGroup>
        )}

        {(links.length > 0 || (linksFetching && debouncedQuery)) && (
          <>
            <CommandSeparator />
            <CommandGroup heading={debouncedQuery ? "Links" : "Recent links"}>
              {linksFetching && links.length === 0 && (
                <CommandItem value="links-loading" disabled>
                  <IconLoader2 size={16} className="mr-2 animate-spin text-[var(--text-400)]" />
                  <span className="text-[var(--text-400)]">Searching links…</span>
                </CommandItem>
              )}
              {links.map((link) => {
                const slug = link.shortCode || link.alias || "";
                const display = link.shortUrl?.replace(/^https?:\/\//, "") || link.alias || slug;
                return (
                  <CommandItem
                    key={link.id}
                    value={`link-${link.id}`}
                    onSelect={() => runCommand(() => router.push(`/analytics/${slug}`))}
                  >
                    <IconLink size={16} stroke={1.5} className="mr-2 shrink-0 text-[var(--text-300)]" />
                    <span className="truncate">{link.title || display}</span>
                    {link.title && (
                      <span className="ml-2 truncate font-mono text-[12px] text-[var(--text-400)]">{display}</span>
                    )}
                    <CommandShortcut>{(link.clickCount ?? 0).toLocaleString()} clicks</CommandShortcut>
                  </CommandItem>
                );
              })}
            </CommandGroup>
          </>
        )}

        {(visiblePages.length > 0 || showOperator) && (
          <>
            <CommandSeparator />
            <CommandGroup heading="Go to">
              {visiblePages.map((page) => (
                <CommandItem
                  key={page.href}
                  value={`page-${page.href}`}
                  onSelect={() => runCommand(() => router.push(page.href))}
                >
                  <page.icon size={16} stroke={1.5} className="mr-2 text-[var(--text-300)]" />
                  <span>{page.label}</span>
                  {page.shortcut && <CommandShortcut>{page.shortcut}</CommandShortcut>}
                </CommandItem>
              ))}
              {showOperator && (
                <CommandItem
                  value="page-admin"
                  onSelect={() => runCommand(() => router.push(operatorEntry.href))}
                >
                  <IconShieldLock size={16} stroke={1.5} className="mr-2 text-[rgb(var(--accent-rgb))]" />
                  <span>{operatorEntry.label}</span>
                </CommandItem>
              )}
            </CommandGroup>
          </>
        )}

        {!query.trim() && (
          <>
            <CommandSeparator />
            <CommandGroup heading="Tip">
              <CommandItem value="tip" disabled>
                <IconSearch size={16} stroke={1.5} className="mr-2 text-[var(--text-400)]" />
                <span className="text-[var(--text-400)]">
                  Type to search your links by slug, title or destination URL
                </span>
              </CommandItem>
            </CommandGroup>
          </>
        )}
      </CommandList>
    </CommandDialog>
  );
}
