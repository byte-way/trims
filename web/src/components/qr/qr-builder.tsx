"use client";

import { useState, useRef, useCallback, useEffect } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
// qr-code-styling, not qrcode.react: qrcode.react cannot draw gradients, module
// shapes or corner shapes, so the preview would not show the options this sheet
// collects, and the bulk ZIP export would not match the preview the user approved.
import { StyledQR } from "./styled-qr";
import { QRContrastNote, qrDesignBody } from "./qr-style-controls";
import { QRDesignPanel } from "./qr-design-panel";
// Style state, defaults, the record mapping and the render-option mapping all live
// in qr-style.ts, so the preview, the download and the bulk export share one copy.
import {
  buildQROptions,
  DEFAULT_STYLES,
  qrSurfaceStyle,
  stylesFromRecord,
  type QRStyles,
} from "./qr-style";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger,
} from "@/components/ui/dialog";
import { cn } from "@/lib/utils";
import { useMediaQuery } from "@/lib/hooks/use-media-query";
import { api, ApiError, type Link, type QRCodeRecord, type QRCodeWriteBody } from "@/lib/api";
import { linkSlugPath, qrEncodedUrl, toScanUrl } from "@/lib/link-slug";
import { useAppStore } from "@/lib/store";
import { qrStudioApi, studioDesignFromBuilder } from "@/lib/qr-studio";
import { toast } from "sonner";
import { IconCopy, IconDownload, IconLink, IconPlus, IconSearch, IconX } from "@tabler/icons-react";

/** Download formats, all drawn in the browser from the same options as the preview. */
const DOWNLOAD_FORMATS = ["png", "svg", "webp", "jpeg"] as const;
type DownloadFormat = (typeof DOWNLOAD_FORMATS)[number];

/** True for the plan-gate 403 the fetch wrapper turns into the upgrade modal. */
function isUpgradeRequired(err: unknown): boolean {
  return (
    err instanceof ApiError &&
    err.status === 403 &&
    (err.body as { code?: string } | null)?.code === "upgrade_required"
  );
}

// Preset swatches, the logo upload limits and isPersistableLogo moved to
// qr-style-controls.tsx, next to the controls that use them.

// toScanUrl lives in lib/link-slug.ts, shared with the QR list and the bulk export,
// so every code encodes the scan URL and its thumbnail matches the file you get. It
// reads SCAN_PREFIX instead of a hardcoded "q".

/**
 * The QR designer, presented as a centred dialog rather than a side sheet.
 *
 * It is opened from rows that already live inside a sheet. A second side panel
 * would stack on the first: both animate from the same edge, so the first seems to
 * be replaced, and the two close buttons sit a few pixels apart. A full-height
 * right-hand panel also reads as a change of place, like the app's navigation rail,
 * rather than a focused task.
 *
 * Designing a QR code is a bounded, modal task with a preview at its centre, which
 * is what a dialog is for.
 */
export function QRBuilder({
  children,
  open: controlledOpen,
  onOpenChange: controlledOnOpenChange,
  initialUrl,
  editQR,
  attached = false,
  initialStyles,
  onApply,
  initialLink,
}: {
  children?: React.ReactNode;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  initialUrl?: string;
  /**
   * Pre-selects this link in Link QR mode, so a code opened from a link row is
   * attached to it (link_id set, scans counted) rather than saved as a bare URL.
   * The encoded value becomes the link's /q/ scan URL on its own host.
   */
  initialLink?: Link | null;
  /** When provided, the dialog edits this saved QR instead of creating a new one. */
  editQR?: QRCodeRecord | null;
  /**
   * attached mode, for designing the QR of a link that is still being created.
   *
   * Everything about choosing a target is hidden, because the target is already
   * decided by the form that opened this: the Link QR / Standalone tabs, the link
   * picker, the URL field and the QR name. Leaving them visible offers you a choice
   * that would be ignored, which is worse than not offering it.
   *
   * The download controls are hidden too, and that one is a correctness point rather
   * than tidiness: the link does not exist yet, so the code on screen encodes a
   * placeholder slug. A file downloaded from here would be a QR that resolves to
   * nothing, and it would be a printed one.
   *
   * Nothing is saved in this mode either. The design is handed back through onApply
   * and stored by the parent when the link is created, so there is exactly one QR
   * record rather than one from here and another from the form.
   */
  attached?: boolean;
  /** Seeds the design when opening in attached mode. */
  initialStyles?: QRStyles;
  /** Attached mode only: hands the chosen design back instead of saving it. */
  onApply?: (styles: QRStyles) => void;
}) {
  const [internalOpen, setInternalOpen] = useState(false);
  const open = controlledOpen !== undefined ? controlledOpen : internalOpen;
  const setOpen = controlledOnOpenChange ?? setInternalOpen;
  // Where the preview goes: beside the controls on desktop, pinned above them on a
  // phone. One instance either way: each preview is a live QR render.
  const isDesktop = useMediaQuery("(min-width: 768px)");
  // From 1024px the card has its full width, and the preview its full size.
  const isWide = useMediaQuery("(min-width: 1024px)");
  const [tab, setTab] = useState("link");
  /**
   * What the QR code encodes. Not what it ultimately resolves to.
   *
   * For a link-backed code this is the /q/ path, so the request is recorded with
   * channel='qr'. The destination is a separate concept and is computed at save time; see
   * destinationForSave in the mutation below. Conflating the two is what made the QR list
   * report the code's own URL as its destination.
   */
  const [url, setUrl] = useState(initialLink ? toScanUrl(initialLink.shortUrl) : (initialUrl ?? ""));
  // Set when the user picks an existing link, so the saved QR can be attached to
  // it. Without this the row lands with link_id = NULL, and the QR list's
  // LEFT JOIN on links then yields an empty shortCode and a permanent 0 scans.
  const [linkId, setLinkId] = useState<string | undefined>(initialLink?.id);
  // The picked link itself. Held separately from the search results because those
  // change with every keystroke, and the save needs the link's destination and
  // shortCode even after the user has typed a new search.
  const [pickedLink, setPickedLink] = useState<Link | undefined>(initialLink ?? undefined);
  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id;
  const queryClient = useQueryClient();

  // Link picker search. Server-side and debounced, so any link in a large workspace
  // can be picked.
  const [linkSearch, setLinkSearch] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [pickerOpen, setPickerOpen] = useState(false);
  useEffect(() => {
    const t = setTimeout(() => setDebouncedSearch(linkSearch.trim()), 250);
    return () => clearTimeout(t);
  }, [linkSearch]);

  const { data: linksData, isFetching: linksFetching } = useQuery({
    queryKey: ["links", workspaceId, "qr-select", debouncedSearch],
    queryFn: () => api.links.list({ workspaceId, limit: 20, search: debouncedSearch || undefined }),
    enabled: !!workspaceId && open && !attached,
    staleTime: 60_000,
  });
  const links = linksData?.links ?? [];

  const selectLink = (link: Link) => {
    setLinkId(link.id);
    setPickedLink(link);
    // Encode the /q/ form, not the bare short link. This is what makes the scan
    // countable: the two URLs resolve to the same destination, but a request to
    // /q/<alias> is recorded with channel='qr' while the plain link is recorded as
    // a click. shortUrl already carries the link's own host, so a custom-domain
    // link encodes https://<domain>/q/<alias>.
    //
    // This sets the encoded value only. The destination is read back off this link
    // at save time; it is not put in `url`, so it cannot end up in
    // the destination_url column.
    setUrl(toScanUrl(link.shortUrl ?? ""));
    setTypedUrl(false);
    setLinkSearch("");
    setPickerOpen(false);
  };
  const clearLink = () => {
    setLinkId(undefined);
    setPickedLink(undefined);
  };
  // Set once the user types into the Link QR URL field. Distinguishes "hand-typed
  // URL" from "editing a dynamic record whose link id we were not given": the
  // link-created panel's record comes from the create response, which does not echo
  // link_id, and that code must stay dynamic rather than be rewritten as static.
  const [typedUrl, setTypedUrl] = useState(false);

  // Sync url when initialUrl changes (different link opens the sheet)
  const prevInitialUrl = useRef(initialUrl);
  if (initialUrl !== prevInitialUrl.current) {
    prevInitialUrl.current = initialUrl;
    setUrl(initialLink ? toScanUrl(initialLink.shortUrl) : (initialUrl ?? ""));
    setLinkId(initialLink?.id);
    setPickedLink(initialLink ?? undefined);
  }
  const [name, setName] = useState("");
  const [styles, setStyles] = useState<QRStyles>(DEFAULT_STYLES);

  // Rehydrate the whole builder when a different saved QR is opened for editing,
  // so the user sees the design they stored rather than the defaults. Compared by
  // id during render (not in an effect) to avoid a frame of stale UI.
  const prevEditId = useRef<string | undefined>(editQR?.id);
  if (editQR?.id !== prevEditId.current) {
    prevEditId.current = editQR?.id;
    if (editQR) {
      // Seed the encoded value, which is not the same as editQR.url
      //
      // For an attached code editQR.url is the destination, so seeding the preview from
      // it would make the code encode the destination directly. The QR would still scan
      // and still reach the right page, and scans would stop being counted:
      // a printed code that quietly reports nothing.
      //
      // qrEncodedUrl derives /q/<slug> from the record's link slug instead. That is also
      // correct for rows written before this split, where the column happens to hold the
      // scan URL already: same value either way.
      //
      // The initialUrl fallback covers a real gap rather than being defensive padding.
      // The QR create response does not echo link_id, short_code or alias, only the
      // design and the destination, so the record held by the link-created panel has no
      // linkId and cannot derive its own scan path. QRBox passes initialUrl for exactly
      // that case, built from the server's shortUrl, so it is the authoritative value
      // there. Without this the pencil on that panel would open the designer showing a
      // code that encodes the destination, and the file downloaded from it would not
      // count scans.
      //
      // Order matters: initialUrl before editQR.url, because editQR.url is the
      // destination now. It is only the right answer for a standalone code, where the
      // destination and the encoded value are the same thing.
      setUrl(
        editQR.linkId
          ? qrEncodedUrl(editQR)
          : (initialUrl || editQR.url || "")
      );
      setName(editQR.name ?? "");
      setLinkId(editQR.linkId || undefined);
      setPickedLink(undefined);
      setTypedUrl(false);
      setStyles(stylesFromRecord(editQR));
      setTab(editQR.type === "static" ? "standalone" : "link");
    } else {
      setUrl(initialLink ? toScanUrl(initialLink.shortUrl) : (initialUrl ?? ""));
      setName("");
      setLinkId(initialLink?.id);
      setPickedLink(initialLink ?? undefined);
      setTypedUrl(false);
      setStyles(DEFAULT_STYLES);
    }
  }
  // Attached mode seeds its design from the parent each time it opens, so reopening
  // the designer shows the design currently on the form rather than the defaults or
  // whatever was left behind last time. Compared during render, like the editQR
  // rehydrate above, to avoid a frame of stale UI.
  const prevOpen = useRef(open);
  if (open !== prevOpen.current) {
    prevOpen.current = open;
    if (open && attached) {
      setStyles(initialStyles ?? DEFAULT_STYLES);
      if (initialUrl) setUrl(initialUrl);
    }
    // Opened from a link row: start attached to that link every time, even if the
    // user detached it (typed a URL) the last time the dialog was open.
    if (open && !attached && !editQR && initialLink) {
      setTab("link");
      setUrl(toScanUrl(initialLink.shortUrl));
      setLinkId(initialLink.id);
      setPickedLink(initialLink);
      setTypedUrl(false);
    }
  }

  // Whether a save writes a standalone (static) code. See the mutation for why.
  const editingUnlinkedDynamic =
    !!editQR?.id && editQR.type !== "static" && !editQR.linkId && !typedUrl;
  const savesAsStandalone = tab === "standalone" || (!linkId && !editingUnlinkedDynamic);

  const [downloadFormat, setDownloadFormat] = useState("png");
  const [downloadSize, setDownloadSize] = useState("1024");
  // The download renders its own instance at the requested resolution, so nothing
  // needs a handle on the preview node. Logo input and style updates live in
  // QRStyleControls, which takes a patch and hands it back rather than owning any
  // style state.

  // Persist the QR to the workspace.
  //
  // Only `url` is required; a blank name must not turn "Save & Download" into a
  // PNG with no saved row. Typed to return void: create and update reply with
  // different shapes, and nothing downstream needs either body, while an inferred
  // union of the two promises does not type-check.
  const saveQR = useMutation<void, unknown, void>({
    mutationFn: async () => {
      if (!workspaceId) throw new Error("No active workspace");

      // destination_url is a destination, not the encoded value. In link mode `url` is
      // toScanUrl(shortUrl), our own /q/ path, so the destination is resolved by mode
      // instead:
      const picked = linkId && pickedLink?.id === linkId ? pickedLink : undefined;
      // A URL typed by hand in Link QR mode is not attached to any link, so it has no
      // redirect to track. Saving it as "dynamic" with no link_id produced a row the
      // list showed as Dynamic with a permanent 0 scans. It saves as standalone
      // (static), and the form says so under the URL field.
      const standalone = savesAsStandalone;
      const destinationForSave =
        standalone
          // The code encodes the destination directly, so they are the same.
          ? url.trim()
          : picked
            // Attached to a link we have in hand: its target is the destination.
            ? picked.originalUrl
            // Attached, but we only know the id, which happens when editing a saved
            // QR. undefined, not a guess: the update statement is `destination_url =
            // COALESCE($4, destination_url)`, so omitting the field leaves the stored
            // value alone, while the encoded URL would overwrite it with our own /q/
            // path.
            : undefined;

      const body: QRCodeWriteBody = {
        // Attach to the picked link so the list can resolve its short code + scans.
        link_id: standalone ? undefined : linkId,
        name: name.trim() || "Untitled QR",
        // A standalone QR encodes the destination directly, so scans can't be
        // tracked; a link-backed QR points at a short code that redirects.
        qr_type: standalone ? "static" : "dynamic",
        destination_url: destinationForSave,
        // Design fields come from the shared mapping, so this screen and the
        // create-link dialog write the same columns. Spelling them out per call site
        // is how dot_style and eye_style spent their whole existence being returned
        // by the API and written by nothing.
        ...qrDesignBody(styles),
      };
      // Editing a saved QR updates it in place. Without this branch "Edit" would
      // keep appending duplicates instead of changing the original.
      //
      // Saving an existing attached QR also repairs its destination_url in passing,
      // whenever the link is one of the ones on hand.
      if (editQR?.id) {
        await api.qr.update(editQR.id, body);
      } else {
        // create requires the field, unlike update. On this path linkId can only have
        // come from the picker, so `picked` is present and the fallback is belt and
        // braces.
        await api.qr.create({
          ...body,
          workspace_id: workspaceId,
          destination_url: destinationForSave ?? url.trim(),
        });
      }
      // A link-attached code is also what /api/qr/{shortCode} serves publicly and
      // what QR Studio opens with, so write the same design there. This is a
      // follow-up write: the QR record above is already saved, so a failure here
      // only warns. A plan refusal is ignored quietly (the save above would have
      // been refused first if the plan did not allow custom QR codes).
      if (!standalone && linkId) {
        const code =
          picked?.shortCode ||
          (initialLink?.id === linkId ? initialLink.shortCode : undefined) ||
          (editQR?.linkId === linkId ? editQR.shortCode : undefined);
        if (code) {
          try {
            await qrStudioApi.saveDesignQuiet(code, studioDesignFromBuilder(styles));
          } catch (err) {
            const msg = err instanceof Error && err.message ? err.message : "unknown error";
            toast.warning("QR saved, but its public image design could not be updated", { description: msg });
          }
        }
      }
    },
    onSuccess: () => {
      // The QR list caches under ["qr-codes", workspaceId] with a 60s staleTime,
      // so without this a saved QR stays invisible for up to a minute and looks
      // like it was never saved at all.
      queryClient.invalidateQueries({ queryKey: ["qr-codes"] });
      queryClient.invalidateQueries({ queryKey: ["qr-design"] });
      toast.success(editQR?.id ? "QR code updated" : "QR code saved to workspace");
    },
    onError: (err) => {
      // A 403 upgrade_required already opens the global upgrade modal from the
      // fetch wrapper, so don't stack a toast on top of it.
      if (isUpgradeRequired(err)) return;
      toast.error(
        err instanceof Error && err.message ? err.message : "Failed to save QR code"
      );
    },
  });

  /**
   * Renders the file from a fresh instance at the requested resolution, rather than
   * reading the node on screen. The preview canvas is capped at 200px for layout,
   * so a toDataURL() of it would ignore the Size field (128-4096), and the file is
   * meant for print.
   *
   * Asking the library for the file also means the export goes through the same
   * buildQROptions as the preview, so the two cannot drift.
   */
  const handleDownload = useCallback(async () => {
    // Clamp to the same bounds as the input. A blank or junk field parses to NaN,
    // and a NaN width makes the library render a zero-size image with no error.
    const parsed = parseInt(downloadSize, 10);
    const px = Number.isFinite(parsed) ? Math.min(4096, Math.max(128, parsed)) : 1024;
    const extension: DownloadFormat = (DOWNLOAD_FORMATS as readonly string[]).includes(downloadFormat)
      ? (downloadFormat as DownloadFormat)
      : "png";
    // JPEG has no transparency, so a transparent code would come out on black.
    // It is flattened onto white, as QR Studio's server render does.
    const fileStyles: QRStyles = extension === "jpeg" && styles.bgTransparent
      ? { ...styles, bgTransparent: false, bgColor: "#FFFFFF", bgGradient: null }
      : styles;

    try {
      const { default: QRCodeStyling } = await import("qr-code-styling");
      const instance = new QRCodeStyling(
        buildQROptions({
          value: url || "https://trims.app",
          size: px,
          styles: fileStyles,
          // The svg drawer is used for an svg download regardless of this, but
          // keeping them aligned avoids building a canvas that is never read.
          renderAs: extension === "svg" ? "svg" : "canvas",
        })
      );
      await instance.download({ name: name || "qr-code", extension });
    } catch {
      toast.error("Could not generate the file");
    }
  }, [downloadFormat, downloadSize, name, styles, url]);

  /** Copies a 1024px PNG of exactly what the preview shows. */
  const copyImage = useCallback(() => {
    if (typeof ClipboardItem === "undefined" || !navigator.clipboard?.write) {
      toast.error("This browser can't copy images. Use Download instead.");
      return;
    }
    // The clipboard item is created inside the click, holding a promise for the
    // image. Safari refuses the write once the render has been awaited first.
    const png = (async () => {
      const { default: QRCodeStyling } = await import("qr-code-styling");
      const instance = new QRCodeStyling(
        buildQROptions({ value: url || "https://trims.app", size: 1024, styles, renderAs: "canvas" })
      );
      const data = await instance.getRawData("png");
      if (!(data instanceof Blob)) throw new Error("No image");
      return data;
    })();
    navigator.clipboard
      .write([new ClipboardItem({ "image/png": png })])
      .then(() => toast.success("QR image copied"))
      .catch(() => toast.error("Couldn't copy the image. Use Download instead."));
  }, [styles, url]);

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      {children ? (
        <DialogTrigger asChild>
          {children}
        </DialogTrigger>
      ) : controlledOpen === undefined ? (
        <DialogTrigger asChild>
          <Button size="sm" className="gap-1.5 bg-primary text-primary-foreground hover:bg-primary/90 font-medium">
            <IconPlus className="h-3.5 w-3.5" /> Generate QR
          </Button>
        </DialogTrigger>
      ) : null}
      {/* Three columns: source, style, output.
          Every design option is on the style column at once (presets, colours,
          shapes, corners and the logo) with nothing behind tabs, so the card is
          wide: up to 1180px, and 94vh tall. The output column stays pinned while the
          style column scrolls, so the preview is beside every control that changes
          it. Below 1024px the side columns narrow again to leave the middle room. */}
      <DialogContent className="w-[calc(100%-1.5rem)] rounded-2xl sm:max-w-[1180px] sm:rounded-xl max-h-[94vh] overflow-y-auto scrollbar-thin bg-[var(--bg-base)] border-[var(--border-subtle)]">
        <DialogHeader className="text-left">
          <DialogTitle className="text-[16px] font-semibold tracking-tight">
            {attached ? "Design QR code" : editQR ? "Customize QR code" : "Create QR code"}
          </DialogTitle>
          {/* No description line. It said "Design and download a customized QR code",
              which is the title restated: 18px of height spent on nothing, in a
              dialog whose whole problem was height. DialogDescription is still
              rendered for screen readers via sr-only so the dialog keeps its
              accessible description. */}
          <DialogDescription className="sr-only">
            Design a QR code with presets, shapes, colours, a logo and error correction, then download it as PNG, SVG, WebP or JPEG.
          </DialogDescription>
        </DialogHeader>

        {/* Phone: the preview is pinned to the top of the dialog while the controls scroll beneath
            it, so every change is visible as it is made. */}
        {!isDesktop && (
          <div className="sticky top-0 z-10 -mx-6 mt-3 border-b border-[var(--border-subtle)] bg-[var(--bg-base)] px-6 py-3">
            <div className="flex justify-center">
              <div className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] p-2" style={qrSurfaceStyle(styles)}>
                <StyledQR value={url || "https://trims.app"} size={128} styles={styles} />
              </div>
            </div>
            <div className="mt-2 text-center">
              <QRContrastNote styles={styles} />
            </div>
          </div>
        )}

        {/* Three columns on desktop, one stacked column on mobile.
            Source, style, output: read left to right, and the preview is beside the
            controls that change it rather than above them. Scrolling past the preview
            to reach a colour picker, then back up to see the result, was the actual
            complaint.
            Mobile stays stacked and unchanged. Three columns at 380px wide would make
            all three useless. */}
        {/* Two tracks in attached mode instead of three: with the source column gone
            there is nothing to put in the first one, and leaving it in place would
            leave a 204px hole down the left of the dialog. */}
        <div className={cn(
          "mt-4 grid gap-x-5 gap-y-4",
          attached
            ? "md:grid-cols-[minmax(0,1fr)_200px] lg:grid-cols-[minmax(0,1fr)_272px]"
            : "md:grid-cols-[200px_minmax(0,1fr)_200px] lg:grid-cols-[232px_minmax(0,1fr)_272px]",
        )}>
          {/* 1. Source: what the code points at */}
          {!attached && (
          <div className="min-w-0 space-y-3">
          {/* Bulk work lives on the QR list, which exports a ZIP, so there is no
              bulk tab here. */}
          <Tabs value={tab} onValueChange={setTab}>
            <TabsList className="w-full grid grid-cols-2 bg-secondary/50 h-8">
              <TabsTrigger value="link" className="text-xs">Link QR</TabsTrigger>
              <TabsTrigger value="standalone" className="text-xs">Standalone</TabsTrigger>
            </TabsList>

            <TabsContent value="link" className="space-y-2.5 mt-3">
              <div className="space-y-1.5">
                <Label className="text-xs">Select existing link</Label>
                {linkId ? (
                  // The attached link. Shown as a chip rather than inside the search box
                  // so it is obvious the code is bound to it, and what detaches it.
                  <div className="flex h-8 items-center gap-1.5 rounded-md border border-[var(--brand-border)] bg-[var(--brand-subtle)] pl-2 pr-1 text-[12px]">
                    <IconLink className="h-3.5 w-3.5 shrink-0 text-[var(--brand)]" />
                    <span className="min-w-0 flex-1 truncate font-mono text-[var(--text-100)]">
                      {pickedLink?.id === linkId
                        ? linkSlugPath(pickedLink)
                        : editQR?.linkId === linkId
                          ? linkSlugPath({ alias: editQR.linkSlug, shortCode: editQR.shortCode })
                          : "Linked"}
                    </span>
                    <button
                      type="button"
                      onClick={clearLink}
                      aria-label="Detach link"
                      className="flex h-6 w-6 shrink-0 items-center justify-center rounded text-[var(--text-300)] hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)]"
                    >
                      <IconX className="h-3.5 w-3.5" />
                    </button>
                  </div>
                ) : (
                  <div className="relative">
                    <IconSearch className="absolute left-2.5 top-2 h-4 w-4 text-muted-foreground" />
                    <Input
                      className="pl-8 h-8 text-[12px]"
                      placeholder="Search links..."
                      value={linkSearch}
                      onFocus={() => setPickerOpen(true)}
                      onBlur={() => setPickerOpen(false)}
                      onChange={(e) => { setLinkSearch(e.target.value); setPickerOpen(true); }}
                      aria-label="Search links"
                    />
                    {pickerOpen && (
                      <div
                        role="listbox"
                        className="absolute left-0 right-0 top-9 z-20 max-h-48 overflow-y-auto rounded-md border border-[var(--border-default)] bg-[var(--bg-elevated)] py-1 shadow-lg scrollbar-thin"
                      >
                        {linksFetching && links.length === 0 ? (
                          <p className="px-2 py-1.5 text-[12px] text-muted-foreground">Searching…</p>
                        ) : links.length === 0 ? (
                          <p className="px-2 py-1.5 text-[12px] text-muted-foreground">No links found</p>
                        ) : (
                          links.map((link) => (
                            <button
                              key={link.id}
                              type="button"
                              role="option"
                              aria-selected={false}
                              // mousedown, not click: the input's blur closes the list
                              // before a click would land.
                              onMouseDown={(e) => { e.preventDefault(); selectLink(link); }}
                              className="block w-full px-2 py-1.5 text-left hover:bg-[var(--bg-overlay)]"
                            >
                              <span className="block truncate font-mono text-[12px] text-[var(--text-100)]">
                                {link.domain ? `${link.domain}` : ""}{linkSlugPath(link)}
                              </span>
                              <span className="block truncate text-[11px] text-muted-foreground">{link.originalUrl}</span>
                            </button>
                          ))
                        )}
                      </div>
                    )}
                  </div>
                )}
              </div>
              <div className="space-y-1.5">
                <Label className="text-xs">Or enter URL directly</Label>
                <div className="relative">
                  <IconLink className="absolute left-2.5 top-2 h-4 w-4 text-muted-foreground" />
                  <Input className="pl-8 h-8 text-[12px]" placeholder="https://trims.app/your-link"
                    value={url}
                    onChange={e => {
                      // Typing a URL by hand detaches it from the picked link, so
                      // the stale link_id must not ride along on the save.
                      clearLink();
                      setTypedUrl(true);
                      setUrl(e.target.value);
                    }} />
                </div>
                {savesAsStandalone && url.trim() && (
                  <p className="text-[11px] leading-snug text-[#F59E0B]">
                    Not one of your links, so this saves as a standalone (static) QR. Scans
                    won&apos;t be tracked. Pick a link above to track them.
                  </p>
                )}
              </div>
            </TabsContent>

            <TabsContent value="standalone" className="space-y-2 mt-3">
              <div className="space-y-1.5">
                <Label className="text-xs">Destination URL</Label>
                <div className="relative">
                  <IconLink className="absolute left-2.5 top-2 h-4 w-4 text-muted-foreground" />
                  <Input className="pl-8 h-8 text-[12px]" placeholder="https://example.com"
                    value={url} onChange={e => setUrl(e.target.value)} />
                </div>
                <p className="text-[11px] text-muted-foreground">Direct URL, no redirect tracking.</p>
              </div>
            </TabsContent>
          </Tabs>

          {/* QR Name */}
          <div className="space-y-1.5">
            <Label className="text-xs">QR code name</Label>
            <Input className="h-8 text-[12px]" placeholder="Product Landing Page" value={name} onChange={e => setName(e.target.value)} />
          </div>
          </div>
          )}

          {/* 2. Style: how it looks
              The tallest column, so it gets the flexible middle track. Separators
              are gone: columns already separate these groups, and a horizontal rule
              inside a column only adds height. */}
          <div className={cn(
            "min-w-0 space-y-2.5",
            // Only a right-hand rule in attached mode: there is no column to its left
            // to separate it from, and a border floating against the dialog padding
            // reads as a mistake.
            attached
              ? "md:border-r md:border-[var(--border-subtle)] md:pr-5"
              : "md:border-x md:border-[var(--border-subtle)] md:px-5",
          )}>
            {/* Every design option on one column: presets, brand logo, colours, gradient, pattern,
                corners, shape, error correction, margin and logo. The panel is shared with the
                create-link dialog (attached mode) through this same component, so a style set on one
                screen is honoured on the other. */}
            <QRDesignPanel
              value={url || "https://trims.app"}
              styles={styles}
              onChange={(patch) => setStyles(prev => ({ ...prev, ...patch }))}
            />
          </div>
          {/* 3. Output: what you get
              The preview and the download settings. Pinned while the style column
              scrolls, so a change is visible without moving. On a phone the preview
              is pinned to the top instead (above). */}
          <div className="space-y-3 md:sticky md:top-0 md:self-start">
            {isDesktop && (
            <div className="space-y-1.5">
              <Label className="text-[11px] font-semibold uppercase tracking-[0.08em] text-[var(--text-300)]">Preview</Label>
              {/* Preview surface is the page background, not --brand (near-black in light mode), so
                  the preview shows what you are about to export, without a frame the file would not
                  have. */}
              <div className="flex items-center justify-center rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-base)] p-3">
                {/* 232px on a wide card, 156px when the columns narrow. The download
                    is what needs resolution, and that is its own field below.
                    A transparent code sits on a checkerboard, so it does not pass
                    for a white one. */}
                <div style={styles.bgTransparent ? qrSurfaceStyle(styles) : undefined}>
                  <StyledQR
                    value={url || "https://trims.app"}
                    size={isWide ? 232 : 156}
                    styles={styles}
                  />
                </div>
              </div>
              <QRContrastNote styles={styles} />
            </div>
            )}

            {/* Hidden in attached mode. The link does not exist yet, so this code
                encodes a placeholder slug and any file taken from here would be a
                printed QR that resolves to nothing. Download lives on the panel that
                appears after the link is created, where the URL is real. */}
            {!attached && (
            <div className="space-y-1.5">
              <Label className="text-[11px] font-semibold uppercase tracking-[0.08em] text-[var(--text-300)]">Download</Label>
              <div className="grid grid-cols-2 gap-2">
                <Select value={downloadFormat} onValueChange={setDownloadFormat}>
                  <SelectTrigger className="h-8 text-[12px]" aria-label="Download format"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="png">PNG</SelectItem>
                    <SelectItem value="svg">SVG</SelectItem>
                    <SelectItem value="webp">WebP</SelectItem>
                    <SelectItem value="jpeg">JPEG</SelectItem>
                  </SelectContent>
                </Select>
                <Input className="h-8 text-[12px]" type="number" min={128} max={4096} value={downloadSize}
                  onChange={e => setDownloadSize(e.target.value)} title="Size in pixels" aria-label="Size in pixels" />
              </div>
              <p className="text-[11px] text-muted-foreground">
                {downloadFormat === "svg"
                  ? "SVG scales to any size."
                  : downloadFormat === "jpeg" && styles.bgTransparent
                    ? "Pixels. JPEG has no transparency, so it gets a white background."
                    : "Pixels."}
              </p>
              <Button type="button" variant="outline" size="sm" className="h-8 w-full gap-1.5 text-[12px]" onClick={copyImage}>
                <IconCopy className="h-3.5 w-3.5" /> Copy image
              </Button>
            </div>
            )}
          </div>
        </div>

        <DialogFooter className="mt-4 gap-2 border-t border-[var(--border-subtle)] pt-4">
          <Button variant="outline" size="sm" className="h-10 sm:h-8" onClick={() => setOpen(false)}>Cancel</Button>

          {/* Attached mode has one action: take the design back to the form. No save
              and no download, because there is no link yet to attach a record to and
              no real URL to encode into a file. */}
          {attached ? (
            <Button size="sm" className="h-10 sm:h-8 bg-primary text-primary-foreground hover:bg-primary/90 font-medium"
              onClick={() => { onApply?.(styles); setOpen(false); }}>
              Use this design
            </Button>
          ) : (
          <>
          <Button
            variant="outline"
            size="sm"
            className="h-10 sm:h-8 font-medium gap-1.5"
            disabled={saveQR.isPending}
            title={editQR?.id ? "Update the saved QR code and download it" : "Save the QR code to your workspace and download it"}
            onClick={async () => {
              if (!url.trim()) {
                toast.error("Pick a link or enter a URL before saving");
                return;
              }
              if (!workspaceId) {
                toast.error("No active workspace: reload and try again");
                return;
              }
              // Download after the result is known so the toasts don't contradict
              // each other. Other failures still download (the file is valid either
              // way), but a plan refusal does not: the upgrade modal is the answer,
              // and handing over the Pro-styled file anyway would bypass the gate.
              try {
                await saveQR.mutateAsync();
              } catch (err) {
                /* onError already surfaced the reason */
                if (isUpgradeRequired(err)) return;
              }
              handleDownload();
            }}
          >
            <IconDownload className="h-4 w-4" />
            {saveQR.isPending
              ? "Saving…"
              : editQR?.id
                ? "Update & Download"
                : "Save & Download"}
          </Button>
          <Button size="sm" className="h-10 sm:h-8 bg-primary text-primary-foreground hover:bg-primary/90 font-medium gap-1.5" onClick={handleDownload}>
            <IconDownload className="h-4 w-4" /> Download {downloadFormat.toUpperCase()}
          </Button>
          </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
