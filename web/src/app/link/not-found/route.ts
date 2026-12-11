import { acceptsMarkdown, varyAccept } from "@/lib/agent-content";

/**
 * Dead short link page.
 *
 * The backend redirects here after failing to resolve an alias.
 *
 * Why a route handler and not a page: App Router pages cannot set a response
 * status, so a React page here answered 200: a soft 404 for content that
 * does not exist. `notFound()` would give the right status but renders
 * the segment's not-found boundary, which receives no props and therefore cannot
 * show which code was attempted. Returning the document directly gets both: a
 * real 404 and the attempted code.
 *
 * The path has two segments. src/middleware.ts only treats
 * single-segment paths as short codes, so this can never be mistaken for an alias
 * and bounced back to the backend, which would loop.
 *
 * Self-contained markup with inline CSS, so it renders with no round trip for
 * fonts, JS or stylesheets. Colours mirror the light theme in globals.css.
 */
export const runtime = "edge";

const ESCAPES: Record<string, string> = {
  "&": "&amp;",
  "<": "&lt;",
  ">": "&gt;",
  '"': "&quot;",
  "'": "&#39;",
};

/** The code is attacker-supplied and is echoed into the document. */
function escapeHtml(value: string): string {
  return value.replace(/[&<>"']/g, (c) => ESCAPES[c] as string);
}

export async function GET(request: Request): Promise<Response> {
  const raw = new URL(request.url).searchParams.get("code") ?? "";
  // Aliases are at most 50 characters; anything longer did not come from us.
  const code = /^[A-Za-z0-9_-]{1,64}$/.test(raw) ? raw : "";

  if (acceptsMarkdown(request.headers.get("accept"))) {
    const attempted = code ? ` for \`/${code}\`` : "";
    const markdown = `# 404: Link not found\n\nNo TRIMS short link exists${attempted}. It may have been deleted or the address may contain a typo.\n\n## Where to look next\n\n- [TRIMS home](https://trims.app/)\n- [Documentation](https://trims.app/docs)\n- [Sitemap](https://trims.app/sitemap.xml)\n- [LLM discovery](https://trims.app/llms.txt)\n- [OpenAPI specification](https://api.trims.app/openapi.json)\n`;
    return new Response(markdown, {
      status: 404,
      headers: {
        "Content-Type": "text/markdown; charset=utf-8",
        "Cache-Control": "no-store",
        "X-Robots-Tag": "noindex, nofollow",
        Vary: varyAccept(null),
      },
    });
  }

  const detail = code
    ? `We couldn&#39;t find a link for <span class="code">/${escapeHtml(code)}</span>.`
    : "We couldn&#39;t find that link.";

  const body = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>Link not found &middot; TRIMS</title>
<style>
  :root { color-scheme: light; }
  * { box-sizing: border-box; }
  body {
    margin: 0; min-height: 100vh; display: flex; align-items: center;
    justify-content: center; padding: 24px;
    background: #F7F8FA; color: #141414;
    font: 16px/1.6 ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
    -webkit-font-smoothing: antialiased;
  }
  main { max-width: 30rem; width: 100%; text-align: center; }
  .mark {
    width: 48px; height: 48px; margin: 0 auto 24px; border-radius: 9999px;
    border: 1px solid rgba(0,0,0,0.14); display: flex; align-items: center; justify-content: center;
  }
  h1 { font-size: 1.5rem; line-height: 1.3; margin: 0 0 8px; font-weight: 700; }
  p { margin: 0 0 8px; color: #383838; }
  p.last { margin-bottom: 32px; }
  .code {
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
    color: #141414; overflow-wrap: anywhere;
  }
  .actions { display: flex; flex-wrap: wrap; gap: 12px; justify-content: center; }
  a {
    display: inline-block; padding: 10px 18px; border-radius: 8px;
    text-decoration: none; font-size: 0.9375rem; font-weight: 500;
  }
  /* Monochrome, matching the :root.light tokens in globals.css (--bg-base, --text-100/200/300,
     --border-default/strong, --brand, --brand-ink). This page is a self-contained HTML response
     from a route handler and cannot import the stylesheet, so the values are inlined and have to be
     updated by hand when the brand changes. */
  a.primary { background: #09090B; color: #FFFFFF; }
  a.primary:hover { background: #000000; }
  a.secondary { border: 1px solid rgba(0,0,0,0.14); color: #141414; }
  a.secondary:hover { border-color: rgba(0,0,0,0.22); }
  a:focus-visible { outline: 2px solid #09090B; outline-offset: 2px; }
</style>
</head>
<body>
<main>
  <div class="mark" aria-hidden="true">
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="#4A4A4A" stroke-width="2" stroke-linecap="round">
      <path d="M9 15l6-6"></path>
      <path d="M11 6l.5-.5a4.95 4.95 0 017 7l-.5.5"></path>
      <path d="M13 18l-.5.5a4.95 4.95 0 01-7-7l.5-.5"></path>
    </svg>
  </div>
  <h1>This link doesn&#39;t exist</h1>
  <p>${detail}</p>
  <p class="last">It may have been deleted, or the address may have a typo. Check with whoever shared it.</p>
  <div class="actions">
    <a class="primary" href="/">Go to TRIMS</a>
    <a class="secondary" href="/signup">Create your own short links</a>
  </div>
</main>
</body>
</html>`;

  return new Response(body, {
    status: 404,
    headers: {
      "Content-Type": "text/html; charset=utf-8",
      // A dead link must never be cached as if it were content, and must never
      // be indexed even by a crawler that ignores the meta tag.
      "Cache-Control": "no-store",
      "X-Robots-Tag": "noindex, nofollow",
      Vary: varyAccept(null),
    },
  });
}
