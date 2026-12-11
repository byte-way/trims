import { useState, useCallback } from "react";

export function useCopy(resetDelay: number = 2000): {
  copied: boolean;
  copy: (text: string) => Promise<void>;
} {
  const [copied, setCopied] = useState(false);

  const copy = useCallback(
    async (text: string) => {
      try {
        await navigator.clipboard.writeText(text);
        setCopied(true);
        setTimeout(() => setCopied(false), resetDelay);
      } catch (error) {
        // Fail on copy error
      }
    },
    [resetDelay]
  );

  return { copied, copy };
}
