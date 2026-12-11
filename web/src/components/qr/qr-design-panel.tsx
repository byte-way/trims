"use client";

import { useRef, useState, type CSSProperties, type ReactNode } from "react";
import { toast } from "sonner";
import { IconPhoto, IconPlus, IconX } from "@tabler/icons-react";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import {
  CORNER_DOT_STYLES,
  CORNER_SQUARE_STYLES,
  DEFAULT_STYLES,
  DOT_STYLES,
  effectiveErrorLevel,
  isQRColor,
  LOGO_MARGIN_MAX,
  LOGO_SIZE_MAX,
  LOGO_SIZE_MIN,
  QR_SHAPES,
  QUIET_ZONE_MAX,
  type ErrorLevel,
  type QRStyles,
} from "./qr-style";
import { ACCEPTED_LOGO_UPLOADS, logoFromFile } from "./qr-style-controls";
import { QRPresetPicker } from "./qr-preset-picker";

/**
 * The design controls of the Create QR card, on one column: presets, brand logo,
 * colours, gradient, pattern, corners, error correction, margin and logo, all
 * visible at once, nothing behind tabs. Advanced options sit in place among them: a
 * circular code, corner colours, a middle gradient colour and its angle, a
 * transparent background, and the logo's size, spacing and backing plate.
 *
 * Stateless: the parent owns QRStyles and receives a patch, so the QR Codes page and
 * the create-link dialog can each save the result their own way.
 */

// The swatches the card has always offered. A pale one is one click from a code
// that some cameras cannot read, which is what the contrast note under the preview
// is for.
const PRESET_FG = ["#000000", "#00D4AA", "#7C3AED", "#3B82F6", "#EF4444", "#F59E0B"];
const PRESET_BG = ["#FFFFFF", "#F8FAFC", "#000000", "#0F172A"];
const EC_PCT: Record<ErrorLevel, string> = { L: "7%", M: "15%", Q: "25%", H: "30%" };
const CHECKER: CSSProperties = {
  backgroundImage: "repeating-conic-gradient(#d4d4d8 0% 25%, #ffffff 0% 50%)",
  backgroundSize: "6px 6px",
};

const HEX6 = /^#[0-9a-f]{6}$/i;
const HEX3 = /^#[0-9a-f]{3}$/i;

/** A value a native colour input can show. */
function toHex6(v: string): string {
  if (HEX6.test(v)) return v;
  if (HEX3.test(v)) return `#${v[1]}${v[1]}${v[2]}${v[2]}${v[3]}${v[3]}`;
  return "#000000";
}

/** The midpoint of two colours, as a starting value for a third gradient stop. */
function mixHex(a: string, b: string): string {
  const [x, y] = [toHex6(a), toHex6(b)];
  const ch = (i: number) => Math.round((parseInt(x.slice(i, i + 2), 16) + parseInt(y.slice(i, i + 2), 16)) / 2)
    .toString(16).padStart(2, "0");
  return `#${ch(1)}${ch(3)}${ch(5)}`.toUpperCase();
}

const same = (a: string, b: string) => a.trim().toLowerCase() === b.trim().toLowerCase();

/** One option button, in the card's own style. */
function Choice({ active, onClick, children, disabled, title }: {
  active: boolean; onClick: () => void; children: ReactNode; disabled?: boolean; title?: string;
}) {
  return (
    <button type="button" onClick={onClick} disabled={disabled} title={title} aria-pressed={active}
      className={cn(
        "rounded-md border px-2 py-1 text-[12px] font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-40",
        active
          ? "border-[var(--brand)] bg-[var(--brand)] text-[var(--brand-ink)]"
          : "border-[var(--border-default)] text-[var(--text-300)] hover:text-[var(--text-100)]",
      )}>
      {children}
    </button>
  );
}

/** A native colour well. */
function ColorWell({ label, value, onChange, small = false }: {
  label: string; value: string; onChange: (c: string) => void; small?: boolean;
}) {
  return (
    <input type="color" aria-label={label} title={label} value={toHex6(value)}
      onChange={(e) => onChange(e.target.value.toUpperCase())}
      className={cn("shrink-0 cursor-pointer rounded border-0 bg-transparent p-0", small ? "h-6 w-6" : "h-7 w-7")} />
  );
}

function Swatch({ label, active, onClick, style }: {
  label: string; active: boolean; onClick: () => void; style: CSSProperties;
}) {
  return (
    <button type="button" onClick={onClick} title={label} aria-label={label} aria-pressed={active}
      className={cn("h-4 w-4 rounded-full border transition-all",
        active ? "ring-2 ring-offset-1 ring-primary scale-110" : "border-border/50")}
      style={style} />
  );
}

/** A labelled slider on one line, for the settings under a heading. */
function MiniRange({ label, value, min, max, step = 1, suffix = "", onChange }: {
  label: string; value: number; min: number; max: number; step?: number; suffix?: string; onChange: (v: number) => void;
}) {
  return (
    <div className="flex items-center gap-2">
      <span className="w-11 shrink-0 text-[11px] text-muted-foreground">{label}</span>
      <input type="range" aria-label={label} min={min} max={max} step={step} value={value}
        onChange={(e) => onChange(Number(e.target.value))}
        className="h-1 min-w-0 flex-1 accent-primary" />
      <span className="w-9 shrink-0 text-right text-[11px] tabular-nums text-muted-foreground">{value}{suffix}</span>
    </div>
  );
}

export function QRDesignPanel({ styles, onChange, value, className }: {
  styles: QRStyles;
  /** Receives a partial patch, not a whole object, so callers cannot drop a field. */
  onChange: (patch: Partial<QRStyles>) => void;
  /** What the code encodes; the preset thumbnails encode the same, so they match it. */
  value: string;
  className?: string;
}) {
  const fileRef = useRef<HTMLInputElement>(null);
  const [reading, setReading] = useState(false);
  const set = <K extends keyof QRStyles>(key: K, v: QRStyles[K]) => onChange({ [key]: v } as Partial<QRStyles>);

  const hasLogo = Boolean(styles.logoUrl);
  const ec = effectiveErrorLevel(styles);
  const codeSolid = styles.enableGradient ? styles.gradientStart : styles.fgColor;
  const customCorners = isQRColor(styles.cornerSquareColor) || isQRColor(styles.cornerDotColor);
  const plateOn = isQRColor(styles.logoBackground);
  const hasMid = isQRColor(styles.gradientMid);
  const solidBg = !styles.bgTransparent && !styles.bgGradient;

  const onLogoFile = async (file?: File) => {
    if (!file) return;
    setReading(true);
    try {
      // H: the logo deletes the modules under it, and H rebuilds the most.
      onChange({ logoUrl: await logoFromFile(file), errorLevel: "H" });
    } catch (e) {
      toast.error(e instanceof Error ? e.message : "Could not read that image");
    } finally {
      setReading(false);
    }
  };

  return (
    <div className={cn("space-y-3", className)}>
      <div className="flex items-center justify-between">
        <Label className="text-[11px] font-semibold uppercase tracking-[0.08em] text-[var(--text-300)]">Style</Label>
        <button type="button" onClick={() => onChange({ ...DEFAULT_STYLES })}
          className="text-[11px] text-muted-foreground hover:text-foreground">
          Reset
        </button>
      </div>

      <QRPresetPicker value={value} styles={styles} onApply={onChange} />

      {/* Colours */}
      <div className="grid grid-cols-2 gap-3">
        <div className="space-y-1.5">
          <Label className="text-xs">Foreground</Label>
          <div className="flex items-center gap-1.5">
            <ColorWell label="Custom foreground colour" value={styles.fgColor} onChange={(c) => set("fgColor", c)} />
            <div className="flex flex-wrap gap-1">
              {PRESET_FG.map((c) => (
                <Swatch key={c} label={`Foreground ${c}`} active={same(styles.fgColor, c)}
                  onClick={() => set("fgColor", c)} style={{ backgroundColor: c }} />
              ))}
            </div>
          </div>
        </div>
        <div className="space-y-1.5">
          <Label className="text-xs">Background</Label>
          <div className="flex items-center gap-1.5">
            <ColorWell label="Custom background colour" value={styles.bgColor}
              onChange={(c) => onChange({ bgColor: c, bgTransparent: false, bgGradient: null })} />
            <div className="flex flex-wrap gap-1">
              {PRESET_BG.map((c) => (
                <Swatch key={c} label={`Background ${c}`} active={solidBg && same(styles.bgColor, c)}
                  onClick={() => onChange({ bgColor: c, bgTransparent: false, bgGradient: null })} style={{ backgroundColor: c }} />
              ))}
              {styles.bgGradient && !styles.bgTransparent && (
                <Swatch label="Gradient background from the preset" active onClick={() => undefined}
                  style={{ backgroundImage: `linear-gradient(135deg, ${styles.bgGradient.stops.map((s) => s.color).join(", ")})` }} />
              )}
              <Swatch label="Transparent background" active={styles.bgTransparent}
                onClick={() => set("bgTransparent", !styles.bgTransparent)} style={CHECKER} />
            </div>
          </div>
        </div>
      </div>

      {/* Gradient */}
      <div className="space-y-2">
        <div className="flex items-center justify-between">
          <Label className="text-xs">Gradient</Label>
          <Switch aria-label="Gradient" checked={styles.enableGradient}
            onCheckedChange={(on) => onChange(on ? {
              enableGradient: true,
              // First use starts from the code colour. The stored defaults open on
              // a pale teal, which few cameras read on white.
              ...(same(styles.gradientStart, DEFAULT_STYLES.gradientStart) && same(styles.gradientEnd, DEFAULT_STYLES.gradientEnd)
                ? { gradientStart: toHex6(styles.fgColor), gradientEnd: same(styles.fgColor, "#7C3AED") ? "#1D4ED8" : "#7C3AED" }
                : {}),
            } : { enableGradient: false })} />
        </div>
        {styles.enableGradient && (
          <div className="space-y-2">
            <div className="flex flex-wrap items-center gap-2">
              <ColorWell label="Gradient start colour" value={styles.gradientStart} onChange={(c) => set("gradientStart", c)} />
              {hasMid ? (
                <span className="relative inline-flex">
                  <ColorWell label="Gradient middle colour" value={styles.gradientMid} onChange={(c) => set("gradientMid", c)} />
                  <button type="button" aria-label="Remove the middle colour" onClick={() => set("gradientMid", "")}
                    className="absolute -right-1.5 -top-1.5 flex h-3.5 w-3.5 items-center justify-center rounded-full border border-[var(--border-default)] bg-[var(--bg-elevated)] text-[var(--text-300)] hover:text-[var(--text-100)]">
                    <IconX className="h-2.5 w-2.5" />
                  </button>
                </span>
              ) : (
                <button type="button" title="Add a middle colour" aria-label="Add a middle colour"
                  onClick={() => set("gradientMid", mixHex(styles.gradientStart, styles.gradientEnd))}
                  className="flex h-7 w-7 items-center justify-center rounded border border-dashed border-[var(--border-default)] text-[var(--text-300)] hover:border-[var(--brand)] hover:text-[var(--text-100)]">
                  <IconPlus className="h-3.5 w-3.5" />
                </button>
              )}
              <ColorWell label="Gradient end colour" value={styles.gradientEnd} onChange={(c) => set("gradientEnd", c)} />
              <div className="ml-auto flex gap-1.5">
                {(["linear", "radial"] as const).map((g) => (
                  <Choice key={g} active={styles.gradientType === g} onClick={() => set("gradientType", g)}>
                    <span className="capitalize">{g}</span>
                  </Choice>
                ))}
              </div>
            </div>
            {styles.gradientType === "linear" && (
              <MiniRange label="Angle" value={styles.gradientRotation} min={0} max={355} step={5} suffix="°"
                onChange={(v) => set("gradientRotation", v)} />
            )}
          </div>
        )}
      </div>

      {/* Pattern */}
      <div className="space-y-1.5">
        <Label className="text-xs">Pattern</Label>
        <div className="grid grid-cols-3 gap-1.5">
          {DOT_STYLES.map((d) => (
            <Choice key={d.value} active={styles.dotStyle === d.value} onClick={() => set("dotStyle", d.value)}>{d.label}</Choice>
          ))}
        </div>
      </div>

      {/* Corners */}
      <div className="grid grid-cols-2 gap-3">
        <div className="space-y-1.5">
          <Label className="text-xs">Corner frame</Label>
          <div className="flex flex-wrap gap-1.5">
            {CORNER_SQUARE_STYLES.map((c) => (
              <Choice key={c.value} active={styles.cornerSquareStyle === c.value} onClick={() => set("cornerSquareStyle", c.value)}>{c.label}</Choice>
            ))}
          </div>
        </div>
        <div className="space-y-1.5">
          <Label className="text-xs">Corner centre</Label>
          <div className="flex flex-wrap gap-1.5">
            {CORNER_DOT_STYLES.map((c) => (
              <Choice key={c.value} active={styles.cornerDotStyle === c.value} onClick={() => set("cornerDotStyle", c.value)}>{c.label}</Choice>
            ))}
          </div>
        </div>
      </div>

      {/* Shape and corner colours */}
      <div className="grid grid-cols-2 gap-3">
        <div className="space-y-1.5">
          <Label className="text-xs">Shape</Label>
          <div className="flex flex-wrap gap-1.5">
            {QR_SHAPES.map((s) => (
              <Choice key={s.value} active={styles.shape === s.value} onClick={() => set("shape", s.value)}>{s.label}</Choice>
            ))}
          </div>
        </div>
        <div className="space-y-1.5">
          <div className="flex items-center justify-between gap-2">
            <Label className="text-xs">Corner colour</Label>
            <Switch aria-label="Custom corner colours" checked={customCorners}
              onCheckedChange={(on) => onChange(on
                ? { cornerSquareColor: toHex6(codeSolid), cornerDotColor: toHex6(codeSolid) }
                : { cornerSquareColor: "", cornerDotColor: "" })} />
          </div>
          {customCorners ? (
            <div className="flex items-center gap-1.5">
              <ColorWell small label="Corner frame colour" value={styles.cornerSquareColor || codeSolid}
                onChange={(c) => set("cornerSquareColor", c)} />
              <span className="text-[11px] text-muted-foreground">Frame</span>
              <ColorWell small label="Corner centre colour" value={styles.cornerDotColor || styles.cornerSquareColor || codeSolid}
                onChange={(c) => set("cornerDotColor", c)} />
              <span className="text-[11px] text-muted-foreground">Centre</span>
            </div>
          ) : (
            <p className="text-[11px] text-muted-foreground">Same as the code</p>
          )}
        </div>
      </div>
      {styles.shape === "circle" && (
        <p className="text-[11px] leading-snug text-muted-foreground">
          Circle puts the code in a round badge. The extra dots sit outside the code and don&apos;t affect scanning.
        </p>
      )}

      {/* Error correction */}
      <div className="flex items-center justify-between gap-2">
        <Label className="shrink-0 text-xs">
          Error correction{" "}
          <span className="font-normal text-[11px] text-muted-foreground">
            {EC_PCT[ec]}{hasLogo ? ", a logo needs Q or H" : ec === "H" ? ", best with a logo" : ""}
          </span>
        </Label>
        <div className="flex gap-1">
          {(["L", "M", "Q", "H"] as ErrorLevel[]).map((level) => {
            const blocked = hasLogo && (level === "L" || level === "M");
            return (
              <button key={level} type="button" disabled={blocked} onClick={() => set("errorLevel", level)}
                aria-pressed={ec === level}
                aria-label={`Error correction ${level}`}
                title={blocked ? "A logo needs Q or H" : `${EC_PCT[level]} recovery`}
                className={cn("px-2 py-0.5 rounded-md text-[12px] font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-40",
                  ec === level ? "bg-primary text-[var(--brand-ink)]" : "bg-secondary text-muted-foreground hover:text-foreground")}>
                {level}
              </button>
            );
          })}
        </div>
      </div>

      {/* Margin and logo */}
      <div className="grid grid-cols-2 gap-3">
        <div className="space-y-1.5">
          <div className="flex items-center justify-between">
            <Label className="text-xs">Margin</Label>
            <span className="text-[12px] text-muted-foreground tabular-nums">{styles.quietZone}</span>
          </div>
          <input type="range" min={0} max={QUIET_ZONE_MAX} value={styles.quietZone}
            aria-label="Margin"
            onChange={(e) => set("quietZone", Number(e.target.value))}
            className="w-full accent-primary h-1" />
        </div>

        <div className="space-y-1.5">
          <div className="flex items-center justify-between">
            <Label className="text-xs">Centre logo</Label>
            {hasLogo && (
              <button type="button" onClick={() => set("logoUrl", "")}
                className="text-[11px] text-muted-foreground hover:text-foreground">Remove</button>
            )}
          </div>
          <input
            ref={fileRef}
            type="file"
            accept={ACCEPTED_LOGO_UPLOADS.join(",")}
            className="hidden"
            onChange={(e) => {
              const file = e.target.files?.[0];
              // Reset immediately so picking the same file twice re-fires.
              e.target.value = "";
              void onLogoFile(file);
            }}
          />
          <Button type="button" variant="outline" size="sm" className="h-7 w-full gap-1.5 text-[12px]" disabled={reading}
            onClick={() => fileRef.current?.click()}>
            <IconPhoto className="h-3.5 w-3.5" /> {reading ? "Reading…" : hasLogo ? "Replace" : "Upload"}
          </Button>
          {hasLogo && (
            <div className="space-y-1.5 pt-0.5">
              <MiniRange label="Size" value={Math.min(LOGO_SIZE_MAX, Math.max(LOGO_SIZE_MIN, styles.logoSize))}
                min={LOGO_SIZE_MIN} max={LOGO_SIZE_MAX} suffix="%" onChange={(v) => set("logoSize", v)} />
              <MiniRange label="Space" value={styles.logoMargin} min={0} max={LOGO_MARGIN_MAX}
                onChange={(v) => set("logoMargin", v)} />
              <div className="flex items-center justify-between gap-2">
                <span className="text-[11px] text-muted-foreground">Logo background</span>
                <div className="flex items-center gap-1.5">
                  {plateOn && (
                    <ColorWell small label="Logo background colour" value={styles.logoBackground}
                      onChange={(c) => set("logoBackground", c)} />
                  )}
                  <Switch aria-label="Logo background" checked={plateOn}
                    onCheckedChange={(on) => set("logoBackground", on ? "#FFFFFF" : "")} />
                </div>
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
