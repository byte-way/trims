"use client";

import { useState, useEffect } from "react";
import { usePathname } from "next/navigation";
import { cn } from "@/lib/utils";
import { useAppStore } from "@/lib/store";
import { Sidebar } from "@/components/layout/sidebar";
import { Header } from "@/components/layout/header";
import { CommandPalette } from "@/components/layout/command-palette";
import { MobileNav } from "@/components/shared/mobile-nav";
import { StatusBanner } from "@/components/system/status-banner";
import { NewLinkSheet } from "@/components/links/new-link-sheet";
import { useNewLinkStore } from "@/lib/store/new-link-store";
import { KeyboardShortcutsModal } from "@/components/shared/keyboard-shortcuts-modal";
import { Button } from "@/components/ui/button";
import { TooltipProvider } from "@/components/ui/tooltip";
import { Sheet, SheetContent, SheetTitle } from "@/components/ui/sheet";
import { useCommandStore } from "@/lib/store/command-store";
import { useDashboardShortcuts } from "@/lib/hooks/use-keyboard-shortcuts";
import { GlobalUpgradeModal } from "@/components/billing/upgrade-modal";
import { useRouter } from "next/navigation";
import { useAuth } from "@/lib/auth-context";
import { getPendingNext, isInvitePath } from "@/lib/pending-next";
import { IconLoader2, IconMenu2 } from "@tabler/icons-react";
import { MOBILE_BREAKPOINT, useTourOptional } from "@/components/onboarding/tour-provider";

export default function DashboardLayout({
  children,
}: {
  children: React.ReactNode;
}) {
  // The palette's open state lives in useAppStore (`commandOpen`), that is what
  // <CommandPalette /> and the header's search button both read. useCommandStore
  // has its own unrelated `isOpen` that nothing renders, so wiring the ⌘K
  // shortcut to it flipped a flag no component was watching. Only the
  // shortcuts-guide modal lives in useCommandStore.
  const { sidebarOpen, setCommandOpen } = useAppStore();
  const [mobileMenuOpen, setMobileMenuOpen] = useState(false);
  const pathname = usePathname();

  // The tour drives the mobile nav drawer.
  //
  // On a phone the sidebar is inside this closed drawer, so the tour steps that describe
  // sidebar groups say so (needsMobileNav) and the drawer opens for them. A phone then
  // walks the same sidebar a desktop does. This lives here because this component owns
  // mobileMenuOpen; the tour only publishes which step is current.
  //
  // useTourOptional, not useTour: the shell must not be able to crash because a
  // nice-to-have has no provider above it.
  const tour = useTourOptional();
  const tourStep = tour?.isActive ? tour.activeTour?.steps[tour.currentStep] : undefined;
  const stepNeedsNav = Boolean(tourStep?.needsMobileNav);
  // Two separate facts. `stepNeedsNav` is what the step asked for; `tourDrivingNav` is
  // whether the drawer is currently open because of the tour, which is what the Sheet's
  // modal/dismiss behaviour has to key off.
  const [tourDrivingNav, setTourDrivingNav] = useState(false);

  useEffect(() => {
    if (typeof window === "undefined") return;
    if (window.innerWidth >= MOBILE_BREAKPOINT) return;
    if (stepNeedsNav) {
      setTourDrivingNav(true);
      setMobileMenuOpen(true);
      return;
    }
    // Close only what the tour opened. A user who opened the drawer themselves and then
    // started a tour from Help should not have it yanked shut under them.
    if (tourDrivingNav) {
      setTourDrivingNav(false);
      setMobileMenuOpen(false);
    }
  }, [stepNeedsNav, tourDrivingNav]);
  const router = useRouter();
  const { user, loading: authLoading, reconnecting, clearSession } = useAuth();
  const { shortcutsOpen, setShortcutsOpen } = useCommandStore();
  const newLinkOpen = useNewLinkStore((s) => s.isOpen);
  const openNewLink = useNewLinkStore((s) => s.open);
  const closeNewLink = useNewLinkStore((s) => s.close);

  // Gate: no session means no dashboard.
  //
  // Middleware alone cannot guarantee this:
  //
  //   * on the split deploy it only checks that a cookie exists (JWT_SECRET is
  //     not present there), so a revoked or expired session still passes;
  //   * it never runs for a back/forward cache restore, because the browser
  //     rehydrates the previous page without making a request.
  //
  // So the client enforces it too, using the one source of truth that cannot be
  // faked from the browser: whether /auth/me still resolves to a user.
  //
  // Only a definitive "signed out" (401) reaches this branch: auth-context keeps
  // `loading` true (or the cached user) while /auth/me is failing transiently,
  // so a network blip or a 5xx never clears the session here.
  useEffect(() => {
    if (authLoading || reconnecting || user) return;
    let cancelled = false;
    (async () => {
      // Expire any cookie that outlived its session first, otherwise middleware
      // still believes we are signed in and bounces /login back to /dashboard.
      await clearSession();
      if (cancelled) return;
      // Path and query, as middleware does, so a deep link survives sign-in. Read
      // from window here: useSearchParams in this layout would need a Suspense
      // boundary around every dashboard page.
      const back = pathname ? pathname + window.location.search : "";
      const next = back && back !== "/dashboard" ? `?next=${encodeURIComponent(back)}` : "";
      router.replace(`/login${next}`);
    })();
    return () => { cancelled = true; };
  }, [authLoading, reconnecting, user, pathname, router, clearSession]);

  // Gate: unverified email accounts can't use the app until they confirm.
  // Google / grandfathered accounts are already verified, so they pass through.
  useEffect(() => {
    if (!authLoading && user && !user.emailVerified) {
      router.replace("/verify-email/pending");
    }
  }, [authLoading, user, router]);

  // Google sign-in cannot carry ?next= through the OAuth round trip, so an
  // existing account that started from an invite lands here. The login page
  // stored the invite path; finish the trip (the invite page clears it).
  useEffect(() => {
    if (authLoading || !user?.emailVerified) return;
    const pending = getPendingNext();
    if (pending && isInvitePath(pending)) router.replace(pending);
  }, [authLoading, user, router]);

  // Close mobile menu on route change
  useEffect(() => {
    setMobileMenuOpen(false);
  }, [pathname]);

  // Hand scrolling to <main> while the app is on screen. See `html.app-shell` in
  // globals.css: without it the document under the shell could still be dragged on a
  // phone, which is what showed an empty band below the last row of every page.
  useEffect(() => {
    const root = document.documentElement;
    root.classList.add("app-shell");
    return () => root.classList.remove("app-shell");
  }, []);

  // Keyboard shortcuts
  // Cmd/Ctrl+1/2/3 and Cmd/Ctrl+, are not bound: they collide with the
  // browser's own tab-switching and preferences shortcuts. Navigation uses the
  // "G then X" sequences in the command palette instead.
  useDashboardShortcuts({
    onCommandPalette: () => setCommandOpen(true),
    onShortcutsGuide: () => setShortcutsOpen(true),
  });

  // Render nothing but a spinner until the session is confirmed. The children
  // stay unmounted while we are unauthenticated or still checking, which also
  // stops their queries from firing a burst of doomed 401s.
  //
  // This check sits after every hook on purpose: an early return above them would
  // change the hook order between renders once the session resolves.
  if (authLoading || !user || !user.emailVerified) {
    return (
      <div className="flex h-screen supports-[height:100dvh]:h-dvh flex-col items-center justify-center gap-3 bg-background">
        <IconLoader2 className="h-6 w-6 animate-spin text-muted-foreground" />
        {reconnecting ? (
          <p role="status" className="text-sm text-muted-foreground">Can&apos;t reach TRIMS right now. Reconnecting…</p>
        ) : (
          <span className="sr-only">Checking your session…</span>
        )}
      </div>
    );
  }

  return (
    <TooltipProvider delayDuration={0}>
      {/* One screen tall, measured in dvh: on a phone 100vh is the height with the
          browser toolbars HIDDEN, so with them showing the shell was taller than the
          screen and the page kept scrolling past its last row. vh is the fallback for
          browsers without dvh. */}
      <div className="flex h-screen supports-[height:100dvh]:h-dvh overflow-hidden bg-background">
        {/* Desktop Sidebar */}
        <div className="hidden md:block h-full">
          <Sidebar />
        </div>

        {/* Mobile Sidebar - Sheet.
            While the tour is driving it:
              modal={false}        Radix's modal mode puts `pointer-events: none` on the body
                                  and traps focus inside the panel. The tour's Next button is
                                  rendered outside it, so the whole tour became unclickable
                                  the moment the drawer opened.
              onInteractOutside    The tour card sits outside the panel, so tapping Next
                                  counts as an outside interaction and dismissed the drawer.
              overlayClassName     The tour already draws a scrim; a second bg-black/80 under
                                  it made the sidebar nearly black.

            The panel and the sidebar are the same width now. The panel was 280px around
            a 220px sidebar, which left an empty 60px strip down the right-hand side with
            the sheet's own close button floating in it. The sidebar fills the panel and
            draws its own close button in its header row (hideClose). */}
        <Sheet
          open={mobileMenuOpen}
          onOpenChange={setMobileMenuOpen}
          modal={!tourDrivingNav}
        >
          <SheetContent
            side="left"
            hideClose
            aria-describedby={undefined}
            className="w-[86vw] max-w-[300px] p-0 sm:max-w-[300px] data-[state=closed]:duration-200 data-[state=open]:duration-300"
            overlayClassName={tourDrivingNav ? "bg-transparent" : "bg-black/40"}
            onInteractOutside={(e) => { if (tourDrivingNav) e.preventDefault(); }}
            onEscapeKeyDown={(e) => { if (tourDrivingNav) e.preventDefault(); }}
          >
            <SheetTitle className="sr-only">Menu</SheetTitle>
            <Sidebar inDrawer onClose={() => setMobileMenuOpen(false)} />
          </SheetContent>
        </Sheet>

        {/* Main content area */}
        <div className="flex flex-1 flex-col overflow-hidden">
          {/* Header with mobile menu trigger */}
          <div className="relative">
            {/* Mobile menu button */}
            {/* data-tour: the product tour's mobile branch points here instead of at the
                sidebar, which is inside a `hidden md:block` wrapper and therefore has a
                0x0 box on a phone. */}
            <Button
              data-tour="mobile-menu"
              variant="ghost"
              size="icon"
              className="md:hidden absolute left-2 top-1/2 -translate-y-1/2 z-40 h-9 w-9"
              onClick={() => setMobileMenuOpen(true)}
            >
              <IconMenu2 className="h-5 w-5" />
              <span className="sr-only">Open menu</span>
            </Button>
            <Header />
          </div>

          {/* Operator status banner. Renders nothing unless a notice is live, so
              it costs one cached request and no layout shift the rest of the time. */}
          <StatusBanner />
          {reconnecting && (
            <div role="status" className="flex items-center justify-center gap-2 border-b border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-4 py-1.5 text-[12px] text-[var(--text-200)]">
              <IconLoader2 className="h-3.5 w-3.5 animate-spin" /> Connection lost. Reconnecting…
            </div>
          )}

          {/* Page content.
              overscroll-y-contain: reaching the end of the page stops here instead of
              handing the drag on to the document. */}
          <main className="flex-1 overflow-y-auto overscroll-y-contain scrollbar-thin">
            <div className="p-4 md:p-6 pb-24 md:pb-6">
              {children}
            </div>
          </main>
        </div>

        {/* The one store-driven new-link sheet.
            useNewLinkStore had no subscriber, so the "Create Link" button on the
            empty links page, "Create new link" in the command palette and the `n`
            shortcut all set a flag nothing rendered: three dead buttons. */}
        <NewLinkSheet
          open={newLinkOpen}
          onOpenChange={(v) => (v ? openNewLink() : closeNewLink())}
        />

        {/* IconCommand IconPalette */}
        <CommandPalette />

        {/* Keyboard Shortcuts Modal */}
        <KeyboardShortcutsModal open={shortcutsOpen} onOpenChange={setShortcutsOpen} />

        {/* Mobile Bottom Navigation */}
        <MobileNav />

        {/* Global upgrade modal: auto-opens when a premium feature is blocked */}
        <GlobalUpgradeModal />
      </div>
    </TooltipProvider>
  );
}
