"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { toast } from "sonner";
import { motion } from "framer-motion";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Card, CardContent } from "@/components/ui/card";
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import {
  Select, SelectContent, SelectItem, SelectTrigger, SelectValue,
} from "@/components/ui/select";
import {
  AlertDialog, AlertDialogCancel, AlertDialogContent,
  AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import {
  IconAlertTriangle, IconCamera, IconCheck, IconLoader2, IconMail, IconX,
} from "@tabler/icons-react";
import { cn } from "@/lib/utils";
import { useAuth } from "@/lib/auth-context";
import { api } from "@/lib/api";
import { SettingRow, SettingDivider, SettingFooter } from "@/components/settings/setting-row";
import { TIMEZONE_AUTO, TIMEZONE_OPTIONS, resolveTimeZone, timeZoneOffsetLabel } from "@/lib/datetime";

// There is no language picker: the interface is English only, and a control that
// invites a choice and then ignores it is worse than none. Translating means
// roughly 1,900 strings across 136 files, plus 14 email templates and the PDF
// reports, so the picker comes back when a second language ships.
const MAX_AVATAR_BYTES = 2 * 1024 * 1024;

export default function ProfileSettingsPage() {
  const { user, refetch } = useAuth();
  const initialName = user?.name ?? "";
  const initialAvatar = user?.picture ?? null;

  // Profile state
  const [name, setName] = useState(initialName);
  const [avatarFile, setAvatarFile] = useState<File | null>(null);
  const [avatarPreview, setAvatarPreview] = useState<string | null>(initialAvatar);
  const avatarInputRef = useRef<HTMLInputElement>(null);

  // Timezone is stored on the user, not in localStorage, so the choice follows
  // them between browsers and is available to server-rendered output later. ""
  // means "follow the browser" rather than a fixed default such as
  // America/New_York, which would tell every user outside the US that their
  // times were Eastern.
  const [timezone, setTimezone] = useState<string>(user?.timezone ?? "");
  // The saved zone is state, not a ref: the Save/Discard footer is derived from
  // it, and updating a ref after a save never re-rendered, so the footer stayed
  // up and Discard did nothing.
  const [savedTz, setSavedTz] = useState<string>(user?.timezone ?? "");

  // Delete account flow: email-verified two-step confirmation
  const [showDeleteDialog, setShowDeleteDialog] = useState(false);
  const [deleteCode, setDeleteCode] = useState("");
  const [codeSent, setCodeSent] = useState(false);

  // Keep local state in sync if `user` finishes loading after first render.
  useEffect(() => {
    if (user?.name && name === "") setName(user.name);
    if (user?.picture && !avatarPreview) setAvatarPreview(user.picture);
    // Only adopt the saved zone while the field is untouched, so a profile
    // refetch mid-edit cannot discard a selection the user has made.
    if (user && timezone === savedTz) {
      const saved = user.timezone ?? "";
      if (saved !== timezone) {
        setTimezone(saved);
        setSavedTz(saved);
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [user]);

  const profileDirty = useMemo(
    () => name.trim() !== initialName.trim() || avatarFile !== null,
    [name, avatarFile, initialName]
  );
  const prefsDirty = useMemo(() => timezone !== savedTz, [timezone, savedTz]);

  // Preview the pending selection rather than the saved one, so the effect of a
  // change is visible before committing it.
  const effectiveZone = resolveTimeZone(timezone);
  const nowLabel = useMemo(
    () => new Intl.DateTimeFormat("en-GB", {
      hour: "2-digit", minute: "2-digit", hour12: false, timeZone: effectiveZone,
    }).format(new Date()),
    [effectiveZone]
  );

  const updateProfileMutation = useMutation({
    mutationFn: async () => {
      const formData = new FormData();
      if (name.trim() && name.trim() !== initialName.trim()) formData.append("name", name.trim());
      if (avatarFile) formData.append("avatar", avatarFile);
      return api.users.updateProfile(formData);
    },
    onSuccess: async () => {
      await refetch();
      setAvatarFile(null);
      toast.success("Profile updated");
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : "Failed to update profile"),
  });

  const sendDeleteCodeMutation = useMutation({
    mutationFn: async () => api.users.requestDeletionCode(),
    onSuccess: () => {
      setCodeSent(true);
      toast.success(`Verification code sent to ${user?.email || "your email"}`);
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : "Failed to send verification code"),
  });

  const deleteAccountMutation = useMutation({
    mutationFn: async (code: string) => api.users.deleteAccount(code),
    onSuccess: () => {
      toast.success("Account deleted");
      window.location.href = "/login";
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : "Failed to delete account"),
  });

  const handleAvatarChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (!file) return;
    if (file.size > MAX_AVATAR_BYTES) {
      toast.error("Image too large: max 2 MB");
      return;
    }
    setAvatarFile(file);
    const reader = new FileReader();
    reader.onloadend = () => setAvatarPreview(reader.result as string);
    reader.readAsDataURL(file);
  };

  const handleProfileReset = () => {
    setName(initialName);
    setAvatarFile(null);
    setAvatarPreview(initialAvatar);
    if (avatarInputRef.current) avatarInputRef.current.value = "";
  };

  const savePrefsMutation = useMutation({
    // The zone is passed in rather than read from the closure, so the baseline
    // set on success is the value that was sent.
    mutationFn: (tz: string) => api.users.update({ timezone: tz }),
    onSuccess: async (_data, tz) => {
      setSavedTz(tz);
      // Refetch so every other screen picks up the new zone immediately:
      // useDateFormat reads it from the auth profile.
      await refetch();
      toast.success("Preferences saved");
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : "Could not save preferences"),
  });

  const handlePrefsSave = () => savePrefsMutation.mutate(timezone);

  const handleDeleteAccount = () => {
    const code = deleteCode.trim();
    if (code.length < 8) {
      toast.error("Enter the 8-character code from your email");
      return;
    }
    deleteAccountMutation.mutate(code);
  };

  const initial = (user?.name?.trim()?.charAt(0) || user?.email?.charAt(0) || "U").toUpperCase();

  return (
    <motion.div
      initial={{ opacity: 0, y: 4 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.2 }}
      className="space-y-5"
    >
      {/* Header */}
      <header>
        <h2 className="hidden md:block text-2xl font-bold tracking-tight text-[var(--text-100)]">Profile</h2>
        <p className="hidden md:block text-sm text-[var(--text-300)] mt-1">
          Manage your personal account details and display preferences.
        </p>
      </header>

      {/* Account card (avatar + name + email) */}
      <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
        <CardContent className="p-5 space-y-5">
          <SettingRow
            title="Avatar"
            description="PNG or JPG up to 2 MB. Square images look best."
          >
            <div className="flex items-center gap-3">
              <button
                type="button"
                onClick={() => avatarInputRef.current?.click()}
                className="group relative"
                aria-label="Change avatar"
              >
                <Avatar className="h-14 w-14 ring-1 ring-[var(--border-subtle)] transition-shadow group-hover:ring-[rgba(var(--brand-rgb),0.4)]">
                  <AvatarImage src={avatarPreview || undefined} />
                  <AvatarFallback className="bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)] text-base font-semibold">
                    {initial}
                  </AvatarFallback>
                </Avatar>
                <span className="absolute inset-0 flex items-center justify-center rounded-full bg-black/40 opacity-0 transition-opacity group-hover:opacity-100">
                  <IconCamera className="h-5 w-5 text-[var(--text-100)]" />
                </span>
              </button>
              <input
                ref={avatarInputRef}
                type="file"
                accept="image/png,image/jpeg"
                className="hidden"
                onChange={handleAvatarChange}
              />
              <div className="space-y-1">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="h-8 text-xs"
                  onClick={() => avatarInputRef.current?.click()}
                >
                  Upload new
                </Button>
                {avatarFile && (
                  <p className="text-[12px] text-[var(--text-300)]">
                    Pending: <span className="font-mono">{avatarFile.name}</span>
                  </p>
                )}
              </div>
            </div>
          </SettingRow>

          <div className="border-t border-[var(--border-subtle)]" />

          <SettingRow
            title="Name"
            description="Shown next to your activity and on shared dashboards."
            htmlFor="profile-name"
          >
            <Input
              id="profile-name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="Your full name"
              maxLength={32}
              className="h-9 text-sm bg-[var(--bg-base)]"
            />
          </SettingRow>

          <div className="border-t border-[var(--border-subtle)]" />

          <SettingRow
            title="Email"
            description="Used to sign in and receive notifications."
            htmlFor="profile-email"
          >
            <div className="relative">
              <IconMail className="absolute left-2.5 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--text-300)] pointer-events-none" />
              <Input
                id="profile-email"
                type="email"
                value={user?.email ?? ""}
                disabled
                className="h-9 text-sm pl-9 bg-[var(--bg-overlay)] text-[var(--text-200)]"
              />
            </div>
          </SettingRow>
        </CardContent>

        {/* Footer save bar, only shown when something is dirty. Keeps the
            card from feeling empty in steady state. */}
        {profileDirty && (
          <div className="flex items-center justify-end gap-2 border-t border-[var(--border-subtle)] bg-[rgba(var(--bg-overlay-rgb),0.4)] px-5 py-3">
            <Button
              size="sm"
              variant="ghost"
              className="h-8 text-xs"
              onClick={handleProfileReset}
              disabled={updateProfileMutation.isPending}
            >
              Discard
            </Button>
            <Button
              size="sm"
              className="h-8 text-xs gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]"
              onClick={() => updateProfileMutation.mutate()}
              disabled={updateProfileMutation.isPending}
            >
              {updateProfileMutation.isPending
                ? <IconLoader2 className="h-3.5 w-3.5 animate-spin" />
                : <IconCheck className="h-3.5 w-3.5" />}
              Save changes
            </Button>
          </div>
        )}
      </Card>

      {/* Preferences card */}
      <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
        <CardContent className="p-5 space-y-5">
          <SettingRow
            title="Timezone"
            description="Used when rendering charts and timestamps."
            htmlFor="profile-tz"
          >
            <div className="space-y-1.5">
              {/* The stored value for "automatic" is "", but Radix rejects an
                  empty SelectItem value, so TIMEZONE_AUTO stands in for it here
                  and is mapped back on the way out. */}
              <Select
                value={timezone || TIMEZONE_AUTO}
                onValueChange={(v) => setTimezone(v === TIMEZONE_AUTO ? "" : v)}
              >
                <SelectTrigger id="profile-tz" className="h-9 text-sm bg-[var(--bg-base)]">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {TIMEZONE_OPTIONS.map((tz) => (
                    <SelectItem key={tz.value} value={tz.value} className="text-sm">
                      {tz.label}
                      {tz.value === TIMEZONE_AUTO ? "" : ` · ${timeZoneOffsetLabel(tz.value)}`}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              {/* Show the resolved zone, so "Automatic" is not a mystery and a
                  saved zone can be confirmed at a glance. */}
              <p className="text-[12px] text-[var(--text-300)]">
                Times shown in <span className="font-mono">{effectiveZone}</span>
                {" · now "}
                <span className="font-mono">{nowLabel}</span>
              </p>
            </div>
          </SettingRow>
        </CardContent>

        {prefsDirty && (
          <div className="flex items-center justify-end gap-2 border-t border-[var(--border-subtle)] bg-[rgba(var(--bg-overlay-rgb),0.4)] px-5 py-3">
            <Button
              size="sm"
              variant="ghost"
              className="h-8 text-xs"
              onClick={() => setTimezone(savedTz)}
              disabled={savePrefsMutation.isPending}
            >
              Discard
            </Button>
            <Button
              size="sm"
              className="h-8 text-xs gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]"
              onClick={handlePrefsSave}
              disabled={savePrefsMutation.isPending}
            >
              {savePrefsMutation.isPending
                ? <IconLoader2 className="h-3.5 w-3.5 animate-spin" />
                : <IconCheck className="h-3.5 w-3.5" />}
              Save preferences
            </Button>
          </div>
        )}
      </Card>

      {/* Danger zone (compact) */}
      <Card className="border-destructive/30 bg-destructive/[0.03]">
        <CardContent className="flex flex-col gap-3 p-5 sm:flex-row sm:items-center sm:justify-between">
          <div className="flex items-start gap-3 min-w-0">
            <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-destructive/10 text-destructive">
              <IconAlertTriangle className="h-4 w-4" />
            </div>
            <div className="min-w-0">
              <p className="text-sm font-medium text-[var(--text-100)]">Delete account</p>
              <p className="text-xs text-[var(--text-300)] mt-0.5">
                Permanently deletes your account, your links and every workspace you own. Other members of those workspaces lose access. This cannot be undone.
              </p>
            </div>
          </div>
          <Button
            variant="outline"
            size="sm"
            className="h-8 text-xs border-destructive/40 text-destructive hover:bg-destructive/10 hover:text-destructive shrink-0"
            onClick={() => setShowDeleteDialog(true)}
          >
            Delete account
          </Button>
        </CardContent>
      </Card>

      {/* Delete confirmation dialog (email-verified two-step) */}
      <AlertDialog open={showDeleteDialog} onOpenChange={(open) => {
        setShowDeleteDialog(open);
        if (!open) { setDeleteCode(""); setCodeSent(false); }
      }}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle className="flex items-center gap-2 text-destructive">
              <IconAlertTriangle className="h-4 w-4" />
              Delete account
            </AlertDialogTitle>
            <AlertDialogDescription>
              Permanently deletes your account, your links and every workspace you own. Other members
              of those workspaces lose access. This cannot be undone.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <div className="space-y-3 py-2">
            {!codeSent ? (
              <div className="rounded-lg border bg-[var(--bg-overlay)] p-3 text-xs text-[var(--text-300)]">
                To confirm it's really you, we'll email an 8-character verification code to{" "}
                <span className="font-medium text-[var(--text-100)]">{user?.email || "your email"}</span>.
                Enter it here to finish deleting your account.
              </div>
            ) : (
              <div className="space-y-1.5">
                <Label htmlFor="delete-code" className="text-xs">Enter the code we emailed you</Label>
                <Input
                  id="delete-code"
                  value={deleteCode}
                  onChange={(e) => setDeleteCode(e.target.value.toUpperCase())}
                  placeholder="XXXXXXXX"
                  maxLength={8}
                  autoComplete="off"
                  autoFocus
                  className="h-10 text-base font-mono tracking-[0.3em] uppercase"
                />
                <button
                  type="button"
                  onClick={() => sendDeleteCodeMutation.mutate()}
                  disabled={sendDeleteCodeMutation.isPending}
                  className="text-[12px] text-[var(--text-300)] underline underline-offset-2 hover:text-[var(--text-100)] disabled:opacity-50"
                >
                  {sendDeleteCodeMutation.isPending ? "Resending…" : "Didn't get it? Resend code"}
                </button>
              </div>
            )}
          </div>
          <AlertDialogFooter>
            <AlertDialogCancel className="gap-1"><IconX className="h-3.5 w-3.5" /> Cancel</AlertDialogCancel>
            {!codeSent ? (
              <Button
                onClick={() => sendDeleteCodeMutation.mutate()}
                disabled={sendDeleteCodeMutation.isPending}
              >
                {sendDeleteCodeMutation.isPending && <IconLoader2 className="mr-1.5 h-4 w-4 animate-spin" />}
                Email me a code
              </Button>
            ) : (
              <Button
                variant="destructive"
                onClick={handleDeleteAccount}
                disabled={deleteAccountMutation.isPending || deleteCode.trim().length < 8}
              >
                {deleteAccountMutation.isPending && <IconLoader2 className="mr-1.5 h-4 w-4 animate-spin" />}
                Delete forever
              </Button>
            )}
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </motion.div>
  );
}
