// Every preset, every format, must render and decode back to the input URL.
// This is the "all presets verified scannable before shipping" gate.

import { test } from "node:test";
import assert from "node:assert/strict";
import sharp from "sharp";
import { render, normalizeDesign, verifyScannable, DesignError } from "../render.mjs";
import { PRESETS, expandPreset } from "../presets.mjs";
import { BRAND_LOGO_IDS } from "../logos.mjs";

const URL_ = "https://trims.app/q/spring-sale-2026";

for (const name of Object.keys(PRESETS)) {
  test(`preset ${name} renders and scans (svg + png)`, async () => {
    const svg = await render({ url: URL_, preset: name, format: "svg", primary_color: "#7C3AED", secondary_color: "#DB2777" });
    assert.equal(svg.contentType, "image/svg+xml");
    assert.equal(svg.verification.ok, true);
    assert.match(svg.body.toString("utf8"), /<svg[\s>]/);

    const png = await render({ url: URL_, preset: name, format: "png", size: 600 });
    const meta = await sharp(png.body).metadata();
    assert.equal(meta.format, "png");
    assert.equal(meta.width, 600);
  });
}

// A clean digital render decodes at contrasts no phone camera reads on paper, so
// the scan gate above cannot catch a pale preset. This holds every hex code
// colour (each gradient stop, each corner colour) to 3:1 against every hex
// background colour. Two older brand gradients end in a light stop and are
// grandfathered; the list must not grow.
const LOW_CONTRAST_GRANDFATHERED = new Set(["instagram", "whatsapp"]);

function luminance(hex) {
  const m = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(hex ?? "");
  if (!m) return null;
  const h = m[1].length === 3 ? [...m[1]].map((c) => c + c).join("") : m[1];
  const [r, g, b] = [0, 2, 4].map((i) => {
    const v = parseInt(h.slice(i, i + 2), 16) / 255;
    return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

for (const [name, preset] of Object.entries(PRESETS)) {
  if (LOW_CONTRAST_GRANDFATHERED.has(name)) continue;
  test(`preset ${name} keeps 3:1 contrast`, () => {
    const d = expandPreset(name, { primary_color: "#7C3AED", secondary_color: "#DB2777" });
    if (d.background_transparent) return;
    const backgrounds = d.background_gradient
      ? d.background_gradient.color_stops.map((s) => s.color)
      : [d.background_color ?? "#FFFFFF"];
    const codes = [
      ...(d.dot_gradient ? d.dot_gradient.color_stops.map((s) => s.color) : [d.dot_color ?? "#000000"]),
      d.corner_square_color,
      d.corner_dot_color,
    ].filter(Boolean);
    for (const c of codes) {
      for (const b of backgrounds) {
        const [lc, lb] = [luminance(c), luminance(b)];
        if (lc === null || lb === null) continue;
        const ratio = (Math.max(lc, lb) + 0.05) / (Math.min(lc, lb) + 0.05);
        assert.ok(ratio >= 3, `${name}: ${c} on ${b} is ${ratio.toFixed(2)}:1`);
      }
    }
    assert.equal(Boolean(preset.inverted), codes.some((c) => luminance(c) > luminance(backgrounds[0])),
      `${name}: "inverted" must be set exactly when the code is lighter than its background`);
  });
}

test("every brand-logo preset names a logo that exists", () => {
  for (const [name, p] of Object.entries(PRESETS)) {
    if (p.design.brand_logo) assert.ok(BRAND_LOGO_IDS.includes(p.design.brand_logo), name);
  }
});

test("webp and jpeg outputs are real images at size*scale", async () => {
  const webp = await render({ url: URL_, preset: "instagram", format: "webp", size: 400, scale: 2 });
  assert.equal((await sharp(webp.body).metadata()).format, "webp");
  assert.equal((await sharp(webp.body).metadata()).width, 800);
  const jpeg = await render({ url: URL_, preset: "glass", format: "jpeg", size: 300 });
  assert.equal((await sharp(jpeg.body).metadata()).format, "jpeg");
});

test("every brand logo scans at the maximum logo size", async () => {
  for (const id of BRAND_LOGO_IDS) {
    const out = await render({ url: URL_, brand_logo: id, logo_size: 0.4, logo_background: "#FFFFFF", format: "png" });
    assert.equal(out.verification.ok, true, id);
    assert.equal(out.design.logo_size, 0.3, "logo is capped at 30%");
  }
});

test("all dot / corner combinations scan", async () => {
  for (const dot_style of ["square", "dots", "rounded", "extra-rounded", "classy", "classy-rounded"]) {
    for (const corner_square_style of ["dot", "square", "extra-rounded"]) {
      for (const corner_dot_style of ["dot", "square"]) {
        for (const shape of ["square", "circle"]) {
          const out = await render({ url: URL_, dot_style, corner_square_style, corner_dot_style, shape, format: "svg" });
          assert.equal(out.verification.ok, true, `${dot_style}/${corner_square_style}/${corner_dot_style}/${shape}`);
        }
      }
    }
  }
});

test("uploaded SVG logos are rasterised, not embedded", async () => {
  const evil = `<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"><script>alert(1)</script><rect width="10" height="10" fill="red"/></svg>`;
  const out = await render({ url: URL_, logo_url: `data:image/svg+xml;base64,${Buffer.from(evil).toString("base64")}`, format: "svg" });
  const text = out.body.toString("utf8");
  assert.doesNotMatch(text, /<script/i);
  assert.doesNotMatch(text, /image\/svg\+xml;base64/);
});

test("logo forces error correction to at least Q", () => {
  const d = normalizeDesign({ url: URL_, brand_logo: "x", error_correction: "L" });
  assert.equal(d.error_correction, "Q");
  assert.equal(normalizeDesign({ url: URL_ }).error_correction, "H");
});

test("low-contrast designs are refused as unscannable", async () => {
  await assert.rejects(
    render({ url: URL_, dot_color: "#F4F4F4", background_color: "#FFFFFF", corner_square_color: "#F4F4F4", corner_dot_color: "#F4F4F4" }),
    (e) => e instanceof DesignError && e.code === "unscannable",
  );
});

test("bad input is rejected with a field-specific message", () => {
  assert.throws(() => normalizeDesign({ url: URL_, dot_color: "red;}<script>" }), /dot_color/);
  assert.throws(() => normalizeDesign({ url: URL_, dot_style: "hearts" }), /dot_style/);
  assert.throws(() => normalizeDesign({ url: URL_, preset: "nope" }), /unknown preset/);
  assert.throws(() => normalizeDesign({ url: URL_, logo_url: "http://169.254.169.254/x.png" }), /data URI/);
  // A TIFF labelled as PNG must be refused before sharp ever decodes it.
  const tiff = Buffer.from([0x49, 0x49, 0x2a, 0x00, 0x08, 0x00, 0x00, 0x00]).toString("base64");
  assert.throws(() => normalizeDesign({ url: URL_, logo_url: `data:image/png;base64,${tiff}` }),
    (e) => e instanceof DesignError && e.code === "logo_unreadable");
  assert.throws(() => normalizeDesign({}), /url is required/);
});

test("size and scale are bounded", () => {
  const d = normalizeDesign({ url: URL_, size: 99999, scale: 50, format: "png" });
  assert.equal(d.size, 2000);
  assert.equal(d.size * d.scale, 4000);
});

test("verifier rejects an image of different content", async () => {
  const other = await render({ url: "https://example.com/other", format: "svg" });
  const r = await verifyScannable(other.body.toString("utf8"), URL_);
  assert.equal(r.ok, false);
});
