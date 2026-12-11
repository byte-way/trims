"use client";

import { useEffect, useRef } from "react";
import { buildQROptions, type QRStyles } from "./qr-style";

/**
 * QR renderer backed by qr-code-styling, which draws the gradients, module shapes
 * and corner shapes the UI offers.
 *
 * The library is imperative, so one instance is created and updated through an
 * effect; recreating it on every change would flicker and leak canvases. It is
 * loaded with a dynamic import to keep it out of the main bundle. Options come
 * from buildQROptions, shared with the download and the bulk export, so the
 * preview matches the file.
 */

export type StyledQRProps = {
  value: string;
  size: number;
  styles: QRStyles;
  /**
   * Canvas for the large preview, SVG for small sizes: the library ignores
   * devicePixelRatio, so a small canvas looks soft on a retina display.
   */
  renderAs?: "canvas" | "svg";
  className?: string;
};

export function StyledQR({ value, size, styles, renderAs = "canvas", className }: StyledQRProps) {
  const host = useRef<HTMLDivElement>(null);
  // Instance and the constructor are both held across renders. `unknown` rather
  // than `any` so nothing accidental leaks out of this file.
  const instance = useRef<{ update: (o: unknown) => void; append: (el: HTMLElement) => void } | null>(null);
  const disposed = useRef(false);

  useEffect(() => {
    disposed.current = false;
    return () => {
      disposed.current = true;
    };
  }, []);

  // Serialised so a new object with the same values does not redraw on every
  // keystroke; the builder rebuilds `styles` on every setState.
  const optionsKey = JSON.stringify({ value, size, renderAs, styles });

  useEffect(() => {
    let cancelled = false;
    const options = buildQROptions({ value, size, styles, renderAs });

    (async () => {
      if (!instance.current) {
        const mod = await import("qr-code-styling");
        if (cancelled || disposed.current || !host.current) return;
        const Ctor = mod.default as unknown as new (o: unknown) => {
          update: (o: unknown) => void;
          append: (el: HTMLElement) => void;
        };
        instance.current = new Ctor(options);
        // Clear first: React can re-run this effect after a fast refresh and the
        // library appends rather than replaces, which stacks duplicate canvases.
        host.current.innerHTML = "";
        instance.current.append(host.current);
        return;
      }
      instance.current.update(options);
    })();

    return () => {
      cancelled = true;
    };
    // optionsKey covers every input; the others are read inside and are stable
    // relative to it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [optionsKey]);

  return <div ref={host} className={className} aria-label="QR code preview" role="img" />;
}
