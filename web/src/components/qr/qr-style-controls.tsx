"use client";

import {
  designExtraFromStyles,
  effectiveErrorLevel,
  gradientColors,
  isQRColor,
  type QRStyles,
} from "./qr-style";

/**
 * Shared pieces of the QR design controls: the scan-contrast check, the logo
 * upload rules and the write-body mapping. The controls themselves are the tabbed
 * panel in qr-design-panel.tsx, used by the QR builder dialog in both its normal
 * and its attached (create-link) mode.
 *
 * Kept apart from the panel because the create-link dialog saves a design with
 * qrDesignBody without rendering any controls, and the two screens must not
 * disagree about which columns a design consists of.
 */

/** WCAG relative luminance of a #rgb or #rrggbb colour; null for anything else. */
function luminance(hex: string): number | null {
  const m = /^#?([0-9a-f]{3}|[0-9a-f]{6})$/i.exec((hex || "").trim());
  if (!m) return null;
  const h = m[1].length === 3 ? m[1].split("").map((c) => c + c).join("") : m[1];
  const [r, g, b] = [0, 2, 4].map((i) => {
    const v = parseInt(h.slice(i, i + 2), 16) / 255;
    return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

/**
 * How readable the code is against its background: the lowest contrast ratio
 * between any code colour (every gradient stop and both corner colours) and any
 * background colour (every stop of a background gradient), and whether the code
 * is lighter than the background. null when it cannot be judged: a transparent
 * background, or colours that are not plain hex.
 */
function scanContrast(styles: QRStyles): { ratio: number; inverted: boolean } | null {
  if (styles.bgTransparent) return null;
  const bgs = (styles.bgGradient ? styles.bgGradient.stops.map((s) => s.color) : [styles.bgColor])
    .map(luminance)
    .filter((l): l is number => l !== null);
  if (bgs.length === 0) return null;
  const colors = gradientColors(styles);
  const code = [
    ...(colors.length ? colors : [styles.fgColor]),
    ...(isQRColor(styles.cornerSquareColor) ? [styles.cornerSquareColor] : []),
    ...(isQRColor(styles.cornerDotColor) ? [styles.cornerDotColor] : []),
  ]
    .map(luminance)
    .filter((l): l is number => l !== null);
  if (code.length === 0) return null;
  let ratio = Infinity;
  for (const c of code) for (const b of bgs) ratio = Math.min(ratio, (Math.max(c, b) + 0.05) / (Math.min(c, b) + 0.05));
  return { ratio, inverted: code.some((c) => c > bgs[0]) };
}

/** The one-line scan warning shown under the preview. Renders nothing when fine. */
export function QRContrastNote({ styles }: { styles: QRStyles }) {
  const contrast = scanContrast(styles);
  let text: string | null = null;
  let warn = false;
  if (styles.bgTransparent) {
    text = "Transparent background. Print it on a surface that contrasts with the code.";
  } else if (contrast && contrast.ratio < 3) {
    text = `Low contrast (${contrast.ratio.toFixed(1)}:1). Some phone cameras won't read this code. Use a darker code colour or a lighter background.`;
    warn = true;
  } else if (contrast?.inverted) {
    text = "Light code on a dark background. Some older scanner apps can't read inverted codes.";
  }
  return (
    <div aria-live="polite">
      {text && (
        <p className={warn ? "text-[11.5px] leading-snug text-[var(--warning)]" : "text-[11.5px] leading-snug text-[var(--text-300)]"}>
          {text}
        </p>
      )}
    </div>
  );
}

/**
 * Logo limits. The server stores at most 256 KB of PNG, jpg, GIF or WebP
 * (qrMaxLogoBytes and normalizeQRLogo), because the list returns logos inline.
 * Uploads may be larger, and may be SVG: fitLogoDataUri redraws them as a PNG or
 * WebP that fits, so the rejection the server would give never happens.
 *
 * SVG never reaches the server as SVG: it can carry script, and the value is handed
 * to an image element for canvas compositing.
 */
const MAX_LOGO_BYTES = 256 * 1024;
const MAX_LOGO_UPLOAD_BYTES = 2 * 1024 * 1024;
const ALLOWED_LOGO_TYPES = ["image/png", "image/jpeg", "image/gif", "image/webp"];
export const ACCEPTED_LOGO_UPLOADS = [...ALLOWED_LOGO_TYPES, "image/svg+xml"];

/** Decoded size of a base64 data URI. */
function dataUriBytes(uri: string): number {
  const i = uri.indexOf(",");
  const b64 = i >= 0 ? uri.slice(i + 1) : uri;
  return Math.floor((b64.length * 3) / 4) - (b64.endsWith("==") ? 2 : b64.endsWith("=") ? 1 : 0);
}

const STORABLE_DATA_URI = /^data:image\/(png|jpeg|gif|webp);base64,/i;

/**
 * Returns a logo the server will store: the input itself when it already is one,
 * otherwise the image redrawn on a canvas as PNG, then WebP, at shrinking sizes
 * until it fits under MAX_LOGO_BYTES. 512px is already far more than a logo that
 * covers at most 30% of the code needs.
 */
export async function fitLogoDataUri(src: string): Promise<string> {
  if (STORABLE_DATA_URI.test(src) && dataUriBytes(src) <= MAX_LOGO_BYTES) return src;
  const img = new Image();
  img.src = src;
  await img.decode();
  // An SVG without width and height reports 0; draw it as a square.
  const w0 = img.naturalWidth || 512;
  const h0 = img.naturalHeight || 512;
  for (const type of ["image/png", "image/webp"]) {
    for (const px of [512, 384, 256, 192]) {
      const scale = px / Math.max(w0, h0);
      const w = Math.max(1, Math.round(w0 * scale));
      const h = Math.max(1, Math.round(h0 * scale));
      const c = document.createElement("canvas");
      c.width = w;
      c.height = h;
      const ctx = c.getContext("2d");
      if (!ctx) throw new Error("Could not read that image");
      ctx.drawImage(img, 0, 0, w, h);
      const out = c.toDataURL(type, 0.9);
      // toDataURL falls back to PNG when a type is unsupported; only accept what
      // was asked for, so the size check is about the real output.
      if (out.startsWith(`data:${type}`) && dataUriBytes(out) <= MAX_LOGO_BYTES) return out;
    }
  }
  throw new Error("That image is too detailed to use as a logo. Try a simpler or smaller file.");
}

/** Reads an uploaded logo file, checks it, and fits it to the storage limit. */
export async function logoFromFile(file: File): Promise<string> {
  if (!ACCEPTED_LOGO_UPLOADS.includes(file.type)) throw new Error("Logo must be a PNG, JPG, GIF, WebP or SVG image");
  if (file.size > MAX_LOGO_UPLOAD_BYTES) throw new Error("Logo must be 2 MB or smaller");
  const uri = await new Promise<string>((resolve, reject) => {
    const reader = new FileReader();
    reader.onerror = () => reject(new Error("Could not read that image"));
    reader.onload = () => resolve(String(reader.result));
    reader.readAsDataURL(file);
  });
  try {
    return await fitLogoDataUri(uri);
  } catch (e) {
    throw e instanceof Error && e.message.startsWith("That image") ? e : new Error("Could not read that image");
  }
}

/** True when a logo value is something the server will accept and store. */
function isPersistableLogo(v: string): boolean {
  if (!v) return false;
  return /^https?:\/\//i.test(v) || /^data:image\/(png|jpeg|gif|webp);base64,/i.test(v);
}

/**
 * The write body fields that carry a design, shared by every save path.
 *
 * Exists so the create-link dialog and the QR builder cannot disagree about which
 * columns a design consists of. dot_style and eye_style spent their whole existence
 * being returned by the API and written by nothing; that happened because the mapping
 * was retyped per call site.
 *
 * design_extra is always sent, so a save also clears the options that were turned
 * off. The error level is the one the code renders at (see
 * effectiveErrorLevel), so the stored record and the printed file agree.
 */
export function qrDesignBody(styles: QRStyles) {
  return {
    foreground_color: styles.fgColor,
    background_color: styles.bgColor,
    gradient_enabled: styles.enableGradient,
    gradient_start: styles.enableGradient ? styles.gradientStart : undefined,
    gradient_end: styles.enableGradient ? styles.gradientEnd : undefined,
    error_correction_level: effectiveErrorLevel(styles),
    quiet_zone: styles.quietZone,
    logo_size: styles.logoSize,
    dot_style: styles.dotStyle,
    eye_style: styles.cornerSquareStyle,
    logo_url: isPersistableLogo(styles.logoUrl) ? styles.logoUrl : undefined,
    design_extra: designExtraFromStyles(styles),
  };
}
