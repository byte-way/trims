// The installed @cloudflare/next-on-pages (1.13.x) maps "./fetch-handler" to a
// types file it does not ship, so TypeScript would treat the import in
// src/edge-entry.ts as an implicit any and fail the strict build.
declare module "@cloudflare/next-on-pages/fetch-handler" {
  const handler: {
    fetch(request: Request, env: unknown, ctx: unknown): Promise<Response>;
  };
  export default handler;
}
