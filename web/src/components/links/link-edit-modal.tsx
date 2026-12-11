"use client";

import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  IconAlertTriangle, IconCheck, IconCopy, IconExternalLink, IconFlask, IconLink,
  IconLoader2, IconLock, IconSettings, IconTag, IconTarget, IconTrash,
} from "@tabler/icons-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { analyzeDeviceRedirects } from "@/lib/device-redirects";
import { Switch } from "@/components/ui/switch";
import { Separator } from "@/components/ui/separator";
import {
  Sheet, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle,
} from "@/components/ui/sheet";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import {
  Select, SelectContent, SelectItem, SelectTrigger, SelectValue,
} from "@/components/ui/select";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/skeleton";
import { api, queryKeys, type Link, type UpdateLinkPayload } from "@/lib/api";
import { useAppStore } from "@/lib/store";
import { cn } from "@/lib/utils";
import { UpgradeGate } from "@/components/shared/upgrade-gate";
import { ConfirmationDialog } from "@/components/shared/confirmation-dialog";
import { useDateFormat } from "@/lib/hooks/use-date-format";

const plural = (n: number, one: string, many: string) => `${n.toLocaleString()} ${n === 1 ? one : many}`;

interface LinkEditModalProps {
  link: Link | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

type GeoRule = { country: string; url: string };

const COUNTRIES = [
  { code: "US", name: "United States" }, { code: "GB", name: "United Kingdom" },
  { code: "CA", name: "Canada" }, { code: "AU", name: "Australia" },
  { code: "DE", name: "Germany" }, { code: "FR", name: "France" },
  { code: "IN", name: "India" }, { code: "JP", name: "Japan" },
  { code: "BR", name: "Brazil" }, { code: "MX", name: "Mexico" },
  { code: "ES", name: "Spain" }, { code: "IT", name: "Italy" },
  { code: "NL", name: "Netherlands" }, { code: "SE", name: "Sweden" },
  { code: "NO", name: "Norway" }, { code: "DK", name: "Denmark" },
  { code: "FI", name: "Finland" }, { code: "PL", name: "Poland" },
  { code: "CH", name: "Switzerland" }, { code: "AT", name: "Austria" },
  { code: "BE", name: "Belgium" }, { code: "IE", name: "Ireland" },
  { code: "PT", name: "Portugal" }, { code: "GR", name: "Greece" },
  { code: "TR", name: "Turkey" }, { code: "RU", name: "Russia" },
  { code: "CN", name: "China" }, { code: "KR", name: "South Korea" },
  { code: "SG", name: "Singapore" }, { code: "AE", name: "United Arab Emirates" },
  { code: "SA", name: "Saudi Arabia" }, { code: "IL", name: "Israel" },
  { code: "ZA", name: "South Africa" }, { code: "NG", name: "Nigeria" },
  { code: "KE", name: "Kenya" }, { code: "EG", name: "Egypt" },
  { code: "AR", name: "Argentina" }, { code: "CL", name: "Chile" },
  { code: "CO", name: "Colombia" }, { code: "PE", name: "Peru" },
  { code: "TH", name: "Thailand" }, { code: "VN", name: "Vietnam" },
  { code: "ID", name: "Indonesia" }, { code: "PH", name: "Philippines" },
  { code: "MY", name: "Malaysia" }, { code: "NZ", name: "New Zealand" },
  { code: "UA", name: "Ukraine" }, { code: "RO", name: "Romania" },
  { code: "CZ", name: "Czech Republic" }, { code: "HU", name: "Hungary" },
];

const NO_FOLDER = "__none__";

/** RFC3339 -> value accepted by <input type="datetime-local"> (local time). */
function toLocalInput(iso?: string): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function stripProtocol(url: string): string {
  return url.replace(/^https?:\/\//, "").replace(/\/$/, "");
}

export function LinkEditModal({ link, open, onOpenChange }: LinkEditModalProps) {
  const fmt = useDateFormat();
  const queryClient = useQueryClient();
  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id;
  const linkId = link?.id ?? "";
  const [activeTab, setActiveTab] = useState("basic");
  const [copied, setCopied] = useState(false);

  // The list row only carries what the table renders. Geo rules, A/B variants,
  // rotation URLs, tags and the folder live in side tables, so the sheet loads
  // the link's full state before it hydrates.
  const {
    data: detail,
    isLoading: detailLoading,
    isError: detailError,
  } = useQuery({
    queryKey: queryKeys.links.detail(linkId),
    queryFn: () => api.links.detail(linkId),
    enabled: open && !!linkId,
    staleTime: 0,
    // A background refetch must never clobber what the user is typing.
    refetchOnWindowFocus: false,
  });

  const { data: folders = [] } = useQuery({
    queryKey: queryKeys.folders.list(workspaceId ?? ""),
    queryFn: () => api.folders.list(workspaceId ?? ""),
    enabled: open && !!workspaceId,
    staleTime: 300_000,
  });

  const source = detail ?? link ?? null;
  const detailLoaded = !!detail;
  const readOnly = detail?.canEdit === false;

  // Form state
  const [destination, setDestination] = useState("");
  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [comments, setComments] = useState("");
  const [externalId, setExternalId] = useState("");
  const [folderId, setFolderId] = useState(NO_FOLDER);
  const [tags, setTags] = useState<string[]>([]);
  const [tagInput, setTagInput] = useState("");

  const [utmSource, setUtmSource] = useState("");
  const [utmMedium, setUtmMedium] = useState("");
  const [utmCampaign, setUtmCampaign] = useState("");
  const [utmTerm, setUtmTerm] = useState("");
  const [utmContent, setUtmContent] = useState("");

  const [newPassword, setNewPassword] = useState("");
  const [removePassword, setRemovePassword] = useState(false);
  const [expiresAt, setExpiresAt] = useState("");
  const [expiredUrl, setExpiredUrl] = useState("");
  const [ogImage, setOgImage] = useState("");
  const [ogVideo, setOgVideo] = useState("");
  const [proxy, setProxy] = useState(false);
  const [rewrite, setRewrite] = useState(false);
  const [doIndex, setDoIndex] = useState(false);
  const [publicStats, setPublicStats] = useState(false);
  const [trackConversion, setTrackConversion] = useState(false);
  const [malwareScan, setMalwareScan] = useState(true);
  const [botFilter, setBotFilter] = useState(true);

  const [androidRedirect, setAndroidRedirect] = useState("");
  const [iosRedirect, setIosRedirect] = useState("");
  const [macosRedirect, setMacosRedirect] = useState("");
  const [windowsRedirect, setWindowsRedirect] = useState("");
  const [linuxRedirect, setLinuxRedirect] = useState("");
  const [geoRules, setGeoRules] = useState<GeoRule[]>([]);

  const [abEnabled, setAbEnabled] = useState(false);
  const [variantA, setVariantA] = useState({ url: "", weight: 50 });
  const [variantB, setVariantB] = useState({ url: "", weight: 50 });

  // Snapshot of the A/B config as loaded, so we only POST to /ab-variants when
  // the user changed something.
  const [abSnapshot, setAbSnapshot] = useState("");
  // UTM values as loaded, so clearing a field can also clear the copy that the
  // create form wrote into the destination URL.
  const [utmSnapshot, setUtmSnapshot] = useState<Record<string, string>>({});

  // Unsaved-changes guard. Every close path (Esc, overlay, X, Cancel) asks
  // before throwing away edits across five tabs.
  const formKey = JSON.stringify([
    destination, title, description, comments, externalId, folderId, tags, tagInput,
    utmSource, utmMedium, utmCampaign, utmTerm, utmContent,
    newPassword, removePassword, expiresAt, expiredUrl, ogImage, ogVideo,
    proxy, rewrite, doIndex, publicStats, trackConversion, malwareScan, botFilter,
    androidRedirect, iosRedirect, macosRedirect, windowsRedirect, linuxRedirect, geoRules,
    abEnabled, variantA, variantB,
  ]);
  const [baseline, setBaseline] = useState<string | null>(null);
  const [hydrationTick, setHydrationTick] = useState(0);
  const [discardOpen, setDiscardOpen] = useState(false);

  // Hydration
  // Runs at most twice per open: once from the list row (instant, partial) and
  // once when the full detail lands. Keying the effect on that transition,
  // rather than on the object identity: keeps unsaved edits safe from list
  // refetches re-rendering this sheet with a new `link` object.
  const sourceRef = useRef(source);
  sourceRef.current = source;
  const hydrationKey = `${linkId}:${detailLoaded ? "full" : "partial"}`;

  useEffect(() => {
    const source = sourceRef.current;
    if (!open || !source) return;
    setDestination(source.destination || source.originalUrl || "");
    setTitle(source.title || "");
    setDescription(source.description || "");
    setComments(source.comments || "");
    setExternalId(source.externalId || "");
    setFolderId(source.folderId || NO_FOLDER);
    setTags(source.tags || []);
    setUtmSource(source.utmSource || "");
    setUtmMedium(source.utmMedium || "");
    setUtmCampaign(source.utmCampaign || "");
    setUtmTerm(source.utmTerm || "");
    setUtmContent(source.utmContent || "");
    setNewPassword("");
    setRemovePassword(false);
    setExpiresAt(toLocalInput(source.expiresAt));
    setExpiredUrl(source.expiredUrl || "");
    setOgImage(source.image || "");
    setOgVideo(source.video || "");
    setProxy(!!source.proxy);
    setRewrite(!!source.rewrite);
    setDoIndex(!!source.doIndex);
    setPublicStats(!!source.publicStats);
    setTrackConversion(!!source.trackConversion);
    setMalwareScan(source.malwareScan !== false);
    setBotFilter(source.botFilter !== false);
    setAndroidRedirect(source.androidRedirect || "");
    setIosRedirect(source.iosRedirect || "");
    setMacosRedirect(source.macosRedirect || "");
    setWindowsRedirect(source.windowsRedirect || "");
    setLinuxRedirect(source.linuxRedirect || "");
    setGeoRules((source.geoRules || []).map((r) => ({ country: r.country, url: r.url })));

    const variants = source.abVariants || [];
    const a = variants[0] ?? { url: "", weight: 50 };
    const b = variants[1] ?? { url: "", weight: 50 };
    setAbEnabled(!!source.abEnabled);
    setVariantA({ url: a.url || "", weight: a.weight ?? 50 });
    setVariantB({ url: b.url || "", weight: b.weight ?? 50 });
    setAbSnapshot(JSON.stringify({
      enabled: !!source.abEnabled,
      a: { url: a.url || "", weight: a.weight ?? 50 },
      b: { url: b.url || "", weight: b.weight ?? 50 },
    }));
    setUtmSnapshot({
      utm_source: source.utmSource || "",
      utm_medium: source.utmMedium || "",
      utm_campaign: source.utmCampaign || "",
      utm_term: source.utmTerm || "",
      utm_content: source.utmContent || "",
    });
    setTagInput("");
    // Re-capture the "unchanged" form state once these values have rendered.
    setHydrationTick((t) => t + 1);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, hydrationKey]);

  useEffect(() => {
    if (hydrationTick > 0) setBaseline(formKey);
    // Only on hydration; formKey changes on every keystroke.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hydrationTick]);

  useEffect(() => {
    if (!open) {
      setActiveTab("basic");
      setBaseline(null);
      setDiscardOpen(false);
    }
  }, [open]);

  const isDirty = open && baseline !== null && formKey !== baseline && !readOnly;

  // Every way out of the sheet goes through here.
  const requestClose = (next: boolean) => {
    if (!next && isDirty && !saveMutation.isPending) {
      setDiscardOpen(true);
      return;
    }
    onOpenChange(next);
  };

  // Derived display values
  const shortLabel = useMemo(() => {
    if (source?.shortUrl) return stripProtocol(source.shortUrl);
    const host = source?.domain || "trims.app";
    return `${host}/${source?.alias || source?.shortCode || ""}`;
  }, [source]);
  const shortHref = source?.shortUrl || `https://${shortLabel}`;

  const activeFeatures = useMemo(() => {
    const items: string[] = [];
    if (geoRules.length) items.push(`${geoRules.length} geo rule${geoRules.length > 1 ? "s" : ""}`);
    if (androidRedirect || iosRedirect || macosRedirect || windowsRedirect || linuxRedirect) items.push("Device targeting");
    if (abEnabled) items.push("A/B test");
    if ((detail?.hasPassword && !removePassword) || newPassword) items.push("Password");
    if (expiresAt) items.push("Expiry");
    if (proxy || rewrite) items.push("Cloaking");
    if (trackConversion) items.push("Conversions");
    if (utmSource || utmMedium || utmCampaign || utmTerm || utmContent) items.push("UTM");
    return items;
  }, [
    geoRules.length, androidRedirect, iosRedirect, macosRedirect, windowsRedirect, linuxRedirect,
    abEnabled, detail?.hasPassword, removePassword, newPassword, expiresAt,
    proxy, rewrite, trackConversion, utmSource, utmMedium, utmCampaign, utmTerm, utmContent,
  ]);

  // Row order must match the targeting tab's list: Android, iOS, macOS, Windows, Linux.
  const deviceAnalysis = analyzeDeviceRedirects(destination, [
    androidRedirect, iosRedirect, macosRedirect, windowsRedirect, linuxRedirect,
  ]);

  const geoCount = geoRules.length;
  const targetingCount = geoCount + [androidRedirect, iosRedirect, macosRedirect, windowsRedirect, linuxRedirect].filter(Boolean).length;

  const handleCopy = useCallback(() => {
    navigator.clipboard.writeText(shortHref).then(() => {
      setCopied(true);
      toast.success("Short link copied");
      setTimeout(() => setCopied(false), 1500);
    }).catch(() => toast.error("Could not copy"));
  }, [shortHref]);

  // Save
  const saveMutation = useMutation({
    mutationFn: async () => {
      if (!link) throw new Error("No link selected");

      // Redirects add the stored UTM values to the destination, replacing the
      // URL's own copies, so changing a value here already works. Clearing one
      // did not: the create form also writes UTMs into the destination URL, and
      // that copy kept tagging traffic. Remove a cleared key from the URL, but
      // only when it still holds the value that was just cleared, so tags the
      // user typed into the URL themselves are never touched.
      let nextDestination = destination.trim();
      try {
        const parsed = new URL(nextDestination);
        let changed = false;
        ([
          ["utm_source", utmSource], ["utm_medium", utmMedium], ["utm_campaign", utmCampaign],
          ["utm_term", utmTerm], ["utm_content", utmContent],
        ] as const).forEach(([key, value]) => {
          const before = utmSnapshot[key];
          if (before && !value.trim() && parsed.searchParams.get(key) === before) {
            parsed.searchParams.delete(key);
            changed = true;
          }
        });
        if (changed) nextDestination = parsed.toString();
      } catch {
        // Not an absolute URL; the server validates it.
      }

      const payload: UpdateLinkPayload = {
        destination: nextDestination,
        title: title.trim(),
        description: description.trim(),
        comments: comments.trim(),
        externalId: externalId.trim(),
        expiresAt: expiresAt ? new Date(expiresAt).toISOString() : "",
        expiredUrl: expiredUrl.trim(),
        image: ogImage.trim(),
        video: ogVideo.trim(),
        proxy,
        rewrite,
        doIndex,
        publicStats,
        trackConversion,
        malwareScan,
        botFilter,
        utmSource: utmSource.trim(),
        utmMedium: utmMedium.trim(),
        utmCampaign: utmCampaign.trim(),
        utmTerm: utmTerm.trim(),
        utmContent: utmContent.trim(),
        androidRedirect: androidRedirect.trim(),
        iosRedirect: iosRedirect.trim(),
        macosRedirect: macosRedirect.trim(),
        windowsRedirect: windowsRedirect.trim(),
        linuxRedirect: linuxRedirect.trim(),
      };

      // Password: only touched when the user typed a new one or asked to remove
      // it: the API never returns the current password.
      //
      // Sent verbatim. Only the "did they type anything" test trims, matching the
      // backend, which decides emptiness on the trimmed value but hashes what it
      // was given. Trimming the value itself would drop leading or
      // trailing spaces from a secret the user chose, and the gate
      // reads the typed password untrimmed, so the two would never match.
      if (removePassword) payload.password = "";
      else if (newPassword.trim()) payload.password = newPassword;

      // Tags, folder and geo rules are replace-all on the backend, so only send
      // them when we loaded the link's current values. Otherwise a
      // failed detail fetch would wipe them.
      if (detailLoaded) {
        payload.tags = tags;
        payload.folderId = folderId === NO_FOLDER ? "" : folderId;
        payload.geoRules = geoRules.filter((r) => r.country && r.url.trim());
      }

      await api.links.update(link.id, payload);

      const abNow = JSON.stringify({ enabled: abEnabled, a: variantA, b: variantB });
      if (detailLoaded && abNow !== abSnapshot) {
        await api.links.abVariants(link.id, {
          enabled: abEnabled,
          variants: abEnabled
            ? [
                { destination_url: variantA.url.trim() || destination.trim(), weight: variantA.weight, name: "Variant A" },
                { destination_url: variantB.url.trim(), weight: variantB.weight, name: "Variant B" },
              ].filter((v) => v.destination_url)
            : [],
        });
      }
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: queryKeys.links.all });
      if (linkId) queryClient.invalidateQueries({ queryKey: queryKeys.links.detail(linkId) });
      toast.success("Link updated");
      onOpenChange(false);
    },
    onError: (err: unknown) => {
      toast.error(err instanceof Error ? err.message : "Failed to update link");
    },
  });

  const handleSave = () => {
    if (!destination.trim()) {
      toast.error("Destination URL is required");
      setActiveTab("basic");
      return;
    }
    if (abEnabled) {
      if (!variantB.url.trim()) {
        toast.error("Variant B needs a destination URL");
        setActiveTab("ab");
        return;
      }
      if (variantA.weight + variantB.weight !== 100) {
        toast.error("A/B weights must add up to 100%");
        setActiveTab("ab");
        return;
      }
    }
    const incompleteGeo = geoRules.some((r) => (r.country && !r.url.trim()) || (!r.country && r.url.trim()));
    if (incompleteGeo) {
      toast.error("Every geo rule needs both a country and a URL");
      setActiveTab("targeting");
      return;
    }
    saveMutation.mutate();
  };

  const handleAddTag = () => {
    const value = tagInput.trim();
    if (value && !tags.includes(value)) setTags([...tags, value]);
    setTagInput("");
  };

  const usedCountries = new Set(geoRules.map((r) => r.country).filter(Boolean));
  const updateGeoRule = (index: number, field: keyof GeoRule, value: string) => {
    setGeoRules((rules) => rules.map((r, i) => (i === index ? { ...r, [field]: value } : r)));
  };

  const loading = detailLoading && !detail;

  return (
    <>
    <Sheet open={open} onOpenChange={requestClose}>
      <SheetContent className="w-full sm:max-w-[560px] overflow-y-auto scrollbar-thin">
        <SheetHeader className="pb-0">
          <SheetTitle className="text-[16px]">Edit link</SheetTitle>
          <SheetDescription className="text-[12px]">
            Every setting on this link, including targeting and split tests.
          </SheetDescription>
        </SheetHeader>

        {/* Which link am I editing? */}
        <div className="mt-3 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-overlay)] p-3">
          <div className="flex items-center gap-2">
            <IconLink className="h-3.5 w-3.5 shrink-0 text-[var(--brand)]" />
            <span className="truncate font-mono text-[13px] font-medium">{shortLabel}</span>
            <button
              type="button"
              onClick={handleCopy}
              aria-label="Copy short link"
              className="shrink-0 text-muted-foreground hover:text-foreground"
            >
              {copied ? <IconCheck className="h-3.5 w-3.5 text-[var(--success)]" /> : <IconCopy className="h-3.5 w-3.5" />}
            </button>
            <a
              href={shortHref}
              target="_blank"
              rel="noopener noreferrer"
              aria-label="Open short link"
              className="shrink-0 text-muted-foreground hover:text-foreground"
            >
              <IconExternalLink className="h-3.5 w-3.5" />
            </a>
          </div>
          <p className="mt-1 truncate text-[12px] text-muted-foreground">
            &rarr; {destination || source?.originalUrl || "No destination set"}
          </p>
          <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-muted-foreground">
            <span>{plural(source?.clickCount ?? 0, "click", "clicks")}</span>
            {source?.createdAt && <span>Created {fmt.date(source.createdAt)}</span>}
            {source?.archived && <Badge variant="secondary" className="h-4 px-1.5 text-[11px]">Archived</Badge>}
          </div>
          {activeFeatures.length > 0 && (
            <div className="mt-2 flex flex-wrap gap-1">
              {activeFeatures.map((feature) => (
                <Badge key={feature} variant="secondary" className="h-5 px-1.5 text-[11px] font-normal">
                  {feature}
                </Badge>
              ))}
            </div>
          )}
        </div>

        {detailError && (
          <p className="mt-3 flex items-start gap-2 rounded-md border border-[rgba(var(--danger-rgb),0.3)] bg-[rgba(var(--danger-rgb),0.1)] p-2 text-[12px] text-[var(--danger)]">
            <IconAlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
            Could not load this link&apos;s full settings. Tags, folder, geo rules and the A/B test can&apos;t be edited now and will be left unchanged on save.
          </p>
        )}
        {readOnly && (
          <p className="mt-3 rounded-md border border-[var(--border-subtle)] p-2 text-[12px] text-muted-foreground">
            You can view this link but only its owner can change it.
          </p>
        )}

        {loading ? (
          <div className="mt-6 space-y-3">
            {[0, 1, 2, 3, 4, 5].map((i) => (
              <Skeleton key={i} className="h-10 w-full" />
            ))}
          </div>
        ) : (
        <Tabs value={activeTab} onValueChange={setActiveTab} className="mt-4">
          {/* Five equal columns do not fit "Targeting" and its badge on a 360px
              phone; the row scrolls there and becomes the grid from sm up. */}
          <TabsList className="flex w-full justify-start overflow-x-auto sm:grid sm:grid-cols-5">
            <TabsTrigger value="basic" className="shrink-0 gap-1 text-[12px]">
              <IconLink className="h-3 w-3" /> Basic
            </TabsTrigger>
            <TabsTrigger value="utm" className="shrink-0 gap-1 text-[12px]">
              <IconTag className="h-3 w-3" /> UTM
            </TabsTrigger>
            <TabsTrigger value="advanced" className="shrink-0 gap-1 text-[12px]">
              <IconSettings className="h-3 w-3" /> Advanced
            </TabsTrigger>
            <TabsTrigger value="targeting" className="shrink-0 gap-1 text-[12px]">
              <IconTarget className="h-3 w-3" /> Targeting
              {targetingCount > 0 && (
                <span className="ml-0.5 rounded-full bg-[var(--brand)] px-1 text-[11px] leading-4 text-[var(--brand-ink)]">
                  {targetingCount}
                </span>
              )}
            </TabsTrigger>
            <TabsTrigger value="ab" className="shrink-0 gap-1 text-[12px]">
              <IconFlask className="h-3 w-3" /> A/B
              {abEnabled && <span className="ml-0.5 h-1.5 w-1.5 rounded-full bg-[var(--brand)]" aria-hidden />}
              {abEnabled && <span className="sr-only">(on)</span>}
            </TabsTrigger>
          </TabsList>

          {/* Viewers could type into every field and only found out at Save. */}
          <fieldset disabled={readOnly} className="min-w-0">

          {/* Basic */}
          <TabsContent value="basic" className="mt-4 space-y-4">
            <div className="space-y-2">
              <Label htmlFor="destination">Destination URL</Label>
              <Input
                id="destination"
                placeholder="https://example.com/your-page"
                value={destination}
                onChange={(e) => setDestination(e.target.value)}
              />
            </div>

            <div className="space-y-2">
              <Label>Short link</Label>
              <Input value={shortLabel} readOnly disabled className="font-mono" />
              <p className="text-[12px] text-muted-foreground">
                The slug and domain can&apos;t change after creation: duplicate the link to get a new one.
              </p>
            </div>

            <div className="space-y-2">
              <Label htmlFor="title">Title</Label>
              <Input id="title" placeholder="My awesome link" value={title} onChange={(e) => setTitle(e.target.value)} />
            </div>

            <div className="space-y-2">
              <Label htmlFor="description">Description</Label>
              <Textarea
                id="description"
                placeholder="Shown in link previews"
                rows={2}
                value={description}
                onChange={(e) => setDescription(e.target.value)}
              />
            </div>

            <div className="space-y-2">
              <Label htmlFor="edit-link-folder">Folder</Label>
              <Select value={folderId} onValueChange={setFolderId} disabled={!detailLoaded}>
                <SelectTrigger id="edit-link-folder"><SelectValue placeholder="No folder" /></SelectTrigger>
                <SelectContent>
                  <SelectItem value={NO_FOLDER}>No folder</SelectItem>
                  {folders.map((folder) => (
                    <SelectItem key={folder.id} value={folder.id}>{folder.name}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            <div className="space-y-2">
              <Label htmlFor="edit-link-tag">Tags</Label>
              <div className="flex items-center gap-2">
                <Input
                  id="edit-link-tag"
                  placeholder="Add a tag..."
                  value={tagInput}
                  disabled={!detailLoaded}
                  onChange={(e) => setTagInput(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") { e.preventDefault(); handleAddTag(); }
                  }}
                />
                <Button type="button" variant="secondary" disabled={!detailLoaded} onClick={handleAddTag}>
                  Add
                </Button>
              </div>
              {tags.length > 0 && (
                <div className="mt-2 flex flex-wrap gap-1">
                  {tags.map((tag) => (
                    <Badge key={tag} variant="secondary" className="gap-1 pr-1">
                      {tag}
                      {/* Only removable when the real tag list loaded; otherwise
                          the removal was shown but never saved. */}
                      {detailLoaded && (
                        <button
                          type="button"
                          onClick={() => setTags(tags.filter((t) => t !== tag))}
                          aria-label={`Remove tag ${tag}`}
                          className="rounded-sm px-0.5 leading-none hover:bg-[rgba(var(--wash-rgb),0.08)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                        >
                          &times;
                        </button>
                      )}
                    </Badge>
                  ))}
                </div>
              )}
            </div>

            <div className="space-y-2">
              <Label htmlFor="comments">Internal note</Label>
              <Textarea
                id="comments"
                placeholder="Only your team sees this"
                rows={2}
                value={comments}
                onChange={(e) => setComments(e.target.value)}
              />
            </div>
          </TabsContent>

          {/* UTM */}
          <TabsContent value="utm" className="mt-4 space-y-4">
            {([
              ["utmSource", "Source", "google, newsletter, twitter", utmSource, setUtmSource],
              ["utmMedium", "Medium", "cpc, email, social", utmMedium, setUtmMedium],
              ["utmCampaign", "Campaign", "spring_sale, product_launch", utmCampaign, setUtmCampaign],
              ["utmTerm", "Term", "running+shoes", utmTerm, setUtmTerm],
              ["utmContent", "Content", "logolink, textlink", utmContent, setUtmContent],
            ] as const).map(([id, label, placeholder, value, setter]) => (
              <div className="space-y-2" key={id}>
                <Label htmlFor={id}>{label}</Label>
                <Input id={id} placeholder={placeholder} value={value} onChange={(e) => setter(e.target.value)} />
              </div>
            ))}
            <p className="text-[12px] text-muted-foreground">
              These values are added to the destination on every click, replacing any UTM tags already in the URL, and are
              reported in analytics. Clearing a field removes that tag.
            </p>
          </TabsContent>

          {/* Advanced */}
          <TabsContent value="advanced" className="mt-4 space-y-4">
            <UpgradeGate feature="password_protection" label="password protection">
              <div className="space-y-2">
                <Label htmlFor="password" className="flex items-center gap-1.5">
                  <IconLock className="h-3.5 w-3.5" /> Password
                </Label>
                {detail?.hasPassword && !removePassword ? (
                  <div className="space-y-2">
                    <p className="text-[12px] text-muted-foreground">
                      This link is password protected. Type a new password to replace it, or remove it entirely.
                    </p>
                    <div className="flex items-center gap-2">
                      <Input
                        id="password"
                        type="password"
                        placeholder="New password (leave blank to keep current)"
                        value={newPassword}
                        onChange={(e) => setNewPassword(e.target.value)}
                      />
                      <Button
                        type="button"
                        variant="outline"
                        size="icon"
                        aria-label="Remove password"
                        onClick={() => { setRemovePassword(true); setNewPassword(""); }}
                      >
                        <IconTrash className="h-4 w-4" />
                      </Button>
                    </div>
                  </div>
                ) : (
                  <div className="space-y-2">
                    <Input
                      id="password"
                      type="password"
                      placeholder="Leave empty for no password"
                      value={newPassword}
                      onChange={(e) => { setNewPassword(e.target.value); setRemovePassword(false); }}
                    />
                    {removePassword && (
                      <p className="text-[12px] text-[var(--danger)]">
                        Password will be removed when you save.{" "}
                        <button type="button" className="underline" onClick={() => setRemovePassword(false)}>
                          Keep it
                        </button>
                      </p>
                    )}
                  </div>
                )}
              </div>
            </UpgradeGate>

            <Separator />

            <UpgradeGate feature="link_expiration" label="link expiration">
              <div className="space-y-4">
                <div className="space-y-2">
                  <Label htmlFor="expiresAt">Expires at</Label>
                  <div className="flex items-center gap-2">
                    <Input
                      id="expiresAt"
                      type="datetime-local"
                      value={expiresAt}
                      onChange={(e) => setExpiresAt(e.target.value)}
                    />
                    {expiresAt && (
                      <Button type="button" variant="outline" size="icon" aria-label="Clear expiry" onClick={() => setExpiresAt("")}>
                        <IconTrash className="h-4 w-4" />
                      </Button>
                    )}
                  </div>
                </div>
                <div className="space-y-2">
                  <Label htmlFor="expiredUrl">Expired redirect</Label>
                  <Input
                    id="expiredUrl"
                    placeholder="https://example.com/offer-ended"
                    value={expiredUrl}
                    onChange={(e) => setExpiredUrl(e.target.value)}
                  />
                  <p className="text-[12px] text-muted-foreground">Where visitors land after the link expires.</p>
                </div>
              </div>
            </UpgradeGate>

            <Separator />

            <UpgradeGate feature="link_preview" label="custom link previews">
              <div className="space-y-4">
                <div className="space-y-2">
                  <Label htmlFor="ogImage">Preview image URL</Label>
                  <Input id="ogImage" placeholder="https://.../og.png" value={ogImage} onChange={(e) => setOgImage(e.target.value)} />
                </div>
                <div className="space-y-2">
                  <Label htmlFor="ogVideo">Preview video URL</Label>
                  <Input id="ogVideo" placeholder="https://.../clip.mp4" value={ogVideo} onChange={(e) => setOgVideo(e.target.value)} />
                </div>
              </div>
            </UpgradeGate>

            <Separator />

            <UpgradeGate feature="link_cloaking" label="link cloaking">
              <div className="space-y-3">
                {/* Same names and descriptions as the create form. */}
                <ToggleRow
                  label="OG proxy"
                  hint="Custom social preview for the destination"
                  checked={proxy}
                  onChange={setProxy}
                />
                <ToggleRow
                  label="Link cloaking"
                  hint="Hide the destination URL in the browser bar"
                  checked={rewrite}
                  onChange={setRewrite}
                />
              </div>
            </UpgradeGate>

            <div className="space-y-3">
              <ToggleRow label="Search engine indexing" hint="Allow crawlers to index this short link" checked={doIndex} onChange={setDoIndex} />
              <ToggleRow label="Public stats page" hint="Anyone with the link can view its analytics" checked={publicStats} onChange={setPublicStats} />
              <ToggleRow label="Conversion tracking" hint="Upcoming: lead and sale attribution is not available yet" checked={false} onChange={() => undefined} disabled />
              <ToggleRow label="Malware scanning" hint="Block the redirect if the destination is flagged" checked={malwareScan} onChange={setMalwareScan} />
              <ToggleRow label="Bot filtering" hint="Exclude known bots from click counts" checked={botFilter} onChange={setBotFilter} />
            </div>

            <div className="space-y-2">
              <Label htmlFor="externalId">External ID</Label>
              <Input
                id="externalId"
                placeholder="Your own reference for this link"
                value={externalId}
                onChange={(e) => setExternalId(e.target.value)}
              />
            </div>
          </TabsContent>

          {/* Targeting */}
          <TabsContent value="targeting" className="mt-4 space-y-4">
            <UpgradeGate feature="device_targeting" label="device targeting">
              <div className="space-y-4">
                {([
                  ["androidRedirect", "Android", "https://play.google.com/store/apps/...", androidRedirect, setAndroidRedirect],
                  ["iosRedirect", "iOS", "https://apps.apple.com/app/...", iosRedirect, setIosRedirect],
                  ["macosRedirect", "macOS", "https://example.com/mac", macosRedirect, setMacosRedirect],
                  ["windowsRedirect", "Windows", "https://example.com/windows", windowsRedirect, setWindowsRedirect],
                  ["linuxRedirect", "Linux", "https://example.com/linux", linuxRedirect, setLinuxRedirect],
                ] as const).map(([id, label, placeholder, value, setter], i) => (
                  <div className="space-y-2" key={id}>
                    <Label htmlFor={id}>{label} redirect</Label>
                    <Input id={id} type="url" inputMode="url" placeholder={placeholder} value={value} onChange={(e) => setter(e.target.value)} />
                    {deviceAnalysis.redundant[i] && (
                      <p className="text-[12px] text-muted-foreground">
                        Same as the destination, so this has no effect. It will be cleared on save.
                      </p>
                    )}
                  </div>
                ))}
                {/* The same rule the server enforces, shown before Save rather than as an
                    error after it. See src/lib/device-redirects.ts. */}
                {deviceAnalysis.replacesDestination && (
                  <div role="alert" className="flex items-start gap-2 rounded-md border border-[rgba(245,158,11,0.35)] bg-[rgba(245,158,11,0.08)] px-3 py-2">
                    <IconAlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-[var(--warning)]" aria-hidden="true" />
                    <p className="text-[12px] leading-snug">
                      Every device is sent to <span className="font-medium break-all">{deviceAnalysis.sharedTarget}</span>, so the
                      destination would never be used. Make that URL the destination instead, or clear some redirects.
                    </p>
                  </div>
                )}
              </div>
            </UpgradeGate>

            <Separator />

            <UpgradeGate feature="geo_routing" label="geo routing">
              <div className="space-y-3">
                <div className="flex items-center justify-between">
                  <div>
                    <Label>Geo rules</Label>
                    <p className="text-[12px] text-muted-foreground">
                      {geoCount === 0
                        ? "Send visitors from specific countries to a different URL."
                        : `${geoCount} of 5 rules configured.`}
                    </p>
                  </div>
                  {geoCount < 5 && detailLoaded && (
                    <Button type="button" variant="outline" size="sm" onClick={() => setGeoRules([...geoRules, { country: "", url: "" }])}>
                      Add rule
                    </Button>
                  )}
                </div>

                {!detailLoaded ? (
                  <p className="text-[12px] text-muted-foreground">Geo rules unavailable: full link details failed to load.</p>
                ) : geoCount === 0 ? (
                  <p className="rounded-md border border-dashed border-[var(--border-subtle)] p-3 text-[12px] text-muted-foreground">
                    No geo rules on this link yet.
                  </p>
                ) : (
                  <div className="space-y-2">
                    {geoRules.map((rule, index) => (
                      <div key={index} className="flex items-center gap-2">
                        <Select value={rule.country} onValueChange={(value) => updateGeoRule(index, "country", value)}>
                          <SelectTrigger className="w-[130px] shrink-0 sm:w-[150px]" aria-label={`Geo rule ${index + 1} country`}><SelectValue placeholder="Country" /></SelectTrigger>
                          <SelectContent>
                            {COUNTRIES.map((country) => (
                              <SelectItem
                                key={country.code}
                                value={country.code}
                                disabled={country.code !== rule.country && usedCountries.has(country.code)}
                              >
                                {country.name}
                              </SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                        <Input
                          placeholder="https://country.example.com"
                          aria-label={`Geo rule ${index + 1} URL`}
                          value={rule.url}
                          onChange={(e) => updateGeoRule(index, "url", e.target.value)}
                          className="min-w-0 flex-1"
                        />
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon"
                          aria-label="Remove geo rule"
                          onClick={() => setGeoRules(geoRules.filter((_, i) => i !== index))}
                        >
                          <IconTrash className="h-4 w-4" />
                        </Button>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            </UpgradeGate>

            <p className="text-[12px] text-muted-foreground">
              Device redirects override the destination for matching devices. Geo rules match the visitor&apos;s country by IP and take
              priority over the main destination.
            </p>
          </TabsContent>

          {/* A/B + rotation */}
          <TabsContent value="ab" className="mt-4 space-y-4">
            <UpgradeGate feature="ab_testing" label="A/B testing">
              <div className="space-y-4">
                <ToggleRow
                  label="A/B split test"
                  hint="Split traffic between two destinations"
                  checked={abEnabled}
                  onChange={setAbEnabled}
                />

                {abEnabled && (
                  <div className="space-y-4 border-t border-[var(--border-subtle)] pt-4">
                    <div className="space-y-2">
                      <Label htmlFor="edit-variant-a">Variant A</Label>
                      <Input
                        id="edit-variant-a"
                        placeholder={destination || "https://example.com/a"}
                        value={variantA.url}
                        onChange={(e) => setVariantA({ ...variantA, url: e.target.value })}
                      />
                      <div className="flex items-center gap-3">
                        <span className="w-24 text-[12px] text-muted-foreground">Weight {variantA.weight}%</span>
                        <input
                          type="range"
                          min={0}
                          max={100}
                          aria-label="Variant A weight"
                          value={variantA.weight}
                          onChange={(e) => {
                            const weight = parseInt(e.target.value, 10);
                            setVariantA({ ...variantA, weight });
                            setVariantB({ ...variantB, weight: 100 - weight });
                          }}
                          className="flex-1"
                        />
                      </div>
                    </div>

                    <div className="space-y-2">
                      <Label htmlFor="edit-variant-b">Variant B</Label>
                      <Input
                        id="edit-variant-b"
                        placeholder="https://example.com/b"
                        value={variantB.url}
                        onChange={(e) => setVariantB({ ...variantB, url: e.target.value })}
                      />
                      <div className="flex items-center gap-3">
                        <span className="w-24 text-[12px] text-muted-foreground">Weight {variantB.weight}%</span>
                        <input
                          type="range"
                          min={0}
                          max={100}
                          aria-label="Variant B weight"
                          value={variantB.weight}
                          onChange={(e) => {
                            const weight = parseInt(e.target.value, 10);
                            setVariantB({ ...variantB, weight });
                            setVariantA({ ...variantA, weight: 100 - weight });
                          }}
                          className="flex-1"
                        />
                      </div>
                    </div>

                    {variantA.weight + variantB.weight !== 100 && (
                      <p className="text-[12px] text-[var(--danger)]">
                        Weights must add up to 100% (currently {variantA.weight + variantB.weight}%).
                      </p>
                    )}

                    {(detail?.abVariants?.length ?? 0) > 0 && (
                      <div className="rounded-lg border border-[var(--border-subtle)] p-3">
                        <p className="mb-1 text-[12px] font-medium">Clicks so far</p>
                        {detail?.abVariants?.map((variant, i) => (
                          <p key={i} className="truncate text-[12px] text-muted-foreground">
                            {variant.name || `Variant ${String.fromCharCode(65 + i)}`}: {plural(variant.clickCount ?? 0, "click", "clicks")}
                          </p>
                        ))}
                      </div>
                    )}
                  </div>
                )}
              </div>
            </UpgradeGate>

            <p className="text-[12px] text-muted-foreground">
              Visitors are assigned to a variant by a hash of their IP, so the same visitor always sees the same destination.
              Geo and device rules are evaluated before the split.
            </p>
          </TabsContent>
          </fieldset>
        </Tabs>
        )}

        <SheetFooter className="mt-6 gap-2">
          <Button variant="outline" onClick={() => requestClose(false)}>Cancel</Button>
          <Button
            className="bg-primary text-primary-foreground hover:bg-primary/90"
            onClick={handleSave}
            disabled={saveMutation.isPending || loading || readOnly}
          >
            {saveMutation.isPending && <IconLoader2 className="mr-2 h-4 w-4 animate-spin" />}
            Save changes
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>

    <ConfirmationDialog
      open={discardOpen}
      onOpenChange={setDiscardOpen}
      title="Discard your changes?"
      description="You have edits on this link that are not saved yet."
      confirmLabel="Discard changes"
      cancelLabel="Keep editing"
      variant="destructive"
      onConfirm={() => onOpenChange(false)}
    />
    </>
  );
}

function ToggleRow({
  label, hint, checked, onChange, className, disabled,
}: {
  label: string;
  hint?: string;
  checked: boolean;
  onChange: (value: boolean) => void;
  className?: string;
  disabled?: boolean;
}) {
  const id = useId();
  return (
    <div className={cn("flex items-center justify-between gap-4 rounded-md border border-[var(--border-subtle)] px-3 py-2", className)}>
      <div className="space-y-0.5">
        <Label htmlFor={id} className="text-[12px]">{label}</Label>
        {hint && <p id={`${id}-hint`} className="text-[12px] text-muted-foreground">{hint}</p>}
      </div>
      <Switch id={id} checked={checked} onCheckedChange={onChange} disabled={disabled} aria-describedby={hint ? `${id}-hint` : undefined} />
    </div>
  );
}
