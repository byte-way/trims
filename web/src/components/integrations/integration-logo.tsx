"use client";

import { memo, useState } from "react";
import { IconAppWindow } from "@tabler/icons-react";
import { cn } from "@/lib/utils";
import { logoFor, brandColorFor } from "@/lib/integrations/catalogue";

/**
 * Renders the official colourful brand mark inside a rounded tile with a
 * subtle brand-tinted background. Falls back to a generic icon when no
 * logo mapping exists or the image fails to load.
 */
export const IntegrationLogo = memo(function IntegrationLogo({
  slug,
  name,
  size = "md",
  className,
}: {
  slug: string;
  name: string;
  size?: "sm" | "md" | "lg" | "xl";
  className?: string;
}) {
  const url = logoFor(slug);
  const brandColor = brandColorFor(slug);
  const [errored, setErrored] = useState(false);

  const tileClass = {
    sm: "h-8 w-8 rounded-lg",
    md: "h-11 w-11 rounded-xl",
    lg: "h-14 w-14 rounded-xl",
    xl: "h-20 w-20 rounded-2xl",
  }[size];

  const imgClass = {
    sm: "h-4 w-4",
    md: "h-[22px] w-[22px]",
    lg: "h-7 w-7",
    xl: "h-10 w-10",
  }[size];

  // Create a subtle brand-tinted background
  const tileStyle = brandColor && url && !errored
    ? { backgroundColor: `${brandColor}12`, borderColor: `${brandColor}25` }
    : undefined;

  return (
    <div
      className={cn(
        "flex items-center justify-center shrink-0 border bg-[var(--bg-overlay)] border-[var(--border-subtle)]",
        tileClass,
        className,
      )}
      style={tileStyle}
    >
      {url && !errored ? (
        // eslint-disable-next-line @next/next/no-img-element
        <img
          src={url}
          alt={`${name} logo`}
          loading="lazy"
          className={cn("object-contain drop-shadow-sm", imgClass)}
          onError={() => setErrored(true)}
        />
      ) : (
        <IconAppWindow className={cn("text-[var(--text-200)]", imgClass)} />
      )}
    </div>
  );
});
