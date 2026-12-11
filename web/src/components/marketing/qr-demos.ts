// Sample QR styles for the homepage's QR preview.
//
// Plain data with no imports, on purpose: scripts/check-qr-plate-contrast.mjs loads
// this file and fails the build if any colour is not an opaque hex, or if a code
// colour is lighter than its background or under 7:1 against it. These codes are
// judged at a glance and scanned off a screen, in either theme, so they are held to
// more than the 3:1 the QR presets need.

export interface QRDemo {
  name: string;
  shape: "square" | "circle";
  dots: "square" | "rounded" | "dots" | "classy" | "classy-rounded" | "extra-rounded";
  /** One colour, or two for a 45-degree gradient. */
  colors: string[];
  corner: "square" | "dot" | "extra-rounded";
  cornerColor: string;
  cornerDot: "square" | "dot";
  cornerDotColor: string;
  background: string;
}

export const QR_DEMOS: QRDemo[] = [
  { name: "Classic", shape: "square", dots: "square", colors: ["#141414"], corner: "square", cornerColor: "#141414", cornerDot: "square", cornerDotColor: "#141414", background: "#FFFFFF" },
  { name: "Gradient", shape: "square", dots: "rounded", colors: ["#4C1D95", "#9D174D"], corner: "extra-rounded", cornerColor: "#4C1D95", cornerDot: "dot", cornerDotColor: "#9D174D", background: "#FFFFFF" },
  { name: "Dots", shape: "square", dots: "dots", colors: ["#064E3B"], corner: "dot", cornerColor: "#064E3B", cornerDot: "dot", cornerDotColor: "#064E3B", background: "#ECFDF5" },
  { name: "Stamp", shape: "circle", dots: "classy-rounded", colors: ["#9F1239"], corner: "dot", cornerColor: "#881337", cornerDot: "dot", cornerDotColor: "#9F1239", background: "#FFF1F2" },
  { name: "Retro", shape: "square", dots: "square", colors: ["#4A2C17"], corner: "square", cornerColor: "#3B2312", cornerDot: "square", cornerDotColor: "#3B2312", background: "#F5ECD7" },
];
