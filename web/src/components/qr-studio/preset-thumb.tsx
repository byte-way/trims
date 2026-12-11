"use client";

import { useEffect, useRef, useState } from "react";
import { toLibraryOptions, type BrandLogo, type QRDesign } from "@/lib/qr-studio";

/**
 * Client-side mini QR for preset cards. Drawn in the browser with the same
 * qr-code-styling library the server uses, so a grid of cards costs no server
 * renders. The image the user downloads is always the server's verified render.
 *
 * Drawn only once the card scrolls into view: the catalogue is over forty presets,
 * and drawing every one when a gallery opens stalls the dialog it opens in.
 */
export function PresetThumb({
  design, value, size = 88, brandLogos,
}: { design: QRDesign; value: string; size?: number; brandLogos: BrandLogo[] }) {
  const host = useRef<HTMLDivElement>(null);
  const inst = useRef<{ update: (o: unknown) => void; append: (el: HTMLElement) => void } | null>(null);
  const key = JSON.stringify(design) + value + size + brandLogos.length;
  const [visible, setVisible] = useState(() => typeof IntersectionObserver === "undefined");

  useEffect(() => {
    if (visible || !host.current) return;
    const io = new IntersectionObserver((entries) => {
      if (entries.some((e) => e.isIntersecting)) {
        setVisible(true);
        io.disconnect();
      }
    }, { rootMargin: "120px" });
    io.observe(host.current);
    return () => io.disconnect();
  }, [visible]);

  useEffect(() => {
    if (!visible) return;
    let cancelled = false;
    const opts = toLibraryOptions(design, value, size, brandLogos);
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
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, visible]);

  return (
    <div
      ref={host}
      aria-hidden="true"
      className="flex items-center justify-center [&>svg]:h-full [&>svg]:w-full"
      style={{ width: size, height: size }}
    />
  );
}
