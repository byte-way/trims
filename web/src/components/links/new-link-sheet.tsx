"use client";

import { useState, useMemo, useEffect, useCallback } from "react";
import {
  IconCalendar, IconFlask, IconWorld, IconLink, IconLock, IconMapPin, IconPlus, IconRefresh,
  IconDeviceMobile, IconTags, IconWand, IconCopy, IconCheck, IconAlertTriangle, IconChevronDown,
  IconDeviceDesktop, IconDeviceTablet, IconEye, IconArrowsShuffle, IconLoader2, IconExternalLink,
  IconX, IconUpload, IconLayoutList, IconPhoto, IconMessageCircle, IconChartBar, IconWorldWww,
  IconFileDescription, IconShieldLock, IconPencil,
} from "@tabler/icons-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { DeviceRedirectFields } from "@/components/links/device-redirect-fields";

import { Switch } from "@/components/ui/switch";
import { Separator } from "@/components/ui/separator";
import { Textarea } from "@/components/ui/textarea";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { cn } from "@/lib/utils";
import { safeHref } from "@/lib/safe-url";
import { QRBox } from "@/components/qr/qr-box";
import { StyledQR } from "@/components/qr/styled-qr";
import { QRBuilder } from "@/components/qr/qr-builder";
import { qrDesignBody } from "@/components/qr/qr-style-controls";
import { DEFAULT_STYLES, type QRStyles } from "@/components/qr/qr-style";
import { toScanUrl } from "@/lib/link-slug";
import { useCreateLink } from "@/lib/hooks/use-queries";
import { useAppStore } from "@/lib/store";
import { useQueryClient, useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { motion, AnimatePresence } from "framer-motion";
import { api, type QRCodeRecord } from "@/lib/api";
import { useFeature } from "@/lib/hooks/use-plan-features";
import { ProBadge, useUpgrade } from "@/components/billing/premium-lock";
import { endOfDay, format, parseISO } from "date-fns";

type BulkResult = { url: string; shortUrl?: string; error?: string };

const isHttpUrl = (u: string) => u.startsWith("http://") || u.startsWith("https://");

/** Non-empty pasted lines, split into ones we can shorten and ones we can't. */
function splitBulkLines(raw: string) {
  const lines = raw.split("\n").map((u) => u.trim()).filter((u) => u.length > 0);
  return { valid: lines.filter(isHttpUrl), invalid: lines.filter((u) => !isHttpUrl(u)) };
}

const GEO_COUNTRIES = [
  { code: "US", name: "United States" },
  { code: "GB", name: "United Kingdom" },
  { code: "CA", name: "Canada" },
  { code: "AU", name: "Australia" },
  { code: "DE", name: "Germany" },
  { code: "FR", name: "France" },
  { code: "JP", name: "Japan" },
  { code: "IN", name: "India" },
  { code: "BR", name: "Brazil" },
  { code: "MX", name: "Mexico" },
  { code: "ES", name: "Spain" },
  { code: "IT", name: "Italy" },
  { code: "NL", name: "Netherlands" },
  { code: "SE", name: "Sweden" },
  { code: "NO", name: "Norway" },
  { code: "DK", name: "Denmark" },
  { code: "FI", name: "Finland" },
  { code: "PL", name: "Poland" },
  { code: "CH", name: "Switzerland" },
  { code: "AT", name: "Austria" },
  { code: "BE", name: "Belgium" },
  { code: "IE", name: "Ireland" },
  { code: "PT", name: "Portugal" },
  { code: "GR", name: "Greece" },
  { code: "TR", name: "Turkey" },
  { code: "RU", name: "Russia" },
  { code: "CN", name: "China" },
  { code: "KR", name: "South Korea" },
  { code: "SG", name: "Singapore" },
  { code: "AE", name: "United Arab Emirates" },
  { code: "SA", name: "Saudi Arabia" },
  { code: "IL", name: "Israel" },
  { code: "ZA", name: "South Africa" },
  { code: "NG", name: "Nigeria" },
  { code: "KE", name: "Kenya" },
  { code: "EG", name: "Egypt" },
  { code: "AR", name: "Argentina" },
  { code: "CL", name: "Chile" },
  { code: "CO", name: "Colombia" },
  { code: "PE", name: "Peru" },
  { code: "TH", name: "Thailand" },
  { code: "VN", name: "Vietnam" },
  { code: "ID", name: "Indonesia" },
  { code: "PH", name: "Philippines" },
  { code: "MY", name: "Malaysia" },
  { code: "NZ", name: "New Zealand" },
  { code: "UA", name: "Ukraine" },
  { code: "RO", name: "Romania" },
  { code: "CZ", name: "Czech Republic" },
  { code: "HU", name: "Hungary" },
];

/**
 * The new-link sheet.
 *
 * Works two ways:
 *
 *   uncontrolled: wrap a trigger:  <NewLinkSheet><Button/></NewLinkSheet>
 *   controlled: pass open/onOpenChange, and no trigger is rendered
 *
 * The controlled mode exists because useNewLinkStore had no subscriber. Three
 * entry points called `useNewLinkStore.open()`: the "Create Link" button on the
 * empty links page, "Create new link" in the command palette, and the `n`
 * keyboard shortcut, and all three set a flag that nothing rendered, so every
 * one of them did nothing at all. The only working paths were the trigger
 * wrappers in the header and on the dashboard.
 *
 * One controlled instance is mounted in the dashboard layout for the store, and
 * the existing trigger wrappers are left as they are: they work, and swapping
 * them out would be a refactor of working code rather than a fix. Several
 * instances can coexist because a closed sheet fetches nothing (its queries are
 * gated on `open`) and only one can be open at a time.
 */
export function NewLinkSheet({
  children,
  open: controlledOpen,
  onOpenChange,
  initialMode = "single",
  campaignId,
}: {
  children?: React.ReactNode;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  /**
   * Create the link inside this campaign. The server attaches it on create and
   * fills blank UTMs and the domain from the campaign's defaults. Single mode only.
   */
  campaignId?: string;
  /**
   * Which tab to land on. The Links page's "Bulk paste" action opens this sheet
   * directly in bulk mode, so the same task has one design whichever button is
   * pressed.
   */
  initialMode?: "single" | "bulk";
}) {
  const [internalOpen, setInternalOpen] = useState(false);
  const isControlled = controlledOpen !== undefined;
  const open = isControlled ? controlledOpen : internalOpen;
  // The link that was just created, or null while the form is being filled in.
  //
  // After creating a link the sheet stays open on a success panel, so the short
  // URL, the one thing the user came for, is on screen and copyable until they
  // dismiss it. A toast alone vanishes after a few seconds.
  const [created, setCreated] = useState<{ id: string; shortUrl: string; slug: string; autoCopied: boolean } | null>(null);
  const [copied, setCopied] = useState(false);
  // Every internal setOpen(false) (cancel, done) routes through this, so closing
  // works identically in both modes. Resetting on close is handled by an effect
  // keyed on `open` instead of here, so that dismissing via Esc, the overlay, the
  // X, or the store all behave the same.
  const setOpen = useCallback(
    (value: boolean) => {
      if (isControlled) onOpenChange?.(value);
      else setInternalOpen(value);
    },
    [isControlled, onOpenChange],
  );
  const [mode, setMode] = useState<"single" | "bulk">(initialMode);
  const [showAdvanced, setShowAdvanced] = useState(false);
  // QR code, generated for every link
  //
  // Every link gets a QR code, designed here and saved against the link on create.
  //
  // An earlier version only wrote a record when the user opened the editor and
  // changed something, to keep the QR list from mirroring the links list. That was
  // the wrong call: a QR code is part of what a short link is, and making people go
  // and build one separately afterwards is the thing this dialog exists to avoid.
  //
  // The provisional slug exists because the preview has to render before the link
  // exists. When the user types a custom slug the preview encodes the real future URL.
  // When they do not, the slug is generated server-side and cannot be known here, so
  // the preview stands in with a placeholder of the same shape: the design is what
  // is being chosen at that moment, and the design is what gets applied to the real
  // code after creation. It is labelled as a preview rather than passed off as final.
  //
  // Held in state, not derived, so it does not reshuffle on every keystroke and the
  // preview stops flickering while the user types.
  const [qrStyles, setQrStyles] = useState<QRStyles>(DEFAULT_STYLES);
  const [qrEditorOpen, setQrEditorOpen] = useState(false);
  const [provisionalSlug, setProvisionalSlug] = useState(() => Math.random().toString(36).slice(2, 8));
  // The QR record written on create, so the success panel edits it rather than
  // writing a second one.
  const [createdQR, setCreatedQR] = useState<QRCodeRecord | null>(null);
  const canQR = useFeature("qr_code");
  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id;
  const queryClient = useQueryClient();

  // Plan gating: pre-emptively lock premium controls so free users see what's
  // gated before they click. The reactive upgrade modal still covers submit.
  const canCustomAlias = useFeature("custom_alias");
  const canGeo = useFeature("geo_routing");
  const canABTest = useFeature("ab_testing");
  const canBulk = useFeature("bulk_shortening");
  const canPassword = useFeature("password_protection");
  const canExpiry = useFeature("link_expiration");
  const canDevice = useFeature("device_targeting");
  const canConversion = useFeature("advanced_analytics");
  const openUpgrade = useUpgrade();

  // Fetch domains and folders for dropdowns
  const { data: domainsData } = useQuery({
    queryKey: ["domains", workspaceId],
    queryFn: () => api.domains.list(workspaceId || ""),
    enabled: !!workspaceId && open,
    staleTime: 300000,
  });
  const { data: foldersData } = useQuery({
    queryKey: ["folders", workspaceId],
    queryFn: () => api.folders.list(workspaceId || ""),
    enabled: !!workspaceId && open,
    staleTime: 300000,
  });
  const domains = domainsData || [];
  const folders = foldersData || [];

  // Bulk mode state
  const [bulkUrls, setBulkUrls] = useState("");
  const [showBulkOptions, setShowBulkOptions] = useState(false);
  const [isBulkSubmitting, setIsBulkSubmitting] = useState(false);
  const [bulkResults, setBulkResults] = useState<BulkResult[]>([]);

  // Form state
  const [url, setUrl] = useState("");
  const [domain, setDomain] = useState("trims");
  const [alias, setAlias] = useState("");
  const [title, setTitle] = useState("");
  const [folder, setFolder] = useState("");
  const [tagsInput, setTagsInput] = useState("");

  // Advanced state
  const [enableExpiry, setEnableExpiry] = useState(false);
  const [expiryDate, setExpiryDate] = useState("");
  const [enablePassword, setEnablePassword] = useState(false);
  const [password, setPassword] = useState("");
  const [enableGeoRedirect, setEnableGeoRedirect] = useState(false);
  const [enableDeviceRedirect, setEnableDeviceRedirect] = useState(false);
  const [enableABTest, setEnableABTest] = useState(false);
  const [enableRotation, setEnableRotation] = useState(false);
  const [enableMalwareScan, setEnableMalwareScan] = useState(true);
  const [enableBotFilter, setEnableBotFilter] = useState(true);
  const [androidUrl, setAndroidUrl] = useState("");
  const [iosUrl, setIosUrl] = useState("");
  const [macosUrl, setMacosUrl] = useState("");
  const [windowsUrl, setWindowsUrl] = useState("");
  const [linuxUrl, setLinuxUrl] = useState("");
  const [abUrlA, setAbUrlA] = useState("");
  const [abUrlB, setAbUrlB] = useState("");
  const [abSplit, setAbSplit] = useState(50);
  const [geoRules, setGeoRules] = useState<{ countryCode: string; destinationUrl: string }[]>([]);
  const [rotationUrls, setRotationUrls] = useState<string[]>([]);

  // UTM state
  const [utmSource, setUtmSource] = useState("");
  const [utmMedium, setUtmMedium] = useState("");
  const [utmCampaign, setUtmCampaign] = useState("");
  const [utmContent, setUtmContent] = useState("");
  const [utmTerm, setUtmTerm] = useState("");

  // Enhancements
  const [description, setDescription] = useState("");
  const [ogImage, setOgImage] = useState("");
  const [ogVideo, setOgVideo] = useState("");
  const [expiredUrl, setExpiredUrl] = useState("");
  const [comments, setComments] = useState("");
  const [enableProxy, setEnableProxy] = useState(false);
  const [enableRewrite, setEnableRewrite] = useState(false);
  const [enablePublicStats, setEnablePublicStats] = useState(false);
  const [enableTrackConversion, setEnableTrackConversion] = useState(false);

  // Alias check
  const [aliasAvailable, setAliasAvailable] = useState<boolean | null>(null);
  const [checking, setChecking] = useState(false);

  const createLink = useCreateLink();
  const [isSubmitting, setIsSubmitting] = useState(false);

  // Alias availability check
  useEffect(() => {
    if (!alias || alias.length < 2) { setAliasAvailable(null); return; }
    setChecking(true);
    const timer = setTimeout(function() {
      fetch("/api/links/check-alias?alias=" + encodeURIComponent(alias) + (domain !== "trims" ? "&domain_id=" + domain : ""), { credentials: "include" })
        // A failed check is "unknown", not "available".
        .then(function(res) { if (!res.ok) throw new Error("alias check failed"); return res.json(); })
        .then(function(data) { setAliasAvailable(data.available !== false); })
        .catch(function() { setAliasAvailable(null); })
        .finally(function() { setChecking(false); });
    }, 500);
    return function() { clearTimeout(timer); setChecking(false); };
  }, [alias, domain]);

  // UTM preview
  const utmPreview = useMemo(() => {
    const params = new URLSearchParams();
    if (utmSource) params.set("utm_source", utmSource);
    if (utmMedium) params.set("utm_medium", utmMedium);
    if (utmCampaign) params.set("utm_campaign", utmCampaign);
    if (utmContent) params.set("utm_content", utmContent);
    if (utmTerm) params.set("utm_term", utmTerm);
    const qs = params.toString();
    if (!url || !qs) return "";
    const sep = url.includes("?") ? "&" : "?";
    return `${url}${sep}${qs}`;
  }, [url, utmSource, utmMedium, utmCampaign, utmContent, utmTerm]);

  const domainLabel = domain === "trims" ? "trims.app" : (domains.find((d) => d.id === domain)?.domain || "trims.app");
  const fullPreview = alias ? `${domainLabel}/${alias}` : "";
  // What the QR box draws. Falls back to the provisional slug so a code is always on
  // screen; encodes the /q/ path either way so the preview matches the artefact.
  const qrPreviewUrl = toScanUrl(`https://${domainLabel}/${alias || provisionalSlug}`);

  const handleSubmit = async () => {
    if (isSubmitting) return;
    setIsSubmitting(true);
    try {
    const parsedTags = tagsInput.split(",").map(t => t.trim()).filter(Boolean);
    const finalUrl = utmPreview || url;
    // Send the exact moment that was picked. Rounding it to whole days moved
    // the expiry time, and a past date created a link that never
    // expires. The server accepts an absolute RFC3339 expiresAt.
    let expiresAt: string | undefined = undefined;
    if (enableExpiry) {
      const when = expiryDate ? new Date(expiryDate) : null;
      if (!when || Number.isNaN(when.getTime()) || when.getTime() <= Date.now()) {
        setShowAdvanced(true);
        toast.error(expiryDate ? "Pick an expiry time in the future" : "Pick when the link should expire, or turn expiration off");
        return;
      }
      expiresAt = when.toISOString();
    }
    // An A/B test with one URL is reported, not skipped.
    if (enableABTest && (!abUrlA.trim() || !abUrlB.trim())) {
      setShowAdvanced(true);
      toast.error("Add both URLs for the A/B test, or turn it off");
      return;
    }
    const body: Record<string, unknown> = {
      url: finalUrl,
      // Free plans cannot set an alias; never send one from stale state.
      customCode: canCustomAlias && alias ? alias : undefined,
      title: title || undefined,
      password: enablePassword ? password : undefined,
      workspaceId: workspaceId || undefined,
      folderId: folder && folder !== "unassigned" ? folder : undefined,
      domainId: domain !== "trims" ? domain : undefined,
      tags: parsedTags.length > 0 ? parsedTags : undefined,
      ...(expiresAt && { expiresAt }),
      ...(enableDeviceRedirect && androidUrl && { androidRedirect: androidUrl }),
      ...(enableDeviceRedirect && iosUrl && { iosRedirect: iosUrl }),
      ...(enableDeviceRedirect && macosUrl && { macosRedirect: macosUrl }),
      ...(enableDeviceRedirect && windowsUrl && { windowsRedirect: windowsUrl }),
      ...(enableDeviceRedirect && linuxUrl && { linuxRedirect: linuxUrl }),
      malwareScan: enableMalwareScan,
      botFilter: enableBotFilter,
      ...(enableGeoRedirect && geoRules.length > 0 && { geoRules }),
      ...(description && { description }),
      ...(ogImage && { image: ogImage }),
      ...(ogVideo && { video: ogVideo }),
      ...(expiredUrl && { expiredUrl }),
      ...(comments && { comments }),
      ...(enableProxy && { proxy: true }),
      ...(enableRewrite && { rewrite: true }),
      ...(enablePublicStats && { publicStats: true }),
      ...(enableTrackConversion && { trackConversion: true }),
      ...(utmSource && { utmSource }),
      ...(utmMedium && { utmMedium }),
      ...(utmCampaign && { utmCampaign }),
      ...(utmContent && { utmContent }),
      ...(utmTerm && { utmTerm }),
      ...(campaignId && { campaignId }),
    };
    const res = await fetch('/api/shorten', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      credentials: 'include',
      body: JSON.stringify(body),
    });
    if (!res.ok) {
      const data = await res.json();
      toast.error(data.error || 'Failed to create link');
      return;
    }
    const newLink = await res.json();
    // The link exists from here on. A failed A/B or rotation save must say so
    // without claiming the link was not created (a retry would make a duplicate).
    if (enableABTest && abUrlA && abUrlB) {
      const abVariants = [
        { destination_url: abUrlA, weight: abSplit },
        { destination_url: abUrlB, weight: 100 - abSplit },
      ];
      try {
        const abRes = await fetch(`/api/links/${newLink.id}/ab-variants`, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          credentials: 'include',
          body: JSON.stringify({ enabled: true, variants: abVariants }),
        });
        if (!abRes.ok) throw new Error();
      } catch {
        toast.error("Link created, but its A/B test was not saved", {
          description: "Edit the link to set up the A/B test again.",
        });
      }
    }
    if (enableRotation && rotationUrls.filter(u => u.trim()).length > 0) {
      const urls = rotationUrls.filter(u => u.trim());
      try {
        const rotRes = await fetch(`/api/links/${newLink.id}/rotation`, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          credentials: 'include',
          body: JSON.stringify({ enabled: true, urls }),
        });
        if (!rotRes.ok) throw new Error();
      } catch {
        toast.error("Link created, but its rotation URLs were not saved", {
          description: "Edit the link to add them again.",
        });
      }
    }
    queryClient.invalidateQueries({ queryKey: ['links'] });
    if (campaignId) queryClient.invalidateQueries({ queryKey: ['campaigns'] });

    // The server is the authority on the short URL: it resolves the workspace's
    // verified custom domain, so building the URL from local state here would
    // show trims.app for a link that lives on links.brand.com. The
    // local fallback only covers a response missing the field.
    const slug: string = newLink.alias || newLink.shortCode || alias;
    const shortUrl: string = newLink.shortUrl || `https://${domainLabel}/${slug}`;

    // Generate the link's QR code.
    //
    // Every link gets one, with whatever design was chosen in the form. Not gated on the
    // user having customised anything: a QR code is part of what a short link is, and
    // nobody should have to build one afterwards.
    //
    // After the link exists and non-fatal. The link is the
    // thing being created; the QR is an attachment. If this call fails (a network blip, a
    // plan limit) the link is still created and still shown, rather than an error for a
    // link that was created perfectly.
    //
    // destination_url is the link's destination, the `url` the user typed, not the /q/
    // path. The /q/ form is what the code encodes, derived from the link slug by
    // qrEncodedUrl wherever the code is drawn, so scans are still counted apart from
    // clicks. toScanUrl is still used in this file for the QR box preview.
    if (canQR && workspaceId) {
      try {
        const res = await api.qr.create({
          workspace_id: workspaceId,
          link_id: newLink.id,
          name: title.trim() || slug,
          qr_type: "dynamic",
          destination_url: url.trim(),
          ...qrDesignBody(qrStyles),
        });
        // Held so the success panel's QR box edits this record instead of creating
        // another. Without it the pencil there opens the designer with no record to
        // edit, and saving would write a second QR (unattached, because nothing
        // picked a link) for a link that already has one.
        setCreatedQR(res?.qr_code ?? null);
        queryClient.invalidateQueries({ queryKey: ['qr-codes'] });
      } catch {
        toast.error("Link created, but its QR code could not be saved", {
          description: "Design it again from the QR codes page.",
        });
      }
    }

    // Copy straight away: it is what almost everyone does next. Clipboard
    // access can be refused (Safari is strict about writes after an await), so
    // the panel is only allowed to claim "copied" when the write resolved.
    let autoCopied = false;
    try {
      await navigator.clipboard.writeText(shortUrl);
      autoCopied = true;
    } catch { /* clipboard blocked. The Copy button is still there */ }

    setCreated({ id: newLink.id, shortUrl, slug, autoCopied });
    setCopied(autoCopied);
    toast.success(autoCopied ? 'Link created and copied' : 'Link created', { description: shortUrl });
    } catch (err) {
      toast.error('Something went wrong creating the link');
    } finally {
      setIsSubmitting(false);
    }
  };

  const resetForm = () => {
    setUrl(""); setAlias(""); setTitle(""); setTagsInput(""); setFolder("");
    setShowAdvanced(false); setEnableExpiry(false); setEnablePassword(false);
    setEnableGeoRedirect(false); setEnableDeviceRedirect(false); setEnableABTest(false);
    setEnableRotation(false); setEnableMalwareScan(true); setEnableBotFilter(true);
    setAndroidUrl(""); setIosUrl(""); setMacosUrl(""); setWindowsUrl(""); setLinuxUrl(""); setAbUrlA(""); setAbUrlB(""); setAbSplit(50);
    setGeoRules([]);
    setRotationUrls([]);
    setUtmSource(""); setUtmMedium(""); setUtmCampaign(""); setUtmContent(""); setUtmTerm("");
    setDescription(""); setOgImage(""); setOgVideo(""); setExpiredUrl(""); setComments("");
    setEnableProxy(false); setEnableRewrite(false); setEnablePublicStats(false); setEnableTrackConversion(false);
    setBulkUrls(""); setBulkResults([]); setShowBulkOptions(false);
    // The QR design resets with everything else: "Create another" inheriting the
    // last link's gradient would be a surprise. The provisional slug is regenerated
    // too, so the next link's preview is not a copy of the previous one's code.
    setQrStyles(DEFAULT_STYLES); setQrEditorOpen(false); setCreatedQR(null);
    setProvisionalSlug(Math.random().toString(36).slice(2, 8));
  };

  // What a close does depends on whether a link was created.
  //
  // After a success the form is cleared, because reopening the sheet and finding
  // the URL and alias of the link you just made is an invitation to create a
  // duplicate. A close mid-edit keeps what was typed: dismissing by mistake
  // should not throw the work away.
  //
  // Keyed on `open` rather than done in the close handlers so that every route
  // out of the sheet behaves identically: Done, Cancel, Esc, the overlay, the X,
  // and a store-driven close from the dashboard layout.
  useEffect(() => {
    if (open) return;
    if (created) resetForm();
    setCreated(null);
    setCopied(false);
    // resetForm is recreated every render and is only ever called here on close;
    // listing it would re-run this on every keystroke.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  // Honour the caller's tab on every open, not just on first mount: the same
  // mounted instance serves both "New link" and "Bulk paste".
  useEffect(() => {
    if (open) setMode(initialMode);
  }, [open, initialMode]);

  // Bulk URL shortening handler.
  // Uses the real /api/links/bulk-create endpoint (one batched call, proper
  // plan gating + created/failed summary) and applies the shared "apply to
  // all" options: folder, tags, domain, UTM, expiry, password, track
  // conversions, and the malware/bot safety toggles, to every URL.
  const handleBulkSubmit = async () => {
    // Lines without http(s):// are reported as failed rows rather than
    // vanishing.
    const { valid: urls, invalid } = splitBulkLines(bulkUrls);
    const invalidResults: BulkResult[] = invalid.map((u) => ({ url: u, error: "Must start with http:// or https://" }));

    if (urls.length === 0) {
      setBulkResults(invalidResults);
      toast.error("Enter at least one valid URL (starting with http:// or https://)");
      return;
    }
    if (urls.length > 50) {
      toast.error("Maximum 50 URLs at a time");
      return;
    }

    // The bulk date field is a plain date: expire at the end of that day, in
    // the user's time zone. new Date("yyyy-MM-dd") is UTC midnight, which
    // dropped "today" and shifted every other day.
    let expiresAt: string | undefined = undefined;
    if (enableExpiry) {
      const end = expiryDate ? endOfDay(parseISO(expiryDate)) : null;
      if (!end || Number.isNaN(end.getTime()) || end.getTime() <= Date.now()) {
        setShowBulkOptions(true);
        toast.error(expiryDate ? "Pick an expiry date that is today or later" : "Pick an expiry date, or turn expiry off");
        return;
      }
      expiresAt = end.toISOString();
    }

    setIsBulkSubmitting(true);
    setBulkResults([]);

    // Shared options applied to the whole batch.
    const parsedTags = tagsInput.split(",").map((t) => t.trim()).filter(Boolean);
    const utmQsParams = new URLSearchParams();
    if (utmSource) utmQsParams.set("utm_source", utmSource);
    if (utmMedium) utmQsParams.set("utm_medium", utmMedium);
    if (utmCampaign) utmQsParams.set("utm_campaign", utmCampaign);
    const utmQs = utmQsParams.toString();

    const shared: Record<string, unknown> = {
      workspaceId: workspaceId || undefined,
      folderId: folder && folder !== "unassigned" ? folder : undefined,
      domainId: domain !== "trims" ? domain : undefined,
      tags: parsedTags.length > 0 ? parsedTags : undefined,
      ...(expiresAt && { expiresAt }),
      ...(enablePassword && password && { password }),
      ...(enableTrackConversion && { trackConversion: true }),
      malwareScan: enableMalwareScan,
      botFilter: enableBotFilter,
      ...(utmSource && { utmSource }),
      ...(utmMedium && { utmMedium }),
      ...(utmCampaign && { utmCampaign }),
    };

    // Append shared UTM params to each destination URL so the redirect carries
    // them (mirrors single-link behaviour), then merge in the shared options.
    const items = urls.map((u) => {
      const finalUrl = utmQs ? `${u}${u.includes("?") ? "&" : "?"}${utmQs}` : u;
      return { url: finalUrl, ...shared };
    });

    try {
      const res = await fetch("/api/links/bulk-create", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
        body: JSON.stringify(items),
      });
      if (res.status === 403) {
        const data = await res.json().catch(() => ({}));
        if (data.code === "upgrade_required") {
          openUpgrade({ feature: "bulk_shortening", requiredPlan: data.requiredPlan || "pro" });
        } else {
          toast.error(data.error || "Bulk create is not available on your plan");
        }
        return;
      }
      const data = await res.json().catch(() => ({} as Record<string, unknown>));
      if (!res.ok && !Array.isArray((data as { results?: unknown[] }).results)) {
        // A request-level failure (bad input, rate limit, server error) has one
        // message for the whole batch; show it instead of "Failed" on every row.
        toast.error((data as { error?: string }).error || "Couldn't create the links. Try again.");
        return;
      }
      const rawResults = Array.isArray((data as { results?: unknown[] }).results)
        ? (data as { results: Array<{ success?: boolean; link?: { shortUrl?: string; shortCode?: string }; error?: string }> }).results
        : [];
      const results: BulkResult[] = urls.map((rawUrl, i) => {
        const r = rawResults[i];
        if (r && r.success && r.link) {
          return { url: rawUrl, shortUrl: r.link.shortUrl || (r.link.shortCode ? `https://trims.app/${r.link.shortCode}` : undefined) };
        }
        return { url: rawUrl, error: (r && r.error) || "Failed" };
      });
      setBulkResults([...results, ...invalidResults]);
      const successCount = typeof (data as { created?: number }).created === "number"
        ? (data as { created: number }).created
        : results.filter((r) => !!r.shortUrl).length;
      if (successCount > 0) {
        queryClient.invalidateQueries({ queryKey: ["links"] });
        toast.success(successCount + " link" + (successCount > 1 ? "s" : "") + " created");
      } else {
        toast.error("No links were created");
      }
      if (successCount === urls.length && invalid.length === 0) {
        setBulkUrls("");
      }
    } catch (_err) {
      toast.error("Network error creating links");
    } finally {
      setIsBulkSubmitting(false);
    }
  };

  const generateRandom = () => {
    const chars = "abcdefghijklmnopqrstuvwxyz0123456789";
    setAlias(Array.from({ length: 6 }, () => chars[Math.floor(Math.random() * chars.length)]).join(""));
  };

  const copyCreated = async () => {
    if (!created) return;
    try {
      await navigator.clipboard.writeText(created.shortUrl);
      setCopied(true);
      toast.success("Copied");
      setTimeout(() => setCopied(false), 2000);
    } catch {
      // Never claim a copy that did not happen: the URL is selectable text
      // right above the button, so manual copy is the fallback.
      toast.error("Couldn't access the clipboard: select the link above to copy it");
    }
  };

  const createAnother = () => {
    setCreated(null);
    setCopied(false);
    resetForm();
  };

  // Paste a URL, press Enter: the fastest path to a link. The form has no
  // <form> element, so the main text fields submit on Enter themselves.
  const submitOnEnter = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key !== "Enter" || e.nativeEvent.isComposing) return;
    e.preventDefault();
    if (!url || isSubmitting || aliasAvailable === false) return;
    void handleSubmit();
  };

  const bulkLineStats = useMemo(() => {
    const { valid, invalid } = splitBulkLines(bulkUrls);
    return { valid: valid.length, invalid: invalid.length };
  }, [bulkUrls]);

  // Shown next to the expiry field instead of only as a toast on submit.
  const expiryInPast = enableExpiry && !!expiryDate && new Date(expiryDate).getTime() <= Date.now();

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      {/* No trigger in controlled mode: the global instance mounted in the
          dashboard layout must not render a stray "New Link" button. */}
      {!isControlled && (
        <DialogTrigger asChild>
          {children ?? (
            <Button className="gap-1.5">
              <IconPlus className="h-4 w-4" /> New Link
            </Button>
          )}
        </DialogTrigger>
      )}
      {/* A centred dialog, and wide, for the same reason as the QR builder: the form is long, and a
          single tall column would never show the primary field and the Create button together. A
          side panel would also read as a change of place rather than a task.

          Height budget, measured against a short window: on roughly 970x560, 92vh is about 515px of
          dialog; minus 48px padding, a ~50px header and a ~64px footer, the body gets about 350px. */}
      <DialogContent className="w-[calc(100%-2rem)] sm:max-w-[940px] max-h-[92vh] overflow-y-auto scrollbar-thin bg-[var(--bg-base)] border-[var(--border-subtle)]">
        {/* Title and the Single/Bulk toggle share one row to save height. The description is
            sr-only, so the dialog keeps its accessible description without marketing copy in a form
            somebody has already decided to use. */}
        <DialogHeader className="pb-0 pr-8">
          <div className="flex items-center justify-between gap-3">
            <DialogTitle className="text-[15px] font-semibold tracking-tight">
              {created ? "Your link is ready" : "Create a link"}
            </DialogTitle>

            {/* Hidden on the success panel: switching mode there would be switching
                a form you can no longer see. */}
            {!created && !campaignId && (
              <div className="flex shrink-0 items-center gap-1 rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-overlay)] p-0.5" role="group" aria-label="Create mode">
                <button type="button" aria-pressed={mode === "single"} onClick={() => setMode("single")}
                  className={cn("h-6 rounded-[5px] px-2.5 text-[12px] font-medium transition-colors flex items-center gap-1.5",
                    mode === "single" ? "bg-[var(--bg-elevated)] text-[var(--text-100)] shadow-sm" : "text-[var(--text-300)] hover:text-[var(--text-200)]")}>
                  <IconLink className="h-3 w-3" /> Single
                </button>
                <button type="button" aria-pressed={mode === "bulk"} onClick={() => { if (!canBulk) { openUpgrade({ feature: "bulk_shortening", requiredPlan: "pro" }); return; } setMode("bulk"); }}
                  className={cn("h-6 rounded-[5px] px-2.5 text-[12px] font-medium transition-colors flex items-center gap-1.5",
                    mode === "bulk" ? "bg-[var(--bg-elevated)] text-[var(--text-100)] shadow-sm" : "text-[var(--text-300)] hover:text-[var(--text-200)]")}>
                  <IconLayoutList className="h-3 w-3" /> Bulk
                  {!canBulk && <ProBadge className="ml-0.5" />}
                </button>
              </div>
            )}
          </div>
          <DialogDescription className="sr-only">
            {created
              ? "Your new short link, ready to copy."
              : "Create a branded short link with analytics, routing and conversion tracking."}
          </DialogDescription>
        </DialogHeader>

        {/* Success panel.
            The short URL is the deliverable, so it gets the whole panel: large,
            monospace, selectable, with copy as the primary action. "Create
            another" resets the form in place rather than making the user reopen
            the sheet, which is the normal rhythm when you are shortening a batch
            of links by hand. */}
        {created && (
          /* Two columns: the URL and its actions on the left, the QR on the right. Side by side,
             the panel is half the height of a stacked layout and the code is big enough to be the
             second thing you look at. */
          <div className="mt-3 grid gap-4 md:grid-cols-[minmax(0,1fr)_200px]">
            <div className="min-w-0 space-y-3">
            {/* Tints come from --success-subtle and a literal rgba, not from
                `bg-[rgba(var(--success-rgb),0.06)]`. Tailwind cannot apply an alpha modifier
                to an arbitrary var() colour and drops the class outright: the
                built CSS has 251 alpha-modifier selectors and not one of them is
                a var() token, so that spelling would render no tint at all. */}
            <div className="rounded-[var(--r-md)] border border-[rgba(34,197,94,0.32)] bg-[var(--success-subtle)] p-3">
              <div className="flex items-center gap-2">
                <span className="flex h-4 w-4 items-center justify-center rounded-full bg-[rgba(34,197,94,0.18)]">
                  <IconCheck className="h-3 w-3 text-[var(--success)]" />
                </span>
                <span className="text-[12px] font-medium text-[var(--text-100)]">Link created</span>
                {created.autoCopied && (
                  <span className="ml-auto text-[11px] text-[var(--text-400)]">Copied to clipboard</span>
                )}
              </div>

              <div className="mt-2 flex items-center gap-2 rounded-[var(--r-md)] border border-[var(--border-default)] bg-[var(--bg-elevated)] px-3 py-2">
                <span className="flex-1 select-all break-all font-mono text-[13px] text-[var(--text-100)]">
                  {created.shortUrl}
                </span>
                <button
                  type="button"
                  onClick={copyCreated}
                  title="Copy short link"
                  aria-label="Copy short link"
                  className="shrink-0 rounded p-1 text-[var(--text-300)] transition-colors hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)]"
                >
                  {copied ? <IconCheck className="h-4 w-4 text-[var(--success)]" /> : <IconCopy className="h-4 w-4" />}
                </button>
              </div>

              <div className="mt-2 flex flex-wrap items-center gap-2">
                <Button
                  onClick={copyCreated}
                  className="h-7 gap-1.5 bg-[var(--brand)] text-[12px] font-medium text-[var(--brand-ink)] hover:bg-[var(--brand-hover)]"
                >
                  {copied ? <IconCheck className="h-3.5 w-3.5" /> : <IconCopy className="h-3.5 w-3.5" />}
                  {copied ? "Copied" : "Copy link"}
                </Button>
                <Button asChild variant="outline" className="h-7 gap-1.5 border-[var(--border-default)] text-[12px]">
                  <a href={created.shortUrl} target="_blank" rel="noopener noreferrer">
                    <IconExternalLink className="h-3.5 w-3.5" /> Open
                  </a>
                </Button>
              </div>
            </div>

            <p className="text-[12px] text-[var(--text-400)]">
              Saved to your Links, where you can edit it, customize this code, or watch its clicks.
            </p>
            </div>

            {/* QR code, in a box.
                Placed here and not in the form above on purpose: until the link is
                created the alias may still be blank and generated server-side, so a
                code rendered next to the form would encode a URL that does not
                resolve. A QR that scans to a dead page is not a preview.
                It encodes the /q/ form of the link so scans are counted apart from
                clicks. */}
            {/* Carries the design forward from the form. Without passing it, someone
                who picked a gradient and a logo would watch it revert to a plain black
                code the instant the link was created. */}
            {/* record when the QR was written, so the pencil edits it in place.
                styles as the fallback for the case where the save failed: the design
                is still what the user chose, and it should not silently revert to
                plain black on top of the error they were already shown.
                144px: the code is the second deliverable on this panel, and at 76 in a
                full-width box it read as a placeholder for a QR rather than a QR. */}
            <QRBox shortUrl={created.shortUrl} record={createdQR} styles={qrStyles} size={144} />

            {/* Footer spans both columns. */}
            <DialogFooter className="gap-2 border-t border-[var(--border-subtle)] pt-3 md:col-span-2">
              <Button
                variant="outline"
                size="sm"
                onClick={createAnother}
                className="h-8 gap-1.5 border-[var(--border-default)] text-[var(--text-300)] hover:text-[var(--text-100)]"
              >
                <IconPlus className="h-4 w-4" /> Create another
              </Button>
              <Button size="sm" onClick={() => setOpen(false)} className="h-8 font-medium">Done</Button>
            </DialogFooter>
          </div>
        )}

        {mode === "bulk" && !created && (
          <div className="mt-5 space-y-4">
            <div className="space-y-2">
              <Label htmlFor="bulk-urls">Paste URLs <span className="text-muted-foreground">(one per line, max 50)</span></Label>
              <Textarea
                id="bulk-urls"
                placeholder={"https://example.com/page-1\nhttps://example.com/page-2\nhttps://example.com/page-3"}
                value={bulkUrls}
                onChange={(e) => setBulkUrls(e.target.value)}
                rows={8}
                autoFocus
                className="font-mono text-[12px] resize-none"
              />
              <p className="text-[12px] text-muted-foreground" aria-live="polite">
                {bulkLineStats.valid} URL{bulkLineStats.valid !== 1 ? "s" : ""} detected
                {bulkLineStats.invalid > 0 && (
                  <span className="text-[var(--danger)]">
                    {" "}· {bulkLineStats.invalid} line{bulkLineStats.invalid !== 1 ? "s" : ""} will be skipped (must start with http:// or https://)
                  </span>
                )}
              </p>
            </div>

            {/* Apply-to-all shared options */}
            <div className="rounded-lg border border-[var(--border-subtle)]">
              <button
                type="button"
                onClick={() => setShowBulkOptions((v) => !v)}
                aria-expanded={showBulkOptions}
                className="flex w-full items-center justify-between px-3 py-2.5 text-left"
              >
                <span className="flex items-center gap-2 text-[12px] font-medium text-[var(--text-200)]">
                  <IconWand className="h-3.5 w-3.5 text-[var(--brand)]" /> Apply to all
                  <span className="text-[12px] font-normal text-[var(--text-400)]">(folder, tags, domain, UTM, expiry, safety)</span>
                </span>
                <IconChevronDown className={cn("h-4 w-4 text-[var(--text-400)] transition-transform", showBulkOptions && "rotate-180")} />
              </button>
              {showBulkOptions && (
                <div className="space-y-3 border-t border-[var(--border-subtle)] p-3">
                  <div className="grid grid-cols-2 gap-3">
                    <div className="space-y-1.5">
                      <Label className="text-[12px] text-[var(--text-300)]">Folder</Label>
                      <Select value={folder || "unassigned"} onValueChange={setFolder}>
                        <SelectTrigger className="h-8 text-[12px] bg-[var(--bg-elevated)] border-[var(--border-subtle)]"><SelectValue placeholder="No folder" /></SelectTrigger>
                        <SelectContent>
                          <SelectItem value="unassigned">No folder</SelectItem>
                          {folders.map((f) => (<SelectItem key={f.id} value={f.id}>{f.name}</SelectItem>))}
                        </SelectContent>
                      </Select>
                    </div>
                    <div className="space-y-1.5">
                      <Label className="text-[12px] text-[var(--text-300)]">Domain</Label>
                      <Select value={domain} onValueChange={setDomain}>
                        <SelectTrigger className="h-8 text-[12px] bg-[var(--bg-elevated)] border-[var(--border-subtle)]"><SelectValue /></SelectTrigger>
                        <SelectContent>
                          <SelectItem value="trims">trims.app</SelectItem>
                          {domains.filter((d) => d.verified).map((d) => (<SelectItem key={d.id} value={d.id}>{d.domain}</SelectItem>))}
                        </SelectContent>
                      </Select>
                    </div>
                  </div>
                  <div className="space-y-1.5">
                    <Label className="text-[12px] text-[var(--text-300)]">Tags <span className="text-[var(--text-400)]">(comma-separated)</span></Label>
                    <Input value={tagsInput} onChange={(e) => setTagsInput(e.target.value)} placeholder="launch, paid, q2" className="h-8 text-[12px] bg-[var(--bg-elevated)] border-[var(--border-subtle)]" />
                  </div>
                  <div className="grid grid-cols-1 gap-2 min-[400px]:grid-cols-3">
                    <Input value={utmSource} onChange={(e) => setUtmSource(e.target.value)} placeholder="utm source" aria-label="UTM source" className="h-8 text-[12px] bg-[var(--bg-elevated)] border-[var(--border-subtle)]" />
                    <Input value={utmMedium} onChange={(e) => setUtmMedium(e.target.value)} placeholder="utm medium" aria-label="UTM medium" className="h-8 text-[12px] bg-[var(--bg-elevated)] border-[var(--border-subtle)]" />
                    <Input value={utmCampaign} onChange={(e) => setUtmCampaign(e.target.value)} placeholder="utm campaign" aria-label="UTM campaign" className="h-8 text-[12px] bg-[var(--bg-elevated)] border-[var(--border-subtle)]" />
                  </div>
                  <div className="flex items-center justify-between rounded-md border border-[var(--border-subtle)] px-3 py-2">
                    <span className="text-[12px] text-[var(--text-200)]">Expire after</span>
                    <div className="flex items-center gap-2">
                      {enableExpiry && (
                        <Input type="date" value={expiryDate} onChange={(e) => setExpiryDate(e.target.value)}
                          min={format(new Date(), "yyyy-MM-dd")} aria-label="Expiry date"
                          className="h-7 w-[140px] text-[12px] bg-[var(--bg-elevated)] border-[var(--border-subtle)]" />
                      )}
                      <Switch checked={enableExpiry} onCheckedChange={setEnableExpiry} aria-label="Expire after a date" />
                    </div>
                  </div>
                  <div className="flex items-center justify-between rounded-md border border-[var(--border-subtle)] px-3 py-2">
                    <span className="text-[12px] text-[var(--text-200)] flex items-center gap-2">Password protect {!canPassword && <ProBadge />}</span>
                    <div className="flex items-center gap-2">
                      {enablePassword && (
                        <Input type="text" value={password} onChange={(e) => setPassword(e.target.value)} placeholder="password" className="h-7 w-[140px] text-[12px] bg-[var(--bg-elevated)] border-[var(--border-subtle)]" />
                      )}
                      <Switch checked={enablePassword} onCheckedChange={(v) => { if (!canPassword) { openUpgrade({ feature: "password_protection", requiredPlan: "pro" }); return; } setEnablePassword(v); }} />
                    </div>
                  </div>
                  <div className="flex items-center justify-between rounded-md border border-[var(--border-subtle)] px-3 py-2">
                    <span className="text-[12px] text-[var(--text-200)] flex items-center gap-2">
                      Track conversions
                      <span className="rounded-full border border-[var(--border-subtle)] px-1.5 py-px text-[10px] font-semibold text-[var(--text-300)]">Upcoming</span>
                    </span>
                    <Switch checked={false} disabled />
                  </div>
                  <div className="flex items-center justify-between rounded-md border border-[var(--border-subtle)] px-3 py-2">
                    <span className="text-[12px] text-[var(--text-200)]">Malware scan</span>
                    <Switch checked={enableMalwareScan} onCheckedChange={setEnableMalwareScan} />
                  </div>
                  <div className="flex items-center justify-between rounded-md border border-[var(--border-subtle)] px-3 py-2">
                    <span className="text-[12px] text-[var(--text-200)]">Bot filtering</span>
                    <Switch checked={enableBotFilter} onCheckedChange={setEnableBotFilter} />
                  </div>
                </div>
              )}
            </div>

            {bulkResults.length > 0 && (
              <div className="space-y-1.5 max-h-[200px] overflow-y-auto rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-overlay)] p-2">
                {bulkResults.map((r, i) => (
                  <div key={i} className="flex items-center gap-2 text-[12px] font-mono py-1 px-1.5 rounded">
                    {r.shortUrl ? (
                      <>
                        <IconCheck className="h-3 w-3 text-[var(--success)] shrink-0" />
                        <span className="text-[var(--text-200)] truncate flex-1">{r.shortUrl}</span>
                        <button
                          type="button"
                          onClick={async () => {
                            try {
                              await navigator.clipboard.writeText(r.shortUrl || "");
                              toast.success("Copied");
                            } catch {
                              toast.error("Couldn't access the clipboard. Select the link to copy it.");
                            }
                          }}
                          aria-label={`Copy ${r.shortUrl}`}
                          className="text-[var(--text-300)] hover:text-[var(--text-100)] shrink-0">
                          <IconCopy className="h-3 w-3" />
                        </button>
                      </>
                    ) : (
                      <>
                        <IconX className="h-3 w-3 text-[var(--danger)] shrink-0" />
                        <span className="text-[var(--text-400)] truncate flex-1">{r.url}</span>
                        <span className="text-[var(--danger)] text-[11px] shrink-0">{r.error}</span>
                      </>
                    )}
                  </div>
                ))}
              </div>
            )}

            <DialogFooter className="gap-2 pt-2">
              <Button variant="outline" onClick={() => setOpen(false)}>Cancel</Button>
              <Button
                className="bg-[var(--brand)] hover:bg-[var(--brand-hover)] text-[var(--brand-ink)] font-medium gap-1.5"
                onClick={handleBulkSubmit}
                disabled={isBulkSubmitting || bulkUrls.trim().length === 0}
              >
                {isBulkSubmitting ? <IconLoader2 className="h-4 w-4 animate-spin" /> : <IconPlus className="h-4 w-4" />}
                Shorten URLs
              </Button>
            </DialogFooter>
          </div>
        )}

        {mode === "single" && !created && (
        <div className="mt-3">
          {/* Two columns on desktop, one stacked column on mobile. Left is the link itself: where
              it goes, what it is called, and the campaign tagging that belongs to the URL. Right is
              filing and labelling. Split this way rather than down the middle because the
              destination and the short link need the width for long URLs, while a folder select and
              a title do not. The default state fits in about 300px of height, which suits a short
              window. */}
          <div className="grid gap-x-5 gap-y-3 md:grid-cols-[minmax(0,1fr)_280px]">
          {/* Left: the link */}
          <div className="min-w-0 space-y-3">
          {/* Destination URL: hero input */}
          <div className="space-y-1.5">
            <Label htmlFor="new-link-url" className="text-[12px] font-medium uppercase tracking-[0.05em] text-[var(--text-300)]">Destination URL</Label>
            <div className="relative">
              <IconLink className="absolute left-3 top-2 h-4 w-4 text-[var(--text-400)]" aria-hidden />
              <Input
                id="new-link-url"
                type="url"
                inputMode="url"
                className="pl-9 pr-9 h-9 text-[13px] bg-[var(--bg-elevated)] border-[var(--border-default)] focus:border-[var(--brand)] focus:ring-1 focus:ring-[rgba(var(--brand-rgb),0.2)]"
                placeholder="https://yourdomain.com/campaign"
                value={url}
                onChange={e => setUrl(e.target.value)}
                onKeyDown={submitOnEnter}
                autoFocus
              />
              {url && (
                <a href={safeHref(url)} target="_blank" rel="noopener noreferrer"
                  aria-label="Open destination in a new tab"
                  className="absolute right-3 top-2 text-[var(--text-400)] hover:text-[var(--text-100)] transition-colors">
                  <IconExternalLink className="h-4 w-4" />
                </a>
              )}
            </div>
          </div>

          {/* Short link: domain + alias in one visual row */}
          <div className="space-y-1.5">
            <Label className="flex items-center gap-2 text-[12px] font-medium uppercase tracking-[0.05em] text-[var(--text-300)]">
              Short link
              {!canCustomAlias && <ProBadge className="normal-case tracking-normal" />}
            </Label>
            <div className="flex items-center gap-0 rounded-[var(--r-md)] border border-[var(--border-default)] bg-[var(--bg-elevated)] overflow-hidden focus-within:border-[var(--brand)] focus-within:ring-1 focus-within:ring-[rgba(var(--brand-rgb),0.2)] transition-all">
              <Select value={domain} onValueChange={setDomain}>
                <SelectTrigger className="h-9 w-auto min-w-[110px] border-0 border-r border-[var(--border-subtle)] rounded-none bg-transparent text-[12px] font-mono focus:ring-0">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="trims">trims.app</SelectItem>
                  {domains.filter((d) => d.verified).map(function(d) { return (
                    <SelectItem key={d.id} value={d.id}>{d.domain}</SelectItem>
                  ); })}
                </SelectContent>
              </Select>
              <span className="px-1.5 text-[var(--text-400)] text-[13px]" aria-hidden>/</span>
              <input
                className="flex-1 min-w-0 h-9 bg-transparent text-[13px] font-mono text-[var(--text-100)] placeholder:text-[var(--text-400)] outline-none pr-14"
                placeholder={canCustomAlias ? "spring-sale" : "Random code (Pro for custom)"}
                aria-label="Custom alias"
                aria-invalid={aliasAvailable === false}
                aria-describedby={aliasAvailable === false ? "new-link-alias-status" : undefined}
                value={alias}
                readOnly={!canCustomAlias}
                onChange={e => setAlias(e.target.value)}
                onKeyDown={submitOnEnter}
                onFocus={() => { if (!canCustomAlias) openUpgrade({ feature: "custom_alias", requiredPlan: "pro" }); }}
              />
              <div className="flex items-center gap-1 pr-2">
                {checking && <IconLoader2 className="h-3.5 w-3.5 animate-spin text-[var(--text-400)]" aria-hidden />}
                {!checking && aliasAvailable === true && <IconCheck className="h-4 w-4 text-[var(--success)]" aria-hidden />}
                {!checking && aliasAvailable === false && <IconAlertTriangle className="h-4 w-4 text-[var(--danger)]" aria-hidden />}
                {/* A random alias is still a custom alias to the server, which
                    rejects it on free plans. The alias field is read-only for
                    them, so a shuffled code could not even be cleared and every
                    create failed until a page reload. */}
                <button
                  type="button"
                  onClick={canCustomAlias ? generateRandom : () => openUpgrade({ feature: "custom_alias", requiredPlan: "pro" })}
                  className="p-1 rounded hover:bg-[var(--bg-overlay)] text-[var(--text-400)] hover:text-[var(--text-100)] transition-colors"
                  title="Generate random alias"
                  aria-label="Generate random alias"
                >
                  <IconArrowsShuffle className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>
            {!checking && aliasAvailable === false && (
              <p id="new-link-alias-status" role="status" className="text-[12px] text-[var(--danger)]">
                That alias is already taken. Try another one.
              </p>
            )}
          </div>

          {/* UTM Builder.
              Lives in the wide column and runs three across instead of two, which
              turns three rows of inputs into two. The preview is a single truncated
              line rather than a wrapping block: a tagged campaign URL is long enough
              to wrap to three lines, and it grew the dialog every time somebody typed
              a source. The full value is on the element's title. */}
          {/* No card border or background. The chrome cost ~20px of padding and a
              rounded box around five inputs that are already visually grouped by
              sitting in a grid under their own label. */}
          <div className="space-y-1.5">
            <Label className="text-[12px] font-medium uppercase tracking-[0.05em] text-[var(--text-300)]">UTM Parameters</Label>
            <div className="grid gap-2 sm:grid-cols-3">
              <Input placeholder="Source" aria-label="UTM source" value={utmSource} onChange={e => setUtmSource(e.target.value)} className="text-[12px] h-8 bg-[var(--bg-elevated)] border-[var(--border-subtle)]" />
              <Input placeholder="Medium" aria-label="UTM medium" value={utmMedium} onChange={e => setUtmMedium(e.target.value)} className="text-[12px] h-8 bg-[var(--bg-elevated)] border-[var(--border-subtle)]" />
              <Input placeholder="Campaign" aria-label="UTM campaign" value={utmCampaign} onChange={e => setUtmCampaign(e.target.value)} className="text-[12px] h-8 bg-[var(--bg-elevated)] border-[var(--border-subtle)]" />
              <Input placeholder="Content" aria-label="UTM content" value={utmContent} onChange={e => setUtmContent(e.target.value)} className="text-[12px] h-8 bg-[var(--bg-elevated)] border-[var(--border-subtle)]" />
              <Input placeholder="Term" aria-label="UTM term" value={utmTerm} onChange={e => setUtmTerm(e.target.value)} className="text-[12px] h-8 bg-[var(--bg-elevated)] border-[var(--border-subtle)] sm:col-span-2" />
            </div>
            {utmPreview && (
              <p title={utmPreview}
                className="truncate px-0.5 text-[11px] font-mono text-[var(--text-400)]">
                {utmPreview}
              </p>
            )}
          </div>
          </div>

          {/* Right: filing and labelling. A single column inside a 280px track, because two fields
              side by side would be narrower than the text they hold. */}
          <div className="space-y-2.5">
            <div className="space-y-1.5">
              <Label htmlFor="new-link-title" className="text-[12px] font-medium uppercase tracking-[0.05em] text-[var(--text-300)]">Title <span className="normal-case text-[var(--text-400)]">(optional)</span></Label>
              <Input id="new-link-title" placeholder="Spring Sale CTA" value={title} onChange={e => setTitle(e.target.value)} onKeyDown={submitOnEnter} className="h-9 text-[12px] bg-[var(--bg-elevated)] border-[var(--border-default)]" />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="new-link-folder" className="text-[12px] font-medium uppercase tracking-[0.05em] text-[var(--text-300)]">Folder</Label>
              <Select value={folder} onValueChange={setFolder}>
                <SelectTrigger id="new-link-folder" className="h-9 text-[12px] bg-[var(--bg-elevated)] border-[var(--border-default)]"><SelectValue placeholder="No folder" /></SelectTrigger>
                <SelectContent>
                  <SelectItem value="unassigned">No folder</SelectItem>
                  {folders.map(function(f) { return (
                    <SelectItem key={f.id} value={f.id}>{f.name}</SelectItem>
                  ); })}
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="new-link-tags" className="text-[12px] font-medium uppercase tracking-[0.05em] text-[var(--text-300)]">Tags <span className="normal-case text-[var(--text-400)]">(comma-separated)</span></Label>
              <div className="relative">
                <IconTags className="absolute left-3 top-2 h-3.5 w-3.5 text-[var(--text-400)]" aria-hidden />
                <Input id="new-link-tags" className="pl-8 h-9 text-[12px] bg-[var(--bg-elevated)] border-[var(--border-default)]" placeholder="launch, paid, q2"
                  value={tagsInput} onChange={e => setTagsInput(e.target.value)} onKeyDown={submitOnEnter} />
              </div>
            </div>

            {/* The link's QR code. Not a decoration of the form: what is designed
                here is what gets saved against the link on create. */}
            <div className="space-y-1.5">
              <div className="flex items-center justify-between">
                <Label className="text-[12px] font-medium uppercase tracking-[0.05em] text-[var(--text-300)]">QR Code</Label>
                {canQR && (
                  <button type="button" onClick={() => setQrEditorOpen(true)}
                    title="Design QR code" aria-label="Design QR code"
                    className="flex h-6 w-6 items-center justify-center rounded-[var(--r-sm)] border border-[var(--border-subtle)] bg-[var(--bg-base)] text-[var(--text-300)] transition-colors hover:border-[var(--border-default)] hover:text-[var(--text-100)]">
                    <IconPencil size={12} stroke={1.6} />
                  </button>
                )}
              </div>

              {/* Rendered locally, and encoding the /q/ scan path so the code saved
                  with the link is attributed as a scan rather than a click.

                  This replaces a card at the bottom of the form that fetched the QR
                  from api.qrserver.com: a third party. Every short link the user
                  typed was sent off-site to draw a 64px image, for a code this app
                  renders itself, offline, with the real styling. It also drew on
                  bg-[var(--brand)], near-black in light mode, so a white QR appeared
                  to have a heavy frame.

                  Gated on an alias being typed, matching fullPreview: with no alias
                  the slug is generated server-side, and a code drawn here would encode
                  a URL that never existed. */}
              <div className="flex items-center gap-2.5 rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-2">
                <div className="shrink-0 rounded-[var(--r-sm)] p-1" style={{ backgroundColor: qrStyles.bgColor }}>
                  <StyledQR value={qrPreviewUrl} size={56} styles={qrStyles} renderAs="svg" />
                </div>
                <div className="min-w-0 flex-1">
                  <p className="truncate font-mono text-[12px] text-[var(--text-100)]">
                    {fullPreview || `${domainLabel}/...`}
                  </p>
                  {/* Says which of the two states this is, rather than implying the
                      drawn code is final when the slug has not been chosen yet. */}
                  <p className="mt-0.5 text-[11px] text-[var(--text-400)]">
                    {fullPreview ? "Saved with this link" : "Design preview, code finalised on create"}
                  </p>
                </div>
              </div>

              {/* The designer, opened by the pencil: the real QR designer with everything that does
                  not apply removed (no target picker, no name, no download, since the link does not
                  exist yet). It hands the design back rather than saving a record of its own, so the
                  link still ends up with exactly one QR.

                  Rendered as a sibling of the box rather than a child, so it is not inside a
                  container that scrolls. */}
              <QRBuilder
                attached
                open={qrEditorOpen}
                onOpenChange={setQrEditorOpen}
                initialUrl={qrPreviewUrl}
                initialStyles={qrStyles}
                onApply={setQrStyles}
              />
            </div>
          </div>
          </div>

          {/* Advanced toggle: full width, below both columns */}
          <div className="mt-3 border-t border-[var(--border-subtle)] pt-2">
          <button type="button" onClick={() => setShowAdvanced(!showAdvanced)} aria-expanded={showAdvanced}
            className="flex items-center gap-2 text-[12px] font-medium text-[var(--text-300)] hover:text-[var(--text-100)] transition-colors w-full py-1">
            <IconChevronDown className={cn("h-3.5 w-3.5 transition-transform duration-200", showAdvanced && "rotate-180")} aria-hidden />
            Advanced options
            {(() => {
              // Counts every option that is switched on, so a collapsed section
              // never hides an active setting.
              const n = [enableExpiry, enablePassword, enableGeoRedirect, enableDeviceRedirect, enableABTest, enableRotation, enableProxy, enableRewrite, enablePublicStats, enableTrackConversion].filter(Boolean).length;
              return n > 0 ? (
                <span className="ml-auto inline-flex h-4 min-w-4 items-center justify-center rounded-full bg-[rgba(var(--brand-rgb),0.15)] px-1 text-[11px] font-semibold text-[var(--brand)]">
                  {n}<span className="sr-only"> {n === 1 ? "option" : "options"} on</span>
                </span>
              ) : null;
            })()}
          </button>

          <AnimatePresence>
            {showAdvanced && (
              <motion.div initial={{ height: 0, opacity: 0 }} animate={{ height: "auto", opacity: 1 }}
                exit={{ height: 0, opacity: 0 }} className="overflow-hidden space-y-3">

                {/* Expiration */}
                <div className="flex items-center justify-between rounded-lg border p-3">
                  <div className="flex items-center gap-3">
                    <div className="flex h-8 w-8 items-center justify-center rounded-md bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                      <IconCalendar className="h-4 w-4" />
                    </div>
                    <div><p className="text-sm font-medium flex items-center gap-2">Expiration {!canExpiry && <ProBadge />}</p><p className="text-xs text-muted-foreground">Set an expiry date</p></div>
                  </div>
                  <Switch checked={enableExpiry} onCheckedChange={(v) => { if (!canExpiry) { openUpgrade({ feature: "link_expiration", requiredPlan: "pro" }); return; } setEnableExpiry(v); }} />
                </div>
                {enableExpiry && (
                  <div className="space-y-1">
                    <Input type="datetime-local" value={expiryDate} onChange={e => setExpiryDate(e.target.value)}
                      min={format(new Date(), "yyyy-MM-dd'T'HH:mm")}
                      aria-label="Expiry date and time"
                      aria-invalid={expiryInPast}
                      aria-describedby="new-link-expiry-hint"
                      className="text-sm" />
                    <p id="new-link-expiry-hint" className={cn("text-[12px]", expiryInPast ? "text-[var(--danger)]" : "text-muted-foreground")}>
                      {expiryInPast
                        ? "This time has already passed. Pick a time in the future."
                        : "The link stops working at this time, in your time zone."}
                    </p>
                  </div>
                )}

                {/* Password */}
                <div className="flex items-center justify-between rounded-lg border p-3">
                  <div className="flex items-center gap-3">
                    <div className="flex h-8 w-8 items-center justify-center rounded-md bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                      <IconLock className="h-4 w-4" />
                    </div>
                    <div><p className="text-sm font-medium flex items-center gap-2">Password protection {!canPassword && <ProBadge />}</p><p className="text-xs text-muted-foreground">Require password to access</p></div>
                  </div>
                  <Switch checked={enablePassword} onCheckedChange={(v) => { if (!canPassword) { openUpgrade({ feature: "password_protection", requiredPlan: "pro" }); return; } setEnablePassword(v); }} />
                </div>
                {enablePassword && (
                  /* This is a link access code, not a credential for this site. A bare
                     type="password" makes the browser offer the user's own saved logins here, and
                     one wrong click would put an account password into a code that is handed out
                     with a public link.

                     Three things suppress it: autoComplete="off", a name with no password-like
                     token for heuristic matchers to latch onto, and the opt-out attributes
                     1Password and LastPass respect. */
                  <Input
                    type="password"
                    name="link-access-code"
                    autoComplete="off"
                    data-1p-ignore
                    data-lpignore="true"
                    data-form-type="other"
                    placeholder="Set an access code"
                    value={password}
                    onChange={e => setPassword(e.target.value)}
                    className="text-sm"
                  />
                )}

                {/* Geo Redirect */}
                <div className="flex items-center justify-between rounded-lg border p-3">
                  <div className="flex items-center gap-3">
                    <div className="flex h-8 w-8 items-center justify-center rounded-md bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                      <IconMapPin className="h-4 w-4" />
                    </div>
                    <div><p className="text-sm font-medium flex items-center gap-2">Geo redirects {!canGeo && <ProBadge />}</p><p className="text-xs text-muted-foreground">Route by country</p></div>
                  </div>
                  <Switch checked={enableGeoRedirect} onCheckedChange={(v) => { if (!canGeo) { openUpgrade({ feature: "geo_routing", requiredPlan: "pro" }); return; } setEnableGeoRedirect(v); }} />
                </div>
                {enableGeoRedirect && (
                  <div className="space-y-2 pl-3">
                    {geoRules.map((rule, i) => (
                      <div key={i} className="flex items-center gap-2">
                        <Select
                          value={rule.countryCode}
                          onValueChange={(val) => {
                            const next = [...geoRules];
                            next[i] = { ...next[i], countryCode: val };
                            setGeoRules(next);
                          }}
                        >
                          <SelectTrigger className="text-[12px] h-8 w-[160px] bg-[var(--bg-elevated)] border-[var(--border-subtle)]">
                            <SelectValue placeholder="Select country" />
                          </SelectTrigger>
                          <SelectContent className="max-h-[200px]">
                            {GEO_COUNTRIES.map(c => (
                              <SelectItem key={c.code} value={c.code} className="text-[12px]">{c.name}</SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                        <Input
                          placeholder="https://example.com/us"
                          value={rule.destinationUrl}
                          onChange={e => {
                            const next = [...geoRules];
                            next[i] = { ...next[i], destinationUrl: e.target.value };
                            setGeoRules(next);
                          }}
                          className="text-sm h-8 flex-1 bg-[var(--bg-elevated)] border-[var(--border-subtle)]"
                        />
                        <button
                          type="button"
                          onClick={() => setGeoRules(geoRules.filter((_, j) => j !== i))}
                          aria-label="Remove country rule"
                          className="p-1 rounded hover:bg-secondary text-muted-foreground shrink-0"
                        >
                          <IconX className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    ))}
                    <button
                      type="button"
                      onClick={() => setGeoRules([...geoRules, { countryCode: "", destinationUrl: "" }])}
                      className="text-xs text-primary hover:underline"
                    >
                      + Add country rule
                    </button>
                  </div>
                )}

                {/* Device Redirect */}
                <div className="flex items-center justify-between rounded-lg border p-3">
                  <div className="flex items-center gap-3">
                    <div className="flex h-8 w-8 items-center justify-center rounded-md bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                      <IconDeviceMobile className="h-4 w-4" />
                    </div>
                    <div><p className="text-sm font-medium flex items-center gap-2">Device redirects {!canDevice && <ProBadge />}</p><p className="text-xs text-muted-foreground">Mobile / Desktop routing</p></div>
                  </div>
                  <Switch checked={enableDeviceRedirect} onCheckedChange={(v) => { if (!canDevice) { openUpgrade({ feature: "device_targeting", requiredPlan: "pro" }); return; } setEnableDeviceRedirect(v); }} />
                </div>
                {enableDeviceRedirect && (
                  <DeviceRedirectFields
                    destination={url}
                    rows={[
                      { label: "Android", icon: IconDeviceMobile, placeholder: "https://play.google.com/store/apps/…", value: androidUrl, set: setAndroidUrl },
                      { label: "iPhone & iPad", icon: IconDeviceMobile, placeholder: "https://apps.apple.com/app/…", value: iosUrl, set: setIosUrl },
                      { label: "macOS", icon: IconDeviceDesktop, placeholder: "Leave empty to use the destination", value: macosUrl, set: setMacosUrl },
                      { label: "Windows", icon: IconDeviceDesktop, placeholder: "Leave empty to use the destination", value: windowsUrl, set: setWindowsUrl },
                      { label: "Linux", icon: IconDeviceDesktop, placeholder: "Leave empty to use the destination", value: linuxUrl, set: setLinuxUrl },
                    ]}
                  />
                )}

                {/* A/B Test */}
                <div className="flex items-center justify-between rounded-lg border p-3">
                  <div className="flex items-center gap-3">
                    <div className="flex h-8 w-8 items-center justify-center rounded-md bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                      <IconFlask className="h-4 w-4" />
                    </div>
                    <div><p className="text-sm font-medium flex items-center gap-2">A/B testing {!canABTest && <ProBadge />}</p><p className="text-xs text-muted-foreground">Split traffic between URLs</p></div>
                  </div>
                  <Switch checked={enableABTest} onCheckedChange={(v) => { if (!canABTest) { openUpgrade({ feature: "ab_testing", requiredPlan: "pro" }); return; } setEnableABTest(v); }} />
                </div>
                {enableABTest && (
                  <div className="space-y-2 pl-3">
                    <Input placeholder="URL A" aria-label="A/B test URL A" value={abUrlA} onChange={e => setAbUrlA(e.target.value)} className="text-sm h-8" />
                    <Input placeholder="URL B" aria-label="A/B test URL B" value={abUrlB} onChange={e => setAbUrlB(e.target.value)} className="text-sm h-8" />
                    <div className="flex items-center gap-3">
                      <span className="text-xs text-muted-foreground w-6">{abSplit}%</span>
                      <input type="range" min={10} max={90} value={abSplit} onChange={e => setAbSplit(Number(e.target.value))}
                        aria-label="Share of traffic sent to URL A"
                        aria-valuetext={`${abSplit}% to URL A, ${100 - abSplit}% to URL B`}
                        className="flex-1 accent-teal h-1" />
                      <span className="text-xs text-muted-foreground w-6">{100 - abSplit}%</span>
                    </div>
                  </div>
                )}

                {/* Link rotation */}
                <div className="flex items-center justify-between rounded-lg border border-[var(--border-subtle)] p-3">
                  <div className="flex items-center gap-3">
                    <div className="flex h-8 w-8 items-center justify-center rounded-md bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                      <IconRefresh className="h-4 w-4" />
                    </div>
                    <div><p className="text-sm font-medium flex items-center gap-2">Link rotation {!canABTest && <ProBadge />}</p><p className="text-xs text-muted-foreground">Round-robin between multiple URLs</p></div>
                  </div>
                  <Switch checked={enableRotation} onCheckedChange={(v) => { if (!canABTest) { openUpgrade({ feature: "ab_testing", requiredPlan: "pro" }); return; } setEnableRotation(v); }} />
                </div>
                {enableRotation && (
                  <div className="space-y-2 pl-3">
                    <p className="text-[11px] text-muted-foreground">Add URLs to rotate between. Traffic will be distributed evenly.</p>
                    {rotationUrls.map((rUrl, i) => (
                      <div key={i} className="flex items-center gap-2">
                        <Input
                          placeholder={`URL ${i + 1}`}
                          value={rUrl}
                          onChange={e => {
                            const next = [...rotationUrls];
                            next[i] = e.target.value;
                            setRotationUrls(next);
                          }}
                          className="text-sm h-8 flex-1 bg-[var(--bg-elevated)] border-[var(--border-subtle)]"
                        />
                        <button
                          type="button"
                          onClick={() => setRotationUrls(rotationUrls.filter((_, j) => j !== i))}
                          aria-label={`Remove rotation URL ${i + 1}`}
                          className="p-1 rounded hover:bg-secondary text-muted-foreground shrink-0"
                        >
                          <IconX className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    ))}
                    <button
                      type="button"
                      onClick={() => setRotationUrls([...rotationUrls, ""])}
                      className="text-xs text-primary hover:underline"
                    >
                      + Add rotation URL
                    </button>
                  </div>
                )}

                {/* OG / Social preview */}
                <div className="space-y-2">
                  <Label className="text-[11px] font-semibold uppercase tracking-[0.08em] text-[var(--text-300)]">Social & SEO</Label>
                  <div className="space-y-2 pl-1">
                    <div className="space-y-1">
                      <Label className="text-xs">OG Description</Label>
                      <Input placeholder="Custom social preview description" value={description} onChange={e => setDescription(e.target.value)} className="text-sm h-8 bg-[var(--bg-elevated)] border-[var(--border-subtle)]" />
                    </div>
                    <div className="space-y-1">
                      <Label className="text-xs">OG Image URL</Label>
                      <div className="relative">
                        <IconPhoto className="absolute left-2.5 top-2 h-3.5 w-3.5 text-muted-foreground" />
                        <Input className="pl-8 text-sm h-8 bg-[var(--bg-elevated)] border-[var(--border-subtle)]" placeholder="https://example.com/og.png" value={ogImage} onChange={e => setOgImage(e.target.value)} />
                      </div>
                    </div>
                    <div className="space-y-1">
                      <Label className="text-xs">OG Video URL</Label>
                      <div className="relative">
                        <IconPhoto className="absolute left-2.5 top-2 h-3.5 w-3.5 text-muted-foreground" />
                        <Input className="pl-8 text-sm h-8 bg-[var(--bg-elevated)] border-[var(--border-subtle)]" placeholder="https://example.com/video.mp4" value={ogVideo} onChange={e => setOgVideo(e.target.value)} />
                      </div>
                    </div>
                  </div>
                </div>

                {/* OG Proxy (link cloaking) */}
                <div className="flex items-center justify-between rounded-lg border p-3">
                  <div className="flex items-center gap-3">
                    <div className="flex h-8 w-8 items-center justify-center rounded-md bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                      <IconWorldWww className="h-4 w-4" />
                    </div>
                    <div><p className="text-sm font-medium">OG Proxy</p><p className="text-xs text-muted-foreground">Custom social preview for destination</p></div>
                  </div>
                  <Switch checked={enableProxy} onCheckedChange={setEnableProxy} />
                </div>

                {/* Link cloaking / rewrite */}
                <div className="flex items-center justify-between rounded-lg border p-3">
                  <div className="flex items-center gap-3">
                    <div className="flex h-8 w-8 items-center justify-center rounded-md bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                      <IconShieldLock className="h-4 w-4" />
                    </div>
                    <div><p className="text-sm font-medium">Link cloaking</p><p className="text-xs text-muted-foreground">Hide destination URL in browser bar</p></div>
                  </div>
                  <Switch checked={enableRewrite} onCheckedChange={setEnableRewrite} />
                </div>

                {/* Expired URL redirect, only when expiration is enabled */}
                {enableExpiry && (
                <div className="space-y-2">
                  <Label className="text-[11px] font-semibold uppercase tracking-[0.08em] text-[var(--text-300)]">Expired Redirect</Label>
                  <div className="space-y-1 pl-1">
                    <Input placeholder="https://example.com/expired-page" value={expiredUrl} onChange={e => setExpiredUrl(e.target.value)} className="text-sm h-8 bg-[var(--bg-elevated)] border-[var(--border-subtle)]" />
                    <p className="text-[11px] text-muted-foreground">Redirect here when the link expires instead of showing an error</p>
                  </div>
                </div>
                )}

                {/* Conversion tracking */}
                <div className="flex items-center justify-between rounded-lg border p-3">
                  <div className="flex items-center gap-3">
                    <div className="flex h-8 w-8 items-center justify-center rounded-md bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                      <IconChartBar className="h-4 w-4" />
                    </div>
                    <div><p className="text-sm font-medium flex items-center gap-2">Track conversions <span className="rounded-full border border-[var(--border-subtle)] px-1.5 py-px text-[10px] font-semibold text-[var(--text-300)]">Upcoming</span></p><p className="text-xs text-muted-foreground">Lead and sale attribution is upcoming</p></div>
                  </div>
                  {/* Same gate as the bulk tab, so the plan rule does not depend on which tab you used. */}
                  <Switch checked={false} disabled />
                </div>

                {/* Public stats */}
                <div className="flex items-center justify-between rounded-lg border p-3">
                  <div className="flex items-center gap-3">
                    <div className="flex h-8 w-8 items-center justify-center rounded-md bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                      <IconEye className="h-4 w-4" />
                    </div>
                    <div><p className="text-sm font-medium">Public stats page</p><p className="text-xs text-muted-foreground">Anyone with the link can view analytics</p></div>
                  </div>
                  <Switch checked={enablePublicStats} onCheckedChange={setEnablePublicStats} />
                </div>

                {/* Comments */}
                <div className="space-y-2">
                  <Label className="text-xs font-semibold uppercase tracking-wider text-muted-foreground">Internal Notes</Label>
                  <div className="relative pl-1">
                    <Textarea placeholder="Notes visible only to your team..." value={comments} onChange={e => setComments(e.target.value)} rows={2} className="text-sm resize-none" />
                  </div>
                </div>

                {/* Security */}
                <div className="space-y-2">
                  <Label className="text-[11px] font-semibold uppercase tracking-[0.08em] text-[var(--text-300)]">Security</Label>
                  <div className="flex items-center justify-between rounded-lg border border-[var(--border-subtle)] p-3">
                    <div className="flex items-center gap-3">
                      <div className="flex h-8 w-8 items-center justify-center rounded-md bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                        <IconShieldLock className="h-4 w-4" />
                      </div>
                      <div><p className="text-xs font-medium">Malware scan</p><p className="text-[11px] text-muted-foreground">Block dangerous destinations</p></div>
                    </div>
                    <Switch checked={enableMalwareScan} onCheckedChange={setEnableMalwareScan} />
                  </div>
                  <div className="flex items-center justify-between rounded-lg border border-[var(--border-subtle)] p-3">
                    <div className="flex items-center gap-3">
                      <div className="flex h-8 w-8 items-center justify-center rounded-md bg-[rgba(var(--brand-rgb),0.1)] text-[var(--brand)]">
                        <IconShieldLock className="h-4 w-4" />
                      </div>
                      <div><p className="text-xs font-medium">Bot filtering</p><p className="text-[11px] text-muted-foreground">Filter automated traffic from analytics</p></div>
                    </div>
                    <Switch checked={enableBotFilter} onCheckedChange={setEnableBotFilter} />
                  </div>
                </div>
              </motion.div>
            )}
          </AnimatePresence>

          </div>

          <DialogFooter className="mt-3 gap-2 border-t border-[var(--border-subtle)] pt-3">
            <Button variant="outline" size="sm" className="h-8 border-[var(--border-default)] text-[var(--text-300)] hover:text-[var(--text-100)]" onClick={() => setOpen(false)}>Cancel</Button>
            <Button size="sm" className="h-8 bg-[var(--brand)] hover:bg-[var(--brand-hover)] text-[var(--brand-ink)] font-medium gap-1.5"
              onClick={handleSubmit} disabled={!url || isSubmitting || aliasAvailable === false}>
              {isSubmitting ? <IconLoader2 className="h-4 w-4 animate-spin" /> : <IconPlus className="h-4 w-4" />}
              Create link
            </Button>
          </DialogFooter>
        </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
