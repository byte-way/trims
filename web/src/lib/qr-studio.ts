// QR Studio client: the design model, API calls, and the mapping onto
// qr-code-styling for client-side preset thumbnails.
//
// The design is kept in the public API's snake_case shape end to end. The studio
// sends it unchanged to POST /api/qr/{code} (preview/download) and PUT
// /api/qr/{code}/design (save), and the preset catalogue arrives in the same
// shape, so there is no second option model to drift from the server's.

import { apiFetch, ApiError } from "@/lib/api";
import { backendUrl } from "@/lib/backend";
import {
  effectiveErrorLevel,
  gradientColors,
  isQRColor,
  wrapDegrees,
  type QRStyles,
} from "@/components/qr/qr-style";

type DotStyle = "square" | "dots" | "rounded" | "extra-rounded" | "classy" | "classy-rounded";
type CornerSquareStyle = "dot" | "square" | "extra-rounded";
type CornerDotStyle = "dot" | "square";
type QRShape = "square" | "circle";
type ECLevel = "L" | "M" | "Q" | "H";
export type QRFormat = "png" | "svg" | "webp" | "jpeg";

interface ColorStop { offset: number; color: string }
export interface QRGradient { type: "linear" | "radial"; rotation: number; color_stops: ColorStop[] }

export interface QRDesign {
  preset?: string;
  primary_color?: string;
  secondary_color?: string;
  size?: number;
  margin?: number;
  shape?: QRShape;
  error_correction?: ECLevel;
  dot_style?: DotStyle;
  dot_color?: string;
  dot_gradient?: QRGradient | null;
  corner_square_style?: CornerSquareStyle;
  corner_square_color?: string;
  corner_dot_style?: CornerDotStyle;
  corner_dot_color?: string;
  background_color?: string;
  background_gradient?: QRGradient | null;
  background_transparent?: boolean;
  /** data: URI of an upload, an https URL, or "saved" for the link's stored logo. */
  logo_url?: string;
  brand_logo?: string;
  logo_size?: number;
  logo_margin?: number;
  /** Hex colour, or "transparent". */
  logo_background?: string;
  format?: QRFormat;
  scale?: number;
}

const LOGO_MIN = 0.1;
/** Matches the server cap; past this a logo hides more than error correction can rebuild. */
const LOGO_MAX = 0.3;

interface PresetEntry {
  id: string;
  label: string;
  /** One of the catalogue's `groups` ids; the catalogue may add groups. */
  group: "social" | "style" | "creative" | "business" | (string & {});
  inverted: boolean;
  dynamic: boolean;
  design: QRDesign;
}

export interface BrandLogo { id: string; label: string; data_uri: string }

export interface PresetCatalogue {
  groups: { id: string; label: string }[];
  presets: PresetEntry[];
  brand_logos: BrandLogo[];
}

export interface SavedDesignResponse {
  design: QRDesign | null;
  saved: boolean;
  has_logo: boolean;
  scan_url: string;
  short_code: string;
  slug: string;
  image_url: string;
  updated_at?: string;
  /** True when no Studio design is saved and this one was built from the QR Codes page record. */
  derived?: boolean;
}

export interface CustomPreset {
  id: string;
  name: string;
  design: QRDesign;
  has_logo: boolean;
  created_at: string;
}

export interface QRAnalytics {
  days: number;
  scans: number;
  unique_scans: number;
  clicks: number;
  scan_share: number;
  devices: { key: string; count: number }[];
  device_split: { mobile: number; desktop: number; other: number };
  os: { key: string; count: number }[];
  countries: { key: string; count: number }[];
  series: { date: string; scans: number; clicks: number }[];
  scan_url: string;
}

const enc = encodeURIComponent;

export const qrStudioApi = {
  presets: () => apiFetch<PresetCatalogue>("/api/qr/presets"),
  design: (code: string) => apiFetch<SavedDesignResponse>(`/api/qr/${enc(code)}/design`),
  saveDesign: (code: string, design: QRDesign) =>
    apiFetch<{ success: boolean }>(`/api/qr/${enc(code)}/design`, { method: "PUT", body: JSON.stringify(design) }),
  resetDesign: (code: string) =>
    apiFetch<{ success: boolean }>(`/api/qr/${enc(code)}/design`, { method: "DELETE" }),
  analytics: (code: string, days: number) =>
    apiFetch<QRAnalytics>(`/api/qr/${enc(code)}/analytics?days=${days}`),
  customPresets: (workspaceId: string) =>
    apiFetch<{ presets: CustomPreset[] }>(`/api/qr/presets/custom?workspace=${enc(workspaceId)}`),
  saveCustomPreset: (workspaceId: string, name: string, design: QRDesign) =>
    apiFetch<CustomPreset>("/api/qr/presets/custom", {
      method: "POST",
      body: JSON.stringify({ workspace_id: workspaceId, name, design }),
    }),
  customPresetLogo: (id: string) =>
    apiFetch<{ logo_url: string | null }>(`/api/qr/presets/custom/${enc(id)}/logo`),
  deleteCustomPreset: (id: string) =>
    apiFetch<{ success: boolean }>(`/api/qr/presets/custom/${enc(id)}`, { method: "DELETE" }),

  /**
   * Server render: the same pipeline that verifies scannability. Returns the
   * image as a Blob. A 422 means the design does not scan; its message says why.
   */
  async render(code: string, design: QRDesign, opts: { signal?: AbortSignal; download?: boolean } = {}): Promise<Blob> {
    const res = await fetch(backendUrl(`/api/qr/${enc(code)}${opts.download ? "?download=1" : ""}`), {
      method: "POST",
      credentials: "include",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(design),
      signal: opts.signal,
    });
    if (!res.ok) {
      const body = await res.json().catch(() => null);
      if (res.status === 403 && (body as { code?: string } | null)?.code === "upgrade_required") {
        const b = body as { feature?: string; requiredPlan?: string; error?: string };
        const mod = await import("@/lib/store/upgrade-store");
        mod.triggerUpgrade({ feature: b.feature, requiredPlan: b.requiredPlan, message: b.error });
      }
      throw new ApiError(res.status, res.statusText, body);
    }
    return res.blob();
  },

  /**
   * PUT /api/qr/{code}/design as a background side effect.
   *
   * Raw fetch rather than apiFetch on purpose: the shared fetcher opens the global
   * upgrade modal on a 403 upgrade_required, and this call runs after another save
   * that the user asked for. Resolves to "saved", "upgrade_required" (a
   * plan gate the caller should ignore) or throws an ApiError for anything else.
   */
  async saveDesignQuiet(code: string, design: QRDesign): Promise<"saved" | "upgrade_required"> {
    const res = await fetch(backendUrl(`/api/qr/${enc(code)}/design`), {
      method: "PUT",
      credentials: "include",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(design),
    });
    if (res.ok) return "saved";
    const body = await res.json().catch(() => null);
    if (res.status === 403 && (body as { code?: string } | null)?.code === "upgrade_required") {
      return "upgrade_required";
    }
    throw new ApiError(res.status, res.statusText, body);
  },

  /** Public, embeddable URL of the saved design. */
  imageUrl: (code: string, format: QRFormat = "png", size?: number) =>
    backendUrl(`/api/qr/${enc(code)}?format=${format}${size ? `&size=${size}` : ""}`),
};
const DOT_STYLE_VALUES: DotStyle[] = ["square", "dots", "rounded", "extra-rounded", "classy", "classy-rounded"];
const CORNER_SQUARE_VALUES: CornerSquareStyle[] = ["dot", "square", "extra-rounded"];
const CORNER_DOT_VALUES: CornerDotStyle[] = ["dot", "square"];
const EC_VALUES: ECLevel[] = ["L", "M", "Q", "H"];

function pick<T extends string>(value: string | undefined, allowed: T[], fallback: T): T {
  return allowed.includes(value as T) ? (value as T) : fallback;
}

/**
 * Maps the QR builder's style state (components/qr/qr-style.ts) onto a Studio design,
 * so a code saved from the builder dialog is also what /api/qr/{code} serves publicly
 * and what QR Studio opens with.
 *
 * The builder's shape names are the same strings as the Studio enums; each one is
 * still validated so an unexpected value falls back to a scannable default instead of
 * being rejected by the server. Corner colours are resolved the way buildQROptions
 * draws them (solid, following the code colour unless set), so the public image
 * matches the builder's preview. Only a data: URI logo is sent; anything else is not
 * something the design endpoint can store.
 */
export function studioDesignFromBuilder(s: QRStyles): QRDesign {
  const colors = gradientColors(s);
  const codeSolid = colors.length >= 2 ? s.gradientStart : s.fgColor;
  const frame = isQRColor(s.cornerSquareColor) ? s.cornerSquareColor.trim() : codeSolid;
  const centre = isQRColor(s.cornerDotColor) ? s.cornerDotColor.trim() : frame;
  const logo = (s.logoUrl ?? "").startsWith("data:") ? s.logoUrl : "";
  const bg = !s.bgTransparent && s.bgGradient && s.bgGradient.stops.length >= 2 ? s.bgGradient : null;
  return {
    shape: s.shape === "circle" ? "circle" : "square",
    dot_style: pick(s.dotStyle, DOT_STYLE_VALUES, "square"),
    corner_square_style: pick(s.cornerSquareStyle, CORNER_SQUARE_VALUES, "square"),
    corner_dot_style: pick(s.cornerDotStyle, CORNER_DOT_VALUES, "square"),
    dot_color: s.fgColor,
    corner_square_color: frame,
    corner_dot_color: centre,
    background_color: s.bgColor,
    background_transparent: !!s.bgTransparent,
    background_gradient: bg
      ? { type: bg.type, rotation: wrapDegrees(bg.rotation), color_stops: bg.stops.map((st) => ({ offset: st.offset, color: st.color })) }
      : null,
    dot_gradient: colors.length >= 2
      ? {
          type: s.gradientType === "radial" ? "radial" : "linear",
          rotation: s.gradientType === "radial" ? 0 : wrapDegrees(s.gradientRotation ?? 45),
          color_stops: colors.map((color, i) => ({ offset: i / (colors.length - 1), color })),
        }
      : null,
    error_correction: pick(effectiveErrorLevel(s), EC_VALUES, "H"),
    ...(logo ? { logo_url: logo } : {}),
    logo_size: Math.min(LOGO_MAX, Math.max(LOGO_MIN, (s.logoSize ?? 24) / 100)),
    logo_margin: Math.min(40, Math.max(0, Math.round(s.logoMargin ?? 4))),
    logo_background: isQRColor(s.logoBackground) ? s.logoBackground.trim() : "transparent",
  };
}

/**
 * qr-code-styling options for a design, for client-side thumbnails only. The
 * authoritative image (preview, download, embed) is always the server render.
 */
export function toLibraryOptions(d: QRDesign, value: string, px: number, brandLogos: BrandLogo[]) {
  const grad = (g?: QRGradient | null) =>
    g
      ? {
          type: g.type,
          rotation: ((g.rotation ?? 0) * Math.PI) / 180,
          colorStops: g.color_stops.map((s) => ({ offset: s.offset, color: s.color })),
        }
      : undefined;
  const dotGradient = grad(d.dot_gradient);
  const logo = d.brand_logo ? brandLogos.find((b) => b.id === d.brand_logo)?.data_uri : undefined;
  return {
    width: px,
    height: px,
    type: "svg" as const,
    data: value,
    margin: Math.round(((d.margin ?? 10) * px) / Math.max(1, d.size ?? 300)),
    shape: d.shape ?? "square",
    qrOptions: { errorCorrectionLevel: d.error_correction ?? "H" },
    // roundSize off: it floors each module to whole pixels, and at thumbnail sizes
    // a circle-shaped code floors to zero and draws an empty tile.
    dotsOptions: dotGradient
      ? { type: d.dot_style ?? "square", gradient: dotGradient, roundSize: false }
      : { type: d.dot_style ?? "square", color: d.dot_color ?? "#000000", roundSize: false },
    cornersSquareOptions: {
      type: d.corner_square_style ?? "square",
      ...(d.corner_square_color ? { color: d.corner_square_color } : dotGradient ? { gradient: dotGradient } : { color: d.dot_color ?? "#000000" }),
    },
    cornersDotOptions: {
      type: d.corner_dot_style ?? "square",
      ...(d.corner_dot_color ? { color: d.corner_dot_color } : dotGradient ? { gradient: dotGradient } : { color: d.dot_color ?? "#000000" }),
    },
    backgroundOptions: d.background_transparent
      ? { color: "transparent" }
      : d.background_gradient
        ? { color: d.background_color ?? "#FFFFFF", gradient: grad(d.background_gradient) }
        : { color: d.background_color ?? "#FFFFFF" },
    ...(logo
      ? { image: logo, imageOptions: { hideBackgroundDots: true, imageSize: Math.min(LOGO_MAX, d.logo_size ?? 0.25), margin: 1 } }
      : {}),
  };
}
