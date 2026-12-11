"use client";

import { useEffect, useState } from "react";

/**
 * Whether a CSS media query currently matches, kept live as the window resizes.
 *
 * For choosing what to render by screen size, where CSS alone would mean rendering
 * both versions and hiding one: wasteful when each item draws a QR code. Starts
 * false (the server has no window) and settles on mount, so render the mobile layout
 * for the `false` case or accept one frame of the other.
 */
export function useMediaQuery(query: string): boolean {
  const [matches, setMatches] = useState(false);

  useEffect(() => {
    const mql = window.matchMedia(query);
    const update = () => setMatches(mql.matches);
    update();
    mql.addEventListener("change", update);
    return () => mql.removeEventListener("change", update);
  }, [query]);

  return matches;
}
