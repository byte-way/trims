"use client";
import { backendUrl } from "@/lib/backend";

// Cloudflare Pages (next-on-pages) requires dynamic routes to run on the edge runtime.
export const runtime = "edge";

import { useEffect, useState } from "react";
import Link from "next/link";
import { useParams, useRouter } from "next/navigation";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  IconCheck, IconExternalLink, IconLoader2, IconLock, IconUsers, IconAlertTriangle, IconMail,
} from "@tabler/icons-react";
import { Button } from "@/components/ui/button";
import { useAuth } from "@/lib/auth-context";
import { clearPendingNext, setPendingNext } from "@/lib/pending-next";

/**
 * Public team-invite acceptance page. The user lands here from a Resend email
 * (`/invite/<opaque-token>`). Signed-out visitors choose between signing in and
 * creating an account; both carry `next` back here, and the path is also stored
 * so it survives email verification and the Google redirect. Signed-in users
 * POST the token and are routed into the workspace they just joined.
 */
export default function AcceptInvitePage() {
  const params = useParams();
  const router = useRouter();
  const queryClient = useQueryClient();
  const token = (params?.token as string) ?? "";
  const { user, loading: authLoading } = useAuth();

  const [status, setStatus] = useState<"idle" | "signed-out" | "accepting" | "success" | "error">("idle");
  const [errorMessage, setErrorMessage] = useState<string | null>(null);

  const returnTo = `/invite/${token}`;
  const nextParam = encodeURIComponent(returnTo);

  const acceptMutation = useMutation({
    mutationFn: async () => {
      const res = await fetch(backendUrl("/api/team/invitations/accept"), {
        method: "POST",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ token }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        throw new Error(body?.error || `Failed to accept invitation (${res.status})`);
      }
      return body as { success: boolean; workspaceId: string; alreadyAccepted?: boolean };
    },
    onSuccess: (data) => {
      clearPendingNext();
      setStatus("success");
      // The workspace list now includes the joined workspace.
      void queryClient.invalidateQueries({ queryKey: ["workspaces"] });
      toast.success(data.alreadyAccepted ? "Already a member" : "Joined workspace");
    },
    onError: (err: Error) => {
      clearPendingNext();
      setStatus("error");
      setErrorMessage(err.message);
    },
  });

  useEffect(() => {
    if (authLoading) return;
    if (!token) {
      setStatus("error");
      setErrorMessage("Missing invitation token.");
      return;
    }
    if (!user) {
      // Remember the invite so it survives sign-up, email verification and Google.
      setPendingNext(returnTo);
      setStatus("signed-out");
      return;
    }
    if (!user.emailVerified) {
      setPendingNext(returnTo);
      router.replace("/verify-email/pending");
      return;
    }
    if (status === "idle" || status === "signed-out") {
      setStatus("accepting");
      acceptMutation.mutate();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [authLoading, user, token]);

  return (
    <div className="min-h-screen bg-[var(--bg-base)] flex items-center justify-center p-4">
      <div className="w-full max-w-md space-y-6 rounded-2xl border border-[rgba(var(--wash-rgb),0.06)] bg-[var(--bg-base)] p-8 text-center">
        {(authLoading || status === "accepting" || status === "idle") && (
          <>
            <div className="mx-auto flex h-12 w-12 items-center justify-center rounded-2xl bg-[var(--brand-subtle)]">
              <IconLoader2 className="h-6 w-6 animate-spin text-[var(--brand)]" />
            </div>
            <div role="status" className="space-y-1.5">
              <h1 className="text-lg font-semibold text-[var(--text-100)]">Accepting invitation…</h1>
              <p className="text-sm text-[var(--text-300)]">One moment while we add you to the workspace.</p>
            </div>
          </>
        )}

        {!authLoading && status === "signed-out" && (
          <>
            <div className="mx-auto flex h-12 w-12 items-center justify-center rounded-2xl bg-[var(--brand-subtle)]">
              <IconMail className="h-6 w-6 text-[var(--brand)]" />
            </div>
            <div className="space-y-1.5">
              <h1 className="text-lg font-semibold text-[var(--text-100)]">You&apos;ve been invited to a workspace</h1>
              <p className="text-sm text-[var(--text-300)]">
                Sign in, or create a free account with the email address the invitation was sent to.
                You&apos;ll come straight back here to join.
              </p>
            </div>
            <div className="space-y-2">
              <Button asChild className="w-full bg-[var(--brand)] hover:bg-[var(--brand-hover)] text-[var(--brand-ink)]">
                <Link href={`/signup?next=${nextParam}`}>Create an account</Link>
              </Button>
              <Button asChild variant="outline" className="w-full">
                <Link href={`/login?next=${nextParam}`}>I already have an account</Link>
              </Button>
            </div>
          </>
        )}

        {status === "success" && (
          <>
            <div className="mx-auto flex h-12 w-12 items-center justify-center rounded-2xl bg-emerald-500/10 ring-1 ring-emerald-500/20">
              <IconCheck className="h-6 w-6 text-[var(--success)]" />
            </div>
            <div className="space-y-1.5">
              <h1 className="text-lg font-semibold text-[var(--text-100)]">You&apos;re in</h1>
              <p className="text-sm text-[var(--text-300)]">Welcome to the team. You can switch workspaces from the sidebar.</p>
            </div>
            <Button
              onClick={() => router.push("/dashboard")}
              className="w-full bg-[var(--brand)] hover:bg-[var(--brand-hover)] text-[var(--brand-ink)] gap-2"
            >
              <IconUsers className="h-4 w-4" />
              Open dashboard
              <IconExternalLink className="h-4 w-4" />
            </Button>
          </>
        )}

        {status === "error" && (
          <>
            <div className="mx-auto flex h-12 w-12 items-center justify-center rounded-2xl bg-red-500/10 ring-1 ring-red-500/20">
              {errorMessage?.toLowerCase().includes("different email") ? (
                <IconLock className="h-6 w-6 text-[var(--danger)]" />
              ) : (
                <IconAlertTriangle className="h-6 w-6 text-[var(--danger)]" />
              )}
            </div>
            <div className="space-y-1.5">
              <h1 className="text-lg font-semibold text-[var(--text-100)]">Can&apos;t accept this invitation</h1>
              <p className="text-sm text-[var(--text-300)]">{errorMessage}</p>
            </div>
            <Button
              variant="outline"
              onClick={() => router.push(user ? "/dashboard" : "/login")}
              className="w-full"
            >
              {user ? "Back to dashboard" : "Sign in"}
            </Button>
          </>
        )}
      </div>
    </div>
  );
}
