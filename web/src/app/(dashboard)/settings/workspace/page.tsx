"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useAppStore } from "@/lib/store";
import { apiFetch, queryKeys } from "@/lib/api";
import { currentPlanLabel } from "@/lib/feature-min-plan";
import { toast } from "sonner";
import { motion } from "framer-motion";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Card, CardContent } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { Switch } from "@/components/ui/switch";
import { Skeleton } from "@/components/ui/skeleton";
import { ConfirmationDialog } from "@/components/shared/confirmation-dialog";
import {
  IconAlertTriangle, IconBuilding, IconCheck,
  IconLoader2, IconUpload,
} from "@tabler/icons-react";
import { cn } from "@/lib/utils";
import { SettingRow, SettingDivider, SettingFooter } from "@/components/settings/setting-row";

interface WorkspaceSettingsResponse {
  webhooksEnabled?: boolean;
}

// The fields of GET /api/billing that the plan banner reads. `plan` is the plan
// id ("basic" is Free), `plan_name` its display name, and `price` is only sent
// for a paid subscription.
interface BillingSummary {
  plan?: string;
  plan_name?: string;
  price?: { amount: number; currency: string; interval: string; label: string };
  status?: string;
}

export default function WorkspaceSettingsPage() {
  const router = useRouter();
  const queryClient = useQueryClient();
  const { activeWorkspace, setActiveWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id;
  const logoUrl = activeWorkspace?.logo;

  // Logo upload
  const logoInputRef = useRef<HTMLInputElement>(null);
  const [uploadingLogo, setUploadingLogo] = useState(false);

  const handleLogoSelected = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = ""; // allow re-selecting the same file later
    if (!file || !workspaceId) return;
    if (!/^image\/(png|jpe?g|webp|gif)$/.test(file.type)) {
      toast.error("Logo must be a PNG, JPG, WebP or GIF image");
      return;
    }
    if (file.size > 2 * 1024 * 1024) {
      toast.error("Logo must be 2 MB or smaller");
      return;
    }
    setUploadingLogo(true);
    try {
      const form = new FormData();
      form.append("logo", file);
      const data = await apiFetch<{ logo?: string }>(`/api/workspaces/${workspaceId}`, {
        method: "PATCH",
        body: form, // browser sets the multipart boundary; do not set Content-Type
      });
      if (data.logo && activeWorkspace) {
        setActiveWorkspace({ ...activeWorkspace, logo: data.logo });
      }
      toast.success("Logo updated");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to upload logo");
    } finally {
      setUploadingLogo(false);
    }
  };

  const handleLogoRemove = async () => {
    if (!workspaceId || !activeWorkspace) return;
    setUploadingLogo(true);
    try {
      await apiFetch(`/api/workspaces/${workspaceId}`, {
        method: "PATCH",
        body: JSON.stringify({ logo_url: "" }),
      });
      setActiveWorkspace({ ...activeWorkspace, logo: "" });
      toast.success("Logo removed");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to remove logo");
    } finally {
      setUploadingLogo(false);
    }
  };

  // Identity (name + slug)
  const initialName = activeWorkspace?.name ?? "My Workspace";
  const initialSlug = activeWorkspace?.slug ?? "my-workspace";
  const [name, setName] = useState(initialName);
  const [slug, setSlug] = useState(initialSlug);
  // The saved baseline is state, not a ref, so a save re-renders and clears the
  // dirty flag.
  const [savedIdentity, setSavedIdentity] = useState({ name: initialName, slug: initialSlug });
  useEffect(() => {
    setSavedIdentity({ name: initialName, slug: initialSlug });
    setName(initialName);
    setSlug(initialSlug);
  }, [initialName, initialSlug]);
  const identityDirty = useMemo(
    () => name.trim() !== savedIdentity.name.trim() || slug.trim() !== savedIdentity.slug.trim(),
    [name, slug, savedIdentity]
  );
  // Type-to-confirm for delete uses the saved name, not the editable field: that
  // can hold an unsaved rename, and an empty field must not match an empty
  // confirmation.
  const deleteConfirmName = savedIdentity.name.trim() || savedIdentity.slug.trim() || "delete";
  const [savingIdentity, setSavingIdentity] = useState(false);

  // Feature toggles
  const [webhooksEnabled, setWebhooksEnabled] = useState(false);
  const [savedWebh, setSavedWebh] = useState(false);
  const togglesDirty = webhooksEnabled !== savedWebh;

  // Per-action busy state
  const [savingSettings, setSavingSettings] = useState(false);
  // Delete flow
  const [deleting, setDeleting] = useState(false);
  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false);

  // Until the settings load, the switch would show Off, which looks like a real
  // value. So it stays disabled until "loaded".
  const [settingsState, setSettingsState] = useState<"loading" | "loaded" | "error">("loading");
  const [settingsReload, setSettingsReload] = useState(0);
  const settingsReady = settingsState === "loaded";

  // Load workspace settings on mount / workspace switch.
  useEffect(() => {
    if (!workspaceId) return;
    let cancelled = false;
    const apply = (d: WorkspaceSettingsResponse) => {
      // Always reset from the response, so a workspace switch never keeps the
      // previous workspace's values.
      setWebhooksEnabled(!!d.webhooksEnabled);
      setSavedWebh(!!d.webhooksEnabled);
    };
    // Clear the previous workspace's values while loading, so they are never
    // shown, or saved, against this one.
    apply({});
    setSettingsState("loading");
    apiFetch<WorkspaceSettingsResponse>(`/api/workspaces/${workspaceId}/invite`)
      .then((d) => {
        if (cancelled) return;
        apply(d);
        setSettingsState("loaded");
      })
      .catch(() => {
        if (!cancelled) setSettingsState("error");
      });
    return () => { cancelled = true; };
  }, [workspaceId, settingsReload]);

  // Billing badge
  const {
    data: billingData,
    isError: billingError,
    isFetching: billingFetching,
    refetch: refetchBilling,
  } = useQuery({
    queryKey: ["billing", workspaceId],
    queryFn: () => apiFetch<BillingSummary>(`/api/billing?workspace=${encodeURIComponent(workspaceId ?? "")}`),
    enabled: !!workspaceId,
  });
  const billingPlan = billingData?.plan ?? "";
  const onFreePlan = !billingPlan || billingPlan === "basic" || billingPlan === "free";

  const slugify = (v: string) => v.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "");
  const handleNameChange = (value: string) => {
    setName(value);
    // Only auto-derive the slug while it matches the previous derivation,
    // so a user who typed their own slug doesn't have it overwritten.
    if (slug === slugify(savedIdentity.name) || slug === slugify(name)) {
      setSlug(slugify(value));
    }
  };

  const saveIdentity = async () => {
    if (!workspaceId) return;
    setSavingIdentity(true);
    try {
      const saved = { name: name.trim(), slug: slug.trim() };
      await apiFetch(`/api/workspaces/${workspaceId}`, {
        method: "PATCH",
        body: JSON.stringify(saved),
      });
      setSavedIdentity(saved);
      // The switcher shows the active workspace from the store and lists the
      // others from the workspaces query, so update both.
      if (activeWorkspace) setActiveWorkspace({ ...activeWorkspace, ...saved });
      queryClient.invalidateQueries({ queryKey: queryKeys.workspaces.list() });
      toast.success("Workspace identity saved");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to save");
    } finally {
      setSavingIdentity(false);
    }
  };

  const discardIdentity = () => {
    setName(savedIdentity.name);
    setSlug(savedIdentity.slug);
  };

  const saveToggles = async () => {
    if (!workspaceId) return;
    setSavingSettings(true);
    try {
      await apiFetch(`/api/workspaces/${workspaceId}/settings`, {
        method: "PATCH",
        body: JSON.stringify({ webhooksEnabled }),
      });
      setSavedWebh(webhooksEnabled);
      toast.success("Features updated");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to save features");
    } finally {
      setSavingSettings(false);
    }
  };

  const handleDelete = async () => {
    if (!workspaceId) return;
    setDeleting(true);
    try {
      await apiFetch(`/api/workspaces/${workspaceId}`, { method: "DELETE" });
      toast.success("Workspace deleted");
      router.push("/onboarding");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to delete workspace");
    }
    finally { setDeleting(false); }
  };

  return (
    <motion.div
      initial={{ opacity: 0, y: 4 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.2 }}
      className="space-y-5"
    >
      {/* Header */}
      <header>
        <h2 className="hidden md:block text-2xl font-bold tracking-tight text-[var(--text-100)]">Workspace</h2>
        <p className="hidden md:block text-sm text-[var(--text-300)] mt-1">
          Identity, plan, and workspace-wide settings.
        </p>
      </header>

      {/* Identity card */}
      <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
        <CardContent className="p-5 space-y-5">
          <SettingRow
            title="Name"
            description="Shown in the workspace switcher and on shared dashboards."
            htmlFor="ws-name"
          >
            <Input
              id="ws-name"
              value={name}
              onChange={(e) => handleNameChange(e.target.value)}
              placeholder="My Workspace"
              maxLength={32}
              className="h-9 text-sm bg-[var(--bg-base)]"
            />
          </SettingRow>

          <SettingDivider />

          {/* "Workspace ID", matching onboarding. A host/{slug} path resolves as a short link, not
              a workspace page, so no address is promised. */}
          <SettingRow
            title="Workspace ID"
            description="3 to 30 lowercase letters, numbers or dashes."
            htmlFor="ws-slug"
          >
            <div className="flex items-stretch rounded-md ring-1 ring-[var(--border-subtle)] overflow-hidden bg-[var(--bg-base)] focus-within:ring-[rgba(var(--brand-rgb),0.4)] focus-within:ring-2">
              <Input
                id="ws-slug"
                value={slug}
                onChange={(e) => setSlug(e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, ""))}
                placeholder="my-workspace"
                pattern="^[a-z0-9-]+$"
                // The server accepts ^[a-z0-9-]{3,30}$ on update (workspaceSlugError).
                maxLength={30}
                className="h-9 text-sm border-0 rounded-none bg-transparent focus-visible:ring-0 focus-visible:ring-offset-0"
              />
            </div>
          </SettingRow>

          <SettingDivider />

          <SettingRow
            title="Logo"
            description="Square image, up to 2 MB. PNG, JPG, WebP or GIF."
          >
            <div className="flex items-center gap-3">
              <div className="h-12 w-12 overflow-hidden rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-overlay)] flex items-center justify-center text-[var(--text-300)]">
                {logoUrl ? (
                  // eslint-disable-next-line @next/next/no-img-element
                  <img src={logoUrl} alt="Workspace logo" className="h-full w-full object-cover" />
                ) : (
                  <IconBuilding className="h-5 w-5" />
                )}
              </div>
              <input
                ref={logoInputRef}
                type="file"
                accept="image/png,image/jpeg,image/webp,image/gif"
                className="hidden"
                onChange={handleLogoSelected}
              />
              <Button
                variant="outline"
                size="sm"
                className="h-8 text-xs gap-1.5"
                onClick={() => logoInputRef.current?.click()}
                disabled={uploadingLogo || !workspaceId}
              >
                {uploadingLogo
                  ? <><IconLoader2 className="h-3.5 w-3.5 animate-spin" /> Uploading…</>
                  : <><IconUpload className="h-3.5 w-3.5" /> {logoUrl ? "Replace" : "Upload"}</>}
              </Button>
              {logoUrl && (
                <Button
                  variant="ghost"
                  size="sm"
                  className="h-8 text-xs text-[var(--text-300)] hover:text-destructive"
                  onClick={handleLogoRemove}
                  disabled={uploadingLogo}
                >
                  Remove
                </Button>
              )}
            </div>
          </SettingRow>
        </CardContent>

        {identityDirty && (
          <SettingFooter>
            <Button size="sm" variant="ghost" className="h-8 text-xs" onClick={discardIdentity} disabled={savingIdentity}>
              Discard
            </Button>
            <Button
              size="sm"
              className="h-8 text-xs gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]"
              onClick={saveIdentity}
              disabled={savingIdentity}
            >
              {savingIdentity ? <IconLoader2 className="h-3.5 w-3.5 animate-spin" /> : <IconCheck className="h-3.5 w-3.5" />}
              Save changes
            </Button>
          </SettingFooter>
        )}
      </Card>

      {/* Current plan banner */}
      <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
        <CardContent className="flex flex-col gap-3 p-5 sm:flex-row sm:items-center sm:justify-between">
          <div className="flex items-center gap-3 min-w-0">
            <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
              <IconBuilding className="h-4 w-4" />
            </div>
            <div className="min-w-0">
              <p className="text-sm font-medium text-[var(--text-100)]">Current plan</p>
              <div className="text-xs text-[var(--text-300)] mt-0.5 flex items-center gap-2">
                {billingData ? (
                  <>
                    <Badge variant="secondary" className="text-[11px] uppercase">{billingData.plan_name || currentPlanLabel(billingData.plan)}</Badge>
                    {billingData.price?.label ? (
                      <span>{billingData.price.label}</span>
                    ) : onFreePlan ? (
                      <span>No charge</span>
                    ) : null}
                  </>
                ) : billingError ? (
                  <span role="alert">
                    Couldn't load plan.{" "}
                    <button
                      type="button"
                      className="underline underline-offset-2 hover:text-[var(--text-100)] disabled:opacity-50"
                      onClick={() => refetchBilling()}
                      disabled={billingFetching}
                    >
                      Retry
                    </button>
                  </span>
                ) : (
                  <Skeleton className="h-4 w-24" />
                )}
              </div>
            </div>
          </div>
          <Button variant="outline" size="sm" asChild className="h-8 text-xs gap-1.5 shrink-0">
            <a href="/billing">Manage billing</a>
          </Button>
        </CardContent>
      </Card>

      {/* Feature toggles */}
      <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
        <CardContent className="p-5 space-y-5">
          <SettingRow
            title="Webhooks"
            description="Allow this workspace to deliver outbound webhook events."
            htmlFor="ws-webhooks"
          >
            <div className="flex items-center justify-end gap-3">
              <span className="text-xs text-[var(--text-300)]">{settingsReady ? (webhooksEnabled ? "On" : "Off") : "—"}</span>
              <Switch id="ws-webhooks" checked={webhooksEnabled} onCheckedChange={setWebhooksEnabled} disabled={!settingsReady} />
            </div>
          </SettingRow>
        </CardContent>

        {togglesDirty && (
          <SettingFooter>
            <Button size="sm" variant="ghost" className="h-8 text-xs"
              onClick={() => setWebhooksEnabled(savedWebh)}
              disabled={savingSettings}
            >
              Discard
            </Button>
            <Button
              size="sm"
              className="h-8 text-xs gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]"
              onClick={saveToggles}
              disabled={savingSettings}
            >
              {savingSettings ? <IconLoader2 className="h-3.5 w-3.5 animate-spin" /> : <IconCheck className="h-3.5 w-3.5" />}
              Save features
            </Button>
          </SettingFooter>
        )}
      </Card>

      {/* Danger zone */}
      <Card className="border-destructive/30 bg-destructive/[0.03]">
        <CardContent className="flex flex-col gap-3 p-5 sm:flex-row sm:items-center sm:justify-between">
          <div className="flex items-start gap-3 min-w-0">
            <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-destructive/10 text-destructive">
              <IconAlertTriangle className="h-4 w-4" />
            </div>
            <div className="min-w-0">
              <p className="text-sm font-medium text-[var(--text-100)]">Delete workspace</p>
              <p className="text-xs text-[var(--text-300)] mt-0.5">
                Permanently removes this workspace, all of its links, analytics and team memberships. This cannot be undone.
              </p>
            </div>
          </div>
          <Button
            variant="outline"
            size="sm"
            className="h-8 text-xs border-destructive/40 text-destructive hover:bg-destructive/10 hover:text-destructive shrink-0"
            onClick={() => setDeleteDialogOpen(true)}
            disabled={deleting}
          >
            {deleting && <IconLoader2 className="mr-1.5 h-3.5 w-3.5 animate-spin" />}
            Delete workspace
          </Button>
        </CardContent>
      </Card>

      <ConfirmationDialog
        open={deleteDialogOpen}
        onOpenChange={setDeleteDialogOpen}
        title="Delete workspace"
        description={
          // AlertDialogDescription renders a <p>, so this stays phrasing content.
          <span className="block text-sm text-[var(--text-300)] leading-relaxed">
            This will permanently delete the workspace <span className="font-semibold text-[var(--text-100)]">{deleteConfirmName}</span> and all of its data. It cannot be recovered.
          </span>
        }
        // Keeps "Delete forever" disabled until the saved name is typed exactly.
        requiresConfirmation={deleteConfirmName}
        confirmLabel="Delete forever"
        variant="destructive"
        onConfirm={handleDelete}
      />
    </motion.div>
  );
}
