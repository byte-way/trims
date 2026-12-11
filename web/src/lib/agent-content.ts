export const HOME_MARKDOWN = `# TRIMS

TRIMS is a link-management platform for branded short links, dynamic QR codes, and privacy-aware analytics. Teams use it to create durable links, organize campaigns, understand real human and bot traffic, and measure every click and scan.

## What you can do

- Create and manage short links with custom aliases and domains.
- Generate editable QR codes whose scan URLs remain stable.
- Inspect geography, device, referrer, and funnel analytics.
- Separate clients into workspaces with roles, reports, and audit history.
- Automate integrations through scoped API tokens, webhooks, and workflows.

## Agent resources

- [Documentation](https://trims.app/docs)
- [API reference](https://trims.app/api-reference)
- [OpenAPI 3.0 specification](https://api.trims.app/openapi.json)
- [Sitemap](https://trims.app/sitemap.xml)
- [LLM discovery file](https://trims.app/llms.txt)
- [Pricing](https://trims.app/pricing)

The public REST API is served from https://api.trims.app. Authenticate API requests with a scoped key in the Authorization header using the Bearer scheme. Error responses are JSON and include a stable code, human-readable message, HTTP status, and resolution hint.
`;

export function acceptsMarkdown(accept: string | null): boolean {
  if (!accept) return false;
  const quality = new Map<string, number>();
  for (const part of accept.toLowerCase().split(",")) {
    const [type, ...params] = part.trim().split(";");
    let q = 1;
    for (const param of params) {
      const match = param.trim().match(/^q=(0(?:\.\d+)?|1(?:\.0+)?)$/);
      if (match) q = Number(match[1]);
    }
    quality.set(type, Math.max(quality.get(type) ?? 0, q));
  }
  const markdown = quality.get("text/markdown") ?? 0;
  const html = quality.get("text/html") ?? quality.get("application/xhtml+xml") ?? 0;
  return markdown > 0 && markdown >= html;
}

export function varyAccept(existing: string | null): string {
  const fields = new Set((existing ?? "").split(",").map((v) => v.trim()).filter(Boolean));
  fields.add("Accept");
  fields.add("Accept-Encoding");
  return [...fields].join(", ");
}
