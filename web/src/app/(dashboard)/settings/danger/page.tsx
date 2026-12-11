"use client";
import { backendUrl } from "@/lib/backend";

import { useState } from "react";
import { useRouter } from "next/navigation";
import { toast } from "sonner";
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
import { Label } from "@/components/ui/label";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { api } from "@/lib/api";
import { useAuth } from "@/lib/auth-context";
import {
  IconAlertTriangle,
  IconDownload,
  IconLoader2,
  IconMailForward,
  IconTrash,
  IconUserX,
} from "@tabler/icons-react";

export default function DangerZoneSettingsPage() {
  const router = useRouter();
  const { user } = useAuth();
  const [exportLoading, setExportLoading] = useState(false);

  // Account deletion is a two-step, email-verified flow: request a one-time
  // code, then confirm the deletion with that code.
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [codeSent, setCodeSent] = useState(false);
  const [sendingCode, setSendingCode] = useState(false);
  const [deleteCode, setDeleteCode] = useState("");
  const [deleting, setDeleting] = useState(false);

  // Leave-all-workspaces flow.
  const [leaveOpen, setLeaveOpen] = useState(false);
  const [leaving, setLeaving] = useState(false);

  const handleExportData = async () => {
    setExportLoading(true);
    try {
      const res = await fetch(backendUrl("/api/user/export"), { method: "GET", credentials: "include" });
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new Error(body.error || (res.status === 429
          ? "Too many requests. Try again in a few minutes."
          : "Failed to export your data"));
      }
      const blob = await res.blob();
      const url = URL.createObjectURL(blob);
      // The anchor has to be in the document and the blob URL has to outlive the
      // click: Firefox and Safari ignore clicks on detached nodes, and revoking
      // synchronously after click() cancels the download that click just began.
      const a = document.createElement("a");
      a.href = url;
      a.download = `trims-data-export-${new Date().toISOString().slice(0, 10)}.csv`;
      a.style.display = "none";
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      setTimeout(() => URL.revokeObjectURL(url), 10000);
      toast.success("Your data export is downloading");
    } catch (error) {
      toast.error(error instanceof Error ? error.message : "Failed to export your data");
    } finally {
      setExportLoading(false);
    }
  };

  const resetDeleteFlow = () => {
    setCodeSent(false);
    setDeleteCode("");
    setSendingCode(false);
    setDeleting(false);
  };

  const handleLeaveAll = async () => {
    setLeaving(true);
    try {
      const res = await api.users.leaveAllWorkspaces();
      if (res.left > 0) {
        toast.success(`Left ${res.left} workspace${res.left === 1 ? "" : "s"}`);
        // Re-resolve the active workspace after leaving.
        setTimeout(() => window.location.reload(), 800);
      } else {
        toast.info("You're not a member of any workspaces you don't own");
      }
      setLeaveOpen(false);
    } catch (error) {
      toast.error(error instanceof Error ? error.message : "Failed to leave workspaces");
    } finally {
      setLeaving(false);
    }
  };

  const handleSendCode = async () => {
    setSendingCode(true);
    try {
      await api.users.requestDeletionCode();
      setCodeSent(true);
      toast.success(`Verification code sent to ${user?.email || "your email"}`);
    } catch (error) {
      toast.error(error instanceof Error ? error.message : "Failed to send verification code");
    } finally {
      setSendingCode(false);
    }
  };

  const handleDeleteAccount = async () => {
    const code = deleteCode.trim();
    if (code.length < 8) {
      toast.error("Enter the 8-character code from your email");
      return;
    }
    setDeleting(true);
    try {
      await api.users.deleteAccount(code);
      toast.success("Account deleted");
      router.push("/login");
    } catch (error) {
      toast.error(error instanceof Error ? error.message : "Failed to delete account");
      setDeleting(false);
    }
  };

  return (
    <div className="space-y-6">
      <header>
        <h2 className="hidden md:block text-2xl font-bold tracking-tight text-[var(--text-100)]">Danger Zone</h2>
      </header>

      <div className="flex items-center gap-2 p-4 rounded-lg border border-destructive/50 bg-destructive/5">
        <IconAlertTriangle className="h-5 w-5 text-destructive shrink-0" />
        <p className="text-sm text-destructive">
          Actions on this page are destructive and may be irreversible. Please proceed with caution.
        </p>
      </div>

      {/* Export Data */}
      <Card>
        <CardHeader>
          <div className="flex items-center gap-2">
            <IconDownload className="h-5 w-5 text-muted-foreground" />
            <CardTitle className="text-base">Export Your Data</CardTitle>
          </div>
          {/* The endpoint streams a CSV and the browser downloads it immediately; nothing is
              emailed, so the copy says so. */}
          <CardDescription>
            Download your links and their per-day click history as a CSV file
          </CardDescription>
        </CardHeader>
        <CardContent>
          <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div>
              <p className="text-sm">Download a CSV export</p>
              <p className="text-xs text-muted-foreground">
                Starts immediately in this browser. Nothing is emailed. Large
                accounts may take a few seconds to prepare.
              </p>
            </div>
            <Button variant="outline" onClick={handleExportData} disabled={exportLoading} className="gap-2">
              {exportLoading ? (
                <IconLoader2 className="h-4 w-4 animate-spin" />
              ) : (
                <IconDownload className="h-4 w-4" />
              )}
              {exportLoading ? "Preparing…" : "Download CSV"}
            </Button>
          </div>
        </CardContent>
      </Card>

      {/* Leave All Workspaces */}
      <Card className="border-amber-500/50">
        <CardHeader>
          <div className="flex items-center gap-2">
            <IconUserX className="h-5 w-5 text-amber-500" />
            <CardTitle className="text-base">Leave All Workspaces</CardTitle>
          </div>
          <CardDescription>Remove yourself from all workspaces you are a member of</CardDescription>
        </CardHeader>
        <CardContent>
          <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div>
              <p className="text-sm">Leave all shared workspaces</p>
              <p className="text-xs text-muted-foreground">
                You will not be able to access shared links and analytics
              </p>
            </div>
            <Button
              variant="outline"
              className="border-amber-500/50 text-amber-500 hover:bg-amber-500/10"
              onClick={() => setLeaveOpen(true)}
            >
              Leave All
            </Button>
          </div>
        </CardContent>
      </Card>

      {/* Delete Account */}
      <Card className="border-destructive/50">
        <CardHeader>
          <div className="flex items-center gap-2">
            <IconTrash className="h-5 w-5 text-destructive" />
            <CardTitle className="text-base text-destructive">Delete Account</CardTitle>
          </div>
          <CardDescription>Permanently delete your account and all associated data</CardDescription>
        </CardHeader>
        <CardContent>
          <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div>
              <p className="text-sm">Delete your TRIMS account</p>
              <p className="text-xs text-muted-foreground">This action is permanent and cannot be undone</p>
            </div>
            <Button variant="destructive" onClick={() => setDeleteOpen(true)}>
              Delete Account
            </Button>
          </div>
        </CardContent>
      </Card>

      {/* Delete Account: email-verified two-step confirmation */}
      <AlertDialog
        open={deleteOpen}
        onOpenChange={(open) => {
          setDeleteOpen(open);
          if (!open) resetDeleteFlow();
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete Your Account</AlertDialogTitle>
            {/* Same text as the Profile page. Matches DELETE /api/users/me, which
                soft-deletes the user's links and every workspace they own (so
                other members lose it too) after cancelling those subscriptions. */}
            <AlertDialogDescription className="text-muted-foreground">
              Permanently deletes your account, your links and every workspace you own. Other members
              of those workspaces lose access. This <span className="font-semibold text-destructive">cannot be undone</span>.
            </AlertDialogDescription>
          </AlertDialogHeader>

          {!codeSent ? (
            <div className="rounded-lg border bg-muted/30 p-4 text-sm text-muted-foreground">
              To confirm it's really you, we'll email an 8-character verification code to{" "}
              <span className="font-medium text-foreground">{user?.email || "your email"}</span>. You'll
              enter it here to complete the deletion.
            </div>
          ) : (
            <div className="space-y-2 py-1">
              <Label htmlFor="delete-code">Enter the code we emailed you</Label>
              <Input
                id="delete-code"
                value={deleteCode}
                onChange={(e) => setDeleteCode(e.target.value.toUpperCase())}
                placeholder="XXXXXXXX"
                autoComplete="off"
                autoFocus
                maxLength={8}
                className="font-mono text-lg tracking-[0.3em] uppercase"
              />
              <button
                type="button"
                onClick={handleSendCode}
                disabled={sendingCode}
                className="text-xs text-muted-foreground underline underline-offset-2 hover:text-foreground disabled:opacity-50"
              >
                {sendingCode ? "Resending…" : "Didn't get it? Resend code"}
              </button>
            </div>
          )}

          <AlertDialogFooter>
            <Button
              variant="outline"
              onClick={() => {
                setDeleteOpen(false);
                resetDeleteFlow();
              }}
              disabled={sendingCode || deleting}
            >
              Cancel
            </Button>
            {!codeSent ? (
              <Button onClick={handleSendCode} disabled={sendingCode} className="gap-2">
                {sendingCode ? (
                  <IconLoader2 size={16} className="animate-spin" />
                ) : (
                  <IconMailForward size={16} />
                )}
                Email me a code
              </Button>
            ) : (
              <Button
                variant="destructive"
                onClick={handleDeleteAccount}
                disabled={deleting || deleteCode.trim().length < 8}
                className="gap-2"
              >
                {deleting && <IconLoader2 size={16} className="animate-spin" />}
                Delete My Account
              </Button>
            )}
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* Leave All Workspaces confirmation */}
      <AlertDialog open={leaveOpen} onOpenChange={(o) => { if (!leaving) setLeaveOpen(o); }}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Leave all shared workspaces?</AlertDialogTitle>
            <AlertDialogDescription>
              You&apos;ll be removed from every workspace you&apos;re a member of but don&apos;t own, losing
              access to their links and analytics. Workspaces you own are not affected. You can be
              re-invited later.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <Button variant="outline" onClick={() => setLeaveOpen(false)} disabled={leaving}>
              Cancel
            </Button>
            <Button
              className="border-amber-500/50 bg-amber-500/10 text-amber-500 hover:bg-amber-500/20"
              variant="outline"
              onClick={handleLeaveAll}
              disabled={leaving}
            >
              {leaving && <IconLoader2 size={16} className="mr-2 animate-spin" />}
              Leave all
            </Button>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
