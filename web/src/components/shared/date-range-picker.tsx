"use client";

import { useState, useCallback, useId } from "react";
import { format, parseISO, subDays, subMonths, startOfDay, endOfDay, startOfMonth, endOfMonth } from "date-fns";
import { Button } from "@/components/ui/button";
import { Popover, PopoverTrigger, PopoverContent } from "@/components/ui/popover";
import { Badge } from "@/components/ui/badge";
import { Separator } from "@/components/ui/separator";
import { cn } from "@/lib/utils";
import { IconArrowRight, IconCalendar, IconChevronDown, IconClock } from "@tabler/icons-react";

/*
   DateRangePicker: Umami-style date filter with presets + custom range
   Reference: umami/src/components/common/DateFilter.tsx
              plausible/assets/js/dashboard/datepicker.js
   Usage: <DateRangePicker value={{ from, to }} onChange={...} />
*/

interface DateRange {
  from: Date;
  to: Date;
  label?: string;
}

interface DateRangePickerProps {
  value: DateRange;
  onChange: (range: DateRange) => void;
  showComparison?: boolean;
  className?: string;
  /** No range applied yet: the trigger shows `emptyLabel` and no preset is marked active. */
  isEmpty?: boolean;
  emptyLabel?: string;
}

interface Preset {
  label: string;
  shortLabel: string;
  getRange: () => { from: Date; to: Date };
}

const PRESETS: Preset[] = [
  {
    label: "Today",
    shortLabel: "Today",
    getRange: () => ({
      from: startOfDay(new Date()),
      to: endOfDay(new Date()),
    }),
  },
  {
    label: "Last 7 days",
    shortLabel: "7d",
    getRange: () => ({
      from: startOfDay(subDays(new Date(), 6)),
      to: endOfDay(new Date()),
    }),
  },
  {
    label: "Last 30 days",
    shortLabel: "30d",
    getRange: () => ({
      from: startOfDay(subDays(new Date(), 29)),
      to: endOfDay(new Date()),
    }),
  },
  {
    label: "Last 90 days",
    shortLabel: "90d",
    getRange: () => ({
      from: startOfDay(subDays(new Date(), 89)),
      to: endOfDay(new Date()),
    }),
  },
  {
    label: "This month",
    shortLabel: "MTD",
    getRange: () => ({
      from: startOfMonth(new Date()),
      to: endOfDay(new Date()),
    }),
  },
  {
    label: "Last month",
    shortLabel: "Last mo",
    getRange: () => {
      const lastMonth = subMonths(new Date(), 1);
      return {
        from: startOfMonth(lastMonth),
        to: endOfMonth(lastMonth),
      };
    },
  },
  {
    label: "Last 12 months",
    shortLabel: "12m",
    getRange: () => ({
      from: startOfDay(subMonths(new Date(), 12)),
      to: endOfDay(new Date()),
    }),
  },
];

export function DateRangePicker({
  value,
  onChange,
  showComparison = false,
  className,
  isEmpty = false,
  emptyLabel = "Any time",
}: DateRangePickerProps) {
  const [open, setOpen] = useState(false);
  const [customFrom, setCustomFrom] = useState("");
  const [customTo, setCustomTo] = useState("");
  const fromId = useId();
  const toId = useId();
  const errorId = useId();

  const activePreset = isEmpty ? undefined : PRESETS.find((p) => {
    const range = p.getRange();
    return (
      format(range.from, "yyyy-MM-dd") === format(value.from, "yyyy-MM-dd") &&
      format(range.to, "yyyy-MM-dd") === format(value.to, "yyyy-MM-dd")
    );
  });

  // The inputs show the current range until the user edits them, so Apply uses
  // those shown values too, edited or not.
  const fromStr = customFrom || format(value.from, "yyyy-MM-dd");
  const toStr = customTo || format(value.to, "yyyy-MM-dd");
  const todayStr = format(new Date(), "yyyy-MM-dd");
  const rangeError = !fromStr || !toStr
    ? "Pick a start and an end date."
    : fromStr > toStr
      ? "The end date is before the start date."
      : null;

  const handleOpenChange = useCallback((next: boolean) => {
    // Start each visit from the applied range, not from an abandoned edit.
    if (next) {
      setCustomFrom("");
      setCustomTo("");
    }
    setOpen(next);
  }, []);

  const handlePreset = useCallback((preset: Preset) => {
    const range = preset.getRange();
    onChange({ ...range, label: preset.label });
    setOpen(false);
  }, [onChange]);

  const handleCustomApply = useCallback(() => {
    if (rangeError) return;
    // parseISO reads "yyyy-MM-dd" as a local date. new Date("yyyy-MM-dd")
    // reads it as UTC midnight, which moved both ends back a day for anyone
    // west of UTC.
    onChange({
      from: startOfDay(parseISO(fromStr)),
      to: endOfDay(parseISO(toStr)),
      label: "Custom",
    });
    setOpen(false);
  }, [fromStr, toStr, rangeError, onChange]);

  const displayLabel = value.label || activePreset?.label || "Custom";
  const displayRange = `${format(value.from, "MMM d")} – ${format(value.to, "MMM d, yyyy")}`;
  const isCustom = displayLabel === "Custom";

  const dateInputClass =
    "w-full rounded-md border border-input bg-transparent px-2 py-1.5 text-xs focus:outline-none focus-visible:ring-2 focus-visible:ring-ring [.light_&]:[color-scheme:light]";

  return (
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverTrigger asChild>
        <Button variant="outline" size="sm"
          className={cn(
            "gap-2 text-xs font-medium border-border/50 bg-secondary/30 hover:bg-secondary/50",
            className
          )}>
          <IconCalendar className="h-3.5 w-3.5 text-muted-foreground" />
          {/* A custom range has no name, so show its dates on every screen size. */}
          {isEmpty ? (
            <span>{emptyLabel}</span>
          ) : isCustom ? (
            <span className="truncate">{displayRange}</span>
          ) : (
            <>
              <span>{displayLabel}</span>
              <span className="text-muted-foreground hidden sm:inline">({displayRange})</span>
            </>
          )}
          <IconChevronDown className="h-3 w-3 text-muted-foreground" />
        </Button>
      </PopoverTrigger>

      <PopoverContent align="end" collisionPadding={8} className="w-[min(360px,calc(100vw-16px))] p-0" sideOffset={8}>
        {/* Preset buttons */}
        <div className="p-3 space-y-1">
          <p className="text-[11px] font-medium text-muted-foreground uppercase tracking-wider mb-2">Quick Ranges</p>
          <div className="grid grid-cols-4 gap-1" role="group" aria-label="Quick ranges">
            {PRESETS.map((preset) => {
              const isActive = activePreset?.label === preset.label;
              return (
                <button
                  key={preset.label}
                  type="button"
                  onClick={() => handlePreset(preset)}
                  aria-pressed={isActive}
                  aria-label={preset.label}
                  title={preset.label}
                  className={cn(
                    "text-xs font-medium rounded-md px-2.5 py-1.5 transition-colors",
                    isActive
                      ? "bg-primary/10 text-primary border border-primary/20"
                      : "hover:bg-secondary text-muted-foreground hover:text-foreground"
                  )}
                >
                  {preset.shortLabel}
                </button>
              );
            })}
          </div>
        </div>

        <Separator />

        {/* Custom range. A form, so Enter in either field applies it. */}
        <form
          className="p-3 space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            e.stopPropagation();
            handleCustomApply();
          }}
        >
          <p className="text-[11px] font-medium text-muted-foreground uppercase tracking-wider">Custom Range</p>
          <div className="flex items-center gap-2">
            <div className="flex-1">
              <label htmlFor={fromId} className="text-[11px] text-muted-foreground block mb-1">From</label>
              <input
                id={fromId}
                type="date"
                value={fromStr}
                max={toStr && toStr < todayStr ? toStr : todayStr}
                onChange={(e) => setCustomFrom(e.target.value)}
                aria-invalid={!!rangeError}
                aria-describedby={rangeError ? errorId : undefined}
                className={dateInputClass}
              />
            </div>
            <IconArrowRight className="h-3 w-3 text-muted-foreground mt-4 shrink-0" aria-hidden />
            <div className="flex-1">
              <label htmlFor={toId} className="text-[11px] text-muted-foreground block mb-1">To</label>
              <input
                id={toId}
                type="date"
                value={toStr}
                min={fromStr || undefined}
                max={todayStr}
                onChange={(e) => setCustomTo(e.target.value)}
                aria-invalid={!!rangeError}
                aria-describedby={rangeError ? errorId : undefined}
                className={dateInputClass}
              />
            </div>
          </div>
          {rangeError && (
            <p id={errorId} role="alert" className="text-[11px] text-[var(--danger)]">
              {rangeError}
            </p>
          )}
          <Button type="submit" size="sm" disabled={!!rangeError}
            className="w-full bg-primary text-primary-foreground hover:bg-primary/90 text-xs font-medium">
            Apply custom range
          </Button>
        </form>

        {showComparison && (
          <>
            <Separator />
            <div className="p-3">
              <label className="flex items-center gap-2 text-xs text-muted-foreground cursor-pointer">
                <input type="checkbox" className="rounded border-input" />
                <IconClock className="h-3 w-3" />
                Compare to previous period
              </label>
            </div>
          </>
        )}
      </PopoverContent>
    </Popover>
  );
}

