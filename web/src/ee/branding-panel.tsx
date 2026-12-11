"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  IconBuilding, IconCheck, IconChevronDown, IconLink, IconLoader2,
  IconLock, IconRefresh, IconSparkles, IconUpload, IconWand, IconWorld,
} from "@tabler/icons-react";
import { useAppStore } from "@/lib/store";
import { api, ApiError } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Card, CardContent } from "@/components/ui/card";
import { Switch } from "@/components/ui/switch";
import { Badge } from "@/components/ui/badge";
import { UpgradeGate } from "@/components/shared/upgrade-gate";
import { SettingRow, SettingDivider, SettingFooter } from "@/components/settings/setting-row";
import { cn } from "@/lib/utils";
import { useFeature } from "@/lib/hooks/use-plan-features";
import { minPlanFor, planLabelFor } from "@/lib/feature-min-plan";

const DEFAULT_BRAND_COLOR = "#F3F1EC"; // matches --brand in globals.css
const HEX_RE = /^#[0-9a-fA-F]{6}$/;
// Loose hostname check for the client: the backend does the strict check.
// Accepts things like `dashboards.acme.com`; rejects protocols and paths.
const HOSTNAME_RE = /^(?!-)[a-z0-9-]{1,63}(\.[a-z0-9-]{1,63})+$/i;

// Root domain (last two labels) -> sensible dashboard subdomain suggestions.
// Ordered so the most idiomatic ones show up first.
const SUBDOMAIN_SUGGESTIONS = ["dashboards", "analytics", "reports", "data", "app"];

function rootFor(host: string) {
  const parts = host.toLowerCase().split(".").filter(Boolean);
  if (parts.length < 2) return "";
  return parts.slice(-2).join(".");
}

// Brand & White-Label settings: logo, brand colour, dashboard domain, TRIMS
// branding and favicon. Shown on /settings/branding and in the "Brand & domain"
// box on the Dashboards page, so both always offer the same controls.
export function BrandingPanel({ className }: { className?: string }) {
  const { activeWorkspace, setActiveWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id;
  const queryClient = useQueryClient();
  // Same entitlement source UpgradeGate reads, so the card's plan badge only
  // shows when the gate is locked.
  const canWhiteLabel = useFeature("white_label");

  // Cast to a loose shape so TS accepts branding fields until store types settle.
  const ws = activeWorkspace as unknown as {
    id?: string;
    logo?: string;
    brand_color?: string;
    favicon_url?: string;
    custom_dashboard_domain?: string;
    white_label?: boolean;
  } | null;

  // Server-backed state, seeded from the workspace on mount
  const [logo, setLogo] = useState(ws?.logo ?? "");
  const [brandColor, setBrandColor] = useState(ws?.brand_color || DEFAULT_BRAND_COLOR);
  const [customDomain, setCustomDomain] = useState(ws?.custom_dashboard_domain ?? "");
  const [whiteLabel, setWhiteLabel] = useState(!!ws?.white_label);
  const [favicon, setFavicon] = useState(ws?.favicon_url ?? "");
  const [showFaviconAdvanced, setShowFaviconAdvanced] = useState(false);

  // Baselines for the "dirty?" check. Initialized from the same server data so
  // opening the page never shows the Save footer prematurely. They are state,
  // not refs: the footers are derived from them, and a ref updated after a save
  // never re-rendered, so the footer stayed up and Discard did nothing.
  const [savedBrandColor, setSavedBrandColor] = useState(ws?.brand_color || DEFAULT_BRAND_COLOR);
  const [savedDomain, setSavedDomain] = useState(ws?.custom_dashboard_domain ?? "");
  const [savedWhiteLabel, setSavedWhiteLabel] = useState(!!ws?.white_label);
  const [savedFavicon, setSavedFavicon] = useState(ws?.favicon_url ?? "");

  // Re-sync when the user switches workspaces or the workspace object gets a
  // new payload (e.g. after PATCH). Without this, values would go stale.
  useEffect(() => {
    setLogo(ws?.logo ?? "");
    setBrandColor(ws?.brand_color || DEFAULT_BRAND_COLOR);
    setCustomDomain(ws?.custom_dashboard_domain ?? "");
    setWhiteLabel(!!ws?.white_label);
    setFavicon(ws?.favicon_url ?? "");
    setSavedBrandColor(ws?.brand_color || DEFAULT_BRAND_COLOR);
    setSavedDomain(ws?.custom_dashboard_domain ?? "");
    setSavedWhiteLabel(!!ws?.white_label);
    setSavedFavicon(ws?.favicon_url ?? "");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ws?.id]);

  const brandDirty = brandColor !== savedBrandColor;
  const whiteLabelDirty =
    customDomain.trim() !== savedDomain ||
    whiteLabel !== savedWhiteLabel ||
    favicon.trim() !== savedFavicon;

  const [savingBrand, setSavingBrand] = useState(false);
  const [savingWhiteLabel, setSavingWhiteLabel] = useState(false);
  const [uploadingLogo, setUploadingLogo] = useState(false);
  const [uploadingFavicon, setUploadingFavicon] = useState(false);
  const [detectingFavicon, setDetectingFavicon] = useState(false);
  const [showDomainPicker, setShowDomainPicker] = useState(false);
  const logoInputRef = useRef<HTMLInputElement>(null);
  const faviconInputRef = useRef<HTMLInputElement>(null);

  // Load existing workspace domains so the user can reuse them instead of
  // retyping. Uses the shared api client so it works through API_ORIGIN in
  // production (Cloudflare Pages can't proxy /api). Falls back to empty on any
  // failure (free plans without the domains feature, network hiccups, etc.).
  const { data: domainsData } = useQuery({
    queryKey: ["domains", "for-branding", workspaceId],
    queryFn: async () => {
      if (!workspaceId) return [] as Array<{ id: string; domain: string; verified?: boolean }>;
      try {
        return await api.domains.list(workspaceId);
      } catch {
        return [];
      }
    },
    enabled: !!workspaceId,
    staleTime: 60_000,
  });

  // Live provisioning status + the exact CNAME to add. Polls while the domain
  // is still being validated so the panel flips to "Active" on its own.
  // Keyed on the saved domain so changing or clearing it never shows the old
  // domain's status; saveWhiteLabel also invalidates it.
  const { data: domainStatus } = useQuery({
    queryKey: ["dashboard-domain-status", workspaceId, savedDomain],
    queryFn: () => api.branding.domainStatus(workspaceId as string),
    enabled: !!workspaceId && !!savedDomain,
    staleTime: 30_000,
    refetchInterval: (q) => (q.state.data && !q.state.data.active ? 20_000 : false),
  });

  // Build the suggestion list: existing workspace domains + sibling subdomains
  // for each unique root. E.g. if you added `go.acme.com`, we suggest
  // `dashboards.acme.com`, `analytics.acme.com`, etc.
  const suggestions = useMemo(() => {
    type S = { value: string; label: string; kind: "existing" | "sibling" };
    const out: S[] = [];
    const seen = new Set<string>();
    const push = (s: S) => {
      const v = s.value.toLowerCase();
      if (seen.has(v)) return;
      seen.add(v);
      out.push(s);
    };
    const existing: Array<{ domain: string; verified?: boolean }> = (domainsData || []).map(
      (d: { domain: string; verified?: boolean }) => ({ domain: d.domain, verified: d.verified })
    );
    for (const d of existing) {
      push({
        value: d.domain,
        label: d.domain + (d.verified ? " · verified" : " · unverified"),
        kind: "existing",
      });
    }
    const roots = new Set<string>();
    existing.forEach((d) => {
      const r = rootFor(d.domain);
      if (r) roots.add(r);
    });
    // If the user has typed anything, treat that root as a suggestion source too.
    const typedRoot = rootFor(customDomain);
    if (typedRoot) roots.add(typedRoot);
    for (const root of roots) {
      for (const prefix of SUBDOMAIN_SUGGESTIONS) {
        push({ value: `${prefix}.${root}`, label: `${prefix}.${root}`, kind: "sibling" });
      }
    }
    return out.slice(0, 12);
  }, [domainsData, customDomain]);

  const uploadImage = async (kind: "logo" | "favicon", file: File) => {
    if (!workspaceId) return;
    const maxBytes = kind === "favicon" ? 512 * 1024 : 2 * 1024 * 1024;
    if (file.size > maxBytes) {
      toast.error(kind === "logo" ? "Logo must be 2 MB or smaller" : "Favicon must be 512 KB or smaller");
      return;
    }
    if (kind === "logo") setUploadingLogo(true);
    else setUploadingFavicon(true);
    try {
      const data = await api.workspaces.uploadImage(workspaceId, file, kind);
      if (kind === "logo") {
        const next = data.logo ?? "";
        setLogo(next);
        if (activeWorkspace) setActiveWorkspace({ ...activeWorkspace, logo: next });
        toast.success("Logo uploaded");
      } else {
        const next = data.favicon ?? "";
        setFavicon(next);
        setSavedFavicon(next);
        if (activeWorkspace) setActiveWorkspace({ ...activeWorkspace, favicon_url: next } as unknown as typeof activeWorkspace);
        toast.success("Favicon uploaded");
      }
    } catch (err) {
      const msg = err instanceof ApiError ? ((err.body as { error?: string } | null)?.error ?? "Upload failed") : "Upload failed";
      toast.error(msg);
    } finally {
      setUploadingLogo(false);
      setUploadingFavicon(false);
      if (logoInputRef.current) logoInputRef.current.value = "";
      if (faviconInputRef.current) faviconInputRef.current.value = "";
    }
  };

  const detectFavicon = async () => {
    const host = customDomain.trim().toLowerCase();
    if (!host) {
      toast.error("Add your dashboard domain first so we know where to look.");
      return;
    }
    if (!HOSTNAME_RE.test(host)) {
      toast.error("That doesn't look like a valid domain: try acme.com.");
      return;
    }
    setDetectingFavicon(true);
    try {
      const res = await api.branding.detectFavicon(host);
      setFavicon(res.favicon_url);
      toast.success(
        res.source === "google"
          ? "Couldn't find one on your site: using a generic icon."
          : "Favicon detected."
      );
    } catch (err) {
      const msg = err instanceof ApiError ? ((err.body as { error?: string } | null)?.error ?? "Failed to detect favicon") : "Failed to detect favicon";
      toast.error(msg);
    } finally {
      setDetectingFavicon(false);
    }
  };

  const saveBrand = async () => {
    if (!workspaceId) return;
    if (!HEX_RE.test(brandColor)) {
      toast.error("Use a 6-digit hex like #F3F1EC");
      return;
    }
    setSavingBrand(true);
    try {
      await api.workspaces.update(workspaceId, { brand_color: brandColor } as Partial<{ brand_color: string }>);
      setSavedBrandColor(brandColor);
      if (activeWorkspace) setActiveWorkspace({ ...activeWorkspace, brand_color: brandColor } as unknown as typeof activeWorkspace);
      toast.success("Brand color saved");
    } catch (err) {
      const msg = err instanceof ApiError ? ((err.body as { error?: string } | null)?.error ?? "Save failed") : "Save failed";
      toast.error(msg);
    } finally {
      setSavingBrand(false);
    }
  };

  const saveWhiteLabel = async () => {
    if (!workspaceId) return;
    const d = customDomain.trim().toLowerCase();
    if (d && !HOSTNAME_RE.test(d)) {
      toast.error("Custom domain must be a hostname like dashboards.acme.com (no https://, no /).");
      return;
    }
    const f = favicon.trim();
    if (f && !f.startsWith("https://") && !f.startsWith("data:image/")) {
      toast.error("Favicon URL must start with https:// (or upload a file).");
      return;
    }
    setSavingWhiteLabel(true);
    try {
      await api.workspaces.update(workspaceId, {
        custom_dashboard_domain: d || "",
        favicon_url: f || "",
        white_label: whiteLabel,
      } as Partial<{ custom_dashboard_domain: string; favicon_url: string; white_label: boolean }>);
      setSavedDomain(d);
      setSavedWhiteLabel(whiteLabel);
      setSavedFavicon(f);
      queryClient.invalidateQueries({ queryKey: ["dashboard-domain-status", workspaceId] });
      if (activeWorkspace) {
        setActiveWorkspace({
          ...activeWorkspace,
          custom_dashboard_domain: d,
          favicon_url: f,
          white_label: whiteLabel,
        } as unknown as typeof activeWorkspace);
      }
      toast.success("White-label settings saved");
    } catch (err) {
      const msg = err instanceof ApiError ? ((err.body as { error?: string } | null)?.error ?? "Save failed") : "Save failed";
      toast.error(msg);
    } finally {
      setSavingWhiteLabel(false);
    }
  };

  const discardBrand = () => setBrandColor(savedBrandColor);
  const discardWhiteLabel = () => {
    setCustomDomain(savedDomain);
    setWhiteLabel(savedWhiteLabel);
    setFavicon(savedFavicon);
  };

  const safeColor = HEX_RE.test(brandColor) ? brandColor : DEFAULT_BRAND_COLOR;
  // Label colour for the "Primary" preview chip, picked from the chip's own
  // fill (perceived luminance) so it stays readable on light and dark brands.
  const primaryChipInk = (() => {
    const n = parseInt(safeColor.slice(1), 16);
    const luminance = 0.299 * (n >> 16) + 0.587 * ((n >> 8) & 255) + 0.114 * (n & 255);
    return luminance > 150 ? "#08080A" : "#FFFFFF";
  })();

  return (
    <div className={cn("space-y-5", className)}>
      {/* Identity (logo + color) */}
      <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
        <CardContent className="p-5 space-y-5">
          <SettingRow
            title="Workspace logo"
            description="Shown in the sidebar, on shared dashboards, and in emails. PNG, JPG, WebP or GIF, up to 2 MB."
          >
            <div className="flex items-center gap-3">
              <div className="relative h-12 w-12 shrink-0 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-overlay)] overflow-hidden flex items-center justify-center">
                {logo ? (
                  // eslint-disable-next-line @next/next/no-img-element
                  <img src={logo} alt="Workspace logo" className="h-full w-full object-cover" />
                ) : (
                  <IconBuilding className="h-5 w-5 text-[var(--text-300)]" />
                )}
              </div>
              <input
                ref={logoInputRef}
                type="file"
                accept="image/png,image/jpeg,image/webp,image/gif"
                className="hidden"
                onChange={(e) => {
                  const f = e.target.files?.[0];
                  if (f) uploadImage("logo", f);
                }}
              />
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="h-8 text-xs gap-1.5"
                onClick={() => logoInputRef.current?.click()}
                disabled={uploadingLogo}
              >
                {uploadingLogo
                  ? <><IconLoader2 className="h-3.5 w-3.5 animate-spin" /> Uploading…</>
                  : <><IconUpload className="h-3.5 w-3.5" /> Upload</>}
              </Button>
            </div>
          </SettingRow>

          <SettingDivider />

          <SettingRow
            title="Brand color"
            description="Used for primary buttons, link accents, and chart highlights."
            htmlFor="brand-color-input"
          >
            <div className="space-y-2.5">
              <div className="flex items-center gap-2">
                <label
                  htmlFor="brand-color-picker"
                  className="relative h-9 w-9 rounded-md ring-1 ring-[var(--border-subtle)] overflow-hidden cursor-pointer flex-shrink-0 focus-within:ring-2 focus-within:ring-ring"
                  style={{ backgroundColor: safeColor }}
                  aria-label="Pick brand color"
                >
                  <input
                    id="brand-color-picker"
                    type="color"
                    value={safeColor}
                    onChange={(e) => setBrandColor(e.target.value.toUpperCase())}
                    className="absolute inset-0 opacity-0 cursor-pointer"
                  />
                </label>
                <Input
                  id="brand-color-input"
                  value={brandColor}
                  onChange={(e) => setBrandColor(e.target.value.toUpperCase())}
                  maxLength={7}
                  spellCheck={false}
                  className={cn(
                    "h-9 text-xs font-mono bg-[var(--bg-base)] uppercase w-28",
                    !HEX_RE.test(brandColor) && "ring-1 ring-amber-500/40"
                  )}
                  placeholder="#F3F1EC"
                />
                <Button
                  type="button"
                  size="icon"
                  variant="ghost"
                  className="h-9 w-9 text-[var(--text-300)] hover:text-[var(--text-100)]"
                  onClick={() => setBrandColor(DEFAULT_BRAND_COLOR)}
                  title="Reset to default"
                  aria-label="Reset to default color"
                >
                  <IconRefresh className="h-3.5 w-3.5" />
                </Button>
              </div>

              <div className="flex items-center gap-1.5">
                <span
                  className="inline-flex items-center rounded-md px-2.5 py-1 text-xs font-medium"
                  style={{ backgroundColor: safeColor, color: primaryChipInk }}
                >
                  Primary
                </span>
                <span
                  className="inline-flex items-center rounded-md border px-2.5 py-1 text-xs font-medium"
                  style={{ borderColor: safeColor, color: safeColor }}
                >
                  Outline
                </span>
                <span
                  className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-[11px] font-medium"
                  style={{ backgroundColor: safeColor + "1a", color: safeColor }}
                >
                  <IconSparkles className="h-2.5 w-2.5" /> Accent
                </span>
              </div>
            </div>
          </SettingRow>
        </CardContent>

        {brandDirty && (
          <SettingFooter>
            <Button size="sm" variant="ghost" className="h-8 text-xs" onClick={discardBrand} disabled={savingBrand}>
              Discard
            </Button>
            <Button
              size="sm"
              className="h-8 text-xs gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]"
              onClick={saveBrand}
              disabled={savingBrand}
            >
              {savingBrand
                ? <IconLoader2 className="h-3.5 w-3.5 animate-spin" />
                : <IconCheck className="h-3.5 w-3.5" />}
              Save color
            </Button>
          </SettingFooter>
        )}
      </Card>

      {/* White-Label card (premium-only) */}
      <UpgradeGate feature="white_label" label="white-label branding">
        <Card className="border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)]">
          <CardContent className="p-5 space-y-5">
            <div className="flex items-start gap-3 -mt-1">
              <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                <IconWorld className="h-4 w-4" />
              </div>
              <div className="flex-1 min-w-0">
                <div className="flex items-center gap-2">
                  <h3 className="text-sm font-semibold text-[var(--text-100)]">White-Label dashboard</h3>
                  {!canWhiteLabel && (
                    <Badge variant="outline" className="text-[11px] gap-1 border-[rgba(var(--brand-rgb),0.3)] bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                      <IconLock className="h-2.5 w-2.5" /> {planLabelFor(minPlanFor("white_label"))}
                    </Badge>
                  )}
                </div>
                <p className="text-xs text-[var(--text-300)] mt-0.5">
                  Serve dashboards on your own domain and remove TRIMS branding.
                </p>
              </div>
            </div>

            <SettingDivider />

            {/* Custom dashboard domain: combobox reusing existing workspace
                domains plus sibling subdomain suggestions. */}
            <SettingRow
              title="Custom dashboard domain"
              description={<>Add this hostname under <span className="font-medium">Cloudflare Pages → your project → Custom domains</span>, then create the <code className="rounded bg-[var(--bg-overlay)] px-1 text-[11px] font-mono">CNAME</code> it shows you. It serves dashboards once Cloudflare issues the certificate.</>}
              htmlFor="custom-domain"
            >
              <div className="space-y-1.5">
                <div
                  className="relative"
                  // Close the list only when focus leaves the whole picker, so
                  // tabbing from the input into a suggestion keeps it open.
                  onBlur={(e) => {
                    if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setShowDomainPicker(false);
                  }}
                >
                  <IconLink className="absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-[var(--text-300)] pointer-events-none" />
                  <Input
                    id="custom-domain"
                    placeholder="dashboards.yourcompany.com"
                    value={customDomain}
                    onChange={(e) => setCustomDomain(e.target.value.toLowerCase())}
                    onFocus={() => setShowDomainPicker(true)}
                    className="h-9 text-sm pl-8 pr-9 bg-[var(--bg-base)]"
                    spellCheck={false}
                    autoComplete="off"
                  />
                  {suggestions.length > 0 && (
                    <button
                      type="button"
                      className="absolute right-1 top-1/2 -translate-y-1/2 h-7 w-7 flex items-center justify-center rounded-md text-[var(--text-300)] hover:text-[var(--text-100)] hover:bg-[var(--bg-overlay)]"
                      // Keeps a mouse click from blurring the input (Safari does
                      // not focus buttons on click), so the toggle can close it.
                      onMouseDown={(e) => e.preventDefault()}
                      onClick={() => setShowDomainPicker((v) => !v)}
                      aria-label="Show domain suggestions"
                    >
                      <IconChevronDown className="h-3.5 w-3.5" />
                    </button>
                  )}
                  {showDomainPicker && suggestions.length > 0 && (
                    <div className="absolute z-10 top-[calc(100%+4px)] left-0 right-0 rounded-lg border border-[var(--border-default)] bg-[var(--bg-elevated)] shadow-lg overflow-hidden max-h-60 overflow-y-auto">
                      {suggestions.some((s) => s.kind === "existing") && (
                        <div className="px-2.5 pt-2 pb-1 text-[11px] font-semibold uppercase tracking-wide text-[var(--text-400)]">
                          Your domains
                        </div>
                      )}
                      {suggestions.filter((s) => s.kind === "existing").map((s) => (
                        <button
                          type="button"
                          key={"e-" + s.value}
                          // mousedown only keeps focus in the input; picking runs
                          // on click so Enter and Space work from the keyboard.
                          onMouseDown={(e) => e.preventDefault()}
                          onClick={() => {
                            setCustomDomain(s.value);
                            setShowDomainPicker(false);
                          }}
                          className="w-full flex items-center justify-between gap-2 px-3 py-2 text-xs text-left hover:bg-[var(--bg-overlay)] focus-visible:bg-[var(--bg-overlay)] text-[var(--text-100)]"
                        >
                          <span className="font-mono truncate">{s.value}</span>
                          <span className="text-[11px] text-[var(--text-400)] shrink-0">{s.label.split(" · ")[1] ?? ""}</span>
                        </button>
                      ))}
                      {suggestions.some((s) => s.kind === "sibling") && (
                        <div className="px-2.5 pt-2 pb-1 text-[11px] font-semibold uppercase tracking-wide text-[var(--text-400)] border-t border-[var(--border-subtle)]">
                          Suggested subdomains
                        </div>
                      )}
                      {suggestions.filter((s) => s.kind === "sibling").map((s) => (
                        <button
                          type="button"
                          key={"s-" + s.value}
                          onMouseDown={(e) => e.preventDefault()}
                          onClick={() => {
                            setCustomDomain(s.value);
                            setShowDomainPicker(false);
                          }}
                          className="w-full flex items-center justify-between gap-2 px-3 py-2 text-xs text-left hover:bg-[var(--bg-overlay)] focus-visible:bg-[var(--bg-overlay)] text-[var(--text-200)]"
                        >
                          <span className="font-mono truncate">{s.value}</span>
                          <span className="text-[11px] text-[var(--text-400)] shrink-0">Suggestion</span>
                        </button>
                      ))}
                    </div>
                  )}
                </div>
                {customDomain && !HOSTNAME_RE.test(customDomain) && (
                  <p className="text-[12px] text-amber-500">
                    Enter a hostname like <span className="font-mono">dashboards.acme.com</span>: no <span className="font-mono">https://</span>, no path.
                  </p>
                )}

                {/* Live status + the one CNAME the customer must add. */}
                {!!savedDomain && domainStatus?.configured && (
                  <div className="mt-1 space-y-2 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-base)] p-2.5">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-[12px] font-medium text-[var(--text-200)]">Domain status</span>
                      <span
                        className={cn(
                          "inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium",
                          domainStatus.active
                            ? "bg-emerald-500/10 text-[var(--success)] border border-emerald-500/30"
                            : "bg-amber-500/10 text-amber-500 border border-amber-500/30"
                        )}
                      >
                        <span className={cn("h-1.5 w-1.5 rounded-full", domainStatus.active ? "bg-emerald-400" : "bg-amber-400 animate-pulse")} />
                        {domainStatus.active ? "Active" : (domainStatus.status === "manual" ? "Needs setup" : "Pending DNS")}
                      </span>
                    </div>
                    <p className="text-[11px] text-[var(--text-400)]">Add this record in your DNS provider (one time):</p>
                    <div className="flex items-center justify-between gap-2 rounded bg-[var(--bg-overlay)] px-2 py-1.5">
                      <span className="font-mono text-[11px] text-[var(--text-200)] truncate">
                        CNAME&nbsp; <span className="text-[var(--text-100)]">{domainStatus.cname_name || "dashboards"}</span> &nbsp;→&nbsp; <span className="text-[var(--text-100)]">{domainStatus.cname_target}</span>
                      </span>
                      <button
                        type="button"
                        className="shrink-0 text-[11px] font-medium text-[var(--brand)] hover:underline"
                        onClick={async () => {
                          try {
                            await navigator.clipboard.writeText(domainStatus.cname_target);
                            toast.success("CNAME target copied");
                          } catch {
                            toast.error("Couldn't copy to clipboard");
                          }
                        }}
                        aria-label="Copy CNAME target"
                      >
                        Copy
                      </button>
                    </div>
                    <p className="text-[11px] text-[var(--text-400)]">
                      {domainStatus.active
                        ? "Live: shared dashboards now serve on your domain."
                        : domainStatus.automated
                          ? "We've registered it with our platform. It goes live automatically once your CNAME resolves and the certificate is issued (usually a few minutes)."
                          : "Once the CNAME resolves, this domain will serve your dashboards."}
                    </p>
                  </div>
                )}
              </div>
            </SettingRow>

            <SettingDivider />

            <SettingRow
              title="Hide TRIMS branding"
              description="Replaces our logo, footer, and powered-by mention with yours."
              htmlFor="wl-hide"
            >
              <div className="flex items-center justify-end gap-3">
                <span className="text-xs text-[var(--text-300)]">{whiteLabel ? "Hidden" : "Visible"}</span>
                <Switch id="wl-hide" checked={whiteLabel} onCheckedChange={setWhiteLabel} />
              </div>
            </SettingRow>

            <SettingDivider />

            {/* Favicon: upload primary, auto-detect secondary, URL advanced. */}
            <SettingRow
              title="Favicon"
              description="Icon shown in browser tabs for your white-labeled dashboards. Upload one, auto-detect from your site, or paste a URL."
            >
              <div className="space-y-3">
                <div className="flex items-center gap-3 flex-wrap">
                  <div className="relative h-10 w-10 shrink-0 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-overlay)] overflow-hidden flex items-center justify-center">
                    {favicon ? (
                      // eslint-disable-next-line @next/next/no-img-element
                      <img
                        src={favicon}
                        alt="Favicon preview"
                        className="h-8 w-8 object-contain"
                        onError={(e) => {
                          (e.currentTarget as HTMLImageElement).style.display = "none";
                        }}
                      />
                    ) : (
                      <IconWorld className="h-4 w-4 text-[var(--text-400)]" />
                    )}
                  </div>
                  <input
                    ref={faviconInputRef}
                    type="file"
                    accept="image/png,image/jpeg,image/webp,image/gif,image/x-icon,.ico"
                    className="hidden"
                    onChange={(e) => {
                      const f = e.target.files?.[0];
                      if (f) uploadImage("favicon", f);
                    }}
                  />
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className="h-8 text-xs gap-1.5"
                    onClick={() => faviconInputRef.current?.click()}
                    disabled={uploadingFavicon}
                  >
                    {uploadingFavicon
                      ? <><IconLoader2 className="h-3.5 w-3.5 animate-spin" /> Uploading…</>
                      : <><IconUpload className="h-3.5 w-3.5" /> Upload</>}
                  </Button>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className="h-8 text-xs gap-1.5"
                    onClick={detectFavicon}
                    disabled={detectingFavicon || !customDomain.trim()}
                    title={!customDomain.trim() ? "Add your dashboard domain first" : "Auto-detect from your site"}
                  >
                    {detectingFavicon
                      ? <><IconLoader2 className="h-3.5 w-3.5 animate-spin" /> Detecting…</>
                      : <><IconWand className="h-3.5 w-3.5" /> Auto-detect</>}
                  </Button>
                  {favicon && (
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      className="h-8 text-xs text-[var(--text-300)]"
                      onClick={() => setFavicon("")}
                    >
                      Clear
                    </Button>
                  )}
                </div>

                <button
                  type="button"
                  onClick={() => setShowFaviconAdvanced((v) => !v)}
                  className="text-[12px] text-[var(--text-400)] hover:text-[var(--text-200)] flex items-center gap-1"
                >
                  <IconChevronDown className={cn("h-3 w-3 transition-transform", showFaviconAdvanced && "rotate-180")} />
                  {showFaviconAdvanced ? "Hide" : "Show"} advanced (paste URL)
                </button>
                {showFaviconAdvanced && (
                  <Input
                    aria-label="Favicon URL"
                    placeholder="https://yourcompany.com/favicon.ico"
                    value={favicon}
                    onChange={(e) => setFavicon(e.target.value)}
                    className="h-9 text-sm bg-[var(--bg-base)] font-mono"
                    spellCheck={false}
                  />
                )}
              </div>
            </SettingRow>
          </CardContent>

          {whiteLabelDirty && (
            <SettingFooter>
              <Button size="sm" variant="ghost" className="h-8 text-xs" onClick={discardWhiteLabel} disabled={savingWhiteLabel}>
                Discard
              </Button>
              <Button
                size="sm"
                className="h-8 text-xs gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]"
                onClick={saveWhiteLabel}
                disabled={savingWhiteLabel}
              >
                {savingWhiteLabel
                  ? <IconLoader2 className="h-3.5 w-3.5 animate-spin" />
                  : <IconCheck className="h-3.5 w-3.5" />}
                Save white-label
              </Button>
            </SettingFooter>
          )}
        </Card>
      </UpgradeGate>
    </div>
  );
}
