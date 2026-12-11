"use client";

import { useEffect, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { IconLoader2, IconMail, IconRefresh } from "@tabler/icons-react";
import { Button } from "@/components/ui/button";
import { useAuth } from "@/lib/auth-context";
import { api } from "@/lib/api";
import { backendUrl } from "@/lib/backend";
import { getPendingNext, isInvitePath } from "@/lib/pending-next";
import { toast } from "sonner";

/** Written by the sign-up page right after registration. */
const SIGNUP_EMAIL_KEY = "trims.signup_email";

export default function VerifyEmailPendingPage() {
  const router = useRouter();
  const { user, refetch } = useAuth();
  const [resending, setResending] = useState(false);
  const [checking, setChecking] = useState(false);
  const [signupEmail, setSignupEmail] = useState<string | null>(null);

  // The auth context can still hold the "signed out" answer it cached before
  // registration set the session cookie. Refresh it once, and fall back to the
  // address sign-up stored so the page never says "your email".
  useEffect(() => {
    try { setSignupEmail(window.sessionStorage.getItem(SIGNUP_EMAIL_KEY)); } catch { /* storage disabled */ }
    void refetch();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const email = user?.email || signupEmail;

  const handleResend = async () => {
    setResending(true);
    try {
      const res = await fetch(backendUrl("/api/auth/resend-verification"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
      });
      const data = await res.json().catch(() => ({}));
      if (res.ok) {
        toast.success(data.message || "Verification email sent.");
      } else if (res.status === 401) {
        toast.error("Your session has ended. Sign in to resend the link.");
      } else if (res.status === 429) {
        toast.error(data.error || "Too many requests. Please wait a few minutes and try again.");
      } else {
        toast.error(data.error || "Couldn't resend right now. Try again shortly.");
      }
    } catch {
      toast.error("Network error. Please try again.");
    } finally {
      setResending(false);
    }
  };

  const handleContinue = async () => {
    setChecking(true);
    try {
      await refetch();
      const res = await fetch(backendUrl("/auth/me"), { credentials: "include" });
      const data = res.ok ? await res.json() : null;
      if (data && data.email_verified) {
        toast.success("Email verified!");
        try { window.sessionStorage.removeItem(SIGNUP_EMAIL_KEY); } catch { /* ignore */ }
        const pending = getPendingNext();
        if (pending && isInvitePath(pending)) {
          router.push(pending);
          return;
        }
        let hasWorkspace = false;
        try { hasWorkspace = (await api.workspaces.list()).length > 0; } catch { /* onboarding re-checks */ }
        router.push(hasWorkspace ? pending || "/dashboard" : "/onboarding");
      } else {
        toast.error("We haven't received your verification yet. Check your inbox.");
      }
    } catch {
      toast.error("Couldn't check verification status.");
    } finally {
      setChecking(false);
    }
  };

  return (
    <div className="space-y-6 text-center">
      <div className="mx-auto flex h-12 w-12 items-center justify-center rounded-full bg-primary/10">
        <IconMail className="h-6 w-6 text-primary" />
      </div>
      <div className="space-y-2">
        <h1 className="text-2xl font-bold tracking-tight">Verify your email</h1>
        <p className="text-sm text-muted-foreground">
          {email ? (
            <>We sent a verification link to <span className="font-medium text-foreground">{email}</span>. </>
          ) : (
            <>We sent a verification link to the address you signed up with. </>
          )}
          Click it to activate your account, then come back here.
        </p>
      </div>

      <Button
        onClick={handleContinue}
        disabled={checking}
        className="w-full bg-primary text-primary-foreground hover:bg-primary/90 font-medium"
      >
        {checking && <IconLoader2 className="mr-2 h-4 w-4 animate-spin" />}
        I&apos;ve verified my email
      </Button>

      <Button onClick={handleResend} disabled={resending} variant="outline" className="w-full">
        {resending ? <IconLoader2 className="mr-2 h-4 w-4 animate-spin" /> : <IconRefresh className="mr-2 h-4 w-4" />}
        Resend verification email
      </Button>

      <p className="text-xs text-muted-foreground">
        Wrong address or want to start over?{" "}
        <Link href="/login" className="text-primary hover:underline">Sign in</Link>
      </p>
    </div>
  );
}
