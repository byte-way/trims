"use client";

import { Suspense, useState, useCallback, useMemo, useEffect, useRef } from "react";
import { format } from "date-fns";
import { parseAsArrayOf, parseAsString, useQueryState } from "nuqs";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Badge } from "@/components/ui/badge";
import { Checkbox } from "@/components/ui/checkbox";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { TooltipProvider } from "@/components/ui/tooltip";
import { LinkCard, LinkCardSkeleton } from "@/components/links/link-card";
import { LinkEditModal } from "@/components/links/link-edit-modal";

import { CSVImportSheet } from "@/components/links/csv-import-sheet";
import { NewLinkSheet } from "@/components/links/new-link-sheet";
import { FilterSidebar, FilterChips, type LinkFilters } from "@/components/links/filter-sidebar";
import { BulkActionsBar } from "@/components/links/bulk-actions";
import { EmptyState } from "@/components/shared/empty-state";
import { Pagination } from "@/components/shared/pagination";
import { ConfirmationDialog } from "@/components/shared/confirmation-dialog";

import { useCopy } from "@/lib/hooks/use-copy";
import { useDebounce } from "@/lib/hooks/use-debounce";
import { usePagination } from "@/lib/hooks/use-pagination";
import { api, apiFetch, ApiError, queryKeys, type Link, type Tag } from "@/lib/api";
import { linkSlugPath } from "@/lib/link-slug";
import { useAppStore } from "@/lib/store";
import { useNewLinkStore } from "@/lib/store/new-link-store";
import { useFeature } from "@/lib/hooks/use-plan-features";
import { ProBadge, useUpgrade } from "@/components/billing/premium-lock";
import { cn } from "@/lib/utils";
import { SITE_HOST } from "@/lib/seo";
import { IconAlertTriangle, IconDots, IconDownload, IconFilter, IconLayoutGrid, IconLayoutList, IconLoader2, IconPlus, IconRefresh, IconSearch, IconUpload } from "@tabler/icons-react";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";

type SortOption = "newest" | "oldest" | "most-clicks" | "least-clicks" | "alpha";
type ViewMode = "grid" | "list";
type StatusTab = "all" | "active" | "archived" | "expired";

const PAGE_SIZE_OPTIONS = [20, 50, 100];

const ARCHIVE_TOAST = "Archived links keep redirecting; delete to stop them.";

/** Default colour for tags created inline from the bulk tag dialog. */
const NEW_TAG_COLOR = "#6366f1";

function LinksListSkeleton() {
  return (
    <div className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] overflow-hidden bg-[var(--bg-elevated)]">
      {Array.from({ length: 6 }).map((_, i) => (
        <LinkCardSkeleton key={i} />
      ))}
    </div>
  );
}

// The page reads the URL (filters, ?edit=) through nuqs, which uses
// useSearchParams; the app router needs a Suspense boundary above it.
export default function LinksPage() {
  return (
    <Suspense fallback={<LinksListSkeleton />}>
      <LinksPageContent />
    </Suspense>
  );
}

function LinksPageContent() {
  const queryClient = useQueryClient();
  const { copy, copied } = useCopy();
  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id ?? "";
  const canCSVImport = useFeature("csv_import");
  const canBulk = useFeature("bulk_shortening");
  const openUpgrade = useUpgrade();

  // UI state
  const [searchQuery, setSearchQuery] = useState("");
  const [statusTab, setStatusTab] = useState<StatusTab>("all");
  const [sortBy, setSortBy] = useState<SortOption>("newest");
  const [viewMode, setViewMode] = useState<ViewMode>("list");
  const [filterOpen, setFilterOpen] = useState(false);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(PAGE_SIZE_OPTIONS[0]);
  // ?edit=<shortCode> opens that link's edit sheet (used by links elsewhere in the app).
  const [editParam, setEditParam] = useQueryState("edit", parseAsString);
  const [selectedTags, setSelectedTags] = useQueryState("tags", parseAsArrayOf(parseAsString).withDefault([]));
  const [selectedFolder, setSelectedFolder] = useQueryState("folder", parseAsString);
  const [selectedDomain, setSelectedDomain] = useQueryState("domain", parseAsString);
  const [selectedStatuses, setSelectedStatuses] = useQueryState("linkStatus", parseAsArrayOf(parseAsString).withDefault([]));
  const [selectedDateFrom, setSelectedDateFrom] = useQueryState("from", parseAsString);
  const [selectedDateTo, setSelectedDateTo] = useQueryState("to", parseAsString);

  // Selection state
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());

  // Delete dialog state
  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false);
  const [linkToDelete, setLinkToDelete] = useState<{ id: string; label: string } | null>(null);
  const [bulkDeleteOpen, setBulkDeleteOpen] = useState(false);
  const [exporting, setExporting] = useState(false);

  // Edit modal state
  const [editingLink, setEditingLink] = useState<Link | null>(null);

  // CSV import state
  const [csvImportOpen, setCsvImportOpen] = useState(false);
  const [bulkCreateOpen, setBulkCreateOpen] = useState(false);

  // Bulk tag dialog state
  const [bulkTagDialogOpen, setBulkTagDialogOpen] = useState(false);
  const [bulkSelectedTagIds, setBulkSelectedTagIds] = useState<string[]>([]);
  const [newTagName, setNewTagName] = useState("");

  // Debounced search
  const debouncedSearch = useDebounce(searchQuery, 300);

  const filters = useMemo<LinkFilters>(() => ({
    tags: selectedTags,
    domain: selectedDomain ?? null,
    statuses: selectedStatuses.filter((value): value is LinkFilters["statuses"][number] =>
      value === "active" || value === "expired" || value === "password"
    ),
    folder: selectedFolder ?? null,
    search: searchQuery,
    dateFrom: selectedDateFrom ?? null,
    dateTo: selectedDateTo ?? null,
  }), [searchQuery, selectedDateFrom, selectedDateTo, selectedDomain, selectedFolder, selectedStatuses, selectedTags]);

  const setFilters = useCallback((next: LinkFilters) => {
    void setSelectedTags(next.tags);
    void setSelectedFolder(next.folder ?? null);
    void setSelectedDomain(next.domain ?? null);
    void setSelectedStatuses(next.statuses);
    void setSelectedDateFrom(next.dateFrom ?? null);
    void setSelectedDateTo(next.dateTo ?? null);
  }, [setSelectedDateFrom, setSelectedDateTo, setSelectedDomain, setSelectedFolder, setSelectedStatuses, setSelectedTags]);

  // The list's filter/search/status/sort params, without pagination. Shared by
  // the list query and the server export so the CSV is exactly what is filtered.
  const filterParams = useMemo(() => {
    const params = new URLSearchParams();
    if (workspaceId) params.set("workspace", workspaceId);
    if (debouncedSearch) params.set("search", debouncedSearch);
    if (filters.domain) params.set("domain", filters.domain);
    if (filters.folder) params.set("folder", filters.folder);
    if (filters.tags.length) params.set("tags", filters.tags.join(","));
    if (statusTab && statusTab !== "all") params.set("status", statusTab);
    if (filters.statuses.length) params.set("statusFilters", filters.statuses.join(","));
    if (filters.dateFrom) params.set("from", filters.dateFrom);
    if (filters.dateTo) params.set("to", filters.dateTo);
    const sortMap: Record<string, [string, string]> = {
      newest: ["created_at", "desc"],
      oldest: ["created_at", "asc"],
      "most-clicks": ["click_count", "desc"],
      "least-clicks": ["click_count", "asc"],
      alpha: ["title", "asc"],
    };
    const [sortCol, sortOrder] = sortMap[sortBy] ?? ["created_at", "desc"];
    params.set("sort", sortCol);
    params.set("order", sortOrder);
    return params;
  }, [workspaceId, debouncedSearch, filters.domain, filters.folder, filters.tags, filters.statuses, filters.dateFrom, filters.dateTo, statusTab, sortBy]);

  // Fetch links
  const { data, isLoading, isError, error, refetch, isFetching } = useQuery<{ links?: Link[]; total?: number }>({
    queryKey: ['links', debouncedSearch, statusTab, sortBy, workspaceId, filters.tags, filters.domain, filters.folder, filters.statuses, filters.dateFrom, filters.dateTo, page, pageSize],
    queryFn: async () => {
      // All filtering, sorting and pagination happen server-side so they span
      // the whole dataset (not just the current page) and the returned `total`
      // reflects the filtered count.
      const params = new URLSearchParams(filterParams);
      params.set("limit", pageSize.toString());
      params.set("offset", ((page - 1) * pageSize).toString());
      return apiFetch<{ links?: Link[]; total?: number }>(`/api/links?${params}`);
    },
    enabled: !!workspaceId,
  });

  const { data: tags = [] } = useQuery<Tag[]>({
    queryKey: queryKeys.tags.list(workspaceId),
    queryFn: () => api.tags.list(workspaceId),
    enabled: !!workspaceId,
    staleTime: 300_000,
  });

  // Delete mutation
  const deleteMutation = useMutation({
    mutationFn: (id: string) => api.links.delete(id),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: queryKeys.links.all });
      // Keep per-domain link counts (shown in the delete-domain dialog) fresh.
      queryClient.invalidateQueries({ queryKey: ["domains"] });
      toast.success("Link deleted successfully");
      setDeleteDialogOpen(false);
      setLinkToDelete(null);
    },
    onError: () => {
      toast.error("Failed to delete link");
    },
  });

  // Duplicate mutation
  const duplicateMutation = useMutation({
    mutationFn: (id: string) => api.links.duplicate(id),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: queryKeys.links.all });
      toast.success("Link duplicated successfully");
    },
    onError: () => {
      toast.error("Failed to duplicate link");
    },
  });

  // Archive / unarchive mutation
  const archiveMutation = useMutation({
    mutationFn: ({ id, archived }: { id: string; archived: boolean }) =>
      api.links.update(id, { archived }),
    onSuccess: (_, { archived }) => {
      queryClient.invalidateQueries({ queryKey: queryKeys.links.all });
      if (archived) toast.success("Link archived", { description: ARCHIVE_TOAST });
      else toast.success("Link unarchived");
    },
    onError: (err) => toast.error(err instanceof ApiError ? err.message : "Failed to update link"),
  });

  // ?edit=<shortCode>
  // Resolve the code to a list row, then open the same edit sheet the row's
  // Edit action opens. The row may not be on the current page, so look it up.
  const openedEditRef = useRef<string | null>(null);
  const { data: editLookup, isError: editLookupError } = useQuery({
    queryKey: ["links", "edit-lookup", workspaceId, editParam],
    queryFn: async () => {
      const code = editParam ?? "";
      const res = await api.links.list({ search: code, workspaceId, limit: 50 });
      return res.links.find((l) => l.shortCode === code || l.alias === code || l.id === code) ?? null;
    },
    enabled: !!workspaceId && !!editParam,
    staleTime: 0,
  });

  useEffect(() => {
    if (!editParam) {
      openedEditRef.current = null;
      return;
    }
    if (openedEditRef.current === editParam) return;
    if (editLookup) {
      openedEditRef.current = editParam;
      setEditingLink(editLookup);
    } else if (editLookup === null || editLookupError) {
      openedEditRef.current = editParam;
      toast.error("Couldn't find that link in this workspace");
      void setEditParam(null);
    }
  }, [editParam, editLookup, editLookupError, setEditParam]);

  const closeEditor = useCallback(() => {
    setEditingLink(null);
    if (editParam) void setEditParam(null);
  }, [editParam, setEditParam]);

  const handleArchive = useCallback((id: string, archived: boolean) => {
    archiveMutation.mutate({ id, archived });
  }, [archiveMutation]);

  // Filtering, sorting and pagination are all done server-side now (see
  // queryFn), so the returned page is exactly what we render.
  const filteredLinks = useMemo<Link[]>(() => (data?.links ?? []) as Link[], [data?.links]);

  // Reset to page 1 whenever the result set changes, so we never sit on an
  // out-of-range page (e.g. was on page 3, then a filter narrows to 1 page).
  useEffect(() => {
    setPage(1);
  }, [debouncedSearch, statusTab, sortBy, pageSize, filters.domain, filters.folder, filters.tags, filters.statuses, filters.dateFrom, filters.dateTo]);

  // A selection only means something for the rows on screen. Keeping it across
  // a page, filter or tab change would let bulk actions hit links the user can
  // no longer see.
  useEffect(() => {
    setSelectedIds(new Set());
  }, [page, pageSize, workspaceId, debouncedSearch, statusTab, sortBy, filters.domain, filters.folder, filters.tags, filters.statuses, filters.dateFrom, filters.dateTo]);

  // Pagination
  const totalPages = Math.ceil((data?.total ?? 0) / pageSize);
  const paginatedLinks = filteredLinks;

  // Selection handlers
  const handleSelect = useCallback((id: string) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      return next;
    });
  }, []);

  const handleSelectAll = useCallback(() => {
    if (selectedIds.size === paginatedLinks.length) {
      setSelectedIds(new Set());
    } else {
      setSelectedIds(new Set(paginatedLinks.map((l) => l.id)));
    }
  }, [paginatedLinks.length, selectedIds.size]);

  const handleClearSelection = useCallback(() => {
    setSelectedIds(new Set());
  }, []);

  // Copy handler
  const handleCopy = useCallback(
    (url: string) => {
      copy(url);
      toast.success("Link copied to clipboard");
    },
    [copy]
  );

  // Delete handler. The confirm names the link the way the user sees it
  // (custom domain + alias), not the internal shortCode.
  const handleDelete = useCallback((id: string, code: string) => {
    const row = filteredLinks.find((l) => l.id === id);
    const label = row
      ? `${row.domain || SITE_HOST}${linkSlugPath(row)}`
      : `${SITE_HOST}/${code}`;
    setLinkToDelete({ id, label });
    setDeleteDialogOpen(true);
  }, [filteredLinks]);

  const confirmDelete = useCallback(() => {
    if (linkToDelete) {
      deleteMutation.mutate(linkToDelete.id);
    }
  }, [linkToDelete, deleteMutation]);

  // Duplicate handler
  const handleDuplicate = useCallback((id: string) => {
    duplicateMutation.mutate(id);
  }, [duplicateMutation]);

  // Bulk delete handler
  const bulkDelete = useMutation({
    mutationFn: (ids: string[]) => api.links.bulk({ action: 'delete', ids }),
    onSuccess: (_, ids) => {
      queryClient.invalidateQueries({ queryKey: queryKeys.links.all });
      queryClient.invalidateQueries({ queryKey: ["domains"] });
      setSelectedIds(new Set());
      toast.success(`${ids.length} link${ids.length > 1 ? 's' : ''} deleted`);
    },
    onError: () => {
      toast.error('Failed to delete links');
    },
  });

  // Opens the confirm; the delete itself runs from confirmBulkDelete.
  const handleBulkDelete = useCallback(() => {
    if (selectedIds.size === 0) return;
    setBulkDeleteOpen(true);
  }, [selectedIds.size]);

  const confirmBulkDelete = useCallback(() => {
    bulkDelete.mutate(Array.from(selectedIds), {
      onSettled: () => setBulkDeleteOpen(false),
    });
  }, [selectedIds, bulkDelete]);

  // Bulk archive handler
  const bulkArchive = useMutation({
    mutationFn: (ids: string[]) => api.links.bulk({ action: 'archive', ids }),
    onSuccess: (_, ids) => {
      queryClient.invalidateQueries({ queryKey: queryKeys.links.all });
      setSelectedIds(new Set());
      toast.success(`${ids.length} link${ids.length > 1 ? 's' : ''} archived`, { description: ARCHIVE_TOAST });
    },
    onError: () => toast.error('Failed to archive links'),
  });

  const handleBulkArchive = useCallback(() => {
    const ids = Array.from(selectedIds);
    bulkArchive.mutate(ids);
  }, [selectedIds, bulkArchive]);

  // Bulk unarchive (Archived tab only)
  const bulkUnarchive = useMutation({
    mutationFn: (ids: string[]) => api.links.bulkUnarchive(ids),
    onSuccess: (res, ids) => {
      queryClient.invalidateQueries({ queryKey: queryKeys.links.all });
      setSelectedIds(new Set());
      const n = res?.updated ?? ids.length;
      toast.success(`${n} link${n === 1 ? '' : 's'} unarchived`);
    },
    onError: (err) => toast.error(err instanceof ApiError ? err.message : 'Failed to unarchive links'),
  });

  const handleBulkUnarchive = useCallback(() => {
    bulkUnarchive.mutate(Array.from(selectedIds));
  }, [selectedIds, bulkUnarchive]);

  // Bulk tags handler
  const bulkTag = useMutation({
    mutationFn: (data: { ids: string[]; tagIds: string[] }) => api.links.bulk({ action: 'tag', ids: data.ids, tagIds: data.tagIds }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: queryKeys.links.all });
      setSelectedIds(new Set());
      setBulkTagDialogOpen(false);
      setBulkSelectedTagIds([]);
      toast.success('Tags applied');
    },
    onError: () => toast.error('Failed to apply tags'),
  });

  const handleBulkAddTags = useCallback(() => {
    setBulkSelectedTagIds([]);
    setBulkTagDialogOpen(true);
  }, []);

  const handleConfirmBulkAddTags = useCallback(() => {
    if (bulkSelectedTagIds.length === 0) {
      toast.error('Select at least one tag');
      return;
    }

    bulkTag.mutate({ ids: Array.from(selectedIds), tagIds: bulkSelectedTagIds });
  }, [bulkSelectedTagIds, bulkTag, selectedIds]);

  // Inline tag creation from the bulk tag dialog
  const createTag = useMutation({
    mutationFn: (name: string) => api.tags.create({ name, color: NEW_TAG_COLOR, workspaceId }),
    onSuccess: (tag) => {
      queryClient.invalidateQueries({ queryKey: queryKeys.tags.list(workspaceId) });
      if (tag?.id) setBulkSelectedTagIds((current) => (current.includes(tag.id) ? current : [...current, tag.id]));
      setNewTagName("");
      toast.success(`Tag "${tag?.name ?? ""}" created`);
    },
    onError: (err) => toast.error(err instanceof ApiError ? err.message : 'Failed to create tag'),
  });

  const handleCreateTag = useCallback(() => {
    const name = newTagName.trim();
    if (!name) return;
    const existing = tags.find((t) => t.name.toLowerCase() === name.toLowerCase());
    if (existing) {
      setBulkSelectedTagIds((current) => (current.includes(existing.id) ? current : [...current, existing.id]));
      setNewTagName("");
      return;
    }
    createTag.mutate(name);
  }, [createTag, newTagName, tags]);

  // Export: the server builds the full filtered CSV (every page, not just this one).
  const handleExport = useCallback(async () => {
    if (!workspaceId || exporting) return;
    setExporting(true);
    try {
      const blob = await api.links.exportCsv(filterParams);
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `trims-links-${format(new Date(), 'yyyy-MM-dd')}.csv`;
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
      toast.success('Export downloaded');
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : 'Export failed');
    } finally {
      setExporting(false);
    }
  }, [exporting, filterParams, workspaceId]);

  const totalLinks = data?.total ?? 0;
  const hasFilters = selectedTags.length > 0
    || !!selectedDomain
    || selectedStatuses.length > 0
    || !!selectedFolder
    || !!selectedDateFrom
    || !!selectedDateTo;

  return (
    <TooltipProvider delayDuration={0}>
      <div className="min-w-0 space-y-3 md:space-y-4">
        {/* Header */}
        <div className="flex items-center justify-between gap-3">
          <div className="flex items-center gap-2 md:gap-3 min-w-0">
            <h1 className="text-xl md:text-2xl font-bold tracking-tight">Links</h1>
            <Badge variant="secondary" className="text-xs tabular-nums shrink-0">
              {totalLinks.toLocaleString()}
            </Badge>
          </div>
          <div className="flex items-center gap-2">
            {/* Desktop: three full buttons */}
            <div className="hidden md:flex items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                className="gap-2"
                onClick={() => void handleExport()}
                disabled={exporting || !workspaceId}
              >
                {exporting ? <IconLoader2 className="h-4 w-4 animate-spin" /> : <IconDownload className="h-4 w-4" />}
                Export CSV
              </Button>
              <Button
                variant="outline"
                size="sm"
                className="gap-2"
                onClick={() => canCSVImport ? setCsvImportOpen(true) : openUpgrade({ feature: "csv_import", requiredPlan: "pro" })}
              >
                <IconDownload className="h-4 w-4 rotate-180" />
                Import CSV
                {!canCSVImport && <ProBadge className="ml-0.5" />}
              </Button>
              <Button
                variant="outline"
                size="sm"
                className="gap-2"
                onClick={() => canBulk ? setBulkCreateOpen(true) : openUpgrade({ feature: "bulk_shortening", requiredPlan: "pro" })}
              >
                <IconUpload className="h-4 w-4" />
                Bulk paste
                {!canBulk && <ProBadge className="ml-0.5" />}
              </Button>
            </div>

            {/* Mobile: collapse the 3 actions into an overflow menu */}
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  variant="outline"
                  size="sm"
                  className="md:hidden h-9 w-9 p-0 shrink-0"
                  aria-label="More actions"
                >
                  <IconDots className="h-4 w-4" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" className="w-48">
                <DropdownMenuItem onSelect={() => void handleExport()} disabled={exporting || !workspaceId} className="gap-2 text-sm">
                  <IconDownload className="h-4 w-4" />
                  Export CSV
                </DropdownMenuItem>
                <DropdownMenuItem
                  onSelect={() => canCSVImport ? setCsvImportOpen(true) : openUpgrade({ feature: "csv_import", requiredPlan: "pro" })}
                  className="gap-2 text-sm"
                >
                  <IconDownload className="h-4 w-4 rotate-180" />
                  Import CSV
                  {!canCSVImport && <ProBadge className="ml-auto" />}
                </DropdownMenuItem>
                <DropdownMenuItem
                  onSelect={() => canBulk ? setBulkCreateOpen(true) : openUpgrade({ feature: "bulk_shortening", requiredPlan: "pro" })}
                  className="gap-2 text-sm"
                >
                  <IconUpload className="h-4 w-4" />
                  Bulk paste
                  {!canBulk && <ProBadge className="ml-auto" />}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </div>

        {/* Filters bar. Stacked on a phone so the four status tabs and the
            sort menu don't share one row and overflow the screen. */}
        <div className="flex flex-col gap-2 md:flex-row md:items-center md:justify-between">
          <div className="flex items-center gap-2 min-w-0">
            {/* Search */}
            <div className="relative min-w-0 flex-1 md:max-w-sm">
              <IconSearch className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                placeholder="Search links..."
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                className="h-10 pl-9 md:h-9"
              />
            </div>

            {/* Filter toggle */}
            <Button
              variant={filterOpen ? "secondary" : "outline"}
              size="sm"
              onClick={() => setFilterOpen(!filterOpen)}
              className="h-10 shrink-0 gap-2 px-3 md:h-9"
            >
              <IconFilter className="h-4 w-4" />
              <span className="hidden sm:inline">Filters</span>
              {hasFilters && (
                <Badge variant="secondary" className="text-[11px] px-1 py-0 h-4">
                  {selectedTags.length + selectedStatuses.length + (selectedDomain ? 1 : 0) + (selectedFolder ? 1 : 0) + (selectedDateFrom || selectedDateTo ? 1 : 0)}
                </Badge>
              )}
            </Button>
          </div>

          <div className="flex min-w-0 flex-col gap-2 min-[480px]:flex-row min-[480px]:items-center">
            {/* Status tabs: their own scrolling row until there is room beside sort */}
            <Tabs value={statusTab} onValueChange={(v) => setStatusTab(v as StatusTab)} className="min-w-0 w-full min-[480px]:flex-1 md:w-auto md:flex-initial">
              <TabsList className="flex h-10 w-full flex-nowrap justify-start overflow-x-auto md:inline-flex md:h-8 md:w-auto">
                <TabsTrigger value="all" className="shrink-0 px-3 text-xs">All</TabsTrigger>
                <TabsTrigger value="active" className="shrink-0 px-3 text-xs">Active</TabsTrigger>
                <TabsTrigger value="archived" className="shrink-0 px-3 text-xs">Archived</TabsTrigger>
                <TabsTrigger value="expired" className="shrink-0 px-3 text-xs">Expired</TabsTrigger>
              </TabsList>
            </Tabs>

            {/* Sort */}
            <Select value={sortBy} onValueChange={(v) => setSortBy(v as SortOption)}>
              <SelectTrigger className="h-10 w-full shrink-0 text-xs min-[480px]:w-[140px] md:h-8">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="newest">Newest first</SelectItem>
                <SelectItem value="oldest">Oldest first</SelectItem>
                <SelectItem value="most-clicks">Most clicks</SelectItem>
                <SelectItem value="least-clicks">Least clicks</SelectItem>
                <SelectItem value="alpha">Alphabetical</SelectItem>
              </SelectContent>
            </Select>

            {/* View toggle: desktop only (no value on mobile) */}
            <div className="hidden md:flex items-center border border-[var(--border-subtle)] rounded-md">
              <Button
                variant={viewMode === "list" ? "secondary" : "ghost"}
                size="icon"
                className="h-8 w-8 rounded-r-none"
                onClick={() => setViewMode("list")}
                title="List view"
              >
                <IconLayoutList className="h-4 w-4" />
              </Button>
              <Button
                variant={viewMode === "grid" ? "secondary" : "ghost"}
                size="icon"
                className="h-8 w-8 rounded-l-none"
                onClick={() => setViewMode("grid")}
                title="Grid view"
              >
                <IconLayoutGrid className="h-4 w-4" />
              </Button>
            </div>
          </div>
        </div>

        {/* Active filter chips */}
        <FilterChips filters={filters} onFiltersChange={setFilters} />

        {/* Content */}
        <div className="flex min-w-0 gap-0">
          {/* IconFilter sidebar */}
          <FilterSidebar
            filters={filters}
            onFiltersChange={setFilters}
            open={filterOpen}
            onClose={() => setFilterOpen(false)}
          />

          {/* Links grid/list */}
          <div className="flex-1 min-w-0">
            {isLoading ? (
              <div className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] overflow-hidden bg-[var(--bg-elevated)]">
                {Array.from({ length: 6 }).map((_, i) => (
                  <LinkCardSkeleton key={i} />
                ))}
              </div>
            ) : isError ? (
              <div role="alert" className="flex flex-col items-center justify-center gap-3 rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-4 py-16 text-center">
                <IconAlertTriangle className="h-8 w-8 text-[#F59E0B]" />
                <div>
                  <p className="text-sm font-medium">Couldn&apos;t load your links</p>
                  <p className="mt-1 text-xs text-muted-foreground">
                    {error instanceof ApiError ? error.message : "Check your connection and try again."}
                  </p>
                </div>
                <Button variant="outline" size="sm" className="gap-2" onClick={() => void refetch()} disabled={isFetching}>
                  {isFetching ? <IconLoader2 className="h-4 w-4 animate-spin" /> : <IconRefresh className="h-4 w-4" />}
                  Retry
                </Button>
              </div>
            ) : filteredLinks.length === 0 ? (
              debouncedSearch || hasFilters ? (
                <EmptyState
                  variant="search"
                  title="No links match"
                  description="Nothing matches your search or filters. Try changing or clearing them."
                  actionLabel="Clear filters"
                  actionIcon={IconFilter}
                  onAction={() => {
                    setSearchQuery("");
                    setFilters({ tags: [], domain: null, statuses: [], folder: null, search: "", dateFrom: null, dateTo: null });
                  }}
                />
              ) : statusTab === "archived" ? (
                <EmptyState
                  variant="links"
                  title="No archived links"
                  description="Links you archive show up here. Archived links keep redirecting. Delete a link to stop it."
                />
              ) : statusTab === "expired" ? (
                <EmptyState
                  variant="links"
                  title="No expired links"
                  description="Links past their expiry date show up here."
                />
              ) : statusTab === "active" ? (
                <EmptyState
                  variant="links"
                  title="No active links"
                  description="Every link in this workspace is archived or expired."
                />
              ) : (
                <EmptyState
                  variant="links"
                  title="No links yet"
                  description="Create your first short link to start tracking clicks"
                  actionLabel="Create Link"
                  onAction={() => useNewLinkStore.getState().open()}
                />
              )
            ) : (
              <>
                {/* List container. The grid view shares the header strip (select all,
                    count) and lays the links out as cards below it. */}
                <div
                  className={cn(
                    "rounded-[var(--r-lg)]",
                    // No clipping in the grid: it would cut off the cards' hover shadow.
                    viewMode === "list" &&
                      "overflow-hidden border border-[var(--border-subtle)] bg-[var(--bg-elevated)] shadow-[0_1px_2px_rgba(0,0,0,0.04)]",
                  )}
                >
                  {/* List header */}
                  <div
                    className={cn(
                      "flex h-11 items-center gap-3 px-3.5 md:h-10 md:gap-4 md:px-4",
                      viewMode === "list"
                        ? "border-b border-[var(--border-subtle)] bg-[var(--bg-overlay)]"
                        : "mb-3 rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)]",
                    )}
                  >
                    {/* On a phone the box sits centred over the favicon column, which
                        is where each row's own selector is. */}
                    <div className="flex w-9 shrink-0 justify-center md:w-auto">
                    <button
                      onClick={handleSelectAll}
                      aria-label={selectedIds.size > 0 && selectedIds.size === paginatedLinks.length ? "Clear selection" : "Select all links"}
                      className={cn(
                        "h-5 w-5 shrink-0 rounded-[3px] border transition-colors md:h-4 md:w-4",
                        selectedIds.size === paginatedLinks.length && paginatedLinks.length > 0
                          ? "bg-[var(--brand)] border-[var(--brand)]"
                          : selectedIds.size > 0
                            ? "bg-[rgba(var(--brand-rgb),0.5)] border-[rgba(var(--brand-rgb),0.5)]"
                            : "border-[var(--border-default)]"
                      )}
                    >
                      {selectedIds.size > 0 && (
                        <svg className="h-full w-full text-[var(--brand-ink)]" viewBox="0 0 16 16" fill="none">
                          <path
                            d={selectedIds.size === paginatedLinks.length ? "M4 8l3 3 5-6" : "M4 8h8"}
                            stroke="currentColor"
                            strokeWidth="2"
                            strokeLinecap="round"
                            strokeLinejoin="round"
                          />
                        </svg>
                      )}
                    </button>
                    </div>
                    {/* favicon placeholder: desktop column alignment only */}
                    {viewMode === "list" && <div className="hidden w-9 shrink-0 md:block" />}
                    <span className="min-w-0 flex-1 truncate text-[12px] font-medium text-[var(--text-300)]">
                      {selectedIds.size > 0
                        ? `${selectedIds.size} of ${paginatedLinks.length} selected`
                        : `${paginatedLinks.length} link${paginatedLinks.length !== 1 ? "s" : ""}`}
                    </span>
                    {/* The row's fixed column widths, mirrored (components/links/link-card.tsx).
                        Desktop list only: a phone row and a grid card have no columns. */}
                    {viewMode === "list" && (
                      <div className="hidden shrink-0 items-center gap-4 text-[11px] font-medium uppercase tracking-[0.06em] text-[var(--text-400)] md:flex">
                        <span className="w-[88px]">Status</span>
                        <span className="w-[116px] text-right">Clicks</span>
                        <span className="w-[72px] text-right">Created</span>
                        <div className="w-[60px]" />
                      </div>
                    )}
                  </div>

                  {viewMode === "grid" ? (
                    <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
                      {paginatedLinks.map((link, i) => (
                        <LinkCard
                          key={link.id}
                          variant="grid"
                          link={link}
                          selected={selectedIds.has(link.id)}
                          onSelect={handleSelect}
                          onCopy={handleCopy}
                          onDelete={handleDelete}
                          onEdit={setEditingLink}
                          onDuplicate={handleDuplicate}
                          onArchive={handleArchive}
                          index={i}
                        />
                      ))}
                    </div>
                  ) : (
                    paginatedLinks.map((link, i) => (
                      <LinkCard
                        key={link.id}
                        link={link}
                        selected={selectedIds.has(link.id)}
                        onSelect={handleSelect}
                        onCopy={handleCopy}
                        onDelete={handleDelete}
                        onEdit={setEditingLink}
                        onDuplicate={handleDuplicate}
                        onArchive={handleArchive}
                        index={i}
                      />
                    ))
                  )}
                </div>

                {/* Pagination */}
                {/* Shown whenever there is more than the smallest page, so the
                    page-size control stays reachable after picking a larger size. */}
                {(data?.total ?? 0) > PAGE_SIZE_OPTIONS[0] && (
                  <div className="mt-4 md:mt-6">
                    <Pagination
                      currentPage={page}
                      totalPages={Math.max(1, totalPages)}
                      totalItems={data?.total ?? 0}
                      pageSize={pageSize}
                      pageSizeOptions={PAGE_SIZE_OPTIONS}
                      onPageChange={setPage}
                      onPageSizeChange={setPageSize}
                    />
                  </div>
                )}
              </>
            )}
          </div>
        </div>

        {/* Bulk actions bar */}
        <BulkActionsBar
          count={selectedIds.size}
          onClear={handleClearSelection}
          onDelete={handleBulkDelete}
          onArchive={statusTab === "archived" ? undefined : handleBulkArchive}
          onUnarchive={statusTab === "archived" ? handleBulkUnarchive : undefined}
          onAddTags={handleBulkAddTags}
        />

        <Dialog open={bulkTagDialogOpen} onOpenChange={setBulkTagDialogOpen}>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>Add tags to selected links</DialogTitle>
              <DialogDescription>
                Apply one or more tags to {selectedIds.size} selected links.
              </DialogDescription>
            </DialogHeader>
            <form
              className="flex items-center gap-2"
              onSubmit={(e) => { e.preventDefault(); handleCreateTag(); }}
            >
              <Input
                value={newTagName}
                onChange={(e) => setNewTagName(e.target.value)}
                placeholder="New tag name"
                maxLength={50}
                className="h-9"
                aria-label="New tag name"
              />
              <Button type="submit" variant="outline" size="sm" className="h-9 shrink-0 gap-1.5" disabled={!newTagName.trim() || createTag.isPending}>
                {createTag.isPending ? <IconLoader2 className="h-4 w-4 animate-spin" /> : <IconPlus className="h-4 w-4" />}
                Create
              </Button>
            </form>
            <div className="max-h-64 space-y-3 overflow-y-auto py-2">
              {tags.length === 0 ? (
                <p className="text-sm text-muted-foreground">No tags yet. Create one above.</p>
              ) : (
                tags.map((tag) => {
                  const checked = bulkSelectedTagIds.includes(tag.id);
                  return (
                    <label key={tag.id} className="flex items-center gap-3 rounded-md border px-3 py-2 cursor-pointer hover:bg-secondary/40">
                      <Checkbox
                        checked={checked}
                        onCheckedChange={(nextChecked) => {
                          setBulkSelectedTagIds((current) =>
                            nextChecked
                              ? [...current, tag.id]
                              : current.filter((id) => id !== tag.id)
                          );
                        }}
                      />
                      <span className="h-2.5 w-2.5 rounded-full" style={{ backgroundColor: tag.color }} />
                      <span className="text-sm">{tag.name}</span>
                    </label>
                  );
                })
              )}
            </div>
            <DialogFooter>
              <Button variant="outline" onClick={() => setBulkTagDialogOpen(false)}>Cancel</Button>
              <Button onClick={handleConfirmBulkAddTags} disabled={bulkTag.isPending || bulkSelectedTagIds.length === 0}>
                Apply tags
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>

        {/* Delete confirmation dialog */}
        <ConfirmationDialog
          open={deleteDialogOpen}
          onOpenChange={setDeleteDialogOpen}
          title="Delete Link"
          description={`Are you sure you want to delete ${linkToDelete?.label ?? "this link"}? This action cannot be undone.`}
          confirmLabel="Delete"
          variant="destructive"
          onConfirm={confirmDelete}
        />

        {/* Bulk delete confirmation */}
        <ConfirmationDialog
          open={bulkDeleteOpen}
          onOpenChange={setBulkDeleteOpen}
          title="Delete links"
          description={`Delete ${selectedIds.size} link${selectedIds.size === 1 ? "" : "s"}? This can't be undone.`}
          confirmLabel="Delete"
          variant="destructive"
          onConfirm={confirmBulkDelete}
        />

        {/* CSV Import Sheet */}
        <CSVImportSheet open={csvImportOpen} onOpenChange={setCsvImportOpen} />
        {/* Bulk Paste Sheet */}
        {/* Bulk paste opens the one create sheet in its bulk tab, so pasting a list of URLs looks
            the same whichever button got you there. */}
        <NewLinkSheet open={bulkCreateOpen} onOpenChange={setBulkCreateOpen} initialMode="bulk" />

        {/* Edit Link Modal */}
        <LinkEditModal
          link={editingLink}
          open={!!editingLink}
          onOpenChange={(open) => { if (!open) closeEditor(); }}
        />
      </div>
    </TooltipProvider>
  );
}
