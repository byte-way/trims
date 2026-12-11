"use client";

import { IconChevronLeft, IconChevronRight, IconChevronsLeft, IconChevronsRight } from "@tabler/icons-react";
import { Button } from "@/components/ui/button";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { cn } from "@/lib/utils";

interface PaginationProps {
  currentPage: number;
  totalPages: number;
  totalItems: number;
  pageSize: number;
  onPageChange: (page: number) => void;
  onPageSizeChange?: (size: number) => void;
  pageSizeOptions?: number[];
  className?: string;
  showPageSize?: boolean;
  showItemCount?: boolean;
}

export function Pagination({
  currentPage,
  totalPages,
  totalItems,
  pageSize,
  onPageChange,
  onPageSizeChange,
  pageSizeOptions = [10, 20, 50, 100],
  className,
  showPageSize = true,
  showItemCount = true,
}: PaginationProps) {
  // An empty result reads "0–0 of 0", not "1–0 of 0".
  const startItem = totalItems === 0 ? 0 : (currentPage - 1) * pageSize + 1;
  const endItem = Math.min(currentPage * pageSize, totalItems);

  const canGoPrev = currentPage > 1;
  const canGoNext = currentPage < totalPages;

  // Generate page numbers to show
  const getPageNumbers = () => {
    const pages: (number | "ellipsis")[] = [];
    const maxVisible = 5;

    if (totalPages <= maxVisible) {
      for (let i = 1; i <= totalPages; i++) {
        pages.push(i);
      }
    } else {
      if (currentPage <= 3) {
        for (let i = 1; i <= 4; i++) pages.push(i);
        pages.push("ellipsis");
        pages.push(totalPages);
      } else if (currentPage >= totalPages - 2) {
        pages.push(1);
        pages.push("ellipsis");
        for (let i = totalPages - 3; i <= totalPages; i++) pages.push(i);
      } else {
        pages.push(1);
        pages.push("ellipsis");
        for (let i = currentPage - 1; i <= currentPage + 1; i++) pages.push(i);
        pages.push("ellipsis");
        pages.push(totalPages);
      }
    }

    return pages;
  };

  if (totalPages <= 1 && !showItemCount) return null;

  const rangeLabel = (
    <>
      <span className="font-medium text-[var(--text-100)]">
        {startItem.toLocaleString()}–{endItem.toLocaleString()}
      </span>
      {" of "}
      <span className="font-medium text-[var(--text-100)]">{totalItems.toLocaleString()}</span>
    </>
  );

  return (
    <nav aria-label="Pagination" className={cn("w-full", className)}>
      {/* Phone: one quiet row
          The desktop bar (a sentence, a rows-per-page select, five numbered
          buttons and first/last arrows) stacked into two centred rows on a phone
          and read as a block of controls heavier than the list above it. A phone
          needs where you are and a way to the next page; page size stays a
          desktop setting. */}
      <div className="flex items-center justify-between gap-3 sm:hidden">
        {showItemCount && (
          <p className="text-[13px] tabular-nums text-[var(--text-300)]">{rangeLabel}</p>
        )}
        {totalPages > 1 && (
          <div className="ml-auto flex items-center gap-1.5">
            <Button
              variant="outline"
              size="icon"
              className="h-9 w-9"
              onClick={() => onPageChange(currentPage - 1)}
              disabled={!canGoPrev}
            >
              <IconChevronLeft size={16} stroke={1.75} />
              <span className="sr-only">Previous page</span>
            </Button>
            <span
              className="min-w-[52px] text-center text-[13px] tabular-nums text-[var(--text-200)]"
              aria-live="polite"
            >
              {currentPage} / {totalPages}
            </span>
            <Button
              variant="outline"
              size="icon"
              className="h-9 w-9"
              onClick={() => onPageChange(currentPage + 1)}
              disabled={!canGoNext}
            >
              <IconChevronRight size={16} stroke={1.75} />
              <span className="sr-only">Next page</span>
            </Button>
          </div>
        )}
      </div>

      {/* Tablet and up */}
      <div className="hidden items-center justify-between gap-4 sm:flex">
        {showItemCount && (
          <p className="text-[13px] tabular-nums text-[var(--text-300)]">Showing {rangeLabel}</p>
        )}

        <div className="ml-auto flex items-center gap-4">
          {/* Page size selector */}
          {showPageSize && onPageSizeChange && (
            <div className="flex items-center gap-2">
              <span className="text-[13px] text-[var(--text-300)]">Rows</span>
              <Select
                value={String(pageSize)}
                onValueChange={(value) => onPageSizeChange(Number(value))}
              >
                <SelectTrigger className="h-8 w-[70px]">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {pageSizeOptions.map((size) => (
                    <SelectItem key={size} value={String(size)}>
                      {size}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          )}

          {/* Page navigation */}
          {totalPages > 1 && (
            <div className="flex items-center gap-1">
              <Button
                variant="outline"
                size="icon"
                className="h-8 w-8"
                onClick={() => onPageChange(1)}
                disabled={!canGoPrev}
              >
                <IconChevronsLeft size={16} stroke={1.5} />
                <span className="sr-only">First page</span>
              </Button>

              <Button
                variant="outline"
                size="icon"
                className="h-8 w-8"
                onClick={() => onPageChange(currentPage - 1)}
                disabled={!canGoPrev}
              >
                <IconChevronLeft size={16} stroke={1.5} />
                <span className="sr-only">Previous page</span>
              </Button>

              <div className="flex items-center gap-1">
                {getPageNumbers().map((page, i) =>
                  page === "ellipsis" ? (
                    <span key={`ellipsis-${i}`} className="px-1.5 text-[13px] text-[var(--text-400)]">
                      …
                    </span>
                  ) : (
                    <Button
                      key={page}
                      variant={currentPage === page ? "default" : "outline"}
                      size="icon"
                      aria-current={currentPage === page ? "page" : undefined}
                      className={cn(
                        "h-8 w-8 text-[13px] tabular-nums",
                        currentPage === page && "bg-primary text-primary-foreground hover:bg-primary/90",
                      )}
                      onClick={() => onPageChange(page)}
                    >
                      {page}
                    </Button>
                  ),
                )}
              </div>

              <Button
                variant="outline"
                size="icon"
                className="h-8 w-8"
                onClick={() => onPageChange(currentPage + 1)}
                disabled={!canGoNext}
              >
                <IconChevronRight size={16} stroke={1.5} />
                <span className="sr-only">Next page</span>
              </Button>

              <Button
                variant="outline"
                size="icon"
                className="h-8 w-8"
                onClick={() => onPageChange(totalPages)}
                disabled={!canGoNext}
              >
                <IconChevronsRight size={16} stroke={1.5} />
                <span className="sr-only">Last page</span>
              </Button>
            </div>
          )}
        </div>
      </div>
    </nav>
  );
}
