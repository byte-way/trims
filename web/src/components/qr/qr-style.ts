/**
 * Single source of truth for QR styling: the option unions, the defaults, the
 * mapping from a stored record, and the mapping from that state onto
 * qr-code-styling's options object.
 *
 * Every renderer (live preview, single download, bulk export, list thumbnail) goes
 * through buildQROptions, so a style the user picks is visible everywhere or
 * nowhere. Two renderers building options independently would drift apart, and the
 * difference would only show up in a printed batch.
 *
 * No runtime import of qr-code-styling here. The library is heavy and is pulled in
 * by dynamic import at the point of use; this module is pure data.
 */

import type { QRCodeRecord, QRDesignExtra } from "@/lib/api";

export type ErrorLevel = "L" | "M" | "Q" | "H";

/**
 * Module shapes. Not every value the library accepts: "extra-rounded"
 * bodies with "dot" corners is the combination that loses scan reliability fastest
 * at small print sizes, so this is the subset that stays readable.
 */
export type DotStyle = "square" | "rounded" | "dots" | "classy" | "classy-rounded" | "extra-rounded";
export type CornerSquareStyle = "square" | "dot" | "extra-rounded";
export type CornerDotStyle = "square" | "dot";
/** "circle" draws the code inside a round badge, with decorative dots outside the data area. */
export type QRShape = "square" | "circle";
type GradientType = "linear" | "radial";

/** A background gradient. Only presets set one; picking a solid colour clears it. */
interface QRBackgroundGradient {
  type: GradientType;
  /** Degrees. */
  rotation: number;
  stops: { offset: number; color: string }[];
}

export interface QRStyles {
  fgColor: string;
  bgColor: string;
  enableGradient: boolean;
  gradientStart: string;
  gradientEnd: string;
  /** Radial gradients read as a glow from the centre; linear as a sweep. */
  gradientType: GradientType;
  errorLevel: ErrorLevel;
  quietZone: number;
  logoUrl: string;
  logoSize: number;
  /**
   * Kept for the stored-record round trip only. Nothing renders at this size any
   * more: the preview is a fixed size set by its container and the download size is
   * its own field on the builder. Do not reintroduce it as a render input: a
   * "size" that means three different things per call site is how the download
   * ended up at 200px.
   */
  size: number;
  /** Body module shape. */
  dotStyle: DotStyle;
  /** The three large finder patterns: outer frame and inner pip, styled apart. */
  cornerSquareStyle: CornerSquareStyle;
  cornerDotStyle: CornerDotStyle;

  // Stored in design_extra (migration 085)
  // Everything below is what QR Studio offered and the builder did not. The flat
  // qr_codes columns have no room for it, so it travels as one object.
  shape: QRShape;
  /** Outer corner frame colour. "" follows the code colour. */
  cornerSquareColor: string;
  /** Corner centre colour. "" follows the frame colour. */
  cornerDotColor: string;
  /** Degrees. Linear gradients only. */
  gradientRotation: number;
  /** Optional third gradient stop between start and end. "" means two stops. */
  gradientMid: string;
  /** No background at all, for placing the code on artwork. */
  bgTransparent: boolean;
  bgGradient: QRBackgroundGradient | null;
  /** Space around the logo, in pixels at a 1000px render. */
  logoMargin: number;
  /** Colour of a plate behind the logo. "" means no plate. */
  logoBackground: string;
}

export const LOGO_SIZE_MIN = 10;
/** Matches QR Studio's cap: past 30% a logo hides more than error correction rebuilds. */
export const LOGO_SIZE_MAX = 30;
export const LOGO_MARGIN_MAX = 40;
export const QUIET_ZONE_MAX = 6;

export const DEFAULT_STYLES: QRStyles = {
  fgColor: "#000000",
  bgColor: "#FFFFFF",
  enableGradient: false,
  gradientStart: "#00D4AA",
  gradientEnd: "#3B82F6",
  gradientType: "linear",
  errorLevel: "M",
  quietZone: 2,
  logoUrl: "",
  logoSize: 24,
  size: 256,
  // Defaults stay square. A brand-new code should be the most scannable version of
  // itself; decoration is opt-in.
  dotStyle: "square",
  cornerSquareStyle: "square",
  cornerDotStyle: "square",
  shape: "square",
  cornerSquareColor: "",
  cornerDotColor: "",
  // 45 degrees is the angle every gradient was drawn at before it was adjustable.
  gradientRotation: 45,
  gradientMid: "",
  bgTransparent: false,
  bgGradient: null,
  logoMargin: 4,
  logoBackground: "",
};

/** Shape pickers, with the visual language each option produces. */
export const DOT_STYLES: { value: DotStyle; label: string }[] = [
  { value: "square", label: "Square" },
  { value: "rounded", label: "Rounded" },
  { value: "extra-rounded", label: "Soft" },
  { value: "dots", label: "Dots" },
  { value: "classy", label: "Classy" },
  { value: "classy-rounded", label: "Classy soft" },
];

export const CORNER_SQUARE_STYLES: { value: CornerSquareStyle; label: string }[] = [
  { value: "square", label: "Square" },
  { value: "extra-rounded", label: "Rounded" },
  { value: "dot", label: "Circle" },
];

export const CORNER_DOT_STYLES: { value: CornerDotStyle; label: string }[] = [
  { value: "square", label: "Square" },
  { value: "dot", label: "Circle" },
];

export const QR_SHAPES: { value: QRShape; label: string }[] = [
  { value: "square", label: "Square" },
  { value: "circle", label: "Circle" },
];

/**
 * The colour forms the renderers accept: #rgb, #rrggbb, #rrggbbaa, rgb() and
 * rgba(). The same rule as the QR service and the backend, so a value that passes
 * here is never refused on save. Presets use rgba() for translucent codes.
 */
const QR_COLOR = /^(#(?:[0-9a-f]{3}|[0-9a-f]{6}|[0-9a-f]{8})|rgba?\(\s*\d{1,3}\s*,\s*\d{1,3}\s*,\s*\d{1,3}\s*(?:,\s*(?:0|1|0?\.\d+)\s*)?\))$/i;

export function isQRColor(v: unknown): v is string {
  return typeof v === "string" && QR_COLOR.test(v.trim());
}

const finite = (v: unknown): v is number => typeof v === "number" && Number.isFinite(v);
const clamp = (v: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, v));
/** Whole degrees in 0-359. */
export const wrapDegrees = (v: number) => ((Math.round(v) % 360) + 360) % 360;

/**
 * The error correction a design renders at. A logo deletes the modules
 * under it, and L or M cannot rebuild that hole, so a code with a logo is held at
 * Q or above. QR Studio and the QR service apply the same rule.
 */
export function effectiveErrorLevel(styles: QRStyles): ErrorLevel {
  if (styles.logoUrl && (styles.errorLevel === "L" || styles.errorLevel === "M")) return "Q";
  return styles.errorLevel;
}

/** The dot gradient's colours, start to end; [] when the gradient is off. */
export function gradientColors(styles: QRStyles): string[] {
  if (!styles.enableGradient) return [];
  return isQRColor(styles.gradientMid)
    ? [styles.gradientStart, styles.gradientMid, styles.gradientEnd]
    : [styles.gradientStart, styles.gradientEnd];
}

function backgroundGradientFrom(v: QRDesignExtra["background_gradient"]): QRBackgroundGradient | null {
  if (!v || !Array.isArray(v.color_stops)) return null;
  const stops = v.color_stops
    .filter((s) => s && isQRColor(s.color))
    .map((s, i, all) => ({
      offset: finite(s.offset) ? clamp(s.offset, 0, 1) : all.length > 1 ? i / (all.length - 1) : 0,
      color: s.color.trim(),
    }));
  if (stops.length < 2 || stops.length > 5) return null;
  return { type: v.type === "radial" ? "radial" : "linear", rotation: finite(v.rotation) ? wrapDegrees(v.rotation) : 0, stops };
}

/** Maps a stored QR record onto style state. */
export function stylesFromRecord(qr: QRCodeRecord): QRStyles {
  const x: QRDesignExtra = qr.design_extra && typeof qr.design_extra === "object" ? qr.design_extra : {};
  // QR Studio's sync writes the word "transparent" into background_color.
  const transparentColumn = (qr.background_color ?? "").trim().toLowerCase() === "transparent";
  const extraColor = (v: unknown) => (isQRColor(v) ? v.trim() : "");
  return {
    fgColor: qr.foreground_color || qr.color || DEFAULT_STYLES.fgColor,
    bgColor: (!transparentColumn && qr.background_color) || DEFAULT_STYLES.bgColor,
    enableGradient: qr.gradient_enabled ?? DEFAULT_STYLES.enableGradient,
    gradientStart: qr.gradient_start || DEFAULT_STYLES.gradientStart,
    gradientEnd: qr.gradient_end || DEFAULT_STYLES.gradientEnd,
    errorLevel: (qr.error_correction_level as ErrorLevel) ?? DEFAULT_STYLES.errorLevel,
    quietZone: qr.quiet_zone ?? DEFAULT_STYLES.quietZone,
    logoUrl: qr.logo_url || DEFAULT_STYLES.logoUrl,
    logoSize: qr.logo_size ?? DEFAULT_STYLES.logoSize,
    // Render size is a download preference, not a stored property.
    size: DEFAULT_STYLES.size,
    // dot_style and eye_style have existed in the schema since the QR table was
    // created and the list endpoint always returned them, but nothing read or wrote
    // them. Validated against the option list rather than cast blindly: the columns
    // are free-form TEXT, and a value the renderer does not recognise draws nothing
    // at all: a blank tile instead of a QR code.
    dotStyle: (DOT_STYLES.some((d) => d.value === qr.dot_style)
      ? qr.dot_style
      : DEFAULT_STYLES.dotStyle) as DotStyle,
    cornerSquareStyle: (CORNER_SQUARE_STYLES.some((c) => c.value === qr.eye_style)
      ? qr.eye_style
      : DEFAULT_STYLES.cornerSquareStyle) as CornerSquareStyle,
    // Rows saved before design_extra have no centre style of their own: the centre
    // follows the frame only when the frame is a circle, which pairs better than
    // defaulting the two independently.
    cornerDotStyle: x.corner_dot_style === "dot" || x.corner_dot_style === "square"
      ? x.corner_dot_style
      : qr.eye_style === "dot" ? "dot" : DEFAULT_STYLES.cornerDotStyle,
    gradientType: x.gradient_type === "radial" ? "radial" : DEFAULT_STYLES.gradientType,
    shape: x.shape === "circle" ? "circle" : DEFAULT_STYLES.shape,
    cornerSquareColor: extraColor(x.corner_square_color),
    cornerDotColor: extraColor(x.corner_dot_color),
    gradientRotation: finite(x.gradient_rotation) ? wrapDegrees(x.gradient_rotation) : DEFAULT_STYLES.gradientRotation,
    gradientMid: extraColor(x.gradient_mid),
    bgTransparent: transparentColumn || x.background_transparent === true,
    bgGradient: backgroundGradientFrom(x.background_gradient),
    logoMargin: finite(x.logo_margin) ? clamp(Math.round(x.logo_margin), 0, LOGO_MARGIN_MAX) : DEFAULT_STYLES.logoMargin,
    logoBackground: extraColor(x.logo_background),
  };
}

/** The design_extra object for a save: the options with no flat column. */
export function designExtraFromStyles(s: QRStyles): QRDesignExtra {
  const out: QRDesignExtra = {
    // Always written: rows without it derive the centre from the frame.
    corner_dot_style: s.cornerDotStyle,
    logo_margin: clamp(Math.round(s.logoMargin), 0, LOGO_MARGIN_MAX),
  };
  if (s.shape === "circle") out.shape = "circle";
  if (isQRColor(s.cornerSquareColor)) out.corner_square_color = s.cornerSquareColor.trim();
  if (isQRColor(s.cornerDotColor)) out.corner_dot_color = s.cornerDotColor.trim();
  if (s.enableGradient) {
    out.gradient_type = s.gradientType;
    out.gradient_rotation = wrapDegrees(s.gradientRotation);
    if (isQRColor(s.gradientMid)) out.gradient_mid = s.gradientMid.trim();
  }
  if (s.bgTransparent) {
    out.background_transparent = true;
  } else if (s.bgGradient) {
    out.background_gradient = {
      type: s.bgGradient.type,
      rotation: wrapDegrees(s.bgGradient.rotation),
      color_stops: s.bgGradient.stops.map((st) => ({ offset: st.offset, color: st.color })),
    };
  }
  if (isQRColor(s.logoBackground)) out.logo_background = s.logoBackground.trim();
  return out;
}

/**
 * The CSS for the tile a code is shown on: its own background, or a checkerboard
 * when the background is transparent, so a transparent code does not look white.
 */
export function qrSurfaceStyle(styles: QRStyles): { backgroundColor?: string; backgroundImage?: string; backgroundSize?: string } {
  if (styles.bgTransparent) {
    return {
      backgroundImage: "repeating-conic-gradient(#e5e7eb 0% 25%, #ffffff 0% 50%)",
      backgroundSize: "16px 16px",
    };
  }
  return { backgroundColor: styles.bgColor };
}

/**
 * Structural shape of the subset of qr-code-styling options used here.
 *
 * Declared locally rather than imported so this module stays free of the library
 * at both runtime and type level. It is structurally assignable to the library's
 * Partial<Options>, so constructor call sites need no cast.
 */
interface QRRenderGradient {
  type: GradientType;
  rotation: number;
  colorStops: { offset: number; color: string }[];
}

export interface QRRenderOptions {
  width: number;
  height: number;
  type: "canvas" | "svg";
  shape: QRShape;
  data: string;
  margin: number;
  qrOptions: { errorCorrectionLevel: ErrorLevel };
  imageOptions: {
    crossOrigin: string;
    hideBackgroundDots: boolean;
    imageSize: number;
    margin: number;
  };
  dotsOptions: {
    type: DotStyle;
    color?: string;
    gradient?: QRRenderGradient;
  };
  backgroundOptions: { color: string; gradient?: QRRenderGradient };
  cornersSquareOptions: { type: CornerSquareStyle; color: string };
  cornersDotOptions: { type: CornerDotStyle; color: string };
  image?: string;
}

/** A typical QR is around this many modules across; used to scale the quiet zone. */
const NOMINAL_MODULE_COUNT = 33;

const RASTER_DATA_URI = /^data:image\/(png|jpeg|gif|webp);base64,[a-z0-9+/=\s]+$/i;
let plateMemo: { key: string; logo: string; uri: string } | null = null;

/**
 * The logo on a rounded plate, as an SVG wrapping the original image.
 *
 * qr-code-styling has no plate option; QR Studio's server draws one into its SVG
 * afterwards. Here the plate goes INTO the image instead, which keeps this module
 * synchronous: the cleared area is exactly the image box, so a plate that fills the
 * image covers the cleared modules and nothing else. The logo margin becomes the
 * padding between the plate's edge and the logo.
 *
 * Only an inline raster logo is wrapped. An SVG used as an image cannot load
 * external URLs, so an https logo keeps rendering without a plate rather than
 * vanishing. Both values reach the markup only after passing strict patterns.
 */
function platedLogo(logo: string, plate: string, logoMargin: number): string {
  if (!RASTER_DATA_URI.test(logo) || !isQRColor(plate)) return logo;
  const pad = Math.round(256 * (0.08 + (clamp(logoMargin, 0, LOGO_MARGIN_MAX) / LOGO_MARGIN_MAX) * 0.17));
  const key = `${plate.trim()}|${pad}|${logo.length}`;
  if (plateMemo && plateMemo.key === key && plateMemo.logo === logo) return plateMemo.uri;
  const inner = 256 - 2 * pad;
  const svg =
    `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="256" height="256" viewBox="0 0 256 256">` +
    `<rect width="256" height="256" rx="46" fill="${plate.trim()}"/>` +
    `<image x="${pad}" y="${pad}" width="${inner}" height="${inner}" preserveAspectRatio="xMidYMid meet" href="${logo}" xlink:href="${logo}"/>` +
    `</svg>`;
  const uri = `data:image/svg+xml;base64,${btoa(svg)}`;
  plateMemo = { key, logo, uri };
  return uri;
}

/**
 * Builds the render options for one QR code.
 *
 * Every scan-reliability decision in the product is concentrated here, which is the
 * point: a beautiful code that does not scan is worse than a plain one, and these
 * rules should not be re-derived per call site.
 */
export function buildQROptions({
  value,
  size,
  styles,
  renderAs = "canvas",
}: {
  value: string;
  size: number;
  styles: QRStyles;
  renderAs?: "canvas" | "svg";
}): QRRenderOptions {
  const colors = gradientColors(styles);
  const gradient: QRRenderGradient | null = colors.length >= 2
    ? {
        type: styles.gradientType,
        rotation: styles.gradientType === "linear" ? (wrapDegrees(styles.gradientRotation ?? 45) * Math.PI) / 180 : 0,
        colorStops: colors.map((color, i) => ({ offset: i / (colors.length - 1), color })),
      }
    : null;

  // Finder patterns take a solid colour even in gradient mode. A gradient running
  // through them lowers the contrast a scanner relies on to locate the code at
  // all, before it decodes anything. An explicit corner colour wins; the centre
  // follows the frame, as it does in QR Studio.
  const codeSolid = gradient ? styles.gradientStart : styles.fgColor;
  const frameColor = isQRColor(styles.cornerSquareColor) ? styles.cornerSquareColor.trim() : codeSolid;
  const centreColor = isQRColor(styles.cornerDotColor) ? styles.cornerDotColor.trim() : frameColor;

  const plate = styles.logoUrl && isQRColor(styles.logoBackground) && RASTER_DATA_URI.test(styles.logoUrl);
  const bg = styles.bgGradient;

  return {
    width: size,
    height: size,
    type: renderAs,
    shape: styles.shape === "circle" ? "circle" : "square",
    data: value || "https://trims.app",
    // Quiet zone is expressed in modules in the UI but pixels by the library, so it
    // scales with the render size. A fixed pixel margin would look generous at
    // 1024px and vanish at 36px, and the margin is what lets a scanner find the
    // code's edge, so it has to hold at every size the same code is rendered at.
    margin: Math.max(0, Math.round((styles.quietZone * size) / NOMINAL_MODULE_COUNT)),
    qrOptions: { errorCorrectionLevel: effectiveErrorLevel(styles) },
    imageOptions: {
      crossOrigin: "anonymous",
      // Clearing the modules behind the logo is what keeps a logo'd code scannable.
      // Overlaying without a cut-out corrupts the data underneath and leans entirely
      // on error correction to recover it.
      hideBackgroundDots: true,
      imageSize: Math.min(0.4, Math.max(0.1, styles.logoSize / 100)),
      // Scaled like the quiet zone, so the gap holds at every render size. With a
      // plate the gap is inside the plate instead (see platedLogo).
      margin: plate ? 0 : Math.round(((styles.logoMargin ?? DEFAULT_STYLES.logoMargin) * size) / 100) / 10,
    },
    dotsOptions: gradient
      ? { type: styles.dotStyle, gradient }
      : { type: styles.dotStyle, color: styles.fgColor },
    backgroundOptions: styles.bgTransparent
      ? { color: "transparent" }
      : bg && bg.stops.length >= 2
        ? {
            color: styles.bgColor,
            gradient: {
              type: bg.type,
              rotation: bg.type === "linear" ? (wrapDegrees(bg.rotation) * Math.PI) / 180 : 0,
              colorStops: bg.stops.map((s) => ({ offset: s.offset, color: s.color })),
            },
          }
        : { color: styles.bgColor },
    cornersSquareOptions: { type: styles.cornerSquareStyle, color: frameColor },
    cornersDotOptions: { type: styles.cornerDotStyle, color: centreColor },
    image: styles.logoUrl ? (plate ? platedLogo(styles.logoUrl, styles.logoBackground, styles.logoMargin) : styles.logoUrl) : undefined,
  };
}
