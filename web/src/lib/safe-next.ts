/**
 * Returns `raw` only when it is a same-site path ("/dashboard?x=1"), otherwise
 * `fallback`, so /login?next=https://evil.example cannot send a user, right
 * after a real sign-in, to an attacker's page that asks for their 2FA code
 * again. "//evil" and "/\evil" are protocol-relative and are refused too.
 */
export function safeNextPath(raw: string | null | undefined, fallback = "/dashboard"): string {
  const v = (raw ?? "").trim();
  if (!v.startsWith("/") || v.startsWith("//") || v.startsWith("/\\")) return fallback;
  // Control characters (e.g. a tab before "//") can be normalised away by browsers.
  if (/[\u0000-\u001f\u007f]/.test(v)) return fallback;
  try {
    const u = new URL(v, "https://placeholder.invalid");
    if (u.origin !== "https://placeholder.invalid") return fallback;
    // Checked again after parsing. The parser resolves dot segments, so
    // "/.//evil.example", "/..//evil.example", "/%2e//evil.example" and
    // "/a/..//evil.example" all come out as the pathname "//evil.example":
    // protocol-relative again, which router.push sends off-site.
    const out = u.pathname + u.search + u.hash;
    if (out.startsWith("//") || out.startsWith("/\\")) return fallback;
    return out;
  } catch {
    return fallback;
  }
}
