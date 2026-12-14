// The Go server that /api, /auth, /oauth and short links are proxied to. Local
// dev uses the server on :8080; web/Dockerfile sets the server's private address.
const BACKEND_URL = (process.env.BACKEND_URL || "http://localhost:8080").replace(/\/+$/, "");

// Browser safety headers for every page of the website. They stop other sites
// from framing the dashboard (clickjacking). The list is narrow on purpose:
//   - frame-ancestors 'self' / SAMEORIGIN: only our own pages may frame us.
//   - No script-src: Next's inline bootstrap scripts would need nonces first.
//
// Cloudflare Pages honours a different mechanism per kind of response (see
// src/lib/security-headers.ts), so the same list is applied in three places:
// this headers() rule, src/middleware.ts, and public/_headers for static files.
// Keep them identical.
const SECURITY_HEADERS = [
  { key: "X-Frame-Options", value: "SAMEORIGIN" },
  { key: "Content-Security-Policy", value: "frame-ancestors 'self'; base-uri 'self'; object-src 'none'" },
  { key: "X-Content-Type-Options", value: "nosniff" },
  { key: "Referrer-Policy", value: "strict-origin-when-cross-origin" },
  { key: "Permissions-Policy", value: "camera=(), microphone=(), geolocation=()" },
  { key: "Strict-Transport-Security", value: "max-age=31536000" },
];

/** @type {import('next').NextConfig} */
const nextConfig = {
  reactStrictMode: true,
  // web/Dockerfile builds a self-contained Node server; Cloudflare Pages does not.
  output: process.env.NEXT_OUTPUT === "standalone" ? "standalone" : undefined,
  // Read by src/lib/server-api.ts, which only server-side code imports.
  env: { BACKEND_URL },
  images: {
    remotePatterns: [
      { protocol: "https", hostname: "api.trims.app" },
      { protocol: "https", hostname: "lh3.googleusercontent.com" },
      { protocol: "https", hostname: "flagcdn.com" },
      { protocol: "https", hostname: "cdn.simpleicons.org" },
      { protocol: "https", hostname: "www.google.com" },
      // Local development only: in a production build this would let
      // /_next/image fetch http://localhost on any port for anyone who asked.
      ...(process.env.NODE_ENV === "production" ? [] : [{ protocol: "http", hostname: "localhost" }]),
    ],
  },
  // The homepage answers HTML or text/markdown depending on Accept (see
  // src/middleware.ts), so a shared cache must not serve one representation to
  // a client that asked for the other.
  //
  // `next start` and the standalone server honour the Vary rule below.
  // Cloudflare Pages serves the prerendered "/" as a static asset and ignores
  // it. There the Cache-Control values keep the two apart: HTML is "public,
  // max-age=0, must-revalidate", and markdown is "public, max-age=300" with
  // "Vary: Accept, Accept-Encoding".
  //
  // Next's own RSC values are repeated because a headers() entry replaces Vary,
  // and dropping them would let a router prefetch and a document response share
  // a cache entry.
  async headers() {
    return [
      {
        source: "/:path*",
        headers: SECURITY_HEADERS,
      },
      {
        source: "/",
        headers: [
          {
            key: "Vary",
            value: "RSC, Next-Router-State-Tree, Next-Router-Prefetch, Accept, Accept-Encoding",
          },
        ],
      },
    ];
  },
  async rewrites() {
    // next-on-pages (CF_PAGES=1) cannot proxy to an external origin, and these
    // rules break /api, /auth and short codes there (Cloudflare error 1003). On
    // Pages the browser calls the backend directly (src/lib/backend.ts).
    if (process.env.CF_PAGES) {
      return { beforeFiles: [], afterFiles: [], fallback: [] };
    }
    return {
      // beforeFiles rules run before pages and public files, so the API, auth
      // and OAuth routes always reach the Go server.
      beforeFiles: [
        {
          // Public dashboard data. Must come before the /api/:path* catch-all.
          source: "/api/public-dashboard/:id",
          destination: `${BACKEND_URL}/d/:id`,
        },
        {
          source: "/api/:path*",
          destination: `${BACKEND_URL}/api/:path*`,
        },
        {
          source: "/auth/:path*",
          destination: `${BACKEND_URL}/auth/:path*`,
        },
        {
          // OAuth apps use /oauth/authorize and /oauth/token on this origin.
          source: "/oauth/:path*",
          destination: `${BACKEND_URL}/oauth/:path*`,
        },
      ],
      // afterFiles rules run only when no page or public file matches, so
      // /login or /dashboard still render here. The middleware proxies short
      // links, QR scans and the password and warning pages before these rules
      // are reached; they cover requests it passes on.
      afterFiles: [
        {
          source: "/:code([a-zA-Z0-9_-]{1,64})",
          destination: `${BACKEND_URL}/:code`,
        },
        { source: "/q/:path*", destination: `${BACKEND_URL}/q/:path*` },
        { source: "/password/:path*", destination: `${BACKEND_URL}/password/:path*` },
        { source: "/warning", destination: `${BACKEND_URL}/warning` },
        { source: "/reports/unsubscribe", destination: `${BACKEND_URL}/reports/unsubscribe` },
      ],
    };
  },
};

export default nextConfig;
