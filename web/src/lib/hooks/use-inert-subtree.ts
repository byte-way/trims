"use client";

import { useEffect, useRef } from "react";

/**
 * Marks a subtree inert so it leaves the tab order.
 *
 * Used for the blurred preview behind a plan lock. The preview is decorative,
 * but it still contains real buttons, switches and inputs.
 * `pointer-events-none` stops the mouse and not the keyboard, which would let
 * someone tab into controls they can neither see nor use.
 *
 * React 18 has no `inert` prop, so the attribute is set directly. Browsers that
 * don't support `inert` ignore it and fall back to the pointer-events
 * behaviour.
 */
export function useInertSubtree<T extends HTMLElement>() {
  const ref = useRef<T>(null);
  useEffect(() => {
    ref.current?.setAttribute("inert", "");
  }, []);
  return ref;
}
