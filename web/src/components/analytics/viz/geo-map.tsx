"use client";

import { useCallback, useMemo, useRef, useState } from "react";
import {
  ComposableMap,
  Geographies,
  Geography,
  ZoomableGroup,
} from "react-simple-maps";
import { scaleSequential } from "d3-scale";
import { interpolateRgb } from "d3-interpolate";
import { motion, AnimatePresence } from "framer-motion";
import { IconMinus, IconPlus, IconRefresh } from "@tabler/icons-react";
import { CHART_COLORS } from "./tokens";
import { normalizeCountryName } from "./country-codes";
import { CountryFlag } from "../country-flag";

const GEO_URL =
  "https://cdn.jsdelivr.net/npm/world-atlas@2/countries-110m.json";

// Maps ISO 3166-1 alpha-2 codes to the exact name(s) used in world-atlas@2
// TopoJSON `properties.name`. This is the critical bridge between backend
// data (which stores 2-letter codes like "BR") and the map geometry.
const CODE_TO_TOPO_NAMES: Record<string, string[]> = {
  US: ["United States of America"],
  GB: ["United Kingdom"],
  DE: ["Germany"],
  FR: ["France"],
  CA: ["Canada"],
  AU: ["Australia"],
  JP: ["Japan"],
  IN: ["India"],
  BR: ["Brazil"],
  CN: ["China"],
  RU: ["Russia"],
  KR: ["South Korea"],
  MX: ["Mexico"],
  IT: ["Italy"],
  ES: ["Spain"],
  NL: ["Netherlands"],
  SE: ["Sweden"],
  NO: ["Norway"],
  DK: ["Denmark"],
  FI: ["Finland"],
  PL: ["Poland"],
  BE: ["Belgium"],
  CH: ["Switzerland"],
  AT: ["Austria"],
  IE: ["Ireland"],
  PT: ["Portugal"],
  GR: ["Greece"],
  TR: ["Turkey"],
  IL: ["Israel"],
  ZA: ["South Africa"],
  AR: ["Argentina"],
  CL: ["Chile"],
  CO: ["Colombia"],
  ID: ["Indonesia"],
  TH: ["Thailand"],
  VN: ["Vietnam"],
  PH: ["Philippines"],
  MY: ["Malaysia"],
  NZ: ["New Zealand"],
  SA: ["Saudi Arabia"],
  AE: ["United Arab Emirates"],
  EG: ["Egypt"],
  PK: ["Pakistan"],
  BD: ["Bangladesh"],
  NG: ["Nigeria"],
  KE: ["Kenya"],
  UA: ["Ukraine"],
  RO: ["Romania"],
  CZ: ["Czechia"],
  HU: ["Hungary"],
  PE: ["Peru"],
  TW: ["Taiwan"],
  IR: ["Iran"],
  IQ: ["Iraq"],
  MA: ["Morocco"],
  DZ: ["Algeria"],
  TN: ["Tunisia"],
  GH: ["Ghana"],
  ET: ["Ethiopia"],
  TZ: ["Tanzania"],
  UG: ["Uganda"],
  HR: ["Croatia"],
  RS: ["Serbia"],
  BG: ["Bulgaria"],
  SK: ["Slovakia"],
  SI: ["Slovenia"],
  LT: ["Lithuania"],
  LV: ["Latvia"],
  EE: ["Estonia"],
  IS: ["Iceland"],
  LU: ["Luxembourg"],
  SG: ["Singapore"],
  QA: ["Qatar"],
  KW: ["Kuwait"],
  BH: ["Bahrain"],
  OM: ["Oman"],
  JO: ["Jordan"],
  LB: ["Lebanon"],
  GE: ["Georgia"],
  AM: ["Armenia"],
  AZ: ["Azerbaijan"],
  KZ: ["Kazakhstan"],
  UZ: ["Uzbekistan"],
  NP: ["Nepal"],
  LK: ["Sri Lanka"],
  MM: ["Myanmar"],
  KH: ["Cambodia"],
  LA: ["Laos"],
  MN: ["Mongolia"],
  CR: ["Costa Rica"],
  PA: ["Panama"],
  EC: ["Ecuador"],
  BO: ["Bolivia"],
  PY: ["Paraguay"],
  UY: ["Uruguay"],
  VE: ["Venezuela"],
  DO: ["Dominican Rep."],
  GT: ["Guatemala"],
  HN: ["Honduras"],
  SV: ["El Salvador"],
  NI: ["Nicaragua"],
  CU: ["Cuba"],
  JM: ["Jamaica"],
  PR: ["Puerto Rico"],
  TT: ["Trinidad and Tobago"],
  LY: ["Libya"],
  SD: ["Sudan"],
  SN: ["Senegal"],
  CI: ["Côte d'Ivoire"],
  CM: ["Cameroon"],
  CD: ["Dem. Rep. Congo"],
  AO: ["Angola"],
  MZ: ["Mozambique"],
  ZW: ["Zimbabwe"],
  ZM: ["Zambia"],
  BW: ["Botswana"],
  NA: ["Namibia"],
  MG: ["Madagascar"],
  RW: ["Rwanda"],
  AF: ["Afghanistan"],
  SY: ["Syria"],
  YE: ["Yemen"],
  SO: ["Somalia"],
  ML: ["Mali"],
  NE: ["Niger"],
  TD: ["Chad"],
  CF: ["Central African Rep."],
  CG: ["Congo"],
  GA: ["Gabon"],
  GQ: ["Eq. Guinea"],
  BI: ["Burundi"],
  ER: ["Eritrea"],
  SS: ["S. Sudan"],
  MW: ["Malawi"],
  BF: ["Burkina Faso"],
  SL: ["Sierra Leone"],
  LR: ["Liberia"],
  GN: ["Guinea"],
  GW: ["Guinea-Bissau"],
  GM: ["Gambia"],
  MR: ["Mauritania"],
  BJ: ["Benin"],
  TG: ["Togo"],
  PG: ["Papua New Guinea"],
  FJ: ["Fiji"],
  SB: ["Solomon Is."],
  VU: ["Vanuatu"],
  NC: ["New Caledonia"],
  TL: ["Timor-Leste"],
  BN: ["Brunei"],
  BA: ["Bosnia and Herz."],
  MK: ["Macedonia"],
  ME: ["Montenegro"],
  AL: ["Albania"],
  GL: ["Greenland"],
  HT: ["Haiti"],
  BZ: ["Belize"],
  GY: ["Guyana"],
  SR: ["Suriname"],
  FK: ["Falkland Is."],
  EH: ["W. Sahara"],
  LS: ["Lesotho"],
  SZ: ["eSwatini"],
};

export interface GeoCountry {
  code: string; // ISO-3166 alpha-2, uppercase
  name: string;
  clicks: number;
  /** Share of total (0-100) */
  percentage: number;
}

interface GeoMapProps {
  data: GeoCountry[];
  /** Min height in px: the map will scale responsively within its container */
  height?: number;
  loading?: boolean;
  onCountryClick?: (country: GeoCountry) => void;
  className?: string;
}

/**
 * Choropleth world map: the most visually impressive chart on the page.
 * Smooth violet opacity scale, hairline country borders, hover lifts to full
 * violet, floating tooltip follows the cursor.
 */
export function GeoMap({
  data,
  height = 380,
  loading,
  onCountryClick,
  className,
}: GeoMapProps) {
  const containerRef = useRef<HTMLDivElement>(null);
  const [position, setPosition] = useState({ coordinates: [0, 20] as [number, number], zoom: 1 });
  const [tooltip, setTooltip] = useState<{
    x: number;
    y: number;
    /** Map size when the pointer moved, so the tooltip can be kept inside it. */
    w: number;
    h: number;
    country: GeoCountry | { name: string; clicks: 0; code: string; percentage: 0 };
  } | null>(null);

  const dataMap = useMemo(() => {
    const m = new Map<string, GeoCountry>();
    for (const c of data) {
      // Store by every possible key so lookup always succeeds.
      // The backend typically returns 2-letter ISO codes (e.g. "BR", "US")
      // while the TopoJSON uses full names (e.g. "Brazil", "United States of America").
      if (c.code) {
        m.set(c.code.toUpperCase(), c);        // "US", "BR"
        m.set(c.code.toLowerCase(), c);        // "us", "br"
      }
      if (c.name) {
        m.set(c.name, c);                      // "United States" or "US"
        m.set(c.name.toLowerCase(), c);        // "united states" or "us"
      }
    }

    // Build reverse mapping: for each entry, also store by the full country
    // name that the TopoJSON might use. This handles the case where the
    // backend returns "BR" but the TopoJSON has "Brazil".
    for (const c of data) {
      const code = (c.code || "").toUpperCase();
      const topoNames = CODE_TO_TOPO_NAMES[code];
      if (topoNames) {
        for (const name of topoNames) {
          if (!m.has(name)) m.set(name, c);
          if (!m.has(name.toLowerCase())) m.set(name.toLowerCase(), c);
        }
      }
    }

    return m;
  }, [data]);

  const maxClicks = useMemo(
    () => Math.max(...data.map((d) => d.clicks), 1),
    [data],
  );

  const colorScale = useMemo(
    () =>
      scaleSequential<string>(
        interpolateRgb(CHART_COLORS.mapEmpty, CHART_COLORS.primary),
      ).domain([0, maxClicks]),
    [maxClicks],
  );

  const lookupCountry = useCallback(
    (geo: { id?: string; properties: Record<string, unknown> }) => {
      // The world-atlas@2 110m TopoJSON uses lowercase "name" property
      // and does not reliably have ISO_A2 (many are missing).
      // Strategy: match by name first (most reliable), then try codes.

      const geoName = String(geo.properties.name ?? geo.properties.NAME ?? "").trim();

      // 1. Direct name match (most common case)
      if (geoName) {
        const found =
          dataMap.get(geoName) ||
          dataMap.get(geoName.toLowerCase());
        if (found) return found;

        // 2. Try normalized alias (e.g. "United States of America" -> "United States")
        const normalized = normalizeCountryName(geoName);
        if (normalized !== geoName) {
          const aliasFound =
            dataMap.get(normalized) ||
            dataMap.get(normalized.toLowerCase());
          if (aliasFound) return aliasFound;
        }
      }

      // 3. Try ISO_A2 (skip "-99" which means "not available" in Natural Earth)
      const isoA2 = String(geo.properties.ISO_A2 ?? geo.properties.iso_a2 ?? "").trim();
      if (isoA2 && isoA2 !== "-99" && isoA2 !== "-1" && isoA2.length === 2) {
        const found = dataMap.get(isoA2.toUpperCase()) || dataMap.get(isoA2.toLowerCase());
        if (found) return found;
      }

      // 4. Try ISO_A3
      const isoA3 = String(geo.properties.ISO_A3 ?? geo.properties.iso_a3 ?? "").trim();
      if (isoA3 && isoA3 !== "-99" && isoA3.length === 3) {
        const found = dataMap.get(isoA3.toUpperCase()) || dataMap.get(isoA3.toLowerCase());
        if (found) return found;
      }

      return undefined;
    },
    [dataMap],
  );

  return (
    <div
      ref={containerRef}
      className={["relative w-full overflow-hidden", className ?? ""].join(" ")}
      style={{
        aspectRatio: "16 / 9",
        maxHeight: height,
        minHeight: 220,
        // Atmospheric radial gradient behind the map
        background: "radial-gradient(ellipse 70% 60% at 50% 45%, rgba(167,139,250,0.05), transparent 65%)",
      }}
    >
      <ComposableMap
        projection="geoMercator"
        projectionConfig={{ scale: 130, center: [0, 28] }}
        style={{ width: "100%", height: "100%", background: "transparent" }}
        width={800}
        height={450}
      >
        <ZoomableGroup
          zoom={position.zoom}
          center={position.coordinates}
          onMoveEnd={(p) => setPosition(p)}
          minZoom={1}
          maxZoom={6}
        >
          <Geographies geography={GEO_URL}>
            {({ geographies }) =>
              geographies.map((geo) => {
                const found = lookupCountry(geo);
                const clicks = found?.clicks ?? 0;
                const fill =
                  clicks > 0 ? colorScale(clicks) : CHART_COLORS.mapEmpty;

                return (
                  <Geography
                    key={geo.rsmKey}
                    geography={geo}
                    fill={fill}
                    stroke={CHART_COLORS.mapStroke}
                    strokeWidth={0.4}
                    style={{
                      default: { outline: "none", transition: "all 250ms ease" },
                      hover: {
                        outline: "none",
                        fill:
                          clicks > 0
                            ? CHART_COLORS.mapHover
                            : "rgba(167,139,250,0.18)",
                        stroke: clicks > 0 ? "#C4B5FD" : "rgba(167,139,250,0.4)",
                        strokeWidth: clicks > 0 ? 1.8 : 0.8,
                        cursor: "pointer",
                        filter: clicks > 0
                          ? "brightness(1.1) drop-shadow(0 0 14px rgba(167,139,250,0.35))"
                          : "brightness(1.05)",
                      },
                      pressed: { outline: "none" },
                    }}
                    onMouseMove={(e: React.MouseEvent) => {
                      const rect =
                        containerRef.current?.getBoundingClientRect();
                      if (!rect) return;
                      setTooltip({
                        x: e.clientX - rect.left,
                        y: e.clientY - rect.top,
                        w: rect.width,
                        h: rect.height,
                        country:
                          found ??
                          {
                            code:
                              (geo.properties.ISO_A2 as string) ||
                              (geo.properties.iso_a2 as string) ||
                              "",
                            name:
                              (geo.properties.name as string) ||
                              (geo.properties.NAME as string) ||
                              "Unknown",
                            clicks: 0,
                            percentage: 0,
                          },
                      });
                    }}
                    onMouseLeave={() => setTooltip(null)}
                    onClick={() => {
                      if (found) onCountryClick?.(found);
                    }}
                  />
                );
              })
            }
          </Geographies>
        </ZoomableGroup>
      </ComposableMap>

      {/* Floating tooltip, always placed inside the map, which clips its overflow. It opens on
          whichever side has room: left of the pointer in the right half, below it near the top edge. */}
      <AnimatePresence>
        {tooltip && (() => {
          const GAP = 14;
          const EDGE = 8;
          const openLeft = tooltip.x > tooltip.w / 2;
          const openBelow = tooltip.y < 72;
          const room = Math.max(120, (openLeft ? tooltip.x : tooltip.w - tooltip.x) - GAP - EDGE);
          return (
            <motion.div
              initial={{ opacity: 0, scale: 0.96 }}
              animate={{ opacity: 1, scale: 1 }}
              exit={{ opacity: 0, scale: 0.96 }}
              transition={{ duration: 0.12 }}
              style={{
                position: "absolute",
                ...(openLeft
                  ? { right: Math.max(EDGE, tooltip.w - tooltip.x + GAP) }
                  : { left: Math.max(EDGE, tooltip.x + GAP) }),
                ...(openBelow
                  ? { top: Math.min(tooltip.y + GAP, Math.max(EDGE, tooltip.h - 64)) }
                  : { bottom: Math.max(EDGE, tooltip.h - tooltip.y + 10) }),
                maxWidth: room,
                pointerEvents: "none",
                zIndex: 50,
              }}
              className="rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-3 py-2 shadow-[0_12px_32px_rgba(0,0,0,0.12)]"
            >
              <div className="flex min-w-0 items-center gap-2">
                <CountryFlag
                  code={tooltip.country.code}
                  name={tooltip.country.name}
                  size="md"
                />
                <div className="min-w-0">
                  <div className="truncate whitespace-nowrap text-[13px] font-semibold leading-tight text-[var(--text-100)]">
                    {tooltip.country.name}
                  </div>
                  {tooltip.country.clicks > 0 ? (
                    <div className="whitespace-nowrap font-mono text-[12px] tabular-nums leading-tight text-[var(--text-200)]">
                      <span className="text-[var(--accent)]">
                        {tooltip.country.clicks.toLocaleString()}
                      </span>
                      <span className="mx-1 text-[var(--text-300)]">·</span>
                      <span>{tooltip.country.percentage.toFixed(1)}%</span>
                    </div>
                  ) : (
                    <div className="whitespace-nowrap text-[12px] leading-tight text-[var(--text-300)]">
                      No clicks yet
                    </div>
                  )}
                </div>
              </div>
            </motion.div>
          );
        })()}
      </AnimatePresence>

      {/* Zoom controls */}
      <div className="absolute bottom-3 right-3 flex flex-col gap-1 rounded-lg border border-[var(--border-subtle)] bg-[rgba(var(--bg-base-rgb),0.9)] p-1 backdrop-blur">
        <button
          type="button"
          onClick={() =>
            setPosition((p) => ({ ...p, zoom: Math.min(p.zoom * 1.4, 6) }))
          }
          className="flex h-6 w-6 items-center justify-center rounded text-[var(--text-200)] hover:bg-[rgba(var(--wash-rgb),0.06)] hover:text-[var(--text-100)]"
          aria-label="Zoom in"
        >
          <IconPlus size={13} />
        </button>
        <button
          type="button"
          onClick={() =>
            setPosition((p) => ({ ...p, zoom: Math.max(p.zoom / 1.4, 1) }))
          }
          className="flex h-6 w-6 items-center justify-center rounded text-[var(--text-200)] hover:bg-[rgba(var(--wash-rgb),0.06)] hover:text-[var(--text-100)]"
          aria-label="Zoom out"
        >
          <IconMinus size={13} />
        </button>
        <button
          type="button"
          onClick={() => setPosition({ coordinates: [0, 20], zoom: 1 })}
          className="flex h-6 w-6 items-center justify-center rounded text-[var(--text-200)] hover:bg-[rgba(var(--wash-rgb),0.06)] hover:text-[var(--text-100)]"
          aria-label="Reset zoom"
        >
          <IconRefresh size={12} />
        </button>
      </div>

      {/* Legend */}
      <div className="absolute bottom-3 left-3 rounded-lg border border-[var(--border-subtle)] bg-[rgba(var(--bg-base-rgb),0.9)] px-2.5 py-1.5 backdrop-blur">
        <div className="flex items-center gap-1">
          {[0.05, 0.2, 0.45, 0.7, 1].map((t) => (
            <div
              key={t}
              className="h-[6px] w-6 rounded-[2px]"
              style={{ background: colorScale(t * (maxClicks || 1)) }}
            />
          ))}
        </div>
        <div className="mt-1 flex items-center justify-between font-mono text-[11px] tabular-nums text-[var(--text-300)]">
          <span>0</span>
          <span>{maxClicks.toLocaleString()}</span>
        </div>
      </div>

      {loading && (
        <div className="absolute inset-0 flex items-center justify-center bg-[rgba(var(--bg-base-rgb),0.4)]">
          <div className="font-mono text-[12px] text-[var(--text-300)]">
            Loading map…
          </div>
        </div>
      )}
    </div>
  );
}
