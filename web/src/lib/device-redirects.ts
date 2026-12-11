/**
 * The device-override rules, as the form shows them.
 *
 * This mirrors device_redirects.go on the backend, which is the authority: the server
 * rejects a blanket replacement and clears redundant rows regardless of what the browser
 * did. The point of a client copy is to say so while the user types, instead of after they
 * press Create and receive an error about a form they have already scrolled past.
 *
 * Kept as a pure function with no React in it so the two sides can be compared line for
 * line, and so it can be tested without rendering anything.
 */

/** Compares URLs the way a visitor experiences them: case of scheme and host, and a trailing slash, do not matter. */
function canonicalTarget(u: string): string {
  const s = u.trim();
  const i = s.indexOf("://");
  if (i < 0) return s.replace(/\/+$/, "");
  const scheme = s.slice(0, i).toLowerCase();
  const rest = s.slice(i + 3);
  const slash = rest.indexOf("/");
  const host = (slash < 0 ? rest : rest.slice(0, slash)).toLowerCase();
  const path = slash < 0 ? "" : rest.slice(slash);
  return `${scheme}://${host}${path}`.replace(/\/+$/, "");
}

function sameTarget(a: string, b: string): boolean {
  return canonicalTarget(a) === canonicalTarget(b);
}

export type DeviceRedirectAnalysis = {
  /** Per row: true when the override equals the destination and therefore does nothing. */
  redundant: boolean[];
  /** True when every row is filled with one URL that is not the destination. */
  replacesDestination: boolean;
  /** The URL every device is sent to, when replacesDestination is true. */
  sharedTarget: string;
};

export function analyzeDeviceRedirects(destination: string, overrides: string[]): DeviceRedirectAnalysis {
  const dest = destination.trim();
  const values = overrides.map((v) => v.trim());

  const redundant = values.map((v) => v !== "" && dest !== "" && sameTarget(v, dest));

  // Redundant rows are cleared on save, so for the blanket check they count as empty:
  // exactly as the server sees them after normalisation.
  const effective = values.map((v, i) => (redundant[i] ? "" : v));
  const allFilled = effective.length > 0 && effective.every((v) => v !== "");
  const shared = allFilled && effective.every((v) => sameTarget(v, effective[0]));

  return {
    redundant,
    replacesDestination: shared,
    sharedTarget: shared ? effective[0] : "",
  };
}
