"use client";

import {
  DialogClose,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

interface ShortcutItem {
  shortcut: string;
  description: string;
}

interface ShortcutCategory {
  title: string;
  items: ShortcutItem[];
}

interface KeyboardShortcutsModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

// Only what is bound. The handlers live in
// components/layout/command-palette.tsx (single keys, G sequences, Cmd/Ctrl+K)
// and app/(dashboard)/layout.tsx (?). Keep the three in step.
const SHORTCUTS: ShortcutCategory[] = [
  {
    title: "Navigation",
    items: [
      { shortcut: "G then D", description: "Dashboard" },
      { shortcut: "G then L", description: "Links" },
      { shortcut: "G then A", description: "Analytics" },
      { shortcut: "G then C", description: "Campaigns" },
      { shortcut: "G then Q", description: "QR Codes" },
      { shortcut: "G then T", description: "Team" },
      { shortcut: "G then S", description: "Settings" },
    ],
  },
  {
    title: "Actions",
    items: [
      { shortcut: "N", description: "New link" },
      { shortcut: "Q", description: "QR Codes" },
      { shortcut: "Cmd+K", description: "Command palette" },
      { shortcut: "/", description: "Search" },
      { shortcut: "?", description: "This shortcuts guide" },
      { shortcut: "Escape", description: "Close modal / sheet" },
    ],
  },
  {
    title: "Search",
    items: [
      { shortcut: "/", description: "Search this page (or everything)" },
      { shortcut: "F", description: "Search everything" },
    ],
  },
];

const IS_MAC = typeof navigator !== "undefined" && /Mac|iPhone|iPad|iPod/i.test(navigator.platform || navigator.userAgent);

/** "Cmd" is a Mac key; everyone else presses Ctrl for the same shortcut. */
function displayKey(key: string): string {
  return key === "Cmd" && !IS_MAC ? "Ctrl" : key;
}

function ShortcutKey({ children }: { children: string }) {
  return (
    <kbd className="inline-flex min-w-8 items-center justify-center rounded-md border border-border bg-muted px-2 py-1 text-xs font-medium text-muted-foreground shadow-sm">
      {children}
    </kbd>
  );
}

function renderShortcut(shortcut: string) {
  return shortcut.split(" then ").map((part, index, parts) => (
    <span key={`${shortcut}-${part}-${index}`} className="flex items-center gap-1">
      <span className="flex items-center gap-1">
        {part.split("+").map(displayKey).map((key) => (
          <ShortcutKey key={`${part}-${key}`}>{key}</ShortcutKey>
        ))}
      </span>
      {index < parts.length - 1 && <span className="text-xs text-muted-foreground">then</span>}
    </span>
  ));
}

export function KeyboardShortcutsModal({ open, onOpenChange }: KeyboardShortcutsModalProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>Keyboard Shortcuts</DialogTitle>
          <DialogDescription>
            Quick keyboard shortcuts to navigate and use Trims faster.
          </DialogDescription>
        </DialogHeader>
        <div className="grid gap-4 py-4 md:grid-cols-2">
          {SHORTCUTS.map((category) => (
            <div key={category.title} className="rounded-xl border border-border/60 bg-card p-4">
              <h4 className="mb-3 text-sm font-medium">{category.title}</h4>
              <div className="space-y-3">
                {category.items.map((item) => (
                  <div
                    key={item.shortcut}
                    className="flex items-center justify-between gap-4 text-sm"
                  >
                    <span className="text-muted-foreground">{item.description}</span>
                    <div className="flex flex-wrap items-center justify-end gap-1">
                      {renderShortcut(item.shortcut)}
                    </div>
                  </div>
                ))}
              </div>
            </div>
          ))}
        </div>
        <div className="flex justify-end">
          <DialogClose asChild>
            <Button variant="outline">Close</Button>
          </DialogClose>
        </div>
      </DialogContent>
    </Dialog>
  );
}
