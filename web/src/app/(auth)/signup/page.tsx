"use client";

import { useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import {
  IconAlertCircle, IconArrowRight, IconCheck, IconCircle, IconEye, IconEyeOff,
  IconLoader2, IconLock, IconMail, IconUser, IconX,
} from "@tabler/icons-react";
import { backendUrl } from "@/lib/backend";
import { PASSWORD_RULES, isStrongPassword } from "@/lib/password-rules";
import { safeNextPath } from "@/lib/safe-next";
import { isInvitePath, setPendingNext } from "@/lib/pending-next";
import { cn } from "@/lib/utils";
import { GOOGLE_CONSENT_ID, GoogleConsent } from "../_lib/google-consent";

const serif = { fontFamily: "var(--font-jakarta), ui-sans-serif, system-ui" } as const;

// Colours come from the theme tokens, so in the default light theme the fields
// keep a visible edge and the error text keeps readable contrast.
const INPUT =
  "w-full rounded-none border border-[var(--border-strong)] bg-[var(--bg-elevated)] py-2.5 text-[15px] text-[var(--text-100)] placeholder:text-[var(--text-400)] focus:outline-none focus:border-[var(--brand)] focus:ring-2 focus:ring-[rgba(var(--brand-rgb),0.15)] transition-all disabled:opacity-50";
const INPUT_INVALID = "border-[var(--danger)] focus:border-[var(--danger)] focus:ring-[rgba(var(--danger-rgb),0.15)]";
const FIELD_ERROR = "text-xs font-medium text-[var(--danger)]";
const LABEL = "text-[13px] font-semibold text-[var(--text-100)]";
const BTN_PRIMARY =
  "inline-flex items-center justify-center gap-2 rounded-none bg-[var(--brand)] py-3 text-[15px] font-semibold text-[var(--brand-ink)] shadow-[0_8px_20px_-8px_rgba(243,241,236,0.6)] transition-all hover:bg-[var(--brand-hover)] active:scale-[0.99] disabled:opacity-50";
const BTN_OUTLINE =
  "inline-flex items-center justify-center gap-2 rounded-none border border-[var(--border-strong)] bg-[var(--bg-elevated)] py-3 px-4 text-[15px] font-semibold text-[var(--text-100)] transition-colors hover:bg-[var(--bg-overlay)] disabled:opacity-50";

const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
/** Read by /verify-email/pending to show the address the link was sent to. */
const SIGNUP_EMAIL_KEY = "trims.signup_email";

const STRENGTH_COLORS = ["var(--danger)", "var(--warning)", "var(--brand)", "var(--success)"];
const STRENGTH_LABELS = ["Weak", "Fair", "Good", "Strong"];

// The rules are listed before the first keystroke, so nobody has to guess them
// and then find out from a red message. The bar and label appear once typing starts.
function PasswordStrength({ password }: { password: string }) {
  const passed = useMemo(() => PASSWORD_RULES.map((r) => r.test(password)), [password]);
  const score = passed.filter(Boolean).length + (password.length >= 12 ? 1 : 0);
  const strength = Math.min(Math.max(score - 1, 0), 3);
  return (
    <div className="space-y-2">
      {password && (
        <>
          <div className="flex gap-1" aria-hidden>
            {[0, 1, 2, 3].map((i) => (
              <div key={i} className="h-1 flex-1 rounded-full transition-colors" style={{ background: i <= strength ? STRENGTH_COLORS[strength] : "var(--border-default)" }} />
            ))}
          </div>
          <p className="text-xs font-semibold" style={{ color: STRENGTH_COLORS[strength] }}>Password strength: {STRENGTH_LABELS[strength]}</p>
        </>
      )}
      <ul id="password-rules" className="grid grid-cols-2 gap-x-3 gap-y-1 text-xs">
        {PASSWORD_RULES.map((rule, i) => (
          <li key={rule.id} className={cn("flex items-center gap-1.5 transition-colors", passed[i] ? "text-[var(--success)]" : "text-[var(--text-300)]")}>
            {passed[i] ? <IconCheck className="h-3 w-3 shrink-0" aria-hidden /> : password ? <IconX className="h-3 w-3 shrink-0 opacity-50" aria-hidden /> : <IconCircle className="h-3 w-3 shrink-0 opacity-50" aria-hidden />}
            <span><span className="sr-only">{passed[i] ? "Done: " : "Needed: "}</span>{rule.label}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}

export default function SignupPage() {
  const router = useRouter();
  const searchParams = useSearchParams();
  // Where to return after the account exists (e.g. /invite/<token>). Empty when absent or unsafe.
  const next = safeNextPath(searchParams.get("next"), "");
  const returningToInvite = isInvitePath(next);
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [acceptTerms, setAcceptTerms] = useState(false);
  const [isLoading, setIsLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Set from a 409, so the message sits under the email field instead of in a
  // banner above the Google button. Cleared as soon as the address changes.
  const [emailTaken, setEmailTaken] = useState(false);
  const [touched, setTouched] = useState<Record<string, boolean>>({});
  const [submitAttempted, setSubmitAttempted] = useState(false);
  const [focusTarget, setFocusTarget] = useState<string | null>(null);

  const emailValid = EMAIL_RE.test(email);
  const passwordsMatch = password === confirmPassword;
  const passwordStrong = isStrongPassword(password);

  // An existing account that switches to "Sign in" keeps the same destination.
  const signInHref = next ? `/login?next=${encodeURIComponent(next)}` : "/login";

  // The submit button is always pressable: a press with gaps marks each field,
  // puts the reason next to it, and moves focus to the first one.
  const errors: Record<"name" | "email" | "password" | "confirmPassword" | "terms", string | null> = {
    name: name.trim() ? null : "Enter your name.",
    email: !email.trim()
      ? "Enter your email address."
      : !emailValid
        ? "Enter a valid email address, like you@example.com."
        : emailTaken
          ? "An account with this email already exists."
          : null,
    password: !password ? "Create a password." : !passwordStrong ? "Meet every rule listed below." : null,
    confirmPassword: !confirmPassword ? "Type your password again." : !passwordsMatch ? "Passwords do not match." : null,
    terms: acceptTerms ? null : "Accept the Terms of Service and Privacy Policy to continue.",
  };
  const formValid = Object.values(errors).every((v) => !v);
  // A mismatch shows as soon as the second password is typed; everything else
  // waits until the field is left or the form is submitted.
  const showError = (field: keyof typeof errors) =>
    (submitAttempted || touched[field] || (field === "confirmPassword" && Boolean(confirmPassword) && !passwordsMatch) || (field === "email" && emailTaken))
      ? errors[field]
      : null;
  const markTouched = (field: string) => setTouched((t) => (t[field] ? t : { ...t, [field]: true }));

  // Focus has to wait for the fields to be enabled again after a request.
  useEffect(() => {
    if (!focusTarget || isLoading) return;
    document.getElementById(focusTarget)?.focus();
    setFocusTarget(null);
  }, [focusTarget, isLoading]);

  // Sign-up is account-only. Onboarding owns workspace setup for everyone, so
  // the workspace is asked for once and created once, and Google sign-ups get
  // the same first-run experience.
  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (isLoading) return;
    setError(null);
    if (!formValid) {
      setSubmitAttempted(true);
      const order = ["name", "email", "password", "confirmPassword", "terms"] as const;
      setFocusTarget(order.find((f) => errors[f]) ?? null);
      return;
    }
    setIsLoading(true);
    try {
      const res = await fetch(backendUrl("/api/auth/register"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
        body: JSON.stringify({ name: name.trim(), email: email.trim(), password }),
      });
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        if (res.status === 409) {
          setEmailTaken(true);
          setFocusTarget("email");
          return;
        }
        throw new Error(data.error || data.message || "Failed to create account");
      }
      // Survives the verification link, which opens in a new tab.
      setPendingNext(next || null);
      // The pending page shows this address; the auth context may still hold a
      // cached "signed out" answer from before registration.
      try { window.sessionStorage.setItem(SIGNUP_EMAIL_KEY, email.trim()); } catch { /* storage disabled */ }
      router.push(next ? `/verify-email/pending?next=${encodeURIComponent(next)}` : "/verify-email/pending");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Something went wrong");
    } finally {
      setIsLoading(false);
    }
  };

  // Google sign-up asks for no tick box: the line under the button says that
  // continuing means agreeing to the Terms. Requiring the email form's box here
  // would show an error at the top and turn a line far below it red, which
  // people could not connect to what they had tapped.
  const handleGoogleSignup = () => {
    setError(null);
    // Google returns new accounts to /onboarding; the stored path lets
    // onboarding send an invitee back to their invite.
    setPendingNext(next || null);
    window.location.href = backendUrl("/auth/google");
  };

  return (
    <div className="space-y-6">
      <div className="space-y-2">
        <h1 style={{ ...serif, fontWeight: 700, fontSize: "32px", letterSpacing: "-0.02em", lineHeight: 1.05 }}>Create your account</h1>
        <p className="text-[14px] text-[var(--text-200)]">Start telling your links&apos; story. It takes about a minute.</p>
      </div>

      {error && (
        <div role="alert" aria-live="polite" className="flex items-center gap-2 rounded-none border border-[rgba(var(--danger-rgb),0.4)] bg-[var(--danger-subtle)] p-3 text-sm text-[var(--text-100)]">
          <IconAlertCircle className="h-4 w-4 shrink-0 text-[var(--danger)]" aria-hidden /> {error}
        </div>
      )}

      <div className="space-y-3">
      <button className={cn(BTN_OUTLINE, "w-full")} onClick={handleGoogleSignup} disabled={isLoading} type="button" aria-describedby={GOOGLE_CONSENT_ID}>
            <svg className="h-4 w-4" viewBox="0 0 24 24" aria-hidden>
              <path d="M22.56 12.25c0-.78-.07-1.53-.2-2.25H12v4.26h5.92c-.26 1.37-1.04 2.53-2.21 3.31v2.77h3.57c2.08-1.92 3.28-4.74 3.28-8.09z" fill="#4285F4" />
              <path d="M12 23c2.97 0 5.46-.98 7.28-2.66l-3.57-2.77c-.98.66-2.23 1.06-3.71 1.06-2.86 0-5.29-1.93-6.16-4.53H2.18v2.84C3.99 20.53 7.7 23 12 23z" fill="#34A853" />
              <path d="M5.84 14.09c-.22-.66-.35-1.36-.35-2.09s.13-1.43.35-2.09V7.07H2.18C1.43 8.55 1 10.22 1 12s.43 3.45 1.18 4.93l2.85-2.22.81-.62z" fill="#FBBC05" />
              <path d="M12 5.38c1.62 0 3.06.56 4.21 1.64l3.15-3.15C17.45 2.09 14.97 1 12 1 7.7 1 3.99 3.47 2.18 7.07l3.66 2.84c.87-2.6 3.3-4.53 6.16-4.53z" fill="#EA4335" />
            </svg>
        Sign up with Google
      </button>
      <GoogleConsent />
      </div>

      <div className="relative">
        <div className="absolute inset-0 flex items-center"><span className="w-full border-t border-[var(--border-default)]" /></div>
        <div className="relative flex justify-center text-[12px] uppercase tracking-wider"><span className="bg-[var(--bg-base)] px-2 text-[var(--text-300)]">Or with email</span></div>
      </div>

      <form onSubmit={handleSubmit} noValidate className="space-y-4">
            <div className="space-y-1.5">
              <label htmlFor="name" className={LABEL}>Full name</label>
              <div className="relative">
                <IconUser className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--text-300)]" aria-hidden />
                <input id="name" type="text" placeholder="John Doe" value={name} onChange={(e) => setName(e.target.value)} onBlur={() => markTouched("name")}
                  aria-invalid={Boolean(showError("name"))} aria-describedby={showError("name") ? "name-error" : undefined}
                  className={cn(INPUT, "pl-9 pr-3", showError("name") && INPUT_INVALID)} required autoComplete="name" disabled={isLoading} />
              </div>
              {showError("name") && <p id="name-error" className={FIELD_ERROR}>{showError("name")}</p>}
            </div>

            <div className="space-y-1.5">
              <label htmlFor="email" className={LABEL}>Email</label>
              <div className="relative">
                <IconMail className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--text-300)]" aria-hidden />
                <input id="email" type="email" placeholder="you@example.com" value={email} onChange={(e) => { setEmail(e.target.value); setEmailTaken(false); }} onBlur={() => markTouched("email")}
                  aria-invalid={Boolean(showError("email"))} aria-describedby={showError("email") ? "email-error" : undefined}
                  className={cn(INPUT, "pl-9 pr-3", showError("email") && INPUT_INVALID)}
                  required autoComplete="email" disabled={isLoading} />
              </div>
              {showError("email") && (
                <p id="email-error" className={FIELD_ERROR}>
                  {showError("email")}
                  {emailTaken && <> <Link href={signInHref} className="font-semibold text-[var(--text-100)] underline underline-offset-2">Sign in instead</Link></>}
                </p>
              )}
            </div>

            <div className="space-y-1.5">
              <label htmlFor="password" className={LABEL}>Password</label>
              <div className="relative">
                <IconLock className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--text-300)]" aria-hidden />
                <input id="password" type={showPassword ? "text" : "password"} placeholder="Create a strong password" value={password} onChange={(e) => setPassword(e.target.value)} onBlur={() => markTouched("password")}
                  aria-invalid={Boolean(showError("password"))} aria-describedby={showError("password") ? "password-error password-rules" : "password-rules"}
                  className={cn(INPUT, "pl-9 pr-10", showError("password") && INPUT_INVALID)} required autoComplete="new-password" disabled={isLoading} />
                <button type="button" onClick={() => setShowPassword(!showPassword)} aria-label={showPassword ? "Hide password" : "Show password"} aria-pressed={showPassword} className="absolute right-3 top-1/2 -translate-y-1/2 rounded-sm text-[var(--text-300)] hover:text-[var(--text-100)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand)] transition-colors">
                  {showPassword ? <IconEyeOff className="h-4 w-4" /> : <IconEye className="h-4 w-4" />}
                </button>
              </div>
              {showError("password") && <p id="password-error" className={FIELD_ERROR}>{showError("password")}</p>}
              <PasswordStrength password={password} />
            </div>

            <div className="space-y-1.5">
              <label htmlFor="confirmPassword" className={LABEL}>Confirm password</label>
              <div className="relative">
                <IconLock className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--text-300)]" aria-hidden />
                <input id="confirmPassword" type={showPassword ? "text" : "password"} placeholder="Confirm your password" value={confirmPassword} onChange={(e) => setConfirmPassword(e.target.value)} onBlur={() => markTouched("confirmPassword")}
                  className={cn(INPUT, "pl-9 pr-10", showError("confirmPassword") && INPUT_INVALID)}
                  required autoComplete="new-password" disabled={isLoading} aria-invalid={Boolean(showError("confirmPassword"))} aria-describedby={showError("confirmPassword") ? "confirm-password-error" : undefined} />
                {confirmPassword && (
                  <div className="absolute right-3 top-1/2 -translate-y-1/2">
                    {passwordsMatch ? <IconCheck className="h-4 w-4 text-[var(--success)]" aria-hidden /> : <IconAlertCircle className="h-4 w-4 text-[var(--danger)]" aria-hidden />}
                  </div>
                )}
              </div>
              {showError("confirmPassword") && <p id="confirm-password-error" className={FIELD_ERROR}>{showError("confirmPassword")}</p>}
            </div>

        <div className="space-y-1.5">
          <label htmlFor="terms" className="flex items-start gap-2.5 text-sm text-[var(--text-200)] leading-relaxed cursor-pointer">
            <input id="terms" type="checkbox" checked={acceptTerms} onChange={(e) => setAcceptTerms(e.target.checked)} disabled={isLoading}
              aria-invalid={Boolean(showError("terms"))} aria-describedby={showError("terms") ? "terms-error" : undefined}
              className="mt-0.5 h-4 w-4 shrink-0 rounded border-[var(--border-strong)] accent-[var(--brand)]" />
            <span>I agree to the <Link href="/terms" className="text-[var(--text-100)] underline underline-offset-2 hover:no-underline">Terms of Service</Link> and <Link href="/privacy" className="text-[var(--text-100)] underline underline-offset-2 hover:no-underline">Privacy Policy</Link>.</span>
          </label>
          {showError("terms") && <p id="terms-error" className={FIELD_ERROR}>{showError("terms")}</p>}
        </div>

        <button type="submit" className={cn(BTN_PRIMARY, "w-full")} disabled={isLoading} aria-busy={isLoading}>
          {isLoading && <IconLoader2 className="h-4 w-4 animate-spin" aria-hidden />}
          {isLoading ? "Creating account…" : "Create account"} {!isLoading && <IconArrowRight className="h-4 w-4" aria-hidden />}
        </button>

        <p className="text-center text-xs text-[var(--text-300)]">
          {returningToInvite
            ? "After verifying your email you'll go straight back to your invitation."
            : "You'll name your workspace in the next step."}
        </p>
      </form>

      <p className="text-center text-sm text-[var(--text-200)]">
        Already have an account?{" "}
        <Link href={signInHref} className="font-semibold text-[var(--text-100)] hover:underline">Sign in</Link>
      </p>
    </div>
  );
}
