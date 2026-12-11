/**
 * The product tour. A new workspace has no links, so the tour walks the whole
 * sidebar to show what the product does.
 *
 * Steps aim at sidebar groups, not rows. The sidebar expands its groups while a
 * tour runs (see useTourOptional there), so every target has a visible box.
 *
 * Desktop and mobile share this one list. TourProvider drops the steps whose
 * anchor is not visible on the current viewport (see findVisibleTarget and
 * visibleSteps), and the two layouts never show at the same time. Steps marked
 * `needsMobileNav` open the nav drawer on a phone, so mobile walks the same
 * groups. The drawer steps stay next to each other so the drawer does not open
 * and close between them. Desktop gets 12 steps, mobile 14.
 */

import type { TourConfig } from "@/components/onboarding/tour-provider";

// Steps that describe paid features say so: almost everyone taking this tour is on a
// new Free workspace. The closing step promises no replay, because nothing links to
// /dashboard?tour=true yet.
export const PRODUCT_TOUR_ID = "trims-product-tour-v2";

export const productTour: TourConfig = {
  id: PRODUCT_TOUR_ID,
  name: "Product tour",
  once: true,
  steps: [
    // Opening. Two versions, because the thing worth pointing at first differs.
    {
      id: "welcome",
      title: "Welcome to TRIMS",
      description:
        "A two minute look around. Every link you make here is tracked from its first click. Use the arrow keys to move, or Escape to leave.",
      targetSelector: '[data-tour="sidebar"]',
      placement: "right",
    },
    // Mobile. Not merely a reworded welcome: it introduces the bottom bar, which is the
    // primary navigation on a phone and has no desktop equivalent. The arrow-key hint above
    // would also be useless here.
    {
      id: "welcome-mobile",
      title: "Welcome to TRIMS",
      description:
        "A two minute look around. Every link you make here is tracked from its first click. This bar is your main navigation: Home, Links, Analytics and QR codes.",
      targetSelector: '[data-tour="mobile-nav"]',
    },
    // Mobile. Sits immediately before the drawer-backed steps so the drawer sliding open on
    // the next step reads as the answer to this one rather than as a glitch.
    {
      id: "mobile-menu",
      title: "The full menu lives here",
      description:
        "Everything below is behind this button. Keep going and it will open so you can see it.",
      targetSelector: '[data-tour="mobile-menu"]',
    },

    // The sidebar. needsMobileNav from here to "footer": contiguous on purpose, so the
    //    drawer opens once and stays open instead of flapping between steps.
    {
      id: "workspace",
      title: "Your workspace",
      description:
        "Links, domains, team and billing all belong to a workspace. Switch or create one here: useful when you run separate brands or clients.",
      targetSelector: '[data-tour="workspace-switcher"]',
      placement: "right",
      needsMobileNav: true,
    },
    {
      id: "nav-workspace",
      title: "Your daily work",
      description:
        "Links is the list of everything you have made. QR Codes manages the codes themselves, and Campaigns groups links so you can measure a launch as one thing rather than twelve.",
      targetSelector: '[data-tour="group-workspace"]',
      placement: "right",
      needsMobileNav: true,
    },
    {
      id: "nav-analytics",
      title: "Analytics",
      description:
        "Clicks, countries, devices and referrers. Reports and Dashboards are the exports and saved views you set up once.",
      targetSelector: '[data-tour="group-analytics"]',
      placement: "right",
      needsMobileNav: true,
    },
    {
      id: "nav-platform",
      title: "Team and automation",
      description:
        "Invite teammates with scoped roles, review who changed what in the Audit Log, and use Workflows to act on events automatically. These are part of Pro.",
      targetSelector: '[data-tour="group-platform"]',
      placement: "right",
      needsMobileNav: true,
    },
    {
      id: "nav-developers",
      title: "Build on it",
      description:
        "A REST API with scoped tokens, webhooks for real-time events, and embeddable analytics widgets for your own dashboards or a client portal. Part of Pro.",
      targetSelector: '[data-tour="group-developers"]',
      placement: "right",
      needsMobileNav: true,
    },
    {
      id: "footer",
      title: "Settings and help",
      description:
        "Profile, workspace, domains, security, branding and billing live behind the gear. Help has guides and troubleshooting when something looks wrong.",
      targetSelector: '[data-tour="sidebar-footer"]',
      placement: "top",
      needsMobileNav: true,
    },

    // Back out to the header. The drawer closes on this step.
    {
      id: "new-link",
      title: "Create a tracked link",
      description:
        "The main action. Set a custom slug, pick a domain, add UTMs, and get a QR code for it automatically. Geo and device routing, expiry dates and passwords are part of Pro.",
      targetSelector: '[data-tour="new-link"]',
      placement: "bottom-left",
    },
    // Mobile. The four visible tabs look like the whole bar, so the second half of the
    // navigation is easy to miss.
    {
      id: "mobile-more",
      title: "More sections",
      description:
        "Campaigns, Reports, Team, Billing and the Audit Log are one tap away here.",
      targetSelector: '[data-tour="mobile-more"]',
    },
    {
      id: "command",
      title: "Get anywhere fast",
      description:
        "Press Cmd+K on a Mac, or Ctrl+K elsewhere. It searches every page and your links, so you never have to hunt through the sidebar.",
      targetSelector: '[data-tour="command-palette"]',
      placement: "bottom",
    },
    // Mobile. Same palette, different trigger, and the desktop copy is entirely about a
    // keyboard shortcut that does not exist on a phone.
    {
      id: "command-mobile",
      title: "Search anything",
      description:
        "Search every page and every link from here. Faster than the menu once you know what you are looking for.",
      targetSelector: '[data-tour="command-palette-mobile"]',
    },
    {
      id: "notifications",
      title: "Alerts",
      description:
        "Click spikes, anomalies, failed webhooks and team activity land here. Choose what is worth interrupting you for in Settings.",
      targetSelector: '[data-tour="notifications"]',
      placement: "bottom-left",
    },
    {
      id: "done",
      title: "That is the tour",
      description:
        "Make your first link and the dashboard fills in from there.",
      targetSelector: '[data-tour="new-link"]',
      placement: "bottom-left",
    },
  ],
};
