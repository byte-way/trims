// Real image type of uploaded logo bytes, read from the bytes themselves.
//
// sharp picks its decoder from the content, not from the data: URI's MIME type.
// Without this check a "data:image/png;base64,..." logo could just as well be
// TIFF, GIF, HEIF/AVIF or libvips' own .v format, each a separate decoder with
// its own record of memory-safety bugs (sharp advisories GHSA-f88m-g3jw-g9cj,
// GHSA-rgj7-g3m4-5g8c). Logos only ever need the four formats below, so only
// those reach sharp. Kept dependency-free so it can be tested without sharp.

const SVG_WINDOW = 8192;

/** @returns {"png"|"jpeg"|"webp"|"svg"|null} */
export function sniffLogoType(buf) {
  if (!Buffer.isBuffer(buf) || buf.length < 4) return null;
  if (
    buf.length >= 8 &&
    buf[0] === 0x89 && buf[1] === 0x50 && buf[2] === 0x4e && buf[3] === 0x47 &&
    buf[4] === 0x0d && buf[5] === 0x0a && buf[6] === 0x1a && buf[7] === 0x0a
  ) return "png";
  if (buf[0] === 0xff && buf[1] === 0xd8 && buf[2] === 0xff) return "jpeg";
  if (buf.length >= 12 && buf.toString("latin1", 0, 4) === "RIFF" && buf.toString("latin1", 8, 12) === "WEBP") return "webp";

  // SVG is text: an optional UTF-8 BOM and whitespace, then an XML declaration,
  // a comment, a doctype or the <svg> element, with <svg> near the start.
  // Gzip-compressed SVG (svgz) is not text and is refused.
  let s = buf.subarray(0, SVG_WINDOW).toString("utf8");
  if (s.charCodeAt(0) === 0xfeff) s = s.slice(1);
  s = s.trimStart();
  if (/^<(\?xml[\s?]|!--|!doctype\s+svg[\s>]|svg[\s>/])/i.test(s) && /<svg[\s>/]/i.test(s)) return "svg";
  return null;
}
