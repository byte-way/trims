import { ImageResponse } from "next/og";

/**
 * Social preview card for trims.app.
 *
 * The Twitter metadata declares `card: "summary_large_image"`, so there must be an
 * og:image; without one, scrapers fall back to the small text-only card with a
 * placeholder glyph.
 *
 * Generated rather than a committed PNG so the card cannot fall out of step with
 * the brand colour. This file is a route with `runtime = "edge"` declared, which
 * the static icon conventions cannot provide.
 *
 * Next's file-based convention picks this up automatically and emits both og:image
 * and twitter:image, so nothing should be added to generateMetadata by hand; doing
 * that would produce two competing tags. It does require `metadataBase` to be set
 * in the root layout, otherwise the emitted URL is relative and every scraper
 * rejects it.
 *
 * Layout is flexbox-only and type-only on purpose: satori (what renders this)
 * supports a subset of CSS with no grid, and pulling a remote font or image at
 * render time is the usual reason these cards fail in production rather than
 * locally.
 */

export const runtime = "edge";

export const alt = "TRIMS - one short link, many destinations";
export const size = { width: 1200, height: 630 };
export const contentType = "image/png";

// Monochrome, like the rest of the brand: ink on white, matching the light site.
//
// Literals rather than var() because this renders outside the document, with no
// CSS cascade, so these have to be updated by hand when the theme changes.
const BG = "#FFFFFF";
const INK = "#09090B";
const MUTED = "#71717A";
const LINE = "#E4E4E7";

export default function Image() {
  return new ImageResponse(
    (
      <div
        style={{
          width: "100%",
          height: "100%",
          display: "flex",
          flexDirection: "column",
          justifyContent: "space-between",
          background: BG,
          padding: "72px 80px",
        }}
      >
        {/* Wordmark. A solid block rather than a logo file: no network fetch at
            render time, which is the usual reason these cards render locally and
            then come out blank in production. */}
        <div style={{ display: "flex", alignItems: "center", gap: 18 }}>
          <div
            style={{
              width: 40,
              height: 40,
              borderRadius: 10,
              background: INK,
            }}
          />
          <div
            style={{
              fontSize: 30,
              fontWeight: 700,
              color: INK,
              letterSpacing: "0.16em",
            }}
          >
            TRIMS
          </div>
        </div>

        {/* The claim. Kept to one sentence: at the size this appears in
            a timeline, anything longer is unreadable texture. */}
        <div style={{ display: "flex", flexDirection: "column" }}>
          <div
            style={{
              fontSize: 76,
              fontWeight: 700,
              color: INK,
              lineHeight: 1.05,
              letterSpacing: "-0.03em",
            }}
          >
            One link.
          </div>
          {/* Second line carries the emphasis through weight and a muted tone
              rather than a colour, so the card stays hue-free. */}
          <div
            style={{
              fontSize: 76,
              fontWeight: 700,
              color: MUTED,
              lineHeight: 1.05,
              letterSpacing: "-0.03em",
            }}
          >
            Every destination.
          </div>
          <div
            style={{
              marginTop: 28,
              fontSize: 30,
              color: MUTED,
              lineHeight: 1.4,
              maxWidth: 900,
            }}
          >
            Route by country, device, or an A/B split. Then see which link earned the sale.
          </div>
        </div>

        <div
          style={{
            display: "flex",
            alignItems: "center",
            justifyContent: "space-between",
            borderTop: `1px solid ${LINE}`,
            paddingTop: 28,
          }}
        >
          <div style={{ fontSize: 26, color: INK, fontWeight: 600 }}>trims.app</div>
          <div style={{ fontSize: 24, color: MUTED }}>
            Unlimited links on the free plan
          </div>
        </div>
      </div>
    ),
    { ...size },
  );
}
