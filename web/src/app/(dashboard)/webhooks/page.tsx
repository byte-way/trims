"use client"

import { useMemo, useState } from "react"
import { useForm } from "react-hook-form"
import { zodResolver } from "@hookform/resolvers/zod"
import { z } from "zod"
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { motion } from "framer-motion"
import { formatDistanceToNow } from "date-fns"
import { toast } from "sonner"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Card, CardContent } from "@/components/ui/card"
import { Badge } from "@/components/ui/badge"
import { Checkbox } from "@/components/ui/checkbox"
import { Switch } from "@/components/ui/switch"
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog"
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent,
  AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { Skeleton } from "@/components/ui/skeleton"
import {
  IconActivity, IconAlertTriangle, IconBolt, IconCheck, IconChevronDown, IconChevronUp, IconCircleCheck,
  IconCircleX, IconClock, IconCopy, IconExternalLink, IconLoader2, IconPercentage,
  IconPlayerPlay, IconPlus, IconTrash, IconWebhook,
} from "@tabler/icons-react"
import { cn } from "@/lib/utils"
import { api, ApiError } from "@/lib/api"
import { safeHref } from "@/lib/safe-url"
import { useWorkspaceStore } from "@/lib/store/workspace-store"
import { useFeature } from "@/lib/hooks/use-plan-features"
import { ProBadge, useUpgrade } from "@/components/billing/premium-lock"
import { useDateFormat } from "@/lib/hooks/use-date-format";

interface WebhookDelivery {
  id: string
  timestamp: string
  event: string
  status: "success" | "failed"
  status_code: number
  duration_ms: number
}

interface WebhookConfig {
  id: string
  url: string
  events: string[]
  active: boolean
  // Set by the server after repeated failed deliveries; nothing is sent until
  // it is re-enabled (PATCH active=true clears it).
  disabled?: boolean
  failure_count?: number
  created_at: string
  last_triggered_at: string | null
  deliveries: WebhookDelivery[]
}

// Form + event catalog

const webhookSchema = z.object({
  // Same rule as the server (internal/webhooks/handlers.go): https, or
  // http://localhost for local development.
  url: z.string().trim().url("Enter a full URL, like https://example.com/webhooks")
    .refine((u) => u.startsWith("https://") || u.startsWith("http://localhost"), "Webhook URLs must start with https://"),
  events: z.array(z.string()).min(1, "Select at least one event"),
})

type WebhookFormData = z.infer<typeof webhookSchema>

// Exactly the events the server emits and accepts (SupportedEvents in
// internal/events/dispatcher.go). It rejects anything else with a 400.
const EVENTS = [
  { id: "link.created", label: "Link created", description: "When a new link is created" },
  { id: "link.updated", label: "Link updated", description: "When a link is changed" },
  { id: "link.deleted", label: "Link deleted", description: "When a link is deleted" },
]

// KPI tile (shared visual)

function StatCell({ label, value, icon: Icon, accent }: {
  label: string; value: string | number; icon: React.ComponentType<{ className?: string }>; accent: string;
}) {
  return (
    <div className="flex items-center gap-2.5 bg-[rgba(var(--bg-elevated-rgb),0.6)] px-3.5 py-3">
      <div className={cn("flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-[var(--bg-overlay)]", accent)}>
        <Icon className="h-4 w-4" />
      </div>
      <div className="min-w-0">
        <p className="text-[11px] font-medium uppercase tracking-[0.07em] text-[var(--text-300)] leading-none">{label}</p>
        <p className="mt-1 text-base font-semibold tabular-nums leading-none text-[var(--text-100)] truncate">{value}</p>
      </div>
    </div>
  );
}

export default function WebhooksPage() {
  const queryClient = useQueryClient()
  const activeWorkspace = useWorkspaceStore((s) => s.activeWorkspace)
  const workspaceId = activeWorkspace?.id ?? ""
  const canWebhooks = useFeature("api_access")
  const openUpgrade = useUpgrade()

  const [showAddModal, setShowAddModal] = useState(false)
  const [showDeleteDialog, setShowDeleteDialog] = useState(false)
  const [selectedWebhook, setSelectedWebhook] = useState<WebhookConfig | null>(null)
  const [expandedWebhook, setExpandedWebhook] = useState<string | null>(null)
  // The signing secret is returned once, by the create response only.
  const [createdSecret, setCreatedSecret] = useState<string | null>(null)
  const [secretCopied, setSecretCopied] = useState(false)
  const [confirmCloseSecret, setConfirmCloseSecret] = useState(false)

  const { data, isLoading: queryLoading, isError, error, refetch, isFetching } = useQuery({
    queryKey: ["webhooks", workspaceId],
    queryFn: () => api.webhooks.list(workspaceId),
    enabled: !!workspaceId,
  })
  // Disabled until the workspace hydrates; TanStack v5 reports isLoading=false
  // then, so "No webhooks yet" waits for real data.
  const isLoading = !workspaceId || queryLoading
  const webhooks: WebhookConfig[] = data?.webhooks ?? []

  const stats = useMemo(() => {
    const total = webhooks.length
    // Auto-disabled webhooks receive nothing, so they don't count as active.
    const active = webhooks.filter((w) => w.active && !w.disabled).length
    let success = 0, failed = 0
    let lastTrigger: string | null = null
    for (const w of webhooks) {
      for (const d of w.deliveries) {
        if (d.status === "success") success++
        else failed++
      }
      if (w.last_triggered_at) {
        if (!lastTrigger || new Date(w.last_triggered_at) > new Date(lastTrigger)) {
          lastTrigger = w.last_triggered_at
        }
      }
    }
    const rate = success + failed > 0 ? (success * 100) / (success + failed) : null
    return { total, active, successRate: rate, lastTrigger }
  }, [webhooks])

  const { register, handleSubmit, watch, setValue, reset, formState: { errors, isSubmitted } } = useForm<WebhookFormData>({
    resolver: zodResolver(webhookSchema),
    defaultValues: { url: "", events: [] },
    mode: "onTouched",
  })
  const selectedEvents = watch("events")

  // Closing keeps an unfinished draft, as before; the form is reset only after
  // a successful create (onSuccess below).
  const closeAddModal = () => {
    setShowAddModal(false)
    setCreatedSecret(null)
    setSecretCopied(false)
  }

  const addWebhookMutation = useMutation({
    mutationFn: (data: WebhookFormData) => api.webhooks.create({ ...data, workspaceId }),
    onSuccess: (res) => {
      reset()
      queryClient.invalidateQueries({ queryKey: ["webhooks"] })
      // The response carries the signing secret (internal/webhooks/handlers.go);
      // it is never returned again, so keep the dialog open to show it once.
      const secret = (res as { secret?: string } | undefined)?.secret
      if (secret) {
        setCreatedSecret(secret)
        setSecretCopied(false)
        return
      }
      toast.success("Webhook created")
      setShowAddModal(false)
    },
    onError: (error) => {
      // Genuine plan-gate (403 upgrade_required): the API client already opens
      // the global upgrade modal, so surface that explicitly too and stay quiet.
      if (error instanceof ApiError && (error.body as { code?: string } | null)?.code === "upgrade_required") {
        openUpgrade({ feature: "api_access", requiredPlan: "pro" })
        return
      }
      // Session expired / not authenticated.
      if (error instanceof ApiError && error.status === 401) {
        toast.error("Your session expired: please sign in again.")
        return
      }
      // Surface the backend's real message when present, instead of a generic one.
      const msg = error instanceof ApiError
        ? ((error.body as { error?: string } | null)?.error ?? "Failed to create webhook")
        : "Failed to create webhook"
      toast.error(msg)
    },
  })

  const toggleWebhookMutation = useMutation({
    mutationFn: ({ id, active }: { id: string; active: boolean }) =>
      api.webhooks.toggle(id, active, workspaceId),
    onSuccess: (_, { active }) => {
      toast.success(`Webhook ${active ? "enabled" : "paused"}`)
      queryClient.invalidateQueries({ queryKey: ["webhooks"] })
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : "Failed to update webhook"),
  })

  const testWebhookMutation = useMutation({
    mutationFn: (id: string) => api.webhooks.test(id, workspaceId),
    onSuccess: (res) => {
      if (res?.success) {
        toast.success(`Delivered · HTTP ${res.statusCode}${res.durationMs != null ? ` · ${res.durationMs}ms` : ""}`)
      } else {
        toast.warning(`Reachable but returned HTTP ${res?.statusCode ?? "?"}`)
      }
      queryClient.invalidateQueries({ queryKey: ["webhooks"] })
    },
    onError: (err: unknown) => {
      const msg = err instanceof ApiError ? (err.body as { error?: string })?.error || err.statusText : "Webhook test failed"
      toast.error(msg)
    },
  })

  const deleteWebhookMutation = useMutation({
    mutationFn: (id: string) => api.webhooks.delete(id, workspaceId),
    onSuccess: () => {
      toast.success("Webhook deleted")
      setShowDeleteDialog(false)
      setSelectedWebhook(null)
      queryClient.invalidateQueries({ queryKey: ["webhooks"] })
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : "Failed to delete webhook"),
  })

  const handleEventToggle = (eventId: string) => {
    const current = selectedEvents || []
    setValue(
      "events",
      current.includes(eventId) ? current.filter((e) => e !== eventId) : [...current, eventId],
      // After a failed submit, re-check so "Select at least one event" clears.
      { shouldValidate: isSubmitted },
    )
  }

  const copySecret = async () => {
    if (!createdSecret) return
    try {
      await navigator.clipboard.writeText(createdSecret)
      setSecretCopied(true)
      toast.success("Signing secret copied")
    } catch {
      toast.error("Couldn't copy. Select the secret and copy it manually.")
    }
  }

  const handleAddClick = () => {
    if (!canWebhooks) { openUpgrade({ feature: "api_access", requiredPlan: "pro" }); return }
    setShowAddModal(true)
  }

  const copyPayload = async () => {
    try {
      await navigator.clipboard.writeText(SAMPLE_PAYLOAD)
      toast.success("Payload example copied")
    } catch {
      toast.error("Couldn't copy. Select the example and copy it manually.")
    }
  }

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <h1 className="hidden md:flex text-2xl font-bold tracking-tight items-center gap-2">
            Webhooks
            {!canWebhooks && <ProBadge />}
          </h1>
          <p className="hidden md:block text-sm text-[var(--text-300)] mt-1">
            Receive real-time HTTP callbacks when events happen in your workspace.
          </p>
        </div>
        <Button
          onClick={handleAddClick}
          aria-label={canWebhooks ? "New webhook" : "New webhook (Pro plan required)"}
          className="h-9 gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] px-3 shrink-0"
        >
          <IconPlus className="h-4 w-4" />
          <span className="hidden sm:inline">New Webhook</span>
        </Button>
      </div>

      {/* Stats: compact strip instead of 4 fat tiles */}
      {!isLoading && !isError && webhooks.length > 0 && (
        <div className="grid grid-cols-2 sm:grid-cols-4 gap-px rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--border-subtle)] overflow-hidden">
          <StatCell label="Total" value={stats.total} icon={IconWebhook} accent="text-[var(--brand)]" />
          <StatCell label="Active" value={stats.active} icon={IconBolt} accent="text-[var(--success)]" />
          {/* Computed from the last 10 deliveries per webhook (all the list returns). */}
          <StatCell
            label="Recent success"
            value={stats.successRate != null ? `${stats.successRate.toFixed(0)}%` : "—"}
            icon={IconPercentage}
            accent="text-[var(--success)]"
          />
          <StatCell
            label="Last fired"
            value={stats.lastTrigger ? formatDistanceToNow(new Date(stats.lastTrigger), { addSuffix: false }) : "Never"}
            icon={IconActivity}
            accent="text-[var(--accent)]"
          />
        </div>
      )}

      {/* List + payload */}
      {isLoading ? (
        <ListSkeleton />
      ) : isError && !data ? (
        /* A failed request must not look like "No webhooks yet": people then
           create a second endpoint for the same URL. */
        <Card role="alert" className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.4)]">
          <CardContent className="flex flex-col items-center gap-3 px-6 py-10 text-center">
            <p className="text-sm font-semibold text-[var(--text-100)]">Couldn&apos;t load webhooks.</p>
            {error instanceof Error && error.message && (
              <p className="max-w-md text-xs text-[var(--text-300)]">{error.message}</p>
            )}
            <Button variant="outline" size="sm" onClick={() => refetch()} disabled={isFetching} className="gap-1.5">
              {isFetching && <IconLoader2 className="h-3.5 w-3.5 animate-spin" />}
              Retry
            </Button>
          </CardContent>
        </Card>
      ) : webhooks.length === 0 ? (
        <EmptyState onCreate={handleAddClick} locked={!canWebhooks} />
      ) : (
        <div className="space-y-3">
          {webhooks.map((webhook, idx) => (
            <motion.div
              key={webhook.id}
              initial={{ opacity: 0, y: 4 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ delay: Math.min(idx * 0.025, 0.2) }}
            >
              <WebhookCard
                webhook={webhook}
                expanded={expandedWebhook === webhook.id}
                onToggleExpand={() => setExpandedWebhook(expandedWebhook === webhook.id ? null : webhook.id)}
                onTest={() => testWebhookMutation.mutate(webhook.id)}
                onToggleActive={(active) => toggleWebhookMutation.mutate({ id: webhook.id, active })}
                onDelete={() => { setSelectedWebhook(webhook); setShowDeleteDialog(true) }}
                testing={testWebhookMutation.isPending && testWebhookMutation.variables === webhook.id}
                toggling={toggleWebhookMutation.isPending && toggleWebhookMutation.variables?.id === webhook.id}
              />
            </motion.div>
          ))}
        </div>
      )}

      {/* Payload reference */}
      <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.4)]">
        <CardContent className="p-5 space-y-3">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0">
              <h3 className="text-sm font-semibold">Payload reference</h3>
              <p className="text-xs text-[var(--text-300)] mt-0.5">
                Every event arrives as JSON with this envelope. Requests are signed with HMAC-SHA256 in the
                <code className="ml-1 rounded bg-[var(--bg-overlay)] px-1 py-px text-[11px] font-mono">Trims-Signature</code> header.
              </p>
            </div>
            <Button variant="outline" size="sm" className="gap-1.5" onClick={copyPayload}>
              <IconCopy className="h-3.5 w-3.5" /> Copy
            </Button>
          </div>
          <pre className="overflow-x-auto rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-base)] p-4 text-xs font-mono text-[var(--text-200)] leading-relaxed">
{SAMPLE_PAYLOAD}
          </pre>
        </CardContent>
      </Card>

      {/* Add modal */}
      <Dialog
        open={showAddModal}
        onOpenChange={(open) => {
          if (open) { setShowAddModal(true); return }
          // While the secret is on screen, outside clicks and Escape are blocked
          // below, so this is the X: ask first if it was never copied.
          if (createdSecret && !secretCopied) { setConfirmCloseSecret(true); return }
          closeAddModal()
        }}
      >
        <DialogContent
          className="sm:max-w-md max-h-[90vh] overflow-y-auto"
          onInteractOutside={(e) => { if (createdSecret) e.preventDefault() }}
          onEscapeKeyDown={(e) => { if (createdSecret) e.preventDefault() }}
        >
          {createdSecret ? (
            <>
              <DialogHeader>
                <DialogTitle>Webhook created</DialogTitle>
                <DialogDescription>
                  <span className="flex items-center gap-2 text-amber-600 dark:text-[var(--warning)]">
                    <IconAlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
                    Copy the signing secret now. It won&apos;t be shown again.
                  </span>
                </DialogDescription>
              </DialogHeader>
              <div className="space-y-3 py-2">
                <div className="flex items-start gap-2">
                  <code className="min-w-0 flex-1 break-all rounded-md border border-[var(--border-subtle)] bg-[var(--bg-base)] p-3 font-mono text-xs text-[var(--text-100)]">
                    {createdSecret}
                  </code>
                  <Button type="button" variant="outline" size="icon" className="shrink-0" onClick={copySecret} aria-label="Copy signing secret">
                    {secretCopied ? <IconCheck className="h-4 w-4" /> : <IconCopy className="h-4 w-4" />}
                  </Button>
                </div>
                <p className="text-xs text-[var(--text-300)]">
                  Every delivery has a <code className="rounded bg-[var(--bg-overlay)] px-1 font-mono text-[11px]">Trims-Signature</code> header
                  like <code className="rounded bg-[var(--bg-overlay)] px-1 font-mono text-[11px]">t=…,v1=…</code>. v1 is the HMAC-SHA256,
                  with this secret, of the timestamp, a dot and the raw request body.
                </p>
              </div>
              <DialogFooter>
                <Button type="button" onClick={() => { closeAddModal(); toast.success("Webhook created") }}>Done</Button>
              </DialogFooter>
            </>
          ) : (
            <>
          <DialogHeader>
            <DialogTitle>New webhook</DialogTitle>
            <DialogDescription>Send events to your own endpoint in real time.</DialogDescription>
          </DialogHeader>
          <form onSubmit={handleSubmit((d) => addWebhookMutation.mutate(d))}>
            <div className="space-y-4 py-2">
              <div className="space-y-2">
                <Label htmlFor="url">Endpoint URL</Label>
                <Input
                  id="url"
                  placeholder="https://example.com/webhooks"
                  aria-invalid={!!errors.url}
                  aria-describedby={errors.url ? "url-error" : undefined}
                  {...register("url")}
                />
                {errors.url && <p id="url-error" role="alert" className="text-sm text-destructive">{errors.url.message}</p>}
              </div>
              {/* One tab stop per event: the label owns the click, the checkbox is the control. */}
              <fieldset className="space-y-2">
                <legend className="text-sm font-medium leading-none">Events to subscribe to</legend>
                <div className="space-y-2 max-h-[260px] overflow-y-auto rounded-lg border border-[var(--border-subtle)] p-2">
                  {EVENTS.map((event) => {
                    const active = selectedEvents?.includes(event.id)
                    const inputId = `wh-event-${event.id.replace(".", "-")}`
                    return (
                      <label
                        key={event.id}
                        htmlFor={inputId}
                        className={cn(
                          "flex w-full items-start gap-3 rounded-md border p-3 text-left transition-colors cursor-pointer",
                          active
                            ? "border-[rgba(var(--brand-rgb),0.4)] bg-[rgba(var(--brand-rgb),0.05)]"
                            : "border-transparent hover:bg-[rgba(var(--bg-overlay-rgb),0.5)]"
                        )}
                      >
                        <Checkbox
                          id={inputId}
                          checked={!!active}
                          onCheckedChange={() => handleEventToggle(event.id)}
                          className="mt-0.5"
                        />
                        <span className="min-w-0">
                          <span className="block text-sm font-medium text-[var(--text-100)]">{event.label}</span>
                          <span className="block text-xs text-[var(--text-300)]">{event.description}</span>
                        </span>
                      </label>
                    )
                  })}
                </div>
                {errors.events && <p role="alert" className="text-sm text-destructive">{errors.events.message}</p>}
              </fieldset>
            </div>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={closeAddModal}>Cancel</Button>
              <Button type="submit" disabled={addWebhookMutation.isPending} className="bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]">
                {addWebhookMutation.isPending && <IconLoader2 className="mr-2 h-4 w-4 animate-spin" />}
                Create webhook
              </Button>
            </DialogFooter>
          </form>
            </>
          )}
        </DialogContent>
      </Dialog>

      {/* Confirm closing the new webhook before its secret was copied */}
      <AlertDialog open={confirmCloseSecret} onOpenChange={setConfirmCloseSecret}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Close without copying the secret?</AlertDialogTitle>
            <AlertDialogDescription>
              You won&apos;t be able to see this signing secret again. To get a new one, delete the webhook and create it again.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Keep open</AlertDialogCancel>
            <AlertDialogAction onClick={() => { setConfirmCloseSecret(false); closeAddModal() }}>Close without copying</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* Delete dialog */}
      <AlertDialog
        open={showDeleteDialog}
        onOpenChange={(open) => { if (!deleteWebhookMutation.isPending) setShowDeleteDialog(open) }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete webhook?</AlertDialogTitle>
            <AlertDialogDescription>
              Deliveries to <code className="break-all rounded bg-[var(--bg-overlay)] px-1 font-mono text-[12px]">{selectedWebhook?.url}</code> stop immediately.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleteWebhookMutation.isPending}>Cancel</AlertDialogCancel>
            <AlertDialogAction
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
              disabled={deleteWebhookMutation.isPending}
              onClick={(e) => {
                // Stay open until the request finishes; onSuccess closes it.
                e.preventDefault()
                if (selectedWebhook) deleteWebhookMutation.mutate(selectedWebhook.id)
              }}
            >
              {deleteWebhookMutation.isPending && <IconLoader2 className="mr-2 h-4 w-4 animate-spin" />}
              Delete
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}

// Webhook card

function WebhookCard({
  webhook, expanded, testing, toggling, onToggleExpand, onTest, onToggleActive, onDelete,
}: {
  webhook: WebhookConfig
  expanded: boolean
  testing: boolean
  toggling: boolean
  onToggleExpand: () => void
  onTest: () => void
  onToggleActive: (active: boolean) => void
  onDelete: () => void
}) {
  const fmt = useDateFormat()
  const lastTrigger = webhook.last_triggered_at
    ? formatDistanceToNow(new Date(webhook.last_triggered_at), { addSuffix: true })
    : "never"
  // Auto-disabled by the server after repeated failures: `active` can still be
  // true, but nothing is delivered until it is re-enabled.
  const autoDisabled = !!webhook.disabled
  const delivering = webhook.active && !autoDisabled

  return (
    <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)] transition-colors hover:border-[var(--border-default)]">
      <CardContent className="p-0">
        {/* Row: stacks into 2 rows on mobile, single row on md+ */}
        <div className="flex flex-col gap-3 px-4 py-3 md:flex-row md:items-center">
          <div className="flex items-start gap-3 min-w-0 flex-1">
            <div className={cn(
              "flex h-9 w-9 shrink-0 items-center justify-center rounded-lg",
              delivering ? "bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]" : "bg-[var(--bg-overlay)] text-[var(--text-400)]"
            )}>
              <IconWebhook className="h-4 w-4" />
            </div>
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-2 min-w-0">
                <code className="truncate text-sm font-mono text-[var(--text-100)]" title={webhook.url}>{webhook.url}</code>
                <a
                  href={safeHref(webhook.url)}
                  target="_blank"
                  rel="noopener noreferrer"
                  aria-label={`Open ${webhook.url} in a new tab`}
                  className="text-[var(--text-400)] hover:text-[var(--text-200)] shrink-0"
                >
                  <IconExternalLink className="h-3 w-3" aria-hidden="true" />
                </a>
                <Badge
                  variant="outline"
                  className={cn(
                    "text-[11px] gap-1 shrink-0",
                    autoDisabled
                      ? "text-[var(--danger)] border-[rgba(var(--danger-rgb),0.3)] bg-[rgba(var(--danger-rgb),0.08)]"
                      : webhook.active ? "text-[var(--success)] border-emerald-500/30 bg-emerald-500/10" : "text-[var(--text-400)] border-[var(--border-subtle)]"
                  )}
                >
                  {autoDisabled ? "Disabled" : webhook.active ? "Active" : "Paused"}
                </Badge>
              </div>
              {autoDisabled && (
                <div className="mt-1.5 flex flex-wrap items-center gap-2 text-[12px] text-[var(--danger)]">
                  <span>
                    Turned off after {webhook.failure_count ? `${webhook.failure_count} failed deliveries` : "repeated failed deliveries"}. Nothing is sent until you re-enable it.
                  </span>
                  <Button
                    variant="outline"
                    size="sm"
                    className="h-7 gap-1.5 text-xs"
                    disabled={toggling}
                    onClick={() => onToggleActive(true)}
                  >
                    {toggling && <IconLoader2 className="h-3 w-3 animate-spin" />}
                    Re-enable
                  </Button>
                </div>
              )}
              <div className="mt-1 flex flex-wrap items-center gap-1.5">
                {webhook.events.slice(0, 4).map((event) => (
                  <Badge key={event} variant="secondary" className="text-[11px] font-mono">{event}</Badge>
                ))}
                {webhook.events.length > 4 && (
                  <Badge variant="secondary" className="text-[11px]">+{webhook.events.length - 4}</Badge>
                )}
                <span className="text-[12px] text-[var(--text-300)] w-full md:w-auto md:ml-1">
                  Last triggered {lastTrigger}
                </span>
              </div>
            </div>
          </div>
          {/* Controls: own row on mobile (right-aligned), inline on md+ */}
          <div className="flex items-center justify-end gap-1 shrink-0 border-t border-[var(--border-subtle)] pt-2.5 md:border-0 md:pt-0">
            <Switch
              checked={delivering}
              onCheckedChange={onToggleActive}
              disabled={toggling}
              aria-label={`Deliver events to ${webhook.url}`}
            />
            <Button variant="ghost" size="sm" onClick={onTest} disabled={testing} className="h-8 gap-1.5 text-xs">
              {testing ? <IconLoader2 className="h-3.5 w-3.5 animate-spin" /> : <IconPlayerPlay className="h-3.5 w-3.5" />}
              Test
            </Button>
            <Button
              variant="ghost"
              size="icon"
              className="h-8 w-8 text-[var(--text-300)] hover:text-destructive"
              onClick={onDelete}
              aria-label={`Delete webhook ${webhook.url}`}
            >
              <IconTrash className="h-4 w-4" />
            </Button>
            <Button
              variant="ghost"
              size="icon"
              className="h-8 w-8"
              onClick={onToggleExpand}
              aria-label={`Recent deliveries for ${webhook.url}`}
              aria-expanded={expanded}
            >
              {expanded ? <IconChevronUp className="h-4 w-4" /> : <IconChevronDown className="h-4 w-4" />}
            </Button>
          </div>
        </div>

        {/* Expanded deliveries */}
        {expanded && (
          <div className="border-t border-[var(--border-subtle)] px-4 py-3 space-y-2">
            <div className="flex items-center gap-2 text-[12px] font-medium uppercase tracking-wide text-[var(--text-300)]">
              <IconActivity className="h-3 w-3" /> Recent deliveries
            </div>
            {webhook.deliveries.length === 0 ? (
              <p className="rounded-md border border-dashed border-[var(--border-subtle)] py-4 text-center text-xs text-[var(--text-300)]">
                No deliveries yet: fire your first test request above.
              </p>
            ) : (
              <div className="space-y-1.5">
                {webhook.deliveries.slice(0, 10).map((d) => (
                  <div
                    key={d.id}
                    className="flex items-center justify-between rounded-md border border-[var(--border-subtle)] bg-[rgba(var(--bg-base-rgb),0.4)] px-3 py-2"
                  >
                    <div className="flex items-center gap-3 min-w-0">
                      {d.status === "success"
                        ? <IconCircleCheck className="h-4 w-4 text-[var(--success)] shrink-0" />
                        : <IconCircleX className="h-4 w-4 text-destructive shrink-0" />}
                      <div className="min-w-0">
                        <p className="text-xs font-mono text-[var(--text-100)] truncate">{d.event}</p>
                        <p className="text-[11px] text-[var(--text-300)]">{fmt.dateTime(d.timestamp)}</p>
                      </div>
                    </div>
                    <div className="flex items-center gap-3 text-xs shrink-0">
                      <Badge
                        variant="outline"
                        className={cn(
                          "font-mono text-[11px]",
                          d.status === "success" ? "border-emerald-500/30 text-[var(--success)]" : "border-destructive/30 text-destructive"
                        )}
                      >
                        {/* Status 0 means the endpoint never answered (DNS, TLS, timeout). */}
                        {d.status_code > 0 ? d.status_code : "No response"}
                      </Badge>
                      {/* The list endpoint doesn't return durations yet, so 0 means "unknown". */}
                      {d.duration_ms > 0 && (
                        <span className="inline-flex items-center gap-1 text-[var(--text-300)] tabular-nums">
                          <IconClock className="h-3 w-3" aria-hidden="true" />
                          {d.duration_ms}ms
                        </span>
                      )}
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>
        )}
      </CardContent>
    </Card>
  )
}

// Empty state

function EmptyState({ onCreate, locked }: { onCreate: () => void; locked: boolean }) {
  return (
    <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.4)]">
      <CardContent className="px-6 py-12">
        <div className="mx-auto max-w-md text-center space-y-4">
          <div className="mx-auto h-12 w-12 rounded-2xl bg-[rgba(var(--brand-rgb),0.1)] flex items-center justify-center">
            <IconWebhook className="h-6 w-6 text-[var(--brand)]" />
          </div>
          <div className="space-y-1.5">
            <h3 className="text-base font-semibold">No webhooks yet</h3>
            <p className="text-sm text-[var(--text-300)]">
              Subscribe your endpoint to events like <code className="rounded bg-[var(--bg-overlay)] px-1 text-[12px]">link.created</code>.
            </p>
          </div>
          <Button onClick={onCreate} className="bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] gap-1.5">
            <IconPlus className="h-4 w-4" /> Create your first webhook
            {locked && <ProBadge tone="onBrand" className="ml-1" />}
          </Button>
        </div>
      </CardContent>
    </Card>
  )
}

function ListSkeleton() {
  return (
    <div className="space-y-3">
      {Array.from({ length: 3 }).map((_, i) => (
        <Card key={i} className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
          <CardContent className="flex items-center gap-3 py-4">
            <Skeleton className="h-9 w-9 rounded-lg" />
            <div className="flex-1 space-y-2">
              <Skeleton className="h-3.5 w-64" />
              <Skeleton className="h-2.5 w-40" />
            </div>
            <Skeleton className="h-8 w-20" />
          </CardContent>
        </Card>
      ))}
    </div>
  )
}

// Sample payload kept in scope so the Copy button works without re-templating.
// Mirrors the Event envelope the dispatcher sends (internal/events/dispatcher.go)
// and the data createLinkHandler attaches to link.created (internal/app/links_create.go).
const SAMPLE_PAYLOAD = `{
  "id": "evt_0b5e3c1a-6f2d-4c8e-9a71-2d4f6b8e1c03",
  "type": "link.created",
  "workspaceId": "your-workspace-id",
  "timestamp": "2026-01-15T14:30:00Z",
  "data": {
    "linkId": "3f6c2a9e-…",
    "shortCode": "xyz789",
    "alias": "spring-sale",
    "url": "https://example.com/spring",
    "shortUrl": "https://trims.app/spring-sale"
  }
}`
