// Design validation, rendering and the scannability check.
//
// Pipeline:
//   payload -> normalizeDesign (defaults, bounds, preset merge)
//           -> qr-code-styling in SVG mode (jsdom)       = the canonical image
//           -> logo backing plate spliced into the SVG
//           -> sharp rasterises the SVG for png/webp/jpeg
//           -> zxing-wasm decodes a raster copy and must read back `data`
//
// SVG is the master for every format so the vector and raster downloads are the
// same picture, and so the studio preview (qr-code-styling in the browser) and the
// server render come from the same library and the same options.

import { createRequire } from "node:module";
import { readFileSync } from "node:fs";
import { JSDOM } from "jsdom";
import sharp from "sharp";
import { loadImage } from "@napi-rs/canvas";
import { prepareZXingModule, readBarcodes } from "zxing-wasm/reader";
import { expandPreset } from "./presets.mjs";
import { brandLogoDataUri, BRAND_LOGO_IDS } from "./logos.mjs";
import { sniffLogoType } from "./sniff.mjs";

const require = createRequire(import.meta.url);
const { QRCodeStyling } = require("qr-code-styling/lib/qr-code-styling.common.js");

// Local wasm, never the CDN default: the service must work with no egress.
prepareZXingModule({
  overrides: { wasmBinary: readFileSync(require.resolve("zxing-wasm/reader/zxing_reader.wasm")).buffer },
});

export class DesignError extends Error {
  constructor(message, code = "invalid_design") {
    super(message);
    this.code = code;
  }
}

const DOT_STYLES = ["square", "dots", "rounded", "extra-rounded", "classy", "classy-rounded"];
const CORNER_SQUARE_STYLES = ["dot", "square", "extra-rounded"];
const CORNER_DOT_STYLES = ["dot", "square"];
const SHAPES = ["square", "circle"];
const EC_LEVELS = ["L", "M", "Q", "H"];
export const FORMATS = { svg: "image/svg+xml", png: "image/png", webp: "image/webp", jpeg: "image/jpeg" };

export const LIMITS = {
  minSize: 100,
  maxSize: 2000,
  maxScale: 4,
  // Pixel ceiling across size*scale, so scale cannot be used to ask for a 8000px
  // raster: that is ~256 MB of RGBA in sharp for one request.
  maxPixels: 4000,
  maxMargin: 200,
  // The brief asks for 10-40% on the slider and "never above 30%". 30% wins: past
  // that a logo covers more modules than error correction H can rebuild.
  minLogo: 0.1,
  maxLogo: 0.3,
  maxLogoMargin: 40,
  maxDataLength: 2048,
  maxLogoBytes: 2 * 1024 * 1024,
};

// #rgb, #rrggbb, #rrggbbaa, or rgba()/rgb(). Anything else is refused: these
// values end up inside SVG attributes.
const COLOR = /^(#(?:[0-9a-f]{3}|[0-9a-f]{6}|[0-9a-f]{8})|rgba?\(\s*\d{1,3}\s*,\s*\d{1,3}\s*,\s*\d{1,3}\s*(?:,\s*(?:0|1|0?\.\d+)\s*)?\))$/i;
const LOGO_DATA_URI = /^data:image\/(png|jpeg|jpg|webp|svg\+xml);base64,([a-z0-9+/=\s]+)$/i;

function color(v, field, fallback) {
  if (v === undefined || v === null || v === "") return fallback;
  if (typeof v !== "string" || !COLOR.test(v.trim())) throw new DesignError(`${field} must be a hex colour like #1A2B3C`);
  return v.trim();
}

function oneOf(v, allowed, field, fallback) {
  if (v === undefined || v === null || v === "") return fallback;
  if (!allowed.includes(v)) throw new DesignError(`${field} must be one of: ${allowed.join(", ")}`);
  return v;
}

function num(v, field, fallback, min, max) {
  if (v === undefined || v === null || v === "") return fallback;
  const n = Number(v);
  if (!Number.isFinite(n)) throw new DesignError(`${field} must be a number`);
  return Math.min(max, Math.max(min, n));
}

function gradient(g, field) {
  if (!g) return null;
  if (typeof g !== "object") throw new DesignError(`${field} must be an object`);
  const type = oneOf(g.type, ["linear", "radial"], `${field}.type`, "linear");
  const stops = g.color_stops ?? g.colorStops;
  if (!Array.isArray(stops) || stops.length < 2 || stops.length > 5) {
    throw new DesignError(`${field}.color_stops needs 2 to 5 stops`);
  }
  return {
    type,
    // Degrees in the public API; the library wants radians.
    rotation: (num(g.rotation, `${field}.rotation`, 0, -360, 360) * Math.PI) / 180,
    colorStops: stops.map((s, i) => ({
      offset: num(s?.offset, `${field}.color_stops[${i}].offset`, i / (stops.length - 1), 0, 1),
      color: color(s?.color, `${field}.color_stops[${i}].color`),
    })),
  };
}

/**
 * Applies the preset (if any), then the caller's fields over it, then defaults and
 * bounds. Returns a fully-resolved design: every renderer input is explicit.
 */
export function normalizeDesign(input = {}) {
  if (typeof input !== "object" || Array.isArray(input)) throw new DesignError("design must be a JSON object");

  let base = {};
  if (input.preset) {
    base = expandPreset(input.preset, input);
    if (!base) throw new DesignError(`unknown preset: ${input.preset}`, "unknown_preset");
  }
  const d = { ...base, ...stripUndefined(input) };
  // A caller who picks a solid dot colour over a gradient preset means "solid".
  if (input.dot_color && !input.dot_gradient) d.dot_gradient = null;

  const data = typeof d.url === "string" ? d.url.trim() : typeof d.data === "string" ? d.data.trim() : "";
  if (!data) throw new DesignError("url is required");
  if (data.length > LIMITS.maxDataLength) throw new DesignError("url is too long");

  const format = oneOf(d.format, Object.keys(FORMATS), "format", "png");
  const size = Math.round(num(d.size, "size", 300, LIMITS.minSize, LIMITS.maxSize));
  let scale = num(d.scale, "scale", 1, 1, LIMITS.maxScale);
  if (format === "svg") scale = 1;
  if (size * scale > LIMITS.maxPixels) scale = LIMITS.maxPixels / size;

  const logo = resolveLogo(d);
  let ec = oneOf(typeof d.error_correction === "string" ? d.error_correction.toUpperCase() : d.error_correction,
    EC_LEVELS, "error_correction", "H");
  // A logo deletes modules. L and M cannot rebuild a 30% hole, so a logo design
  // is held at Q or above regardless of what was asked for.
  if (logo && (ec === "L" || ec === "M")) ec = "Q";

  const transparent = Boolean(d.background_transparent);
  return {
    data,
    format,
    size,
    scale,
    margin: Math.round(num(d.margin, "margin", 10, 0, LIMITS.maxMargin)),
    shape: oneOf(d.shape, SHAPES, "shape", "square"),
    error_correction: ec,
    dot_style: oneOf(d.dot_style, DOT_STYLES, "dot_style", "square"),
    dot_color: color(d.dot_color, "dot_color", "#000000"),
    dot_gradient: gradient(d.dot_gradient, "dot_gradient"),
    corner_square_style: oneOf(d.corner_square_style, CORNER_SQUARE_STYLES, "corner_square_style", "square"),
    corner_square_color: color(d.corner_square_color, "corner_square_color", null),
    corner_dot_style: oneOf(d.corner_dot_style, CORNER_DOT_STYLES, "corner_dot_style", "square"),
    corner_dot_color: color(d.corner_dot_color, "corner_dot_color", null),
    background_color: color(d.background_color, "background_color", "#FFFFFF"),
    background_gradient: gradient(d.background_gradient, "background_gradient"),
    background_transparent: transparent,
    logo,
    logo_size: num(d.logo_size, "logo_size", 0.3, LIMITS.minLogo, LIMITS.maxLogo),
    logo_margin: Math.round(num(d.logo_margin, "logo_margin", 4, 0, LIMITS.maxLogoMargin)),
    logo_background: d.logo_background === "transparent" || !d.logo_background
      ? null
      : color(d.logo_background, "logo_background", null),
  };
}

function stripUndefined(o) {
  return Object.fromEntries(Object.entries(o).filter(([, v]) => v !== undefined));
}

function resolveLogo(d) {
  if (d.brand_logo) {
    if (!BRAND_LOGO_IDS.includes(d.brand_logo)) {
      throw new DesignError(`brand_logo must be one of: ${BRAND_LOGO_IDS.join(", ")}`);
    }
    // An explicit custom upload beats the preset's brand mark.
    if (!d.logo_url) return { uri: brandLogoDataUri(d.brand_logo), kind: "svg", trusted: true };
  }
  const raw = d.logo_url;
  if (!raw) return null;
  if (typeof raw !== "string") throw new DesignError("logo_url must be a string");
  // Remote URLs never reach this process: the Go backend fetches them through
  // its SSRF-guarded client and forwards a data URI. This service has no
  // reason to open outbound connections, so it refuses to.
  const m = LOGO_DATA_URI.exec(raw.trim());
  if (!m) throw new DesignError("logo_url must be a base64 data URI (png, jpeg, webp or svg)");
  const bytes = Buffer.from(m[2].replace(/\s+/g, ""), "base64");
  if (bytes.length === 0) throw new DesignError("logo is empty");
  if (bytes.length > LIMITS.maxLogoBytes) throw new DesignError("logo must be 2 MB or smaller", "logo_too_large");
  // The declared MIME type is the caller's claim; sharp decodes whatever the
  // bytes are. Only PNG, JPEG, WebP and plain SVG content may reach it.
  const type = sniffLogoType(bytes);
  if (!type) throw new DesignError("logo must be a PNG, JPEG, WebP or SVG image", "logo_unreadable");
  const kind = type === "svg" ? "svg" : "raster";
  return { bytes, kind, trusted: false };
}

/**
 * Turns the resolved logo into the data URI the renderer embeds.
 *
 * Uploaded SVGs are rasterised to PNG. An uploaded SVG can carry scripts,
 * external references and entity tricks; embedding it as-is would put that inside
 * every downloaded file. Our own brand marks are generated SVG and stay vector.
 * Raster uploads are re-encoded too, which strips metadata and proves they decode.
 */
async function logoDataUri(logo) {
  if (!logo) return null;
  if (logo.trusted) return logo.uri;
  try {
    const png = await sharp(logo.bytes, { density: 300, limitInputPixels: 25_000_000 })
      .resize(512, 512, { fit: "inside", withoutEnlargement: logo.kind !== "svg" })
      .png()
      .toBuffer();
    return `data:image/png;base64,${png.toString("base64")}`;
  } catch {
    throw new DesignError("logo could not be read as an image", "logo_unreadable");
  }
}

function libraryOptions(d, image) {
  const dots = { type: d.dot_style, color: d.dot_color };
  if (d.dot_gradient) dots.gradient = d.dot_gradient;
  const background = d.background_transparent
    ? { color: "transparent" }
    : d.background_gradient
      ? { color: d.background_color, gradient: d.background_gradient }
      : { color: d.background_color };
  const opts = {
    type: "svg",
    width: d.size,
    height: d.size,
    margin: d.margin,
    shape: d.shape,
    data: d.data,
    qrOptions: { errorCorrectionLevel: d.error_correction, mode: "Byte", typeNumber: 0 },
    dotsOptions: dots,
    cornersSquareOptions: { type: d.corner_square_style, color: d.corner_square_color ?? d.dot_color },
    cornersDotOptions: { type: d.corner_dot_style, color: d.corner_dot_color ?? d.corner_square_color ?? d.dot_color },
    backgroundOptions: background,
    jsdom: JSDOM,
    // Only loadImage is used in SVG mode (to measure the logo). @napi-rs/canvas is
    // a prebuilt binary, so no cairo/pango toolchain is needed on the host.
    nodeCanvas: { loadImage },
  };
  // Corner colours inherit the dot gradient when none is set, so a gradient preset
  // without explicit eye colours does not end up with black eyes.
  if (!d.corner_square_color && d.dot_gradient) opts.cornersSquareOptions.gradient = d.dot_gradient;
  if (!d.corner_dot_color && !d.corner_square_color && d.dot_gradient) opts.cornersDotOptions.gradient = d.dot_gradient;
  if (image) {
    opts.image = image;
    opts.imageOptions = { hideBackgroundDots: true, imageSize: d.logo_size, margin: d.logo_margin, saveAsBlob: false };
  }
  return opts;
}

/**
 * qr-code-styling has no "logo background" option. The cleared area is exactly the
 * <image> box plus its margin, so a plate drawn over that box, inserted just before
 * the <image>, sits behind the logo and over nothing but the cleared dots.
 */
function addLogoPlate(svg, d) {
  if (!d.logo || !d.logo_background) return svg;
  return svg.replace(/<image\b([^>]*)>/, (tag, attrs) => {
    const get = (name) => Number((new RegExp(`\\b${name}="([\\d.]+)"`).exec(attrs) ?? [])[1]);
    const [x, y, w, h] = [get("x"), get("y"), get("width"), get("height")];
    if (![x, y, w, h].every(Number.isFinite)) return tag;
    const m = d.logo_margin;
    const rx = Math.round(Math.min(w, h) * 0.18);
    return `<rect x="${x - m}" y="${y - m}" width="${w + 2 * m}" height="${h + 2 * m}" rx="${rx}" fill="${d.logo_background}"/>` + tag;
  });
}

async function renderSvg(d) {
  const image = await logoDataUri(d.logo);
  const qr = new QRCodeStyling(libraryOptions(d, image));
  let svg;
  try {
    svg = (await qr.getRawData("svg")).toString("utf8");
  } catch (e) {
    // The library throws "code length overflow" when data does not fit the
    // largest symbol at this error level.
    if (/overflow/i.test(String(e?.message))) throw new DesignError("url is too long for a QR code at this error correction level", "data_too_long");
    throw e;
  }
  if (!svg.startsWith("<?xml")) svg = `<?xml version="1.0" encoding="UTF-8"?>\n${svg}`;
  return addLogoPlate(svg, d);
}

function rasterPipeline(svg, px) {
  // density scales the SVG's own 72dpi user units so a 300px design rendered at
  // 1200px is drawn at 1200px, not drawn at 300 and upscaled.
  const density = Math.max(72, Math.min(72 * 16, (72 * px) / Math.max(1, sizeOf(svg))));
  return sharp(Buffer.from(svg), { density }).resize(px, px, { fit: "fill" });
}

function sizeOf(svg) {
  return Number((/\bwidth="([\d.]+)"/.exec(svg) ?? [])[1]) || 300;
}

/**
 * Decodes the image and confirms it reads back the exact payload.
 *
 * Done on a fresh raster at a fixed working size rather than on the output
 * bytes, so SVG output is verified the same way as PNG. Transparent designs are
 * flattened onto white and black: a transparent code will be printed on
 * something, and it has to scan on at least one of the two.
 */
export async function verifyScannable(svg, expected) {
  const work = 800;
  for (const background of ["#FFFFFF", "#000000"]) {
    const { data, info } = await rasterPipeline(svg, work)
      .flatten({ background })
      .ensureAlpha()
      .raw()
      .toBuffer({ resolveWithObject: true });
    const results = await readBarcodes(
      { data: new Uint8ClampedArray(data.buffer, data.byteOffset, data.length), width: info.width, height: info.height },
      { formats: ["QRCode"], tryHarder: true, tryInvert: true, tryRotate: false, maxNumberOfSymbols: 1 },
    );
    const hit = results.find((r) => r.isValid);
    if (hit && hit.text === expected) return { ok: true, background };
    if (hit && hit.text !== expected) return { ok: false, reason: "decoded to different content" };
  }
  return { ok: false, reason: "no QR code could be decoded from the rendered image" };
}

/**
 * Renders a design. Throws DesignError for anything the caller can fix (bad
 * input, an unscannable combination); other errors are server faults.
 */
export async function render(input, { verify = true } = {}) {
  const d = normalizeDesign(input);
  const svg = await renderSvg(d);

  let verification = { ok: true, skipped: true };
  if (verify) {
    verification = await verifyScannable(svg, d.data);
    if (!verification.ok) {
      throw new DesignError(
        `This design does not scan reliably (${verification.reason}). Increase contrast between the dots and background, shrink the logo, or raise error correction.`,
        "unscannable",
      );
    }
  }

  let body;
  if (d.format === "svg") {
    body = Buffer.from(svg, "utf8");
  } else {
    const px = Math.round(d.size * d.scale);
    let p = rasterPipeline(svg, px);
    if (d.format === "png") p = p.png({ compressionLevel: 9 });
    else if (d.format === "webp") p = p.webp({ quality: 95, alphaQuality: 100 });
    // JPEG has no alpha. Transparent designs land on white, the likely paper.
    else p = p.flatten({ background: d.background_transparent ? "#FFFFFF" : d.background_color.startsWith("#") ? d.background_color : "#FFFFFF" })
      .jpeg({ quality: 92, chromaSubsampling: "4:4:4" });
    body = await p.toBuffer();
  }
  return { body, contentType: FORMATS[d.format], design: d, verification };
}
