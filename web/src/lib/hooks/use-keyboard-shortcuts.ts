"use client";

import { useEffect, useCallback } from "react";

export interface KeyboardShortcut {
  key: string;
  meta?: boolean;
  ctrl?: boolean;
  shift?: boolean;
  alt?: boolean;
  preventDefault?: boolean;
  description: string;
  action: () => void;
}

/**
 * useKeyboardShortcuts - Hook for registering global keyboard shortcuts
 *
 * @param shortcuts Array of keyboard shortcut definitions
 * @param enabled Whether shortcuts are active (default: true)
 *
 * @example
 * ```tsx
 * useKeyboardShortcuts([
 *   { key: "k", meta: true, action: () => setCommandOpen(true), description: "Open command palette" },
 *   { key: "n", meta: true, action: () => createNewLink(), description: "Create new link" },
 * ]);
 * ```
 */
function useKeyboardShortcuts(shortcuts: KeyboardShortcut[], enabled = true) {
  const handleKeyDown = useCallback(
    (e: KeyboardEvent) => {
      if (!enabled) return;

      // Skip if user is typing in an input/textarea
      const target = e.target as HTMLElement;
      if (
        target instanceof HTMLInputElement ||
        target instanceof HTMLTextAreaElement ||
        target instanceof HTMLSelectElement ||
        target.isContentEditable
      ) {
        // Allow Escape even when typing
        if (e.key !== "Escape") return;
      }

      for (const shortcut of shortcuts) {
        const keyMatch = e.key.toLowerCase() === shortcut.key.toLowerCase();
        const metaMatch = shortcut.meta ? e.metaKey || e.ctrlKey : !(e.metaKey || e.ctrlKey);
        const ctrlMatch = shortcut.ctrl ? e.ctrlKey : !e.ctrlKey;
        const shiftMatch = shortcut.shift ? e.shiftKey : !e.shiftKey;
        const altMatch = shortcut.alt ? e.altKey : !e.altKey;

        if (keyMatch && metaMatch && ctrlMatch && shiftMatch && altMatch) {
          if (shortcut.preventDefault !== false) {
            e.preventDefault();
          }
          shortcut.action();
          break; // Only trigger first matching shortcut
        }
      }
    },
    [shortcuts, enabled]
  );

  useEffect(() => {
    document.addEventListener("keydown", handleKeyDown);
    return () => document.removeEventListener("keydown", handleKeyDown);
  }, [handleKeyDown]);
}

/**
 * Common shortcuts preset for the TRIMS dashboard
 */
export function useDashboardShortcuts({
  onCommandPalette,
  onNewLink,
  onNewCampaign,
  onRefresh,
  onSearch,
  onShortcutsGuide,
}: {
  onCommandPalette?: () => void;
  onNewLink?: () => void;
  onNewCampaign?: () => void;
  onRefresh?: () => void;
  onSearch?: () => void;
  onShortcutsGuide?: () => void;
}) {
  const shortcuts: KeyboardShortcut[] = [];

  if (onCommandPalette) {
    shortcuts.push({
      key: "k",
      meta: true,
      description: "Open command palette",
      action: onCommandPalette,
    });
  }

  if (onShortcutsGuide) {
    shortcuts.push({
      key: "?",
      shift: true,
      description: "Show keyboard shortcuts",
      action: onShortcutsGuide,
    });
  }

  if (onNewLink) {
    shortcuts.push({
      key: "n",
      description: "Create new link",
      action: onNewLink,
    });
  }

  if (onNewCampaign) {
    shortcuts.push({
      key: "c",
      meta: true,
      shift: true,
      description: "Create new campaign",
      action: onNewCampaign,
    });
  }

  if (onRefresh) {
    shortcuts.push({
      key: "r",
      meta: true,
      description: "Refresh data",
      action: onRefresh,
    });
  }

  if (onSearch) {
    shortcuts.push({
      key: "f",
      meta: true,
      description: "Search / filter",
      action: onSearch,
    });
  }

  // No Cmd/Ctrl+1/2/3 or Cmd/Ctrl+, shortcuts: they would override the
  // browser's tab switching and preferences, and page navigation already has
  // the "G then X" sequences handled in the command palette.

  useKeyboardShortcuts(shortcuts);
}

