"use client";

import { useState } from "react";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";
import { IconLoader2 } from "@tabler/icons-react";

interface ConfirmationDialogProps {
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  title: string;
  description: React.ReactNode;
  confirmLabel?: string;
  cancelLabel?: string;
  variant?: "default" | "destructive";
  onConfirm: () => void | Promise<void>;
  onCancel?: () => void;
  requiresConfirmation?: string; // If set, user must type this to confirm
  children?: React.ReactNode;
}

export function ConfirmationDialog({
  open,
  onOpenChange,
  title,
  description,
  confirmLabel = "Confirm",
  cancelLabel = "Cancel",
  variant = "default",
  onConfirm,
  onCancel,
  requiresConfirmation,
  children,
}: ConfirmationDialogProps) {
  const [isLoading, setIsLoading] = useState(false);
  const [confirmInput, setConfirmInput] = useState("");
  // Uncontrolled use (trigger passed as children) keeps its own open state,
  // because the confirm button does not close the dialog by itself.
  const [internalOpen, setInternalOpen] = useState(false);
  const isControlled = open !== undefined;
  const isOpen = isControlled ? open : internalOpen;

  const canConfirm = !requiresConfirmation || confirmInput === requiresConfirmation;

  const setOpen = (next: boolean) => {
    // Escape / overlay must not close the dialog while the action is running.
    if (!next && isLoading) return;
    if (!next) setConfirmInput("");
    if (!isControlled) setInternalOpen(next);
    onOpenChange?.(next);
  };

  // Radix closes an AlertDialog as soon as Action is clicked, which hid the
  // spinner and dropped errors from async onConfirm handlers. Keep the dialog
  // open until onConfirm settles; on failure it stays open so the user can
  // retry or cancel (the caller shows the error message).
  const handleConfirm = async (e: React.MouseEvent) => {
    e.preventDefault();
    if (isLoading || !canConfirm) return;
    setIsLoading(true);
    let ok = false;
    try {
      await onConfirm();
      ok = true;
    } catch {
      ok = false;
    } finally {
      setIsLoading(false);
    }
    if (ok) {
      setConfirmInput("");
      if (!isControlled) setInternalOpen(false);
      onOpenChange?.(false);
    }
  };

  const handleCancel = () => {
    onCancel?.();
  };

  const content = (
    <AlertDialogContent>
      <AlertDialogHeader>
        <AlertDialogTitle>{title}</AlertDialogTitle>
        <AlertDialogDescription className="text-muted-foreground">
          {description}
        </AlertDialogDescription>
      </AlertDialogHeader>

      {requiresConfirmation && (
        <div className="space-y-2 py-2">
          <p className="text-sm text-muted-foreground">
            Type <span className="font-mono font-semibold text-foreground">{requiresConfirmation}</span> to confirm:
          </p>
          <Input
            value={confirmInput}
            onChange={(e) => setConfirmInput(e.target.value)}
            placeholder={requiresConfirmation}
            aria-label={`Type ${requiresConfirmation} to confirm`}
            className="font-mono"
            autoComplete="off"
          />
        </div>
      )}

      <AlertDialogFooter>
        <AlertDialogCancel onClick={handleCancel} disabled={isLoading}>
          {cancelLabel}
        </AlertDialogCancel>
        <AlertDialogAction
          onClick={handleConfirm}
          disabled={!canConfirm || isLoading}
          className={cn(
            variant === "destructive" &&
              "bg-destructive text-destructive-foreground hover:bg-destructive/90"
          )}
        >
          {isLoading && <IconLoader2 size={16} stroke={1.5} className="mr-2 animate-spin" />}
          {confirmLabel}
        </AlertDialogAction>
      </AlertDialogFooter>
    </AlertDialogContent>
  );

  if (children) {
    return (
      <AlertDialog open={isOpen} onOpenChange={setOpen}>
        <AlertDialogTrigger asChild>{children}</AlertDialogTrigger>
        {content}
      </AlertDialog>
    );
  }

  return (
    <AlertDialog open={isOpen} onOpenChange={setOpen}>
      {content}
    </AlertDialog>
  );
}
