"use client";

import { backendUrl } from "@/lib/backend";

// Cloudflare Pages (next-on-pages) requires dynamic routes to run on the edge runtime.
export const runtime = "edge";

import { useEffect, useState } from "react";
import { useParams, useRouter } from "next/navigation";
import Link from "next/link";
import { IconArrowLeft, IconShieldCheck, IconShieldOff } from "@tabler/icons-react";
import { Button } from "@/components/ui/button";

// Consumes the one-time recovery token from the /2fa-recover/[token] email
// link. On confirm, POSTs to /api/auth/2fa/recover-confirm which single-uses
// the token, disables TOTP on the account, and revokes any active sessions.
// The user then signs in with whatever first factor they use (password, magic
// link or Google).
export default function TwoFARecoverConfirmPage() {
  const params = useParams<{ token: string }>();
  const router = useRouter();
  const token = params?.token ?? "";
  const [state, setState] = useState<"idle" | "loading" | "done" | "error">("idle");
  const [error, setError] = useState<string | null>(null);

  // Guard against a missing token in the URL (shouldn't happen from a real
  // email, but keep the page useful if a user pastes the base path).
  useEffect(() => {
    if (!token) setState("error");
  }, [token]);

  async function confirm() {
    setState("loading");
    setError(null);
    try {
      const res = await fetch(backendUrl("/api/auth/2fa/recover-confirm"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ token }),
      });
      if (!res.ok) {
        const d = await res.json().catch(() => ({}));
        throw new Error(d.error || "This recovery link is invalid or has expired.");
      }
      setState("done");
      setTimeout(() => router.push("/login"), 2500);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed");
      setState("error");
    }
  }

  // The (auth) layout already centres and pads this column.
  return (
    <div className="mx-auto flex max-w-md flex-col justify-center">
      {state !== "done" ? (
        <>
          <div className="mb-6 flex items-center gap-2 text-[var(--text-300)]">
            <IconShieldOff className="h-5 w-5 text-[var(--brand)]" />
            <span className="text-xs uppercase tracking-wider">Confirm recovery</span>
          </div>
          <h1 className="text-2xl font-semibold text-[var(--text-100)]">Disable 2FA on your account?</h1>
          <p className="mt-2 text-sm text-[var(--text-300)]">
            This removes two-factor authentication from your account, so signing in no longer asks for an authenticator code. Afterwards, sign in the way you normally do (password, magic link or Google). You&apos;ll be signed out of any active sessions. Re-enable 2FA from Settings → Security once you&apos;re back in.
          </p>
          {(error || !token) && (
            <p role="alert" className="mt-3 text-xs text-[var(--danger)]">
              {error || "This recovery link is incomplete. Request a new one from the sign-in page."}
            </p>
          )}
          <Button
            className="mt-6"
            disabled={state === "loading" || !token}
            onClick={confirm}
          >
            {state === "loading" ? "Disabling…" : "Disable 2FA"}
          </Button>
          <Link href="/login" className="mt-8 inline-flex items-center gap-1 text-xs text-[var(--text-300)] hover:text-[var(--text-100)]">
            <IconArrowLeft className="h-3.5 w-3.5" />
            Cancel and go back to sign in
          </Link>
        </>
      ) : (
        <div className="rounded-md border border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)] p-4">
          <div className="flex items-start gap-2">
            <IconShieldCheck className="mt-0.5 h-4 w-4 text-[var(--success)]" />
            <div>
              <p className="text-sm text-[var(--text-100)]">2FA has been disabled</p>
              <p className="mt-1 text-xs text-[var(--text-300)]">Taking you to the sign-in page…</p>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
