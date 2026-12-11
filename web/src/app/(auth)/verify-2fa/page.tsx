"use client";

import { backendUrl } from "@/lib/backend";

import { useState, useRef, useEffect, useCallback } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import { IconAlertCircle, IconArrowLeft, IconLoader2, IconShieldCheck } from "@tabler/icons-react";
import { motion, AnimatePresence } from "framer-motion";
import { Button } from "@/components/ui/button";
import { useAuth } from "@/lib/auth-context";
import { safeNextPath } from "@/lib/safe-next";
import { cn } from "@/lib/utils";

const CODE_LENGTH = 6;

export default function Verify2FAPage() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const { refetch } = useAuth();
  const next = safeNextPath(searchParams.get("next"));
  // The pending challenge lives in an HttpOnly cookie set by the login step, so
  // this page never sees or forwards it. ?temp_token= is still read so a link
  // opened from an older cached bundle keeps working; the server requires the
  // binding cookie regardless, so a bare URL is inert.
  const legacyTempToken = searchParams.get("temp_token") ?? "";

  const [code, setCode] = useState<string[]>(Array(CODE_LENGTH).fill(""));
  const [isLoading, setIsLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [shake, setShake] = useState(false);
  const [focusedIndex, setFocusedIndex] = useState<number | null>(null);
  const [useRecovery, setUseRecovery] = useState(false);
  const [recoveryCode, setRecoveryCode] = useState("");

  const inputRefs = useRef<(HTMLInputElement | null)[]>([]);

  // Auto-focus first input
  useEffect(() => {
    inputRefs.current[0]?.focus();
  }, []);

  const handleVerify = useCallback(
    async (otp: string) => {
      setError(null);
      setIsLoading(true);

      try {
        const res = await fetch(backendUrl("/api/auth/verify-2fa"), {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          credentials: "include",
          body: JSON.stringify({ code: otp, temp_token: legacyTempToken }),
        });

        if (!res.ok) {
          const data = await res.json().catch(() => ({}));
          throw new Error(data.error || data.message || "Invalid verification code");
        }

        await refetch();
        router.push(next);
      } catch (err) {
        setError(err instanceof Error ? err.message : "Verification failed");
        setShake(true);
        setTimeout(() => setShake(false), 500);
        setCode(Array(CODE_LENGTH).fill(""));
        inputRefs.current[0]?.focus();
      } finally {
        setIsLoading(false);
      }
    },
    [refetch, router, next, legacyTempToken]
  );

  const handleChange = (index: number, value: string) => {
    const digits = value.replace(/\D/g, "");
    // An autofilled or keyboard-suggested code arrives as one change on one box.
    // Taking only its last digit put the wrong number in the first box.
    if (digits.length > 1) {
      const filled = [...code];
      for (let i = 0; i < digits.length && index + i < CODE_LENGTH; i++) filled[index + i] = digits[i];
      setCode(filled);
      if (error) setError(null);
      const nextEmpty = filled.findIndex((c) => !c);
      if (nextEmpty !== -1) {
        inputRefs.current[nextEmpty]?.focus();
      } else {
        inputRefs.current[CODE_LENGTH - 1]?.focus();
        handleVerify(filled.join(""));
      }
      return;
    }
    const digit = digits.slice(-1);

    const newCode = [...code];
    newCode[index] = digit;
    setCode(newCode);

    if (error) setError(null);

    // Auto-advance to next input
    if (digit && index < CODE_LENGTH - 1) {
      inputRefs.current[index + 1]?.focus();
    }

    // Auto-submit when all digits filled
    if (digit && index === CODE_LENGTH - 1) {
      const fullCode = newCode.join("");
      if (fullCode.length === CODE_LENGTH) {
        handleVerify(fullCode);
      }
    }
  };

  const handleKeyDown = (index: number, e: React.KeyboardEvent) => {
    if (e.key === "Backspace" && !code[index] && index > 0) {
      inputRefs.current[index - 1]?.focus();
      const newCode = [...code];
      newCode[index - 1] = "";
      setCode(newCode);
    }

    if (e.key === "ArrowLeft" && index > 0) {
      inputRefs.current[index - 1]?.focus();
    }

    if (e.key === "ArrowRight" && index < CODE_LENGTH - 1) {
      inputRefs.current[index + 1]?.focus();
    }
  };

  const handlePaste = (e: React.ClipboardEvent) => {
    e.preventDefault();
    const pasteData = e.clipboardData.getData("text").replace(/\D/g, "").slice(0, CODE_LENGTH);

    if (pasteData.length === 0) return;

    const newCode = [...code];
    for (let i = 0; i < pasteData.length; i++) {
      newCode[i] = pasteData[i];
    }
    setCode(newCode);

    const nextEmpty = newCode.findIndex((c) => !c);
    if (nextEmpty !== -1) {
      inputRefs.current[nextEmpty]?.focus();
    } else {
      inputRefs.current[CODE_LENGTH - 1]?.focus();
      handleVerify(newCode.join(""));
    }
  };

  const filledCount = code.filter((c) => c !== "").length;

  return (
    <motion.div
      initial={{ opacity: 0 }}
      animate={{ opacity: 1 }}
      transition={{ duration: 0.3 }}
      className="space-y-8"
    >
      {/* Header with icon */}
      <div className="flex flex-col items-center text-center space-y-4">
        <motion.div
          initial={{ scale: 0.8, opacity: 0 }}
          animate={{ scale: 1, opacity: 1 }}
          transition={{ duration: 0.4, delay: 0.1, type: "spring", stiffness: 200 }}
          className="relative"
        >
          {/* The pulsing blurred orb behind this icon is gone. A breathing glow on a
              security screen is decoration that reads as generated, and a slow pulse
              next to a code input is a distraction while someone types from a phone. */}
          <div className="relative flex h-16 w-16 items-center justify-center rounded-full border border-[var(--brand-border)] bg-[var(--brand-subtle)]">
            <IconShieldCheck className="h-7 w-7 text-[var(--brand)]" />
          </div>
          {/* Live dot */}
          <div className="absolute -top-0.5 -right-0.5 flex h-4 w-4 items-center justify-center">
            <span className="absolute h-3 w-3 rounded-full bg-[rgba(var(--brand-rgb),0.4)] animate-ping" />
            <span className="relative h-2 w-2 rounded-full bg-[var(--brand)]" />
          </div>
        </motion.div>

        <motion.div
          initial={{ opacity: 0, y: 8 }}
          animate={{ opacity: 1, y: 0 }}
          transition={{ duration: 0.4, delay: 0.2 }}
          className="space-y-2"
        >
          <h1 className="text-2xl font-bold tracking-[-0.02em]">
            Two-factor authentication
          </h1>
          <p className="text-sm text-[var(--text-200)] max-w-[280px] mx-auto leading-relaxed">
            {useRecovery
              ? "Enter one of the recovery codes you saved when you set up two-factor authentication"
              : "Enter the 6-digit code from your authenticator app to verify your identity"}
          </p>
        </motion.div>
      </div>

      {/* Error */}
      <AnimatePresence mode="wait">
        {error && (
          <motion.div
            role="alert"
            initial={{ opacity: 0, y: -8, height: 0 }}
            animate={{ opacity: 1, y: 0, height: "auto" }}
            exit={{ opacity: 0, y: -8, height: 0 }}
            transition={{ duration: 0.2 }}
            className="flex items-center gap-2.5 rounded-xl border border-red-500/20 bg-red-500/[0.06] p-3.5 text-sm text-[var(--danger)]"
          >
            <IconAlertCircle className="h-4 w-4 shrink-0" />
            <span className="text-[13px]">{error}</span>
          </motion.div>
        )}
      </AnimatePresence>

      {/* OTP Input Grid */}
      {!useRecovery && (
      <motion.div
        initial={{ opacity: 0, y: 12 }}
        animate={{ opacity: 1, y: 0, x: shake ? [0, -8, 8, -4, 4, 0] : 0 }}
        transition={shake ? { duration: 0.4 } : { duration: 0.4, delay: 0.25 }}
        className="space-y-3"
      >
        {/* Progress indicator */}
        <div className="flex justify-center gap-1 mb-4">
          {Array.from({ length: CODE_LENGTH }).map((_, i) => (
            <motion.div
              key={i}
              animate={{ scale: i === filledCount ? [1, 1.2, 1] : 1 }}
              transition={{ duration: 0.2 }}
              // Colour is a plain CSS transition so it can use the theme token;
              // Framer Motion cannot interpolate a CSS variable.
              style={{ backgroundColor: i < filledCount ? "var(--brand)" : "rgba(var(--wash-rgb),0.06)" }}
              className="h-1 w-6 rounded-full transition-colors duration-200"
            />
          ))}
        </div>

        {/* IconCode inputs */}
        <div className="flex justify-center gap-2.5 sm:gap-3">
          {code.map((digit, index) => (
            <motion.div
              key={index}
              initial={{ opacity: 0, y: 8 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ duration: 0.3, delay: 0.3 + index * 0.04 }}
              className="relative"
            >
              {/* Focus glow */}
              {focusedIndex === index && (
                <div className="absolute -inset-1 rounded-xl bg-[rgba(var(--brand-rgb),0.1)] blur-md" />
              )}
              <input
                ref={(el) => {
                  inputRefs.current[index] = el;
                }}
                type="text"
                inputMode="numeric"
                // Lets iOS and password managers offer the current code.
                autoComplete={index === 0 ? "one-time-code" : "off"}
                maxLength={1}
                value={digit}
                onChange={(e) => handleChange(index, e.target.value)}
                onKeyDown={(e) => handleKeyDown(index, e)}
                onPaste={index === 0 ? handlePaste : undefined}
                onFocus={() => setFocusedIndex(index)}
                onBlur={() => setFocusedIndex(null)}
                disabled={isLoading}
                className={cn(
                  "relative h-14 w-11 sm:h-[60px] sm:w-12 rounded-xl border-[1.5px] text-center text-xl sm:text-2xl font-bold tabular-nums",
                  "bg-[rgba(var(--wash-rgb),0.02)] outline-none transition-all duration-200",
                  "focus:border-[var(--brand)] focus:ring-2 focus:ring-[rgba(var(--brand-rgb),0.2)] focus:bg-[rgba(var(--brand-rgb),0.03)]",
                  "hover:border-[rgba(var(--wash-rgb),0.2)]",
                  error
                    ? "border-red-500/30 bg-red-500/[0.02]"
                    : digit
                      ? "border-[rgba(var(--brand-rgb),0.3)] text-[var(--text-100)]"
                      : "border-[rgba(var(--wash-rgb),0.08)] text-[var(--text-100)]",
                  isLoading && "opacity-40 cursor-not-allowed"
                )}
                aria-label={`Digit ${index + 1}`}
              />
              {/* Separator after 3rd digit */}
              {index === 2 && (
                <div className="absolute -right-[9px] top-1/2 -translate-y-1/2 w-1.5 h-1.5 rounded-full bg-zinc-700" />
              )}
            </motion.div>
          ))}
        </div>
      </motion.div>
      )}

      {/* Recovery code input */}
      {useRecovery && (
        <motion.div
          initial={{ opacity: 0, y: 12 }}
          animate={{ opacity: 1, y: 0, x: shake ? [0, -8, 8, -4, 4, 0] : 0 }}
          transition={{ duration: 0.35 }}
          className="space-y-2"
        >
          <input
            autoFocus
            type="text"
            value={recoveryCode}
            onChange={(e) => { setRecoveryCode(e.target.value.toUpperCase()); if (error) setError(null); }}
            onKeyDown={(e) => { if (e.key === "Enter" && recoveryCode.trim().length >= 8) handleVerify(recoveryCode.trim()); }}
            placeholder="XXXX-XXXX"
            disabled={isLoading}
            className={cn(
              "w-full h-14 rounded-xl border-[1.5px] text-center text-lg font-mono uppercase tracking-[0.25em]",
              "bg-[rgba(var(--wash-rgb),0.02)] outline-none transition-all duration-200 placeholder:tracking-normal placeholder:text-[var(--text-300)]",
              "focus:border-[var(--brand)] focus:ring-2 focus:ring-[rgba(var(--brand-rgb),0.2)] focus:bg-[rgba(var(--brand-rgb),0.03)]",
              error ? "border-red-500/30 bg-red-500/[0.02] text-[var(--text-100)]" : "border-[rgba(var(--wash-rgb),0.08)] text-[var(--text-100)]"
            )}
            aria-label="Recovery code"
          />
          <p className="text-center text-[12px] text-[var(--text-300)]">Each recovery code works once.</p>
        </motion.div>
      )}

      {/* Verify Button */}
      <motion.div
        initial={{ opacity: 0, y: 8 }}
        animate={{ opacity: 1, y: 0 }}
        transition={{ duration: 0.3, delay: 0.4 }}
      >
        <Button
          onClick={() => handleVerify(useRecovery ? recoveryCode.trim() : code.join(""))}
          className={cn(
            "w-full h-11 font-medium text-[13px] rounded-xl transition-all duration-200",
            (useRecovery ? recoveryCode.trim().length >= 8 : code.join("").length === CODE_LENGTH)
              ? "bg-[var(--brand)] hover:bg-[rgba(var(--wash-rgb),0.9)] text-[var(--brand-ink)] shadow-[0_0_20px_rgba(255,255,255,0.1)]"
              : "bg-[rgba(var(--wash-rgb),0.06)] text-[var(--text-200)] border border-[rgba(var(--wash-rgb),0.08)]"
          )}
          disabled={isLoading || (useRecovery ? recoveryCode.trim().length < 8 : code.join("").length !== CODE_LENGTH)}
        >
          {isLoading ? (
            <IconLoader2 className="mr-2 h-4 w-4 animate-spin" />
          ) : (
            <IconShieldCheck className="mr-2 h-4 w-4" />
          )}
          {isLoading ? "Verifying..." : "Verify & continue"}
        </Button>
      </motion.div>

      {/* Helpful hint: TOTP codes rotate locally, nothing to "resend" */}
      {!useRecovery && (
        <motion.p
          initial={{ opacity: 0 }}
          animate={{ opacity: 1 }}
          transition={{ duration: 0.3, delay: 0.5 }}
          className="text-center text-[12px] text-[var(--text-300)]"
        >
          Your authenticator app generates a new code every 30 seconds. If a code
          fails, wait for the next one and try again.
        </motion.p>
      )}

      {/* Back to login */}
      <motion.div
        initial={{ opacity: 0 }}
        animate={{ opacity: 1 }}
        transition={{ duration: 0.3, delay: 0.6 }}
        className="text-center pt-2"
      >
        <button
          onClick={() => { setUseRecovery((v) => !v); setError(null); setRecoveryCode(""); setCode(Array(CODE_LENGTH).fill("")); }}
          className="mb-3 block w-full text-xs font-medium text-[var(--brand)] hover:text-[rgba(var(--brand-rgb),0.8)] transition-colors"
        >
          {useRecovery ? "Use your authenticator app instead" : "Lost your device? Use a recovery code"}
        </button>
        {/* Last resort when both the authenticator app and the recovery codes are gone. */}
        <button
          onClick={() => router.push("/2fa-recover")}
          className="mb-3 block w-full text-[12px] text-[var(--text-300)] hover:text-[var(--text-200)] transition-colors"
        >
          No app and no codes? Recover via email
        </button>
        <button
          onClick={() => router.push("/login")}
          className="inline-flex items-center gap-1.5 text-xs text-[var(--text-300)] hover:text-[var(--text-200)] transition-colors"
        >
          <IconArrowLeft className="h-3 w-3" />
          Use a different account
        </button>
      </motion.div>
    </motion.div>
  );
}
