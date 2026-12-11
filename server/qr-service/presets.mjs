// Preset catalogue for the Trims QR renderer.
//
// Every preset is a partial design in the public payload format (snake_case, the
// same shape POST /api/qr/{code} accepts), so a preset is nothing more than
// defaults merged under whatever the caller sends. The frontend fetches this same
// list through GET /api/qr/presets, which is what keeps the studio thumbnails and
// the server render from drifting apart.
//
// Colour choices are constrained by scannability, not only by the brand:
//   * Light-on-dark ("inverted") presets are kept where the brief asks for them,
//     and flagged `inverted: true` so the studio can warn that some older scanner
//     apps cannot read them. Every preset is still decoded before it ships.
//   * Discord's brief (indigo dots on a blurple background) has almost no contrast,
//     so the background is a pale blurple tint and the dots carry the brand colour.
//   * "Glass" cannot blur: QR rendering has no filter pass. It is translucent dark
//     modules on a transparent background, which reads as glass over a photo.
//   * "Galaxy" cannot scatter stars inside the code without breaking modules. The
//     circle shape already adds decorative dots outside the data area, which is
//     the safe place for them, over a deep radial purple.

const linear = (rotationDeg, ...colors) => ({
  type: "linear",
  rotation: rotationDeg,
  color_stops: colors.map((color, i) => ({ offset: colors.length === 1 ? 0 : i / (colors.length - 1), color })),
});
const radial = (...colors) => ({
  type: "radial",
  rotation: 0,
  color_stops: colors.map((color, i) => ({ offset: colors.length === 1 ? 0 : i / (colors.length - 1), color })),
});

export const PRESETS = {
  // Social
  instagram: {
    group: "social", label: "Instagram",
    design: {
      shape: "circle", dot_style: "rounded",
      dot_gradient: linear(45, "#833AB4", "#E1306C", "#F77737"),
      corner_square_style: "extra-rounded", corner_square_color: "#C13584",
      corner_dot_style: "dot", corner_dot_color: "#E1306C",
      background_color: "#FFFFFF", brand_logo: "instagram",
    },
  },
  snapchat: {
    group: "social", label: "Snapchat",
    design: {
      dot_style: "square", dot_color: "#000000",
      corner_square_style: "extra-rounded", corner_square_color: "#000000",
      corner_dot_style: "square", corner_dot_color: "#000000",
      background_color: "#FFFC00", brand_logo: "snapchat",
    },
  },
  youtube: {
    group: "social", label: "YouTube",
    design: {
      dot_style: "square", dot_color: "#FF0000",
      corner_square_style: "square", corner_square_color: "#CC0000",
      corner_dot_style: "square", corner_dot_color: "#282828",
      background_color: "#FFFFFF", brand_logo: "youtube",
    },
  },
  twitter_x: {
    group: "social", label: "X (Twitter)",
    design: {
      dot_style: "square", dot_color: "#000000",
      corner_square_style: "square", corner_square_color: "#000000",
      corner_dot_style: "square", corner_dot_color: "#000000",
      background_color: "#FFFFFF", brand_logo: "x",
    },
  },
  linkedin: {
    group: "social", label: "LinkedIn",
    design: {
      dot_style: "rounded", dot_color: "#0A66C2",
      corner_square_style: "extra-rounded", corner_square_color: "#004182",
      corner_dot_style: "dot", corner_dot_color: "#0A66C2",
      background_color: "#FFFFFF", brand_logo: "linkedin",
    },
  },
  facebook: {
    group: "social", label: "Facebook",
    design: {
      dot_style: "rounded", dot_color: "#1877F2",
      corner_square_style: "extra-rounded", corner_square_color: "#0B5FCC",
      corner_dot_style: "dot", corner_dot_color: "#1877F2",
      background_color: "#E7F0FD", brand_logo: "facebook",
    },
  },
  tiktok: {
    group: "social", label: "TikTok", inverted: true,
    design: {
      dot_style: "rounded",
      dot_gradient: linear(135, "#FFFFFF", "#FFD1DC", "#FE2C55"),
      corner_square_style: "extra-rounded", corner_square_color: "#25F4EE",
      corner_dot_style: "dot", corner_dot_color: "#FE2C55",
      background_color: "#000000", brand_logo: "tiktok",
    },
  },
  whatsapp: {
    group: "social", label: "WhatsApp",
    design: {
      dot_style: "rounded",
      dot_gradient: linear(45, "#075E54", "#128C7E", "#25D366"),
      corner_square_style: "extra-rounded", corner_square_color: "#075E54",
      corner_dot_style: "dot", corner_dot_color: "#128C7E",
      background_color: "#FFFFFF", brand_logo: "whatsapp",
    },
  },
  pinterest: {
    group: "social", label: "Pinterest",
    design: {
      dot_style: "rounded", dot_color: "#E60023",
      corner_square_style: "extra-rounded", corner_square_color: "#BD081C",
      corner_dot_style: "dot", corner_dot_color: "#E60023",
      background_color: "#FFFFFF", brand_logo: "pinterest",
    },
  },
  discord: {
    group: "social", label: "Discord",
    design: {
      dot_style: "rounded",
      dot_gradient: linear(45, "#3C45A5", "#5865F2"),
      corner_square_style: "extra-rounded", corner_square_color: "#3C45A5",
      corner_dot_style: "dot", corner_dot_color: "#5865F2",
      background_color: "#EEF0FF", brand_logo: "discord",
    },
  },
  // Telegram's own blue (#26A5E4) is too light to scan on white, so the modules
  // run between two deeper blues and the brand blue stays in the logo.
  telegram: {
    group: "social", label: "Telegram",
    design: {
      dot_style: "rounded",
      dot_gradient: linear(45, "#1B5E96", "#1C7DC4"),
      corner_square_style: "extra-rounded", corner_square_color: "#1B5E96",
      corner_dot_style: "dot", corner_dot_color: "#1C7DC4",
      background_color: "#EEF7FC", brand_logo: "telegram",
    },
  },
  spotify: {
    group: "social", label: "Spotify", inverted: true,
    design: {
      dot_style: "dots", dot_color: "#1ED760",
      corner_square_style: "extra-rounded", corner_square_color: "#1ED760",
      corner_dot_style: "dot", corner_dot_color: "#FFFFFF",
      background_color: "#121212", brand_logo: "spotify",
    },
  },
  github: {
    group: "social", label: "GitHub",
    design: {
      dot_style: "square", dot_color: "#1F2328",
      corner_square_style: "extra-rounded", corner_square_color: "#1F2328",
      corner_dot_style: "dot", corner_dot_color: "#8250DF",
      background_color: "#FFFFFF", brand_logo: "github",
    },
  },
  twitch: {
    group: "social", label: "Twitch",
    design: {
      dot_style: "classy", dot_color: "#772CE8",
      corner_square_style: "square", corner_square_color: "#5C16C5",
      corner_dot_style: "square", corner_dot_color: "#9146FF",
      background_color: "#FFFFFF", brand_logo: "twitch",
    },
  },
  threads: {
    group: "social", label: "Threads",
    design: {
      dot_style: "dots", dot_color: "#000000",
      corner_square_style: "dot", corner_square_color: "#000000",
      corner_dot_style: "dot", corner_dot_color: "#000000",
      background_color: "#FFFFFF", brand_logo: "threads",
    },
  },
  // Reddit orange (#FF4500) is at the edge of scannable on white: it is kept for
  // the small corner centres and the modules use a darker burnt orange.
  reddit: {
    group: "social", label: "Reddit",
    design: {
      dot_style: "rounded", dot_color: "#D93A00",
      corner_square_style: "extra-rounded", corner_square_color: "#B83000",
      corner_dot_style: "dot", corner_dot_color: "#FF4500",
      background_color: "#FFFFFF", brand_logo: "reddit",
    },
  },

  // Style
  neon: {
    group: "style", label: "Neon", inverted: true,
    design: {
      dot_style: "extra-rounded",
      dot_gradient: linear(45, "#39FF14", "#00FFC6"),
      corner_square_style: "extra-rounded", corner_square_color: "#39FF14",
      corner_dot_style: "dot", corner_dot_color: "#00FFC6",
      background_color: "#000000",
    },
  },
  minimal: {
    group: "style", label: "Minimal",
    design: {
      dot_style: "square", dot_color: "#000000",
      corner_square_style: "square", corner_square_color: "#000000",
      corner_dot_style: "square", corner_dot_color: "#000000",
      background_color: "#FFFFFF",
    },
  },
  gradient_sunset: {
    group: "style", label: "Sunset",
    design: {
      dot_style: "rounded",
      dot_gradient: radial("#E8590C", "#D6336C"),
      corner_square_style: "extra-rounded", corner_square_color: "#D9480F",
      corner_dot_style: "dot", corner_dot_color: "#C2255C",
      background_color: "#FFFFFF",
    },
  },
  gradient_ocean: {
    group: "style", label: "Ocean",
    design: {
      dot_style: "classy-rounded",
      dot_gradient: linear(45, "#1D4ED8", "#0F766E"),
      corner_square_style: "extra-rounded", corner_square_color: "#1E40AF",
      corner_dot_style: "dot", corner_dot_color: "#0F766E",
      background_color: "#FFFFFF",
    },
  },
  glass: {
    group: "style", label: "Glass",
    design: {
      dot_style: "rounded", dot_color: "rgba(15,23,42,0.78)",
      corner_square_style: "extra-rounded", corner_square_color: "rgba(15,23,42,0.88)",
      corner_dot_style: "dot", corner_dot_color: "rgba(15,23,42,0.88)",
      background_transparent: true,
    },
  },
  retro: {
    group: "style", label: "Retro",
    design: {
      dot_style: "square", dot_color: "#4A2C17",
      corner_square_style: "square", corner_square_color: "#3B2312",
      corner_dot_style: "square", corner_dot_color: "#3B2312",
      background_color: "#F5ECD7",
    },
  },
  galaxy: {
    group: "style", label: "Galaxy", inverted: true,
    design: {
      shape: "circle", dot_style: "dots", dot_color: "#FFFFFF",
      corner_square_style: "extra-rounded", corner_square_color: "#E9D5FF",
      corner_dot_style: "dot", corner_dot_color: "#FFFFFF",
      background_gradient: radial("#3B0764", "#12002B"),
      background_color: "#1E0538",
    },
  },
  pastel: {
    group: "style", label: "Pastel",
    design: {
      // Pastel pink is too light to scan on white, so the modules sit at the
      // deep end of the pink range and the softness comes from the shapes.
      dot_style: "rounded", dot_color: "#C2417A",
      corner_square_style: "extra-rounded", corner_square_color: "#D6608F",
      corner_dot_style: "dot", corner_dot_color: "#C2417A",
      background_color: "#FFFFFF",
    },
  },
  gold: {
    group: "style", label: "Gold", inverted: true,
    design: {
      dot_style: "square",
      dot_gradient: linear(45, "#B8860B", "#FFD700", "#DAA520"),
      corner_square_style: "square", corner_square_color: "#D4AF37",
      corner_dot_style: "square", corner_dot_color: "#FFD700",
      background_color: "#000000",
    },
  },
  carbon: {
    group: "style", label: "Carbon", inverted: true,
    design: {
      dot_style: "square", dot_color: "#C9CED6",
      corner_square_style: "square", corner_square_color: "#E5E7EB",
      corner_dot_style: "square", corner_dot_color: "#E5E7EB",
      background_color: "#1F2328",
    },
  },

  // Creative
  // The options the other groups leave alone: background gradients, three-stop
  // gradients, the circle shape and mixed corner shapes. Same contrast rules.
  aurora: {
    group: "creative", label: "Aurora",
    design: {
      dot_style: "dots",
      dot_gradient: linear(135, "#0E7490", "#6D28D9"),
      corner_square_style: "extra-rounded", corner_square_color: "#0E7490",
      corner_dot_style: "dot", corner_dot_color: "#6D28D9",
      background_gradient: linear(135, "#ECFEFF", "#F5F3FF"),
      background_color: "#F0FDFF",
    },
  },
  prism: {
    group: "creative", label: "Prism",
    design: {
      dot_style: "rounded",
      dot_gradient: linear(45, "#1D4ED8", "#9333EA", "#DB2777"),
      corner_square_style: "dot", corner_square_color: "#1D4ED8",
      corner_dot_style: "dot", corner_dot_color: "#DB2777",
      background_color: "#FFFFFF",
    },
  },
  candy: {
    group: "creative", label: "Candy",
    design: {
      dot_style: "dots",
      dot_gradient: radial("#BE185D", "#7C3AED"),
      corner_square_style: "extra-rounded", corner_square_color: "#BE185D",
      corner_dot_style: "dot", corner_dot_color: "#7C3AED",
      background_color: "#FFF5FA",
    },
  },
  royal: {
    group: "creative", label: "Royal",
    design: {
      dot_style: "classy-rounded", dot_color: "#1E1B4B",
      corner_square_style: "extra-rounded", corner_square_color: "#1E1B4B",
      corner_dot_style: "dot", corner_dot_color: "#A16207",
      background_color: "#FFFBEB",
    },
  },
  coffee: {
    group: "creative", label: "Coffee",
    design: {
      dot_style: "rounded", dot_color: "#4B2E1E",
      corner_square_style: "extra-rounded", corner_square_color: "#3B2416",
      corner_dot_style: "dot", corner_dot_color: "#8B5E34",
      background_color: "#F5EBDD",
    },
  },
  // A round sticker: the circle shape with circular corners all the way in.
  stamp: {
    group: "creative", label: "Stamp",
    design: {
      shape: "circle", dot_style: "classy-rounded", dot_color: "#9F1239",
      corner_square_style: "dot", corner_square_color: "#881337",
      corner_dot_style: "dot", corner_dot_color: "#9F1239",
      background_color: "#FFF1F2",
    },
  },
  cyber: {
    group: "creative", label: "Cyber", inverted: true,
    design: {
      dot_style: "classy",
      dot_gradient: linear(45, "#22D3EE", "#E879F9"),
      corner_square_style: "square", corner_square_color: "#22D3EE",
      corner_dot_style: "square", corner_dot_color: "#E879F9",
      background_color: "#0B0B1A",
    },
  },
  blueprint: {
    group: "creative", label: "Blueprint", inverted: true,
    design: {
      dot_style: "square", dot_color: "#FFFFFF",
      corner_square_style: "square", corner_square_color: "#BFDBFE",
      corner_dot_style: "square", corner_dot_color: "#FFFFFF",
      background_color: "#1E3A8A",
    },
  },
  terminal: {
    group: "creative", label: "Terminal", inverted: true,
    design: {
      dot_style: "square", dot_color: "#22C55E",
      corner_square_style: "square", corner_square_color: "#4ADE80",
      corner_dot_style: "square", corner_dot_color: "#4ADE80",
      background_color: "#0A0A0A",
    },
  },

  // Business
  qr_dark: {
    group: "business", label: "Classic dark",
    design: {
      dot_style: "square", dot_color: "#000000",
      corner_square_style: "square", corner_square_color: "#000000",
      corner_dot_style: "square", corner_dot_color: "#000000",
      background_color: "#FFFFFF",
    },
  },
  qr_white: {
    group: "business", label: "Inverted", inverted: true,
    design: {
      dot_style: "square", dot_color: "#FFFFFF",
      corner_square_style: "square", corner_square_color: "#FFFFFF",
      corner_dot_style: "square", corner_dot_color: "#FFFFFF",
      background_color: "#000000",
    },
  },
  // Where a printed code most often points: a location, an app, a payment.
  maps: {
    group: "business", label: "Location",
    design: {
      dot_style: "rounded", dot_color: "#1A73E8",
      corner_square_style: "extra-rounded", corner_square_color: "#1967D2",
      corner_dot_style: "dot", corner_dot_color: "#D93025",
      background_color: "#FFFFFF", brand_logo: "googlemaps",
    },
  },
  app_store: {
    group: "business", label: "App Store",
    design: {
      dot_style: "rounded",
      dot_gradient: linear(45, "#0A3D91", "#0B6FD8"),
      corner_square_style: "extra-rounded", corner_square_color: "#0A3D91",
      corner_dot_style: "dot", corner_dot_color: "#0B6FD8",
      background_color: "#FFFFFF", brand_logo: "appstore",
    },
  },
  google_play: {
    group: "business", label: "Google Play",
    design: {
      dot_style: "square", dot_color: "#202124",
      corner_square_style: "extra-rounded", corner_square_color: "#01875F",
      corner_dot_style: "dot", corner_dot_color: "#1A73E8",
      background_color: "#FFFFFF", brand_logo: "googleplay",
    },
  },
  paypal: {
    group: "business", label: "PayPal",
    design: {
      dot_style: "rounded",
      dot_gradient: linear(45, "#002C8A", "#0070E0"),
      corner_square_style: "extra-rounded", corner_square_color: "#002C8A",
      corner_dot_style: "dot", corner_dot_color: "#0070E0",
      background_color: "#FFFFFF", brand_logo: "paypal",
    },
  },
  branded: {
    group: "business", label: "Your brand", dynamic: true,
    // Filled from primary_color / secondary_color at render time; see expandPreset.
    design: {
      dot_style: "rounded",
      corner_square_style: "extra-rounded",
      corner_dot_style: "dot",
      background_color: "#FFFFFF",
    },
  },
};

export const PRESET_GROUPS = [
  { id: "social", label: "Social media" },
  { id: "style", label: "Style" },
  { id: "creative", label: "Creative" },
  { id: "business", label: "Business" },
];

const HEX = /^#(?:[0-9a-f]{3}|[0-9a-f]{6})$/i;

/**
 * Resolves a preset name to a design. Unknown names return null rather than
 * throwing so the caller can return a 400 naming the bad value.
 *
 * `branded` derives its colours from the caller's primary/secondary colours:
 * the gradient runs primary -> secondary, the eyes take primary so the three
 * finder patterns stay solid and high-contrast.
 */
export function expandPreset(name, { primary_color, secondary_color } = {}) {
  const p = PRESETS[name];
  if (!p) return null;
  const design = structuredClone(p.design);
  if (name === "branded") {
    const primary = HEX.test(primary_color ?? "") ? primary_color : "#0F172A";
    const secondary = HEX.test(secondary_color ?? "") ? secondary_color : primary;
    design.dot_gradient = linear(45, primary, secondary);
    design.corner_square_color = primary;
    design.corner_dot_color = secondary;
  }
  return design;
}

/** The public catalogue: what GET /api/qr/presets returns. */
export function presetCatalogue() {
  return {
    groups: PRESET_GROUPS,
    presets: Object.entries(PRESETS).map(([id, p]) => ({
      id,
      label: p.label,
      group: p.group,
      inverted: Boolean(p.inverted),
      dynamic: Boolean(p.dynamic),
      design: expandPreset(id),
    })),
  };
}
