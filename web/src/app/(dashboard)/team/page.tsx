"use client";

import { useState } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { formatDistanceToNow } from "date-fns";
import { motion } from "framer-motion";
import {
  IconClock, IconCrown, IconDots, IconLoader2, IconMail, IconPlus,
  IconShield, IconTrash, IconUser, IconUserMinus, IconUsers,
} from "@tabler/icons-react";
import { useAuth } from "@/lib/auth-context";
import { Button } from "@/components/ui/button";
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem,
  DropdownMenuSeparator, DropdownMenuTrigger, DropdownMenuLabel,
  DropdownMenuRadioGroup, DropdownMenuRadioItem,
} from "@/components/ui/dropdown-menu";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter,
  DialogHeader, DialogTitle, DialogTrigger,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select, SelectContent, SelectItem, SelectTrigger, SelectValue,
} from "@/components/ui/select";
import { ConfirmationDialog } from "@/components/shared/confirmation-dialog";
import { cn } from "@/lib/utils";
import { useAppStore } from "@/lib/store";
import { api, apiFetch, queryKeys, ApiError } from "@/lib/api";
import type { TeamInvite, TeamMember } from "@/lib/api";
import { useUpgrade, ProBadge } from "@/components/billing/premium-lock";
import { useFeatureAccess } from "@/lib/hooks/use-plan-features";
import { toast } from "sonner";

const ROLE_CONFIG = {
  owner:  { label: "Owner",  icon: IconCrown,  cls: "text-[#F59E0B]" },
  admin:  { label: "Admin",  icon: IconShield, cls: "text-[#3B82F6]" },
  editor: { label: "Editor", icon: IconUser,   cls: "text-[var(--brand)]" },
  viewer: { label: "Viewer", icon: IconUser,   cls: "text-[var(--text-300)]" },
  client: { label: "Client", icon: IconUser,   cls: "text-[var(--text-300)]" },
} as const;

// Roles that can invite / change roles / remove members. Everything else
// (editor, viewer, client) is read-only on this page. This mirrors the backend
// `requireWorkspaceRoleAtLeast("admin")` gate on all mutation endpoints.
const MANAGER_ROLES = new Set<string>(["owner", "admin"]);

// Roles an admin can give, and what each may do. The values are what the API
// accepts. "Editor" is also the name the backend, invite email and member page use.
const ASSIGNABLE_ROLES = [
  { value: "admin",  label: "Admin",  description: "Can invite and remove members and change roles" },
  { value: "editor", label: "Editor", description: "Can create and edit links" },
  { value: "viewer", label: "Viewer", description: "View only" },
] as const;

// Mirrors serializeTeamRole in src/lib/api.ts (not exported): the list
// normalizer renames "editor" to "member", and the API only accepts "editor".
function serializeRole(role: string) {
  return role === "member" ? "editor" : role;
}

// "Name (email)", or just the email when the name is the email (no name set).
function memberLabel(m: { name?: string | null; email?: string | null }) {
  const name = (m.name || "").trim();
  const email = (m.email || "").trim();
  if (name && email && name !== email) return `${name} (${email})`;
  return name || email || "this member";
}

// Invites expire after 48 hours. The list marks them status "expired", and a
// pending one can pass expiresAt before the backend flips it.
function isInviteExpired(invite: TeamInvite) {
  return invite.status === "expired" || (!!invite.expiresAt && new Date(invite.expiresAt).getTime() <= Date.now());
}

function isUpgradeRequired(err: unknown) {
  return err instanceof ApiError && (err.body as { code?: string } | null)?.code === "upgrade_required";
}

// The invitation POST /api/team returns. Its email is best effort: the server
// answers 201 even when sending failed, with email_sent false and the link.
interface CreatedInvitation {
  email: string;
  email_sent?: boolean;
  email_error?: string;
  invite_url?: string;
}

// One invitation. Posting an address again is also how "Resend" works: it
// refreshes a pending invitation (new link, new 48 hours) or replaces an expired one.
function postInvite(workspaceId: string, email: string, role: string) {
  return apiFetch<{ invitation?: CreatedInvitation }>(`/api/team?workspace=${encodeURIComponent(workspaceId)}`, {
    method: "POST",
    body: JSON.stringify({ email, role: serializeRole(role) }),
  });
}

async function copyInviteLinks(text: string, count: number) {
  try {
    await navigator.clipboard.writeText(text);
    toast.success(count === 1 ? "Invite link copied" : "Invite links copied");
  } catch {
    toast.error("Couldn't copy the invite link. Copy it from here:", { description: text });
  }
}

// Invitations whose email didn't go out still work: offer their links to share.
function warnUnsent(unsent: CreatedInvitation[]) {
  if (unsent.length === 0) return;
  const withLink = unsent.filter((i) => !!i.invite_url);
  const names = unsent.map((i) => i.email).join(", ");
  const text = withLink.length === 1
    ? withLink[0].invite_url ?? ""
    : withLink.map((i) => `${i.email}: ${i.invite_url}`).join("\n");
  toast.warning(
    unsent.length === 1
      ? `Invitation created for ${names}, but the email wasn't sent. Share the invite link instead.`
      : `Invitations created for ${names}, but the emails weren't sent. Share the invite links instead.`,
    {
      duration: 20000,
      ...(withLink.length > 0
        ? { action: { label: withLink.length === 1 ? "Copy link" : "Copy links", onClick: () => { void copyInviteLinks(text, withLink.length); } } }
        : {}),
    },
  );
}

// Invite Modal
function InviteModal({ children, workspaceId }: { children: React.ReactNode; workspaceId: string }) {
  const queryClient = useQueryClient();
  const openUpgrade = useUpgrade();
  const [open, setOpen] = useState(false);
  const [emails, setEmails] = useState("");
  const [role, setRole] = useState("editor");
  // Per-address failures from the last send, shown under the field.
  const [failures, setFailures] = useState<{ email: string; message: string }[]>([]);

  // One POST per address, each settled on its own. api.team.invite used
  // Promise.all: it rejected on the first failure while the other requests still
  // went through, and it discarded every response, so "Invites sent" showed even
  // when no email went out.
  const inviteMutation = useMutation({
    mutationFn: async (data: { emails: string[]; role: string }) => {
      const results = await Promise.allSettled(data.emails.map((email) => postInvite(workspaceId, email, data.role)));
      return results.map((result, i) => ({ email: data.emails[i], result }));
    },
    onSuccess: (outcomes: { email: string; result: PromiseSettledResult<{ invitation?: CreatedInvitation }> }[]) => {
      const created: CreatedInvitation[] = [];
      const failed: { email: string; message: string }[] = [];
      let upgradeBody: { error?: string; feature?: string; requiredPlan?: string } | null = null;
      for (const { email, result } of outcomes) {
        if (result.status === "fulfilled") {
          created.push(result.value?.invitation ?? { email });
          continue;
        }
        if (isUpgradeRequired(result.reason)) {
          upgradeBody = ((result.reason as ApiError).body ?? null) as { error?: string; feature?: string; requiredPlan?: string } | null;
        }
        // Surface the real backend message so the user knows what to fix (already
        // a member, invalid address, seat limit...) instead of a generic "Failed".
        failed.push({ email, message: result.reason instanceof Error ? result.reason.message : "Couldn't send this invitation." });
      }

      const sent = created.filter((i) => i.email_sent !== false);
      if (sent.length === 1) toast.success(`Invitation sent to ${sent[0].email}`);
      else if (sent.length > 1) toast.success(`${sent.length} invitations sent`);
      warnUnsent(created.filter((i) => i.email_sent === false));

      // Keep only the addresses that failed, so sending again doesn't re-invite
      // the ones that worked.
      setFailures(failed);
      setEmails(failed.map((f) => f.email).join(", "));
      if (upgradeBody) {
        // Plan-gated (e.g. seat limit): open the upgrade modal instead of a
        // generic toast (the fetcher has already opened it), and close this
        // dialog rather than stack the two.
        setOpen(false);
        openUpgrade({ feature: upgradeBody.feature || "team_members", requiredPlan: upgradeBody.requiredPlan || "business", message: upgradeBody.error });
      } else if (failed.length === 0) {
        setOpen(false);
      }
    },
    onError: (err: unknown) => {
      toast.error(err instanceof Error ? err.message : "Failed to send invites");
    },
    // Members and pending invites are separate queries under ["team"].
    onSettled: () => queryClient.invalidateQueries({ queryKey: queryKeys.team.all }),
  });

  const submit = () => {
    // One request per address: a repeat would only replace the first one's link.
    const seen = new Set<string>();
    const list = emails.split(",").map((e) => e.trim()).filter((e) => {
      const key = e.toLowerCase();
      if (!e || seen.has(key)) return false;
      seen.add(key);
      return true;
    });
    if (list.length === 0 || inviteMutation.isPending) return;
    setFailures([]);
    inviteMutation.mutate({ emails: list, role });
  };

  return (
    <Dialog open={open} onOpenChange={(o) => { setOpen(o); if (o) setFailures([]); }}>
      <DialogTrigger asChild>{children}</DialogTrigger>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>Invite Team Members</DialogTitle>
          <DialogDescription>Send invitations to collaborate on this workspace.</DialogDescription>
        </DialogHeader>
        {/* noValidate: the browser treats "a@x.com, b@y.com," (trailing comma) as an
            invalid type="email" multiple value and would block submit. Addresses are
            checked per email by the server, and failures show under the field. */}
        <form noValidate className="grid gap-4" onSubmit={(e) => { e.preventDefault(); submit(); }}>
        <div className="space-y-4 py-3">
          <div className="space-y-2">
            <Label htmlFor="invite-emails">Email addresses</Label>
            <Input
              id="invite-emails"
              type="email"
              multiple
              inputMode="email"
              placeholder="name@company.com, another@company.com"
              value={emails}
              onChange={(e) => { setEmails(e.target.value); if (failures.length > 0) setFailures([]); }}
              aria-invalid={failures.length > 0}
              aria-describedby={failures.length > 0 ? "invite-emails-help invite-emails-error" : "invite-emails-help"}
            />
            <p id="invite-emails-help" className="text-[12px] text-[var(--text-400)]">Separate multiple emails with commas</p>
            {failures.length > 0 && (
              <div id="invite-emails-error" role="alert" className="space-y-0.5 text-[12px] text-[var(--danger)]">
                {failures.map((f) => (
                  <p key={f.email} className="break-words">{f.email}: {f.message}</p>
                ))}
              </div>
            )}
          </div>
          <div className="space-y-2">
            <Label htmlFor="invite-role">Role</Label>
            <Select value={role} onValueChange={setRole}>
              {/* The trigger shows only the role name; the list adds what it can do. */}
              <SelectTrigger id="invite-role">
                <SelectValue>{ASSIGNABLE_ROLES.find((r) => r.value === role)?.label}</SelectValue>
              </SelectTrigger>
              <SelectContent>
                {ASSIGNABLE_ROLES.map((r) => (
                  <SelectItem key={r.value} value={r.value} textValue={r.label}>
                    <span className="flex flex-col">
                      <span>{r.label}</span>
                      <span className="text-[11px] text-[var(--text-400)]">{r.description}</span>
                    </span>
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => setOpen(false)}>Cancel</Button>
          <Button type="submit" className="bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]"
            disabled={!emails.trim() || inviteMutation.isPending}>
            {inviteMutation.isPending && <IconLoader2 className="h-4 w-4 animate-spin" />}
            Send Invitations
          </Button>
        </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

// Row skeleton
function MemberRowSkeleton() {
  return (
    <div className="flex items-center gap-3 px-4 h-14 border-b border-[var(--border-subtle)]">
      <div className="h-8 w-8 rounded-full bg-[var(--bg-overlay)] shimmer shrink-0" />
      <div className="flex-1 space-y-1.5">
        <div className="h-3.5 w-28 rounded bg-[var(--bg-overlay)] shimmer" />
        <div className="h-2.5 w-40 rounded bg-[var(--bg-overlay)] shimmer" />
      </div>
      <div className="h-4 w-16 rounded bg-[var(--bg-overlay)] shimmer" />
      <div className="hidden md:block h-3 w-20 rounded bg-[var(--bg-overlay)] shimmer" />
      <div className="hidden md:block h-3 w-20 rounded bg-[var(--bg-overlay)] shimmer" />
      <div className="w-8" />
    </div>
  );
}

// Invite trigger: opens the invite dialog. Only rendered for admins/owners.
//
// Two independent reasons the button may not act, and they are not the same:
//   * role: an editor/viewer will never be able to invite, so the button is
//           disabled with an explanation.
//   * plan: a free workspace can invite once it upgrades, so the button stays
//           live, wears a Pro badge, and opens the upgrade modal on click.
//
// Showing the plan gate up front means nobody types addresses and picks a role
// only to learn on send that the feature is not on their plan.
function InviteTrigger({ workspaceId, canManage }: { workspaceId: string; canManage: boolean }) {
  const planAccess = useFeatureAccess("team_members");
  const openUpgrade = useUpgrade();

  if (!canManage) {
    // The reason is visible text: a title on a disabled button never shows on
    // touch, and keyboard users can't focus the button to get it. Not shown
    // before the workspace (and so the caller's role) has loaded.
    return (
      <div className="flex min-w-0 items-center gap-2">
        {workspaceId && <p className="text-[12px] text-[var(--text-400)]">Only admins and owners can invite members.</p>}
        <Button
          disabled
          aria-label="Invite member"
          className="h-9 gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] text-[13px] font-medium px-3 shrink-0 opacity-50 cursor-not-allowed"
          title="Only admins and owners can invite members"
        >
          <IconPlus size={14} stroke={2} />
          <span className="hidden sm:inline">Invite Member</span>
        </Button>
      </div>
    );
  }

  // Plan-denied: keep the button enabled and route it to the upgrade modal. A
  // disabled button would read as "you can never do this", which is wrong: the
  // feature is one upgrade away, and this is the moment to say so.
  if (planAccess === "denied") {
    return (
      <Button
        onClick={() => openUpgrade({
          feature: "team_members",
          message: "Invite teammates to your workspace with the Pro plan.",
        })}
        aria-label="Invite member (Pro plan required)"
        className="h-9 gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] text-[13px] font-medium px-3 shrink-0"
      >
        <IconPlus size={14} stroke={2} />
        <span className="hidden sm:inline">Invite Member</span>
        <ProBadge tone="onBrand" />
      </Button>
    );
  }

  return (
    <InviteModal workspaceId={workspaceId}>
      <Button aria-label="Invite member" className="h-9 gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] text-[13px] font-medium px-3 shrink-0">
        <IconPlus size={14} stroke={2} />
        <span className="hidden sm:inline">Invite Member</span>
      </Button>
    </InviteModal>
  );
}

// Main page
export default function TeamPage() {
  const queryClient = useQueryClient();
  const { activeWorkspace } = useAppStore();
  const { user } = useAuth();
  const workspaceId = activeWorkspace?.id || "";
  // Caller's role in the active workspace, resolved server-side. Everything
  // that mutates state is gated on this: the backend enforces the same rules,
  // so the UI is defense-in-depth (avoid buttons that will 403 on click).
  //
  // The narrow cast handles a subtle TS surface issue: `activeWorkspace` in the store
  // is derived through ReturnType<> from the workspace-store's internal Workspace
  // shape. In some resolutions TS forgets the optional `role` field that
  // /api/workspaces returns. The cast is safe: the runtime data definitely contains
  // `role` (see workspaceResponse in internal/app/workspaces.go).
  const myRole = (activeWorkspace as { role?: string } | null)?.role || "";
  const canManage = MANAGER_ROLES.has(myRole);
  const myEmail = (user?.email || "").toLowerCase();
  const [removeDialogOpen, setRemoveDialogOpen] = useState(false);
  // The whole member, so the confirmation can name who is being removed.
  const [memberToRemove, setMemberToRemove] = useState<TeamMember | null>(null);
  const [cancelDialogOpen, setCancelDialogOpen] = useState(false);
  const [inviteToCancel, setInviteToCancel] = useState<TeamInvite | null>(null);

  const { data: members, isPending, isError, error, refetch, isFetching } = useQuery({
    queryKey: queryKeys.team.list(workspaceId),
    queryFn: () => api.team.members(workspaceId),
    enabled: !!workspaceId,
  });

  const {
    data: invites, isError: invitesIsError, error: invitesError,
    refetch: refetchInvites, isFetching: invitesFetching,
  } = useQuery({
    queryKey: queryKeys.team.invites(workspaceId),
    queryFn: () => api.team.invites(workspaceId),
    enabled: !!workspaceId,
  });

  // TanStack v5: isLoading is false while the query is disabled (before the
  // workspace hydrates), which flashed "No team members yet". isPending is not.
  const loading = !workspaceId || isPending;

  const removeMember = useMutation({
    mutationFn: (memberId: string) => api.team.removeMember(memberId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: queryKeys.team.list(workspaceId) });
      toast.success("Member removed");
      setRemoveDialogOpen(false);
      setMemberToRemove(null);
    },
    onError: (err: unknown) => {
      const msg = err instanceof ApiError ? ((err.body as { error?: string } | null)?.error ?? "Failed to remove member") : "Failed to remove member";
      toast.error(msg);
    },
  });

  const updateRole = useMutation({
    mutationFn: ({ memberId, role }: { memberId: string; role: string }) => api.team.updateRole(memberId, role),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: queryKeys.team.list(workspaceId) });
      toast.success("Role updated");
    },
    onError: (err: unknown) => {
      const msg = err instanceof ApiError ? ((err.body as { error?: string } | null)?.error ?? "Failed to update role") : "Failed to update role";
      toast.error(msg);
    },
  });

  const cancelInvite = useMutation({
    mutationFn: (inviteId: string) => api.team.cancelInvite(inviteId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: queryKeys.team.list(workspaceId) });
      queryClient.invalidateQueries({ queryKey: queryKeys.team.invites(workspaceId) });
      toast.success("Invite cancelled");
    },
    onError: (err: unknown) => {
      const msg = err instanceof ApiError ? ((err.body as { error?: string } | null)?.error ?? "Failed to cancel invite") : "Failed to cancel invite";
      toast.error(msg);
    },
  });

  // There is no resend endpoint: posting the address again with its role
  // refreshes or replaces the invitation (see postInvite).
  const resendInvite = useMutation({
    mutationFn: (invite: TeamInvite) => postInvite(workspaceId, invite.email, invite.role),
    onSuccess: (res: { invitation?: CreatedInvitation }, invite: TeamInvite) => {
      if (res?.invitation?.email_sent === false) warnUnsent([res.invitation]);
      else toast.success(`New invitation sent to ${invite.email}`);
    },
    onError: (err: unknown) => {
      // upgrade_required: the global upgrade modal is already open.
      if (isUpgradeRequired(err)) return;
      toast.error(err instanceof Error ? err.message : "Couldn't resend the invitation");
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: queryKeys.team.all }),
  });

  const pendingInvites = invites || [];
  // Expired invitations stay listed until cancelled or resent, but they do not
  // hold a seat, so they are not counted as invited.
  const expiredInviteCount = pendingInvites.filter(isInviteExpired).length;
  const activeInviteCount = pendingInvites.length - expiredInviteCount;
  const loadError = isError ? error : invitesError;

  return (
    <div className="space-y-5">

        {/* Header */}
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="min-w-0">
            <h1 className="hidden md:block text-2xl font-bold tracking-tight text-[var(--text-100)]">Team</h1>
            <p className="hidden md:block text-sm text-[var(--text-300)] mt-1">Manage workspace members and permissions</p>
          </div>
          <InviteTrigger workspaceId={workspaceId} canManage={canManage} />
        </div>

        {/* Members list */}
        <div className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] overflow-hidden bg-[var(--bg-elevated)]">
          {/* Header */}
          <div className="flex items-center gap-3 px-4 h-10 border-b border-[var(--border-subtle)] bg-[var(--bg-overlay)]">
            <div className="flex items-center gap-2 flex-1">
              <IconUsers size={14} stroke={1.5} className="text-[var(--text-300)]" />
              <span className="text-[12px] font-medium text-[var(--text-200)]">
                Members
              </span>
              {/* Members and invitations counted apart; nothing while loading or errored. */}
              {members && (
                <span className="text-[12px] text-[var(--text-400)]">
                  {members.length} {members.length === 1 ? "member" : "members"}
                  {invites && activeInviteCount > 0 && ` · ${activeInviteCount} invited`}
                </span>
              )}
            </div>
            <span className="hidden sm:block text-[12px] text-[var(--text-400)] w-[70px] text-center">Role</span>
            <span className="hidden md:block text-[12px] text-[var(--text-400)] w-[90px] text-right">Joined</span>
            <span className="hidden md:block text-[12px] text-[var(--text-400)] w-[90px] text-right">Last Active</span>
            <div className="w-8" />
          </div>

          {/* Loading */}
          {loading && Array.from({ length: 3 }).map((_, i) => <MemberRowSkeleton key={i} />)}

          {/* Member rows */}
          {members && members.map((member, i) => {
            const cfg = ROLE_CONFIG[member.role as keyof typeof ROLE_CONFIG] || ROLE_CONFIG.editor;
            const RoleIcon = cfg.icon;
            const rolePending = updateRole.isPending && updateRole.variables?.memberId === member.id;
            const rowBusy = rolePending || (removeMember.isPending && removeMember.variables === member.id);
            return (
              <motion.div key={member.id}
                initial={{ opacity: 0, y: 3 }}
                animate={{ opacity: 1, y: 0 }}
                transition={{ delay: Math.min(i * 0.03, 0.15), duration: 0.15 }}>
                <div className="group flex items-center gap-3 px-4 h-14 border-b border-[var(--border-subtle)] hover:bg-[var(--bg-overlay)] transition-colors">
                  {/* Avatar + info */}
                  <Avatar className="h-8 w-8 shrink-0">
                    <AvatarImage src={member.picture || undefined} />
                    <AvatarFallback className="bg-[var(--brand-subtle)] text-[var(--brand)] text-[12px] font-semibold">
                      {member.name.charAt(0).toUpperCase()}{member.name.split(" ")[1]?.charAt(0)?.toUpperCase() || ""}
                    </AvatarFallback>
                  </Avatar>
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2 min-w-0">
                      <p className="text-[13px] font-semibold text-[var(--text-100)] truncate">{member.name}</p>
                      {/* Role chip: visible on mobile only, replaces the desktop column */}
                      <span className={cn("sm:hidden shrink-0 inline-flex items-center gap-0.5 text-[11px] font-medium", cfg.cls)}>
                        <RoleIcon size={10} stroke={1.5} />
                        {cfg.label}
                      </span>
                    </div>
                    <p className="text-[12px] text-[var(--text-400)] truncate">{member.email}</p>
                  </div>

                  {/* Role */}
                  <div className={cn("hidden sm:flex items-center gap-1 w-[70px] justify-center", cfg.cls)}>
                    <RoleIcon size={12} stroke={1.5} />
                    <span className="text-[12px] font-medium">{cfg.label}</span>
                  </div>

                  {/* Joined */}
                  <div className="hidden md:block text-[12px] text-[var(--text-400)] w-[90px] text-right whitespace-nowrap">
                    {formatDistanceToNow(new Date(member.joinedAt), { addSuffix: true })}
                  </div>

                  {/* Last active. "Never" once api.ts stops turning a null into "now". */}
                  <div className="hidden md:block text-[12px] text-[var(--text-400)] w-[90px] text-right whitespace-nowrap">
                    {member.lastActiveAt ? formatDistanceToNow(new Date(member.lastActiveAt), { addSuffix: true }) : "Never"}
                  </div>

                  {/* Actions: visible only to admins/owners, hidden on the
                      workspace owner's row (owner is immutable) and on the
                      caller's own row (self-modification is blocked server
                      side; hide the UI to match). */}
                  <div className="w-8 flex justify-end">
                    {canManage && member.role !== "owner" && member.email.toLowerCase() !== myEmail && (
                      <DropdownMenu>
                        {/* The trigger also shows on keyboard focus and while its menu
                            is open, not only on hover; it spins while this row changes. */}
                        <DropdownMenuTrigger asChild>
                          <button
                            aria-label={`Actions for ${memberLabel(member)}`}
                            disabled={rowBusy}
                            className={cn(
                              "flex h-8 w-8 md:h-6 md:w-6 items-center justify-center rounded-[var(--r-sm)] hover:bg-[var(--bg-overlay)] text-[var(--text-300)] hover:text-[var(--text-100)] md:opacity-0 md:group-hover:opacity-100 md:focus-visible:opacity-100 md:data-[state=open]:opacity-100 transition-all",
                              rowBusy && "md:opacity-100",
                            )}
                          >
                            {rowBusy
                              ? <IconLoader2 size={15} stroke={1.5} className="animate-spin md:h-3 md:w-3" />
                              : <IconDots size={15} stroke={1.5} className="md:h-3 md:w-3" />}
                          </button>
                        </DropdownMenuTrigger>
                        <DropdownMenuContent align="end" className="w-40 bg-[var(--bg-elevated)] border-[var(--border-default)]">
                          <DropdownMenuLabel className="text-[11px] text-[var(--text-400)]">Change Role</DropdownMenuLabel>
                          {/* Radio items mark the current role; choosing it again sends nothing. */}
                          <DropdownMenuRadioGroup
                            value={serializeRole(member.role)}
                            onValueChange={(value: string) => {
                              if (value !== serializeRole(member.role)) updateRole.mutate({ memberId: member.id, role: value });
                            }}
                          >
                            {ASSIGNABLE_ROLES.map((r) => (
                              <DropdownMenuRadioItem key={r.value} value={r.value} disabled={rolePending}
                                className="text-[12px] text-[var(--text-200)] cursor-pointer">
                                {r.label}
                              </DropdownMenuRadioItem>
                            ))}
                          </DropdownMenuRadioGroup>
                          <DropdownMenuSeparator className="bg-[var(--border-subtle)]" />
                          <DropdownMenuItem className="text-[12px] text-[var(--danger)] cursor-pointer"
                            onSelect={() => { setMemberToRemove(member); setRemoveDialogOpen(true); }}>
                            <IconUserMinus size={13} stroke={1.5} className="mr-1.5" /> Remove
                          </DropdownMenuItem>
                        </DropdownMenuContent>
                      </DropdownMenu>
                    )}
                  </div>
                </div>
              </motion.div>
            );
          })}

          {/* Load error: never the empty state, or admins think the team is gone. */}
          {(isError || invitesIsError) && (
            <div role="alert" className="flex flex-col items-center justify-center gap-3 py-12 px-6 text-center">
              <div>
                <p className="text-[14px] font-semibold text-[var(--text-100)] mb-1">
                  {isError ? "Couldn't load the team." : "Couldn't load pending invitations."}
                </p>
                {loadError instanceof Error && loadError.message && (
                  <p className="text-[12px] text-[var(--text-300)] max-w-xs break-words">{loadError.message}</p>
                )}
              </div>
              <Button size="sm" variant="outline" disabled={isFetching || invitesFetching}
                onClick={() => { if (isError) refetch(); if (invitesIsError) refetchInvites(); }}>
                {(isFetching || invitesFetching) && <IconLoader2 className="mr-2 h-3 w-3 animate-spin" />}
                Retry
              </Button>
            </div>
          )}

          {/* Pending invites */}
          {pendingInvites.length > 0 && (
            <>
              <div className="flex items-center gap-2 px-4 h-8 bg-[var(--bg-overlay)] border-b border-[var(--border-subtle)]">
                <IconMail size={12} stroke={1.5} className="text-[var(--text-400)]" />
                <span className="text-[12px] text-[var(--text-400)]">
                  {activeInviteCount} pending invite{activeInviteCount !== 1 ? "s" : ""}
                  {expiredInviteCount > 0 && ` · ${expiredInviteCount} expired`}
                </span>
              </div>
              {pendingInvites.map((invite, i) => {
                const cfg = ROLE_CONFIG[invite.role as keyof typeof ROLE_CONFIG] || ROLE_CONFIG.editor;
                const expired = isInviteExpired(invite);
                const cancelling = cancelInvite.isPending && cancelInvite.variables === invite.id;
                const resending = resendInvite.isPending && resendInvite.variables?.id === invite.id;
                return (
                  <div key={invite.id} className="group flex items-center gap-3 px-4 h-14 border-b border-[var(--border-subtle)] hover:bg-[var(--bg-overlay)] transition-colors opacity-70">
                    <div className="flex h-8 w-8 items-center justify-center rounded-full bg-[var(--bg-overlay)] border border-[var(--border-subtle)] shrink-0">
                      <IconMail size={14} stroke={1.5} className="text-[var(--text-300)]" />
                    </div>
                    <div className="min-w-0 flex-1">
                      <p className="text-[13px] font-medium text-[var(--text-200)] truncate">{invite.email}</p>
                      <div className="flex min-w-0 items-center gap-2">
                        {expired ? (
                          <p className="truncate text-[12px] text-[var(--danger)]">Invitation expired</p>
                        ) : (
                          <p className="truncate text-[12px] text-[var(--text-400)]">
                            {invite.expiresAt
                              ? `Pending, expires ${formatDistanceToNow(new Date(invite.expiresAt), { addSuffix: true })}`
                              : "Invitation pending"}
                          </p>
                        )}
                        {canManage && (
                          <button
                            type="button"
                            onClick={() => resendInvite.mutate(invite)}
                            disabled={resending}
                            aria-label={`Resend invitation to ${invite.email}`}
                            className="inline-flex h-6 shrink-0 items-center gap-1 rounded-[var(--r-sm)] px-1.5 text-[12px] font-medium text-[var(--text-200)] hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)] disabled:opacity-50"
                          >
                            {resending && <IconLoader2 size={11} className="animate-spin" />}
                            Resend
                          </button>
                        )}
                      </div>
                    </div>
                    <div className={cn("hidden sm:flex items-center gap-1 w-[70px] justify-center", cfg.cls)}>
                      <span className="text-[12px] font-medium">{cfg.label}</span>
                    </div>
                    <div className="hidden md:block text-[12px] text-[var(--text-400)] w-[90px] text-right whitespace-nowrap">
                      {formatDistanceToNow(new Date(invite.sentAt), { addSuffix: true })}
                    </div>
                    <div className="hidden md:block w-[90px]" />
                    <div className="w-8 flex justify-end">
                      {canManage && (
                        // Visible on touch and on keyboard focus; hover-only from md up.
                        <button
                          type="button"
                          className={cn(
                            "flex h-8 w-8 md:h-6 md:w-6 items-center justify-center rounded-[var(--r-sm)] hover:bg-[var(--bg-overlay)] text-[var(--text-300)] hover:text-[var(--danger)] md:opacity-0 md:group-hover:opacity-100 focus-visible:opacity-100 transition-all",
                            cancelling && "md:opacity-100",
                          )}
                          title="Cancel invite"
                          aria-label={`Cancel invitation for ${invite.email}`}
                          disabled={cancelling}
                          onClick={() => { setInviteToCancel(invite); setCancelDialogOpen(true); }}>
                          {cancelling
                            ? <IconLoader2 size={12} stroke={1.5} className="animate-spin" />
                            : <IconTrash size={12} stroke={1.5} />}
                        </button>
                      )}
                    </div>
                  </div>
                );
              })}
            </>
          )}

          {/* Empty state: only when both lists loaded empty. */}
          {!loading && members?.length === 0 && invites?.length === 0 && (
            <div className="flex flex-col items-center justify-center py-16 px-6 text-center">
              <div className="mb-4 flex h-12 w-12 items-center justify-center rounded-full bg-[var(--bg-overlay)] border border-[var(--border-subtle)]">
                <IconUsers size={20} stroke={1.5} className="text-[var(--text-300)]" />
              </div>
              <p className="text-[14px] font-semibold text-[var(--text-100)] mb-1">No team members yet</p>
              <p className="text-[12px] text-[var(--text-300)] max-w-xs">Invite your team to collaborate on links, campaigns, and analytics.</p>
            </div>
          )}
        </div>

        {/* Remove confirmation. The DELETE only ends the membership, so the
            member's links stay in the workspace. */}
        <ConfirmationDialog
          open={removeDialogOpen}
          onOpenChange={setRemoveDialogOpen}
          title="Remove Team Member"
          description={memberToRemove
            ? `Remove ${memberLabel(memberToRemove)} from this workspace? They lose access right away. Links they created stay in the workspace.`
            : ""}
          confirmLabel="Remove"
          variant="destructive"
          onConfirm={() => { if (memberToRemove) removeMember.mutate(memberToRemove.id); }}
        />

        {/* Cancel-invite confirmation. At the seat limit this is how a seat is freed. */}
        <ConfirmationDialog
          open={cancelDialogOpen}
          onOpenChange={setCancelDialogOpen}
          title="Cancel invitation"
          description={inviteToCancel
            ? isInviteExpired(inviteToCancel)
              ? `Cancel the expired invitation to ${inviteToCancel.email}? It is removed from this list.`
              : `Cancel the invitation to ${inviteToCancel.email}? The link in their email stops working and the seat is freed.`
            : ""}
          confirmLabel="Cancel invitation"
          cancelLabel="Keep invitation"
          variant="destructive"
          onConfirm={() => { if (inviteToCancel) cancelInvite.mutate(inviteToCancel.id); }}
        />
      </div>
  );
}
