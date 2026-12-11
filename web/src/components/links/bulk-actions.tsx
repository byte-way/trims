"use client";

import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { IconArchive, IconArchiveOff, IconTag, IconTrash, IconX } from "@tabler/icons-react";
import { motion, AnimatePresence } from "framer-motion";

interface BulkActionsProps {
  count: number;
  onClear: () => void;
  onDelete: () => void;
  /** Omit to hide the Archive action (e.g. on the Archived tab). */
  onArchive?: () => void;
  /** Shown only when provided (the Archived tab). */
  onUnarchive?: () => void;
  onAddTags?: () => void;
}

export function BulkActionsBar({ count, onClear, onDelete, onArchive, onUnarchive, onAddTags }: BulkActionsProps) {
  return (
    <AnimatePresence>
      {count > 0 && (
        <motion.div
          initial={{ opacity: 0, y: 8 }}
          animate={{ opacity: 1, y: 0 }}
          exit={{ opacity: 0, y: 8 }}
          className="fixed inset-x-3 bottom-20 z-50 md:inset-x-auto md:bottom-6 md:left-1/2 md:-translate-x-1/2"
        >
          <div className="flex flex-wrap items-center justify-center gap-1.5 rounded-xl border border-border bg-card/95 px-3 py-2 shadow-xl backdrop-blur-lg md:flex-nowrap md:gap-2 md:px-4 md:py-2.5">
            <Badge variant="secondary" className="font-semibold tabular-nums">
              {count} selected
            </Badge>

            <div className="h-4 w-px bg-border mx-1" />

            {onAddTags && (
              <Button variant="ghost" size="sm" className="h-9 gap-1.5 px-2.5 text-xs md:h-7" onClick={onAddTags}>
                <IconTag size={14} stroke={1.5} /> Tags
              </Button>
            )}
            {onArchive && (
              <Button variant="ghost" size="sm" className="h-9 gap-1.5 px-2.5 text-xs md:h-7" onClick={onArchive}
                title="Archived links keep redirecting. Delete a link to stop it.">
                <IconArchive size={14} stroke={1.5} /> Archive
              </Button>
            )}
            {onUnarchive && (
              <Button variant="ghost" size="sm" className="h-9 gap-1.5 px-2.5 text-xs md:h-7" onClick={onUnarchive}>
                <IconArchiveOff size={14} stroke={1.5} /> Unarchive
              </Button>
            )}

            <div className="mx-0.5 hidden h-4 w-px bg-border sm:block" />

            <Button variant="ghost" size="sm" className="h-9 gap-1.5 px-2.5 text-xs text-[var(--danger)] hover:bg-red-500/10 hover:text-[var(--danger)] md:h-7"
              onClick={onDelete}>
              <IconTrash size={14} stroke={1.5} /> Delete
            </Button>

            <button onClick={onClear}
              aria-label="Clear selection"
              className="ml-0.5 rounded-md p-2 text-muted-foreground transition-colors hover:bg-secondary hover:text-foreground">
              <IconX size={14} stroke={1.5} />
            </button>
          </div>
        </motion.div>
      )}
    </AnimatePresence>
  );
}
