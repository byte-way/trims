"use client";

import { useMemo, useState } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { motion } from "framer-motion";
import { formatDistanceToNow } from "date-fns";
import { useAppStore } from "@/lib/store";
import { apiFetch, ApiError } from "@/lib/api";
import { toast } from "sonner";
import {
  IconAlertTriangle, IconArrowRight, IconBolt, IconCircleCheck, IconClock, IconInfoCircle, IconLoader2,
  IconPlus, IconTarget, IconTrash, IconToggleLeft, IconToggleRight,
} from "@tabler/icons-react";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent,
  AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger,
} from "@/components/ui/dialog";
import { cn } from "@/lib/utils";
import { useFeature } from "@/lib/hooks/use-plan-features";
import { ProBadge, useUpgrade } from "@/components/billing/premium-lock";

interface Workflow {
  id: string;
  name: string;
  description?: string;
  trigger: string;
  action: string;
  actionData?: unknown;
  enabled: boolean;
  createdAt: string;
}

// Trigger / action catalogs

// Workflows run from events.Dispatch (events.OnDispatch = workflows.Execute in
// internal/app), and only link.created, lead.created and sale.created are ever
// dispatched with a trigger the API accepts. The other four were offered too,
// so people created "Active" workflows that could never run.
const TRIGGERS = [
  { value: "link.created",     label: "Link Created",     desc: "Fires whenever a new link is created", fires: true },
  { value: "link.clicked",     label: "Link Clicked",     desc: "Fires on every click (after bot filtering)", fires: false },
  { value: "link.expired",     label: "Link Expired",     desc: "Fires when a link's expiration date passes", fires: false },
  { value: "customer.created", label: "Customer Created", desc: "Fires when a new customer is created", fires: false },
  { value: "click.threshold",  label: "Click Threshold",  desc: "Fires when a link crosses a click target", fires: false },
];
// Only triggers that fire can be picked for a new workflow; the rest
// stay above so existing workflows still show a readable name.
const CREATE_TRIGGERS = TRIGGERS.filter((t) => t.fires);
const triggerFires = (t: string) => TRIGGERS.find((x) => x.value === t)?.fires ?? true;

// These act on the event's linkId, which only link events carry. Lead and sale
// events have no link, so the action did nothing.
const LINK_ACTIONS = new Set(["tag_link", "archive_link", "disable_link"]);

const ACTIONS = [
  { value: "create_notification", label: "Create Notification" },
  { value: "send_webhook",        label: "Send Webhook" },
  { value: "send_slack",          label: "Send Slack Message" },
  { value: "send_email",          label: "Send Email" },
  { value: "tag_link",            label: "Tag Link" },
  { value: "archive_link",        label: "Archive Link" },
  { value: "disable_link",        label: "Disable Link" },
];

// Action data field definitions

type FieldDef =
  | { type: "text";     key: string; label: string; placeholder?: string; required?: boolean; help?: string }
  | { type: "url";      key: string; label: string; placeholder?: string; required?: boolean; help?: string }
  | { type: "secret";   key: string; label: string; placeholder?: string; required?: boolean; help?: string }
  | { type: "textarea"; key: string; label: string; placeholder?: string; required?: boolean; help?: string };

const ACTION_FIELDS: Record<string, FieldDef[]> = {
  create_notification: [
    { type: "text",     key: "title",   label: "Title",   placeholder: "New sale!", required: true },
    { type: "textarea", key: "message", label: "Message", placeholder: "Customer {{customerId}} just bought.", help: "Supports {{field}} placeholders from the event payload (e.g. shortCode, customerId, amount)." },
  ],
  send_webhook: [
    { type: "url",    key: "url",    label: "Webhook URL", placeholder: "https://api.example.com/hook", required: true },
    { type: "secret", key: "secret", label: "Secret (optional)", placeholder: "for HMAC signature", help: "If set, the request includes a Trims-Signature header (HMAC-SHA256)." },
  ],
  send_slack: [
    { type: "url",      key: "url",  label: "Slack Webhook URL", placeholder: "https://hooks.slack.com/services/...", required: true },
    { type: "textarea", key: "text", label: "Message", placeholder: "New {{type}} on {{shortCode}}", help: "Supports {{field}} placeholders." },
  ],
  send_email: [
    // performSendEmail only mails a workspace member; any other address is
    // ignored and every member is emailed instead (it must not be an open relay).
    { type: "text",     key: "to",      label: "Recipient",  placeholder: "teammate@yourcompany.com", required: true, help: "Use the email of a member of this workspace. Any other address is ignored and every member gets the email instead." },
    { type: "text",     key: "subject", label: "Subject",    placeholder: "New conversion", required: true },
    { type: "textarea", key: "body",    label: "Body",       placeholder: "Customer {{customerId}} converted.", help: "Supports {{field}} placeholders." },
  ],
  tag_link: [
    { type: "text", key: "tagName", label: "Tag", placeholder: "high-value", required: true, help: "Tag is created if it doesn't exist." },
  ],
  archive_link: [],
  disable_link: [],
};

// KPI tile

function KpiTile({ label, value, icon: Icon, accent }: {
  label: string; value: string | number; icon: React.ComponentType<{ className?: string }>; accent: string;
}) {
  return (
    <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
      <CardContent className="p-4">
        <div className="flex items-center justify-between gap-2">
          <span className="text-[11px] font-medium uppercase tracking-[0.07em] leading-tight text-[var(--text-300)] min-w-0 flex-1">{label}</span>
          <Icon className={cn("h-4 w-4 shrink-0", accent)} />
        </div>
        <div className="mt-1.5 text-[22px] font-semibold tabular-nums leading-tight text-[var(--text-100)]">{value}</div>
      </CardContent>
    </Card>
  );
}

export default function WorkflowsPage() {
  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id;
  const queryClient = useQueryClient();
  const canWorkflows = useFeature("workflows");
  const openUpgrade = useUpgrade();
  const [showCreate, setShowCreate] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<Workflow | null>(null);

  const { data, isLoading: queryLoading, isError, error, refetch, isFetching } = useQuery({
    queryKey: ["workflows", workspaceId],
    queryFn: () => apiFetch<{ workflows: Workflow[] }>(`/api/workflows?workspaceId=${encodeURIComponent(workspaceId ?? "")}`),
    enabled: !!workspaceId,
  });
  // Disabled until the workspace hydrates; TanStack v5 reports isLoading=false
  // then, so "No workflows yet" waits for real data.
  const isLoading = !workspaceId || queryLoading;
  const workflows = data?.workflows || [];

  const stats = useMemo(() => {
    const total = workflows.length;
    const active = workflows.filter((w) => w.enabled).length;
    const paused = total - active;
    const distinctTriggers = new Set(workflows.map((w) => w.trigger)).size;
    return { total, active, paused, distinctTriggers };
  }, [workflows]);

  const toggleMutation = useMutation({
    mutationFn: ({ id, enabled }: { id: string; enabled: boolean }) =>
      apiFetch(`/api/workflows/${id}`, { method: "PATCH", body: JSON.stringify({ enabled }) }),
    onSuccess: (_, vars) => {
      queryClient.invalidateQueries({ queryKey: ["workflows"] });
      toast.success(vars.enabled ? "Workflow resumed" : "Workflow paused");
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : "Failed to update workflow"),
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) => apiFetch(`/api/workflows/${id}`, { method: "DELETE" }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["workflows"] });
      toast.success("Workflow deleted");
      setDeleteTarget(null);
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : "Failed to delete workflow"),
  });

  const triggerLabel = (t: string) => TRIGGERS.find((x) => x.value === t)?.label || t;
  const actionLabel  = (a: string) => ACTIONS.find((x)  => x.value === a)?.label  || a;

  const handleCreateClick = () => {
    if (!canWorkflows) { openUpgrade({ feature: "workflows", requiredPlan: "pro" }); return; }
    setShowCreate(true);
  };

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <h1 className="hidden md:flex text-2xl font-bold tracking-tight items-center gap-2">
            Workflows
            {!canWorkflows && <ProBadge />}
          </h1>
          <p className="hidden md:block text-sm text-[var(--text-300)] mt-1 line-clamp-2 md:line-clamp-none">
            Automate side-effects when events fire in your workspace.
          </p>
        </div>
        <Button
          onClick={handleCreateClick}
          aria-label={canWorkflows ? "New workflow" : "New workflow (Pro plan required)"}
          className="h-9 gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] px-3 shrink-0"
        >
          <IconPlus className="h-4 w-4" />
          <span className="hidden sm:inline">New Workflow</span>
        </Button>
      </div>

      {/* Stats */}
      {!isLoading && !isError && workflows.length > 0 && (
        <div className="grid gap-3 grid-cols-2 lg:grid-cols-4">
          <KpiTile label="Total" value={stats.total} icon={IconBolt} accent="text-[var(--brand)]" />
          <KpiTile label="Active" value={stats.active} icon={IconCircleCheck} accent="text-[var(--success)]" />
          <KpiTile label="Paused" value={stats.paused} icon={IconClock} accent="text-[var(--warning)]" />
          <KpiTile label="Triggers in use" value={stats.distinctTriggers} icon={IconTarget} accent="text-[var(--accent)]" />
        </div>
      )}

      <CreateWorkflowDialog open={showCreate} onOpenChange={setShowCreate} workspaceId={workspaceId ?? ""} />

      {/* List */}
      {isLoading ? (
        <ListSkeleton />
      ) : isError && !data ? (
        /* A failed request must not read "No workflows yet". */
        <Card role="alert" className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.4)]">
          <CardContent className="flex flex-col items-center gap-3 px-6 py-10 text-center">
            <p className="text-sm font-semibold text-[var(--text-100)]">Couldn&apos;t load workflows.</p>
            {error instanceof Error && error.message && (
              <p className="max-w-md text-xs text-[var(--text-300)]">{error.message}</p>
            )}
            <Button variant="outline" size="sm" onClick={() => refetch()} disabled={isFetching} className="gap-1.5">
              {isFetching && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
              Retry
            </Button>
          </CardContent>
        </Card>
      ) : workflows.length === 0 ? (
        <EmptyState onCreate={handleCreateClick} locked={!canWorkflows} />
      ) : (
        <div className="space-y-3">
          {workflows.map((wf, idx) => (
            <motion.div
              key={wf.id}
              initial={{ opacity: 0, y: 4 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ delay: Math.min(idx * 0.025, 0.2) }}
            >
              <WorkflowCard
                wf={wf}
                triggerLabel={triggerLabel(wf.trigger)}
                actionLabel={actionLabel(wf.action)}
                toggling={toggleMutation.isPending && toggleMutation.variables?.id === wf.id}
                onToggle={() => toggleMutation.mutate({ id: wf.id, enabled: !wf.enabled })}
                onDelete={() => setDeleteTarget(wf)}
              />
            </motion.div>
          ))}
        </div>
      )}

      {/* Delete dialog */}
      <AlertDialog
        open={!!deleteTarget}
        onOpenChange={(open) => { if (!open && !deleteMutation.isPending) setDeleteTarget(null); }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete workflow?</AlertDialogTitle>
            <AlertDialogDescription>
              &ldquo;{deleteTarget?.name}&rdquo; will stop firing immediately. This cannot be undone.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleteMutation.isPending}>Cancel</AlertDialogCancel>
            <AlertDialogAction
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
              disabled={deleteMutation.isPending}
              onClick={(e) => {
                // Stay open until the request finishes; onSuccess closes it.
                e.preventDefault();
                if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
              }}
            >
              {deleteMutation.isPending && <IconLoader2 className="mr-2 h-4 w-4 animate-spin" />}
              Delete
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

// Workflow card

function WorkflowCard({
  wf, triggerLabel, actionLabel, toggling, onToggle, onDelete,
}: {
  wf: Workflow; triggerLabel: string; actionLabel: string; toggling: boolean;
  onToggle: () => void; onDelete: () => void;
}) {
  // Workflows created before the trigger list was trimmed can never run. Say so
  // instead of showing them as plain "Active".
  const neverRuns = !triggerFires(wf.trigger)
    ? `This workflow never runs: Trims doesn't send ${triggerLabel} events yet.`
    : LINK_ACTIONS.has(wf.action) && !wf.trigger.startsWith("link.")
      ? `This workflow never runs: ${actionLabel} needs a link, and ${triggerLabel} events don't include one.`
      : null;
  return (
    <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)] transition-colors hover:border-[var(--border-default)]">
      <CardContent className="flex items-center gap-3 p-4">
        <div className={cn(
          "flex h-9 w-9 shrink-0 items-center justify-center rounded-lg",
          wf.enabled ? "bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]" : "bg-[var(--bg-overlay)] text-[var(--text-400)]"
        )}>
          <IconBolt className="h-4 w-4" />
        </div>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2 flex-wrap">
            <p className="text-sm font-medium text-[var(--text-100)] truncate">{wf.name}</p>
            <Badge
              variant="outline"
              className={cn(
                "text-[11px] gap-1",
                wf.enabled
                  ? "text-[var(--success)] border-emerald-500/30 bg-emerald-500/10"
                  : "text-[var(--text-400)] border-[var(--border-subtle)]"
              )}
            >
              {wf.enabled ? "Active" : "Paused"}
            </Badge>
          </div>
          <div className="mt-1 flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[12px] text-[var(--text-300)]">
            <Badge variant="secondary" className="font-mono text-[11px]">{triggerLabel}</Badge>
            <IconArrowRight className="h-3 w-3 text-[var(--text-400)] shrink-0" />
            <Badge variant="secondary" className="font-mono text-[11px]">{actionLabel}</Badge>
            <span className="whitespace-nowrap">· Created {formatDistanceToNow(new Date(wf.createdAt), { addSuffix: true })}</span>
          </div>
          {wf.description && (
            <p className="mt-1 text-xs text-[var(--text-300)] truncate">{wf.description}</p>
          )}
          {neverRuns && (
            <p className="mt-1 flex items-start gap-1.5 text-xs text-[var(--warning)]">
              <IconAlertTriangle className="mt-px h-3.5 w-3.5 shrink-0" aria-hidden="true" />
              {neverRuns}
            </p>
          )}
        </div>
        <div className="flex items-center gap-1 shrink-0">
          <Button
            variant="ghost"
            size="icon"
            className="h-8 w-8"
            onClick={onToggle}
            disabled={toggling}
            title={wf.enabled ? "Pause" : "Resume"}
            aria-label={wf.enabled ? `Pause workflow ${wf.name}` : `Resume workflow ${wf.name}`}
          >
            {toggling
              ? <IconLoader2 className="h-4 w-4 animate-spin" />
              : wf.enabled
                ? <IconToggleRight className="h-5 w-5 text-[var(--brand)]" />
                : <IconToggleLeft className="h-5 w-5 text-[var(--text-400)]" />}
          </Button>
          <Button
            variant="ghost"
            size="icon"
            className="h-8 w-8 text-[var(--text-300)] hover:text-destructive"
            onClick={onDelete}
            aria-label={`Delete workflow ${wf.name}`}
          >
            <IconTrash className="h-4 w-4" />
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}

// Create dialog

function CreateWorkflowDialog({
  open, onOpenChange, workspaceId,
}: { open: boolean; onOpenChange: (v: boolean) => void; workspaceId: string }) {
  const queryClient = useQueryClient();
  const openUpgrade = useUpgrade();

  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [trigger, setTrigger] = useState("");
  const [action, setAction] = useState("");
  const [actionData, setActionData] = useState<Record<string, string>>({});
  // Problems shown under each field (keys: name, trigger, action, or an action field key).
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});

  const fields = useMemo(() => ACTION_FIELDS[action] ?? [], [action]);
  const hasInput = !!(name || description || trigger || action || Object.values(actionData).some(Boolean));

  const reset = () => {
    setName(""); setDescription(""); setTrigger(""); setAction(""); setActionData({}); setFieldErrors({});
  };
  const clearError = (key: string) =>
    setFieldErrors((prev) => {
      if (!(key in prev)) return prev;
      const next = { ...prev };
      delete next[key];
      return next;
    });

  const validate = () => {
    const errs: Record<string, string> = {};
    if (!name.trim()) errs.name = "Give the workflow a name.";
    if (!trigger) errs.trigger = "Choose the event that starts it.";
    if (!action) errs.action = "Choose what it should do.";
    if (action && LINK_ACTIONS.has(action) && trigger && !trigger.startsWith("link.")) {
      errs.action = "This action needs a link. Lead and sale events don't include one, so pick a link trigger.";
    }
    for (const f of fields) {
      const v = (actionData[f.key] ?? "").trim();
      if (f.required && !v) { errs[f.key] = `${f.label} is required.`; continue; }
      if (v && f.type === "url") {
        try {
          const u = new URL(v);
          if (u.protocol !== "https:" && u.protocol !== "http:") throw new Error("scheme");
        } catch {
          errs[f.key] = "Enter a full URL, like https://example.com/hook.";
        }
      }
      if (v && f.key === "to" && !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(v)) {
        errs[f.key] = "Enter an email address.";
      }
    }
    setFieldErrors(errs);
    return Object.keys(errs).length === 0;
  };

  const createMutation = useMutation({
    mutationFn: async () => {
      const validated: Record<string, string> = {};
      for (const f of fields) {
        const v = (actionData[f.key] ?? "").trim();
        if (v !== "") validated[f.key] = v;
      }
      return apiFetch("/api/workflows", {
        method: "POST",
        body: JSON.stringify({
          workspaceId,
          name,
          description: description || undefined,
          trigger,
          action,
          actionData: validated,
        }),
      });
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["workflows"] });
      toast.success("Workflow created");
      reset();
      onOpenChange(false);
    },
    onError: (err: unknown) => {
      if (err instanceof ApiError) {
        const body = err.body as { code?: string; error?: string; feature?: string; requiredPlan?: string } | null;
        if (body?.code === "upgrade_required") {
          onOpenChange(false);
          openUpgrade({ feature: body.feature || "workflows", requiredPlan: body.requiredPlan || "pro", message: body.error });
          return;
        }
        toast.error(body?.error || err.message);
        return;
      }
      toast.error(err instanceof Error ? err.message : "Failed to create workflow");
    },
  });

  const handleCreate = () => {
    if (!validate()) return;
    createMutation.mutate();
  };

  const errorFor = (key: string) =>
    fieldErrors[key] ? (
      <p id={`wf-${key}-error`} role="alert" className="text-[12px] text-[var(--danger)]">{fieldErrors[key]}</p>
    ) : null;
  const describedBy = (key: string) => (fieldErrors[key] ? `wf-${key}-error` : undefined);

  return (
    // Closing keeps the draft; the form is cleared only after a successful create.
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        className="max-h-[90vh] overflow-y-auto sm:max-w-lg"
        // A stray click outside must not throw away a half-filled form.
        onInteractOutside={(e) => { if (hasInput) e.preventDefault(); }}
      >
        <DialogHeader>
          <DialogTitle>Create workflow</DialogTitle>
          <DialogDescription>Run an automated action when an event happens in this workspace.</DialogDescription>
        </DialogHeader>

        <div className="space-y-5 py-2">
          <div className="space-y-2">
            <Label htmlFor="wf-name">Name</Label>
            <Input
              id="wf-name"
              placeholder="e.g. Slack notification on sale"
              value={name}
              onChange={(e) => { setName(e.target.value); clearError("name"); }}
              aria-invalid={!!fieldErrors.name}
              aria-describedby={describedBy("name")}
              autoFocus
            />
            {errorFor("name")}
          </div>

          <div className="space-y-2">
            <Label htmlFor="wf-description">Description <span className="text-[var(--text-300)]">(optional)</span></Label>
            <Input
              id="wf-description"
              placeholder="What does this workflow do?"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
            />
          </div>

          <div className="grid gap-3 sm:grid-cols-2">
            <div className="space-y-2">
              <Label htmlFor="wf-trigger">When this happens…</Label>
              <Select value={trigger} onValueChange={(v) => { setTrigger(v); clearError("trigger"); clearError("action"); }}>
                <SelectTrigger id="wf-trigger" aria-invalid={!!fieldErrors.trigger} aria-describedby={describedBy("trigger")}>
                  <SelectValue placeholder="Select trigger" />
                </SelectTrigger>
                <SelectContent>
                  {CREATE_TRIGGERS.map((t) => (
                    <SelectItem key={t.value} value={t.value}>{t.label}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
              {errorFor("trigger")}
              {trigger && (
                <p className="text-[12px] text-[var(--text-300)] leading-snug">
                  {TRIGGERS.find((t) => t.value === trigger)?.desc}
                </p>
              )}
            </div>
            <div className="space-y-2">
              <Label htmlFor="wf-action">Do this…</Label>
              <Select
                value={action}
                onValueChange={(v) => { setAction(v); setActionData({}); setFieldErrors({}); }}
              >
                <SelectTrigger id="wf-action" aria-invalid={!!fieldErrors.action} aria-describedby={describedBy("action")}>
                  <SelectValue placeholder="Select action" />
                </SelectTrigger>
                <SelectContent>
                  {ACTIONS.map((a) => (
                    <SelectItem key={a.value} value={a.value}>{a.label}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
              {errorFor("action")}
            </div>
          </div>

          {action && fields.length > 0 && (
            <div className="rounded-lg border border-[var(--border-subtle)] bg-[rgba(var(--bg-overlay-rgb),0.3)] p-3 space-y-3">
              <p className="text-[12px] font-medium uppercase tracking-wide text-[var(--text-300)]">
                Action configuration
              </p>
              {fields.map((f) => (
                <ActionField
                  key={f.key}
                  def={f}
                  value={actionData[f.key] ?? ""}
                  error={fieldErrors[f.key]}
                  onChange={(v) => { setActionData((prev) => ({ ...prev, [f.key]: v })); clearError(f.key); }}
                />
              ))}
            </div>
          )}
          {action && fields.length === 0 && (
            <p className="rounded-md border border-[var(--border-subtle)] bg-[rgba(var(--bg-overlay-rgb),0.3)] px-3 py-2 text-[12px] text-[var(--text-300)] flex items-center gap-2">
              <IconInfoCircle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
              This action uses the link from the event and needs no extra settings. It only runs for link triggers.
            </p>
          )}
        </div>

        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button
            onClick={handleCreate}
            disabled={createMutation.isPending}
            className="bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]"
          >
            {createMutation.isPending && <IconLoader2 className="h-4 w-4 animate-spin mr-1.5" />}
            Create
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function ActionField({ def, value, error, onChange }: {
  def: FieldDef; value: string; error?: string; onChange: (v: string) => void;
}) {
  const id = `wf-field-${def.key}`;
  const helpId = def.help ? `${id}-help` : undefined;
  const errorId = error ? `${id}-error` : undefined;
  const describedBy = [errorId, helpId].filter(Boolean).join(" ") || undefined;
  return (
    <div className="space-y-1.5">
      <Label htmlFor={id} className="text-xs">
        {def.label} {def.required && <span className="text-destructive" aria-hidden="true">*</span>}
      </Label>
      {def.type === "textarea" ? (
        <Textarea
          id={id}
          placeholder={def.placeholder}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          rows={3}
          className="text-sm"
          aria-required={def.required || undefined}
          aria-invalid={!!error}
          aria-describedby={describedBy}
        />
      ) : (
        <Input
          id={id}
          type={def.type === "secret" ? "password" : def.type === "url" ? "url" : "text"}
          placeholder={def.placeholder}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          className="text-sm"
          autoComplete={def.type === "secret" ? "new-password" : "off"}
          aria-required={def.required || undefined}
          aria-invalid={!!error}
          aria-describedby={describedBy}
        />
      )}
      {error && <p id={errorId} role="alert" className="text-[12px] text-[var(--danger)]">{error}</p>}
      {def.help && <p id={helpId} className="text-[11px] text-[var(--text-300)] leading-snug">{def.help}</p>}
    </div>
  );
}

// Empty state

function EmptyState({ onCreate, locked }: { onCreate: () => void; locked: boolean }) {
  return (
    <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.4)]">
      <CardContent className="px-5 py-8 md:py-10">
        <div className="mx-auto max-w-sm text-center space-y-3">
          <div className="mx-auto h-11 w-11 rounded-2xl bg-[rgba(var(--brand-rgb),0.1)] flex items-center justify-center">
            <IconBolt className="h-5 w-5 text-[var(--brand)]" />
          </div>
          <div className="space-y-1">
            <h3 className="text-base font-semibold">No workflows yet</h3>
            <p className="text-sm text-[var(--text-300)]">
              Trigger actions automatically when events fire, no code required.
            </p>
          </div>
          <Button onClick={onCreate} className="h-9 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] gap-1.5">
            <IconPlus className="h-4 w-4" /> Create workflow
            {locked && <ProBadge tone="onBrand" className="ml-1" />}
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}

function ListSkeleton() {
  return (
    <div className="space-y-3">
      {Array.from({ length: 3 }).map((_, i) => (
        <Card key={i} className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
          <CardContent className="flex items-center gap-3 py-4">
            <Skeleton className="h-9 w-9 rounded-lg" />
            <div className="flex-1 space-y-2">
              <Skeleton className="h-3.5 w-40" />
              <Skeleton className="h-2.5 w-56" />
            </div>
            <Skeleton className="h-8 w-8" />
          </CardContent>
        </Card>
      ))}
    </div>
  );
}
