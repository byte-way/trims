// Trims QR render service.
//
// Internal only: binds 127.0.0.1 and is called by the Go backend, which owns
// auth, plans, rate limits, link ownership and remote logo fetching. This process
// renders and verifies; it holds no secrets and opens no outbound connections.
//
//   GET  /health   -> {"ok":true}
//   GET  /presets  -> preset catalogue + brand logo ids
//   POST /render   -> image bytes; JSON {error, code} on failure
//
// Rendering is CPU-bound, so concurrency is capped and a short queue sheds load
// with 503 instead of letting latency grow without bound.

import http from "node:http";
import { timingSafeEqual } from "node:crypto";
import { availableParallelism } from "node:os";
import { render, DesignError } from "./render.mjs";
import { presetCatalogue } from "./presets.mjs";
import { BRAND_LOGO_IDS, BRAND_LOGO_LABELS, brandLogoDataUri } from "./logos.mjs";

const HOST = process.env.QR_HOST || "127.0.0.1";
const PORT = Number(process.env.QR_PORT || 8090);
const TOKEN = process.env.QR_SERVICE_TOKEN || "";
const MAX_BODY = 4 * 1024 * 1024; // a 2 MB logo is ~2.7 MB as base64
const CONCURRENCY = Number(process.env.QR_CONCURRENCY || Math.max(2, Math.min(4, availableParallelism())));
const MAX_QUEUE = Number(process.env.QR_MAX_QUEUE || 64);
const RENDER_TIMEOUT_MS = 15_000;

let active = 0;
const queue = [];

function acquire() {
  if (active < CONCURRENCY) {
    active++;
    return Promise.resolve();
  }
  if (queue.length >= MAX_QUEUE) return null;
  return new Promise((resolve) => queue.push(resolve));
}

function release() {
  const next = queue.shift();
  if (next) next();
  else active--;
}

// Constant-time comparison: `!==` returns at the first differing byte, so the
// time it takes leaks how much of a guessed token is right.
function tokenMatches(got) {
  if (typeof got !== "string") return false;
  const a = Buffer.from(got);
  const b = Buffer.from(TOKEN);
  return a.length === b.length && timingSafeEqual(a, b);
}

function sendJson(res, status, obj) {
  const body = JSON.stringify(obj);
  res.writeHead(status, { "Content-Type": "application/json", "Content-Length": Buffer.byteLength(body) });
  res.end(body);
}

function readBody(req) {
  return new Promise((resolve, reject) => {
    let size = 0;
    const chunks = [];
    req.on("data", (c) => {
      size += c.length;
      if (size > MAX_BODY) {
        reject(Object.assign(new Error("body too large"), { status: 413 }));
        req.destroy();
        return;
      }
      chunks.push(c);
    });
    req.on("end", () => resolve(Buffer.concat(chunks)));
    req.on("error", reject);
  });
}

function withTimeout(p, ms) {
  let t;
  return Promise.race([
    p.finally(() => clearTimeout(t)),
    new Promise((_, reject) => { t = setTimeout(() => reject(Object.assign(new Error("render timed out"), { status: 504 })), ms); }),
  ]);
}

// The brand tiles are included as data URIs so the studio's client-side preset
// thumbnails draw exactly the mark the server will embed.
const catalogue = {
  ...presetCatalogue(),
  brand_logos: BRAND_LOGO_IDS.map((id) => ({ id, label: BRAND_LOGO_LABELS[id], data_uri: brandLogoDataUri(id) })),
};

const server = http.createServer(async (req, res) => {
  const url = new URL(req.url, "http://local");

  if (req.method === "GET" && url.pathname === "/health") return sendJson(res, 200, { ok: true, active, queued: queue.length });

  // Defence in depth on top of the loopback bind: another local process cannot
  // drive the renderer without the shared token when one is configured.
  if (TOKEN && !tokenMatches(req.headers["x-qr-service-token"])) return sendJson(res, 401, { error: "unauthorized", code: "unauthorized" });

  if (req.method === "GET" && url.pathname === "/presets") return sendJson(res, 200, catalogue);

  if (req.method === "POST" && url.pathname === "/render") {
    let body;
    try {
      body = JSON.parse((await readBody(req)).toString("utf8") || "{}");
    } catch (e) {
      return sendJson(res, e.status || 400, { error: e.status === 413 ? "request body too large" : "invalid JSON", code: "bad_request" });
    }
    const slot = acquire();
    if (!slot) return sendJson(res, 503, { error: "renderer busy, retry shortly", code: "busy" });
    await slot;
    const started = Date.now();
    try {
      const out = await withTimeout(render(body, { verify: body.verify !== false }), RENDER_TIMEOUT_MS);
      res.writeHead(200, {
        "Content-Type": out.contentType,
        "Content-Length": out.body.length,
        "X-Trims-QR-Verified": out.verification.skipped ? "0" : "1",
        "X-Trims-QR-EC": out.design.error_correction,
        "X-Render-Ms": String(Date.now() - started),
      });
      return res.end(out.body);
    } catch (e) {
      if (e instanceof DesignError) return sendJson(res, 422, { error: e.message, code: e.code });
      if (e.status === 504) return sendJson(res, 504, { error: "render timed out", code: "timeout" });
      console.error(JSON.stringify({ level: "error", msg: "render failed", err: String(e?.stack || e) }));
      return sendJson(res, 500, { error: "render failed", code: "internal" });
    } finally {
      release();
    }
  }

  sendJson(res, 404, { error: "not found", code: "not_found" });
});

server.requestTimeout = 30_000;
server.headersTimeout = 10_000;
server.listen(PORT, HOST, () => {
  console.log(JSON.stringify({ level: "info", msg: "qr-service listening", host: HOST, port: PORT, concurrency: CONCURRENCY }));
});

for (const sig of ["SIGTERM", "SIGINT"]) {
  process.on(sig, () => server.close(() => process.exit(0)));
}
