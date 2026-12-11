"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { usePathname } from "next/navigation";
// IconBell and IconCreditCard removed with the Notifications and Billing rows.
import { IconBolt, IconChartBar, IconChevronRight, IconCode, IconFileText, IconHelp, IconHistory, IconKey, IconLayoutDashboard, IconLayoutSidebarLeftCollapse, IconLayoutSidebarLeftExpand, IconLink, IconPresentation, IconQrcode, IconRoute, IconSettings, IconShieldLock, IconSparkles, IconSpeakerphone, IconUsers, IconUserSearch, IconWebhook, IconX } from "@tabler/icons-react";
import { cn } from "@/lib/utils";
import { useAppStore } from "@/lib/store";
import { useAuth } from "@/lib/auth-context";
import { LogoMark } from "@/components/brand/logo";
import { WorkspaceSwitcher } from "./workspace-switcher";
import { withoutWhiteLabel } from "@/ee/flags";
import { usePlanFeatures } from "@/lib/hooks/use-plan-features";
import { useTourOptional } from "@/components/onboarding/tour-provider";
import { useUpgrade } from "@/components/billing/premium-lock";
import { currentPlanLabel } from "@/lib/feature-min-plan";
import { PRICING_TIERS } from "@/lib/pricing-data";
import { foundingOfferLabel, isFoundingOfferActive } from "@/lib/founding-offer";
import {
  Tooltip, TooltipContent, TooltipProvider, TooltipTrigger,
} from "@/components/ui/tooltip";

// Which nav groups the user has opened. Versioned in the key so a future change to the
// group names cannot be read back as stale nonsense.
const NAV_GROUPS_KEY = "trims.nav.groups.v1";

// Price copy comes from the pricing source of truth, so the tooltip cannot
// advertise a number checkout does not charge. The founding offer is used only
// while its switch is on (src/lib/founding-offer.ts).
const PRO_MONTHLY = PRICING_TIERS.find((t) => t.id === "pro")?.price.monthly;
const UPGRADE_PRICE_HINT = isFoundingOfferActive(false)
  ? `Pro is ${foundingOfferLabel()}`
  : PRO_MONTHLY
    ? `unlock advanced analytics with Pro from $${PRO_MONTHLY}/mo`
    : "unlock advanced analytics with Pro";

const WORKSPACE_NAV = [
  { label: "Overview", href: "/dashboard", icon: IconLayoutDashboard },
  { label: "Links", href: "/links", icon: IconLink },
  { label: "QR Codes", href: "/qr", icon: IconQrcode },
  { label: "Campaigns", href: "/campaigns", icon: IconSpeakerphone },
] as const;

// Reading the data, not collecting it.
//
// Pixels and Conversions moved out to Tracking. This section had seven rows, and five of
// them were not destinations: Pixels is one-time setup, Conversions is the raw event feed,
// and Reports/Dashboards are outputs. What is left is the question a person
// arrives with (how is this performing, through which channel, for whom) plus the two
// artefacts they save.
const ANALYTICS_NAV = withoutWhiteLabel([
  { label: "Analytics", href: "/analytics", icon: IconChartBar },
  // Directly after Analytics because it answers the follow-up that page provokes:
  // "which of these channels earned the revenue?"
  { label: "Reports", href: "/reports", icon: IconFileText },
  { label: "Dashboards", href: "/dashboards", icon: IconPresentation },
] as const);

// Connect site, Pixels and Conversions are not in the menu until they ship. Each
// leads only to an "Upcoming" page, the same reason Integrations is not listed
// below. The pages still work by URL. Re-add a Tracking group here, with its tour
// step in product-tour.ts, on release.

// Governance and automation. Audit Logs sits with Team because both answer "who did
// what, and who may". It is a top-level route, so putting the entry in the settings
// sub-nav would navigate out of that layout and drop the sub-nav mid-task.
const PLATFORM_NAV = [
  { label: "Team", href: "/team", icon: IconUsers },
  { label: "Audit Logs", href: "/audit-logs", icon: IconHistory },
  { label: "Workflows", href: "/workflows", icon: IconBolt },
  // Integrations is not listed until it ships. The row only led to an "Upcoming"
  // page, and its detail pages bounce straight back: a dead end in the main menu.
  // /integrations still works by URL. Re-add the row here when it is released.
] as const;

const DEVELOPER_NAV = [
  { label: "API Tokens", href: "/api-tokens", icon: IconKey },
  { label: "Webhooks", href: "/webhooks", icon: IconWebhook },
  { label: "Embed", href: "/embed", icon: IconCode },
] as const;

// Billing and Notifications have no row. Billing lives in the Settings section nav
// (see settings/layout.tsx). Notifications open from the bell in the header, which
// shows at every breakpoint and carries the unread dot. Settings is a gear in the
// footer beside Help, shown in both sidebar states, so collapsing the rail keeps it.

function NavItem({
  href, icon: Icon, label, collapsed, dot, badge, isActive, comfy = false,
}: {
  href: string; icon: React.ComponentType<{ size?: number | string; stroke?: number | string; className?: string }>;
  label: string; collapsed: boolean; dot?: boolean;
  /** Short tag shown at the end of the row, e.g. "Soon" for unreleased areas. */
  badge?: string;
  isActive: boolean;
  /** Finger-sized rows for the phone drawer. 30px rows suit a cursor but are
   *  too tight for a thumb. */
  comfy?: boolean;
}) {
  const link = (
    <Link
      href={href}
      // In the collapsed rail the row is only an icon, so it needs a name of
      // its own; the tooltip is not one.
      aria-label={collapsed ? (badge ? `${label} (${badge.toLowerCase()})` : label) : undefined}
      aria-current={isActive ? "page" : undefined}
      className={cn(
        "relative flex items-center rounded-[var(--r-md)] mx-2 px-3 transition-all duration-150",
        comfy ? "h-10 text-[14px]" : "h-[30px] text-[13px]",
        "hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)]",
        // Inactive items use the ink tier, not the lighter body tier, so primary
        // navigation never reads as disabled. Weight, not colour, marks the
        // active item.
        isActive
          ? "bg-[var(--bg-overlay)] text-[var(--text-100)] font-semibold"
          : "text-[var(--text-100)] font-medium",
        collapsed && "justify-center mx-0 px-0"
      )}
    >
      {isActive && (
        <span className="absolute left-0 top-1/2 h-4 w-[2px] -translate-y-1/2 rounded-r bg-[var(--brand)]" />
      )}
      <Icon
        size={comfy ? 17 : 15}
        stroke={1.5}
        className={cn(
          "shrink-0 transition-colors",
          // Icons follow the labels up one tier. At --text-300 next to ink labels
          // they looked like a different, unrelated element.
          isActive ? "text-[var(--brand)]" : "text-[var(--text-200)]",
          !collapsed && (comfy ? "mr-3" : "mr-[9px]")
        )}
      />
      {!collapsed && (
        <span className={cn(
          "min-w-0 flex-1 leading-tight",
          badge ? "whitespace-nowrap" : "truncate"
        )}>
          {label}
        </span>
      )}
      {!collapsed && badge && (
        <span className="ml-2 shrink-0 whitespace-nowrap rounded-full border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-2 py-[2px] text-[10px] font-bold uppercase leading-none tracking-[0.08em] text-[var(--text-300)]">
          {badge}
        </span>
      )}
      {!collapsed && dot && !badge && <span className="ml-auto live-dot" />}
      {collapsed && dot && <span className="absolute right-1 top-1 live-dot" />}
    </Link>
  );

  if (collapsed) {
    return (
      <Tooltip>
        <TooltipTrigger asChild>{link}</TooltipTrigger>
        <TooltipContent side="right" sideOffset={8}>
          {badge ? `${label} (${badge.toLowerCase()})` : label}
        </TooltipContent>
      </Tooltip>
    );
  }
  return link;
}

/**
 * A nav group, optionally collapsible, so the rail shows a handful of rows. The
 * command palette in the header indexes every page for the rest.
 *
 * The icon rail (sidebar collapsed to 52px) never nests: items render flat with
 * tooltips. A group that contains the current page is always open, whatever the
 * stored state says.
 */
function NavSection({
  label, collapsed, collapsible = false, open = true, containsActive = false, tourId, onToggle, comfy = false, children,
}: {
  label: string;
  /** Anchor for a product tour step. The tour aims at groups, not individual rows. */
  tourId?: string;
  /** The whole sidebar is in icon-rail mode. */
  collapsed: boolean;
  collapsible?: boolean;
  open?: boolean;
  /** The current page lives in this group. Used only when it is collapsed. */
  containsActive?: boolean;
  onToggle?: () => void;
  /** Phone drawer: taller, finger-sized headings to match the comfy rows. */
  comfy?: boolean;
  children: React.ReactNode;
}) {
  const showChildren = collapsed || !collapsible || open;
  // An explicit collapse is honoured, so a user can be on a page inside a group they
  // closed. A dot on the heading answers "where am I" without reopening the group against
  // their wishes.
  const showActiveHint = collapsible && !open && containsActive;

  return (
    <div data-tour={tourId}>
      {!collapsed && (
        collapsible ? (
          <button
            type="button"
            onClick={onToggle}
            aria-expanded={open}
            className={cn("group flex w-full items-center gap-1 px-4 text-left", comfy ? "mt-4 h-9" : "mt-3 h-[28px]")}
          >
            {/* --text-max: true black in light, white in dark.

               The nav rows are --text-100 (#141414), only a shade lighter than --text-max, and no
               colour is darker than #000000, so colour alone cannot separate group labels from rows
               on 11px letter-spaced type. The hierarchy is carried by weight instead: 700 here
               against 500 on the rows, on top of the size, casing and tracking differences. */}
            <span className="text-[12px] font-bold uppercase tracking-[0.06em] text-[var(--text-max)]">
              {label}
            </span>
            {showActiveHint && (
              <span
                aria-label="contains the current page"
                className="h-[5px] w-[5px] shrink-0 rounded-full bg-[var(--brand)]"
              />
            )}
            <IconChevronRight
              size={13}
              aria-hidden
              className={cn(
                // Matched to the label rather than two tiers lighter. A control that looks
                // disabled is a control people do not press.
                "ml-auto text-[var(--text-200)] transition-transform duration-150 group-hover:text-[var(--text-100)]",
                open && "rotate-90"
              )}
            />
          </button>
        ) : (
          <div className={cn("flex items-center px-4", comfy ? "mt-4 h-9" : "mt-3 h-[28px]")}>
            {/* Same treatment as the collapsible headings, so a non-collapsible group does
                not look like a disabled version of one. Weight included: WORKSPACE is the
                only non-collapsible group, and it sits directly above ANALYTICS, so a
                mismatch here would be the most visible one on the page. */}
            <span className="text-[12px] font-bold uppercase tracking-[0.06em] text-[var(--text-max)]">
              {label}
            </span>
          </div>
        )
      )}
      {showChildren && <div className="space-y-[1px]">{children}</div>}
    </div>
  );
}

/**
 * @param inDrawer Rendered inside the mobile navigation drawer. The drawer is
 *   always full width, so the desktop collapse state is ignored there and the
 *   "Collapse sidebar" control (which would only shrink the desktop rail) is hidden.
 * @param onClose Drawer only: closes it. Drawn as the X in the header row, and also
 *   called before the upgrade picker opens so the two never stack on a phone.
 */
export function Sidebar({ inDrawer = false, onClose }: { inDrawer?: boolean; onClose?: () => void } = {}) {
  const { sidebarOpen: desktopOpen, toggleSidebar } = useAppStore();
  const sidebarOpen = inDrawer || desktopOpen;
  const { user } = useAuth();
  const isOperator = user?.platformRole === "support" || user?.platformRole === "superadmin";
  const pathname = usePathname();
  const openUpgrade = useUpgrade();

  // The plan picker, not /billing. The billing page is account admin (usage,
  // invoices, cancel); someone pressing "Upgrade" wants the plans, so they get the
  // same picker every locked feature opens.
  const startUpgrade = () => {
    onClose?.();
    openUpgrade();
  };

  // Real plan for the active workspace, from the same /api/billing source the
  // feature gates use, so the badge cannot disagree with what is unlocked.
  const { plan, resolved: planResolved } = usePlanFeatures();
  const planLabel = currentPlanLabel(plan);
  const isPaidPlan = planLabel !== "Free";

  const isActive = (href: string) =>
    href === "/dashboard" ? pathname === "/dashboard" : pathname.startsWith(href);

  // Which groups are open
  //
  // Read once on mount rather than kept in the global store: this is a per-browser
  // preference about chrome, not application state, and nothing else needs to observe it.
  const [openGroups, setOpenGroups] = useState<Record<string, boolean>>({});
  useEffect(() => {
    try {
      const raw = localStorage.getItem(NAV_GROUPS_KEY);
      if (raw) setOpenGroups(JSON.parse(raw) as Record<string, boolean>);
    } catch {
      // A corrupt value must not take the sidebar down; defaults are fine.
    }
  }, []);

  const toggleGroup = (key: string, currentlyOpen: boolean) => {
    setOpenGroups((prev) => {
      // Toggled against what is on screen, not against the stored value.
      //
      // With no stored entry the group may still be open because it holds the current page.
      // Negating the stored value would then compute `!false = true`, "open", for a group
      // the user can plainly see is already open, so the first click did nothing.
      const next = { ...prev, [key]: !currentlyOpen };
      try {
        localStorage.setItem(NAV_GROUPS_KEY, JSON.stringify(next));
      } catch {
        // Private mode or a full quota. The session still works, it just will not persist.
      }
      return next;
    });
  };

  // During a tour every group is open.
  //
  // The tour points at the nav to explain what the product does, and a collapsed group has
  // no element to point at: the spotlight renders nothing and the step looks
  // broken. Optional accessor so the sidebar cannot be taken down by the absence of a
  // TourProvider; if there is no tour running this is false.
  const tour = useTourOptional();
  const tourRunning = tour?.isActive === true;

  // Holding the current page is a DEFAULT, never an override.
  //
  // This was `stored || isActive`, which forced a group open whenever it contained the
  // current page, so clicking the chevron to collapse Analytics while sitting on
  // Dashboards did nothing at all, and the control read as broken. An explicit choice has
  // to beat a heuristic, or the heuristic is just a bug with a rationale.
  //
  // So: if the user has expressed a preference for this group, honour it. Only when they
  // have not does the active route decide, which still means a deep link or a hard refresh
  // lands with the relevant section already open.
  const groupOpen = (key: string, items: readonly { href: string }[]) => {
    if (tourRunning) return true;
    const explicit = openGroups[key];
    if (explicit !== undefined) return explicit;
    return items.some((i) => isActive(i.href));
  };

  return (
    <TooltipProvider delayDuration={0}>
      <aside data-tour="sidebar" className={cn(
        "flex h-full flex-col bg-[var(--bg-base)] shrink-0",
        // In the drawer the panel supplies the edge and the width; a fixed 220px here
        // is what left the empty strip beside the menu.
        inDrawer
          ? "w-full"
          : cn("border-r border-[var(--border-subtle)] transition-all duration-200", sidebarOpen ? "w-[220px]" : "w-[52px]")
      )}>
        {/* Logo area */}
        <div className={cn("flex items-center border-b border-[var(--border-subtle)] px-4 gap-2", inDrawer ? "h-14" : "h-[52px]")}>
          {sidebarOpen ? (
            <div className="flex items-center gap-2 w-full">
              <LogoMark size={28} />
              <span className="text-[18px] font-black leading-none tracking-[0.06em] text-[var(--text-100)]">TRIMS</span>
              <div className="ml-auto flex items-center gap-1.5">
              {/* Plan indicator, and on Free the upgrade entry point. Rendered only once the plan
                  has resolved, so it cannot flash the wrong tier while /api/billing is in flight.

                  On a paid plan this is a static status badge: knowing you are on Pro is useful. On
                  Free it becomes the upgrade button instead, because "Free" is not information the
                  customer needs; the useful thing in that slot is the way to change it. Same
                  footprint, no extra sidebar chrome. */}
              {planResolved && (
                isPaidPlan ? (
                  <span className="inline-flex h-7 items-center gap-1.5 rounded-full border border-[color-mix(in_srgb,var(--brand)_35%,var(--border-subtle))] bg-[linear-gradient(135deg,var(--brand-subtle),var(--bg-elevated))] px-2.5 text-[11px] font-bold tracking-[0.01em] text-[var(--brand)] shadow-[0_1px_4px_rgba(0,0,0,0.06)]">
                    <IconSparkles size={11} stroke={2.25} aria-hidden="true" />
                    {planLabel}
                  </span>
                ) : (
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <button
                        type="button"
                        onClick={startUpgrade}
                        aria-label="Upgrade to Pro"
                        className={cn(
                          "group inline-flex items-center gap-[3px] rounded-[20px] border border-[var(--brand-border)] bg-[var(--brand-subtle)] font-medium text-[var(--brand)] transition-colors hover:border-[var(--brand)] hover:bg-[var(--brand)] hover:text-[var(--brand-ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand)]",
                          // A 20px pill is a cursor target, not a thumb target.
                          inDrawer ? "h-8 gap-1 px-3 text-[12px]" : "px-[7px] py-[1px] text-[11px]",
                        )}
                      >
                        <IconSparkles size={inDrawer ? 12 : 10} stroke={2} />
                        Upgrade
                      </button>
                    </TooltipTrigger>
                    <TooltipContent side="bottom">
                      You&apos;re on Free · {UPGRADE_PRICE_HINT}
                    </TooltipContent>
                  </Tooltip>
                )
              )}
              {inDrawer && (
                <button
                  type="button"
                  onClick={onClose}
                  aria-label="Close menu"
                  className="-mr-2 flex h-10 w-10 items-center justify-center rounded-[var(--r-md)] text-[var(--text-300)] transition-colors hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand)]"
                >
                  <IconX size={20} stroke={1.75} />
                </button>
              )}
              </div>
            </div>
          ) : (
            <div className="mx-auto">
              <LogoMark size={26} />
            </div>
          )}
        </div>

        {/* Workspace switcher */}
        <div className="mx-3 my-2" data-tour="workspace-switcher">
          <WorkspaceSwitcher collapsed={!sidebarOpen} />
        </div>

        {/* Navigation */}
        <div className="flex-1 min-h-0 overflow-y-auto scrollbar-thin">
          <nav className="pb-2">
            <NavSection label="Workspace" collapsed={!sidebarOpen} comfy={inDrawer} tourId="group-workspace">
              {WORKSPACE_NAV.map((item) => (
                <NavItem key={item.href} href={item.href} icon={item.icon}
                  label={item.label}
                  collapsed={!sidebarOpen} isActive={isActive(item.href)} comfy={inDrawer} />
              ))}
            </NavSection>

            {/* Workspace is never collapsible: those four are the product's daily work and
                hiding them would be hiding the reason people opened the app. */}

            <NavSection label="Analytics" collapsed={!sidebarOpen} comfy={inDrawer} tourId="group-analytics" collapsible
              open={groupOpen("analytics", ANALYTICS_NAV)} containsActive={ANALYTICS_NAV.some((i) => isActive(i.href))}
              onToggle={() => toggleGroup("analytics", groupOpen("analytics", ANALYTICS_NAV))}>
              {ANALYTICS_NAV.map((item) => (
                <NavItem key={item.href} href={item.href} icon={item.icon}
                  label={item.label} collapsed={!sidebarOpen} isActive={isActive(item.href)} comfy={inDrawer} />
              ))}
            </NavSection>

            <NavSection label="Platform" collapsed={!sidebarOpen} comfy={inDrawer} tourId="group-platform" collapsible
              open={groupOpen("platform", PLATFORM_NAV)} containsActive={PLATFORM_NAV.some((i) => isActive(i.href))}
              onToggle={() => toggleGroup("platform", groupOpen("platform", PLATFORM_NAV))}>
              {PLATFORM_NAV.map((item) => (
                <NavItem key={item.href} href={item.href} icon={item.icon}
                  label={item.label} collapsed={!sidebarOpen} isActive={isActive(item.href)} comfy={inDrawer} />
              ))}
            </NavSection>

            <NavSection label="Developers" collapsed={!sidebarOpen} comfy={inDrawer} tourId="group-developers" collapsible
              open={groupOpen("developers", DEVELOPER_NAV)} containsActive={DEVELOPER_NAV.some((i) => isActive(i.href))}
              onToggle={() => toggleGroup("developers", groupOpen("developers", DEVELOPER_NAV))}>
              {DEVELOPER_NAV.map((item) => (
                <NavItem key={item.href} href={item.href} icon={item.icon}
                  label={item.label} collapsed={!sidebarOpen} isActive={isActive(item.href)} comfy={inDrawer} />
              ))}
            </NavSection>

            {/* Settings is in the footer as an icon, not a nav row.
                A group heading reading SETTINGS above a single item labelled Settings was
                two lines of chrome for one destination. It is also not daily work, which is
                what the rail is for: it sits with Help, next to the collapse control,
                where utility actions belong. */}

            {isOperator && (
              <NavSection label="Operator" collapsed={!sidebarOpen} comfy={inDrawer}>
                <NavItem href="/admin" icon={IconShieldLock} label="Operator Console"
                  collapsed={!sidebarOpen} isActive={isActive("/admin")} comfy={inDrawer} />
              </NavSection>
            )}
          </nav>
        </div>

        {/* Footer */}
        <div data-tour="sidebar-footer" className={cn("border-t border-[var(--border-subtle)] p-[10px_12px]", inDrawer && "pb-[max(10px,env(safe-area-inset-bottom))]")}>
          {!sidebarOpen ? (
            // Settings appears here too, and that is not decoration: the icon rail renders
            // the footer, so without this branch Settings would be reachable only from the
            // command palette whenever the rail was collapsed.
            <div className="flex flex-col items-center gap-1">
              <Tooltip>
                <TooltipTrigger asChild>
                  <Link
                    href="/settings"
                    aria-label="Settings"
                    className={cn(
                      "flex h-[30px] w-full items-center justify-center rounded-[var(--r-md)] transition-colors hover:bg-[var(--bg-overlay)]",
                      isActive("/settings")
                        ? "bg-[var(--bg-overlay)] text-[var(--text-100)]"
                        : "text-[var(--text-300)] hover:text-[var(--text-100)]",
                    )}
                  >
                    <IconSettings size={16} stroke={1.5} />
                  </Link>
                </TooltipTrigger>
                <TooltipContent side="right" sideOffset={8}>Settings</TooltipContent>
              </Tooltip>
              {/* Help is in the expanded footer, so it has to be here too, or
                  collapsing the rail takes it away (same rule as Settings above). */}
              <Tooltip>
                <TooltipTrigger asChild>
                  <Link
                    href="/help"
                    aria-label="Help"
                    aria-current={isActive("/help") ? "page" : undefined}
                    className={cn(
                      "flex h-[30px] w-full items-center justify-center rounded-[var(--r-md)] transition-colors hover:bg-[var(--bg-overlay)]",
                      isActive("/help")
                        ? "bg-[var(--bg-overlay)] text-[var(--text-100)]"
                        : "text-[var(--text-300)] hover:text-[var(--text-100)]",
                    )}
                  >
                    <IconHelp size={16} stroke={1.5} />
                  </Link>
                </TooltipTrigger>
                <TooltipContent side="right" sideOffset={8}>Help</TooltipContent>
              </Tooltip>
              <Tooltip>
                <TooltipTrigger asChild>
                  <button type="button" onClick={toggleSidebar}
                    aria-label="Expand sidebar"
                    className="flex w-full h-[30px] items-center justify-center rounded-[var(--r-md)] text-[var(--text-300)] hover:text-[var(--text-100)] hover:bg-[var(--bg-overlay)] transition-colors">
                    <IconLayoutSidebarLeftExpand size={16} stroke={1.5} />
                  </button>
                </TooltipTrigger>
                <TooltipContent side="right" sideOffset={8}>Expand sidebar</TooltipContent>
              </Tooltip>
            </div>
          ) : (
            <div className="flex items-center justify-between">
              {/* Was a <button> with no handler, so the one control in the app
                  labelled Help did nothing at all. */}
              <Link
                href="/help"
                aria-current={isActive("/help") ? "page" : undefined}
                className={cn(
                  "flex items-center gap-2 px-2 rounded-[var(--r-md)] transition-colors hover:bg-[var(--bg-overlay)]",
                  inDrawer ? "h-10 text-[14px]" : "h-[30px] text-[12px]",
                  isActive("/help")
                    ? "text-[var(--text-100)] bg-[var(--bg-overlay)]"
                    : "text-[var(--text-300)] hover:text-[var(--text-100)]",
                )}
              >
                <IconHelp size={inDrawer ? 17 : 14} stroke={1.5} />
                Help
              </Link>
              <div className="flex items-center gap-1">
                {/* Icon-only, with a tooltip and an aria-label. Settings is a destination
                    everyone already recognises by the gear, and a label here would compete
                    with Help for the same row. */}
                <Tooltip>
                  <TooltipTrigger asChild>
                    <Link
                      href="/settings"
                      aria-label="Settings"
                      className={cn(
                        "flex items-center justify-center rounded-[var(--r-md)] transition-colors hover:bg-[var(--bg-overlay)]",
                        inDrawer ? "h-10 w-10" : "h-[28px] w-[28px]",
                        isActive("/settings")
                          ? "bg-[var(--bg-overlay)] text-[var(--text-100)]"
                          : "text-[var(--text-300)] hover:text-[var(--text-100)]",
                      )}
                    >
                      <IconSettings size={inDrawer ? 18 : 16} stroke={1.5} />
                    </Link>
                  </TooltipTrigger>
                  <TooltipContent side="top">Settings</TooltipContent>
                </Tooltip>
                {!inDrawer && (
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <button onClick={toggleSidebar}
                        aria-label="Collapse sidebar"
                        className="flex h-[28px] w-[28px] items-center justify-center rounded-[var(--r-md)] text-[var(--text-300)] hover:text-[var(--text-100)] hover:bg-[var(--bg-overlay)] transition-colors">
                        <IconLayoutSidebarLeftCollapse size={16} stroke={1.5} />
                      </button>
                    </TooltipTrigger>
                    <TooltipContent side="top">Collapse</TooltipContent>
                  </Tooltip>
                )}
              </div>
            </div>
          )}
        </div>
      </aside>
    </TooltipProvider>
  );
}
