"use client";

import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { IconCheck, IconChevronDown, IconLoader2, IconPlus } from "@tabler/icons-react";
import { useAppStore } from "@/lib/store";
import { cn } from "@/lib/utils";
import { api, ApiError, queryKeys } from "@/lib/api";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem,
  DropdownMenuSeparator, DropdownMenuTrigger, DropdownMenuLabel,
} from "@/components/ui/dropdown-menu";
import {
  Tooltip, TooltipContent, TooltipTrigger,
} from "@/components/ui/tooltip";
import {
  Dialog, DialogContent, DialogDescription,
  DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { toast } from "sonner";

export function WorkspaceSwitcher({ collapsed }: { collapsed: boolean }) {
  const { activeWorkspace, setActiveWorkspace } = useAppStore();
  const queryClient = useQueryClient();
  const { data: workspaces = [], isLoading, isSuccess, isError, refetch, isFetching } = useQuery({
    queryKey: queryKeys.workspaces.list(),
    queryFn: () => api.workspaces.list(),
    staleTime: 300_000,
  });

  const [createOpen, setCreateOpen] = useState(false);
  const [name, setName] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [nameTouched, setNameTouched] = useState(false);
  const nameTooShort = nameTouched && name.trim().length > 0 && name.trim().length < 3;

  // Ensure the user always has an active workspace. Without one, links get
  // created with a NULL workspace_id and never appear in the (workspace-scoped)
  // links list. So: select the first workspace, or auto-create a default one
  // when the account has none.
  //
  // Only on a successful, empty list. A failed list request also leaves
  // `workspaces` empty, and creating a stray "My Workspace" then would make the
  // user's links seem to be gone.
  const provisioningRef = useRef(false);
  useEffect(() => {
    if (isLoading || !isSuccess) return;
    if (workspaces.length > 0) {
      if (!activeWorkspace) setActiveWorkspace(workspaces[0]);
      return;
    }
    // Zero workspaces: create a default personal workspace once.
    if (activeWorkspace || provisioningRef.current) return;
    provisioningRef.current = true;
    (async () => {
      try {
        const slug = "workspace-" + Math.random().toString(36).slice(2, 8);
        const ws = await api.workspaces.create({ name: "My Workspace", slug });
        setActiveWorkspace(ws);
        queryClient.invalidateQueries({ queryKey: queryKeys.workspaces.list() });
      } catch {
        // Allow another attempt (e.g. slug collision) on the next data settle.
        provisioningRef.current = false;
      }
    })();
  }, [isLoading, isSuccess, activeWorkspace, workspaces, setActiveWorkspace, queryClient]);

  const current = activeWorkspace ?? workspaces?.[0] ?? null;
  const currentName = current?.name ?? "";
  const currentInitial = currentName?.charAt(0) || "?";
  const displayName = currentName || (isLoading ? "Loading..." : "Select workspace");

  const generateWorkspaceSlug = (value: string) => {
    return value
      .toLowerCase()
      .trim()
      .replace(/[^a-z0-9\s-]/g, "")
      .replace(/\s+/g, "-")
      .replace(/-+/g, "-")
      .replace(/^-+|-+$/g, "")
      .slice(0, 30);
  };

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmedName = name.trim();
    setNameTouched(true);
    if (trimmedName.length < 3 || trimmedName.length > 50) return;

    // Names in non-Latin scripts slugify to nothing (or to fewer than 3
    // characters), which the server rejects. The slug is an internal ID, so
    // fall back to a random one instead of refusing the name.
    let slug = generateWorkspaceSlug(trimmedName);
    if (!/^[a-z0-9-]{3,30}$/.test(slug)) {
      slug = "ws-" + Math.random().toString(36).slice(2, 8).padEnd(6, "0");
    }

    setSubmitting(true);
    try {
      const ws = await api.workspaces.create({ name: trimmedName, slug });
      setActiveWorkspace(ws);
      queryClient.invalidateQueries({ queryKey: queryKeys.workspaces.list() });
      toast.success(`Workspace "${ws.name}" created`);
      setCreateOpen(false);
      setName("");
      setNameTouched(false);
    } catch (err) {
      // Over the plan's workspace limit: the API client has already opened the
      // global upgrade modal, which carries the server's message. Close this
      // dialog so the plan picker is not hidden behind it; no second toast.
      const code = err instanceof ApiError ? (err.body as { code?: string } | null)?.code : undefined;
      if (code === "upgrade_required") {
        setCreateOpen(false);
        return;
      }
      toast.error(err instanceof Error ? err.message : "Failed to create workspace");
    } finally {
      setSubmitting(false);
    }
  };

  const trigger = (
    <DropdownMenuTrigger asChild>
      <button
        type="button"
        aria-label={collapsed ? `Workspace: ${displayName}` : undefined}
        className={cn(
        "flex items-center gap-2 w-full rounded-lg border border-transparent px-2 py-1.5 text-sm",
        "hover:bg-sidebar-accent hover:border-sidebar-border transition-colors",
        collapsed && "justify-center"
      )}>
        <div className="flex h-6 w-6 items-center justify-center rounded-md bg-primary/10 text-[11px] font-bold text-primary shrink-0" aria-hidden>
          {currentInitial}
        </div>
        {!collapsed && (
          <>
            <span className="text-xs font-medium truncate flex-1 text-left">{displayName}</span>
            <IconChevronDown size={12} stroke={1.5} className="text-[var(--text-300)] shrink-0" />
          </>
        )}
      </button>
    </DropdownMenuTrigger>
  );

  return (
    <>
      <DropdownMenu>
        {collapsed ? (
          <Tooltip>
            <TooltipTrigger asChild>{trigger}</TooltipTrigger>
            <TooltipContent side="right" sideOffset={8}>{displayName}</TooltipContent>
          </Tooltip>
        ) : trigger}
        <DropdownMenuContent align="start" className="w-56" side={collapsed ? "right" : "bottom"}>
          <DropdownMenuLabel className="text-[11px] uppercase tracking-wider text-muted-foreground">
            Workspaces
          </DropdownMenuLabel>
          {isLoading ? (
            Array.from({ length: 3 }).map((_, i) => (
              <DropdownMenuItem key={i} disabled className="gap-2">
                <div className="h-5 w-5 rounded bg-secondary shimmer shrink-0" />
                <div className="h-3 w-24 rounded bg-secondary shimmer" />
              </DropdownMenuItem>
            ))
          ) : isError && workspaces.length === 0 ? (
            <DropdownMenuItem
              className="gap-2 cursor-pointer text-[var(--danger)]"
              onSelect={(e) => { e.preventDefault(); void refetch(); }}
            >
              {isFetching ? <IconLoader2 size={14} className="animate-spin" /> : null}
              Couldn&apos;t load workspaces. Retry
            </DropdownMenuItem>
          ) : workspaces.length > 0 ? (
            workspaces.map((ws) => {
              if (!ws) return null;
              const wsName = ws.name ?? "Untitled";
              return (
                <DropdownMenuItem key={ws.id} onClick={() => setActiveWorkspace(ws)}
                  className="gap-2 cursor-pointer">
                  <div className="flex h-5 w-5 items-center justify-center rounded bg-secondary text-[11px] font-bold shrink-0">
                    {wsName.charAt(0)}
                  </div>
                  <span className="text-sm truncate">{wsName}</span>
                  {current?.id === ws.id && <IconCheck size={12} stroke={2} className="ml-auto text-[var(--brand)]" />}
                </DropdownMenuItem>
              );
            })
          ) : (
            <DropdownMenuItem disabled className="text-muted-foreground">
              No workspaces yet
            </DropdownMenuItem>
          )}
          <DropdownMenuSeparator />
          <DropdownMenuItem
            className="gap-2 cursor-pointer text-muted-foreground"
            onClick={() => setCreateOpen(true)}
          >
            <IconPlus size={14} stroke={1.5} /> New workspace
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>

      {/* Create workspace dialog */}
      <Dialog open={createOpen} onOpenChange={setCreateOpen}>
        <DialogContent className="sm:max-w-md">
          <form onSubmit={handleCreate}>
            <DialogHeader>
              <DialogTitle>Create workspace</DialogTitle>
              <DialogDescription>
                Workspaces let you organise links and analytics for different projects or clients.
              </DialogDescription>
            </DialogHeader>
            <div className="space-y-4 py-4">
              <div className="space-y-2">
                <Label htmlFor="ws-name">Workspace name</Label>
                <Input
                  id="ws-name"
                  placeholder="e.g. Acme Marketing"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  onBlur={() => setNameTouched(true)}
                  autoFocus
                  required
                  maxLength={50}
                  aria-invalid={nameTooShort}
                  aria-describedby="ws-name-hint"
                />
                <p
                  id="ws-name-hint"
                  className={cn("text-xs", nameTooShort ? "text-destructive" : "text-muted-foreground")}
                  role={nameTooShort ? "alert" : undefined}
                >
                  {nameTooShort ? "Workspace names need at least 3 characters." : "3–50 characters."}
                </p>
              </div>
            </div>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setCreateOpen(false)} disabled={submitting}>
                Cancel
              </Button>
              <Button type="submit" disabled={submitting || !name.trim()}>
                {submitting && <IconLoader2 className="mr-2 h-4 w-4 animate-spin" />}
                Create workspace
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </>
  );
}
