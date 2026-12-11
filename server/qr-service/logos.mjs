// Built-in brand logos, rendered locally from Simple Icons (CC0 icon data).
//
// They are generated, not hotlinked: a QR that depends on a third-party URL at
// render time breaks when that URL moves, and the render path has no network
// access by design (remote logos are fetched by the Go backend through its SSRF
// guard and arrive here as data URIs).
//
// Each logo is the brand glyph in a rounded "app icon" tile. A bare monochrome
// glyph in the middle of a QR reads as more modules; the tile separates it.
// The marks remain trademarks of their owners. They are offered so a customer can
// point a code at their own profile on that network.

import {
  siInstagram, siSnapchat, siYoutube, siX, siLinkedin, siFacebook, siTiktok, siWhatsapp, siPinterest, siDiscord,
  siTelegram, siSpotify, siGithub, siTwitch, siThreads, siReddit, siGooglemaps, siAppstore, siGoogleplay, siPaypal,
} from "simple-icons";

const BRANDS = {
  instagram: { icon: siInstagram, tile: { gradient: ["#FEDA75", "#FA7E1E", "#D62976", "#962FBF", "#4F5BD5"] }, glyph: "#FFFFFF" },
  snapchat: { icon: siSnapchat, tile: "#FFFC00", glyph: "#000000" },
  youtube: { icon: siYoutube, tile: "#FFFFFF", glyph: "#FF0000" },
  x: { icon: siX, tile: "#000000", glyph: "#FFFFFF" },
  linkedin: { icon: siLinkedin, tile: "#0A66C2", glyph: "#FFFFFF" },
  facebook: { icon: siFacebook, tile: "#FFFFFF", glyph: "#0866FF" },
  tiktok: { icon: siTiktok, tile: "#000000", glyph: "#FFFFFF" },
  whatsapp: { icon: siWhatsapp, tile: "#FFFFFF", glyph: "#25D366" },
  pinterest: { icon: siPinterest, tile: "#FFFFFF", glyph: "#BD081C" },
  discord: { icon: siDiscord, tile: "#5865F2", glyph: "#FFFFFF" },
  telegram: { icon: siTelegram, tile: "#FFFFFF", glyph: "#26A5E4" },
  spotify: { icon: siSpotify, tile: "#000000", glyph: "#1ED760" },
  github: { icon: siGithub, tile: "#181717", glyph: "#FFFFFF" },
  twitch: { icon: siTwitch, tile: "#9146FF", glyph: "#FFFFFF" },
  threads: { icon: siThreads, tile: "#000000", glyph: "#FFFFFF" },
  reddit: { icon: siReddit, tile: "#FFFFFF", glyph: "#FF4500" },
  googlemaps: { icon: siGooglemaps, tile: "#FFFFFF", glyph: "#EA4335" },
  appstore: { icon: siAppstore, tile: { gradient: ["#1F67F3", "#1AC8FC"] }, glyph: "#FFFFFF" },
  googleplay: { icon: siGoogleplay, tile: "#FFFFFF", glyph: "#01875F" },
  paypal: { icon: siPaypal, tile: "#FFFFFF", glyph: "#003087" },
};

export const BRAND_LOGO_IDS = Object.keys(BRANDS);

/** Labels for the studio's quick-logo buttons. */
export const BRAND_LOGO_LABELS = {
  instagram: "Instagram", snapchat: "Snapchat", youtube: "YouTube", x: "X", linkedin: "LinkedIn",
  facebook: "Facebook", tiktok: "TikTok", whatsapp: "WhatsApp", pinterest: "Pinterest", discord: "Discord",
  telegram: "Telegram", spotify: "Spotify", github: "GitHub", twitch: "Twitch", threads: "Threads",
  reddit: "Reddit", googlemaps: "Google Maps", appstore: "App Store", googleplay: "Google Play", paypal: "PayPal",
};

function tileSvg({ icon, tile, glyph }) {
  // 64x64 tile, 24x24 glyph scaled to 40 and centred.
  let fill = tile;
  let defs = "";
  if (typeof tile === "object") {
    const stops = tile.gradient
      .map((c, i) => `<stop offset="${(i / (tile.gradient.length - 1)).toFixed(3)}" stop-color="${c}"/>`)
      .join("");
    defs = `<defs><linearGradient id="g" x1="0" y1="1" x2="1" y2="0">${stops}</linearGradient></defs>`;
    fill = "url(#g)";
  }
  return `<svg xmlns="http://www.w3.org/2000/svg" width="256" height="256" viewBox="0 0 64 64">${defs}` +
    `<rect width="64" height="64" rx="14" fill="${fill}"/>` +
    `<g transform="translate(12 12) scale(1.6667)"><path d="${icon.path}" fill="${glyph}"/></g></svg>`;
}

const cache = new Map();

/** data:image/svg+xml URI for a built-in brand, or null for an unknown id. */
export function brandLogoDataUri(id) {
  const b = BRANDS[id];
  if (!b) return null;
  if (!cache.has(id)) {
    cache.set(id, `data:image/svg+xml;base64,${Buffer.from(tileSvg(b)).toString("base64")}`);
  }
  return cache.get(id);
}
