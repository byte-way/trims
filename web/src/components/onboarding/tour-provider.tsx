"use client";

import React, { createContext, useContext, useState, useCallback, useEffect, useId } from "react";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { AnimatePresence, motion } from "framer-motion";
import { IconChevronLeft, IconChevronRight, IconCircleCheck, IconX } from "@tabler/icons-react";

export interface TourStep {
  id: string;
  title: string;
  description: string;
  targetSelector?: string;
  position?: "top" | "bottom" | "left" | "right";
  placement?: "top" | "bottom" | "left" | "right" | "top-left" | "top-right" | "bottom-left" | "bottom-right";
  /**
   * This step's target lives in the sidebar, which on mobile is inside a closed drawer.
   *
   * The dashboard layout watches the active step and opens the drawer for these, so the
   * mobile tour walks the same sidebar the desktop tour does instead of pointing at a
   * hamburger and describing things the user cannot see. It also tells visibleSteps to keep
   * the step on a phone even though the target measures 0x0 at the moment the tour starts.
   *
   * No effect on desktop: the sidebar is always on screen there.
   */
  needsMobileNav?: boolean;
}

export interface TourConfig {
  id: string;
  name: string;
  steps: TourStep[];
  required?: boolean;
  once?: boolean; // if true, only show once and save to localStorage
}

interface TourContextValue {
  activeTour: TourConfig | null;
  currentStep: number;
  isActive: boolean;
  startTour: (tour: TourConfig) => void;
  nextStep: () => void;
  prevStep: () => void;
  endTour: (complete?: boolean) => void;
  skipTour: () => void;
}

const TourContext = createContext<TourContextValue | null>(null);

export function useTour() {
  const ctx = useContext(TourContext);
  if (!ctx) throw new Error("useTour must be used within TourProvider");
  return ctx;
}

/**
 * Non-throwing accessor, for chrome that only wants to know whether a tour is running.
 *
 * The sidebar expands its collapsed groups during a tour so the steps have something to
 * point at. That is a nice-to-have, and a nice-to-have must never be able to crash the
 * navigation: useTour throws when no provider is above it, which would take down the whole
 * shell if the sidebar were ever rendered outside one.
 */
export function useTourOptional(): TourContextValue | null {
  return useContext(TourContext);
}

/**
 * Below this width the tour treats the layout as mobile. Matches Tailwind's `md`.
 *
 * Exported because the dashboard layout has to make the same judgement when deciding
 * whether to open the nav drawer for a step. Two copies of the number would eventually
 * disagree, and the symptom would be a drawer that opens on a tablet where the sidebar is
 * already visible.
 */
export const MOBILE_BREAKPOINT = 768;

/**
 * The first visible match, which is not always the first match.
 *
 * Two things in this app make `querySelector` the wrong tool:
 *
 *   1. The desktop sidebar renders inside a `hidden md:block` wrapper, so on a phone it is
 *      in the DOM with a 0x0 bounding box, and the spotlight would draw a zero-size box
 *      in the top-left corner with a full-screen shadow around it.
 *   2. When the mobile drawer is open there are two sidebars in the DOM. querySelector
 *      returns the hidden one.
 *
 * Returns null when nothing visible matches, which callers treat as "skip this step".
 */
function findVisibleTarget(selector: string): HTMLElement | null {
  let nodes: NodeListOf<Element>;
  try {
    nodes = document.querySelectorAll(selector);
  } catch {
    // A malformed selector must not take the shell down.
    return null;
  }
  for (const node of Array.from(nodes)) {
    const el = node as HTMLElement;
    const rect = el.getBoundingClientRect();
    if (rect.width > 0 && rect.height > 0) return el;
  }
  return null;
}

/**
 * Drop steps that have nothing to point at on this viewport.
 *
 * This is what lets one config serve both layouts: the desktop steps aim at the sidebar,
 * the mobile steps aim at the menu button and bottom bar, and whichever set is invisible
 * falls away. Without it a phone user got six consecutive steps describing a
 * sidebar they cannot see.
 *
 * Steps with no target are always kept: they are deliberate full-screen messages.
 */
function visibleSteps(steps: TourStep[]): TourStep[] {
  const isMobile = typeof window !== "undefined" && window.innerWidth < MOBILE_BREAKPOINT;
  const usable = steps.filter((s) => {
    if (!s.targetSelector) return true;
    if (findVisibleTarget(s.targetSelector)) return true;
    // Kept despite measuring 0x0 right now: the drawer that holds it has not been opened
    // yet. Filtering on present visibility alone is what reduced the mobile tour to four
    // steps about a hamburger button.
    if (isMobile && s.needsMobileNav) return true;
    return false;
  });
  // Never return an empty tour: if the DOM is not ready yet, better to show the original
  // steps than to show nothing at all.
  return usable.length > 0 ? usable : steps;
}

function getCompletedTours(): string[] {
  try {
    return JSON.parse(localStorage.getItem("trims-completed-tours") ?? "[]");
  } catch {
    return [];
  }
}

function markTourCompleted(tourId: string) {
  try {
    const completed = getCompletedTours();
    if (!completed.includes(tourId)) {
      completed.push(tourId);
      localStorage.setItem("trims-completed-tours", JSON.stringify(completed));
    }
  } catch {
    // ignore storage errors
  }
}

export function TourProvider({ children }: { children: React.ReactNode }) {
  const [activeTour, setActiveTour] = useState<TourConfig | null>(null);
  const [currentStep, setCurrentStep] = useState(0);
  const [isActive, setIsActive] = useState(false);

  // The unfiltered config, kept so a rotation can re-derive the other layout's step set.
  // activeTour holds only the steps this viewport can show, so it cannot be the source.
  const rawTour = React.useRef<TourConfig | null>(null);
  // The tour card takes keyboard focus (see TourTooltip); this is where it goes back to.
  const returnFocus = React.useRef<HTMLElement | null>(null);

  const startTour = useCallback((tour: TourConfig) => {
    if (tour.once && getCompletedTours().includes(tour.id)) return;
    rawTour.current = tour;
    returnFocus.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    // Filtered at start, when the viewport is known. The stored config keeps every step for
    // both layouts; what runs is the subset this screen can show.
    setActiveTour({ ...tour, steps: visibleSteps(tour.steps) });
    setCurrentStep(0);
    setIsActive(true);
  }, []);

  const nextStep = useCallback(() => {
    if (!activeTour) return;
    if (currentStep < activeTour.steps.length - 1) {
      setCurrentStep((s) => s + 1);
    } else {
      endTour(true);
    }
  }, [activeTour, currentStep]);

  const prevStep = useCallback(() => {
    setCurrentStep((s) => Math.max(0, s - 1));
  }, []);

  const endTour = useCallback(
    (complete = false) => {
      if (complete && activeTour?.once) {
        markTourCompleted(activeTour.id);
      }
      setIsActive(false);
      setActiveTour(null);
      setCurrentStep(0);
      const back = returnFocus.current;
      returnFocus.current = null;
      if (back && back.isConnected && back !== document.body) window.setTimeout(() => back.focus(), 0);
    },
    [activeTour]
  );

  const skipTour = useCallback(() => {
    if (activeTour?.once) {
      markTourCompleted(activeTour.id);
    }
    endTour();
  }, [activeTour, endTour]);

  // Keyboard navigation
  useEffect(() => {
    if (!isActive) return;
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "ArrowRight") nextStep();
      if (e.key === "ArrowLeft") prevStep();
      if (e.key === "Escape") skipTour();
    }
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [isActive, nextStep, prevStep, skipTour]);

  // Re-derive the step set when the layout crosses the mobile/desktop line.
  //
  // Rotating a phone, or dragging a desktop window narrow, swaps which anchors are rendered.
  // Without this the tour keeps the step list it computed at start and the user lands on a
  // step pointing at an element that is now `display: none`.
  //
  // Keyed on the breakpoint side, not on width: the soft keyboard resizes the
  // viewport on every focus, and rebuilding the tour there would reset progress mid-read.
  useEffect(() => {
    if (!isActive) return;
    let wasMobile = window.innerWidth < MOBILE_BREAKPOINT;
    function onResize() {
      const nowMobile = window.innerWidth < MOBILE_BREAKPOINT;
      if (nowMobile === wasMobile) return;
      wasMobile = nowMobile;
      const raw = rawTour.current;
      if (!raw) return;
      const steps = visibleSteps(raw.steps);
      setActiveTour({ ...raw, steps });
      // Keep the position meaningful rather than merely in range: land on the same step id
      // when it survived, otherwise clamp.
      setCurrentStep((prev) => {
        const prevId = activeTour?.steps[prev]?.id;
        const found = prevId ? steps.findIndex((s) => s.id === prevId) : -1;
        return found >= 0 ? found : Math.min(prev, steps.length - 1);
      });
    }
    window.addEventListener("resize", onResize);
    window.addEventListener("orientationchange", onResize);
    return () => {
      window.removeEventListener("resize", onResize);
      window.removeEventListener("orientationchange", onResize);
    };
  }, [isActive, activeTour]);

  return (
    <TourContext.Provider
      value={{ activeTour, currentStep, isActive, startTour, nextStep, prevStep, endTour, skipTour }}
    >
      {children}
      <TourOverlay />
    </TourContext.Provider>
  );
}

function TourOverlay() {
  const { isActive, activeTour, currentStep, nextStep, prevStep, skipTour } = useTour();
  const step = activeTour?.steps[currentStep];

  // Scroll target into view.
  //
  // findVisibleTarget, not querySelector: scrolling a 0x0 hidden node is a no-op that also
  // yanks the page to wherever that node happens to sit in the layout.
  useEffect(() => {
    if (!isActive || !step?.targetSelector) return;
    const el = findVisibleTarget(step.targetSelector);
    if (el) {
      el.scrollIntoView({ behavior: "smooth", block: "center", inline: "center" });
    }
  }, [isActive, step]);

  if (!isActive || !step) return null;

  const isFirst = currentStep === 0;
  const isLast = activeTour ? currentStep === activeTour.steps.length - 1 : false;
  const progress = activeTour ? ((currentStep + 1) / activeTour.steps.length) * 100 : 0;

  return (
    <AnimatePresence>
      {isActive && (
        <motion.div
          className="fixed inset-0 z-[100]"
          initial={{ opacity: 0 }}
          animate={{ opacity: 1 }}
          exit={{ opacity: 0 }}
          transition={{ duration: 0.2 }}
        >
          {/* Backdrop */}
          <div className="absolute inset-0 bg-black/40" onClick={skipTour} />

          {/* Spotlight (optional highlight around target) */}
          {step.targetSelector && <TourSpotlight selector={step.targetSelector} />}

          {/* Tooltip card */}
          <TourTooltip
            step={step}
            isFirst={isFirst}
            isLast={isLast}
            progress={progress}
            currentStep={currentStep}
            totalSteps={activeTour?.steps.length ?? 0}
            onNext={nextStep}
            onPrev={prevStep}
            onSkip={skipTour}
          />
        </motion.div>
      )}
    </AnimatePresence>
  );
}

function TourSpotlight({ selector }: { selector: string }) {
  const [rect, setRect] = useState<DOMRect | null>(null);

  useEffect(() => {
    function updateRect() {
      const el = findVisibleTarget(selector);
      // null clears the rect instead of keeping a stale one. On a phone the desktop
      // sidebar still matches the selector but returns a 0x0 box, and the spotlight would
      // paint a pinhole in the top-left corner surrounded by a 9999px shadow.
      setRect(el ? el.getBoundingClientRect() : null);
    }
    updateRect();
    window.addEventListener("resize", updateRect);
    window.addEventListener("scroll", updateRect, true);
    // 200ms rather than 500ms because the mobile nav drawer slides in over ~500ms and the
    // steps inside it only become measurable partway through. At 500ms the highlight
    // arrived visibly late and could miss the animation entirely. One
    // getBoundingClientRect on one element is not a cost worth optimising against.
    const id = setInterval(updateRect, 200);
    return () => {
      window.removeEventListener("resize", updateRect);
      window.removeEventListener("scroll", updateRect, true);
      clearInterval(id);
    };
  }, [selector]);

  if (!rect) return null;

  const padding = 8;
  return (
    <div
      className="absolute rounded-lg shadow-[0_0_0_9999px_rgba(0,0,0,0.4)] ring-2 ring-primary/50 transition-all duration-300"
      style={{
        top: rect.top - padding,
        left: rect.left - padding,
        width: rect.width + padding * 2,
        height: rect.height + padding * 2,
      }}
    />
  );
}

function TourTooltip({
  step,
  isFirst,
  isLast,
  progress,
  currentStep,
  totalSteps,
  onNext,
  onPrev,
  onSkip,
}: {
  step: TourStep;
  isFirst: boolean;
  isLast: boolean;
  progress: number;
  currentStep: number;
  totalSteps: number;
  onNext: () => void;
  onPrev: () => void;
  onSkip: () => void;
}) {
  // Inline-style positioning. We compute the tooltip's final top-left corner
  // (no CSS transform) so the viewport clamp can use the real bounding box and
  // never run off-screen, regardless of placement.
  const cardRef = React.useRef<HTMLDivElement>(null);
  const [style, setStyle] = useState<React.CSSProperties>({
    top: "50%",
    left: "50%",
    transform: "translate(-50%, -50%)",
    position: "fixed",
  });
  // Drives the class list as well as the geometry, so the card can drop its fixed 320px
  // width and stretch instead.
  const [isMobile, setIsMobile] = useState(false);

  // The card is a modal dialog: the backdrop covers the page. It had no dialog role and
  // never took focus, so a keyboard user kept tabbing through the page behind the
  // backdrop and a screen reader announced nothing when the tour started. Focus now
  // moves to the primary button on every step and Tab stays inside the card.
  const titleId = useId();
  const descId = useId();
  const primaryRef = React.useRef<HTMLButtonElement>(null);
  useEffect(() => {
    primaryRef.current?.focus({ preventScroll: true });
  }, [step.id]);
  const trapTab = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== "Tab" || !cardRef.current) return;
    const items = Array.from(cardRef.current.querySelectorAll<HTMLElement>("button:not([disabled]), a[href]"));
    if (items.length === 0) return;
    const first = items[0];
    const last = items[items.length - 1];
    if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
    else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
  };

  useEffect(() => {
    if (!step.targetSelector) {
      setIsMobile(window.innerWidth < MOBILE_BREAKPOINT);
      setStyle({ top: "50%", left: "50%", transform: "translate(-50%, -50%)", position: "fixed" });
      return;
    }
    function updatePosition() {
      const el = findVisibleTarget(step.targetSelector!);
      if (!el) {
        // No target yet: most likely a needsMobileNav step whose drawer is still sliding
        // in. Park the card at the bottom of a phone screen rather than leaving it wherever
        // the previous step put it, which could be mid-screen and over the incoming panel.
        if (window.innerWidth < MOBILE_BREAKPOINT) {
          setIsMobile(true);
          setStyle({ position: "fixed", left: 8, right: 8, bottom: 8 });
        }
        return;
      }
      const rect = el.getBoundingClientRect();
      const gap = 16;
      const margin = 8;
      const placement = step.placement ?? "bottom";
      const vw = window.innerWidth;
      const vh = window.innerHeight;

      // Mobile: a sheet pinned to an edge, never a positioned bubble
      //
      // The placements are written for a 1440px desktop. `right` on a 390px screen puts the
      // card's left edge past the viewport, and the clamp then shoves it back over the very
      // element it is describing. Pinning to an edge is the only layout that is correct for
      // every target on a narrow screen.
      //
      // Which edge is chosen by where the target sits, so the sheet never covers the
      // spotlight: that matters most for the bottom nav and the header row, which are the
      // two things the mobile steps point at.
      if (vw < MOBILE_BREAKPOINT) {
        setIsMobile(true);
        const targetInLowerHalf = rect.top + rect.height / 2 > vh / 2;
        setStyle(
          targetInLowerHalf
            ? { position: "fixed", left: margin, right: margin, top: margin }
            : { position: "fixed", left: margin, right: margin, bottom: margin }
        );
        return;
      }
      setIsMobile(false);

      // Measured size (falls back to sensible defaults before first paint).
      const w = cardRef.current?.offsetWidth ?? 320;
      const h = cardRef.current?.offsetHeight ?? 150;

      // Compute the desired top-left corner for each placement.
      let left: number;
      let top: number;
      switch (placement) {
        case "top":
          left = rect.left + rect.width / 2 - w / 2;
          top = rect.top - gap - h;
          break;
        case "left":
          left = rect.left - gap - w;
          top = rect.top + rect.height / 2 - h / 2;
          break;
        case "right":
          left = rect.right + gap;
          top = rect.top + rect.height / 2 - h / 2;
          break;
        case "bottom-left":
          left = rect.right - w;
          top = rect.bottom + gap;
          break;
        case "bottom-right":
          left = rect.left;
          top = rect.bottom + gap;
          break;
        case "top-left":
          left = rect.right - w;
          top = rect.top - gap - h;
          break;
        case "top-right":
          left = rect.left;
          top = rect.top - gap - h;
          break;
        case "bottom":
        default:
          left = rect.left + rect.width / 2 - w / 2;
          top = rect.bottom + gap;
          break;
      }

      // Clamp the real bounding box to the viewport.
      left = Math.max(margin, Math.min(left, vw - w - margin));
      top = Math.max(margin, Math.min(top, vh - h - margin));

      setStyle({ position: "fixed", top, left });
    }
    // Run twice: once immediately, once after the card has measured itself.
    updatePosition();
    const raf = requestAnimationFrame(updatePosition);
    window.addEventListener("resize", updatePosition);
    window.addEventListener("scroll", updatePosition, true);
    const id = setInterval(updatePosition, 500);
    return () => {
      cancelAnimationFrame(raf);
      window.removeEventListener("resize", updatePosition);
      window.removeEventListener("scroll", updatePosition, true);
      clearInterval(id);
    };
  }, [step]);

  return (
    <motion.div
      ref={cardRef}
      style={style}
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
      aria-describedby={descId}
      onKeyDown={trapTab}
      className={cn("z-[101]", isMobile ? "w-auto" : "w-80 max-w-[calc(100vw-16px)]")}
      initial={{ opacity: 0, y: 8, scale: 0.95 }}
      animate={{ opacity: 1, y: 0, scale: 1 }}
      exit={{ opacity: 0, y: 8, scale: 0.95 }}
      transition={{ duration: 0.25, ease: "easeOut" }}
    >
      <Card className="border shadow-xl">
        {/* Progress bar */}
        <div className="h-1 bg-muted rounded-t-lg overflow-hidden">
          <div
            className="h-full bg-primary transition-all duration-300 ease-out"
            style={{ width: `${progress}%` }}
          />
        </div>

        <div className="p-4 space-y-3">
          {/* Header */}
          <div className="flex items-start justify-between gap-2">
            {/* aria-live so each new step is read out; focus stays on the same button. */}
            <div className="space-y-1" aria-live="polite">
              <h4 id={titleId} className="font-semibold text-sm leading-tight">{step.title}</h4>
              <p id={descId} className="text-xs text-muted-foreground leading-relaxed">{step.description}</p>
            </div>
            {/* Bigger hit area on touch. A 24px square is fine for a mouse and a coin-flip
                for a thumb, and this is the only way out of the overlay other than the
                backdrop. */}
            <Button
              variant="ghost"
              size="icon"
              className={cn("shrink-0 -mr-1 -mt-1", isMobile ? "h-9 w-9" : "h-6 w-6")}
              onClick={onSkip}
              aria-label="Close tour"
            >
              <IconX className="h-3.5 w-3.5 text-muted-foreground" />
            </Button>
          </div>

          {/* Footer */}
          <div className="flex items-center justify-between pt-1">
            <span className="text-[12px] text-muted-foreground tabular-nums">
              <span aria-hidden>{currentStep + 1} / {totalSteps}</span>
              <span className="sr-only">Step {currentStep + 1} of {totalSteps}</span>
            </span>
            <div className="flex items-center gap-1.5">
              {!isFirst && (
                <Button
                  variant="ghost"
                  size="sm"
                  className={cn("text-xs gap-1", isMobile ? "h-9 px-3" : "h-7 px-2")}
                  onClick={onPrev}
                >
                  <IconChevronLeft className="h-3 w-3" /> Back
                </Button>
              )}
              <Button
                ref={primaryRef}
                size="sm"
                className={cn("text-xs gap-1", isMobile ? "h-9 px-5" : "h-7 px-3")}
                onClick={onNext}
              >
                {isLast ? (
                  <>
                    <IconCircleCheck className="h-3 w-3" /> Finish
                  </>
                ) : (
                  <>
                    Next <IconChevronRight className="h-3 w-3" />
                  </>
                )}
              </Button>
            </div>
          </div>
        </div>
      </Card>
    </motion.div>
  );
}

