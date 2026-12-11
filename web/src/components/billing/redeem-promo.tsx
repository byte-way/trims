"use client";

/**
 * Promo code redemption.
 *
 * Collapsed to a single link by default. An always-open code field on a pricing
 * screen costs you sales: someone who never had a code starts wondering what
 * discount they are missing and leaves to look for one.
 *
 * On success the page is reloaded rather than patched in state. Entitlement is
 * read server-side by a dozen different components (and cached for five minutes
 * per user), so a local state update would leave most of the UI still showing
 * the free plan while the server had already upgraded them.
 */

import { useId, useState } from "react";
import { toast } from "sonner";
import { IconGift, IconLoader2 } from "@tabler/icons-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { api } from "@/lib/api";
import { useAppStore } from "@/lib/store";

export function RedeemPromo({
  onRedeemed,
  className,
}: {
  onRedeemed?: () => void;
  className?: string;
}) {
  const { activeWorkspace } = useAppStore();
  const [open, setOpen] = useState(false);
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);
  // Shown under the field rather than in a toast, so it stays next to the code
  // it is about. useId: the billing page and the plan picker can both mount one.
  const [error, setError] = useState<string | null>(null);
  const errorId = useId();

  const submit = async () => {
    const value = code.trim();
    if (!value) return;
    setBusy(true);
    setError(null);
    try {
      const res = await api.promo.redeem(value, activeWorkspace?.id);
      toast.success(res.message, { duration: 8000 });
      setCode("");
      setOpen(false);
      onRedeemed?.();
      // Full reload: see the note at the top of this file.
      setTimeout(() => window.location.reload(), 900);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Could not redeem that code");
    } finally {
      setBusy(false);
    }
  };

  if (!open) {
    return (
      <div className={className}>
        <button
          type="button"
          onClick={() => setOpen(true)}
          className="mx-auto flex items-center gap-1.5 text-[12px] text-muted-foreground underline-offset-2 transition-colors hover:text-[var(--text-100)] hover:underline"
        >
          <IconGift size={13} stroke={1.5} />
          {/* "Have a launch code?" implied a launch campaign exists, which invites
              the reader to go looking for it. Neutral wording is only useful to
              someone who already has one. */}
          Have a code?
        </button>
      </div>
    );
  }

  return (
    <div className={className}>
      <div className="mx-auto flex max-w-sm items-center gap-2">
        <Input
          autoFocus
          value={code}
          onChange={(e) => { setCode(e.target.value.toUpperCase()); setError(null); }}
          aria-invalid={!!error}
          aria-describedby={error ? errorId : undefined}
          onKeyDown={(e) => {
            if (e.key === "Enter" && code.trim() && !busy) void submit();
            if (e.key === "Escape") { setOpen(false); setError(null); }
          }}
          // Never a real code: a placeholder is shown to every signed-in user.
          placeholder="ENTER CODE"
          aria-label="Promo code"
          // Codes are case-insensitive server-side; upper-casing as they type
          // just means what they see matches what they were given.
          className="h-8 text-center font-mono text-[12px] tracking-wider"
          maxLength={40}
        />
        <Button
          size="sm"
          onClick={submit}
          disabled={busy || !code.trim()}
          className="shrink-0 gap-1.5"
        >
          {busy && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
          Redeem
        </Button>
      </div>
      {error && (
        <p id={errorId} role="alert" className="mx-auto mt-1.5 max-w-sm break-words text-center text-[12px] text-[var(--danger)]">
          {error}
        </p>
      )}
      <p className="mt-1.5 text-center text-[11px] text-muted-foreground">
        No card required. The plan simply ends when the code expires.
      </p>
    </div>
  );
}
