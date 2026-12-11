"use client";

import { useEffect } from "react";
import { Button } from "@/components/ui/button";

export default function Error({
  error,
  reset,
}: {
  error: Error & { digest?: string };
  reset: () => void;
}) {
  useEffect(() => {
    console.error(error);
  }, [error]);

  return (
    <div className="flex h-[calc(100vh-4rem)] flex-col items-center justify-center gap-4 text-center">
      <div className="space-y-2">
        <h1 className="text-4xl font-bold tracking-tight">Something went wrong!</h1>
        <p className="text-muted-foreground">
          An unexpected error occurred. We've been notified.
        </p>
      </div>
      <Button onClick={reset} className="gap-2 bg-primary hover:bg-primary/90 text-primary-foreground">
        Try again
      </Button>
    </div>
  );
}
