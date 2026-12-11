// Logo content sniffing. Dependency-free on purpose (no sharp needed), so it
// runs anywhere: node --test test/sniff.test.mjs

import { test } from "node:test";
import assert from "node:assert/strict";
import { sniffLogoType } from "../sniff.mjs";

const bytes = (...parts) => Buffer.concat(parts.map((p) => (typeof p === "string" ? Buffer.from(p, "latin1") : Buffer.from(p))));

test("accepts the four logo formats by content", () => {
  assert.equal(sniffLogoType(bytes([0x89], "PNG\r\n\x1a\n", "rest")), "png");
  assert.equal(sniffLogoType(bytes([0xff, 0xd8, 0xff, 0xe0], "JFIF")), "jpeg");
  assert.equal(sniffLogoType(bytes("RIFF", [1, 2, 3, 4], "WEBPVP8 ")), "webp");
  assert.equal(sniffLogoType(Buffer.from('<svg xmlns="http://www.w3.org/2000/svg"/>')), "svg");
  assert.equal(sniffLogoType(Buffer.from('\ufeff  \n<?xml version="1.0"?>\n<!-- Generator: x -->\n<!DOCTYPE svg PUBLIC "-//W3C//DTD SVG 1.1//EN" "x">\n<svg width="1"></svg>')), "svg");
});

test("refuses decoders a logo never needs, whatever the data: URI claims", () => {
  // TIFF (both byte orders), GIF, HEIF/AVIF (ftyp box), libvips .v, gzip (svgz), PDF.
  assert.equal(sniffLogoType(bytes("II*\0", [8, 0, 0, 0])), null);
  assert.equal(sniffLogoType(bytes("MM\0*", [0, 0, 0, 8])), null);
  assert.equal(sniffLogoType(bytes("GIF89a", [1, 0, 1, 0])), null);
  assert.equal(sniffLogoType(bytes([0, 0, 0, 0x1c], "ftypavif", [0, 0, 0, 0])), null);
  assert.equal(sniffLogoType(bytes([0, 0, 0, 0x18], "ftypheic", [0, 0, 0, 0])), null);
  assert.equal(sniffLogoType(bytes([0x08, 0xf2, 0xa6, 0xb6], "vips")), null);
  assert.equal(sniffLogoType(bytes([0x1f, 0x8b, 0x08, 0x00], "svgz")), null);
  assert.equal(sniffLogoType(Buffer.from("%PDF-1.7\n")), null);
});

test("refuses text that is not an SVG document", () => {
  assert.equal(sniffLogoType(Buffer.from("<html><svg></svg></html>")), null);
  assert.equal(sniffLogoType(Buffer.from("<?xml version=\"1.0\"?><foo/>")), null);
  assert.equal(sniffLogoType(Buffer.from("<svgfoo>")), null);
  assert.equal(sniffLogoType(Buffer.from("hello")), null);
});

test("refuses empty, short and non-buffer input", () => {
  assert.equal(sniffLogoType(Buffer.alloc(0)), null);
  assert.equal(sniffLogoType(Buffer.from([0x89, 0x50])), null);
  assert.equal(sniffLogoType("<svg>"), null);
  assert.equal(sniffLogoType(undefined), null);
});
