"use client";

import { backendUrl } from "@/lib/backend";

import { useState, useEffect } from "react";
import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { IconAlertCircle, IconCheck, IconCircleCheck, IconEye, IconEyeOff, IconLoader2, IconLock, IconX } from "@tabler/icons-react";
import { PASSWORD_RULES, passwordMeetsRules } from "@/lib/password-rules";
import { cn } from "@/lib/utils";

// Same look as the login and sign-up pages. This page used the generic shadcn
// components (rounded inputs, muted colours) and so looked like a different
// product in the middle of the same flow.
const serif = { fontFamily: "var(--font-jakarta), ui-sans-serif, system-ui" } as const;
const INPUT =
  "w-full rounded-none border border-[var(--border-strong)] bg-[var(--bg-elevated)] py-2.5 text-[15px] text-[var(--text-100)] placeholder:text-[var(--text-400)] focus:outline-none focus:border-[var(--brand)] focus:ring-2 focus:ring-[rgba(var(--brand-rgb),0.15)] transition-all disabled:opacity-50";
const LABEL = "text-[13px] font-semibold text-[var(--text-100)]";
const BTN_PRIMARY =
  "w-full inline-flex items-center justify-center gap-2 rounded-none bg-[var(--brand)] py-3 text-[15px] font-semibold text-[var(--brand-ink)] shadow-[0_8px_20px_-8px_rgba(243,241,236,0.6)] transition-all hover:bg-[var(--brand-hover)] active:scale-[0.99] disabled:opacity-50";

function Heading({ title, body }: { title: string; body: string }) {
  return (
    <div className="space-y-2">
      <h1 style={{ ...serif, fontWeight: 700, fontSize: "32px", letterSpacing: "-0.02em", lineHeight: 1.05 }}>{title}</h1>
      <p className="text-[14px] text-[var(--text-200)]">{body}</p>
    </div>
  );
}

export default function ResetPasswordPage() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const token = searchParams.get("token");

  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [isLoading, setIsLoading] = useState(false);
  const [isValidating, setIsValidating] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [tokenError, setTokenError] = useState<string | null>(null);
  // The link belongs to a Google sign-in account, which has no password to reset.
  const [googleAccount, setGoogleAccount] = useState(false);
  const [success, setSuccess] = useState(false);
  // The button is not disabled while the form is invalid; a press names the gap
  // next to the field instead.
  const [submitAttempted, setSubmitAttempted] = useState(false);

  const passwordsMatch = password === confirmPassword;
  // The server applies the full sign-up rule here too. Checking only the length
  // let the form accept passwords the server then refused.
  const isValid = passwordMeetsRules(password) && passwordsMatch;

  // Validate token on mount
  useEffect(() => {
    if (!token) {
      setTokenError("Missing reset token. Please request a new password reset link.");
      setIsValidating(false);
      return;
    }

    const validateToken = async () => {
      try {
        // The backend origin directly, like the reset call below, instead of leaning
        // on the global fetch shim (components/system/fetch-proxy.tsx).
        const res = await fetch(backendUrl(`/api/auth/validate-reset-token?token=${encodeURIComponent(token)}`));
        if (!res.ok) {
          const data = await res.json().catch(() => ({}));
          if (data.code === "google_account") setGoogleAccount(true);
          throw new Error(data.error || data.message || "This reset link has expired or is invalid");
        }
      } catch (err) {
        setTokenError(err instanceof Error ? err.message : "Invalid reset token");
      } finally {
        setIsValidating(false);
      }
    };

    validateToken();
  }, [token]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!token || isLoading) return;
    if (!isValid) {
      setSubmitAttempted(true);
      document.getElementById(passwordMeetsRules(password) ? "confirmPassword" : "password")?.focus();
      return;
    }
    setError(null);
    setIsLoading(true);

    try {
      const res = await fetch(backendUrl("/api/auth/reset-password"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ token, new_password: password }),
      });

      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        if (data.code === "google_account") {
          setGoogleAccount(true);
          setTokenError(data.error || data.message || "This account signs in with Google.");
          return;
        }
        throw new Error(data.error || data.message || "Failed to reset password");
      }

      setSuccess(true);
      setTimeout(() => router.push("/login"), 3000);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Something went wrong");
    } finally {
      setIsLoading(false);
    }
  };

  if (isValidating) {
    return (
      <div className="flex flex-col items-center justify-center py-12 gap-4">
        <IconLoader2 className="h-8 w-8 animate-spin text-[var(--text-200)]" />
        <p className="text-sm text-[var(--text-200)]">Validating reset link...</p>
      </div>
    );
  }

  if (tokenError) {
    // A Google sign-in account has no password and cannot get one: point it back
    // to Google rather than at "request a new link", which would loop.
    if (googleAccount) {
      return (
        <div className="space-y-6">
          <div className="flex h-12 w-12 items-center justify-center border border-[var(--border-strong)] bg-[var(--bg-elevated)]">
            <IconAlertCircle className="h-6 w-6 text-[var(--text-200)]" aria-hidden />
          </div>
          <Heading title="No password to reset" body={tokenError} />
          <Link href="/login" className={BTN_PRIMARY}>
            Sign in with Google
          </Link>
        </div>
      );
    }
    return (
      <div className="space-y-6">
        <div className="flex h-12 w-12 items-center justify-center border border-[rgba(var(--danger-rgb),0.4)] bg-[var(--danger-subtle)]">
          <IconAlertCircle className="h-6 w-6 text-[var(--danger)]" aria-hidden />
        </div>
        <Heading title="Link expired" body={tokenError} />
        <Link href="/forgot-password" className={BTN_PRIMARY}>
          Request new reset link
        </Link>
      </div>
    );
  }

  if (success) {
    return (
      <div className="space-y-6">
        <div className="flex h-12 w-12 items-center justify-center border border-[rgba(var(--success-rgb),0.4)] bg-[var(--success-subtle)]">
          <IconCircleCheck className="h-6 w-6 text-[var(--success)]" aria-hidden />
        </div>
        <Heading title="Password reset" body="Your password has been reset. Taking you to sign in..." />
        <Link href="/login" className={BTN_PRIMARY}>
          Continue to sign in
        </Link>
      </div>
    );
  }

  return (
    <div className="space-y-6">
      <Heading title="Set new password" body="Choose a new password for your TRIMS account." />

      {error && (
        <div role="alert" className="flex items-center gap-2 rounded-none border border-[rgba(var(--danger-rgb),0.4)] bg-[var(--danger-subtle)] p-3 text-sm text-[var(--text-100)]">
          <IconAlertCircle className="h-4 w-4 shrink-0 text-[var(--danger)]" aria-hidden /> {error}
        </div>
      )}

      <form onSubmit={handleSubmit} noValidate className="space-y-4">
        <div className="space-y-1.5">
          <label htmlFor="password" className={LABEL}>New password</label>
          <div className="relative">
            <IconLock className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--text-300)]" />
            <input
              id="password"
              type={showPassword ? "text" : "password"}
              placeholder="Enter new password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              className={cn(INPUT, "pl-9 pr-10", submitAttempted && !passwordMeetsRules(password) && "border-[var(--danger)] focus:border-[var(--danger)]")}
              required
              autoComplete="new-password"
              disabled={isLoading}
              aria-invalid={submitAttempted && !passwordMeetsRules(password)}
              aria-describedby={submitAttempted && !passwordMeetsRules(password) ? "reset-password-error reset-password-rules" : "reset-password-rules"}
            />
            <button
              type="button"
              onClick={() => setShowPassword(!showPassword)}
              aria-label={showPassword ? "Hide password" : "Show password"}
              aria-pressed={showPassword}
              className="absolute right-3 top-1/2 -translate-y-1/2 text-[var(--text-300)] hover:text-[var(--text-100)] transition-colors"
            >
              {showPassword ? <IconEyeOff className="h-4 w-4" /> : <IconEye className="h-4 w-4" />}
            </button>
          </div>
          {submitAttempted && !passwordMeetsRules(password) && (
            <p id="reset-password-error" className="text-xs font-medium text-[var(--danger)]">Meet every rule listed below.</p>
          )}
          <ul id="reset-password-rules" className="grid grid-cols-2 gap-x-3 gap-y-1 pt-1 text-xs">
            {PASSWORD_RULES.map((rule) => {
              const ok = rule.test(password);
              return (
                <li key={rule.id} className={cn("flex items-center gap-1.5 transition-colors", ok ? "text-[var(--success)]" : "text-[var(--text-300)]")}>
                  {ok ? <IconCheck className="h-3 w-3 shrink-0" aria-hidden /> : <IconX className="h-3 w-3 shrink-0 opacity-50" aria-hidden />}
                  <span><span className="sr-only">{ok ? "Done: " : "Needed: "}</span>{rule.label}</span>
                </li>
              );
            })}
          </ul>
        </div>

        <div className="space-y-1.5">
          <label htmlFor="confirmPassword" className={LABEL}>Confirm new password</label>
          <div className="relative">
            <IconLock className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--text-300)]" />
            <input
              id="confirmPassword"
              type={showPassword ? "text" : "password"}
              placeholder="Confirm new password"
              value={confirmPassword}
              onChange={(e) => setConfirmPassword(e.target.value)}
              className={cn(INPUT, "pl-9 pr-3", ((confirmPassword && !passwordsMatch) || (submitAttempted && !confirmPassword)) && "border-[var(--danger)] focus:border-[var(--danger)] focus:ring-[rgba(var(--danger-rgb),0.15)]")}
              required
              autoComplete="new-password"
              disabled={isLoading}
              aria-invalid={(Boolean(confirmPassword) && !passwordsMatch) || (submitAttempted && !confirmPassword)}
              aria-describedby={(confirmPassword && !passwordsMatch) || (submitAttempted && !confirmPassword) ? "reset-confirm-error" : undefined}
            />
          </div>
          {((confirmPassword && !passwordsMatch) || (submitAttempted && !confirmPassword)) && (
            <p id="reset-confirm-error" className="text-xs font-medium text-[var(--danger)]">{confirmPassword ? "Passwords do not match." : "Type your new password again."}</p>
          )}
        </div>

        <button type="submit" className={BTN_PRIMARY} disabled={isLoading}>
          {isLoading && <IconLoader2 className="h-4 w-4 animate-spin" />}
          Reset password
        </button>
      </form>

      <p className="text-center text-sm text-[var(--text-200)]">
        Remembered it?{" "}
        <Link href="/login" className="font-semibold text-[var(--text-100)] hover:underline">Sign in</Link>
      </p>
    </div>
  );
}
