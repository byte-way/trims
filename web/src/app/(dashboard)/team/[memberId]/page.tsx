"use client";

// Cloudflare Pages (next-on-pages) requires dynamic routes to run on the edge runtime.
export const runtime = "edge";

import { useState } from "react";
import { useParams, useRouter } from "next/navigation";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import Link from "next/link";
import { formatDistanceToNow } from "date-fns";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import { Skeleton } from "@/components/ui/skeleton";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem,
  DropdownMenuLabel, DropdownMenuSeparator, DropdownMenuTrigger,
  DropdownMenuRadioGroup, DropdownMenuRadioItem,
} from "@/components/ui/dropdown-menu";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { LinkCard, LinkCardSkeleton } from "@/components/links/link-card";
import { EmptyState } from "@/components/shared/empty-state";
import { ConfirmationDialog } from "@/components/shared/confirmation-dialog";
import { cn } from "@/lib/utils";
import { api, apiFetch, ApiError, queryKeys } from "@/lib/api";
import type { Link as LinkType } from "@/lib/api";
import { useAuth } from "@/lib/auth-context";
import { useAppStore } from "@/lib/store";
import { IconActivity, IconCalendar, IconChevronRight, IconClick, IconClock, IconCrown, IconDots, IconLink, IconLoader2, IconMail, IconShield, IconUser, IconUserMinus } from "@tabler/icons-react";

// GET /api/team/members/{id}. `role` is the raw API value ("editor"), and
// lastActiveAt is null when the member has no session on record.
interface MemberDetail {
  id: string;
  name: string;
  email: string;
  picture?: string | null;
  role: string;
  joinedAt: string;
  lastActiveAt?: string | null;
  linksCreated?: number;
  totalClicks?: number;
}

interface ActivityEntry {
  id: string;
  action: string;
  resourceType?: string;
  resourceId?: string;
  description?: string;
  timestamp: string;
}

// Humanize an audit action code like "link.created" into "Created link".
function humanizeAction(action: string): string {
  const parts = action.split(".");
  const resource = parts[0]?.replace(/_/g, " ") ?? action;
  const verbRaw = (parts[1] ?? "").replace(/_/g, " ");
  const verbMap: Record<string, string> = {
    created: "Created", updated: "Updated", deleted: "Deleted",
    archived: "Archived", restored: "Restored", role_changed: "Changed role for",
    invited: "Invited", removed: "Removed", joined: "Joined",
  };
  const verb = verbMap[parts[1] ?? ""] || (verbRaw ? verbRaw.charAt(0).toUpperCase() + verbRaw.slice(1) : "");
  return verb ? `${verb} ${resource}`.trim() : action;
}

const ROLE_CONFIG = {
  owner: { label: "Owner", icon: IconCrown, class: "text-[var(--warning)]" },
  admin: { label: "Admin", icon: IconShield, class: "text-[var(--accent)]" },
  editor: { label: "Editor", icon: IconUser, class: "text-primary" },
  viewer: { label: "Viewer", icon: IconUser, class: "text-muted-foreground" },
  client: { label: "Client", icon: IconUser, class: "text-muted-foreground" },
};

// Roles the menu can assign (owner can't be assigned).
const ASSIGNABLE_ROLES = ["admin", "editor", "viewer"] as const;

// Same rule as team/page.tsx: owners and admins change roles and remove
// members. The backend returns 403 for anyone else, for your own membership and
// for the owner's.
const MANAGER_ROLES = new Set<string>(["owner", "admin"]);

// "Name (email)", or just the email when the backend filled the name with it.
function memberLabel(m?: { name?: string | null; email?: string | null } | null) {
  const name = (m?.name || "").trim();
  const email = (m?.email || "").trim();
  if (name && email && name !== email) return `${name} (${email})`;
  return name || email || "this member";
}

// A failed query must not read as "Member not found" or "No links created".
function LoadError({ what, error, onRetry, retrying }: { what: string; error: unknown; onRetry: () => void; retrying?: boolean }) {
  return (
    <div role="alert" className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-destructive/40 p-4 text-sm">
      <p className="min-w-0 break-words">
        Couldn&apos;t load {what}.
        {error instanceof Error && error.message && <span className="text-muted-foreground"> {error.message}</span>}
      </p>
      <Button size="sm" variant="outline" onClick={onRetry} disabled={retrying}>
        {retrying && <IconLoader2 className="mr-2 h-3 w-3 animate-spin" />}
        Retry
      </Button>
    </div>
  );
}

export default function TeamMemberPage() {
  const params = useParams();
  const router = useRouter();
  const memberId = params.memberId as string;
  // Encoded so the id from the URL stays one path segment; see campaigns in lib/api.
  const memberPath = `/api/team/members/${encodeURIComponent(memberId)}`;

  const [activeTab, setActiveTab] = useState("activity");
  const [removeDialogOpen, setRemoveDialogOpen] = useState(false);
  const [linkToDelete, setLinkToDelete] = useState<LinkType | null>(null);
  const [selectedLinkIds, setSelectedLinkIds] = useState<Set<string>>(new Set());
  const queryClient = useQueryClient();

  const toggleLinkSelected = (id: string) => {
    setSelectedLinkIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  // Every call goes through apiFetch with the encoded memberPath above, so server
  // errors, step-up and plan prompts are handled in one place. Writes send only
  // admin / editor / viewer (ASSIGNABLE_ROLES), the API's own role names.
  // Fetch member data
  const { data: member, isLoading, isError, error: memberError, refetch: refetchMember, isFetching: memberFetching } = useQuery({
    queryKey: ["team", "member", memberId],
    queryFn: () => apiFetch<MemberDetail>(memberPath),
  });

  // Fetch member's links
  const {
    data: links, isLoading: linksLoading, isError: linksIsError, error: linksError,
    refetch: refetchLinks, isFetching: linksFetching,
  } = useQuery({
    queryKey: ["team", "member", memberId, "links"],
    queryFn: () => apiFetch<LinkType[]>(`${memberPath}/links`),
  });

  // Fetch member's recent activity (audit log)
  const {
    data: activity, isLoading: activityLoading, isError: activityIsError, error: activityError,
    refetch: refetchActivity, isFetching: activityFetching,
  } = useQuery({
    queryKey: ["team", "member", memberId, "activity"],
    queryFn: () => apiFetch<ActivityEntry[]>(`${memberPath}/activity`),
  });

  const memberData = member;
  const roleConfig = ROLE_CONFIG[(memberData?.role as keyof typeof ROLE_CONFIG)] || ROLE_CONFIG.editor;
  const RoleIcon = roleConfig.icon;
  const memberNotFound = memberError instanceof ApiError && memberError.status === 404;

  // Who may act on this member (see MANAGER_ROLES). The cast is the one
  // team/page.tsx explains: the runtime workspace carries `role`.
  const myRole = useAppStore((s) => (s.activeWorkspace as { role?: string } | null)?.role) || "";
  const canManage = MANAGER_ROLES.has(myRole);
  const { user } = useAuth();
  const isSelf = !!memberData?.email && memberData.email.toLowerCase() === (user?.email || "").toLowerCase();

  const handleRemove = async () => {
    try {
      await apiFetch(memberPath, { method: "DELETE" });
      toast.success("Member removed from workspace");
      setRemoveDialogOpen(false);
      // Mark the team caches stale without refetching this page's queries: the
      // member is gone, so a refetch here would only flash "Member not found".
      queryClient.invalidateQueries({ queryKey: queryKeys.team.all, refetchType: "none" });
      router.push("/team");
    } catch (err) {
      // ApiError carries the server's reason as its message.
      toast.error(err instanceof Error ? err.message : "Failed to remove member");
    }
  };

  const changeRole = useMutation({
    mutationFn: (newRole: string) =>
      apiFetch(memberPath, { method: "PATCH", body: JSON.stringify({ role: newRole }) }),
    onSuccess: (_res: unknown, newRole: string) => {
      toast.success(`Role changed to ${ROLE_CONFIG[newRole as keyof typeof ROLE_CONFIG]?.label ?? newRole}`);
      // This page's role chip and the /team list.
      queryClient.invalidateQueries({ queryKey: queryKeys.team.all });
    },
    onError: (err: unknown) => {
      toast.error(err instanceof Error ? err.message : "Failed to change role");
    },
  });

  const handleCopyLink = async (link: LinkType) => {
    try {
      await navigator.clipboard.writeText(link.shortUrl);
      toast.success("Link copied");
    } catch {
      toast.error("Could not copy link");
    }
  };

  const handleDeleteLink = async () => {
    if (!linkToDelete) return;
    try {
      await api.links.delete(linkToDelete.id);
      toast.success("Link deleted");
      setLinkToDelete(null);
      queryClient.invalidateQueries({ queryKey: ["team", "member", memberId, "links"] });
      queryClient.invalidateQueries({ queryKey: ["team", "member", memberId] });
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to delete link");
    }
  };

  return (
    <div className="space-y-6">
      {/* Breadcrumb */}
      <nav className="flex items-center gap-1 text-sm text-muted-foreground">
        <Link href="/team" className="hover:text-foreground transition-colors">
          Team
        </Link>
        <IconChevronRight className="h-4 w-4 shrink-0" />
        <span className="min-w-0 truncate text-foreground font-medium">{memberData?.name ?? "Member"}</span>
      </nav>

      {/* Member Header */}
      <Card>
        <CardContent className="p-6">
          {isLoading ? (
            <div className="flex items-center gap-4">
              <Skeleton className="h-16 w-16 rounded-full" />
              <div className="space-y-2">
                <Skeleton className="h-6 w-32" />
                <Skeleton className="h-4 w-48" />
              </div>
            </div>
          ) : isError && !memberNotFound ? (
            <LoadError what="this member" error={memberError} onRetry={() => refetchMember()} retrying={memberFetching} />
          ) : isError || !memberData ? (
            <EmptyState
              variant="team"
              title="Member not found"
              description="This member could not be loaded. They may have been removed from the workspace."
            />
          ) : (
            <div className="flex flex-col sm:flex-row sm:items-start sm:justify-between gap-4">
              {/* min-w-0 / break-all: a long name or email wraps at 360px
                  instead of pushing the card wider than the screen. */}
              <div className="flex min-w-0 items-start gap-4">
                <Avatar className="h-16 w-16 shrink-0">
                  <AvatarImage src={memberData.picture || undefined} />
                  <AvatarFallback className="bg-primary/10 text-primary text-xl">
                    {(memberData.name || "?").charAt(0).toUpperCase()}
                  </AvatarFallback>
                </Avatar>
                <div className="min-w-0 space-y-1">
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                    <h1 className="min-w-0 break-words text-xl font-bold">{memberData.name}</h1>
                    <div className={cn("flex items-center gap-1", roleConfig.class)}>
                      <RoleIcon className="h-4 w-4" />
                      <span className="text-xs font-medium">{roleConfig.label}</span>
                    </div>
                  </div>
                  <div className="flex items-center gap-1 text-sm text-muted-foreground">
                    <IconMail className="h-4 w-4 shrink-0" />
                    <span className="min-w-0 break-all">{memberData.email}</span>
                  </div>
                  <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted-foreground mt-2">
                    <div className="flex items-center gap-1">
                      <IconCalendar className="h-3 w-3" />
                      Joined {formatDistanceToNow(new Date(memberData.joinedAt), { addSuffix: true })}
                    </div>
                    <div className="flex items-center gap-1">
                      <IconClock className="h-3 w-3" />
                      {/* null = no session on record; new Date(null) read as 1970. */}
                      {memberData.lastActiveAt
                        ? `Active ${formatDistanceToNow(new Date(memberData.lastActiveAt), { addSuffix: true })}`
                        : "Never active"}
                    </div>
                  </div>
                </div>
              </div>
              {canManage && !isSelf && memberData.role !== "owner" && (
                <DropdownMenu>
                  <DropdownMenuTrigger asChild>
                    <Button variant="outline" size="icon" className="h-8 w-8 shrink-0" aria-label={`Actions for ${memberLabel(memberData)}`}
                      disabled={changeRole.isPending}>
                      {changeRole.isPending ? <IconLoader2 className="h-4 w-4 animate-spin" /> : <IconDots className="h-4 w-4" />}
                    </Button>
                  </DropdownMenuTrigger>
                  <DropdownMenuContent align="end" className="w-44">
                    <DropdownMenuLabel className="text-[11px]">Change Role</DropdownMenuLabel>
                    {/* Radio items mark the current role; choosing it again sends nothing. */}
                    <DropdownMenuRadioGroup
                      value={memberData.role}
                      onValueChange={(value: string) => { if (value !== memberData.role) changeRole.mutate(value); }}
                    >
                      {ASSIGNABLE_ROLES.map((r) => (
                        <DropdownMenuRadioItem key={r} value={r} className="text-xs" disabled={changeRole.isPending}>
                          {ROLE_CONFIG[r].label}
                        </DropdownMenuRadioItem>
                      ))}
                    </DropdownMenuRadioGroup>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem
                      className="text-xs text-[var(--danger)] focus:text-[var(--danger)]"
                      onClick={() => setRemoveDialogOpen(true)}
                    >
                      <IconUserMinus className="h-3.5 w-3.5 mr-2" />
                      Remove from workspace
                    </DropdownMenuItem>
                  </DropdownMenuContent>
                </DropdownMenu>
              )}
            </div>
          )}
        </CardContent>
      </Card>

      {/* Stats */}
      <div className="grid gap-4 sm:grid-cols-2">
        <Card>
          <CardContent className="pt-6">
            <div className="flex items-center justify-between">
              <div>
                <p className="text-xs text-muted-foreground uppercase tracking-wider">Links Created</p>
                <p className="text-2xl font-bold mt-1">
                  {isLoading ? <Skeleton className="h-8 w-16" /> : isError ? "—" : (memberData?.linksCreated ?? 0)}
                </p>
              </div>
              <div className="h-10 w-10 rounded-lg bg-primary/10 flex items-center justify-center">
                <IconLink className="h-5 w-5 text-primary" />
              </div>
            </div>
          </CardContent>
        </Card>
        <Card>
          <CardContent className="pt-6">
            <div className="flex items-center justify-between">
              <div>
                <p className="text-xs text-muted-foreground uppercase tracking-wider">Total Clicks</p>
                <p className="text-2xl font-bold mt-1">
                  {isLoading ? <Skeleton className="h-8 w-20" /> : isError ? "—" : (memberData?.totalClicks ?? 0).toLocaleString()}
                </p>
              </div>
              <div className="h-10 w-10 rounded-lg bg-blue-500/10 flex items-center justify-center">
                <IconClick className="h-5 w-5 text-[var(--accent)]" />
              </div>
            </div>
          </CardContent>
        </Card>
      </div>

      {/* Tabs */}
      <Tabs value={activeTab} onValueChange={setActiveTab}>
        <TabsList>
          <TabsTrigger value="activity">Activity</TabsTrigger>
          <TabsTrigger value="links">Links</TabsTrigger>
        </TabsList>

        {/* Activity Tab */}
        <TabsContent value="activity" className="mt-6">
          <Card>
            <CardHeader>
              <CardTitle className="text-base">Recent Activity</CardTitle>
              <CardDescription>Last 50 actions by this member</CardDescription>
            </CardHeader>
            <CardContent>
              {activityLoading ? (
                <div className="space-y-4">
                  {Array.from({ length: 4 }).map((_, i) => (
                    <div key={i} className="flex items-center gap-3 py-2">
                      <Skeleton className="h-8 w-8 rounded-full" />
                      <div className="flex-1 space-y-1.5">
                        <Skeleton className="h-4 w-48" />
                        <Skeleton className="h-3 w-24" />
                      </div>
                    </div>
                  ))}
                </div>
              ) : activityIsError ? (
                <LoadError what="recent activity" error={activityError} onRetry={() => refetchActivity()} retrying={activityFetching} />
              ) : activity && activity.length > 0 ? (
                <div className="space-y-4">
                  {activity.map((entry) => {
                    const target = entry.description || entry.resourceId || entry.resourceType || "";
                    return (
                      <div key={entry.id} className="flex items-center gap-3 py-2 border-b border-border/50 last:border-0">
                        <div className="flex h-8 w-8 items-center justify-center rounded-full bg-secondary">
                          <IconActivity className="h-4 w-4 text-muted-foreground" />
                        </div>
                        <div className="flex-1 min-w-0">
                          <p className="text-sm">
                            {humanizeAction(entry.action)}
                            {target && (
                              <>
                                {" "}
                                <span className="text-primary font-medium">{target}</span>
                              </>
                            )}
                          </p>
                          <p className="text-xs text-muted-foreground">
                            {formatDistanceToNow(new Date(entry.timestamp), { addSuffix: true })}
                          </p>
                        </div>
                      </div>
                    );
                  })}
                </div>
              ) : (
                <EmptyState
                  variant="default"
                  title="No recent activity"
                  description="This member's actions will appear here as they work in the workspace."
                />
              )}
            </CardContent>
          </Card>
        </TabsContent>

        {/* Links Tab */}
        <TabsContent value="links" className="space-y-4 mt-6">
          {links && (
            <p className="text-sm text-muted-foreground">
              {links.length} {links.length === 1 ? "link" : "links"} created by this member
            </p>
          )}

          {linksLoading ? (
            <div className="grid gap-4 sm:grid-cols-2">
              {Array.from({ length: 3 }).map((_, i) => (
                <LinkCardSkeleton key={i} />
              ))}
            </div>
          ) : linksIsError ? (
            <LoadError what="this member's links" error={linksError} onRetry={() => refetchLinks()} retrying={linksFetching} />
          ) : links && links.length > 0 ? (
            <div className="grid gap-4 sm:grid-cols-2">
              {links.map((link: LinkType, i: number) => (
                <LinkCard
                  key={link.id}
                  // A two-column grid: cards, not table rows squeezed to half width.
                  variant="grid"
                  link={link}
                  selected={selectedLinkIds.has(link.id)}
                  index={i}
                  onSelect={() => toggleLinkSelected(link.id)}
                  onCopy={() => handleCopyLink(link)}
                  onDelete={() => setLinkToDelete(link)}
                />
              ))}
            </div>
          ) : (
            <EmptyState
              variant="links"
              title="No links created"
              description="This member hasn't created any links yet"
            />
          )}
        </TabsContent>
      </Tabs>

      {/* Remove Confirmation */}
      <ConfirmationDialog
        open={removeDialogOpen}
        onOpenChange={setRemoveDialogOpen}
        title="Remove Team Member"
        description={`Remove ${memberLabel(memberData)} from this workspace? They lose access right away. Links they created stay in the workspace.`}
        confirmLabel="Remove"
        variant="destructive"
        onConfirm={handleRemove}
      />

      {/* Delete Link Confirmation */}
      <ConfirmationDialog
        open={!!linkToDelete}
        onOpenChange={(open) => { if (!open) setLinkToDelete(null); }}
        title="Delete Link"
        description={linkToDelete ? `Delete ${linkToDelete.shortUrl}? This permanently removes the link and its analytics. This cannot be undone.` : ""}
        confirmLabel="Delete"
        variant="destructive"
        onConfirm={handleDeleteLink}
      />
    </div>
  );
}
