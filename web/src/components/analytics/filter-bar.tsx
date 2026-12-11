"use client";

import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger,
  DropdownMenuSeparator, DropdownMenuCheckboxItem, DropdownMenuLabel,
} from "@/components/ui/dropdown-menu";
import {
  Sheet, SheetContent, SheetHeader, SheetTitle, SheetTrigger,
} from "@/components/ui/sheet";
import { cn } from "@/lib/utils";
import {
  IconChevronDown, IconDeviceDesktop, IconFilter, IconGlobe, IconLink,
  IconSpeakerphone, IconTag, IconX,
} from "@tabler/icons-react";

type DateRange = "today" | "7d" | "30d" | "90d" | "12m" | "custom";

export interface AnalyticsFilters {
  dateRange: DateRange;
  domains: string[];
  campaigns: string[];
  tags: string[];
  countries: string[];
  devices: string[];
  referrerType: string[];
}

const DEVICE_OPTIONS = ["Desktop", "Mobile", "Tablet"];
const REFERRER_OPTIONS = ["Social", "Search", "Direct", "Email"];

interface FilterBarProps {
  filters: AnalyticsFilters;
  onFiltersChange: (f: AnalyticsFilters) => void;
  options?: Partial<Record<keyof Omit<AnalyticsFilters, "dateRange">, string[]>>;
}

// Single multi-select dropdown trigger
function MultiSelectFilter({
  label, icon: Icon, options, selected, onToggle, onClear, fullWidth,
}: {
  label: string;
  icon: typeof IconGlobe;
  options: string[];
  selected: string[];
  onToggle: (v: string) => void;
  /** Clears this filter in one update. */
  onClear: () => void;
  fullWidth?: boolean;
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          variant="outline"
          size="sm"
          className={cn(
            "h-8 gap-1.5 text-xs justify-between",
            fullWidth && "w-full"
          )}
        >
          <span className="flex items-center gap-1.5">
            <Icon className="h-3 w-3" />
            {label}
            {selected.length > 0 && (
              <Badge variant="secondary" className="text-[11px] px-1 py-0 h-4 bg-primary/10 text-primary">
                {selected.length}
              </Badge>
            )}
          </span>
          <IconChevronDown className="h-3 w-3 opacity-70" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="w-56">
        <DropdownMenuLabel className="text-[11px] uppercase tracking-wider">{label}</DropdownMenuLabel>
        {options.length === 0 ? (
          <p className="px-2 py-1.5 text-xs text-muted-foreground">No options</p>
        ) : options.map(opt => (
          <DropdownMenuCheckboxItem
            key={opt}
            checked={selected.includes(opt)}
            onCheckedChange={() => onToggle(opt)}
            // Multi-select: keep the menu open so several values can be picked.
            onSelect={(e) => e.preventDefault()}
            className="text-xs"
          >
            {opt}
          </DropdownMenuCheckboxItem>
        ))}
        {selected.length > 0 && (
          <>
            <DropdownMenuSeparator />
            {/* One update for all values. Toggling them one by one in a loop would
                read the same stale filter list each time and clear only one. */}
            <DropdownMenuItem
              className="text-xs text-muted-foreground"
              onSelect={() => onClear()}
            >
              Clear {label.toLowerCase()}
            </DropdownMenuItem>
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

// Main filter bar
export function AnalyticsFilterBar({ filters, onFiltersChange, options }: FilterBarProps) {
  const [mobileOpen, setMobileOpen] = useState(false);

  const toggle = (key: keyof Omit<AnalyticsFilters, "dateRange">, value: string) => {
    const arr = filters[key];
    const next = arr.includes(value) ? arr.filter(v => v !== value) : [...arr, value];
    onFiltersChange({ ...filters, [key]: next });
  };

  const activeCount =
    filters.domains.length + filters.campaigns.length + filters.tags.length +
    filters.countries.length + filters.devices.length + filters.referrerType.length;

  const clearAll = () => onFiltersChange({
    ...filters, domains: [], campaigns: [], tags: [], countries: [], devices: [], referrerType: [],
  });

  // Collect chips for the active-filters row.
  const chips: { label: string; type: string; onRemove: () => void }[] = [
    ...filters.domains.map(d => ({ label: d, type: "domain", onRemove: () => toggle("domains", d) })),
    ...filters.campaigns.map(c => ({ label: c, type: "campaign", onRemove: () => toggle("campaigns", c) })),
    ...filters.tags.map(t => ({ label: t, type: "tag", onRemove: () => toggle("tags", t) })),
    ...filters.countries.map(c => ({ label: c, type: "country", onRemove: () => toggle("countries", c) })),
    ...filters.devices.map(d => ({ label: d, type: "device", onRemove: () => toggle("devices", d) })),
    ...filters.referrerType.map(r => ({ label: r, type: "referrer", onRemove: () => toggle("referrerType", r) })),
  ];

  // The 6 dropdowns are shared between desktop inline rendering and the
  // mobile sheet. Pulled out so they don't drift.
  const clear = (key: keyof Omit<AnalyticsFilters, "dateRange">) => onFiltersChange({ ...filters, [key]: [] });

  const filterDropdowns = (fullWidth = false) => (
    <>
      <MultiSelectFilter fullWidth={fullWidth} label="Domain" icon={IconGlobe} options={options?.domains ?? []}
        selected={filters.domains} onToggle={(v) => toggle("domains", v)} onClear={() => clear("domains")} />
      <MultiSelectFilter fullWidth={fullWidth} label="Campaign" icon={IconSpeakerphone} options={options?.campaigns ?? []}
        selected={filters.campaigns} onToggle={(v) => toggle("campaigns", v)} onClear={() => clear("campaigns")} />
      <MultiSelectFilter fullWidth={fullWidth} label="Tag" icon={IconTag} options={options?.tags ?? []}
        selected={filters.tags} onToggle={(v) => toggle("tags", v)} onClear={() => clear("tags")} />
      <MultiSelectFilter fullWidth={fullWidth} label="Country" icon={IconGlobe} options={options?.countries ?? []}
        selected={filters.countries} onToggle={(v) => toggle("countries", v)} onClear={() => clear("countries")} />
      <MultiSelectFilter fullWidth={fullWidth} label="Device" icon={IconDeviceDesktop} options={options?.devices ?? DEVICE_OPTIONS}
        selected={filters.devices} onToggle={(v) => toggle("devices", v)} onClear={() => clear("devices")} />
      <MultiSelectFilter fullWidth={fullWidth} label="Referrer" icon={IconLink} options={options?.referrerType ?? REFERRER_OPTIONS}
        selected={filters.referrerType} onToggle={(v) => toggle("referrerType", v)} onClear={() => clear("referrerType")} />
    </>
  );

  return (
    <div className="space-y-2">
      {/* Desktop / tablet (md+): 6 dropdowns. The date range lives in the page header's range tabs,
          not here. */}
      <div className="hidden md:flex items-center gap-2 flex-wrap">
        {filterDropdowns()}

        {activeCount > 0 && (
          <Button variant="ghost" size="sm" className="h-8 text-xs text-muted-foreground gap-1" onClick={clearAll}>
            <IconX className="h-3 w-3" /> Clear all
          </Button>
        )}
      </div>

      {/* Mobile (<md): single Filters button -> bottom sheet */}
      <div className="md:hidden flex items-center gap-2">
        <Sheet open={mobileOpen} onOpenChange={setMobileOpen}>
          <SheetTrigger asChild>
            <Button variant="outline" size="sm" className="h-9 gap-1.5 text-xs flex-1 justify-between">
              <span className="flex items-center gap-1.5">
                <IconFilter className="h-3.5 w-3.5" />
                Filters
              </span>
              {activeCount > 0 ? (
                <Badge variant="secondary" className="text-[11px] px-1.5 py-0 h-5 bg-[rgba(var(--brand-rgb),0.15)] text-[var(--brand)]">
                  {activeCount}
                </Badge>
              ) : (
                <IconChevronDown className="h-3.5 w-3.5 opacity-70" />
              )}
            </Button>
          </SheetTrigger>
          <SheetContent side="bottom" className="rounded-t-xl max-h-[80vh] overflow-y-auto p-4">
            <SheetHeader className="text-left mb-3">
              <SheetTitle className="text-base flex items-center gap-2">
                <IconFilter className="h-4 w-4 text-[var(--brand)]" />
                Filters
              </SheetTitle>
            </SheetHeader>

            <div className="space-y-2">
              {filterDropdowns(true)}
            </div>

            <div className="mt-4 flex items-center justify-between gap-2 pt-3 border-t border-[var(--border-subtle)]">
              <Button
                variant="ghost"
                size="sm"
                className="h-9 text-xs text-muted-foreground gap-1"
                onClick={clearAll}
                disabled={activeCount === 0}
              >
                <IconX className="h-3.5 w-3.5" /> Clear all
              </Button>
              <Button
                size="sm"
                className="h-9 text-xs bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] px-4"
                onClick={() => setMobileOpen(false)}
              >
                Done{activeCount > 0 ? ` (${activeCount})` : ""}
              </Button>
            </div>
          </SheetContent>
        </Sheet>

        {activeCount > 0 && (
          <Button
            variant="ghost"
            size="sm"
            className="h-9 text-xs text-muted-foreground gap-1 shrink-0"
            onClick={clearAll}
          >
            <IconX className="h-3.5 w-3.5" /> Clear
          </Button>
        )}
      </div>

      {/* Active filter chips (shown on all sizes) */}
      {chips.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {chips.map(chip => (
            <Badge
              key={`${chip.type}-${chip.label}`}
              variant="secondary"
              className="gap-1 text-[11px] pl-2 pr-0.5 py-0.5"
            >
              <span className="text-muted-foreground">{chip.type}:</span>
              {chip.label}
              <button
                type="button"
                onClick={chip.onRemove}
                aria-label={`Remove ${chip.type} filter ${chip.label}`}
                className="ml-0.5 rounded-full p-1 hover:bg-destructive/20 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <IconX className="h-3 w-3" aria-hidden />
              </button>
            </Badge>
          ))}
        </div>
      )}
    </div>
  );
}
