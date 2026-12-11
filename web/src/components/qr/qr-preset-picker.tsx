"use client";

// Presets and brand logos for the Create QR card: the preset catalogue
// (GET /api/qr/presets), the workspace's own saved presets and "Your brand", mapped
// onto the card's QRStyles model. One scrolling strip of presets, then the brand
// logo row, the way the card has always shown them.
//
// The card's model carries every field a preset can set (shape, corner colours,
// a third gradient stop, transparent and gradient backgrounds) so a preset looks
// the same here as in the downloaded file and the public image.

import { useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { IconMoon, IconPlus, IconX } from "@tabler/icons-react";
import { ApiError } from "@/lib/api";
import { qrStudioApi, studioDesignFromBuilder, type BrandLogo, type QRDesign } from "@/lib/qr-studio";
import { PresetThumb } from "@/components/qr-studio/preset-thumb";
import { ColorField } from "@/components/qr-studio/fields";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { useAppStore } from "@/lib/store";
import { cn } from "@/lib/utils";
import {
  CORNER_DOT_STYLES,
  CORNER_SQUARE_STYLES,
  DOT_STYLES,
  isQRColor,
  LOGO_MARGIN_MAX,
  LOGO_SIZE_MAX,
  LOGO_SIZE_MIN,
  wrapDegrees,
  type ErrorLevel,
  type QRStyles,
} from "./qr-style";
import { fitLogoDataUri } from "./qr-style-controls";

const EC_LEVELS: ErrorLevel[] = ["L", "M", "Q", "H"];
const finite = (v: unknown): v is number => typeof v === "number" && Number.isFinite(v);

/** The shared catalogue query: presets, groups and brand logos. */
function useQRCatalogue() {
  return useQuery({ queryKey: ["qr-presets"], queryFn: qrStudioApi.presets, staleTime: 600_000 });
}

/** Public design -> dialog styles. The logo is resolved separately (it needs a PNG). */
function stylesFromPreset(d: QRDesign): Partial<QRStyles> {
  const pick = <T extends string>(v: string | undefined, list: { value: T }[], fb: T): T =>
    (list.some((o) => o.value === v) ? v : fb) as T;
  const stops = (d.dot_gradient?.color_stops ?? []).map((s) => s.color).filter(isQRColor);
  const gradient = stops.length >= 2;
  const rotation = d.dot_gradient?.rotation;
  const bgStops = (d.background_gradient?.color_stops ?? []).filter((s) => isQRColor(s.color));
  const gradientFields: Partial<QRStyles> = gradient
    ? {
        gradientStart: stops[0],
        gradientEnd: stops[stops.length - 1],
        gradientMid: stops.length >= 3 ? stops[Math.floor(stops.length / 2)] : "",
        gradientType: d.dot_gradient?.type === "radial" ? "radial" : "linear",
        gradientRotation: finite(rotation) ? wrapDegrees(rotation) : 45,
      }
    : { gradientMid: "" };
  return {
    fgColor: isQRColor(d.dot_color) ? d.dot_color : gradient ? stops[0] : "#000000",
    bgColor: isQRColor(d.background_color) ? d.background_color : "#FFFFFF",
    bgTransparent: Boolean(d.background_transparent),
    bgGradient: bgStops.length >= 2 && bgStops.length <= 5
      ? {
          type: d.background_gradient?.type === "radial" ? "radial" : "linear",
          rotation: wrapDegrees(d.background_gradient?.rotation ?? 0),
          stops: bgStops.map((s, i) => ({ offset: finite(s.offset) ? s.offset : i / (bgStops.length - 1), color: s.color })),
        }
      : null,
    enableGradient: gradient,
    ...gradientFields,
    shape: d.shape === "circle" ? "circle" : "square",
    dotStyle: pick(d.dot_style, DOT_STYLES, "square"),
    cornerSquareStyle: pick(d.corner_square_style, CORNER_SQUARE_STYLES, "square"),
    cornerDotStyle: pick(d.corner_dot_style, CORNER_DOT_STYLES, "square"),
    cornerSquareColor: isQRColor(d.corner_square_color) ? d.corner_square_color : "",
    cornerDotColor: isQRColor(d.corner_dot_color) ? d.corner_dot_color : "",
    // A saved workspace preset carries its own level. Catalogue presets do not:
    // decorative shapes get Q, a brand mark H.
    errorLevel: EC_LEVELS.includes(d.error_correction as ErrorLevel)
      ? (d.error_correction as ErrorLevel)
      : d.brand_logo ? "H" : "Q",
    logoBackground: isQRColor(d.logo_background) ? d.logo_background : "",
    ...(finite(d.logo_margin) ? { logoMargin: Math.min(LOGO_MARGIN_MAX, Math.max(0, Math.round(d.logo_margin))) } : {}),
    ...(finite(d.logo_size) ? { logoSize: Math.min(LOGO_SIZE_MAX, Math.max(LOGO_SIZE_MIN, Math.round(d.logo_size * 100))) } : {}),
  };
}

/**
 * The brand marks ship as SVG. The dialog's save path only stores raster logos
 * (SVG can carry script), so the mark is rasterised to a 256px PNG here first.
 */
async function brandToPng(b: BrandLogo): Promise<string> {
  const img = new Image();
  img.src = b.data_uri;
  await img.decode();
  const c = document.createElement("canvas");
  c.width = 256;
  c.height = 256;
  c.getContext("2d")!.drawImage(img, 0, 0, 256, 256);
  return c.toDataURL("image/png");
}

/** "Your brand", filled from two colours. Mirrors the server's expandPreset("branded"). */
function brandedPresetDesign(primary: string, secondary: string): QRDesign {
  return {
    dot_style: "rounded",
    corner_square_style: "extra-rounded",
    corner_dot_style: "dot",
    background_color: "#FFFFFF",
    dot_gradient: { type: "linear", rotation: 45, color_stops: [{ offset: 0, color: primary }, { offset: 1, color: secondary }] },
    corner_square_color: primary,
    corner_dot_color: secondary,
  };
}

function PresetChip({ label, title, active, onClick, children }: {
  label: string; title: string; active: boolean; onClick: () => void; children: React.ReactNode;
}) {
  return (
    <button
      type="button"
      title={title}
      aria-pressed={active}
      onClick={onClick}
      className={cn(
        "flex shrink-0 flex-col items-center gap-1 rounded-md border p-1 transition-colors",
        active
          ? "border-[var(--brand)] bg-[var(--brand-subtle)]"
          : "border-[var(--border-subtle)] hover:border-[var(--border-default)]",
      )}
    >
      {children}
      <span className="w-[54px] truncate text-center text-[11px] leading-none text-[var(--text-300)]">{label}</span>
    </button>
  );
}

export function QRPresetPicker({ value, styles, onApply }: {
  /** What the thumbnails encode: the code's own URL, so their density matches. */
  value: string;
  styles: QRStyles;
  onApply: (patch: Partial<QRStyles>) => void;
}) {
  const { data, isLoading, isError } = useQRCatalogue();
  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id;
  const qc = useQueryClient();
  const custom = useQuery({
    queryKey: ["qr-custom-presets", workspaceId],
    queryFn: () => qrStudioApi.customPresets(workspaceId!),
    enabled: !!workspaceId,
  });

  const [active, setActive] = useState<string | null>(null);
  const [brand, setBrand] = useState({ primary: "#7C3AED", secondary: "#DB2777" });
  const [naming, setNaming] = useState(false);
  const [name, setName] = useState("");
  // The logo the last preset brought with it. Switching to a preset without one
  // drops that mark, but keeps a logo the user uploaded or picked themselves.
  const presetLogo = useRef("");
  const brandLogos = data?.brand_logos ?? [];

  const apply = async (id: string, d: QRDesign, customLogo?: string) => {
    setActive(id);
    const patch = stylesFromPreset(d);
    const mark = d.brand_logo ? brandLogos.find((b) => b.id === d.brand_logo) : undefined;
    let logo = "";
    try {
      if (customLogo) logo = await fitLogoDataUri(customLogo);
      else if (mark) logo = await brandToPng(mark);
    } catch {
      logo = "";
    }
    if (logo) {
      presetLogo.current = logo;
      onApply({ ...patch, logoUrl: logo, ...(mark ? { logoSize: 26 } : {}) });
      return;
    }
    const keep = styles.logoUrl && styles.logoUrl !== presetLogo.current ? styles.logoUrl : "";
    presetLogo.current = "";
    onApply({ ...patch, logoUrl: keep });
  };

  const applyCustom = async (id: string, d: QRDesign, hasLogo: boolean) => {
    let logo: string | undefined;
    if (hasLogo) {
      try { logo = (await qrStudioApi.customPresetLogo(id)).logo_url ?? undefined; } catch { /* the style still applies */ }
    }
    await apply(`custom:${id}`, d, logo);
  };

  const applyBrand = (primary: string, secondary: string) => {
    setBrand({ primary, secondary });
    void apply("branded", brandedPresetDesign(primary, secondary));
  };

  const applyLogo = async (b: BrandLogo) => {
    try {
      onApply({ logoUrl: await brandToPng(b), logoSize: 26, errorLevel: "H" });
    } catch {
      toast.error("Could not load that logo");
    }
  };

  const save = useMutation({
    mutationFn: () => qrStudioApi.saveCustomPreset(workspaceId!, name.trim(), studioDesignFromBuilder(styles)),
    onSuccess: () => {
      setNaming(false);
      setName("");
      qc.invalidateQueries({ queryKey: ["qr-custom-presets", workspaceId] });
      toast.success("Preset saved to this workspace");
    },
    onError: (e: unknown) => {
      // The fetch wrapper already opened the upgrade modal for a plan refusal.
      if (e instanceof ApiError && e.status === 403 && (e.body as { code?: string } | null)?.code === "upgrade_required") return;
      toast.error(e instanceof Error && e.message ? e.message : "Could not save the preset");
    },
  });

  if (isError) {
    return <p className="text-[12px] text-muted-foreground">Presets are unavailable right now. Every other option below still works.</p>;
  }

  const order = new Map((data?.groups ?? []).map((g, i) => [g.id, i]));
  // Stable sort: the catalogue's own order inside each group.
  const presets = [...(data?.presets ?? [])].sort((a, b) => (order.get(a.group) ?? 99) - (order.get(b.group) ?? 99));
  const customPresets = custom.data?.presets ?? [];

  return (
    <div className="space-y-3">
      <div className="space-y-1.5">
        <div className="flex items-center justify-between gap-2">
          <Label className="text-xs">Presets</Label>
          {workspaceId && !naming && (
            <button type="button" onClick={() => setNaming(true)}
              className="inline-flex items-center gap-1 text-[11px] font-medium text-muted-foreground hover:text-foreground">
              <IconPlus className="h-3 w-3" /> Save as preset
            </button>
          )}
        </div>
        {naming && (
          <form className="flex items-center gap-1.5" onSubmit={(e) => { e.preventDefault(); if (name.trim()) save.mutate(); }}>
            <Input autoFocus maxLength={60} value={name} onChange={(e) => setName(e.target.value)}
              placeholder="Preset name" aria-label="Preset name" className="h-8 text-[12px]" />
            <Button type="submit" size="sm" className="h-8" disabled={!name.trim() || save.isPending}>
              {save.isPending ? "Saving…" : "Save"}
            </Button>
            <button type="button" aria-label="Cancel" onClick={() => { setNaming(false); setName(""); }}
              className="flex h-8 w-8 shrink-0 items-center justify-center rounded-md text-[var(--text-300)] hover:bg-[var(--bg-overlay)]">
              <IconX className="h-3.5 w-3.5" />
            </button>
          </form>
        )}
        {isLoading ? (
          <div className="h-[72px] rounded-md bg-[var(--bg-overlay)] shimmer" />
        ) : (
          <div className="-mx-1 flex gap-1.5 overflow-x-auto px-1 pb-1.5 scrollbar-thin" role="group" aria-label="QR presets">
            {/* The workspace's own presets come first: they are the ones people reuse. */}
            {customPresets.map((p) => (
              <PresetChip key={p.id} label={p.name} title={`${p.name} (saved in this workspace)`} active={active === `custom:${p.id}`}
                onClick={() => void applyCustom(p.id, p.design, p.has_logo)}>
                <PresetThumb design={p.design} value={value} size={48} brandLogos={brandLogos} />
              </PresetChip>
            ))}
            {customPresets.length > 0 && <span aria-hidden="true" className="w-px shrink-0 self-stretch bg-[var(--border-default)]" />}
            {presets.map((p) => {
              const design = p.id === "branded" ? brandedPresetDesign(brand.primary, brand.secondary) : p.design;
              return (
                <PresetChip key={p.id} label={p.label} active={active === p.id}
                  title={p.inverted ? `${p.label}: light code on dark. Some older scanner apps can't read it.` : p.label}
                  onClick={() => (p.id === "branded" ? applyBrand(brand.primary, brand.secondary) : void apply(p.id, p.design))}>
                  <span className="relative">
                    <PresetThumb design={design} value={value} size={48} brandLogos={brandLogos} />
                    {p.inverted && (
                      <IconMoon aria-hidden="true" className="absolute -right-1 -top-1 h-3 w-3 rounded-full bg-[var(--bg-elevated)] p-[1px] text-[var(--text-300)]" />
                    )}
                  </span>
                </PresetChip>
              );
            })}
          </div>
        )}
        {active === "branded" && (
          <div className="grid grid-cols-2 gap-2 rounded-[var(--r-md)] border border-[var(--border-subtle)] p-2">
            <p className="col-span-2 text-[11px] leading-snug text-muted-foreground">&ldquo;Your brand&rdquo; runs a gradient between these two colours.</p>
            <ColorField compact label="Brand primary" value={brand.primary} onChange={(c) => applyBrand(c, brand.secondary)} />
            <ColorField compact label="Brand secondary" value={brand.secondary} onChange={(c) => applyBrand(brand.primary, c)} />
          </div>
        )}
      </div>

      {brandLogos.length > 0 && (
        <div className="space-y-1.5">
          <Label className="text-xs">Brand logo</Label>
          <div className="flex flex-wrap gap-1.5">
            {brandLogos.map((b) => (
              <button key={b.id} type="button" title={b.label} aria-label={`${b.label} logo`} onClick={() => void applyLogo(b)}
                className="flex h-8 w-8 items-center justify-center rounded-md border border-[var(--border-subtle)] hover:border-[var(--brand)]">
                {/* eslint-disable-next-line @next/next/no-img-element */}
                <img src={b.data_uri} alt="" className="h-5 w-5" />
              </button>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
