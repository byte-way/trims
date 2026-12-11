"use client";

import { useEffect, useMemo, useState } from "react";
import { endOfDay, format, startOfDay, subDays } from "date-fns";
import { useQuery } from "@tanstack/react-query";
import { Badge } from "@/components/ui/badge";
import { Separator } from "@/components/ui/separator";
import { ScrollArea } from "@/components/ui/scroll-area";
import { Sheet, SheetContent, SheetDescription, SheetTitle } from "@/components/ui/sheet";
import { DateRangePicker } from "@/components/shared/date-range-picker";
import { cn } from "@/lib/utils";
import { api, queryKeys } from "@/lib/api";
import { useAppStore } from "@/lib/store";
import { IconCalendar, IconCheck, IconChevronDown, IconChevronRight, IconFilter, IconFolder, IconGlobe, IconLock, IconTag, IconX } from "@tabler/icons-react";

// Active and Expired live in the status tabs above the list, not here. The
// server ANDs the two filters, so offering them in both places would let the
// Archived tab with "Active" ticked list nothing, with no hint why. This panel
// keeps only the facet the tabs do not have.
export type LinkStatus = "password";

export interface LinkFilters {
  tags: string[];
  domain: string | null;
  statuses: LinkStatus[];
  folder: string | null;
  search: string;
  dateFrom: string | null;
  dateTo: string | null;
}

const STATUS_OPTIONS: { value: LinkStatus; label: string }[] = [
  { value: "password", label: "Password-protected" },
];

/** Below Tailwind's md breakpoint, where the panel opens as a sheet. */
function useBelowMd() {
  const [below, setBelow] = useState(false);
  useEffect(() => {
    const mq = window.matchMedia("(max-width: 767px)");
    const update = () => setBelow(mq.matches);
    update();
    if (mq.addEventListener) mq.addEventListener("change", update);
    else mq.addListener(update);
    return () => {
      if (mq.removeEventListener) mq.removeEventListener("change", update);
      else mq.removeListener(update);
    };
  }, []);
  return below;
}

interface FilterSidebarProps {
  filters: LinkFilters;
  onFiltersChange: (filters: LinkFilters) => void;
  open: boolean;
  onClose: () => void;
}

function FilterSection({ title, icon: Icon, children, defaultOpen = true }: {
  title: string; icon: typeof IconTag; children: React.ReactNode; defaultOpen?: boolean;
}) {
  const [open, setOpen] = useState(defaultOpen);
  return (
    <div>
      <button type="button" onClick={() => setOpen(!open)} aria-expanded={open}
        className="focus-ring flex items-center gap-2 w-full rounded-sm px-1 py-1.5 text-xs font-semibold uppercase tracking-wider text-muted-foreground hover:text-foreground transition-colors">
        {open ? <IconChevronDown className="h-3 w-3" aria-hidden /> : <IconChevronRight className="h-3 w-3" aria-hidden />}
        <Icon className="h-3 w-3" aria-hidden />
        {title}
      </button>
      {open && <div className="mt-1 space-y-0.5 pl-1">{children}</div>}
    </div>
  );
}

function CheckItem({ label, checked, onChange, color, count }: {
  label: string; checked: boolean; onChange: (checked: boolean) => void; color?: string; count?: number;
}) {
  return (
    <button type="button" role="checkbox" aria-checked={checked} onClick={() => onChange(!checked)}
      className="focus-ring flex items-center gap-2 w-full rounded-md px-2 py-1.5 text-xs hover:bg-secondary/60 transition-colors">
      <div className={cn(
        "flex h-3.5 w-3.5 items-center justify-center rounded border transition-colors shrink-0",
        checked ? "bg-primary border-primary" : "border-border"
      )}>
        {checked && <IconCheck className="h-2.5 w-2.5 text-[var(--brand-ink)]" />}
      </div>
      {color && <div className="h-2.5 w-2.5 rounded-full shrink-0" style={{ backgroundColor: color }} />}
      <span className="truncate flex-1 text-left">{label}</span>
      {count !== undefined && <span className="text-muted-foreground/60 tabular-nums">{count}</span>}
    </button>
  );
}

export function FilterSidebar({ filters, onFiltersChange, open, onClose }: FilterSidebarProps) {
  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id ?? "";
  const asSheet = useBelowMd();

  const { data: tags = [] } = useQuery({
    queryKey: queryKeys.tags.list(workspaceId),
    queryFn: () => api.tags.list(workspaceId),
    enabled: !!workspaceId,
    staleTime: 300_000,
  });
  const { data: domains = [] } = useQuery({
    queryKey: queryKeys.domains.list(workspaceId),
    queryFn: () => api.domains.list(workspaceId),
    enabled: !!workspaceId,
    staleTime: 300_000,
  });
  const { data: folders = [] } = useQuery({
    queryKey: queryKeys.folders.list(workspaceId),
    queryFn: () => api.folders.list(workspaceId),
    enabled: !!workspaceId,
    staleTime: 300_000,
  });

  const toggleTags = (value: string) => {
    const next = filters.tags.includes(value)
      ? filters.tags.filter((tag) => tag !== value)
      : [...filters.tags, value];
    onFiltersChange({ ...filters, tags: next });
  };

  const toggleStatuses = (value: LinkStatus) => {
    const next = filters.statuses.includes(value)
      ? filters.statuses.filter((status) => status !== value)
      : [...filters.statuses, value];
    onFiltersChange({ ...filters, statuses: next });
  };

  const setSingleFilter = (key: "domain" | "folder", value: string) => {
    onFiltersChange({
      ...filters,
      [key]: filters[key] === value ? null : value,
    });
  };

  // With no date filter the picker said "Last 30 days" while every link was
  // listed. It now says "Any time" until a range is picked.
  const hasDateFilter = !!(filters.dateFrom || filters.dateTo);
  const dateRangeValue = useMemo(() => ({
    from: filters.dateFrom ? new Date(filters.dateFrom) : startOfDay(subDays(new Date(), 29)),
    to: filters.dateTo ? new Date(filters.dateTo) : endOfDay(new Date()),
  }), [filters.dateFrom, filters.dateTo]);

  const activeCount = filters.tags.length
    + filters.statuses.length
    + (filters.domain ? 1 : 0)
    + (filters.folder ? 1 : 0)
    + (filters.dateFrom || filters.dateTo ? 1 : 0);

  const clearFilters = () =>
    onFiltersChange({ tags: [], domain: null, statuses: [], folder: null, search: filters.search, dateFrom: null, dateTo: null });

  const countBadge = activeCount > 0 && (
    <Badge variant="secondary" className="text-[11px] px-1 py-0 h-4">
      {activeCount}
      <span className="sr-only"> active</span>
    </Badge>
  );
  const clearButton = activeCount > 0 && (
    <button type="button" onClick={clearFilters}
      className="focus-ring rounded px-1.5 py-1 text-[11px] text-muted-foreground hover:text-foreground transition-colors">
      Clear filters
    </button>
  );

  const body = (
      <ScrollArea className="min-h-0 flex-1 p-3">
        <div className="space-y-4">
          <FilterSection title="Protection" icon={IconLock}>
            {STATUS_OPTIONS.map(s => (
              <CheckItem key={s.value} label={s.label}
                checked={filters.statuses.includes(s.value)}
                onChange={() => toggleStatuses(s.value)} />
            ))}
          </FilterSection>

          <Separator />

          <FilterSection title="Tags" icon={IconTag}>
            {tags.length === 0 ? (
              <p className="text-xs text-muted-foreground pl-2 py-1">No tags available</p>
            ) : (
              tags.map(tag => (
                <CheckItem
                  key={tag.id}
                  label={tag.name}
                  color={tag.color}
                  checked={filters.tags.includes(tag.name)}
                  onChange={() => toggleTags(tag.name)}
                />
              ))
            )}
          </FilterSection>

          <Separator />

          <FilterSection title="Domain" icon={IconGlobe}>
            {domains.length === 0 ? (
              <p className="text-xs text-muted-foreground pl-2 py-1">No domains available</p>
            ) : (
              domains.map(domain => (
                <CheckItem
                  key={domain.id}
                  label={domain.domain}
                  checked={filters.domain === domain.domain}
                  onChange={() => setSingleFilter("domain", domain.domain)}
                />
              ))
            )}
          </FilterSection>

          <Separator />

          <FilterSection title="Folder" icon={IconFolder} defaultOpen={!!filters.folder}>
            {folders.length === 0 ? (
              <p className="text-xs text-muted-foreground pl-2 py-1">No folders available</p>
            ) : (
              folders.map(folder => (
                <CheckItem
                  key={folder.id}
                  label={folder.name}
                  checked={filters.folder === folder.id}
                  onChange={() => setSingleFilter("folder", folder.id)}
                />
              ))
            )}
          </FilterSection>

          <Separator />

          {/* Filters on the date the link was created, so it says so. */}
          <FilterSection title="Created date" icon={IconCalendar} defaultOpen={hasDateFilter}>
            <div className="pl-1 pt-1">
              <DateRangePicker
                value={dateRangeValue}
                isEmpty={!hasDateFilter}
                emptyLabel="Any time"
                onChange={(range) => onFiltersChange({
                  ...filters,
                  dateFrom: range.from.toISOString(),
                  dateTo: range.to.toISOString(),
                })}
                className="w-full justify-between"
              />
            </div>
          </FilterSection>
        </div>
      </ScrollArea>
  );

  // Phones and small tablets: a sheet. The Sheet (Radix Dialog) traps focus,
  // closes on Escape, returns focus to the Filters button and is named by its
  // title, which a fixed div with a click-away scrim does not.
  if (asSheet) {
    return (
      <Sheet open={open} onOpenChange={(o) => { if (!o) onClose(); }}>
        <SheetContent side="right" className="flex w-[min(100%,20rem)] flex-col gap-0 p-0 sm:max-w-none">
          <div className="flex items-center justify-between gap-2 border-b border-border py-3 pl-3 pr-12">
            <div className="flex items-center gap-1.5">
              <IconFilter className="h-3.5 w-3.5 text-muted-foreground" aria-hidden />
              <SheetTitle className="text-xs font-semibold">Filters</SheetTitle>
              {countBadge}
            </div>
            {clearButton}
          </div>
          <SheetDescription className="sr-only">Changes apply to the list right away.</SheetDescription>
          {body}
        </SheetContent>
      </Sheet>
    );
  }

  if (!open) return null;

  return (
    <aside aria-label="Filters" className="flex w-56 shrink-0 flex-col overflow-hidden border-r border-border bg-card/50">
      {/* Header */}
      <div className="flex items-center justify-between px-3 py-3 border-b border-border">
        <div className="flex items-center gap-1.5">
          <IconFilter className="h-3.5 w-3.5 text-muted-foreground" aria-hidden />
          <span className="text-xs font-semibold">Filters</span>
          {countBadge}
        </div>
        <div className="flex items-center gap-1">
          {clearButton}
          <button type="button" onClick={onClose} aria-label="Close filters" className="focus-ring rounded p-2 text-muted-foreground hover:bg-secondary">
            <IconX className="h-4 w-4" />
          </button>
        </div>
      </div>
      {body}
    </aside>
  );
}

/* Active filter chips */
export function FilterChips({ filters, onFiltersChange }: {
  filters: LinkFilters; onFiltersChange: (f: LinkFilters) => void;
}) {
  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id ?? "";

  const { data: folders = [] } = useQuery({
    queryKey: queryKeys.folders.list(workspaceId),
    queryFn: () => api.folders.list(workspaceId),
    enabled: !!workspaceId,
    staleTime: 300_000,
  });

  const removeTag = (tag: string) => onFiltersChange({ ...filters, tags: filters.tags.filter(t => t !== tag) });
  const removeDomain = () => onFiltersChange({ ...filters, domain: null });
  const removeStatus = (s: string) => onFiltersChange({ ...filters, statuses: filters.statuses.filter(x => x !== s) as LinkStatus[] });
  const removeFolder = () => onFiltersChange({ ...filters, folder: null });
  const removeDateRange = () => onFiltersChange({ ...filters, dateFrom: null, dateTo: null });

  const folderLabel = folders.find((folder) => folder.id === filters.folder)?.name ?? filters.folder;
  const statusLabel = (s: string) => STATUS_OPTIONS.find((o) => o.value === s)?.label ?? s;
  // Show the actual dates, not just "Date range".
  const dateLabel = (() => {
    const from = filters.dateFrom ? new Date(filters.dateFrom) : null;
    const to = filters.dateTo ? new Date(filters.dateTo) : null;
    const fmt = (d: Date) => format(d, "MMM d, yyyy");
    if (from && to) return `${fmt(from)} – ${fmt(to)}`;
    if (from) return `From ${fmt(from)}`;
    if (to) return `Until ${fmt(to)}`;
    return "";
  })();

  const chips = [
    ...filters.tags.map(t => ({ label: t, type: "tag" as const, typeLabel: "Tag", onRemove: () => removeTag(t) })),
    ...(filters.domain ? [{ label: filters.domain, type: "domain" as const, typeLabel: "Domain", onRemove: removeDomain }] : []),
    ...filters.statuses.map(s => ({ label: statusLabel(s), type: "status" as const, typeLabel: "Status", onRemove: () => removeStatus(s) })),
    ...(filters.folder ? [{ label: folderLabel ?? "Folder", type: "folder" as const, typeLabel: "Folder", onRemove: removeFolder }] : []),
    ...(filters.dateFrom || filters.dateTo ? [{ label: dateLabel, type: "date" as const, typeLabel: "Created", onRemove: removeDateRange }] : []),
  ];

  if (chips.length === 0) return null;

  return (
    <div className="flex flex-wrap gap-1.5 mb-3">
      {chips.map(chip => (
        <Badge key={`${chip.type}-${chip.label}`} variant="secondary"
          className="gap-1 text-xs pl-2 pr-0.5 py-0.5">
          <span className="text-[11px] text-muted-foreground mr-0.5">{chip.typeLabel}:</span>
          {chip.label}
          <button type="button" onClick={chip.onRemove}
            aria-label={`Remove ${chip.typeLabel.toLowerCase()} filter ${chip.label}`}
            className="ml-0.5 rounded-full p-1 hover:bg-destructive/20 transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
            <IconX className="h-3 w-3" aria-hidden />
          </button>
        </Badge>
      ))}
      <button type="button" onClick={() => onFiltersChange({ tags: [], domain: null, statuses: [], folder: null, search: filters.search, dateFrom: null, dateTo: null })}
        className="focus-ring rounded-sm text-[11px] text-muted-foreground hover:text-foreground transition-colors px-1">
        Clear all
      </button>
    </div>
  );
}
