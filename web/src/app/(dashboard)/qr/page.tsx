"use client";

import { useState, useEffect, useRef, useCallback, useMemo } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { motion, AnimatePresence } from "framer-motion";
// date-fns is not imported here. formatDistanceToNow produced unbounded
// strings in a fixed-width column; compactAge bounds them.
import { compactAge } from "@/lib/relative-time";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem,
  DropdownMenuSeparator, DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Tooltip, TooltipContent, TooltipProvider, TooltipTrigger,
} from "@/components/ui/tooltip";
import {
  Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle,
} from "@/components/ui/dialog";
import dynamic from "next/dynamic";
import { ConfirmationDialog } from "@/components/shared/confirmation-dialog";
import { QRBuilder } from "@/components/qr/qr-builder";
import { StyledQR } from "@/components/qr/styled-qr";
import { buildQROptions, qrSurfaceStyle, stylesFromRecord } from "@/components/qr/qr-style";
import { api, type QRCodeRecord } from "@/lib/api";
import { useAppStore } from "@/lib/store";
import { attachedLinkSlug, qrEncodedUrl, qrTargetUrl } from "@/lib/link-slug";
import { useFeature } from "@/lib/hooks/use-plan-features";
import { useMediaQuery } from "@/lib/hooks/use-media-query";
import { ProBadge, useUpgrade } from "@/components/billing/premium-lock";
import { cn } from "@/lib/utils";
import {
  IconChartBar, IconCheck, IconClick, IconCopy, IconCornerDownRight, IconDots,
  IconDownload, IconLayoutGrid, IconLayoutList, IconLink, IconPencil, IconPlus,
  IconQrcode, IconSearch, IconShare, IconTrash, IconX,
} from "@tabler/icons-react";

// Scan analytics for one link-attached code: scans next to clicks, devices, a daily
// series and a map. Opens from a code's details here, loaded on demand because it
// brings the map.
const QRScanAnalytics = dynamic(
  () => import("@/components/qr-studio/qr-scan-analytics").then((m) => m.QRScanAnalytics),
  { loading: () => <div className="h-64 rounded-[var(--r-md)] bg-[var(--bg-overlay)] shimmer" /> },
);

// Tiny inline QR preview
/**
 * The size the thumbnail is rendered at, which is not the size it is displayed at.
 *
 * qr-code-styling measures its canvas in pixels but lays the code out in modules, and
 * QRSVG.drawDots opens with:
 *
 *     if (n > width || n > height) throw "The canvas is too small.";
 *
 * A canvas as small as the tile (28px) gives a blank tile in two ways:
 *
 *   1. Too many modules. A 7-character slug in a /q/ scan URL needs 29, so
 *      drawDots throws after drawQR has already drawn the background: the
 *      background rect is there and the code is not.
 *
 *   2. Zero dot size. A 5-character slug needs 25 modules and does not throw,
 *      but the quiet zone leaves 24px for 25 modules and the library floors
 *      that ratio, so every module is drawn as a rect of width 0.
 *
 * Either way the output is a clean empty square that looks like a working QR on a white
 * background, and nothing reports it: the constructor starts drawQR without awaiting it,
 * so case 1 is only an unhandled promise rejection and case 2 is silent.
 * scripts/check-qr-thumb-size.mjs measures both against the real generator and asserts
 * 28px reproduces them while this size clears them.
 *
 * Why 256 and not 32: module count grows with the URL, with the error-correction level (a
 * code stored at H rather than M jumps several versions) and with a custom domain origin.
 * 256 clears every QR version this could produce, and it costs nothing: the SVG's node
 * count depends on the module count, not the pixel size.
 *
 * Displaying it small is then pure CSS, and lossless because the library sets a viewBox on
 * the SVG.
 */
const QR_THUMB_RENDER_SIZE = 256;

/** Desktop list/grid choice, per browser. Versioned so a future change cannot misread it. */
const QR_VIEW_KEY = "trims.qr.view.v1";

// compactAge moved to src/lib/relative-time.ts, which explains why it exists. The links
// table has the identical fixed-width Created column and had the identical overflow bug,
// so the two now share one implementation instead of one of them drifting back.

/**
 * Row thumbnail. Draws the code's actual saved design, so a gradient code, a logo'd
 * code and a plain one look different in the list. Rendered as SVG rather than canvas
 * so it stays crisp when scaled down to the tile.
 *
 * The tile background follows the code's own background colour, not --brand, which is
 * near-black in light mode and would make every white code look framed.
 */
function QRPreview({ qr }: { qr: QRCodeRecord }) {
  const styles = stylesFromRecord(qr);
  // qrEncodedUrl, not qrTargetUrl: the image has to encode the /q/ scan path so a scan
  // is recorded as a scan, and so this is a picture of the file you would download.
  //
  // Colours come from stylesFromRecord, which is the same mapping the builder previews
  // with and the same one the download and the ZIP export use. So this tile is the code's
  // own foreground, background, gradient and module shape, not a monochrome stand-in.
  return (
    <div
      className="flex h-11 w-11 shrink-0 items-center justify-center overflow-hidden rounded-[10px] border border-[var(--border-subtle)] p-[4px] shadow-sm"
      style={qrSurfaceStyle(styles)}
    >
      <StyledQR
        value={qrEncodedUrl(qr)}
        size={QR_THUMB_RENDER_SIZE}
        styles={styles}
        renderAs="svg"
        // The box is 36px; the SVG inside is 256 and is scaled down by these rules. The
        // child selector is needed because the library appends the <svg> itself, with its
        // own width and height attributes, which CSS overrides.
        className="flex h-9 w-9 items-center justify-center [&>svg]:block [&>svg]:h-full [&>svg]:w-full"
      />
    </div>
  );
}

/** a URL as people read it: no scheme, no leading "www.", no trailing slash. */
function readableUrl(url: string): string {
  return url.replace(/^https?:\/\//i, "").replace(/^www\./i, "").replace(/\/$/, "");
}

/** Marks a code tied to a short link, with what that means on hover. */
function DynamicBadge() {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span className="shrink-0 whitespace-nowrap rounded-full border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-2 py-px text-[11px] font-medium text-[var(--text-300)]">
          Dynamic
        </span>
      </TooltipTrigger>
      <TooltipContent>Tied to a short link: scans are counted, and you can change where it goes.</TooltipContent>
    </Tooltip>
  );
}

/** The scan count as a quiet pill, the way the Links page shows clicks. */
function ScansPill({ scans }: { scans: number }) {
  return (
    <span className="inline-flex h-7 items-center gap-1.5 whitespace-nowrap rounded-full border border-[var(--border-subtle)] bg-[var(--bg-base)] px-2.5 text-[12px] text-[var(--text-300)]">
      <IconQrcode size={13} stroke={1.75} className="shrink-0" aria-hidden />
      <span className="font-semibold tabular-nums text-[var(--text-100)]">{scans.toLocaleString()}</span>
      <span>{scans === 1 ? "scan" : "scans"}</span>
    </span>
  );
}

/** A safe file name for a code's image: its name, else its slug, else "qr-code". */
function qrFileBase(qr: QRCodeRecord): string {
  return (
    (qr.name || attachedLinkSlug(qr) || "qr-code")
      .replace(/[^a-z0-9]+/gi, "-")
      .replace(/^-+|-+$/g, "")
      .toLowerCase() || "qr-code"
  );
}

/**
 * Whether this browser can hand an image to the system share sheet (Web Share with
 * files: iOS and Android, Chrome on Windows). Probed once on mount; false on the
 * server and wherever only text can be shared.
 */
function useCanShareFiles(): boolean {
  const [can, setCan] = useState(false);
  useEffect(() => {
    try {
      const probe = new File([new Blob()], "probe.png", { type: "image/png" });
      setCan(typeof navigator.canShare === "function" && navigator.canShare({ files: [probe] }));
    } catch {
      setCan(false);
    }
  }, []);
  return can;
}

/**
 * The row and card menu. One component so the list and the grid cannot drift apart.
 *
 * Clicks and keys are stopped at the menu content. The content is portalled, but React
 * still bubbles its events up the component tree, into the row or card, whose own
 * handler opens the detail dialog; "Copy scan URL" would otherwise open the dialog
 * too.
 */
function QRActionsMenu({
  qr, canQR, onEdit, onDownload, onDelete, className,
}: {
  qr: QRCodeRecord;
  canQR: boolean;
  onEdit: (qr: QRCodeRecord) => void;
  onDownload: (qr: QRCodeRecord) => void;
  onDelete: (id: string) => void;
  className?: string;
}) {
  const scanUrl = qrEncodedUrl(qr);
  const linkUrl = qrTargetUrl(qr);
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          aria-label="More actions"
          onClick={(e) => e.stopPropagation()}
          onKeyDown={(e) => e.stopPropagation()}
          className={cn(
            "flex items-center justify-center rounded-[var(--r-sm)] text-[var(--text-300)] transition-colors hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)]",
            className,
          )}
        >
          <IconDots size={15} stroke={1.5} />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align="end"
        className="w-48 bg-[var(--bg-elevated)] border-[var(--border-default)]"
        onClick={(e) => e.stopPropagation()}
        onKeyDown={(e) => e.stopPropagation()}
      >
        {/* A deleted link's code is dead: no edit, copy or download, only delete. */}
        {!qr.linkDeleted && (
          <>
            <DropdownMenuItem className="gap-2 text-[13px] text-[var(--text-200)] cursor-pointer md:text-[12px]"
              onClick={() => onEdit(qr)}>
              <IconPencil size={14} stroke={1.5} /> Edit / Customize
              {!canQR && <ProBadge className="ml-auto" />}
            </DropdownMenuItem>
            <DropdownMenuItem className="gap-2 text-[13px] text-[var(--text-200)] cursor-pointer md:text-[12px]"
              onClick={() => navigator.clipboard.writeText(scanUrl).then(() => toast.success("Scan URL copied"))}>
              <IconCopy size={14} stroke={1.5} /> Copy scan URL
            </DropdownMenuItem>
            {/* The plain short link, for anywhere that is not a printed code. Kept as a
                separate item: /q/ is what separates scans from clicks, so putting it in a
                tweet would file every web click as a scan. */}
            <DropdownMenuItem className="gap-2 text-[13px] text-[var(--text-200)] cursor-pointer md:text-[12px]"
              onClick={() => navigator.clipboard.writeText(linkUrl).then(() => toast.success("Link URL copied"))}>
              <IconLink size={14} stroke={1.5} /> Copy link URL
            </DropdownMenuItem>
            <DropdownMenuItem className="gap-2 text-[13px] text-[var(--text-200)] cursor-pointer md:text-[12px]"
              onClick={() => onDownload(qr)}>
              <IconDownload size={14} stroke={1.5} /> Download PNG
            </DropdownMenuItem>
            <DropdownMenuSeparator className="bg-[var(--border-subtle)]" />
          </>
        )}
        <DropdownMenuItem className="gap-2 text-[13px] text-[var(--danger)] cursor-pointer md:text-[12px]"
          onClick={() => onDelete(qr.id)}>
          <IconTrash size={14} stroke={1.5} /> Delete
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/**
 * One code as a card: the design large enough to recognise, then its name, scan path
 * and numbers.
 *
 * This is the phone layout, and an option on desktop. A QR code is a picture people
 * tell apart by its look (the colours, the logo, the shape) and the list's 34px
 * thumbnail cannot show any of that. On a phone the list row also had to squeeze a
 * checkbox, the thumbnail, a name, a badge, a path, a count, an age and a menu into
 * one line.
 */
function QRGridCard({
  qr, index, selected, onToggleSelect, onOpen, menu,
}: {
  qr: QRCodeRecord;
  index: number;
  selected: boolean;
  onToggleSelect: (id: string) => void;
  onOpen: (qr: QRCodeRecord) => void;
  menu: React.ReactNode;
}) {
  const styles = stylesFromRecord(qr);
  const slug = attachedLinkSlug(qr);
  const scans = qr.scans ?? 0;
  return (
    <motion.div
      initial={{ opacity: 0, y: 4 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ delay: Math.min(index * 0.03, 0.2), duration: 0.18 }}
      className="min-w-0"
    >
      <div
        role="button"
        tabIndex={0}
        aria-label={`Open ${qr.name || "QR code"}`}
        onClick={() => onOpen(qr)}
        onKeyDown={(e) => {
          if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            onOpen(qr);
          }
        }}
        className={cn(
          "group relative flex h-full cursor-pointer flex-col overflow-hidden rounded-[var(--r-lg)] border bg-[var(--bg-elevated)] transition-[border-color,box-shadow] duration-150",
          "hover:shadow-[0_2px_12px_rgba(0,0,0,0.06)]",
          "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand)]",
          selected
            ? "border-[var(--brand)] ring-1 ring-[var(--brand)]"
            : "border-[var(--border-subtle)] hover:border-[var(--border-default)]",
        )}
      >
        {/* The code, on its own background colour so the card shows the real file. */}
        <div className="relative border-b border-[var(--border-subtle)] p-3" style={qrSurfaceStyle(styles)}>
          <StyledQR
            value={qrEncodedUrl(qr)}
            size={QR_THUMB_RENDER_SIZE}
            styles={styles}
            renderAs="svg"
            className={cn(
              "mx-auto aspect-square w-full max-w-[176px] [&>svg]:block [&>svg]:h-full [&>svg]:w-full",
              qr.linkDeleted && "opacity-40",
            )}
          />
          {/* Select. Always shown on a phone, where there is no hover; on desktop it
              appears on hover and stays once ticked. */}
          <button
            type="button"
            onClick={(e) => { e.stopPropagation(); onToggleSelect(qr.id); }}
            onKeyDown={(e) => e.stopPropagation()}
            aria-pressed={selected}
            aria-label={selected ? `Deselect ${qr.name || "QR code"}` : `Select ${qr.name || "QR code"}`}
            className={cn(
              "absolute left-2 top-2 flex h-7 w-7 items-center justify-center rounded-full border shadow-sm transition-all",
              "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--brand)]",
              selected
                ? "border-[var(--brand)] bg-[var(--brand)] text-[var(--brand-ink)]"
                : "border-[var(--border-default)] bg-[var(--bg-elevated)] text-transparent md:opacity-0 md:group-hover:opacity-100 md:focus-visible:opacity-100",
            )}
          >
            <IconCheck size={14} stroke={2.5} />
          </button>
        </div>

        <div className="flex min-w-0 flex-1 items-start gap-1 p-3 pr-1.5">
          <div className="min-w-0 flex-1">
            <p className="truncate text-[13.5px] font-semibold text-[var(--text-100)]">{qr.name || "Untitled"}</p>
            <p className="mt-0.5 flex min-w-0 items-center gap-1 text-[12px] text-[var(--text-400)]">
              <IconCornerDownRight size={12} stroke={1.5} className="shrink-0" aria-hidden />
              <span className="truncate">{slug ? `/q/${slug}` : "Standalone"}</span>
            </p>
            {qr.linkDeleted ? (
              <div className="mt-1.5"><LinkDeletedBadge /></div>
            ) : (
              <p className="mt-1.5 flex min-w-0 items-center gap-1 text-[12px] text-[var(--text-300)]">
                <span className="font-semibold tabular-nums text-[var(--text-100)]">{scans.toLocaleString()}</span>
                <span>{scans === 1 ? "scan" : "scans"}</span>
                <span aria-hidden>·</span>
                <span className="truncate" title={new Date(qr.createdAt).toLocaleString()}>{compactAge(qr.createdAt)}</span>
              </p>
            )}
          </div>
          {menu}
        </div>
      </div>
    </motion.div>
  );
}

function QRGridSkeleton() {
  return (
    <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4 xl:grid-cols-5">
      {Array.from({ length: 4 }).map((_, i) => (
        <div key={i} className="overflow-hidden rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)]">
          <div className="p-3"><div className="mx-auto aspect-square w-full max-w-[176px] rounded-md bg-[var(--bg-overlay)] shimmer" /></div>
          <div className="space-y-2 border-t border-[var(--border-subtle)] p-3">
            <div className="h-3.5 w-3/4 rounded bg-[var(--bg-overlay)] shimmer" />
            <div className="h-3 w-1/2 rounded bg-[var(--bg-overlay)] shimmer" />
          </div>
        </div>
      ))}
    </div>
  );
}

/**
 * Selection actions, floating above the content like the Links page's bar, so on a phone
 * ticking a code does not push the whole list down.
 *
 * Positioned by the outer, static wrapper; only the inner element animates. framer-motion
 * writes an inline transform, which would wipe out a translate-based centring class.
 */
function QRBulkBar({
  count, exporting, onExport, onDelete, onClear,
}: {
  count: number;
  exporting: boolean;
  onExport: () => void;
  onDelete: () => void;
  onClear: () => void;
}) {
  return (
    <div className="pointer-events-none fixed inset-x-3 bottom-20 z-50 flex justify-center md:inset-x-0 md:bottom-6">
      <AnimatePresence>
        {count > 0 && (
          <motion.div
            initial={{ opacity: 0, y: 8 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0, y: 8 }}
            className="pointer-events-auto w-full md:w-auto"
          >
            <div className="flex items-center justify-between gap-2 rounded-xl border border-[var(--border-default)] bg-[var(--bg-elevated)] px-3 py-2 shadow-xl md:gap-4 md:px-4">
              <span className="text-[13px] font-semibold tabular-nums text-[var(--text-100)]">{count} selected</span>
              <div className="flex items-center gap-1.5">
                <Button variant="outline" size="sm" className="h-9 gap-1.5 text-[12px] md:h-8" disabled={exporting} onClick={onExport}>
                  <IconDownload size={14} stroke={1.5} /> {exporting ? "Exporting…" : "Export ZIP"}
                </Button>
                <Button
                  variant="ghost"
                  size="sm"
                  className="h-9 gap-1.5 text-[12px] text-[var(--danger)] hover:bg-red-500/10 hover:text-[var(--danger)] md:h-8"
                  onClick={onDelete}
                >
                  <IconTrash size={14} stroke={1.5} /> Delete
                </Button>
                <button
                  type="button"
                  onClick={onClear}
                  aria-label="Clear selection"
                  className="rounded-md p-2 text-[var(--text-300)] transition-colors hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)]"
                >
                  <IconX size={14} stroke={1.5} />
                </button>
              </div>
            </div>
          </motion.div>
        )}
      </AnimatePresence>
    </div>
  );
}

/**
 * The full-size view of one code: what it looks like, where it points, and both URLs.
 *
 * The list can only ever be a hint. At 34px a gradient reads as a smudge and a logo is a
 * grey dot, and the row shows the scan URL but not the destination, which is the one thing
 * a person checking a printed code wants to confirm. Opening the builder to see it
 * is the wrong tool: that is an editor, it loads a form, and it invites accidental edits on
 * what was meant to be a glance.
 *
 * The destination is not on the QR record for an attached code. `url` holds
 * qr_codes.destination_url, which is only populated for a standalone QR; a dynamic code
 * attached to a link resolves through the link, and the link's target lives on the link.
 * So it is fetched on demand, and only when the dialog is open: putting it in the
 * list query would mean one request per row for something nobody had asked to see.
 */
function QRDetailDialog({
  qr,
  open,
  onOpenChange,
  onEdit,
  onDownload,
  onDelete,
  canEdit = true,
}: {
  qr: QRCodeRecord | null;
  open: boolean;
  onOpenChange: (v: boolean) => void;
  onEdit: (qr: QRCodeRecord) => void;
  onDownload: (qr: QRCodeRecord) => void;
  onDelete: (qr: QRCodeRecord) => void;
  /** False on plans without qr_code: Edit becomes an upgrade prompt. */
  canEdit?: boolean;
}) {
  const styles = qr ? stylesFromRecord(qr) : null;
  const scanUrl = qr ? qrEncodedUrl(qr) : "";
  const linkUrl = qr ? qrTargetUrl(qr) : "";
  // Held apart from `qr`: this dialog closes before the analytics one opens (two
  // stacked modals hide each other), and `qr` is cleared when it closes.
  const [scansFor, setScansFor] = useState<{ code: string; name: string } | null>(null);

  // Resolving the destination, and why qr.url is not it.
  //
  // For a link-backed QR, qr.url is not a destination. It is qr_codes.destination_url, and
  // in link mode the builder's URL field holds toScanUrl(link.shortUrl), so that column can
  // hold our own /q/ path. Preferring qr.url would show a code's own scan URL as its
  // destination.
  //
  // So the rule is by kind, not by which field happens to be non-empty:
  //   attached (linkId)  -> the destination belongs to the link; ask the link, ignore qr.url
  //   standalone (no linkId) -> the code encodes the destination directly, so qr.url is it
  //
  // This also handles rows already stored with a scan URL in that column, without a
  // migration. Nothing reads that column as a destination for attached codes.
  const isAttached = Boolean(qr?.linkId);
  // A deleted link has nothing to look up; the request would only 404.
  const needsLookup = Boolean(open && isAttached && !qr?.linkDeleted);
  const linkQuery = useQuery({
    queryKey: ["qr-detail-link", qr?.linkId],
    queryFn: () => api.links.detail(qr!.linkId!),
    enabled: needsLookup,
    staleTime: 60_000,
  });

  // isError is handled separately from "no value". Collapsing the two would report a failed
  // request as "this link has no destination", which is a confident statement about data we
  // never received.
  const destination = qr?.linkDeleted
    ? "Link deleted"
    : isAttached
    ? (linkQuery.data?.originalUrl ??
       (linkQuery.isLoading ? "Loading..." : linkQuery.isError ? "Could not load" : ""))
    : (qr?.url ?? "");

  // Share the image
  //
  // On a phone the usual next step after checking a code is sending it to someone, and
  // Download only drops a file in the gallery. Where the system share sheet accepts
  // files, the PNG goes straight to WhatsApp, Mail or AirDrop.
  //
  // The file is built when the dialog opens, not on tap. Safari only lets share() run
  // inside the tap that asked for it, and rendering a 1024px PNG first can outlast that
  // window: the sheet then refuses to open.
  //
  // It is the image, never the /q/ URL as text: pasted into a chat, every tap on that
  // URL would be counted as a QR scan.
  const canShareFiles = useCanShareFiles();
  const [shareFile, setShareFile] = useState<File | null>(null);
  useEffect(() => {
    setShareFile(null);
    if (!open || !qr || qr.linkDeleted || !canShareFiles) return;
    let cancelled = false;
    (async () => {
      try {
        const { default: QRCodeStyling } = await import("qr-code-styling");
        const instance = new QRCodeStyling(
          buildQROptions({ value: qrEncodedUrl(qr), size: 1024, styles: stylesFromRecord(qr) })
        );
        const raw = await instance.getRawData("png");
        if (!raw || cancelled) return;
        setShareFile(new File([raw as Blob], `${qrFileBase(qr)}.png`, { type: "image/png" }));
      } catch {
        // No file means no Share button; Download still works.
      }
    })();
    return () => { cancelled = true; };
  }, [open, qr, canShareFiles]);

  const shareImage = async () => {
    if (!qr || !shareFile) return;
    try {
      await navigator.share({ files: [shareFile], title: qr.name || "QR code" });
    } catch (e) {
      // Closing the sheet is a normal answer, not an error.
      if ((e as { name?: string } | null)?.name !== "AbortError") toast.error("Could not open the share sheet");
    }
  };

  return (
    <>
    <Dialog open={open} onOpenChange={onOpenChange}>
      {/* Inset with rounded corners on a phone instead of a full-bleed slab, and able
          to scroll on a short screen. */}
      <DialogContent className="w-[calc(100%-1.5rem)] max-h-[92vh] overflow-y-auto rounded-2xl sm:max-w-[420px] sm:rounded-2xl bg-[var(--bg-elevated)] border-[var(--border-default)]">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2 text-[15px]">
            <span className="truncate">{qr?.name || "QR code"}</span>
            {qr?.linkDeleted ? (
              <LinkDeletedBadge />
            ) : qr?.type === "dynamic" && (
              <span className="shrink-0 text-[11px] px-[5px] py-[1px] rounded-[4px] border border-[var(--brand-border)] bg-[var(--brand-subtle)] text-[var(--brand)]">
                Dynamic
              </span>
            )}
          </DialogTitle>
        </DialogHeader>

        {qr && styles && (
          <div className="space-y-4">
            {/* The code itself, at a size where the design is visible.
                Rendered at 512 and displayed at 200: same reason as the thumbnail, and it
                keeps the SVG sharp if the user zooms the page. */}
            <div className="flex justify-center">
              <div
                className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] p-3 shadow-sm"
                style={qrSurfaceStyle(styles)}
              >
                <StyledQR
                  value={scanUrl}
                  size={512}
                  styles={styles}
                  renderAs="svg"
                  className="flex h-[200px] w-[200px] items-center justify-center [&>svg]:block [&>svg]:h-full [&>svg]:w-full"
                />
              </div>
            </div>

            <div className="space-y-2.5">
              {/* No "encoded in the code" row. The /q/ URL is an implementation detail of how a
                  scan is told apart from a click, and this dialog is for checking where the code
                  goes. The row already prints the scan URL, and the menu copies it. */}
              <DetailRow label="Scans" value={(qr.scans ?? 0).toLocaleString()} mono />
              {isAttached && !qr.linkDeleted && qr.shortCode && (
                <button
                  type="button"
                  onClick={() => {
                    setScansFor({ code: qr.shortCode!, name: qr.name || "QR code" });
                    onOpenChange(false);
                  }}
                  className="ml-[116px] inline-flex items-center gap-1.5 text-[12px] font-medium text-[var(--brand)] hover:underline"
                >
                  <IconChartBar size={14} stroke={1.5} /> See scan analytics
                </button>
              )}
              <DetailRow label="Short link" value={linkUrl} mono copyable={!qr.linkDeleted} />
              <DetailRow
                label="Destination"
                value={destination || (isAttached ? "Link has no destination" : "Not set")}
                mono
                copyable={
                  Boolean(destination) &&
                  !qr.linkDeleted &&
                  destination !== "Loading..." &&
                  destination !== "Could not load"
                }
              />
            </div>

            {qr.linkDeleted && (
              <p className="rounded-[var(--r-md)] border border-[rgba(239,68,68,0.2)] bg-[rgba(239,68,68,0.06)] px-3 py-2 text-[12px] leading-snug text-[var(--text-200)]">
                The link this code points at was deleted, so scanning it no longer goes
                anywhere. It is left out of the totals above. Delete it, or reprint with a
                code for a live link.
              </p>
            )}

            <div className="flex gap-2">
              {/* Both of these open the builder sheet, so both have to close this dialog
                  first. Leaving it open stacks two modals and the sheet arrives behind the
                  dialog overlay, looking like the button did nothing. */}
              {!qr.linkDeleted && (
                <Button
                  variant="outline"
                  className="flex-1 h-10 text-[13px] gap-1.5 sm:h-9"
                  onClick={() => {
                    onOpenChange(false);
                    onDownload(qr);
                  }}
                >
                  <IconDownload size={15} stroke={1.5} /> Download
                </Button>
              )}
              {!qr.linkDeleted && canShareFiles && (
                <Button
                  variant="outline"
                  className="flex-1 h-10 text-[13px] gap-1.5 sm:h-9"
                  disabled={!shareFile}
                  onClick={() => void shareImage()}
                >
                  <IconShare size={15} stroke={1.5} /> Share
                </Button>
              )}
              {qr.linkDeleted ? (
                <Button
                  variant="destructive"
                  className="flex-1 h-10 text-[13px] gap-1.5 sm:h-9"
                  onClick={() => {
                    onOpenChange(false);
                    onDelete(qr);
                  }}
                >
                  <IconTrash size={15} stroke={1.5} /> Delete
                </Button>
              ) : (
                <Button
                  className="flex-1 h-10 text-[13px] gap-1.5 sm:h-9"
                  onClick={() => {
                    onOpenChange(false);
                    onEdit(qr);
                  }}
                >
                  <IconPencil size={15} stroke={1.5} /> Edit
                  {!canEdit && <ProBadge tone="onBrand" className="ml-0.5" />}
                </Button>
              )}
            </div>
          </div>
        )}
      </DialogContent>
    </Dialog>

    <Dialog open={scansFor !== null} onOpenChange={(v) => { if (!v) setScansFor(null); }}>
      <DialogContent className="w-[calc(100%-1.5rem)] max-h-[92vh] overflow-y-auto rounded-2xl sm:max-w-[980px] sm:rounded-2xl bg-[var(--bg-elevated)] border-[var(--border-default)]">
        <DialogHeader>
          <DialogTitle className="truncate text-[15px]">{scansFor?.name}</DialogTitle>
          <DialogDescription className="text-[12px]">
            Scans of this code, next to clicks on the same link. Bots are left out.
          </DialogDescription>
        </DialogHeader>
        {scansFor && <QRScanAnalytics code={scansFor.code} />}
      </DialogContent>
    </Dialog>
    </>
  );
}

/** Marks a QR whose attached link was deleted: the code no longer redirects. */
function LinkDeletedBadge() {
  return (
    // red-700 in the light theme: #EF4444 on a pale tint is about 3.3:1.
    <span className="shrink-0 whitespace-nowrap rounded-full border border-[rgba(239,68,68,0.25)] bg-[rgba(239,68,68,0.08)] px-2 py-px text-[11px] font-medium text-[#EF4444] [.light_&]:text-red-700">
      Link deleted
    </span>
  );
}

function DetailRow({
  label,
  value,
  mono = false,
  copyable = false,
}: {
  label: string;
  value: string;
  mono?: boolean;
  copyable?: boolean;
}) {
  return (
    <div className="flex items-start gap-3">
      <span className="w-[104px] shrink-0 pt-[1px] text-[12px] uppercase tracking-[0.06em] text-[var(--text-400)]">
        {label}
      </span>
      <span
        className={cn(
          "min-w-0 flex-1 text-[12px] text-[var(--text-100)] break-all",
          mono && "font-mono"
        )}
      >
        {value}
      </span>
      {copyable && (
        <button
          aria-label={`Copy ${label.toLowerCase()}`}
          onClick={() => navigator.clipboard.writeText(value).then(() => toast.success(`${label} copied`))}
          className="shrink-0 rounded-[var(--r-sm)] p-1 text-[var(--text-300)] transition-colors hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)]"
        >
          <IconCopy size={13} stroke={1.5} />
        </button>
      )}
    </div>
  );
}

// Totals
/**
 * One strip, three equal cells, at every width.
 *
 * These were three separate cards in a two-column grid on a phone, so the third
 * wrapped onto a row of its own and sat there half-width, looking like a leftover.
 */
function QRTotals({ codes, scans, avg }: { codes: number; scans: number; avg: number }) {
  const items = [
    { label: "QR codes", value: codes, icon: IconQrcode },
    { label: "Scans", value: scans, icon: IconClick },
    { label: "Avg / code", value: avg, icon: IconChartBar },
  ];
  return (
    <section
      aria-label="QR code totals"
      className="grid grid-cols-3 divide-x divide-[var(--border-subtle)] overflow-hidden rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] shadow-[0_1px_2px_rgba(0,0,0,0.04)]"
    >
      {items.map(({ label, value, icon: Icon }) => (
        <div key={label} className="flex min-w-0 items-center justify-between gap-2 px-3 py-3.5 sm:px-5 sm:py-4">
          <div className="min-w-0">
            <p className="truncate text-[11px] font-medium uppercase tracking-[0.07em] leading-tight text-[var(--text-400)]">{label}</p>
            <p className="mt-1.5 truncate text-[20px] font-semibold tabular-nums tracking-[-0.02em] leading-none text-[var(--text-100)] sm:text-[24px]">
              {value.toLocaleString()}
            </p>
          </div>
          <div className="hidden h-9 w-9 shrink-0 items-center justify-center rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-overlay)] sm:flex">
            <Icon size={16} stroke={1.5} className="text-[var(--text-200)]" />
          </div>
        </div>
      ))}
    </section>
  );
}

// Row skeleton
function QRRowSkeleton() {
  // Same shape as QRListRow, so the list does not jump when it loads.
  return (
    <div className="flex items-center gap-3 border-b border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-4 py-3 md:gap-4">
      <div className="h-5 w-5 shrink-0 rounded-[4px] bg-[var(--bg-overlay)] shimmer md:h-4 md:w-4" />
      <div className="h-11 w-11 shrink-0 rounded-[10px] bg-[var(--bg-overlay)] shimmer" />
      <div className="flex min-w-0 flex-1 flex-col gap-1.5">
        <div className="h-3.5 w-36 max-w-full rounded bg-[var(--bg-overlay)] shimmer" />
        <div className="h-3 w-52 max-w-full rounded bg-[var(--bg-overlay)] shimmer" />
      </div>
      <div className="hidden w-[104px] shrink-0 justify-end md:flex">
        <div className="h-7 w-[84px] rounded-full bg-[var(--bg-overlay)] shimmer" />
      </div>
      <div className="hidden h-3 w-[72px] shrink-0 rounded bg-[var(--bg-overlay)] shimmer md:block" />
      <div className="hidden w-[92px] shrink-0 md:block" />
    </div>
  );
}

/**
 * One code as a table row: its design, then its name and scan URL on two lines, then
 * scans, age and actions in fixed columns that the header above mirrors.
 *
 * The URL shown is the one the code encodes (/q/<slug>), not the plain short link:
 * scan the code and that is where you land, and it is what makes the scan count move.
 * The plain link is still one menu item away. /q/ exists to keep scans apart from
 * clicks, so pasting it into a tweet would file every web click as a scan.
 */
function QRListRow({
  qr, index, selected, onToggleSelect, onOpen, onDownload, menu,
}: {
  qr: QRCodeRecord;
  index: number;
  selected: boolean;
  onToggleSelect: (id: string) => void;
  onOpen: (qr: QRCodeRecord) => void;
  onDownload: (qr: QRCodeRecord) => void;
  menu: React.ReactNode;
}) {
  const scanUrl = qrEncodedUrl(qr);
  const linkUrl = qrTargetUrl(qr);
  const scans = qr.scans ?? 0;
  const name = qr.name || "Untitled QR";
  // A moment of "Copied" on the button itself, next to the toast.
  const [copied, setCopied] = useState(false);

  const copyScanUrl = () => {
    navigator.clipboard.writeText(scanUrl).then(
      () => {
        toast.success("Scan URL copied");
        setCopied(true);
        window.setTimeout(() => setCopied(false), 1500);
      },
      () => toast.error("Couldn't copy the scan URL"),
    );
  };

  return (
    <motion.div
      initial={{ opacity: 0, y: 3 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ delay: Math.min(index * 0.02, 0.15), duration: 0.15 }}
    >
      {/* The row opens the detail view, with keyboard support: a div with a click
          handler is unreachable without a role and a key handler. */}
      <div
        role="button"
        tabIndex={0}
        aria-label={`Open ${name}`}
        onClick={() => onOpen(qr)}
        onKeyDown={(e) => {
          if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            onOpen(qr);
          }
        }}
        className={cn(
          "group flex cursor-pointer items-center gap-3 border-b border-[var(--border-subtle)] px-4 py-3 transition-colors duration-100 md:gap-4",
          "focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-[var(--brand-border)]",
          selected
            ? "bg-[rgba(var(--brand-rgb),0.05)] hover:bg-[rgba(var(--brand-rgb),0.07)]"
            : "bg-[var(--bg-elevated)] hover:bg-[var(--bg-overlay)]",
        )}
      >
        {/* Select. stopPropagation on every control from here down: they sit inside
            the row's click target, so without it they would also open the dialog.
            Always shown on a phone, where there is no hover. */}
        <button
          type="button"
          role="checkbox"
          aria-checked={selected}
          aria-label={selected ? `Deselect ${name}` : `Select ${name}`}
          onClick={(e) => { e.stopPropagation(); onToggleSelect(qr.id); }}
          onKeyDown={(e) => e.stopPropagation()}
          className={cn(
            "h-5 w-5 shrink-0 rounded-[4px] border transition-all md:h-4 md:w-4",
            selected
              ? "border-[var(--brand)] bg-[var(--brand)]"
              : "border-[var(--border-default)] md:opacity-0 md:group-hover:opacity-100 md:group-focus-within:opacity-100 md:focus-visible:opacity-100 [@media(hover:none)]:opacity-100",
          )}
        >
          {selected && (
            <svg className="h-full w-full text-[var(--brand-ink)]" viewBox="0 0 16 16" fill="none" aria-hidden>
              <path d="M4 8l3 3 5-6" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
            </svg>
          )}
        </button>

        <QRPreview qr={qr} />

        {/* Two lines: the name and its type, then where a scan lands. */}
        <div className="min-w-0 flex-1">
          <div className="flex min-w-0 items-center gap-2">
            <span className="truncate text-[14px] font-semibold leading-5 text-[var(--text-100)]">{name}</span>
            {qr.linkDeleted ? <LinkDeletedBadge /> : qr.type === "dynamic" && <DynamicBadge />}
          </div>
          <div className="mt-0.5 flex min-w-0 items-center gap-1 text-[12.5px] text-[var(--text-400)]">
            <IconCornerDownRight size={13} stroke={1.5} className="shrink-0" aria-hidden />
            <Tooltip>
              <TooltipTrigger asChild>
                <span className="min-w-0 truncate">{readableUrl(scanUrl)}</span>
              </TooltipTrigger>
              <TooltipContent side="bottom" className="max-w-xs break-all text-[12px]">
                {scanUrl}
                <span className="mt-1 block text-[var(--text-300)]">
                  Scans of this path are counted separately from web clicks. The plain link is {linkUrl}
                </span>
              </TooltipContent>
            </Tooltip>
            {/* Phone: the numbers the desktop columns carry. */}
            <span aria-hidden className="shrink-0 md:hidden">·</span>
            <span className="shrink-0 whitespace-nowrap tabular-nums md:hidden">
              {scans.toLocaleString()} {scans === 1 ? "scan" : "scans"}
            </span>
            <span aria-hidden className="shrink-0 md:hidden">·</span>
            <span className="shrink-0 whitespace-nowrap md:hidden">{compactAge(qr.createdAt)}</span>
          </div>
        </div>

        {/* Desktop columns, fixed widths mirrored by the list header. */}
        <div className="hidden w-[104px] shrink-0 justify-end md:flex">
          <ScansPill scans={scans} />
        </div>
        {/* overflow-hidden: the cell is right-aligned and nowrap, so anything too long
            would spill left across Scans. compactAge keeps it short; the title carries
            the full timestamp. */}
        <div
          title={new Date(qr.createdAt).toLocaleString()}
          className="hidden w-[72px] shrink-0 overflow-hidden whitespace-nowrap text-right text-[12px] text-[var(--text-400)] md:block"
        >
          {compactAge(qr.createdAt)}
        </div>

        {/* Actions, always visible. Hover-only actions hid the two most common
            operations until the cursor found them. A deleted link's code is dead,
            so it keeps only the menu (and its Delete). */}
        <div className="flex shrink-0 items-center justify-end gap-0.5 md:w-[92px]">
          {!qr.linkDeleted && (
            <>
              <Tooltip>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    onClick={(e) => { e.stopPropagation(); copyScanUrl(); }}
                    onKeyDown={(e) => e.stopPropagation()}
                    aria-label={`Copy scan URL of ${name}`}
                    className={cn(
                      "hidden h-7 w-7 items-center justify-center rounded-[var(--r-sm)] border border-transparent text-[var(--text-300)] transition-colors md:flex",
                      "hover:border-[var(--border-subtle)] hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)]",
                      copied && "text-emerald-600",
                    )}
                  >
                    {copied ? <IconCheck size={14} stroke={2} /> : <IconCopy size={14} stroke={1.5} />}
                  </button>
                </TooltipTrigger>
                {/* Copies what the row shows: the scan URL. */}
                <TooltipContent>{copied ? "Copied" : "Copy scan URL"}</TooltipContent>
              </Tooltip>
              <Tooltip>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    onClick={(e) => { e.stopPropagation(); onDownload(qr); }}
                    onKeyDown={(e) => e.stopPropagation()}
                    aria-label={`Download ${name} as PNG`}
                    className="hidden h-7 w-7 items-center justify-center rounded-[var(--r-sm)] border border-transparent text-[var(--text-300)] transition-colors hover:border-[var(--border-subtle)] hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)] md:flex"
                  >
                    <IconDownload size={14} stroke={1.5} />
                  </button>
                </TooltipTrigger>
                <TooltipContent>Download PNG</TooltipContent>
              </Tooltip>
            </>
          )}
          {menu}
        </div>
      </div>
    </motion.div>
  );
}

// Main page
export default function QRCodesPage() {
  const queryClient = useQueryClient();
  const { activeWorkspace } = useAppStore();
  const workspaceId = activeWorkspace?.id;
  const canQR = useFeature("qr_code");
  const openUpgrade = useUpgrade();

  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false);
  const [qrToDelete, setQrToDelete] = useState<string | null>(null);
  const [sheetOpen, setSheetOpen] = useState(false);
  const [editUrl, setEditUrl] = useState<string | undefined>();
  const [editQR, setEditQR] = useState<QRCodeRecord | null>(null);
  const [searchQuery, setSearchQuery] = useState("");
  const [sortBy, setSortBy] = useState<"createdAt" | "scans" | "name">("createdAt");
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());
  const [exporting, setExporting] = useState(false);
  // Held as the record, not the id, so the dialog keeps rendering its contents through the
  // close animation. Storing an id and looking it up would blank the dialog the instant it
  // starts to fade.
  const [detailQR, setDetailQR] = useState<QRCodeRecord | null>(null);

  // Phones always get the card grid. Desktop keeps the dense list by default and can
  // switch; the choice is remembered in this browser.
  const isDesktop = useMediaQuery("(min-width: 768px)");
  const [desktopView, setDesktopView] = useState<"list" | "grid">("list");
  useEffect(() => {
    try {
      const saved = localStorage.getItem(QR_VIEW_KEY);
      if (saved === "grid" || saved === "list") setDesktopView(saved);
    } catch {
      // Storage unavailable: stay on the list.
    }
  }, []);
  const chooseView = useCallback((v: "list" | "grid") => {
    setDesktopView(v);
    try {
      localStorage.setItem(QR_VIEW_KEY, v);
    } catch {
      // Not persisted; the choice still holds for this visit.
    }
  }, []);
  const showGrid = !isDesktop || desktopView === "grid";

  const toggleSelect = useCallback((id: string) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  const { data: qrData, isLoading } = useQuery({
    queryKey: ["qr-codes", workspaceId],
    queryFn: () => api.qr.list(workspaceId),
    enabled: !!workspaceId,
    staleTime: 60_000,
  });

  // status "link_deleted" and the linkDeleted flag describe the same state; accept either.
  const qrCodes = useMemo(
    () =>
      (qrData?.qr_codes ?? []).map((q) =>
        q.status === "link_deleted" && !q.linkDeleted ? { ...q, linkDeleted: true } : q
      ),
    [qrData]
  );
  // Codes whose link was deleted no longer redirect. They stay in the list, marked,
  // so they can be found and removed, but they are left out of the totals.
  const liveCodes = qrCodes.filter((q) => !q.linkDeleted);
  // Scans are counted per link, not per QR row: every QR record attached to the same
  // link reports that link's scan count, so summing rows counted the same scans once
  // per record. Standalone codes have no link and are counted individually.
  const totalScans = (() => {
    const seen = new Set<string>();
    let sum = 0;
    for (const q of liveCodes) {
      const key = q.linkId ? `link:${q.linkId}` : q.shortCode ? `code:${q.shortCode}` : `qr:${q.id}`;
      if (seen.has(key)) continue;
      seen.add(key);
      sum += q.scans ?? 0;
    }
    return sum;
  })();
  const avgScans = liveCodes.length ? Math.round(totalScans / liveCodes.length) : 0;

  const deleteQR = useMutation({
    mutationFn: (id: string) => api.qr.delete(id),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["qr-codes", workspaceId] });
      toast.success("QR code deleted");
      setDeleteDialogOpen(false);
      setQrToDelete(null);
    },
    onError: () => toast.error("Failed to delete QR code"),
  });

  const handleDelete = useCallback((id: string) => {
    setQrToDelete(id);
    setDeleteDialogOpen(true);
  }, []);

  // Edit opens the builder on the saved record so its stored design (gradient,
  // error-correction level, quiet zone, logo size) is restored and a save updates
  // this row in place rather than appending a duplicate.
  //
  // Without the qr_code feature (a downgraded plan) the builder is not mounted, so
  // opening it did nothing at all. Edit is an upgrade prompt instead.
  const handleEdit = useCallback((qr: QRCodeRecord) => {
    if (!canQR) {
      openUpgrade({ feature: "qr_code", requiredPlan: "pro" });
      return;
    }
    setEditQR(qr);
    setEditUrl(undefined);
    setSheetOpen(true);
  }, [canQR, openUpgrade]);

  // Renders the saved design straight to a file. Used when the builder is not
  // available: a downgraded user's existing codes are already printed and must stay
  // downloadable.
  const downloadDirect = useCallback(async (qr: QRCodeRecord) => {
    try {
      const { default: QRCodeStyling } = await import("qr-code-styling");
      const instance = new QRCodeStyling(
        buildQROptions({ value: qrEncodedUrl(qr), size: 1024, styles: stylesFromRecord(qr) })
      );
      await instance.download({ name: qrFileBase(qr), extension: "png" });
    } catch {
      toast.error("Could not generate the file");
    }
  }, []);

  // Download produces the file directly from the saved design, for every plan. Size
  // and format choices remain available in the editor.
  const handleDownload = useCallback((qr: QRCodeRecord) => {
    // A code whose link was deleted no longer redirects; don't hand out a dead code.
    if (qr.linkDeleted) {
      toast.error("This code's link was deleted, so it no longer redirects");
      return;
    }
    void downloadDirect(qr);
  }, [downloadDirect]);

  // Bulk delete goes through a confirmation, like the single delete.
  const [bulkDeleteOpen, setBulkDeleteOpen] = useState(false);
  const handleBulkDelete = useCallback(async () => {
    const ids = Array.from(selectedIds);
    const results = await Promise.allSettled(ids.map((id) => api.qr.delete(id)));
    const failed = results.filter((r) => r.status === "rejected").length;
    queryClient.invalidateQueries({ queryKey: ["qr-codes", workspaceId] });
    setSelectedIds(new Set());
    if (failed > 0) {
      toast.error(`Failed to delete ${failed} of ${ids.length} QR code${ids.length > 1 ? "s" : ""}`);
    } else {
      toast.success(`${ids.length} QR code${ids.length > 1 ? "s" : ""} deleted`);
    }
  }, [selectedIds, queryClient, workspaceId]);

  const filteredQRCodes = qrCodes
    .filter((qr) =>
      qr.name.toLowerCase().includes(searchQuery.toLowerCase()) ||
      attachedLinkSlug(qr).toLowerCase().includes(searchQuery.toLowerCase())
    )
    .sort((a, b) => {
      if (sortBy === "scans") return (b.scans ?? 0) - (a.scans ?? 0);
      if (sortBy === "name") return a.name.localeCompare(b.name);
      return new Date(b.createdAt).getTime() - new Date(a.createdAt).getTime();
    });

  const handleSelectAll = useCallback(() => {
    setSelectedIds(prev =>
      prev.size === filteredQRCodes.length
        ? new Set()
        : new Set(filteredQRCodes.map(q => q.id))
    );
  }, [filteredQRCodes]);

  // Bulk export the selected QR codes as a ZIP of high-res PNG images.
  const handleBulkExport = useCallback(async () => {
    const picked = qrCodes.filter((q) => selectedIds.has(q.id));
    // A code whose link was deleted no longer redirects, so printing it would put a
    // dead code into circulation. Left out of the ZIP, and the user is told why.
    const selected = picked.filter((q) => !q.linkDeleted);
    const skipped = picked.length - selected.length;
    if (selected.length === 0) {
      if (skipped > 0) {
        toast.error(
          `Nothing to export: the selected QR code${skipped > 1 ? "s point" : " points"} at a deleted link`
        );
      }
      return;
    }
    setExporting(true);
    try {
      const [{ default: JSZip }, { default: QRCodeStyling }] = await Promise.all([
        import("jszip"),
        import("qr-code-styling"),
      ]);
      const zip = new JSZip();
      const usedNames = new Set<string>();

      for (const qr of selected) {
        // Encodes the /q/ scan path. These PNGs are what gets printed, and a printed
        // code that resolves through the plain short link is counted as a click
        // forever: it cannot be reclassified after the fact.
        const qrUrl = qrEncodedUrl(qr);
        // Built from the saved record through the same mapping the builder previews
        // with, so the ZIP, which is usually what goes to the printer, keeps the
        // code's gradient, logo, module shape and error level.
        const styling = new QRCodeStyling(
          buildQROptions({ value: qrUrl, size: 1024, styles: stylesFromRecord(qr) })
        );
        const raw = await styling.getRawData("png");
        if (!raw) continue;

        // Build a safe, unique filename from the QR name (or short code).
        const base = (qr.name || attachedLinkSlug(qr) || qr.id)
          .toString()
          .replace(/[^a-z0-9]+/gi, "-")
          .replace(/^-+|-+$/g, "")
          .toLowerCase() || "qr-code";
        let filename = `${base}.png`;
        let n = 2;
        while (usedNames.has(filename)) {
          filename = `${base}-${n}.png`;
          n++;
        }
        usedNames.add(filename);
        zip.file(filename, raw as Blob);
      }

      if (usedNames.size === 0) {
        toast.error("Could not generate QR images");
        return;
      }

      const blob = await zip.generateAsync({ type: "blob" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = `trims-qr-codes-${new Date().toISOString().slice(0, 10)}.zip`;
      a.click();
      URL.revokeObjectURL(url);
      toast.success(
        `Exported ${usedNames.size} QR code${usedNames.size > 1 ? "s" : ""}` +
          (skipped > 0 ? ` (skipped ${skipped} with a deleted link)` : "")
      );
      setSelectedIds(new Set());
    } catch {
      toast.error("Failed to export QR codes");
    } finally {
      setExporting(false);
    }
  }, [qrCodes, selectedIds]);

  return (
    <TooltipProvider delayDuration={0}>
      <motion.div
        initial={{ opacity: 0, y: 4 }}
        animate={{ opacity: 1, y: 0 }}
        transition={{ duration: 0.2 }}
        className="space-y-5"
      >

        {/* Header. On a phone the title is in the top bar, so this row is the create button, full
            width and labelled. */}
        <header className="flex flex-col gap-3 md:flex-row md:items-end md:justify-between">
          <div className="hidden min-w-0 md:block">
            <div className="flex items-center gap-2.5">
              <h1 className="text-2xl font-bold tracking-tight text-[var(--text-100)]">QR Codes</h1>
              <span className="inline-flex items-center rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-1.5 py-0.5 text-[12px] font-medium tabular-nums text-[var(--text-300)]">
                {qrCodes.length}
              </span>
            </div>
            <p className="text-sm text-[var(--text-300)] mt-1">
              Generate styled, trackable QR codes for your links: print, present, share anywhere.
            </p>
          </div>
          {canQR ? (
            <QRBuilder
              open={sheetOpen}
              onOpenChange={(o) => { setSheetOpen(o); if (!o) { setEditUrl(undefined); setEditQR(null); } }}
              initialUrl={editUrl}
              editQR={editQR}
            >
              <Button className="h-10 w-full gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] text-[13px] font-medium px-3 shrink-0 md:h-9 md:w-auto">
                <IconPlus size={15} stroke={2} />
                New QR code
              </Button>
            </QRBuilder>
          ) : (
            <Button
              onClick={() => openUpgrade({ feature: "qr_code", requiredPlan: "pro" })}
              className="h-10 w-full gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] text-[13px] font-medium px-3 shrink-0 md:h-9 md:w-auto"
            >
              <IconPlus size={15} stroke={2} />
              New QR code
              <ProBadge tone="onBrand" className="ml-0.5" />
            </Button>
          )}
        </header>

        <QRTotals codes={liveCodes.length} scans={totalScans} avg={avgScans} />

        {/* Toolbar. Phone: search on its own row, then sort as three equal segments. Desktop: one
            row, plus the list/grid switch. Selection actions float at the bottom of the screen
            (QRBulkBar). */}
        <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
          <div className="relative flex-1 sm:max-w-sm">
            <IconSearch size={15} stroke={1.5} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-[var(--text-300)]" />
            <Input
              placeholder="Search QR codes..."
              aria-label="Search QR codes"
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
              className="h-10 pl-9 pr-9 text-[13px] bg-[var(--bg-elevated)] border-[var(--border-subtle)] focus:border-[var(--border-default)] sm:h-9"
            />
            {searchQuery && (
              <button onClick={() => setSearchQuery("")}
                aria-label="Clear search"
                className="absolute right-1.5 top-1/2 flex h-7 w-7 -translate-y-1/2 items-center justify-center rounded-md text-[var(--text-300)] hover:text-[var(--text-100)]">
                <IconX size={14} stroke={1.5} />
              </button>
            )}
          </div>

          <div className="flex items-center gap-2">
            {/* Sort: the product's segmented control: a raised pill in a recessed track. */}
            <div
              role="radiogroup"
              aria-label="Sort"
              className="grid flex-1 grid-cols-3 gap-0.5 rounded-[var(--r-md)] border border-[var(--border-subtle)] bg-[var(--bg-overlay)] p-0.5 sm:inline-grid sm:flex-none"
            >
              {(["createdAt", "scans", "name"] as const).map((s) => (
                <button key={s} type="button" role="radio" aria-checked={sortBy === s} onClick={() => setSortBy(s)}
                  className={cn(
                    "h-9 whitespace-nowrap rounded-[5px] px-2.5 text-[13px] font-medium transition-colors sm:h-7 sm:text-xs",
                    sortBy === s
                      ? "bg-[var(--bg-elevated)] text-[var(--text-100)] shadow-sm"
                      : "text-[var(--text-300)] hover:text-[var(--text-100)]"
                  )}>
                  {s === "createdAt" ? "Newest" : s === "scans" ? "Most scans" : "Name"}
                </button>
              ))}
            </div>

            {/* List / grid: desktop only; a phone always shows the grid. */}
            <div className="hidden items-center rounded-md border border-[var(--border-subtle)] md:flex">
              <Button
                variant={desktopView === "list" ? "secondary" : "ghost"}
                size="icon"
                className="h-8 w-8 rounded-r-none"
                onClick={() => chooseView("list")}
                aria-label="List view"
                aria-pressed={desktopView === "list"}
                title="List view"
              >
                <IconLayoutList className="h-4 w-4" />
              </Button>
              <Button
                variant={desktopView === "grid" ? "secondary" : "ghost"}
                size="icon"
                className="h-8 w-8 rounded-l-none"
                onClick={() => chooseView("grid")}
                aria-label="Grid view"
                aria-pressed={desktopView === "grid"}
                title="Grid view"
              >
                <IconLayoutGrid className="h-4 w-4" />
              </Button>
            </div>
          </div>
        </div>

        {/* List */}
        {isLoading ? (
          showGrid ? (
            <QRGridSkeleton />
          ) : (
            <div className="rounded-[var(--r-lg)] border border-[var(--border-subtle)] overflow-hidden">
              {Array.from({ length: 5 }).map((_, i) => <QRRowSkeleton key={i} />)}
            </div>
          )
        ) : filteredQRCodes.length === 0 ? (
          /* Empty state */
          <div className="flex flex-col items-center justify-center rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[rgba(var(--bg-elevated-rgb),0.6)] py-12 px-6 text-center">
            <div className="mb-3 flex h-11 w-11 items-center justify-center rounded-full bg-[var(--bg-overlay)] border border-[var(--border-subtle)]">
              <IconQrcode size={20} stroke={1.5} className="text-[var(--text-300)]" />
            </div>
            <p className="text-sm font-semibold text-[var(--text-100)] mb-1">
              {searchQuery ? "No QR codes found" : "No QR codes yet"}
            </p>
            <p className="text-xs text-[var(--text-300)] max-w-xs mb-4 leading-relaxed">
              {searchQuery
                ? "Try a different search term"
                : "Generate QR codes for your links to use in print materials, presentations, and more."}
            </p>
            {!searchQuery && (
              <Button
                onClick={() => canQR ? setSheetOpen(true) : openUpgrade({ feature: "qr_code", requiredPlan: "pro" })}
                className="h-10 gap-1.5 bg-[var(--brand)] text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] text-[13px] font-medium px-4 sm:h-8 sm:text-xs sm:px-3"
              >
                <IconPlus size={14} stroke={2} /> Create QR code {!canQR && <ProBadge tone="onBrand" className="ml-0.5" />}
              </Button>
            )}
          </div>
        ) : showGrid ? (
          /* Grid: phones always, desktop by choice */
          <div className="space-y-2">
            <div className="flex items-center justify-between px-0.5 text-[12px] text-[var(--text-400)]">
              <span>
                {selectedIds.size > 0
                  ? `${selectedIds.size} of ${filteredQRCodes.length} selected`
                  : `${filteredQRCodes.length} QR code${filteredQRCodes.length !== 1 ? "s" : ""}`}
              </span>
              <button
                type="button"
                onClick={handleSelectAll}
                className="rounded-md px-2 py-1 font-medium text-[var(--text-200)] transition-colors hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)]"
              >
                {selectedIds.size === filteredQRCodes.length ? "Clear" : "Select all"}
              </button>
            </div>
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4 xl:grid-cols-5">
              {filteredQRCodes.map((qr, i) => (
                <QRGridCard
                  key={qr.id}
                  qr={qr}
                  index={i}
                  selected={selectedIds.has(qr.id)}
                  onToggleSelect={toggleSelect}
                  onOpen={setDetailQR}
                  menu={
                    <QRActionsMenu
                      qr={qr}
                      canQR={canQR}
                      onEdit={handleEdit}
                      onDownload={handleDownload}
                      onDelete={handleDelete}
                      className="-mt-1 h-8 w-8 shrink-0"
                    />
                  }
                />
              ))}
            </div>
          </div>
        ) : (
          <div className="overflow-hidden rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] shadow-[0_1px_2px_rgba(0,0,0,0.04)]">
            {/* Header row. Its widths mirror QRListRow's columns. */}
            <div className="flex h-11 items-center gap-3 border-b border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-4 md:h-10 md:gap-4">
              <button
                type="button"
                onClick={handleSelectAll}
                aria-label={selectedIds.size > 0 && selectedIds.size === filteredQRCodes.length ? "Clear selection" : "Select all QR codes"}
                className={cn(
                  "h-5 w-5 shrink-0 rounded-[4px] border transition-colors md:h-4 md:w-4",
                  selectedIds.size === filteredQRCodes.length && filteredQRCodes.length > 0
                    ? "bg-[var(--brand)] border-[var(--brand)]"
                    : selectedIds.size > 0
                      ? "bg-[rgba(var(--brand-rgb),0.5)] border-[rgba(var(--brand-rgb),0.5)]"
                      : "border-[var(--border-default)]"
                )}
              >
                {selectedIds.size > 0 && (
                  <svg className="h-full w-full text-[var(--brand-ink)]" viewBox="0 0 16 16" fill="none" aria-hidden>
                    <path d={selectedIds.size === filteredQRCodes.length ? "M4 8l3 3 5-6" : "M4 8h8"}
                      stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
                  </svg>
                )}
              </button>
              {/* Spacer for the thumbnail column. Must track QRPreview's tile (w-11),
                  or the labels sit out of line with every row beneath them. */}
              <div className="w-11 shrink-0" />
              <span className="min-w-0 flex-1 truncate text-[12px] font-medium text-[var(--text-300)]">
                {selectedIds.size > 0
                  ? `${selectedIds.size} of ${filteredQRCodes.length} selected`
                  : `${filteredQRCodes.length} QR code${filteredQRCodes.length !== 1 ? "s" : ""}`}
              </span>
              <div className="hidden shrink-0 items-center gap-4 text-[11px] font-medium uppercase tracking-[0.06em] text-[var(--text-400)] md:flex">
                <span className="w-[104px] text-right">Scans</span>
                <span className="w-[72px] text-right">Created</span>
                <div className="w-[92px]" />
              </div>
            </div>

            {filteredQRCodes.map((qr, i) => (
              <QRListRow
                key={qr.id}
                qr={qr}
                index={i}
                selected={selectedIds.has(qr.id)}
                onToggleSelect={toggleSelect}
                onOpen={setDetailQR}
                onDownload={handleDownload}
                menu={
                  <QRActionsMenu
                    qr={qr}
                    canQR={canQR}
                    onEdit={handleEdit}
                    onDownload={handleDownload}
                    onDelete={handleDelete}
                    className="h-9 w-9 md:h-7 md:w-7"
                  />
                }
              />
            ))}
          </div>
        )}

        {/* Selection actions */}
        <QRBulkBar
          count={selectedIds.size}
          exporting={exporting}
          onExport={() => void handleBulkExport()}
          onDelete={() => setBulkDeleteOpen(true)}
          onClear={() => setSelectedIds(new Set())}
        />

        {/* Detail view for a single code */}
        <QRDetailDialog
          qr={detailQR}
          open={detailQR !== null}
          onOpenChange={(v) => { if (!v) setDetailQR(null); }}
          onEdit={handleEdit}
          onDownload={handleDownload}
          onDelete={(q) => handleDelete(q.id)}
          canEdit={canQR}
        />

        {/* Delete dialog */}
        <ConfirmationDialog
          open={deleteDialogOpen}
          onOpenChange={setDeleteDialogOpen}
          title="Delete QR Code"
          description="Are you sure you want to delete this QR code? This action cannot be undone."
          confirmLabel="Delete"
          variant="destructive"
          onConfirm={() => { if (qrToDelete) deleteQR.mutate(qrToDelete); }}
        />

        {/* Bulk delete dialog */}
        <ConfirmationDialog
          open={bulkDeleteOpen}
          onOpenChange={setBulkDeleteOpen}
          title={`Delete ${selectedIds.size} QR code${selectedIds.size !== 1 ? "s" : ""}?`}
          description="This can't be undone."
          confirmLabel="Delete"
          variant="destructive"
          onConfirm={handleBulkDelete}
        />
      </motion.div>
    </TooltipProvider>
  );
}
