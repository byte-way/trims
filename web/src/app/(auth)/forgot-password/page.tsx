"use client";

import { backendUrl } from "@/lib/backend";

import { useState } from "react";
import Link from "next/link";
import { IconAlertCircle, IconArrowLeft, IconCircleCheck, IconLoader2, IconMail } from "@tabler/icons-react";
import { cn } from "@/lib/utils";

// Same look as the login and sign-up pages. This page and the reset page used the
// generic shadcn components, so the password-reset flow looked like a different
// product from the screen that linked to it.
const serif = { fontFamily: "var(--font-jakarta), ui-sans-serif, system-ui" } as const;
const INPUT =
  "w-full rounded-none border border-[var(--border-strong)] bg-[var(--bg-elevated)] py-2.5 text-[15px] text-[var(--text-100)] placeholder:text-[var(--text-400)] focus:outline-none focus:border-[var(--brand)] focus:ring-2 focus:ring-[rgba(var(--brand-rgb),0.15)] transition-all disabled:opacity-50";
const LABEL = "text-[13px] font-semibold text-[var(--text-100)]";
const BTN_PRIMARY =
  "w-full inline-flex items-center justify-center gap-2 rounded-none bg-[var(--brand)] py-3 text-[15px] font-semibold text-[var(--brand-ink)] shadow-[0_8px_20px_-8px_rgba(243,241,236,0.6)] transition-all hover:bg-[var(--brand-hover)] active:scale-[0.99] disabled:opacity-50";
const BTN_OUTLINE =
  "w-full inline-flex items-center justify-center gap-2 rounded-none border border-[var(--border-strong)] bg-[var(--bg-elevated)] py-3 text-[15px] font-semibold text-[var(--text-100)] transition-colors hover:bg-[var(--bg-overlay)] disabled:opacity-50";
const BACK_LINK =
  "flex items-center justify-center gap-2 text-sm font-medium text-[var(--text-200)] hover:text-[var(--text-100)] transition-colors";

export default function ForgotPasswordPage() {
  const [email, setEmail] = useState("");
  const [isLoading, setIsLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [success, setSuccess] = useState(false);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);
    setIsLoading(true);

    try {
      const res = await fetch(backendUrl("/api/auth/forgot-password"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ email }),
      });

      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        throw new Error(data.error || data.message || "Failed to send reset email");
      }

      setSuccess(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Something went wrong");
    } finally {
      setIsLoading(false);
    }
  };

  if (success) {
    return (
      <div className="space-y-6">
        <div className="space-y-2">
          <h1 style={{ ...serif, fontWeight: 700, fontSize: "32px", letterSpacing: "-0.02em", lineHeight: 1.05 }}>Check your inbox</h1>
          {/* The server answers the same way whether or not the address has an
              account, so this must not promise that an email was sent. */}
          <p role="status" className="text-[14px] text-[var(--text-200)]">
            If an account exists for{" "}
            <span className="font-semibold text-[var(--text-100)]">{email}</span>, we&apos;ve sent it an email. A
            password account gets a reset link; a Google sign-in account gets a reminder to
            use Google.
          </p>
        </div>

        <div className="flex items-start gap-3 rounded-none border border-[rgba(var(--success-rgb),0.4)] bg-[var(--success-subtle)] p-3">
          <IconCircleCheck className="h-5 w-5 shrink-0 mt-0.5 text-[var(--success)]" aria-hidden />
          <p className="text-sm text-[var(--text-100)]">
            The link expires in 1 hour. Check your spam folder if you don&apos;t see it.
          </p>
        </div>

        <div className="space-y-3">
          <button
            type="button"
            className={BTN_OUTLINE}
            onClick={() => {
              setSuccess(false);
              setEmail("");
            }}
          >
            Try a different email
          </button>
          <Link href="/login" className={BACK_LINK}>
            <IconArrowLeft className="h-4 w-4" /> Back to sign in
          </Link>
        </div>
      </div>
    );
  }

  return (
    <div className="space-y-6">
      <div className="space-y-2">
        <h1 style={{ ...serif, fontWeight: 700, fontSize: "32px", letterSpacing: "-0.02em", lineHeight: 1.05 }}>Forgot password?</h1>
        <p className="text-[14px] text-[var(--text-200)]">
          Enter your email and we&apos;ll send you a reset link.
        </p>
      </div>

      {error && (
        <div role="alert" className="flex items-center gap-2 rounded-none border border-[rgba(var(--danger-rgb),0.4)] bg-[var(--danger-subtle)] p-3 text-sm text-[var(--text-100)]">
          <IconAlertCircle className="h-4 w-4 shrink-0 text-[var(--danger)]" aria-hidden /> {error}
        </div>
      )}

      <form onSubmit={handleSubmit} className="space-y-4">
        <div className="space-y-1.5">
          <label htmlFor="email" className={LABEL}>Email address</label>
          <div className="relative">
            <IconMail className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--text-300)]" />
            <input
              id="email"
              type="email"
              placeholder="you@example.com"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              className={cn(INPUT, "pl-9 pr-3")}
              required
              autoComplete="email"
              disabled={isLoading}
            />
          </div>
        </div>

        <button type="submit" className={BTN_PRIMARY} disabled={isLoading || !email}>
          {isLoading && <IconLoader2 className="h-4 w-4 animate-spin" />}
          Send reset link
        </button>
      </form>

      {/* Same words for every address, so it reveals nothing. Google sign-in
          accounts have no password and cannot get one; the server emails them a
          pointer back to Google sign-in instead of a reset link. */}
      <p className="text-center text-xs leading-relaxed text-[var(--text-300)]">
        Signed up with Google? Your account has no password.{" "}
        <Link href="/login" className="font-semibold text-[var(--text-100)] underline underline-offset-2 hover:no-underline">
          Continue with Google
        </Link>{" "}
        on the sign-in page instead.
      </p>

      <Link href="/login" className={BACK_LINK}>
        <IconArrowLeft className="h-4 w-4" /> Back to sign in
      </Link>
    </div>
  );
}
