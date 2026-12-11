"use client";
import { backendUrl } from "@/lib/backend";

import { useState } from "react";
import { useRouter } from "next/navigation";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { formatDistanceToNow } from "date-fns";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent } from "@/components/ui/card";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Skeleton } from "@/components/ui/skeleton";
import { EmptyState } from "@/components/shared/empty-state";
import { ConfirmationDialog } from "@/components/shared/confirmation-dialog";
import { cn } from "@/lib/utils";
import {
  IconAlertTriangle, IconBell, IconBolt, IconChartBar, IconCheck, IconChecks, IconClick, IconCreditCard,
  IconCurrencyDollar, IconDots, IconLink, IconRefresh, IconShield, IconSpeakerphone, IconTrash, IconUserPlus,
  IconUsers, IconWebhook, IconWorld,
} from "@tabler/icons-react";

type NotificationItem = {
  id: string;
  type: string;
  title: string;
  message: string;
  read: boolean;
  createdAt: string;
  link?: string;
};

// Keyed by the types the backend writes (billing, webhooks,
// workflows, link health, NotifyWorkspace events). The old keys stay for any
// rows written before.
const NOTIFICATION_ICONS: Record<string, typeof IconBell> = {
  billing_alert: IconCreditCard,
  link_health: IconAlertTriangle,
  webhook: IconWebhook,
  workflow: IconBolt,
  member_invited: IconUserPlus,
  link_created: IconLink,
  weekly_summary: IconChartBar,
  domain_verified: IconWorld,
  lead_created: IconUsers,
  sale_created: IconCurrencyDollar,
  click_milestone: IconClick,
  link_expiry: IconLink,
  team_invite: IconUsers,
  security: IconShield,
  system: IconBell,
  // A message an operator wrote in the console (POST /api/admin/users/message).
  admin_message: IconSpeakerphone,
};

const NOTIFICATION_COLORS: Record<string, string> = {
  billing_alert: "text-[var(--danger)]",
  link_health: "text-[var(--warning)]",
  webhook: "text-[var(--warning)]",
  click_milestone: "text-primary",
  link_expiry: "text-[var(--warning)]",
  // var(--accent) is redefined as an HSL triplet for shadcn, so it is not a
  // usable colour on its own; the rgb triplet is.
  team_invite: "text-[rgb(var(--accent-rgb))]",
  member_invited: "text-[rgb(var(--accent-rgb))]",
  security: "text-[var(--danger)]",
  system: "text-muted-foreground",
  admin_message: "text-primary",
};

/** Notifications about people joining or being invited to the workspace. */
const TEAM_TYPES = new Set(["member_invited", "team_invite"]);
/** Things that need attention: payments, broken links, failing webhooks. */
const ALERT_TYPES = new Set(["billing_alert", "link_health", "webhook", "workflow", "security", "link_expiry"]);

/** The server returns at most this many notifications, newest first. */
const SERVER_LIMIT = 100;

type FilterTab = "all" | "unread" | "team" | "alerts";

// Guard against invalid/missing timestamps: an Invalid Date thrown into
// formatDistanceToNow crashes the whole page via the error boundary.
function safeTimeAgo(value: string): string {
  const d = new Date(value);
  if (isNaN(d.getTime())) return "";
  return formatDistanceToNow(d, { addSuffix: true });
}

function safeFullDate(value: string): string | undefined {
  const d = new Date(value);
  return isNaN(d.getTime()) ? undefined : d.toLocaleString();
}

/** Only same-app paths are followed ("/billing"), never "//host" or full URLs. */
function internalPath(link?: string): string | null {
  if (!link) return null;
  return link.startsWith("/") && !link.startsWith("//") ? link : null;
}

export default function NotificationsPage() {
  const router = useRouter();
  const queryClient = useQueryClient();
  const [activeTab, setActiveTab] = useState<FilterTab>("all");
  const [clearOpen, setClearOpen] = useState(false);
  const { data: apiNotifications, isLoading, isError, refetch, isFetching } = useQuery<NotificationItem[]>({
    queryKey: ["notifications"],
    queryFn: async () => {
      // backendUrl: a relative /api path 404s on Cloudflare Pages, which left
      // this page unable to list anything in production.
      const res = await fetch(backendUrl('/api/notifications'), { credentials: 'include' });
      if (!res.ok) throw new Error('Failed to fetch notifications');
      const data = await res.json();
      const raw: Array<Record<string, unknown>> = data.notifications ?? data ?? [];
      // The backend returns { desc, href, time } while this page reads
      // { message, link, createdAt }. Normalize here so an undefined
      // createdAt doesn't produce an Invalid Date and crash formatDistanceToNow.
      return raw.map((n) => ({
        id: String(n.id ?? ""),
        type: String(n.type ?? "system"),
        title: String(n.title ?? ""),
        message: String(n.message ?? n.desc ?? ""),
        read: Boolean(n.read),
        // No timestamp shows no time, rather than a made-up "just now".
        createdAt: String(n.createdAt ?? n.time ?? ""),
        link: (n.link ?? n.href) as string | undefined,
      }));
    },
  });

  const [localOverrides, setLocalOverrides] = useState<Record<string, boolean>>({});
  const [deletedIds, setDeletedIds] = useState<Set<string>>(new Set());
  const notifications: NotificationItem[] = (apiNotifications || [])
    .filter(function(n) { return !deletedIds.has(n.id); })
    .map(function(n) { return { ...n, read: localOverrides[n.id] !== undefined ? localOverrides[n.id] : n.read }; });

  const unreadCount = notifications.filter((n) => !n.read).length;

  const filteredNotifications = notifications.filter((n) => {
    switch (activeTab) {
      case "unread":
        return !n.read;
      case "team":
        return TEAM_TYPES.has(n.type);
      case "alerts":
        return ALERT_TYPES.has(n.type);
      default:
        return true;
    }
  });

  // Keeps the header bell (and any other list) in step with this page.
  const refreshOthers = () => queryClient.invalidateQueries({ queryKey: ["notifications"] });

  // Every action below is optimistic and rolls back when the server says no.
  const handleMarkRead = async (id: string) => {
    const before = localOverrides[id];
    setLocalOverrides((prev) => ({ ...prev, [id]: true }));
    // backendUrl, like read-all and delete below: on Cloudflare Pages a relative
    // /api path is answered by the site itself (404), not by the backend.
    const res = await fetch(backendUrl(`/api/notifications/${encodeURIComponent(id)}`), { method: 'PATCH', credentials: 'include', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ read: true }) }).catch(() => null);
    if (!res?.ok) {
      setLocalOverrides((prev) => {
        const next = { ...prev };
        if (before === undefined) delete next[id];
        else next[id] = before;
        return next;
      });
      toast.error("Couldn't mark the notification as read");
      return;
    }
    refreshOthers();
  };

  const openNotification = (n: NotificationItem) => {
    if (!n.read) void handleMarkRead(n.id);
    const path = internalPath(n.link);
    if (path) router.push(path);
  };

  const handleMarkAllRead = async () => {
    const before = localOverrides;
    const overrides: Record<string, boolean> = {};
    notifications.forEach((n) => { overrides[n.id] = true; });
    setLocalOverrides((prev) => ({ ...prev, ...overrides }));
    const res = await fetch(backendUrl('/api/notifications/read-all'), { method: 'POST', credentials: 'include' }).catch(() => null);
    if (!res?.ok) {
      setLocalOverrides(before);
      toast.error("Couldn't mark all as read. Try again.");
      return;
    }
    toast.success("All notifications marked as read");
    refreshOthers();
  };

  const handleDelete = async (id: string) => {
    setDeletedIds(function(prev) { const next = new Set(prev); next.add(id); return next; });
    const res = await fetch(backendUrl("/api/notifications/" + id), { method: "DELETE", credentials: "include" }).catch(() => null);
    if (!res?.ok) {
      setDeletedIds(function(prev) { const next = new Set(prev); next.delete(id); return next; });
      toast.error("Couldn't delete the notification");
      return;
    }
    toast.success("Notification deleted");
    refreshOthers();
  };

  // "Clear all" deletes each notification, a few at a time, because there is no
  // bulk delete endpoint.
  const handleClearAll = async () => {
    const ids = notifications.map((n) => n.id);
    const failed: string[] = [];
    for (let i = 0; i < ids.length; i += 10) {
      const batch = ids.slice(i, i + 10);
      const results = await Promise.all(batch.map((id) =>
        fetch(backendUrl("/api/notifications/" + id), { method: "DELETE", credentials: "include" })
          .then((r) => r.ok)
          .catch(() => false),
      ));
      results.forEach((ok, j) => { if (!ok) failed.push(batch[j]); });
    }
    const deleted = ids.filter((id) => !failed.includes(id));
    setDeletedIds((prev) => new Set([...Array.from(prev), ...deleted]));
    refreshOthers();
    if (failed.length === 0) toast.success(`${deleted.length} notification${deleted.length === 1 ? "" : "s"} deleted`);
    else toast.error(`${failed.length} of ${ids.length} notifications could not be deleted. Try again.`);
  };

  const emptyCopy: Record<FilterTab, { title: string; description: string }> = {
    all: { title: "No notifications", description: "You don't have any notifications yet" },
    unread: { title: "All caught up", description: "You have no unread notifications" },
    team: { title: "No team notifications", description: "Invites and new members show up here." },
    alerts: { title: "No alerts", description: "Failed payments, broken links and failing webhooks show up here." },
  };

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex items-center justify-between gap-3">
        <div className="flex items-center gap-2.5 min-w-0">
          <h1 className="text-2xl font-bold tracking-tight">Notifications</h1>
          {unreadCount > 0 && (
            <Badge className="bg-primary/10 text-primary border-primary/20 shrink-0">
              {unreadCount} unread
            </Badge>
          )}
        </div>
        <div className="flex items-center gap-2 shrink-0">
          {unreadCount > 0 && (
            <Button variant="outline" size="sm" onClick={() => { void handleMarkAllRead(); }} className="h-9 gap-1 px-3" aria-label="Mark all read">
              <IconChecks className="h-3.5 w-3.5" />
              <span className="hidden sm:inline">Mark all read</span>
            </Button>
          )}
          {notifications.length > 0 && (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="outline" size="icon" className="h-9 w-9" aria-label="More actions">
                  <IconDots className="h-4 w-4" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onSelect={() => setClearOpen(true)} className="text-xs text-[var(--danger)] focus:text-[var(--danger)]">
                  <IconTrash className="h-3.5 w-3.5 mr-2" />
                  Delete all notifications
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          )}
        </div>
      </div>

      {/* Filter tabs */}
      <Tabs value={activeTab} onValueChange={(v) => setActiveTab(v as FilterTab)}>
        <TabsList className="w-full sm:w-auto justify-start overflow-x-auto">
          <TabsTrigger value="all" className="gap-1 shrink-0">
            All
            <Badge variant="secondary" className="text-[11px] px-1.5 h-4">
              {notifications.length}
            </Badge>
          </TabsTrigger>
          <TabsTrigger value="unread" className="gap-1 shrink-0">
            Unread
            {unreadCount > 0 && (
              <Badge className="bg-primary/10 text-primary border-primary/20 text-[11px] px-1.5 h-4">
                {unreadCount}
              </Badge>
            )}
          </TabsTrigger>
          <TabsTrigger value="team" className="shrink-0">Team</TabsTrigger>
          <TabsTrigger value="alerts" className="shrink-0">Alerts</TabsTrigger>
        </TabsList>

        <TabsContent value={activeTab} className="mt-6">
          {isLoading ? (
            <div className="space-y-3" aria-busy="true" aria-label="Loading notifications">
              {Array.from({ length: 5 }).map((_, i) => (
                <Card key={i}>
                  <CardContent className="p-4">
                    <div className="flex items-start gap-3">
                      <Skeleton className="h-9 w-9 rounded-full" />
                      <div className="space-y-2 flex-1">
                        <Skeleton className="h-4 w-32" />
                        <Skeleton className="h-3 w-64" />
                      </div>
                    </div>
                  </CardContent>
                </Card>
              ))}
            </div>
          ) : isError && !apiNotifications ? (
            // A failed load says so rather than "You don't have any
            // notifications yet".
            <EmptyState
              icon={IconAlertTriangle}
              title="Couldn't load notifications"
              description="Check your connection and try again."
              actionLabel={isFetching ? "Retrying…" : "Try again"}
              actionIcon={IconRefresh}
              onAction={() => { void refetch(); }}
            />
          ) : filteredNotifications.length > 0 ? (
            <div className="space-y-2">
              {filteredNotifications.map((notification) => {
                const Icon = NOTIFICATION_ICONS[notification.type] || IconBell;
                const iconColor = NOTIFICATION_COLORS[notification.type] || "text-muted-foreground";
                const path = internalPath(notification.link);

                return (
                  <Card
                    key={notification.id}
                    className={cn(
                      "group relative transition-colors cursor-pointer hover:bg-secondary/30",
                      !notification.read && "bg-secondary/40 border-primary/20"
                    )}
                    onClick={() => openNotification(notification)}
                  >
                    <CardContent className="p-4">
                      <div className="flex items-start gap-3">
                        <div className={cn(
                          "flex h-9 w-9 shrink-0 items-center justify-center rounded-full",
                          notification.read ? "bg-secondary" : "bg-primary/10"
                        )}>
                          <Icon className={cn("h-4 w-4", notification.read ? "text-muted-foreground" : iconColor)} aria-hidden />
                        </div>
                        <div className="flex-1 min-w-0">
                          <div className="flex items-start justify-between gap-2">
                            <div className="min-w-0">
                              {/* The keyboard way in: the whole card is clickable
                                  with a mouse, but a card is not focusable. */}
                              <button
                                type="button"
                                className={cn(
                                  "text-left text-sm rounded-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                                  !notification.read && "font-medium"
                                )}
                                onClick={(e) => { e.stopPropagation(); openNotification(notification); }}
                              >
                                {!notification.read && <span className="sr-only">Unread: </span>}
                                {notification.title}
                                {path && <span className="sr-only"> (opens {path})</span>}
                              </button>
                              {/* Written by an operator in the console; only the
                                  backend can create this type. */}
                              {notification.type === "admin_message" && (
                                <Badge variant="outline" className="ml-2 align-middle text-[11px] font-medium">
                                  From the TRIMS team
                                </Badge>
                              )}
                              {/* pre-line keeps the paragraphs of a longer message. */}
                              <p className="text-sm text-muted-foreground break-words whitespace-pre-line">{notification.message}</p>
                            </div>
                            <div className="flex items-center gap-2 shrink-0 pr-3">
                              <time
                                dateTime={notification.createdAt || undefined}
                                title={safeFullDate(notification.createdAt)}
                                className="text-xs text-muted-foreground"
                              >
                                {safeTimeAgo(notification.createdAt)}
                              </time>
                              <DropdownMenu>
                                <DropdownMenuTrigger asChild>
                                  {/* Hover-only on desktop pointers; always shown on
                                      touch, and shown on keyboard focus. */}
                                  <Button
                                    variant="ghost"
                                    size="icon"
                                    aria-label="Notification actions"
                                    className="h-7 w-7 transition-opacity sm:opacity-0 sm:group-hover:opacity-100 sm:focus-visible:opacity-100 sm:data-[state=open]:opacity-100 [@media(hover:none)]:opacity-100"
                                    onClick={(e) => e.stopPropagation()}
                                  >
                                    <IconDots className="h-3.5 w-3.5" />
                                  </Button>
                                </DropdownMenuTrigger>
                                <DropdownMenuContent align="end" className="w-40" onClick={(e) => e.stopPropagation()}>
                                  {!notification.read && (
                                    <DropdownMenuItem
                                      className="text-xs"
                                      onSelect={() => { void handleMarkRead(notification.id); }}
                                    >
                                      <IconCheck className="h-3.5 w-3.5 mr-2" />
                                      Mark as read
                                    </DropdownMenuItem>
                                  )}
                                  <DropdownMenuItem
                                    className="text-xs text-[var(--danger)] focus:text-[var(--danger)]"
                                    onSelect={() => { void handleDelete(notification.id); }}
                                  >
                                    <IconTrash className="h-3.5 w-3.5 mr-2" />
                                    Delete
                                  </DropdownMenuItem>
                                </DropdownMenuContent>
                              </DropdownMenu>
                            </div>
                          </div>
                          {!notification.read && (
                            <div className="w-2 h-2 rounded-full bg-primary absolute top-4 right-2" aria-hidden />
                          )}
                        </div>
                      </div>
                    </CardContent>
                  </Card>
                );
              })}
              {(apiNotifications?.length ?? 0) >= SERVER_LIMIT && (
                <p className="pt-2 text-center text-xs text-muted-foreground">
                  Showing your latest {SERVER_LIMIT} notifications.
                </p>
              )}
            </div>
          ) : (
            <EmptyState
              variant="default"
              icon={IconBell}
              title={emptyCopy[activeTab as FilterTab].title}
              description={emptyCopy[activeTab as FilterTab].description}
            />
          )}
        </TabsContent>
      </Tabs>

      <ConfirmationDialog
        open={clearOpen}
        onOpenChange={setClearOpen}
        title="Delete all notifications?"
        description={`This deletes ${notifications.length} notification${notifications.length === 1 ? "" : "s"}. This can't be undone.`}
        confirmLabel="Delete all"
        variant="destructive"
        onConfirm={handleClearAll}
      />
    </div>
  );
}
