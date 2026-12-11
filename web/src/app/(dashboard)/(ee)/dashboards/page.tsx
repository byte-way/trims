"use client";

import { useRef, useState } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { motion } from "framer-motion";
import { formatDistanceToNow } from "date-fns";
import { api, queryKeys } from "@/lib/api";
import { useWorkspaceStore } from "@/lib/store/workspace-store";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Badge } from "@/components/ui/badge";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter,
  DialogHeader, DialogTitle, DialogTrigger,
} from "@/components/ui/dialog";
import { ConfirmationDialog } from "@/components/shared/confirmation-dialog";
import { useDebounce } from "@/lib/hooks/use-debounce";
import {
  IconAlertTriangle, IconChartBar, IconCheck, IconCopy, IconExternalLink, IconEye, IconEyeOff,
  IconLink, IconLoader2, IconLock, IconPalette, IconPencil, IconPlus, IconRefresh, IconSearch,
  IconTrash, IconWorld, IconX,
} from "@tabler/icons-react";
import { toast } from "sonner";
import { cn } from "@/lib/utils";
import { backendUrl } from "@/lib/backend";
import {
  PUBLIC_DASHBOARD_SECTIONS,
  defaultPublicDashboardSections,
  mergePublicDashboardSections,
} from "@/lib/public-dashboard-sections";
import { useFeature, useFeatureAccess } from "@/lib/hooks/use-plan-features";
import { UpgradeGate } from "@/components/shared/upgrade-gate";
import { ProBadge, useUpgrade } from "@/components/billing/premium-lock";
import { BrandingPanel } from "@/ee/branding-panel";
import { minPlanFor, planLabelFor } from "@/lib/feature-min-plan";

// The plan that unlocks white label, from the same map the backend gate uses.
// This page hardcoded "advanced" (Premium), so the button showed a Pro badge
// while the upgrade it opened sold Premium.
const WHITE_LABEL_PLAN = minPlanFor("white_label");
const WHITE_LABEL_PLAN_LABEL = planLabelFor(WHITE_LABEL_PLAN);

type Dashboard = {
  id: string;
  linkId: string | null;
  folderId: string | null;
  name: string | null;
  doIndex: boolean;
  hasPassword: boolean;
  showConversions: boolean;
  sections?: Record<string, boolean>;
  createdAt: string;
};

export default function DashboardsPage() {
  const activeWorkspace = useWorkspaceStore((s) => s.activeWorkspace);
  const workspaceId = activeWorkspace?.id ?? "";
  const queryClient = useQueryClient();
  const canWhiteLabel = useFeature("white_label");
  const openUpgrade = useUpgrade();
  const branding = activeWorkspace as unknown as {
    custom_dashboard_domain?: string;
    white_label?: boolean;
    logo?: string;
    brand_color?: string;
    favicon_url?: string;
  } | null;
  const whiteLabelActive = canWhiteLabel && !!branding?.white_label;
  const customDashboardDomain = (branding?.custom_dashboard_domain ?? "").trim();

  // Live provisioning status for the custom domain. We only route share links
  // through it once Cloudflare reports the domain active (cert issued + DNS
  // resolving), so we never hand a client a dead link.
  const { data: domainStatus } = useQuery({
    queryKey: ["dashboard-domain-status", workspaceId],
    queryFn: () => api.branding.domainStatus(workspaceId),
    enabled: !!workspaceId && whiteLabelActive && !!customDashboardDomain,
    staleTime: 60_000,
    refetchInterval: (q) =>
      (q.state.data && !q.state.data.active) ? 20_000 : false,
  });
  const customDomainActive = !!domainStatus?.active && !!customDashboardDomain;

  // Use the customer's domain only when it's live; otherwise the app origin,
  // which always resolves.
  const dashboardHref = (id: string) =>
    customDomainActive ? `https://${customDashboardDomain}/d/${id}` : `/d/${id}`;

  const [dialogOpen, setDialogOpen] = useState(false);
  // The "Brand & domain" box: the branding settings, opened over this page
  // instead of sending the user away to /settings/branding.
  const [brandOpen, setBrandOpen] = useState(false);
  const [search, setSearch] = useState("");
  const [pendingDelete, setPendingDelete] = useState<Dashboard | null>(null);
  const [copiedId, setCopiedId] = useState<string | null>(null);
  // When set, the modal is in "edit" mode for this dashboard id (create otherwise).
  const [editingId, setEditingId] = useState<string | null>(null);

  // Form state
  const [name, setName] = useState("");
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [showConversions, setShowConversions] = useState(false);
  const [doIndex, setDoIndex] = useState(false);
  const [scopeType, setScopeType] = useState<"workspace" | "link">("workspace");
  const [selectedLink, setSelectedLink] = useState<string>("");
  // Kept apart from the result list so the choice stays visible while searching.
  const [selectedLinkCode, setSelectedLinkCode] = useState<string>("");
  const [scopeError, setScopeError] = useState<string | null>(null);
  const linkSearchRef = useRef<HTMLInputElement>(null);
  const [linkSearch, setLinkSearch] = useState("");
  const [sections, setSections] = useState<Record<string, boolean>>(
    defaultPublicDashboardSections(),
  );

  // Links for the scope selector. The search runs on the server (short code,
  // alias, title and URL), so older links in a bigger workspace can be picked
  // too.
  const debouncedLinkSearch = useDebounce(linkSearch.trim(), 300);
  const { data: linksData, isFetching: linksFetching, isError: linksError } = useQuery({
    queryKey: ["links", "for-dashboard", workspaceId, debouncedLinkSearch],
    queryFn: () => api.links.list({ workspaceId, limit: 50, search: debouncedLinkSearch || undefined }),
    enabled: !!workspaceId && dialogOpen && scopeType === "link",
    placeholderData: (prev) => prev,
  });
  const filteredLinks = linksData?.links ?? [];

  const resetForm = () => {
    setName("");
    setPassword("");
    setShowConversions(false);
    setDoIndex(false);
    setShowPassword(false);
    setScopeType("workspace");
    setSelectedLink("");
    setSelectedLinkCode("");
    setScopeError(null);
    setLinkSearch("");
    setEditingId(null);
    setSections(defaultPublicDashboardSections());
  };

  // Pre-fill the modal to edit an existing dashboard. Scope (link vs workspace)
  // is fixed after creation, so we don't expose the scope selector when editing.
  // Password is left blank = unchanged; typing a new one replaces it.
  const openEdit = (d: Dashboard) => {
    setEditingId(d.id);
    setName(d.name ?? "");
    setPassword("");
    setShowPassword(false);
    setShowConversions(d.showConversions);
    setDoIndex(d.doIndex);
    // Only explicit false values remain disabled. Newly shipped analytics are
    // automatically included in legacy dashboards.
    setSections(mergePublicDashboardSections(d.sections));
    setDialogOpen(true);
  };

  // /api/dashboards is gated server-side with
  // saas.RequireFeature(FeatureAdvancedAnalytics) on reads too, so on a free plan
  // this list could only 403: popping the global upgrade modal on load and
  // leaving an empty page behind it. Note the gating feature is
  // advanced_analytics, not the white_label flag this page reads for its badge.
  const advancedAccess = useFeatureAccess("advanced_analytics");
  const canFetchDashboards = advancedAccess === "granted" && !!workspaceId;

  const { data, isLoading, isError, isFetching, refetch } = useQuery({
    queryKey: queryKeys.dashboards.list(workspaceId),
    queryFn: () => api.dashboards.list(workspaceId),
    enabled: canFetchDashboards,
  });
  // A failed load says so. "No shared dashboards yet" would invite people to
  // make a second link for a client who already has one.
  const loadFailed = isError && !data;

  const createMutation = useMutation({
    mutationFn: async () => {
      const res = await fetch(backendUrl('/api/dashboards'), {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        credentials: 'include',
        body: JSON.stringify({
          workspaceId,
          name: name || undefined,
          password: password || undefined,
          showConversions,
          doIndex,
          linkId: scopeType === "link" && selectedLink ? selectedLink : undefined,
          sections,
        }),
      });
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        throw new Error(data.error || `Failed (${res.status})`);
      }
      return res.json();
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: queryKeys.dashboards.list(workspaceId) });
      toast.success("Dashboard created");
      setDialogOpen(false);
      resetForm();
      // Contextual nudge to white-label: at this exact moment the user has a
      // client-facing analytics surface, so "put your own brand on it" lands
      // with the right intent. Plans without white label see the upgrade
      // modal; plans with it go straight to the branding settings.
      setTimeout(() => {
        toast("Want this on your own domain & branding?", {
          description: "Use a custom domain and replace TRIMS branding for client-ready dashboards.",
          duration: 7000,
          action: {
            label: canWhiteLabel ? "Configure" : `See ${WHITE_LABEL_PLAN_LABEL}`,
            onClick: () => {
              if (canWhiteLabel) setBrandOpen(true);
              else openUpgrade({ feature: "white_label", requiredPlan: WHITE_LABEL_PLAN });
            },
          },
        });
      }, 700);
    },
    onError: (err: Error) => toast.error(err.message || "Failed to create dashboard"),
  });

  const updateMutation = useMutation({
    mutationFn: async () => {
      if (!editingId) throw new Error("No dashboard selected");
      return api.dashboards.update(editingId, {
        name: name.trim(),
        showConversions,
        doIndex,
        sections,
        // Only send password when the user typed one (blank = leave unchanged).
        ...(password ? { password } : {}),
      });
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: queryKeys.dashboards.list(workspaceId) });
      toast.success("Dashboard updated");
      setDialogOpen(false);
      resetForm();
    },
    onError: (err: Error) => toast.error(err.message || "Failed to update dashboard"),
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) => api.dashboards.delete(id),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: queryKeys.dashboards.list(workspaceId) });
      toast.success("Dashboard deleted");
      setPendingDelete(null);
    },
    onError: () => toast.error("Couldn't delete the dashboard. Try again."),
  });

  const isSaving = createMutation.isPending || updateMutation.isPending;

  // Every close goes through here, so Cancel also resets the form; otherwise the
  // next "New Dashboard" after Edit + Cancel would open in edit mode and save
  // over the old dashboard.
  const closeDialog = () => {
    setDialogOpen(false);
    resetForm();
  };

  const handleSubmit = () => {
    if (isSaving) return;
    if (editingId) { updateMutation.mutate(); return; }
    // "Specific link" with nothing picked is refused rather than creating a
    // dashboard for the whole workspace, which is not what the owner meant to
    // share.
    if (scopeType === "link" && !selectedLink) {
      setScopeError("Pick the link to share, or choose Entire workspace.");
      linkSearchRef.current?.focus();
      return;
    }
    createMutation.mutate();
  };

  const dashboards: Dashboard[] = data?.dashboards ?? [];
  // Rows show the name when there is one, so search the name too (it matched
  // the ID only).
  const q = search.trim().toLowerCase();
  const filtered = q
    ? dashboards.filter((d) => d.id.toLowerCase().includes(q) || (d.name ?? "").toLowerCase().includes(q))
    : dashboards;

  const dashboardLabel = (d: Dashboard) => d.name || `/d/${d.id.slice(0, 12)}…`;

  const copyLink = async (id: string) => {
    const href = dashboardHref(id);
    const absolute = href.startsWith("http") ? href : `${window.location.origin}${href}`;
    try {
      await navigator.clipboard.writeText(absolute);
    } catch {
      toast.error("Couldn't copy the link.");
      return;
    }
    setCopiedId(id);
    setTimeout(() => setCopiedId(null), 1500);
    toast.success("Link copied");
  };

  return (
    <UpgradeGate feature="advanced_analytics" label="shared dashboards">
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between">
        <div className="min-w-0">
          <h1 className="hidden md:block text-2xl font-bold tracking-tight">Shared Dashboards</h1>
          <p className="hidden md:block text-sm text-[var(--text-300)] mt-1">
            Share analytics with clients via public or password-protected links
          </p>
        </div>
        <div className="flex items-center gap-2 shrink-0">
          {/* Brand & domain entry point. Plans with white label get the
              branding settings in a box over this page; everyone else gets the
              contextual upgrade modal at the moment they're thinking about
              client-facing UX. */}
          {canWhiteLabel ? (
            <Button
              variant="outline"
              className="h-9 gap-1.5 px-3"
              onClick={() => setBrandOpen(true)}
            >
              <IconPalette className="h-4 w-4" />
              <span className="hidden sm:inline">Brand &amp; domain</span>
            </Button>
          ) : (
            <Button
              variant="outline"
              className="h-9 gap-1.5 px-3"
              onClick={() => openUpgrade({ feature: "white_label", requiredPlan: WHITE_LABEL_PLAN })}
            >
              <IconPalette className="h-4 w-4" />
              <span className="hidden sm:inline">Brand &amp; domain</span>
              <ProBadge className="ml-1" plan={WHITE_LABEL_PLAN_LABEL} />
            </Button>
          )}
          {/* Same box as link creation: centred, wide, scrolls inside. It holds
              the full /settings/branding form, so nothing is lost by staying here. */}
          <Dialog open={brandOpen} onOpenChange={setBrandOpen}>
            <DialogContent className="w-[calc(100%-2rem)] sm:max-w-[940px] max-h-[92vh] overflow-y-auto scrollbar-thin bg-[var(--bg-base)] border-[var(--border-subtle)]">
              <DialogHeader className="pb-0 pr-8">
                <DialogTitle className="flex items-center gap-2 text-[15px] font-semibold tracking-tight">
                  <IconPalette className="h-4 w-4 text-[var(--text-300)]" />
                  Brand &amp; domain
                </DialogTitle>
                <DialogDescription className="sr-only">
                  Your logo, brand colour, dashboard domain and white-label settings.
                </DialogDescription>
              </DialogHeader>
              <BrandingPanel />
            </DialogContent>
          </Dialog>
          <Dialog
            open={dialogOpen}
            onOpenChange={(open) => {
              if (open) { setDialogOpen(true); return; }
              // A click outside during the save would drop the form mid-request.
              if (!isSaving) closeDialog();
            }}
          >
            <DialogTrigger asChild>
              <Button className="h-9 gap-1.5 bg-[var(--brand)] hover:bg-[var(--brand-hover)] px-3">
                <IconPlus className="h-4 w-4" />
                {/* Visually hidden on phones, not removed, so the button keeps its name. */}
                <span className="sr-only sm:not-sr-only">New Dashboard</span>
              </Button>
            </DialogTrigger>
          <DialogContent className="w-[calc(100%-2rem)] sm:max-w-[940px] max-h-[92vh] overflow-y-auto scrollbar-thin bg-[var(--bg-base)] border-[var(--border-subtle)]">
            <DialogHeader>
              <DialogTitle>{editingId ? "Edit dashboard" : "Create shared dashboard"}</DialogTitle>
              <DialogDescription>
                {editingId
                  ? "Update which analytics are shown and how this dashboard is shared."
                  : "Choose what to share and generate a shareable analytics link."}
              </DialogDescription>
            </DialogHeader>
            <form
              onSubmit={(e) => {
                e.preventDefault();
                handleSubmit();
              }}
              className="space-y-5 py-2"
            >
              {/* Same shape as the link-creation box: settings on the left, the
                  analytics checklist on the right, so nothing needs scrolling on a laptop. */}
              <div className="grid gap-x-6 gap-y-5 md:grid-cols-[minmax(0,1fr)_minmax(0,1fr)] md:items-start">
              <div className="flex items-center justify-between gap-3 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-3 py-2.5">
                <div className="min-w-0">
                  <div className="flex items-center gap-2 text-xs font-medium text-[var(--text-100)]">
                    White-label
                    <Badge variant="outline" className={cn("text-[11px]", whiteLabelActive ? "border-emerald-500/30 text-[var(--success)]" : "text-[var(--text-400)]")}>
                      {whiteLabelActive ? "Active" : "Off"}
                    </Badge>
                  </div>
                  <div className="mt-0.5 text-[11px] text-[var(--text-400)]">
                    {!whiteLabelActive ? (
                      "Platform branding is visible on this dashboard"
                    ) : !customDashboardDomain ? (
                      "Your logo, name, color and favicon are applied"
                    ) : customDomainActive ? (
                      <>Live on <span className="font-mono text-[var(--success)]">{customDashboardDomain}</span>: client links use your domain.</>
                    ) : (
                      <>
                        Add this DNS record, then it goes live automatically:
                        <span className="mt-1 block rounded bg-[var(--bg-base)] px-2 py-1 font-mono text-[var(--text-300)]">
                          CNAME&nbsp; {domainStatus?.cname_name || "dashboards"} &nbsp;→&nbsp; {domainStatus?.cname_target || "your Pages project"}
                        </span>
                        <span className="mt-1 block">
                          Status: <span className="text-[var(--text-300)]">{domainStatus?.status || "checking…"}</span>. Links use the app domain until active.
                        </span>
                      </>
                    )}
                  </div>
                </div>
                {/* Opens the Brand & domain box on top of this form, so the
                    dashboard being created or edited is not lost. */}
                <button
                  type="button"
                  onClick={() => setBrandOpen(true)}
                  className="shrink-0 text-[12px] font-medium text-[var(--brand)] hover:underline"
                >
                  Configure
                </button>
              </div>

              {/* Name */}
              <div className="space-y-2">
                <Label htmlFor="dashboard-name">Dashboard name <span className="text-[var(--text-400)]">(optional)</span></Label>
                <Input
                  id="dashboard-name"
                  placeholder="e.g. Q2 Client Report"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                />
              </div>

              {/* Scope selector: hidden when editing (scope is fixed at creation). */}
              <div className={cn("space-y-2", editingId && "hidden")}>
                <Label id="dashboard-scope-label">What to share</Label>
                <div role="group" aria-labelledby="dashboard-scope-label" className="flex items-center gap-1 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-overlay)] p-0.5">
                  <button
                    type="button"
                    aria-pressed={scopeType === "workspace"}
                    onClick={() => { setScopeType("workspace"); setScopeError(null); }}
                    className={cn(
                      "focus-ring flex-1 h-8 rounded-[6px] text-xs font-medium transition-colors flex items-center justify-center gap-1.5",
                      scopeType === "workspace" ? "bg-[var(--bg-elevated)] text-[var(--text-100)] shadow-sm" : "text-[var(--text-300)] hover:text-[var(--text-200)]"
                    )}
                  >
                    <IconWorld className="h-3.5 w-3.5" /> Entire workspace
                  </button>
                  <button
                    type="button"
                    aria-pressed={scopeType === "link"}
                    onClick={() => setScopeType("link")}
                    className={cn(
                      "focus-ring flex-1 h-8 rounded-[6px] text-xs font-medium transition-colors flex items-center justify-center gap-1.5",
                      scopeType === "link" ? "bg-[var(--bg-elevated)] text-[var(--text-100)] shadow-sm" : "text-[var(--text-300)] hover:text-[var(--text-200)]"
                    )}
                  >
                    <IconLink className="h-3.5 w-3.5" /> Specific link
                  </button>
                </div>

                {scopeType === "link" && (
                  <div className="space-y-2 rounded-lg border border-[var(--border-subtle)] p-2.5 max-h-[220px] overflow-y-auto scrollbar-thin">
                    <div className="relative">
                      <IconSearch className="absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-300)]" aria-hidden="true" />
                      <Input
                        ref={linkSearchRef}
                        aria-label="Search links to share"
                        aria-invalid={!!scopeError}
                        aria-describedby={scopeError ? "dashboard-scope-error" : undefined}
                        placeholder="Search by short link, title or URL…"
                        value={linkSearch}
                        onChange={(e) => setLinkSearch(e.target.value)}
                        className="pl-8 h-8 text-xs"
                      />
                      {linksFetching && (
                        <IconLoader2 className="absolute right-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 animate-spin text-[var(--text-300)]" aria-hidden="true" />
                      )}
                    </div>
                    {selectedLinkCode && (
                      <p className="px-1 text-xs text-[var(--text-300)]">
                        Sharing <span className="font-mono text-[var(--text-100)]">/{selectedLinkCode}</span>
                      </p>
                    )}
                    {linksError && filteredLinks.length === 0 ? (
                      <p role="alert" className="py-3 text-center text-xs text-[var(--danger)]">Couldn&apos;t load your links. Close and try again.</p>
                    ) : filteredLinks.length === 0 ? (
                      <p className="py-3 text-center text-xs text-[var(--text-300)]">
                        {linksFetching ? "Loading links…" : debouncedLinkSearch ? `No links match "${debouncedLinkSearch}"` : "No links in this workspace yet"}
                      </p>
                    ) : (
                      filteredLinks.map((l) => (
                        <button
                          key={l.id}
                          type="button"
                          aria-pressed={selectedLink === l.id}
                          onClick={() => {
                            setSelectedLink(l.id);
                            setSelectedLinkCode(l.shortCode);
                            setScopeError(null);
                          }}
                          className={cn(
                            "focus-ring flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors",
                            selectedLink === l.id ? "bg-[var(--brand-subtle)] text-[var(--text-100)]" : "hover:bg-[var(--bg-overlay)] text-[var(--text-200)]"
                          )}
                        >
                          <span className="font-mono text-[var(--brand)]">/{l.shortCode}</span>
                          <span className="truncate text-[var(--text-400)]">{l.originalUrl}</span>
                          {selectedLink === l.id && <IconCheck className="ml-auto h-3.5 w-3.5 text-[var(--brand)] shrink-0" />}
                        </button>
                      ))
                    )}
                  </div>
                )}
                {scopeError && (
                  <p id="dashboard-scope-error" className="text-[12px] text-[var(--danger)]">{scopeError}</p>
                )}
              </div>

              {/* Sections to include */}
              <div className="space-y-2 rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-3 md:col-start-2 md:row-start-1 md:row-span-6">
                <div className="flex items-center justify-between gap-2">
                  <Label>Analytics to include</Label>
                  <span className="text-[12px] tabular-nums text-[var(--text-400)]">
                    {PUBLIC_DASHBOARD_SECTIONS.filter((x) => sections[x.key]).length} of {PUBLIC_DASHBOARD_SECTIONS.length}
                  </span>
                </div>
                <div className="grid grid-cols-2 gap-2">
                  {PUBLIC_DASHBOARD_SECTIONS.map((s) => (
                    <label
                      key={s.key}
                      className={cn(
                        "flex items-center gap-2 rounded-lg border px-3 py-2 text-xs cursor-pointer transition-colors",
                        sections[s.key]
                          ? "border-[var(--brand-border)] bg-[var(--brand-subtle)]"
                          : "border-[var(--border-subtle)] hover:border-[var(--border-default)]"
                      )}
                    >
                      <input
                        type="checkbox"
                        checked={!!sections[s.key]}
                        onChange={(e) => setSections((prev) => ({ ...prev, [s.key]: e.target.checked }))}
                        className="rounded border-input accent-[var(--brand)]"
                      />
                      <span className={sections[s.key] ? "text-[var(--text-100)] font-medium" : "text-[var(--text-300)]"}>{s.label}</span>
                    </label>
                  ))}
                </div>
              </div>

              {/* Password */}
              <div className="space-y-2">
                <Label htmlFor="dashboard-password">Password <span className="text-[var(--text-400)]">(optional)</span></Label>
                <div className="relative">
                  <IconLock className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--text-300)]" />
                  <Input
                    id="dashboard-password"
                    type={showPassword ? "text" : "password"}
                    placeholder="Leave empty for public access"
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    className="pl-9 pr-10"
                    autoComplete="new-password"
                  />
                  {password && (
                    <button
                      type="button"
                      onClick={() => setShowPassword((v) => !v)}
                      aria-label={showPassword ? "Hide password" : "Show password"}
                      aria-pressed={showPassword}
                      className="absolute right-3 top-1/2 -translate-y-1/2 text-[var(--text-300)] hover:text-[var(--text-100)] transition-colors"
                    >
                      {showPassword ? <IconEyeOff className="h-4 w-4" /> : <IconEye className="h-4 w-4" />}
                    </button>
                  )}
                </div>
              </div>

              <div className="space-y-3 rounded-lg border border-[var(--border-subtle)] p-3">
                <ToggleRow
                  title="Show conversions"
                  description="Upcoming: lead and sale data is not available yet"
                  checked={false}
                  onChange={() => undefined}
                  disabled
                />
                <div className="border-t border-[var(--border-subtle)]" />
                <ToggleRow
                  title="Allow search engine indexing"
                  description="Let Google and others index this dashboard"
                  checked={doIndex}
                  onChange={setDoIndex}
                />
              </div>

              </div>

              <DialogFooter className="gap-2 border-t border-[var(--border-subtle)] pt-4">
                <Button
                  type="button"
                  variant="outline"
                  onClick={closeDialog}
                  disabled={isSaving}
                >
                  Cancel
                </Button>
                <Button
                  type="submit"
                  disabled={isSaving}
                  className="bg-[var(--brand)] hover:bg-[var(--brand-hover)]"
                >
                  {isSaving && <IconLoader2 className="h-4 w-4 mr-2 animate-spin" />}
                  {editingId ? "Save changes" : "Create dashboard"}
                </Button>
              </DialogFooter>
            </form>
          </DialogContent>
        </Dialog>
        </div>
      </div>

      {/* Search */}
      {dashboards.length > 0 && (
        <div className="relative max-w-sm">
          <IconSearch className="absolute left-3 top-1/2 -translate-y-1/2 h-4 w-4 text-[var(--text-300)]" aria-hidden="true" />
          <Input
            aria-label="Search dashboards by name or ID"
            placeholder="Search dashboards"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            className="pl-9 pr-8 h-9"
          />
          {search && (
            <button
              type="button"
              onClick={() => setSearch("")}
              aria-label="Clear search"
              className="absolute right-2.5 top-1/2 -translate-y-1/2 text-[var(--text-300)] hover:text-[var(--text-100)] transition-colors"
            >
              <IconX className="h-3.5 w-3.5" />
            </button>
          )}
        </div>
      )}

      {/* Body */}
      {isLoading || (!workspaceId && !data) ? (
        <DashboardsSkeleton />
      ) : loadFailed ? (
        <Card role="alert" className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.4)]">
          <CardContent className="px-6 py-12">
            <div className="mx-auto max-w-md text-center space-y-4">
              <div className="mx-auto h-12 w-12 rounded-2xl bg-[var(--bg-overlay)] flex items-center justify-center">
                <IconAlertTriangle className="h-6 w-6 text-[var(--text-300)]" />
              </div>
              <div className="space-y-1.5">
                <h3 className="text-base font-semibold">Couldn&apos;t load your dashboards</h3>
                <p className="text-sm text-[var(--text-300)]">
                  Check your connection and try again. Your dashboards and their links are not affected.
                </p>
              </div>
              <Button variant="outline" className="gap-1.5" disabled={isFetching} onClick={() => { void refetch(); }}>
                <IconRefresh className={cn("h-4 w-4", isFetching && "animate-spin")} /> Try again
              </Button>
            </div>
          </CardContent>
        </Card>
      ) : dashboards.length === 0 ? (
        <EmptyState onCreate={() => setDialogOpen(true)} />
      ) : filtered.length === 0 ? (
        <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.4)]">
          <CardContent className="py-10 text-center">
            <p className="text-sm font-medium">No dashboards match &ldquo;{search}&rdquo;</p>
            <Button variant="outline" size="sm" className="mt-3" onClick={() => setSearch("")}>
              Clear search
            </Button>
          </CardContent>
        </Card>
      ) : (
        <div className="space-y-2.5">
          {filtered.map((d, idx) => (
            <motion.div
              key={d.id}
              initial={{ opacity: 0, y: 4 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ delay: Math.min(idx * 0.025, 0.2) }}
            >
              <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)] hover:border-[var(--brand-border)] transition-colors">
                <CardContent className="flex flex-col gap-3 sm:flex-row sm:items-center sm:gap-4 py-4">
                  <div className="flex items-center gap-3 min-w-0 flex-1">
                    <div className="h-9 w-9 rounded-lg bg-[var(--brand-subtle)] flex items-center justify-center shrink-0">
                      <IconChartBar className="h-4 w-4 text-[var(--brand)]" />
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-2 flex-wrap">
                        {d.name ? (
                          <span className="text-sm font-semibold text-[var(--text-100)] truncate">
                            {d.name}
                          </span>
                        ) : (
                          <code className="text-sm font-mono text-[var(--text-100)] truncate">
                            /d/{d.id.slice(0, 12)}…
                          </code>
                        )}
                        {d.hasPassword ? (
                          <Badge variant="secondary" className="text-[11px] gap-1">
                            <IconLock className="h-3 w-3" /> Protected
                          </Badge>
                        ) : (
                          <Badge variant="secondary" className="text-[11px] gap-1">
                            <IconWorld className="h-3 w-3" /> Public
                          </Badge>
                        )}
                        {d.showConversions && (
                          <Badge variant="secondary" className="text-[11px]">Conversions</Badge>
                        )}
                        {d.doIndex && (
                          <Badge variant="secondary" className="text-[11px]">Indexed</Badge>
                        )}
                        {d.linkId && (
                          <Badge variant="secondary" className="text-[11px] gap-1">
                            <IconLink className="h-3 w-3" /> Link-scoped
                          </Badge>
                        )}
                      </div>
                      <p className="text-xs text-[var(--text-300)] mt-1">
                        Created {formatDistanceToNow(new Date(d.createdAt), { addSuffix: true })}
                      </p>
                    </div>
                  </div>

                  <div className="flex items-center justify-end gap-1 shrink-0 border-t border-[var(--border-subtle)] pt-2.5 sm:border-0 sm:pt-0">
                    <Button
                      variant="ghost" size="sm"
                      onClick={() => { void copyLink(d.id); }}
                      aria-label={copiedId === d.id ? `Copied link to ${dashboardLabel(d)}` : `Copy link to ${dashboardLabel(d)}`}
                      className="h-8 gap-1.5"
                    >
                      {copiedId === d.id ? (
                        <>
                          <IconCheck className="h-4 w-4 text-[var(--success)]" />
                          <span className="text-xs">Copied</span>
                        </>
                      ) : (
                        <>
                          <IconCopy className="h-4 w-4" />
                          <span className="text-xs">Copy link</span>
                        </>
                      )}
                    </Button>
                    <Button variant="ghost" size="icon" className="h-8 w-8" asChild>
                      <a href={dashboardHref(d.id)} target="_blank" rel="noreferrer" aria-label={`Open ${dashboardLabel(d)} in a new tab`}>
                        <IconExternalLink className="h-4 w-4" />
                      </a>
                    </Button>
                    <Button
                      variant="ghost" size="icon"
                      className="h-8 w-8 text-[var(--text-300)] hover:text-[var(--text-100)]"
                      onClick={() => openEdit(d)}
                      aria-label={`Edit ${dashboardLabel(d)}`}
                    >
                      <IconPencil className="h-4 w-4" />
                    </Button>
                    <Button
                      variant="ghost" size="icon"
                      className="h-8 w-8 text-[var(--text-300)] hover:text-[var(--danger)]"
                      onClick={() => setPendingDelete(d)}
                      aria-label={`Delete ${dashboardLabel(d)}`}
                    >
                      <IconTrash className="h-4 w-4" />
                    </Button>
                  </div>
                </CardContent>
              </Card>
            </motion.div>
          ))}
        </div>
      )}

      {/* The shared dialog waits for the request and stays open if it fails.
          The Radix action closed the dialog on click, so the spinner never
          showed and a failure left only a toast. */}
      <ConfirmationDialog
        open={!!pendingDelete}
        onOpenChange={(open) => { if (!open) setPendingDelete(null); }}
        title="Delete dashboard?"
        description={
          <>
            {pendingDelete?.name ? <>&ldquo;{pendingDelete.name}&rdquo; and its </> : "The "}
            shareable link <code className="font-mono">/d/{pendingDelete?.id.slice(0, 12)}…</code> will stop working immediately.
            This cannot be undone.
          </>
        }
        confirmLabel="Delete"
        variant="destructive"
        onConfirm={async () => {
          if (pendingDelete) await deleteMutation.mutateAsync(pendingDelete.id);
        }}
      />
    </div>
    </UpgradeGate>
  );
}

function ToggleRow({
  title, description, checked, onChange, disabled,
}: {
  title: string;
  description: string;
  checked: boolean;
  onChange: (v: boolean) => void;
  disabled?: boolean;
}) {
  return (
    <label className="flex items-center justify-between gap-4 cursor-pointer">
      <div className="space-y-0.5">
        <p className="text-sm font-medium">{title}</p>
        <p className="text-xs text-[var(--text-300)] leading-relaxed">{description}</p>
      </div>
      <Switch checked={checked} onCheckedChange={onChange} disabled={disabled} />
    </label>
  );
}

function DashboardsSkeleton() {
  return (
    <div className="space-y-2.5">
      {Array.from({ length: 3 }).map((_, i) => (
        <Card key={i} className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
          <CardContent className="flex items-center gap-3 py-4">
            <div className="h-9 w-9 rounded-lg bg-[var(--bg-overlay)] shimmer" />
            <div className="flex-1 space-y-1.5">
              <div className="h-3.5 w-48 rounded bg-[var(--bg-overlay)] shimmer" />
              <div className="h-2.5 w-32 rounded bg-[var(--bg-overlay)] shimmer" />
            </div>
            <div className="h-7 w-24 rounded bg-[var(--bg-overlay)] shimmer" />
          </CardContent>
        </Card>
      ))}
    </div>
  );
}

function EmptyState({ onCreate }: { onCreate: () => void }) {
  return (
    <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.4)]">
      <CardContent className="px-6 py-12">
        <div className="mx-auto max-w-md text-center space-y-4">
          <div className="mx-auto h-12 w-12 rounded-2xl bg-[var(--brand-subtle)] flex items-center justify-center">
            <IconChartBar className="h-6 w-6 text-[var(--brand)]" />
          </div>
          <div className="space-y-1.5">
            <h3 className="text-base font-semibold">No shared dashboards yet</h3>
            <p className="text-sm text-[var(--text-300)]">
              Create a public link to share live analytics with a client, or password-protect it for sensitive metrics.
            </p>
          </div>
          <Button onClick={onCreate} className="bg-[var(--brand)] hover:bg-[var(--brand-hover)] gap-1.5">
            <IconPlus className="h-4 w-4" /> Create your first dashboard
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}
