"use client";

import { backendUrl } from "@/lib/backend";

import { useState, useEffect, useRef } from "react";
import Link from "next/link";
import { useSearchParams } from "next/navigation";
import { IconAlertCircle, IconCircleCheck, IconLoader2, IconMail } from "@tabler/icons-react";
import { Button } from "@/components/ui/button";
import { useAuth } from "@/lib/auth-context";
import { api } from "@/lib/api";
import { getPendingNext, isInvitePath } from "@/lib/pending-next";

type Status = "verifying" | "success" | "error";

/**
 * Where "Continue" should go once the address is verified. An invitee returns to
 * their invite; an existing user who already has a workspace (e.g. re-verifying
 * after an email change) goes to the dashboard rather than through onboarding,
 * which would otherwise offer to create a second workspace.
 */
async function resolveDestination(): Promise<{ href: string; label: string }> {
  const pending = getPendingNext();
  if (pending && isInvitePath(pending)) return { href: pending, label: "Continue to your invitation" };
  try {
    const workspaces = await api.workspaces.list();
    if (workspaces.length > 0) return { href: pending || "/dashboard", label: "Go to dashboard" };
  } catch {
    /* not signed in in this browser, or the API is down: onboarding re-checks */
  }
  return { href: "/onboarding", label: "Continue to setup" };
}

export default function VerifyEmailPage() {
  const searchParams = useSearchParams();
  const token = searchParams.get("token");
  const { refetch } = useAuth();

  const [status, setStatus] = useState<Status>("verifying");
  const [message, setMessage] = useState<string>("");
  const [resending, setResending] = useState(false);
  const [resent, setResent] = useState(false);
  const [resendError, setResendError] = useState<string | null>(null);
  const [continueTo, setContinueTo] = useState<{ href: string; label: string }>({
    href: "/onboarding", label: "Continue to setup",
  });
  const ran = useRef(false);

  useEffect(() => {
    // Guard against React 18 StrictMode double-invoke consuming the single-use token twice.
    if (ran.current) return;
    ran.current = true;

    if (!token) {
      setStatus("error");
      setMessage("This verification link is missing its token.");
      return;
    }

    (async () => {
      try {
        const res = await fetch(backendUrl("/api/auth/verify-email"), {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          credentials: "include",
          body: JSON.stringify({ token }),
        });
        const data = await res.json().catch(() => ({}));
        if (!res.ok) {
          throw new Error(data.error || data.message || "This verification link is invalid or has expired.");
        }
        // Refresh the cached session so the gate immediately sees verified.
        try { await refetch(); } catch {}
        setContinueTo(await resolveDestination());
        setStatus("success");
        setMessage("Your email has been verified.");
      } catch (err) {
        setStatus("error");
        setMessage(err instanceof Error ? err.message : "Verification failed.");
      }
    })();
  }, [token]);

  // A failed resend says why instead of doing nothing. Most often the visitor is
  // signed out (this link opened in a new browser).
  const handleResend = async () => {
    setResending(true);
    setResendError(null);
    try {
      const res = await fetch(backendUrl("/api/auth/resend-verification"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
      });
      if (res.ok) {
        setResent(true);
        return;
      }
      const data = await res.json().catch(() => ({}));
      if (res.status === 401) {
        setResendError("You need to sign in before we can resend the link.");
      } else if (res.status === 429) {
        setResendError(data.error || "Too many requests. Please wait a few minutes and try again.");
      } else {
        setResendError(data.error || "Couldn't resend the email. Please try again.");
      }
    } catch {
      setResendError("Network error. Please try again.");
    } finally {
      setResending(false);
    }
  };

  return (
    <div className="space-y-6 text-center">
      {status === "verifying" && (
        <>
          <div className="mx-auto flex h-12 w-12 items-center justify-center rounded-full bg-secondary">
            <IconLoader2 className="h-6 w-6 animate-spin text-primary" />
          </div>
          <div className="space-y-2">
            <h1 className="text-2xl font-bold tracking-tight">Verifying your email</h1>
            <p className="text-sm text-muted-foreground">Hang tight, this only takes a moment.</p>
          </div>
        </>
      )}

      {status === "success" && (
        <>
          <div className="mx-auto flex h-12 w-12 items-center justify-center rounded-full bg-primary/10">
            <IconCircleCheck className="h-6 w-6 text-primary" />
          </div>
          <div className="space-y-2">
            <h1 className="text-2xl font-bold tracking-tight">Email verified</h1>
            <p className="text-sm text-muted-foreground">{message} You&apos;re all set.</p>
          </div>
          <Button asChild className="w-full bg-primary text-primary-foreground hover:bg-primary/90 font-medium">
            <Link href={continueTo.href}>{continueTo.label}</Link>
          </Button>
        </>
      )}

      {status === "error" && (
        <>
          <div className="mx-auto flex h-12 w-12 items-center justify-center rounded-full bg-destructive/10">
            <IconAlertCircle className="h-6 w-6 text-destructive" />
          </div>
          <div className="space-y-2">
            <h1 className="text-2xl font-bold tracking-tight">Verification failed</h1>
            <p className="text-sm text-muted-foreground">{message}</p>
          </div>
          {resent ? (
            <div role="status" className="flex items-center justify-center gap-2 rounded-lg border border-[rgba(var(--success-rgb),0.4)] bg-[var(--success-subtle)] p-3 text-sm text-[var(--text-100)]">
              <IconMail className="h-4 w-4 shrink-0 text-[var(--success)]" aria-hidden />
              A new verification link is on its way.
            </div>
          ) : (
            <Button
              onClick={handleResend}
              disabled={resending}
              variant="outline"
              className="w-full"
            >
              {resending && <IconLoader2 className="mr-2 h-4 w-4 animate-spin" />}
              Resend verification email
            </Button>
          )}
          {resendError && (
            <p role="alert" className="text-sm text-destructive">{resendError}</p>
          )}
          <p className="text-xs text-muted-foreground">
            You need to be signed in for the resend to work.{" "}
            <Link href="/login" className="text-primary hover:underline">Sign in</Link>
          </p>
        </>
      )}
    </div>
  );
}
