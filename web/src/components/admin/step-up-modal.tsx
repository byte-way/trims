"use client";

import { useRef, useState } from "react";
import { api } from "@/lib/api";
import { useStepUpStore } from "@/lib/store/step-up-store";
import {
  AlertDialog,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { IconLoader2, IconShieldLock } from "@tabler/icons-react";

// Global modal that gates sensitive operator actions behind a fresh TOTP check.
// Mounted once in the admin layout; driven by useStepUpStore.
export function StepUpModal() {
  const { open, resolve, markVerified, setOpen } = useStepUpStore();
  const [code, setCode] = useState("");
  const [verifying, setVerifying] = useState(false);
  // Shown under the field, not as a toast that can sit behind this dialog.
  const [error, setError] = useState<string | null>(null);
  const inputRef = useRef<HTMLInputElement>(null);

  const submit = async () => {
    // Enter could fire this again while a check was running. The step-up
    // endpoint has a strict rate limit and a lockout, so duplicates count.
    if (verifying) return;
    const c = code.trim();
    if (c.length < 6) {
      setError("Enter the 6-digit code from your authenticator app.");
      return;
    }
    setVerifying(true);
    setError(null);
    try {
      await api.admin.stepUp(c);
      markVerified();
      setCode("");
      resolve(true); // unblocks the pending sensitive action
    } catch (e) {
      setError(e instanceof Error ? e.message : "Verification failed. Try the next code.");
      // Select the old code so the next one can be typed straight over it.
      requestAnimationFrame(() => inputRef.current?.select());
    } finally {
      setVerifying(false);
    }
  };

  return (
    <AlertDialog
      open={open}
      onOpenChange={(o) => {
        if (!o) {
          setCode("");
          setError(null);
          setOpen(false);
        }
      }}
    >
      {/* `admin-shell` is repeated here because Radix portals the content to
          document.body, outside the layout element that carries the class. The
          console's black tokens would otherwise not apply to this dialog. */}
      <AlertDialogContent className="admin-shell border-white/[0.1] bg-black">
        <AlertDialogHeader>
          <AlertDialogTitle className="flex items-center gap-2">
            <IconShieldLock className="h-5 w-5 text-indigo-300" aria-hidden="true" />
            Confirm it&apos;s you
          </AlertDialogTitle>
          <AlertDialogDescription>
            This is a sensitive action. Enter the current 6-digit code from your authenticator app to
            continue. You won&apos;t be asked again for a few minutes.
          </AlertDialogDescription>
        </AlertDialogHeader>
        <div className="space-y-1.5">
          <Input
            ref={inputRef}
            value={code}
            onChange={(e) => {
              setCode(e.target.value.replace(/\s/g, ""));
              if (error) setError(null);
            }}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !verifying) submit();
            }}
            placeholder="123456"
            aria-label="6-digit authenticator code"
            aria-invalid={!!error}
            aria-describedby={error ? "step-up-error" : undefined}
            autoComplete="one-time-code"
            inputMode="numeric"
            maxLength={6}
            autoFocus
            className="text-center text-lg tracking-[0.4em]"
          />
          {error && (
            <p id="step-up-error" role="alert" className="text-center text-[12px] text-red-400">
              {error}
            </p>
          )}
        </div>
        <AlertDialogFooter>
          <Button
            variant="outline"
            onClick={() => {
              setCode("");
              setError(null);
              resolve(false);
            }}
            disabled={verifying}
          >
            Cancel
          </Button>
          <Button onClick={submit} disabled={verifying || code.trim().length < 6} className="gap-2">
            {verifying && <IconLoader2 className="h-4 w-4 animate-spin" />}
            Verify
          </Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
