"use client";

import { useState } from "react";
import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { IconAlertCircle, IconEye, IconEyeOff, IconLoader2, IconLock, IconMail, IconSparkles } from "@tabler/icons-react";
import { useAuth } from "@/lib/auth-context";
import { safeNextPath } from "@/lib/safe-next";
import { isInvitePath, setPendingNext } from "@/lib/pending-next";
import { backendUrl } from "@/lib/backend";
import { cn } from "@/lib/utils";
import { GOOGLE_CONSENT_ID, GoogleConsent } from "../_lib/google-consent";

const serif = { fontFamily: "var(--font-jakarta), ui-sans-serif, system-ui" } as const;

// Theme tokens, not dark-theme hex values, so the fields keep a visible edge in
// the default light theme.
const INPUT =
  "w-full rounded-none border border-[var(--border-strong)] bg-[var(--bg-elevated)] py-2.5 text-[15px] text-[var(--text-100)] placeholder:text-[var(--text-400)] focus:outline-none focus:border-[var(--brand)] focus:ring-2 focus:ring-[rgba(var(--brand-rgb),0.15)] transition-all disabled:opacity-50";
const LABEL = "text-[13px] font-semibold text-[var(--text-100)]";
const BTN_PRIMARY =
  "w-full inline-flex items-center justify-center gap-2 rounded-none bg-[var(--brand)] py-3 text-[15px] font-semibold text-[var(--brand-ink)] shadow-[0_8px_20px_-8px_rgba(243,241,236,0.6)] transition-all hover:bg-[var(--brand-hover)] active:scale-[0.99] disabled:opacity-50";
const BTN_OUTLINE =
  "w-full inline-flex items-center justify-center gap-2 rounded-none border border-[var(--border-strong)] bg-[var(--bg-elevated)] py-3 text-[15px] font-semibold text-[var(--text-100)] transition-colors hover:bg-[var(--bg-overlay)] disabled:opacity-50";

// Codes the backend appends as /login?error=<code> when Google sign-in fails.
// Anything else is a free-text message from an older redirect (magic link etc.)
// and is shown as-is.
const OAUTH_ERRORS: Record<string, string> = {
  oauth_state: "Your Google sign-in session expired or was started in another tab. Please try again.",
  oauth_failed: "We couldn't complete Google sign-in. Please try again, or sign in with your email.",
  email_unverified: "Your Google account's email address isn't verified. Verify it with Google, or sign up with email instead.",
  account_banned: "This account has been suspended. Contact support if you think this is a mistake.",
  account_deleted: "This account has been deleted. Sign up again to create a new account.",
};

function loginErrorMessage(code: string | null): string | null {
  if (!code) return null;
  return OAUTH_ERRORS[code] ?? code;
}

export default function LoginPage() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const { refetch } = useAuth();
  const next = safeNextPath(searchParams.get("next"));
  // Only forward `next` to sign-up when the caller supplied a safe one.
  const rawNext = safeNextPath(searchParams.get("next"), "");

  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [isLoading, setIsLoading] = useState(false);
  const [error, setError] = useState<string | null>(() => loginErrorMessage(searchParams.get("error")));
  const [authMode, setAuthMode] = useState<"password" | "magic">("password");
  const [magicLinkEmail, setMagicLinkEmail] = useState("");
  const [magicLinkLoading, setMagicLinkLoading] = useState(false);
  const [magicLinkSent, setMagicLinkSent] = useState(false);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);
    setIsLoading(true);
    try {
      const res = await fetch(backendUrl("/api/auth/login"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
        body: JSON.stringify({ email, password }),
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(data.error || data.message || "Invalid email or password");
      if (data.requires_2fa) {
        // The challenge token is not put in the URL. The server sets it as an
        // HttpOnly cookie together with a binding secret, so the address bar
        // carries no proof of first-factor success that could be copied to
        // another device or land in history, history sync and Referer.
        router.push(`/verify-2fa?next=${encodeURIComponent(next)}`);
        return;
      }
      await refetch();
      router.push(next);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Something went wrong");
    } finally {
      setIsLoading(false);
    }
  };

  const handleGoogleLogin = () => {
    // Google can't carry a deep link back, and a brand-new Google account lands
    // on /onboarding. Remember an invite so onboarding can return the user to it.
    if (isInvitePath(rawNext)) setPendingNext(rawNext);
    setError(null);
    window.location.href = backendUrl("/auth/google");
  };

  const handleMagicLinkRequest = async (e: React.FormEvent) => {
    e.preventDefault();
    setMagicLinkLoading(true);
    setError(null);
    try {
      const res = await fetch(backendUrl("/api/auth/magic-link"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ email: magicLinkEmail }),
      });
      if (!res.ok) {
        // Show what the server said. A flat "Failed to send magic link"
        // would hide the real reason, such as a rate limit, and read as a broken
        // feature.
        const body = await res.json().catch(() => null);
        const wait = Number(body?.retryAfterSeconds ?? 0);
        if (res.status === 429) {
          const mins = Math.ceil(wait / 60);
          throw new Error(
            body?.error ||
              `Too many sign-in links requested. Try again${mins > 0 ? ` in about ${mins} minute${mins === 1 ? "" : "s"}` : " shortly"}.`
          );
        }
        throw new Error(body?.error || "Couldn't send the sign-in link. Please try again.");
      }
      setMagicLinkSent(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Couldn't send the sign-in link.");
    } finally {
      setMagicLinkLoading(false);
    }
  };

  return (
    <div className="space-y-6">
      <div className="space-y-2">
        <h1 style={{ ...serif, fontWeight: 700, fontSize: "32px", letterSpacing: "-0.02em", lineHeight: 1.05 }}>Welcome back</h1>
        <p className="text-[14px] text-[var(--text-200)]">Sign in to your TRIMS account to keep the story going.</p>
      </div>

      {/* role="alert" so a screen reader hears a failed sign-in; it was silent. */}
      {error && (
        <div role="alert" className="flex items-center gap-2 rounded-none border border-[#F0603B]/40 bg-[#F0603B]/[0.08] p-3 text-sm text-[#FF8A6B]">
          <IconAlertCircle className="h-4 w-4 shrink-0" /> {error}
        </div>
      )}

      {/* Auth-mode toggle */}
      <div role="group" aria-label="Sign-in method" className="grid grid-cols-2 gap-1 rounded-none border border-[var(--bg-overlay)] bg-[var(--bg-overlay)] p-1">
        {([
          { key: "password", label: "Password", Icon: IconLock },
          { key: "magic", label: "Magic link", Icon: IconSparkles },
        ] as const).map((opt) => {
          const active = authMode === opt.key;
          return (
            <button key={opt.key} type="button" aria-pressed={active}
              onClick={() => {
                setAuthMode(opt.key);
                setError(null);
                // Carry the address across, so switching method does not mean typing it twice.
                if (opt.key === "magic" && !magicLinkEmail) setMagicLinkEmail(email);
                if (opt.key === "password" && !email) setEmail(magicLinkEmail);
              }}
              className={cn(
                "flex items-center justify-center gap-2 rounded-none py-2 text-sm font-semibold transition-all",
                active ? "bg-[var(--brand)] text-[var(--brand-ink)]" : "text-[var(--text-200)] hover:text-[var(--text-100)]",
              )}>
              <opt.Icon className="h-4 w-4" aria-hidden /> {opt.label}
            </button>
          );
        })}
      </div>

      {authMode === "password" ? (
        <>
          <form onSubmit={handleSubmit} className="space-y-4">
            <div className="space-y-1.5">
              <label htmlFor="email" className={LABEL}>Email</label>
              <div className="relative">
                <IconMail className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--text-300)]" />
                <input id="email" type="email" placeholder="you@example.com" value={email} onChange={(e) => setEmail(e.target.value)}
                  className={cn(INPUT, "pl-9 pr-3")} required autoComplete="email" disabled={isLoading} />
              </div>
            </div>

            <div className="space-y-1.5">
              <div className="flex items-center justify-between">
                <label htmlFor="password" className={LABEL}>Password</label>
                <Link href="/forgot-password" className="text-xs font-medium text-[var(--text-200)] hover:text-[var(--text-100)] transition-colors">Forgot password?</Link>
              </div>
              <div className="relative">
                <IconLock className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--text-300)]" />
                <input id="password" type={showPassword ? "text" : "password"} placeholder="Enter your password" value={password} onChange={(e) => setPassword(e.target.value)}
                  className={cn(INPUT, "pl-9 pr-10")} required autoComplete="current-password" disabled={isLoading} />
                <button type="button" onClick={() => setShowPassword(!showPassword)}
                  aria-label={showPassword ? "Hide password" : "Show password"} aria-pressed={showPassword}
                  className="absolute right-3 top-1/2 -translate-y-1/2 rounded-sm text-[var(--text-300)] hover:text-[var(--text-100)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand)] transition-colors">
                  {showPassword ? <IconEyeOff className="h-4 w-4" /> : <IconEye className="h-4 w-4" />}
                </button>
              </div>
            </div>

            <button type="submit" className={BTN_PRIMARY} disabled={isLoading}>
              {isLoading && <IconLoader2 className="h-4 w-4 animate-spin" />} Sign in
            </button>
          </form>

          <div className="relative">
            <div className="absolute inset-0 flex items-center"><span className="w-full border-t border-[var(--border-default)]" /></div>
            <div className="relative flex justify-center text-[12px] uppercase tracking-wider"><span className="bg-[var(--bg-base)] px-2 text-[var(--text-300)]">Or continue with</span></div>
          </div>

          <div className="space-y-3">
          <button type="button" className={BTN_OUTLINE} onClick={handleGoogleLogin} disabled={isLoading} aria-describedby={GOOGLE_CONSENT_ID}>
            <svg className="h-4 w-4" viewBox="0 0 24 24">
              <path d="M22.56 12.25c0-.78-.07-1.53-.2-2.25H12v4.26h5.92c-.26 1.37-1.04 2.53-2.21 3.31v2.77h3.57c2.08-1.92 3.28-4.74 3.28-8.09z" fill="#4285F4" />
              <path d="M12 23c2.97 0 5.46-.98 7.28-2.66l-3.57-2.77c-.98.66-2.23 1.06-3.71 1.06-2.86 0-5.29-1.93-6.16-4.53H2.18v2.84C3.99 20.53 7.7 23 12 23z" fill="#34A853" />
              <path d="M5.84 14.09c-.22-.66-.35-1.36-.35-2.09s.13-1.43.35-2.09V7.07H2.18C1.43 8.55 1 10.22 1 12s.43 3.45 1.18 4.93l2.85-2.22.81-.62z" fill="#FBBC05" />
              <path d="M12 5.38c1.62 0 3.06.56 4.21 1.64l3.15-3.15C17.45 2.09 14.97 1 12 1 7.7 1 3.99 3.47 2.18 7.07l3.66 2.84c.87-2.6 3.3-4.53 6.16-4.53z" fill="#EA4335" />
            </svg>
            Sign in with Google
          </button>
          <GoogleConsent />
          </div>
        </>
      ) : (
        <form onSubmit={handleMagicLinkRequest} className="space-y-4">
          <div className="space-y-1.5">
            <label htmlFor="magic-email" className={LABEL}>Email</label>
            <div className="relative">
              <IconMail className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--text-300)]" />
              <input id="magic-email" type="email" placeholder="you@example.com" value={magicLinkEmail} onChange={(e) => setMagicLinkEmail(e.target.value)}
                className={cn(INPUT, "pl-9 pr-3")} required autoComplete="email" disabled={magicLinkLoading} />
            </div>
            <p className="text-xs text-[var(--text-300)]">We&apos;ll email you a secure link to sign in without a password.</p>
          </div>
          <button type="submit" disabled={magicLinkLoading} className={BTN_PRIMARY}>
            {magicLinkLoading && <IconLoader2 className="h-4 w-4 animate-spin" />}
            {magicLinkLoading ? "Sending..." : "Send magic link"}
          </button>
          {magicLinkSent && (
            <div role="status" className="flex items-center gap-2 rounded-none border border-[rgba(var(--success-rgb),0.4)] bg-[var(--success-subtle)] p-3 text-sm text-[var(--text-100)]">
              <IconMail className="h-4 w-4 shrink-0 text-[var(--success)]" aria-hidden /> If an account exists for that address, a sign-in link is on its way. Check your inbox.
            </div>
          )}
        </form>
      )}

      <p className="text-center text-sm text-[var(--text-200)]">
        Don&apos;t have an account?{" "}
        <Link href={rawNext ? `/signup?next=${encodeURIComponent(next)}` : "/signup"} className="font-semibold text-[var(--text-100)] hover:underline">Sign up</Link>
      </p>
    </div>
  );
}
