"use client";
import { apiFetch, ApiError } from "@/lib/api";

import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent } from "@/components/ui/card";
import { Switch } from "@/components/ui/switch";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { EmptyState } from "@/components/shared/empty-state";
import { useAppStore } from "@/lib/store";
import { useFeature } from "@/lib/hooks/use-plan-features";
import { ProBadge, useUpgrade } from "@/components/billing/premium-lock";
import { minPlanFor } from "@/lib/feature-min-plan";
import {
  IconAlertTriangle,
  IconArrowsRightLeft,
  IconCheck,
  IconCircleX,
  IconCopy,
  IconLoader2,
  IconPlus,
  IconTrash,
} from "@tabler/icons-react";
import { useDateFormat } from "@/lib/hooks/use-date-format";

interface PostbackConfig {
  id: string;
  url: string;
  // Older rows can still say "click"; new ones are only lead or sale.
  eventType: "lead" | "sale" | "click";
  enabled: boolean;
  createdAt: string;
}

// The only kinds the server emits and accepts (SupportedEventTypes in
// internal/postbacks/handlers.go). "click" is rejected with a 400.
type NewPostbackEvent = "lead" | "sale";

interface PostbackEvent {
  id: string;
  eventType: string;
  statusCode: number;
  error?: string;
  createdAt: string;
}

const EVENT_LABELS: Record<string, string> = {
  lead: "Lead",
  sale: "Sale",
  click: "Click",
};

// apiFetch has already opened the global upgrade modal for a plan-gate 403,
// so callers skip their error toast in that case.
function isUpgradeRequired(e: unknown): boolean {
  return e instanceof ApiError && (e.body as { code?: string } | null)?.code === "upgrade_required";
}

export default function PostbacksPage() {
  const fmt = useDateFormat();
  const queryClient = useQueryClient();
  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id ?? "";

  const [showAddModal, setShowAddModal] = useState(false);
  const [newUrl, setNewUrl] = useState("");
  const [newEventType, setNewEventType] = useState<NewPostbackEvent>("sale");
  // The signing secret is returned once, by the create response only.
  const [createdSecret, setCreatedSecret] = useState<string | null>(null);
  const [secretCopied, setSecretCopied] = useState(false);
  const [confirmCloseSecret, setConfirmCloseSecret] = useState(false);

  const closeAddModal = () => {
    setShowAddModal(false);
    setCreatedSecret(null);
    setSecretCopied(false);
  };

  const copySecret = async () => {
    if (!createdSecret) return;
    try {
      await navigator.clipboard.writeText(createdSecret);
      setSecretCopied(true);
      toast.success("Signing secret copied");
    } catch {
      toast.error("Couldn't copy. Select the secret and copy it manually.");
    }
  };
  // The target stays set after closing so the dialog text doesn't blank out
  // while it animates away.
  const [showDeleteDialog, setShowDeleteDialog] = useState(false);
  const [pendingDelete, setPendingDelete] = useState<PostbackConfig | null>(null);

  // Postback writes are gated on advanced_analytics (Pro) server-side, so free
  // users get the upgrade modal instead of a dialog that can't save.
  const canPostbacks = useFeature("advanced_analytics");
  const openUpgrade = useUpgrade();
  const handleAddClick = () => {
    if (!canPostbacks) {
      openUpgrade({ feature: "advanced_analytics", requiredPlan: minPlanFor("advanced_analytics") });
      return;
    }
    setShowAddModal(true);
  };

  // apiFetch targets the backend origin. Relative /api URLs have no proxy on
  // Cloudflare Pages, so they never reached the API in production.
  const { data, isLoading, isError, error: listError, refetch, isFetching } = useQuery({
    queryKey: ["postbacks", workspaceId],
    queryFn: () =>
      apiFetch<{ postbacks: PostbackConfig[] }>(
        `/api/postbacks?workspaceId=${encodeURIComponent(workspaceId)}`,
      ),
    enabled: !!workspaceId,
  });

  const {
    data: eventsData,
    isError: eventsIsError,
    error: eventsError,
    refetch: refetchEvents,
    isFetching: eventsFetching,
  } = useQuery({
    queryKey: ["postback-events", workspaceId],
    queryFn: () =>
      apiFetch<{ events: PostbackEvent[] }>(
        `/api/postbacks/events?workspaceId=${encodeURIComponent(workspaceId)}`,
      ),
    enabled: !!workspaceId,
  });

  const postbacks = data?.postbacks ?? [];
  const events = eventsData?.events ?? [];

  const addMutation = useMutation({
    mutationFn: () =>
      apiFetch<{ id: string; eventType: string; secret?: string }>("/api/postbacks", {
        method: "POST",
        body: JSON.stringify({ workspaceId, url: newUrl, eventType: newEventType }),
      }),
    onSuccess: (res) => {
      setNewUrl("");
      queryClient.invalidateQueries({ queryKey: ["postbacks", workspaceId] });
      // Every delivery is signed with this secret (Trims-Signature) and the
      // server never returns it again, so keep the dialog open to show it.
      if (res?.secret) {
        setCreatedSecret(res.secret);
        setSecretCopied(false);
        return;
      }
      toast.success("Postback URL added");
      setShowAddModal(false);
    },
    onError: (e) => {
      if (isUpgradeRequired(e)) return;
      toast.error(e instanceof Error ? e.message : "Failed to add postback URL");
    },
  });

  const toggleMutation = useMutation({
    mutationFn: ({ id, enabled }: { id: string; enabled: boolean }) =>
      apiFetch(`/api/postbacks/${id}`, {
        method: "PATCH",
        body: JSON.stringify({ enabled }),
      }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["postbacks", workspaceId] }),
    onError: (e) => {
      if (isUpgradeRequired(e)) return;
      toast.error(e instanceof Error ? e.message : "Failed to update postback");
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) => apiFetch(`/api/postbacks/${id}`, { method: "DELETE" }),
    onSuccess: () => {
      toast.success("Postback removed");
      setShowDeleteDialog(false);
      queryClient.invalidateQueries({ queryKey: ["postbacks", workspaceId] });
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : "Failed to remove postback"),
  });

  // Per-row pending state: only the row being changed is disabled. The toggle's
  // onSuccess returns the refetch, so the switch holds the new value until the
  // list has it.
  const isToggling = (id: string) => toggleMutation.isPending && toggleMutation.variables?.id === id;
  const isDeleting = (id: string) => deleteMutation.isPending && deleteMutation.variables === id;

  return (
    <div className="grid gap-8">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <h2 className="text-2xl font-bold tracking-tight">Postbacks</h2>
          <p className="text-muted-foreground">
            Configure server-to-server callbacks for lead and sale events.
          </p>
        </div>
        <Button onClick={handleAddClick}>
          <IconPlus className="mr-2 h-4 w-4" />
          Add Postback URL
          {!canPostbacks && <ProBadge tone="onBrand" className="ml-2" />}
        </Button>
      </div>

      {/* Postback URLs */}
      <Card className="rounded-xl">
        <CardContent className="p-6">
          <div className="space-y-4">
            <div>
              <h2 className="text-base font-semibold">Postback URLs</h2>
              <p className="text-sm text-muted-foreground">
                Trims will POST a JSON payload to these URLs when the configured event fires.
              </p>
            </div>

            {/* The query is disabled until the workspace hydrates, and a failed
                load must not look like "no postbacks" (users would add
                duplicates and double-fire their ad network). */}
            {!workspaceId || isLoading ? (
              <div className="flex items-center justify-center h-24">
                <IconLoader2 className="h-5 w-5 animate-spin text-muted-foreground" />
              </div>
            ) : isError ? (
              <div role="alert" className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-destructive/40 p-4 text-sm">
                <p className="min-w-0">
                  Couldn&apos;t load postback URLs.
                  {listError instanceof ApiError && <span className="text-muted-foreground"> {listError.message}</span>}
                </p>
                <Button size="sm" variant="outline" onClick={() => refetch()} disabled={isFetching}>
                  {isFetching && <IconLoader2 className="mr-2 h-3 w-3 animate-spin" />}
                  Retry
                </Button>
              </div>
            ) : postbacks.length === 0 ? (
              <EmptyState
                icon={IconArrowsRightLeft}
                title="No postback URLs"
                description="Add a postback URL to receive server-to-server conversion notifications."
                action={{ label: "Add Postback URL", onClick: handleAddClick }}
              />
            ) : (
              <div className="space-y-3">
                {postbacks.map((pb) => (
                  <div
                    key={pb.id}
                    className="flex items-center justify-between gap-4 rounded-lg border border-border p-4"
                  >
                    <div className="flex items-center gap-3 min-w-0">
                      <Badge variant="secondary" className="shrink-0 capitalize">
                        {EVENT_LABELS[pb.eventType] ?? pb.eventType}
                      </Badge>
                      <span className="text-sm font-mono truncate text-muted-foreground" title={pb.url}>
                        {pb.url}
                      </span>
                    </div>
                    <div className="flex items-center gap-2 shrink-0">
                      <Switch
                        checked={isToggling(pb.id) ? (toggleMutation.variables?.enabled ?? pb.enabled) : pb.enabled}
                        disabled={isToggling(pb.id)}
                        onCheckedChange={(v) => toggleMutation.mutate({ id: pb.id, enabled: v })}
                        aria-label={`Enable ${EVENT_LABELS[pb.eventType] ?? pb.eventType} postback to ${pb.url}`}
                      />
                      <Button
                        variant="ghost"
                        size="icon"
                        className="text-destructive hover:text-destructive hover:bg-red-50"
                        onClick={() => {
                          setPendingDelete(pb);
                          setShowDeleteDialog(true);
                        }}
                        disabled={isDeleting(pb.id)}
                        aria-label={`Remove postback to ${pb.url}`}
                      >
                        <IconTrash className="h-4 w-4" />
                      </Button>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>
        </CardContent>
      </Card>

      {/* Recent Deliveries. Shown once there is history, or when loading it
          failed, so the failure isn't hidden. */}
      {(eventsIsError || events.length > 0) && (
        <Card className="rounded-xl">
          <CardContent className="p-6">
            <div className="space-y-4">
              <div>
                <h2 className="text-base font-semibold">Recent Deliveries</h2>
                <p className="text-sm text-muted-foreground">
                  Last 50 postback delivery attempts.
                </p>
              </div>
              {eventsIsError ? (
                <div role="alert" className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-destructive/40 p-4 text-sm">
                  <p className="min-w-0">
                    Couldn&apos;t load recent deliveries.
                    {eventsError instanceof ApiError && <span className="text-muted-foreground"> {eventsError.message}</span>}
                  </p>
                  <Button size="sm" variant="outline" onClick={() => refetchEvents()} disabled={eventsFetching}>
                    {eventsFetching && <IconLoader2 className="mr-2 h-3 w-3 animate-spin" />}
                    Retry
                  </Button>
                </div>
              ) : (
                <div className="space-y-2">
                  {events.map((ev) => (
                    <div
                      key={ev.id}
                      className="flex items-center justify-between gap-3 rounded-md border border-border px-4 py-2.5 text-sm"
                    >
                      <div className="flex min-w-0 items-center gap-2">
                        {ev.statusCode >= 200 && ev.statusCode < 300 ? (
                          <IconCheck className="h-4 w-4 text-green-500" />
                        ) : (
                          <IconCircleX className="h-4 w-4 text-destructive" />
                        )}
                        <Badge variant="outline" className="capitalize text-xs">
                          {EVENT_LABELS[ev.eventType] ?? ev.eventType}
                        </Badge>
                        {ev.error && (
                          <span className="text-xs text-muted-foreground truncate max-w-xs" title={ev.error}>
                            {ev.error}
                          </span>
                        )}
                      </div>
                      <div className="flex items-center gap-3 text-muted-foreground text-xs shrink-0">
                        <span
                          className={
                            ev.statusCode >= 200 && ev.statusCode < 300
                              ? "text-green-600 font-mono"
                              : "text-destructive font-mono"
                          }
                        >
                          {ev.statusCode || "ERR"}
                        </span>
                        <span>{fmt.dateTime(ev.createdAt)}</span>
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </CardContent>
        </Card>
      )}

      {/* Add Modal */}
      <Dialog
        open={showAddModal}
        onOpenChange={(open) => {
          if (open) { setShowAddModal(true); return; }
          // While the secret is on screen, outside clicks and Escape are blocked
          // below, so this is the X: ask first if it was never copied.
          if (createdSecret && !secretCopied) { setConfirmCloseSecret(true); return; }
          closeAddModal();
        }}
      >
        <DialogContent
          className="sm:max-w-md"
          onInteractOutside={(e) => { if (createdSecret) e.preventDefault(); }}
          onEscapeKeyDown={(e) => { if (createdSecret) e.preventDefault(); }}
        >
          {createdSecret ? (
            <>
              <DialogHeader>
                <DialogTitle>Postback URL added</DialogTitle>
                <DialogDescription>
                  <span className="flex items-center gap-2 text-amber-600 dark:text-[var(--warning)]">
                    <IconAlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
                    Copy the signing secret now. It won&apos;t be shown again.
                  </span>
                </DialogDescription>
              </DialogHeader>
              <div className="space-y-3 py-2">
                <div className="flex items-start gap-2">
                  <code className="min-w-0 flex-1 break-all rounded-md border bg-muted/40 p-3 font-mono text-xs">
                    {createdSecret}
                  </code>
                  <Button type="button" variant="outline" size="icon" className="shrink-0" onClick={copySecret} aria-label="Copy signing secret">
                    {secretCopied ? <IconCheck className="h-4 w-4" /> : <IconCopy className="h-4 w-4" />}
                  </Button>
                </div>
                <p className="text-xs text-muted-foreground">
                  Each callback has a <code className="rounded bg-muted px-1 font-mono text-[11px]">Trims-Signature</code> header
                  like <code className="rounded bg-muted px-1 font-mono text-[11px]">t=…,v1=…</code>. v1 is the HMAC-SHA256, with
                  this secret, of the timestamp, a dot and the raw request body.
                </p>
              </div>
              <DialogFooter>
                <Button onClick={() => { closeAddModal(); toast.success("Postback URL added"); }}>Done</Button>
              </DialogFooter>
            </>
          ) : (
            <>
          <DialogHeader>
            <DialogTitle>Add Postback URL</DialogTitle>
            <DialogDescription>
              Trims will send a POST request with a JSON payload to this URL when the event fires.
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-4 py-2">
            <div className="space-y-2">
              <Label htmlFor="pb-event">Event Type</Label>
              <Select
                value={newEventType}
                onValueChange={(v) => setNewEventType(v as NewPostbackEvent)}
              >
                <SelectTrigger id="pb-event">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="sale">Sale</SelectItem>
                  <SelectItem value="lead">Lead</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-2">
              <Label htmlFor="pb-url">Endpoint URL</Label>
              <Input
                id="pb-url"
                value={newUrl}
                onChange={(e) => setNewUrl(e.target.value)}
                placeholder="https://example.com/postback"
                type="url"
              />
            </div>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={closeAddModal}>
              Cancel
            </Button>
            <Button
              onClick={() => addMutation.mutate()}
              disabled={!newUrl || addMutation.isPending}
            >
              {addMutation.isPending && <IconLoader2 className="mr-2 h-4 w-4 animate-spin" />}
              Add Postback URL
            </Button>
          </DialogFooter>
            </>
          )}
        </DialogContent>
      </Dialog>

      {/* Confirm closing before the new postback's secret was copied */}
      <AlertDialog open={confirmCloseSecret} onOpenChange={setConfirmCloseSecret}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Close without copying the secret?</AlertDialogTitle>
            <AlertDialogDescription>
              You won&apos;t be able to see this signing secret again. To get a new one, remove the postback URL and add it again.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Keep open</AlertDialogCancel>
            <AlertDialogAction onClick={() => { setConfirmCloseSecret(false); closeAddModal(); }}>Close without copying</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* Remove confirmation. Removing stops live conversion callbacks, so it
          names the event and URL and stays open until the DELETE finishes. */}
      <AlertDialog
        open={showDeleteDialog}
        onOpenChange={(open) => {
          if (!open && deleteMutation.isPending) return;
          setShowDeleteDialog(open);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Remove postback URL?</AlertDialogTitle>
            <AlertDialogDescription>
              Trims will stop sending{" "}
              {pendingDelete ? (EVENT_LABELS[pendingDelete.eventType] ?? pendingDelete.eventType) : ""} events to{" "}
              <span className="font-mono break-all">{pendingDelete?.url}</span>.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleteMutation.isPending}>Cancel</AlertDialogCancel>
            <AlertDialogAction
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
              disabled={deleteMutation.isPending}
              onClick={(e) => {
                // AlertDialogAction closes on click; keep it open so the
                // spinner shows. onSuccess closes it.
                e.preventDefault();
                if (pendingDelete) deleteMutation.mutate(pendingDelete.id);
              }}
            >
              {deleteMutation.isPending && <IconLoader2 className="mr-2 h-4 w-4 animate-spin" />}
              Remove
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
