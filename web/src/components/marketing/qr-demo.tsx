"use client";

import { useEffect, useRef, useState } from "react";
import type { QRDemo } from "./qr-demos";

/**
 * qr-code-styling options for one homepage sample. Every colour comes from the
 * sample's own data, which the contrast guard checks; nothing here may read a theme
 * token, or a code could vanish in one theme (scripts/check-qr-plate-contrast.mjs).
 */
function demoOptions(d: QRDemo, value: string, size: number) {
  const gradient = d.colors.length >= 2
    ? {
        type: "linear" as const,
        rotation: Math.PI / 4,
        colorStops: d.colors.map((color, i) => ({ offset: i / (d.colors.length - 1), color })),
      }
    : undefined;
  return {
    width: size,
    height: size,
    type: "svg" as const,
    shape: d.shape,
    data: value,
    margin: Math.round(size * 0.04),
    qrOptions: { errorCorrectionLevel: "M" as const },
    // roundSize off: it floors each module to whole pixels, and at thumbnail sizes
    // that is zero pixels: an empty tile.
    dotsOptions: gradient
      ? { type: d.dots, gradient, roundSize: false }
      : { type: d.dots, color: d.colors[0], roundSize: false },
    cornersSquareOptions: { type: d.corner, color: d.cornerColor },
    cornersDotOptions: { type: d.cornerDot, color: d.cornerDotColor },
    backgroundOptions: { color: d.background },
  };
}

/**
 * A styled sample QR, drawn in the browser with the same library the product uses.
 * Drawn only once it scrolls into view, and loaded on demand, so the library stays
 * out of the homepage's first load. Until then the tile shows the sample's own
 * background.
 */
export function DemoQR({ design, value = "https://trims.app/", size, label }: {
  design: QRDemo;
  value?: string;
  size: number;
  /** Accessible name. Without one the image is decorative. */
  label?: string;
}) {
  const host = useRef<HTMLDivElement>(null);
  const inst = useRef<{ update: (o: unknown) => void; append: (el: HTMLElement) => void } | null>(null);
  const [visible, setVisible] = useState(() => typeof IntersectionObserver === "undefined");
  const key = JSON.stringify(design) + value + size;

  useEffect(() => {
    if (visible || !host.current) return;
    const io = new IntersectionObserver((entries) => {
      if (entries.some((e) => e.isIntersecting)) {
        setVisible(true);
        io.disconnect();
      }
    }, { rootMargin: "200px" });
    io.observe(host.current);
    return () => io.disconnect();
  }, [visible]);

  useEffect(() => {
    if (!visible) return;
    let cancelled = false;
    const opts = demoOptions(design, value, size);
    (async () => {
      if (!inst.current) {
        const mod = await import("qr-code-styling");
        if (cancelled || !host.current) return;
        const Ctor = mod.default as unknown as new (o: unknown) => {
          update: (o: unknown) => void;
          append: (el: HTMLElement) => void;
        };
        inst.current = new Ctor(opts);
        host.current.innerHTML = "";
        inst.current.append(host.current);
        return;
      }
      inst.current.update(opts);
    })();
    return () => { cancelled = true; };
    // key covers every input.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, visible]);

  return (
    <div
      ref={host}
      role={label ? "img" : undefined}
      aria-label={label}
      aria-hidden={label ? undefined : true}
      className="flex items-center justify-center overflow-hidden [&>svg]:h-full [&>svg]:w-full"
      style={{ width: size, height: size, backgroundColor: design.background }}
    />
  );
}
