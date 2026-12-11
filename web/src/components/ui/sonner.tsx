"use client"

import { useTheme } from "next-themes"
import { Toaster as Sonner } from "sonner"

type ToasterProps = React.ComponentProps<typeof Sonner>

const Toaster = ({ ...props }: ToasterProps) => {
  // Follows the app theme, so sonner's own parts (icons, close button, rich
  // colours) match the page.
  const { resolvedTheme } = useTheme()

  return (
    <Sonner
      theme={resolvedTheme === "dark" ? "dark" : "light"}
      position="bottom-right"
      // Below md the 64px bottom navigation (shared/mobile-nav.tsx) is on screen,
      // and toasts covered it along with the buttons people tapped next. Sonner's
      // mobileOffset only applies under 600px, and the nav shows up to 767px
      // (phones in landscape), so both offsets read one variable set by the class
      // below. Sonner puts className and the offset variables on the same element.
      offset={{ bottom: "var(--trims-toast-bottom)" }}
      mobileOffset={{ bottom: "var(--trims-toast-bottom)" }}
      className="toaster group [--trims-toast-bottom:24px] max-md:[--trims-toast-bottom:calc(64px+env(safe-area-inset-bottom)+12px)]"
      toastOptions={{
        style: {
          background: 'var(--bg-overlay)',
          border: '0.5px solid var(--border-default)',
          color: 'var(--text-100)',
          fontSize: '13px',
          borderRadius: '8px',
          // 50% black was tuned for the dark theme and reads as a smudge on white.
          boxShadow: resolvedTheme === "dark" ? '0 8px 24px rgba(0,0,0,0.5)' : '0 8px 24px rgba(0,0,0,0.12)',
        },
        classNames: {
          toast: "group toast",
          description: "text-[var(--text-300)] text-[12px]",
          actionButton: "bg-[var(--brand)] text-[var(--brand-ink)] text-[12px] font-medium rounded-[var(--r-md)]",
          cancelButton: "bg-[var(--bg-overlay)] text-[var(--text-200)] border border-[var(--border-subtle)] text-[12px] rounded-[var(--r-md)]",
          success: "border-[rgba(34,197,94,0.3)]",
          error: "border-[rgba(239,68,68,0.3)]",
        },
      }}
      {...props}
    />
  )
}

export { Toaster }
