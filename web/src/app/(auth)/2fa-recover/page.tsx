"use client";

import { backendUrl } from "@/lib/backend";

import { useState } from "react";
import Link from "next/link";
import { IconArrowLeft, IconMailForward, IconShieldOff } from "@tabler/icons-react";
import { Button } from "@/components/ui/button";

// "I lost my authenticator app" self-service recovery start page. Sends an
// email with a one-time link that disables 2FA on the account. The email
// endpoint is enumeration-safe, so the UI always shows the same success
// message regardless of whether the address exists.
export default function LostAuthenticatorPage() {
  const [email, setEmail] = useState("");
  const [sent, setSent] = useState(false);
  const [isLoading, setIsLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function onSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setIsLoading(true);
    setError(null);
    try {
      const res = await fetch(backendUrl("/api/auth/2fa/recover-request"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ email: email.trim() }),
      });
      if (!res.ok) {
        const d = await res.json().catch(() => ({}));
        throw new Error(d.error || "Could not send recovery email");
      }
      setSent(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed");
    } finally {
      setIsLoading(false);
    }
  }

  // No min-h-screen or padding here: the (auth) layout already centres the
  // column, and a second full-height box pushed this below the fold on phones.
  return (
    <div className="mx-auto flex max-w-md flex-col justify-center">
      <div className="mb-6 flex items-center gap-2 text-[var(--text-300)]">
        <IconShieldOff className="h-5 w-5 text-[var(--brand)]" aria-hidden />
        <span className="text-xs uppercase tracking-wider">Account recovery</span>
      </div>
      <h1 className="text-2xl font-semibold text-[var(--text-100)]">Lost your authenticator?</h1>
      <p className="mt-2 text-sm text-[var(--text-300)]">
        Enter the email on your account and we&apos;ll send you a link to remove 2FA. The link expires in 30 minutes and can only be used once. After you use it, sign in the way you normally do (password, magic link or Google) and set up 2FA again from Settings → Security.
      </p>

      {!sent ? (
        <form onSubmit={onSubmit} className="mt-6 space-y-3">
          <label htmlFor="recover-email" className="block text-[13px] font-semibold text-[var(--text-100)]">Account email</label>
          <input
            id="recover-email"
            type="email"
            required
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            placeholder="you@example.com"
            autoComplete="email"
            aria-invalid={Boolean(error)}
            aria-describedby={error ? "recover-email-error" : undefined}
            className="w-full rounded-md border border-[var(--border-strong)] bg-[var(--bg-elevated)] px-3 py-2 text-sm text-[var(--text-100)] outline-none focus:border-[var(--brand)] focus:ring-2 focus:ring-[rgba(var(--brand-rgb),0.15)]"
          />
          {error && <p id="recover-email-error" role="alert" className="text-xs text-[var(--danger)]">{error}</p>}
          <Button type="submit" disabled={isLoading || !email.trim()} className="w-full">
            {isLoading ? "Sending…" : "Send recovery email"}
          </Button>
        </form>
      ) : (
        <div role="status" className="mt-6 rounded-md border border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)] p-4">
          <div className="flex items-start gap-2">
            <IconMailForward className="mt-0.5 h-4 w-4 text-[var(--brand)]" aria-hidden />
            <div>
              <p className="text-sm text-[var(--text-100)]">Check your inbox</p>
              <p className="mt-1 text-xs text-[var(--text-300)]">
                If an account with that email has 2FA enabled, we&apos;ve sent a recovery link. It expires in 30 minutes.
              </p>
            </div>
          </div>
        </div>
      )}

      <Link href="/login" className="mt-8 inline-flex items-center gap-1 text-xs text-[var(--text-300)] hover:text-[var(--text-100)]">
        <IconArrowLeft className="h-3.5 w-3.5" />
        Back to sign in
      </Link>
    </div>
  );
}
