"use client";
import { backendUrl } from "@/lib/backend";

import { useState } from "react";
import { useAuth } from "@/lib/auth-context";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { z } from "zod";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { motion } from "framer-motion";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Card, CardContent } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent,
  AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import {
  IconAlertTriangle, IconCheck, IconClock, IconCopy, IconDeviceLaptop,
  IconDeviceMobile, IconEye, IconEyeOff, IconGlobe, IconLock, IconLogout,
  IconLoader2, IconShieldCheck, IconShieldLock,
} from "@tabler/icons-react";
import { QRCodeSVG } from "qrcode.react";
import { cn } from "@/lib/utils";
import { PASSWORD_RULE_MESSAGE, passwordMeetsRules } from "@/lib/password-rules";
import { SettingRow, SettingDivider, SettingFooter } from "@/components/settings/setting-row";
import { useDateFormat } from "@/lib/hooks/use-date-format";

// Match backend snake_case fields from /api/security/sessions.
interface Session {
  id: string;
  device_name: string;
  device_type: string;
  browser: string;
  os: string;
  ip_address: string;
  country: string;
  city: string;
  is_current: boolean;
  last_active: string;
  created_at: string;
}

interface LoginActivity {
  id: string;
  action: string;
  device: string;
  location: string;
  ip: string;
  timestamp: string;
  success: boolean;
}

// Form schema

const passwordSchema = z
  .object({
    currentPassword: z.string().min(1, "Current password is required"),
    // Same rule the server enforces (auth.ValidatePassword), so the form does
    // not accept passwords the server will refuse.
    newPassword: z.string().refine(passwordMeetsRules, PASSWORD_RULE_MESSAGE),
    confirmPassword: z.string(),
  })
  .refine((data) => data.newPassword === data.confirmPassword, {
    message: "Passwords don't match",
    path: ["confirmPassword"],
  });

type PasswordFormData = z.infer<typeof passwordSchema>;

const isMobileDevice = (d?: string) =>
  /(iphone|ipad|android|mobile)/i.test(d ?? "");

// Session and security-activity timestamps are rendered via useDateFormat so they
// land in the zone the account holder chose. This mattered more here than
// anywhere: "was this login me?" is impossible to answer if the time is shown in
// someone else's zone.

// Password field with eye toggle. Pulled out so the three fields stay compact.
function PasswordField({
  id, label, error, register, autoComplete, suppressAutofill,
}: {
  id: string;
  label: string;
  error?: string;
  register: ReturnType<typeof useForm<PasswordFormData>>["register"];
  autoComplete?: string;
  /** Block the browser from pre-filling this field on page load. See below. */
  suppressAutofill?: boolean;
}) {
  const [show, setShow] = useState(false);

  // Why readOnly, and not just autoComplete
  //
  // `autoComplete="off"` does not work on a password input. Chrome and Firefox
  // both ignore it: sites abused it to block password managers, so
  // the browsers stopped honouring it. The data-* attributes below only opt out
  // 1Password and LastPass; they do nothing to the browser's own manager. That is
  // why the previous attempt still came up pre-filled.
  //
  // Browsers do not autofill a readonly input, and autofill happens on page load.
  // So the field starts readonly and becomes editable the moment it is focused:
  // by which point the autofill pass has already been and gone. Focus still works
  // for both mouse and keyboard, and a readonly input is still announced to screen
  // readers, so nothing is lost.
  //
  // autoComplete is additionally set to "new-password" rather than "off" on the
  // suppressed field: browsers read that as "not a login field", which stops saved
  // credentials being offered. Semantically odd on a field labelled "current
  // password", but it is the only value Chrome respects here.
  const [locked, setLocked] = useState(Boolean(suppressAutofill));
  const field = register(id as keyof PasswordFormData);

  return (
    <div className="space-y-1.5">
      <Label htmlFor={id} className="text-xs">{label}</Label>
      <div className="relative">
        <Input
          id={id}
          type={show ? "text" : "password"}
          autoComplete={autoComplete}
          readOnly={locked}
          {...(suppressAutofill
            ? { "data-1p-ignore": true, "data-lpignore": "true", "data-form-type": "other" }
            : {})}
          {...field}
          // Composed with the form's own handler rather than replacing it: register()
          // returns onBlur (and ref/onChange), and dropping any of them would detach
          // the field from validation.
          onFocus={() => { if (locked) setLocked(false); }}
          className="h-9 text-sm pr-9 bg-[var(--bg-base)]"
        />
        <button
          type="button"
          onClick={() => setShow((v) => !v)}
          className="absolute right-2 top-1/2 -translate-y-1/2 p-1 text-[var(--text-300)] hover:text-[var(--text-100)] transition-colors"
          aria-label={show ? "Hide password" : "Show password"}
          aria-pressed={show}
        >
          {show ? <IconEyeOff className="h-3.5 w-3.5" /> : <IconEye className="h-3.5 w-3.5" />}
        </button>
      </div>
      {error && <p className="text-[12px] text-destructive">{error}</p>}
    </div>
  );
}

export default function SecuritySettingsPage() {
  const queryClient = useQueryClient();
  const fmt = useDateFormat();

  // Modals
  const [setupOpen, setSetupOpen] = useState(false);
  const [disableOpen, setDisableOpen] = useState(false);
  const [revokeOpen, setRevokeOpen] = useState(false);
  const [selectedSession, setSelectedSession] = useState<Session | null>(null);

  // 2FA setup state
  const [totpQr, setTotpQr] = useState<string | null>(null);
  const [totpSecret, setTotpSecret] = useState<string | null>(null);
  const [backupCodes, setBackupCodes] = useState<string[]>([]);
  const [copiedCodes, setCopiedCodes] = useState(false);
  const [enableCode, setEnableCode] = useState("");
  const [disableCode, setDisableCode] = useState("");

  // Whether this account has a password at all. Google sign-ups do not, and
  // cannot add one.
  const { user } = useAuth();
  const hasPassword = user?.hasPassword !== false;

  // Sessions query. It also carries the 2FA flag, so when it fails both the
  // 2FA status and the session list show as unknown rather than "Disabled" or
  // "No active sessions".
  const {
    data: sessionsData, isLoading, isError: sessionsError, refetch: refetchSessions, isFetching: sessionsFetching,
  } = useQuery({
    queryKey: ["security-sessions"],
    queryFn: async () => {
      const res = await fetch(backendUrl("/api/security/sessions"), { credentials: "include" });
      if (!res.ok) throw new Error("Failed to fetch sessions");
      return res.json() as Promise<{
        sessions: Session[];
        two_factor_enabled: boolean;
        login_activity?: LoginActivity[];
      }>;
    },
  });

  const sessions = sessionsData?.sessions ?? [];
  const twoFactorEnabled = sessionsData?.two_factor_enabled ?? false;
  const loginActivity = sessionsData?.login_activity ?? [];

  // Password form
  const {
    register, handleSubmit, reset, formState: { errors, isDirty },
  } = useForm<PasswordFormData>({
    resolver: zodResolver(passwordSchema),
    defaultValues: { currentPassword: "", newPassword: "", confirmPassword: "" },
  });

  const changePasswordMutation = useMutation({
    mutationFn: async (data: PasswordFormData) => {
      const res = await fetch(backendUrl("/api/security/password"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
        body: JSON.stringify(data),
      });
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new Error(body.error || "Failed to change password");
      }
      return res.json();
    },
    onSuccess: () => {
      toast.success("Password updated");
      reset();
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const setupMutation = useMutation({
    mutationFn: async () => {
      const res = await fetch(backendUrl("/api/security/2fa/setup"), { method: "POST", credentials: "include" });
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new Error(body.error || "Couldn't start two-factor setup.");
      }
      return res.json() as Promise<{ qr_code_uri: string; secret: string; recovery_codes: string[] }>;
    },
    onSuccess: (data) => {
      setTotpQr(data.qr_code_uri);
      setTotpSecret(data.secret);
      setBackupCodes(data.recovery_codes);
    },
    // No toast: the setup dialog is open while this runs and shows the error
    // with a "Try again" button in place of the spinner.
  });

  const enable2FAMutation = useMutation({
    mutationFn: async (code: string) => {
      const res = await fetch(backendUrl("/api/security/2fa/enable"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
        body: JSON.stringify({ code, secret: totpSecret, recovery_codes: backupCodes }),
      });
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new Error(body.error || "Invalid code");
      }
      return res.json();
    },
    onSuccess: () => {
      toast.success("Two-factor authentication enabled");
      setSetupOpen(false);
      setTotpQr(null); setTotpSecret(null); setBackupCodes([]); setEnableCode("");
      queryClient.invalidateQueries({ queryKey: ["security-sessions"] });
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const disable2FAMutation = useMutation({
    mutationFn: async (code: string) => {
      const res = await fetch(backendUrl("/api/security/2fa/disable"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
        body: JSON.stringify({ code }),
      });
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new Error(body.error || "Invalid code");
      }
      return res.json();
    },
    onSuccess: () => {
      toast.success("Two-factor authentication disabled");
      setDisableOpen(false);
      setDisableCode("");
      queryClient.invalidateQueries({ queryKey: ["security-sessions"] });
    },
    onError: (err: Error) => toast.error(err.message),
  });

  const revokeMutation = useMutation({
    mutationFn: async (sessionId: string) => {
      const res = await fetch(backendUrl("/api/security/sessions/revoke"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
        body: JSON.stringify({ session_id: sessionId }),
      });
      if (!res.ok) throw new Error("Failed to revoke session");
      return sessionId;
    },
    onSuccess: () => {
      toast.success("Session revoked");
      setRevokeOpen(false);
      setSelectedSession(null);
      queryClient.invalidateQueries({ queryKey: ["security-sessions"] });
    },
    onError: () => toast.error("Failed to revoke session"),
  });

  const openSetup = () => { setSetupOpen(true); setupMutation.mutate(); };
  const closeSetup = () => {
    setSetupOpen(false);
    setTotpQr(null); setTotpSecret(null); setBackupCodes([]); setEnableCode("");
  };
  const copyBackupCodes = async () => {
    // Awaited so "Copied" only shows when the codes really are on the clipboard.
    try {
      await navigator.clipboard.writeText(backupCodes.join("\n"));
      setCopiedCodes(true);
      setTimeout(() => setCopiedCodes(false), 1800);
    } catch {
      toast.error("Couldn't copy to clipboard");
    }
  };

  if (isLoading) {
    return (
      <div className="space-y-5">
        <Skeleton className="h-8 w-40" />
        <Skeleton className="h-64 w-full rounded-xl" />
        <Skeleton className="h-24 w-full rounded-xl" />
        <Skeleton className="h-48 w-full rounded-xl" />
      </div>
    );
  }

  return (
    <motion.div
      initial={{ opacity: 0, y: 4 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.2 }}
      className="space-y-5"
    >
      {/* Header */}
      <header>
        <h2 className="hidden md:block text-2xl font-bold tracking-tight text-[var(--text-100)]">Security</h2>
        <p className="hidden md:block text-sm text-[var(--text-300)] mt-1">
          Password, two-factor authentication, and active sessions for your account.
        </p>
      </header>

      {/* Password card
          Two states, chosen by whether the account actually has a password.

          Accounts created through Google sign-in have no password_hash, and by
          product decision never get one: Google is how they sign in. So they see no
          password form and no way to add a password; the backend refuses one too
          (no reset link is sent for them, and the reset itself is refused). The card
          stays, saying so, rather than disappearing and leaving the page silent about
          how this account signs in. */}
      <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
        {!hasPassword ? (
          <CardContent className="p-5">
            <div className="flex items-start gap-3">
              <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                <IconLock className="h-4 w-4" />
              </div>
              <div className="flex-1 min-w-0">
                <h3 className="text-sm font-semibold text-[var(--text-100)]">Password</h3>
                <p className="text-xs text-[var(--text-300)] mt-0.5">
                  You sign in with Google, so this account has no password. Your Google
                  account keeps your sign-in secure.
                </p>
              </div>
            </div>
          </CardContent>
        ) : (
        <form onSubmit={handleSubmit((data) => changePasswordMutation.mutate(data))}>
          <CardContent className="p-5 space-y-5">
            <div className="flex items-start gap-3 -mt-1">
              <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                <IconLock className="h-4 w-4" />
              </div>
              <div className="flex-1 min-w-0">
                <h3 className="text-sm font-semibold text-[var(--text-100)]">Password</h3>
                <p className="text-xs text-[var(--text-300)] mt-0.5">
                  {PASSWORD_RULE_MESSAGE}.
                </p>
              </div>
            </div>

            <SettingDivider />

            <div className="grid gap-3 sm:max-w-md">
              {/* "off", not "current-password". This field is a re-authentication step: it proves
                  the person at the keyboard knows the existing password. With
                  autoComplete="current-password" the browser pre-fills it, so anyone who finds an
                  unlocked browser could change the password without knowing the old one.

                  The other two fields keep "new-password", which lets a manager offer a generated
                  password and stops it filling the old one. */}
              <PasswordField
                id="currentPassword"
                label="Current password"
                register={register}
                error={errors.currentPassword?.message}
                // "new-password", not "off": browsers ignore "off" on password
                // inputs. Paired with suppressAutofill, which holds the field
                // readonly until focus so the page-load autofill pass skips it.
                autoComplete="new-password"
                suppressAutofill
              />
              <PasswordField
                id="newPassword"
                label="New password"
                register={register}
                error={errors.newPassword?.message}
                autoComplete="new-password"
              />
              <PasswordField
                id="confirmPassword"
                label="Confirm new password"
                register={register}
                error={errors.confirmPassword?.message}
                autoComplete="new-password"
              />
            </div>
          </CardContent>

          {isDirty && (
            <SettingFooter>
              <Button
                type="button"
                size="sm"
                variant="ghost"
                className="h-8 text-xs"
                onClick={() => reset()}
                disabled={changePasswordMutation.isPending}
              >
                Discard
              </Button>
              <Button
                type="submit"
                size="sm"
                className="h-8 text-xs gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]"
                disabled={changePasswordMutation.isPending}
              >
                {changePasswordMutation.isPending
                  ? <IconLoader2 className="h-3.5 w-3.5 animate-spin" />
                  : <IconCheck className="h-3.5 w-3.5" />}
                Update password
              </Button>
            </SettingFooter>
          )}
        </form>
        )}
      </Card>

      {/* Two-factor card */}
      <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
        <CardContent className="p-5">
          <SettingRow
            title="Two-factor authentication"
            description="Add a one-time code from an authenticator app to your sign-in. Strongly recommended."
          >
            <div className="flex items-center justify-end gap-2">
              <Badge
                variant="outline"
                className={cn(
                  "text-[11px] gap-1",
                  twoFactorEnabled && !sessionsError
                    ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-500"
                    : "border-[var(--border-subtle)] text-[var(--text-300)]"
                )}
              >
                {sessionsError
                  ? <><IconAlertTriangle className="h-2.5 w-2.5" /> Status unavailable</>
                  : twoFactorEnabled
                    ? <><IconShieldCheck className="h-2.5 w-2.5" /> Enabled</>
                    : <><IconShieldLock className="h-2.5 w-2.5" /> Disabled</>}
              </Badge>
              {/* Unknown status: offering Enable or Disable would be a guess. */}
              {sessionsError ? null : twoFactorEnabled ? (
                <Button
                  size="sm"
                  variant="outline"
                  className="h-8 text-xs border-destructive/40 text-destructive hover:bg-destructive/10 hover:text-destructive"
                  onClick={() => setDisableOpen(true)}
                >
                  Disable
                </Button>
              ) : (
                <Button
                  size="sm"
                  className="h-8 text-xs gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]"
                  onClick={openSetup}
                >
                  <IconShieldLock className="h-3.5 w-3.5" /> Enable
                </Button>
              )}
            </div>
          </SettingRow>
        </CardContent>
      </Card>

      {/* Active Sessions card */}
      <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
        <CardContent className="p-5 space-y-4">
          <div className="flex items-start gap-3 -mt-1">
            <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
              <IconDeviceLaptop className="h-4 w-4" />
            </div>
            <div className="flex-1 min-w-0">
              <h3 className="text-sm font-semibold text-[var(--text-100)]">Active sessions</h3>
              <p className="text-xs text-[var(--text-300)] mt-0.5">
                Devices currently signed in to your account.
              </p>
            </div>
          </div>

          {sessionsError ? (
            <div role="alert" className="flex flex-col items-center gap-2 py-4 text-center">
              <p className="text-xs text-[var(--text-300)]">Couldn&apos;t load sessions.</p>
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-8 text-xs gap-1.5"
                onClick={() => refetchSessions()}
                disabled={sessionsFetching}
              >
                {sessionsFetching && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
                Retry
              </Button>
            </div>
          ) : sessions.length === 0 ? (
            <p className="text-xs text-[var(--text-300)] py-4 text-center">No active sessions.</p>
          ) : (
            <div className="space-y-1.5">
              {sessions.map((s, i) => {
                const mobile = isMobileDevice(s.device_type || s.device_name);
                const location = [s.city, s.country].filter(Boolean).join(", ") || s.ip_address || "Unknown";
                return (
                  <motion.div
                    key={s.id}
                    initial={{ opacity: 0, y: 3 }}
                    animate={{ opacity: 1, y: 0 }}
                    transition={{ duration: 0.18, delay: 0.03 * i }}
                    className="flex items-center justify-between gap-3 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-base)] px-3 py-2.5 hover:border-[rgba(var(--text-400-rgb),0.4)] transition-colors"
                  >
                    <div className="flex items-center gap-3 min-w-0">
                      <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-md bg-[var(--bg-overlay)] text-[var(--text-200)]">
                        {mobile ? <IconDeviceMobile className="h-4 w-4" /> : <IconDeviceLaptop className="h-4 w-4" />}
                      </div>
                      <div className="min-w-0">
                        <div className="flex items-center gap-1.5">
                          <p className="text-sm font-medium text-[var(--text-100)] truncate">
                            {s.device_name || s.os || "Unknown device"}
                          </p>
                          {s.is_current && (
                            <Badge variant="secondary" className="text-[11px] h-4 px-1.5">Current</Badge>
                          )}
                        </div>
                        <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[12px] text-[var(--text-300)] mt-0.5">
                          <span>{s.browser || "Unknown browser"}</span>
                          <span className="flex items-center gap-1"><IconGlobe className="h-2.5 w-2.5" /> {location}</span>
                          <span className="flex items-center gap-1"><IconClock className="h-2.5 w-2.5" /> {fmt.dateTime(s.last_active)}</span>
                        </div>
                      </div>
                    </div>
                    {!s.is_current && (
                      <Button
                        variant="ghost"
                        size="sm"
                        className="h-8 text-xs text-destructive hover:bg-destructive/10 hover:text-destructive shrink-0"
                        onClick={() => { setSelectedSession(s); setRevokeOpen(true); }}
                      >
                        <IconLogout className="h-3.5 w-3.5 mr-1" />
                        Revoke
                      </Button>
                    )}
                  </motion.div>
                );
              })}
            </div>
          )}
        </CardContent>
      </Card>

      {/* Login Activity (only if backend returns it) */}
      {loginActivity.length > 0 && (
        <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
          <CardContent className="p-5 space-y-3">
            <div className="flex items-start gap-3 -mt-1">
              <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                <IconClock className="h-4 w-4" />
              </div>
              <div className="flex-1 min-w-0">
                <h3 className="text-sm font-semibold text-[var(--text-100)]">Recent activity</h3>
                <p className="text-xs text-[var(--text-300)] mt-0.5">Login attempts and security events.</p>
              </div>
            </div>
            <div className="divide-y divide-[var(--border-subtle)]">
              {loginActivity.map((a) => (
                <div key={a.id} className="flex items-center justify-between gap-3 py-2.5">
                  <div className="flex items-center gap-2.5 min-w-0">
                    <span
                      className={cn(
                        "h-1.5 w-1.5 rounded-full shrink-0",
                        a.success ? "bg-emerald-500" : "bg-destructive"
                      )}
                      aria-hidden
                    />
                    <div className="min-w-0">
                      <p className="text-sm text-[var(--text-100)] truncate">{a.action}</p>
                      <p className="text-[12px] text-[var(--text-300)] truncate">
                        {a.device} · {a.location}
                      </p>
                    </div>
                  </div>
                  <p className="text-[12px] text-[var(--text-300)] shrink-0">{fmt.dateTime(a.timestamp)}</p>
                </div>
              ))}
            </div>
          </CardContent>
        </Card>
      )}

      {/* 2FA Setup Dialog */}
      <Dialog open={setupOpen} onOpenChange={(o) => { if (!o) closeSetup(); }}>
        {/* An outside click must not close this: closing discards the secret
            the user may already have scanned. Cancel, Escape and X still close. */}
        <DialogContent
          className="sm:max-w-md max-h-[90vh] overflow-y-auto"
          onInteractOutside={(e) => e.preventDefault()}
        >
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <IconShieldLock className="h-4 w-4 text-[var(--brand)]" />
              Set up two-factor authentication
            </DialogTitle>
            <DialogDescription>
              Scan the QR code with your authenticator app, then enter the 6-digit code below.
            </DialogDescription>
          </DialogHeader>

          {setupMutation.isError ? (
            <div role="alert" className="flex flex-col items-center gap-3 py-8 text-center">
              <p className="text-sm text-[var(--text-200)]">{setupMutation.error?.message}</p>
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-8 text-xs"
                onClick={() => setupMutation.mutate()}
              >
                Try again
              </Button>
            </div>
          ) : setupMutation.isPending || !totpQr ? (
            <div className="flex items-center justify-center py-10">
              <IconLoader2 className="h-6 w-6 animate-spin text-[var(--text-300)]" />
            </div>
          ) : (
            <div className="space-y-4">
              <div className="flex justify-center rounded-lg bg-[var(--brand)] p-4">
                <QRCodeSVG value={totpQr} size={176} level="M" includeMargin={false} />
              </div>

              <div className="space-y-1.5">
                <p className="text-[12px] text-[var(--text-300)]">Can&apos;t scan? Enter this key manually:</p>
                <code className="block text-center font-mono text-xs rounded-md border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-2 py-1.5 break-all">
                  {totpSecret}
                </code>
              </div>

              <div className="space-y-2 rounded-md border border-amber-500/30 bg-amber-500/5 p-3">
                <div className="flex items-center justify-between gap-2">
                  <p className="text-xs font-medium text-[var(--text-100)] flex items-center gap-1.5">
                    <IconAlertTriangle className="h-3.5 w-3.5 text-amber-500" />
                    Backup codes
                  </p>
                  <Button type="button" size="sm" variant="ghost" className="h-7 text-[12px] gap-1" onClick={copyBackupCodes}>
                    {copiedCodes
                      ? <><IconCheck className="h-3 w-3" /> Copied</>
                      : <><IconCopy className="h-3 w-3" /> Copy all</>}
                  </Button>
                </div>
                <p className="text-[11px] text-[var(--text-300)] leading-snug">
                  Save these in a secure place. Each can be used once if you lose your authenticator.
                </p>
                <div className="grid grid-cols-2 gap-1 font-mono text-[12px] text-[var(--text-200)]">
                  {backupCodes.map((c) => (
                    <span key={c} className="rounded bg-[var(--bg-base)] px-1.5 py-1 tracking-wider text-center">{c}</span>
                  ))}
                </div>
              </div>

              <div className="space-y-1.5">
                <Label htmlFor="enable-code" className="text-xs">Authenticator code</Label>
                <Input
                  id="enable-code"
                  inputMode="numeric"
                  pattern="[0-9]{6}"
                  maxLength={6}
                  placeholder="000000"
                  value={enableCode}
                  onChange={(e) => setEnableCode(e.target.value.replace(/\D/g, ""))}
                  className="h-9 text-center font-mono text-base tracking-[0.4em] bg-[var(--bg-base)]"
                  autoFocus
                />
              </div>
            </div>
          )}

          <DialogFooter>
            <Button variant="ghost" size="sm" className="h-8 text-xs" onClick={closeSetup}>
              Cancel
            </Button>
            <Button
              size="sm"
              className="h-8 text-xs gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]"
              disabled={enableCode.length !== 6 || enable2FAMutation.isPending || !totpQr}
              onClick={() => enable2FAMutation.mutate(enableCode)}
            >
              {enable2FAMutation.isPending
                ? <><IconLoader2 className="h-3.5 w-3.5 animate-spin" /> Verifying…</>
                : <><IconCheck className="h-3.5 w-3.5" /> Verify & enable</>}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Disable 2FA Dialog */}
      <Dialog open={disableOpen} onOpenChange={(o) => { setDisableOpen(o); if (!o) setDisableCode(""); }}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <IconAlertTriangle className="h-4 w-4 text-destructive" />
              Disable two-factor authentication
            </DialogTitle>
            <DialogDescription>
              {/* Google sign-in also asks for the code while 2FA is on, so the
                  "password" wording only fits accounts that have one. */}
              {hasPassword
                ? "After this, signing in asks only for your password."
                : "After this, signing in no longer asks for a code."}{" "}
              Enter a current 6-digit code from your authenticator app to confirm.
            </DialogDescription>
          </DialogHeader>

          <form
            onSubmit={(e) => {
              e.preventDefault();
              if (disableCode.length === 6) disable2FAMutation.mutate(disableCode);
            }}
            className="space-y-3"
          >
            <div className="space-y-1.5">
              <Label htmlFor="disable-code" className="text-xs">Authenticator code</Label>
              <Input
                id="disable-code"
                name="code"
                inputMode="numeric"
                pattern="[0-9]{6}"
                maxLength={6}
                placeholder="000000"
                value={disableCode}
                onChange={(e) => setDisableCode(e.target.value.replace(/\D/g, ""))}
                className="h-9 text-center font-mono text-base tracking-[0.4em] bg-[var(--bg-base)]"
                autoFocus
                required
              />
            </div>

            <DialogFooter>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="h-8 text-xs"
                onClick={() => { setDisableOpen(false); setDisableCode(""); }}
              >
                Cancel
              </Button>
              <Button
                type="submit"
                size="sm"
                variant="destructive"
                className="h-8 text-xs gap-1.5"
                disabled={disableCode.length !== 6 || disable2FAMutation.isPending}
              >
                {disable2FAMutation.isPending
                  ? <><IconLoader2 className="h-3.5 w-3.5 animate-spin" /> Disabling…</>
                  : <>Disable 2FA</>}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Revoke Session AlertDialog */}
      <AlertDialog open={revokeOpen} onOpenChange={setRevokeOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Revoke this session?</AlertDialogTitle>
            <AlertDialogDescription>
              The device{" "}
              <span className="font-medium text-[var(--text-100)]">
                {selectedSession?.device_name || selectedSession?.os || "this session"}
              </span>{" "}
              will be signed out immediately.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel className="h-8 text-xs">Cancel</AlertDialogCancel>
            <AlertDialogAction
              className="h-8 text-xs bg-destructive text-destructive-foreground hover:bg-destructive/90"
              onClick={(e) => {
                e.preventDefault();
                if (selectedSession) revokeMutation.mutate(selectedSession.id);
              }}
              disabled={revokeMutation.isPending}
            >
              {revokeMutation.isPending && <IconLoader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" />}
              Revoke
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </motion.div>
  );
}
