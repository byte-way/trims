"use client";

import { memo, useState } from "react";
import {
  DropdownMenu, DropdownMenuContent, DropdownMenuItem,
  DropdownMenuSeparator, DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Tooltip, TooltipContent, TooltipTrigger,
} from "@/components/ui/tooltip";
import {
  IconArchive, IconArchiveOff, IconChartBar, IconCheck, IconClock, IconCopy,
  IconCopy as IconDuplicate, IconCornerDownRight, IconDeviceMobile, IconDots, IconExternalLink,
  IconLink, IconLock, IconPencil, IconQrcode, IconTrash,
} from "@tabler/icons-react";
import { cn } from "@/lib/utils";
import { safeHref } from "@/lib/safe-url";
import { motion } from "framer-motion";
// date-fns is not used for the age cells. See src/lib/relative-time.ts:
// formatDistanceToNow is unbounded, and these cells have a fixed width.
import { compactAge, compactAgeShort } from "@/lib/relative-time";
import { useRouter } from "next/navigation";
import type { Link as LinkType } from "@/lib/api";
import { linkSlugPath } from "@/lib/link-slug";
import { QRBuilder } from "@/components/qr/qr-builder";
import { useFeature } from "@/lib/hooks/use-plan-features";
import { ProBadge, useUpgrade } from "@/components/billing/premium-lock";

type LinkStatus = "active" | "expired" | "archived";

// A dot and a word instead of a bordered chip: nearly every row is Active, and a
// boxed "Active" on all of them was the loudest thing on the page while saying
// the least. The exceptions still stand out by colour.
const STATUS: Record<LinkStatus, { label: string; dot: string; text: string }> = {
  active: { label: "Active", dot: "bg-emerald-500", text: "text-[var(--text-200)]" },
  // #EF4444 on a light surface is about 3.3:1; red-700 there passes AA.
  expired: { label: "Expired", dot: "bg-red-500", text: "text-[#EF4444] [.light_&]:text-red-700" },
  archived: { label: "Archived", dot: "bg-[var(--text-400)]", text: "text-[var(--text-300)]" },
};

function getDomain(url: string) {
  try { return new URL(url).hostname; } catch { return ""; }
}

/** The destination as people read it: no scheme, no leading "www.", no trailing slash. */
function readableUrl(url: string): string {
  return url.replace(/^https?:\/\//i, "").replace(/^www\./i, "").replace(/\/$/, "");
}

/**
 * The short link split into a quiet host and a bold slug, e.g. "trims.app" +
 * "/summer". The slug is the user-facing one (alias, else shortCode): shortCode
 * alone is the internal analytics key, and showing it for an aliased link
 * displayed a path that 404s while the copy button copied the right URL.
 */
function shortLinkParts(link: LinkType): { host: string; path: string } {
  const path = linkSlugPath(link) || "/";
  try {
    return { host: new URL(link.shortUrl).hostname.replace(/^www\./i, ""), path };
  } catch {
    return { host: "", path };
  }
}

function StatusLabel({ status, className }: { status: LinkStatus; className?: string }) {
  const s = STATUS[status];
  return (
    <span className={cn("inline-flex items-center gap-1.5 whitespace-nowrap text-[12px] font-medium", s.text, className)}>
      <span className={cn("h-1.5 w-1.5 shrink-0 rounded-full", s.dot)} aria-hidden />
      {s.label}
    </span>
  );
}

function Favicon({ domain, className, imgClassName }: { domain: string; className?: string; imgClassName?: string }) {
  return (
    <div
      className={cn(
        "flex shrink-0 items-center justify-center overflow-hidden border border-[var(--border-subtle)] bg-[var(--bg-overlay)]",
        className,
      )}
    >
      {domain ? (
        <img
          src={`https://www.google.com/s2/favicons?domain=${domain}&sz=64`}
          alt=""
          className={imgClassName}
          onError={(e) => { (e.target as HTMLImageElement).style.display = "none"; }}
        />
      ) : (
        <IconLink size={15} stroke={1.5} className="text-[var(--text-300)]" />
      )}
    </div>
  );
}

/** A small icon that says what is special about a link, with the detail on hover. */
function FeatureBadge({ icon: Icon, label, className }: { icon: typeof IconLock; label: string; className?: string }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span
          role="img"
          aria-label={label}
          className={cn(
            "inline-flex h-5 w-5 shrink-0 items-center justify-center rounded-[5px] border border-[var(--border-subtle)] bg-[var(--bg-overlay)] text-[var(--text-300)]",
            className,
          )}
        >
          <Icon size={11} stroke={1.75} />
        </span>
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  );
}

/** Which feature badges a link gets. One place, so the row and the card agree. */
function badgeFlags(link: LinkType, isExpired: boolean) {
  const password = !!link.hasPassword;
  const expires = !!link.expiresAt && !isExpired;
  const device = !!(
    link.iosRedirect || link.androidRedirect || link.macosRedirect || link.windowsRedirect || link.linuxRedirect
  );
  return { password, expires, device, any: password || expires || device };
}

function LinkBadges({ link, isExpired }: { link: LinkType; isExpired: boolean }) {
  const flags = badgeFlags(link, isExpired);
  if (!flags.any) return null;
  return (
    <span className="flex shrink-0 items-center gap-1">
      {flags.password && (
        <FeatureBadge icon={IconLock} label="Password protected" className="text-[var(--warning)]" />
      )}
      {flags.expires && (
        <FeatureBadge icon={IconClock} label={`Expires ${new Date(link.expiresAt as string).toLocaleString()}`} />
      )}
      {flags.device && <FeatureBadge icon={IconDeviceMobile} label="Sends phones and computers to different pages" />}
    </span>
  );
}

function TagList({ tags, className }: { tags: string[]; className?: string }) {
  if (tags.length === 0) return null;
  return (
    <span className={cn("items-center gap-1", className)}>
      {tags.slice(0, 2).map((tag) => (
        <span
          key={tag}
          className="whitespace-nowrap rounded-full border border-[var(--border-subtle)] bg-[var(--bg-overlay)] px-2 py-px text-[11px] text-[var(--text-300)]"
        >
          {tag}
        </span>
      ))}
      {tags.length > 2 && <span className="text-[11px] text-[var(--text-400)]">+{tags.length - 2}</span>}
    </span>
  );
}

/** Click count as a button into the link's analytics. */
function ClicksButton({ count, onOpen, className }: { count: number; onOpen: () => void; className?: string }) {
  const noun = count === 1 ? "click" : "clicks";
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <button
          type="button"
          onClick={(e) => { e.stopPropagation(); onOpen(); }}
          aria-label={`${count.toLocaleString()} ${noun}. Open analytics`}
          className={cn(
            "inline-flex h-7 items-center gap-1.5 whitespace-nowrap rounded-full border border-[var(--border-subtle)] bg-[var(--bg-base)] px-2.5 text-[12px] text-[var(--text-300)] transition-colors",
            "hover:border-[var(--border-default)] hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)]",
            className,
          )}
        >
          <IconChartBar size={13} stroke={1.75} className="shrink-0" />
          <span className="font-semibold tabular-nums text-[var(--text-100)]">{count.toLocaleString()}</span>
          <span>{noun}</span>
        </button>
      </TooltipTrigger>
      <TooltipContent>Open analytics</TooltipContent>
    </Tooltip>
  );
}

// Optional handlers decide what the row offers. The checkbox and the Edit,
// Duplicate and Archive items render only when a handler is passed, so pages
// without one (a team member's links) show no controls that do nothing.
interface LinkCardProps {
  link: LinkType;
  selected?: boolean;
  onSelect?: (id: string) => void;
  onCopy: (url: string) => void;
  onDelete: (id: string, code: string) => void;
  onEdit?: (link: LinkType) => void;
  onDuplicate?: (id: string) => void;
  onArchive?: (id: string, archived: boolean) => void;
  index: number;
  /** "list" is a table row; "grid" is a card for the grid view. */
  variant?: "list" | "grid";
}

export const LinkCard = memo(function LinkCard({
  link, selected = false, onSelect, onCopy, onDelete, onEdit, onDuplicate, onArchive, index, variant = "list",
}: LinkCardProps) {
  const slugLabel = linkSlugPath(link) || "link";
  const router = useRouter();
  const domain = getDomain(link.originalUrl);
  const { host, path } = shortLinkParts(link);
  const isExpired = !!link.expiresAt && new Date(link.expiresAt) < new Date();
  const status: LinkStatus = link.archived ? "archived" : isExpired ? "expired" : "active";
  const tags = link.tags ?? [];
  const createdTitle = new Date(link.createdAt).toLocaleString();

  // QR dialog state: controlled so we can open it from the dropdown
  const [qrOpen, setQrOpen] = useState(false);
  // A moment of "Copied" on the button itself, next to the toast.
  const [copied, setCopied] = useState(false);
  // Same gate as the QR Codes page: saving a QR is a qr_code feature, so a plan
  // without it gets the upgrade prompt instead of a builder whose save is refused.
  const canQR = useFeature("qr_code");
  const openUpgrade = useUpgrade();

  const copy = () => {
    onCopy(link.shortUrl);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1500);
  };
  const openAnalytics = () => router.push(`/analytics/${link.shortCode}`);

  // Pieces shared by the list row and the grid card

  const shortLink = (
    <Tooltip>
      <TooltipTrigger asChild>
        <button
          type="button"
          onClick={(e) => { e.stopPropagation(); copy(); }}
          aria-label={`Copy ${link.shortUrl}`}
          className="min-w-0 truncate text-left text-[14px] leading-5 transition-colors hover:text-[var(--brand)]"
        >
          {host && <span className="text-[var(--text-300)]">{host}</span>}
          <span className="font-semibold text-[var(--text-100)]">{path}</span>
        </button>
      </TooltipTrigger>
      <TooltipContent>Click to copy</TooltipContent>
    </Tooltip>
  );

  const destination = (
    <Tooltip>
      <TooltipTrigger asChild>
        <span className="min-w-0 truncate">{readableUrl(link.originalUrl)}</span>
      </TooltipTrigger>
      <TooltipContent side="bottom" className="max-w-sm break-all text-[12px]">
        {link.originalUrl}
      </TooltipContent>
    </Tooltip>
  );

  const copyButton = (
    <Tooltip>
      <TooltipTrigger asChild>
        <button
          type="button"
          onClick={(e) => { e.stopPropagation(); copy(); }}
          aria-label={`Copy short URL ${slugLabel}`}
          className={cn(
            "hidden h-7 w-7 items-center justify-center rounded-[var(--r-sm)] border border-transparent text-[var(--text-300)] transition-colors md:flex",
            "hover:border-[var(--border-subtle)] hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)]",
            copied && "text-emerald-600",
          )}
        >
          {copied ? <IconCheck size={14} stroke={2} /> : <IconCopy size={14} stroke={1.5} />}
        </button>
      </TooltipTrigger>
      <TooltipContent>{copied ? "Copied" : "Copy short URL"}</TooltipContent>
    </Tooltip>
  );

  const menu = (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          onClick={(e) => e.stopPropagation()}
          className="-mr-2 flex h-10 w-10 items-center justify-center rounded-[var(--r-sm)] border border-transparent text-[var(--text-300)] transition-colors hover:border-[var(--border-subtle)] hover:bg-[var(--bg-overlay)] hover:text-[var(--text-100)] md:mr-0 md:h-7 md:w-7"
          aria-label={`More actions for ${slugLabel}`}
        >
          <IconDots size={15} stroke={1.5} />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-48 bg-[var(--bg-elevated)] border-[var(--border-default)]">
        {onEdit && (
          <DropdownMenuItem className="gap-2 text-[12px] text-[var(--text-200)] cursor-pointer" onSelect={() => onEdit(link)}>
            <IconPencil size={14} stroke={1.5} /> Edit
          </DropdownMenuItem>
        )}
        {onDuplicate && (
          <DropdownMenuItem className="gap-2 text-[12px] text-[var(--text-200)] cursor-pointer" onSelect={() => onDuplicate(link.id)}>
            <IconDuplicate size={14} stroke={1.5} /> Duplicate
          </DropdownMenuItem>
        )}
        <DropdownMenuItem className="gap-2 text-[12px] text-[var(--text-200)] cursor-pointer" onSelect={openAnalytics}>
          <IconChartBar size={14} stroke={1.5} /> Analytics
        </DropdownMenuItem>
        <DropdownMenuItem
          className="gap-2 text-[12px] text-[var(--text-200)] cursor-pointer"
          onSelect={() => (canQR ? setQrOpen(true) : openUpgrade({ feature: "qr_code", requiredPlan: "pro" }))}
        >
          <IconQrcode size={14} stroke={1.5} /> Get QR Code
          {!canQR && <ProBadge className="ml-auto" />}
        </DropdownMenuItem>
        <DropdownMenuItem className="gap-2 text-[12px] text-[var(--text-200)] cursor-pointer" onSelect={copy}>
          <IconCopy size={14} stroke={1.5} /> Copy URL
        </DropdownMenuItem>
        <DropdownMenuItem
          className="gap-2 text-[12px] text-[var(--text-200)] cursor-pointer"
          onSelect={() => {
            // A non-http(s) destination is never opened; see lib/safe-url.
            const href = safeHref(link.originalUrl);
            if (href) window.open(href, "_blank", "noopener,noreferrer");
          }}
        >
          <IconExternalLink size={14} stroke={1.5} /> Open destination
        </DropdownMenuItem>

        <DropdownMenuSeparator className="bg-[var(--border-subtle)]" />

        {onArchive && (
          <DropdownMenuItem
            className="gap-2 text-[12px] text-[var(--text-200)] cursor-pointer"
            onSelect={() => onArchive(link.id, !link.archived)}
          >
            {link.archived
              ? <><IconArchiveOff size={14} stroke={1.5} /> Unarchive</>
              : <><IconArchive size={14} stroke={1.5} /> Archive</>}
          </DropdownMenuItem>
        )}
        <DropdownMenuItem
          className="gap-2 text-[12px] text-[var(--danger)] cursor-pointer"
          // The confirmation must name the slug the row shows, not the internal
          // shortCode (they differ when an alias was chosen).
          onSelect={() => onDelete(link.id, linkSlugPath(link).slice(1) || link.shortCode)}
        >
          <IconTrash size={14} stroke={1.5} /> Delete
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );

  // Desktop selection box. Hover-only, so an unselected row does not grow a
  // control; always shown on touch screens and once selected. Only when the
  // page can act on a selection.
  const selectBox = onSelect && (
    <button
      type="button"
      role="checkbox"
      aria-checked={selected}
      onClick={(e) => { e.stopPropagation(); onSelect?.(link.id); }}
      aria-label={`Select ${slugLabel}`}
      className={cn(
        "hidden h-4 w-4 shrink-0 rounded-[4px] border transition-all md:block",
        selected
          ? "border-[var(--brand)] bg-[var(--brand)]"
          : "border-[var(--border-default)] md:opacity-0 md:group-hover:opacity-100 md:group-focus-within:opacity-100 md:focus-visible:opacity-100 [@media(hover:none)]:opacity-100",
      )}
    >
      {selected && (
        /* --brand-ink, not --text-100: in the light theme both --brand and
           --text-100 are near-black, so the tick was invisible. */
        <svg className="h-4 w-4 text-[var(--brand-ink)]" viewBox="0 0 16 16" fill="none" aria-hidden>
          <path d="M4 8l3 3 5-6" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      )}
    </button>
  );

  return (
    <>
      {/* Rendered outside the row so it doesn't affect layout.
          initialLink attaches the code to this link (link_id, scans counted) and
          encodes its /q/ scan URL on the link's own host. */}
      {canQR && (
        <QRBuilder
          open={qrOpen}
          onOpenChange={setQrOpen}
          initialLink={link}
        />
      )}

      <motion.div
        className={variant === "grid" ? "h-full" : undefined}
        initial={{ opacity: 0, y: 4 }}
        animate={{ opacity: 1, y: 0 }}
        transition={{ delay: Math.min(index * 0.02, 0.2), duration: 0.15 }}
      >
        {variant === "grid" ? (
          // Grid card
          <div
            className={cn(
              "group relative flex h-full flex-col rounded-[var(--r-lg)] border bg-[var(--bg-elevated)] p-4 transition-[border-color,box-shadow] duration-150",
              "hover:border-[var(--border-default)] hover:shadow-[0_2px_12px_rgba(0,0,0,0.06)]",
              selected
                ? "border-[var(--brand)] shadow-[0_0_0_1px_var(--brand)]"
                : "border-[var(--border-subtle)]",
            )}
          >
            <div className="flex items-start gap-3">
              {onSelect ? (
                // The favicon is the select control, as on a phone.
                <button
                  type="button"
                  onClick={(e) => { e.stopPropagation(); onSelect?.(link.id); }}
                  aria-pressed={selected}
                  aria-label={selected ? `Deselect ${slugLabel}` : `Select ${slugLabel}`}
                  className={cn(
                    "flex h-10 w-10 shrink-0 items-center justify-center overflow-hidden rounded-[10px] border transition-colors",
                    selected
                      ? "border-[var(--brand)] bg-[var(--brand)] text-[var(--brand-ink)]"
                      : "border-[var(--border-subtle)] bg-[var(--bg-overlay)] hover:border-[var(--border-default)]",
                  )}
                >
                  {selected ? (
                    <IconCheck size={16} stroke={2.5} />
                  ) : domain ? (
                    <img
                      src={`https://www.google.com/s2/favicons?domain=${domain}&sz=64`}
                      alt=""
                      className="h-5 w-5"
                      onError={(e) => { (e.target as HTMLImageElement).style.display = "none"; }}
                    />
                  ) : (
                    <IconLink size={16} stroke={1.5} className="text-[var(--text-300)]" />
                  )}
                </button>
              ) : (
                <Favicon domain={domain} className="h-10 w-10 rounded-[10px]" imgClassName="h-5 w-5" />
              )}
              <div className="min-w-0 flex-1">
                <div className="flex min-w-0 items-center gap-1.5">{shortLink}</div>
                <div className="mt-0.5 flex min-w-0 items-center gap-1 text-[12.5px] text-[var(--text-400)]">
                  <IconCornerDownRight size={13} stroke={1.5} className="shrink-0" aria-hidden />
                  {destination}
                </div>
              </div>
              <div className="flex shrink-0 items-center">
                {copyButton}
                {menu}
              </div>
            </div>

            {(tags.length > 0 || badgeFlags(link, isExpired).any) && (
              <div className="mt-3 flex flex-wrap items-center gap-1.5">
                <LinkBadges link={link} isExpired={isExpired} />
                <TagList tags={tags} className="flex flex-wrap" />
              </div>
            )}

            {/* Pushes the footer to the bottom, so cards in a row line up, and
                keeps at least 1rem above it. */}
            <div className="min-h-[1rem] flex-1" aria-hidden />

            <div className="flex items-center justify-between gap-2 border-t border-[var(--border-subtle)] pt-3">
              <StatusLabel status={status} />
              <div className="flex items-center gap-2.5">
                <span className="whitespace-nowrap text-[12px] text-[var(--text-400)]" title={createdTitle}>
                  {compactAge(link.createdAt)}
                </span>
                <ClicksButton count={link.clickCount} onOpen={openAnalytics} />
              </div>
            </div>
          </div>
        ) : (
          // List row
          <div
            className={cn(
              "group relative flex items-center gap-3 border-b border-[var(--border-subtle)] px-3.5 py-3 transition-colors duration-100",
              "md:gap-4 md:px-4",
              selected
                ? "bg-[rgba(var(--brand-rgb),0.05)] hover:bg-[rgba(var(--brand-rgb),0.07)]"
                : "bg-[var(--bg-elevated)] hover:bg-[var(--bg-overlay)]",
            )}
          >
            {selectBox}

            {/* Phone: the favicon is the select control, the way a mail app's avatar is.
                A separate checkbox in front of every row cost a column of width and was
                the first thing the eye landed on, ahead of the link itself. */}
            <button
              type="button"
              onClick={(e) => { e.stopPropagation(); onSelect?.(link.id); }}
              aria-pressed={selected}
              aria-label={selected ? `Deselect ${slugLabel}` : `Select ${slugLabel}`}
              className={cn(
                "flex h-9 w-9 shrink-0 items-center justify-center overflow-hidden rounded-full border transition-colors md:hidden",
                selected
                  ? "border-[var(--brand)] bg-[var(--brand)] text-[var(--brand-ink)]"
                  : "border-[var(--border-subtle)] bg-[var(--bg-overlay)]",
              )}
            >
              {selected ? (
                <IconCheck size={16} stroke={2.5} />
              ) : domain ? (
                <img
                  src={`https://www.google.com/s2/favicons?domain=${domain}&sz=32`}
                  alt=""
                  className="h-[18px] w-[18px]"
                  onError={(e) => { (e.target as HTMLImageElement).style.display = "none"; }}
                />
              ) : (
                <IconLink size={15} stroke={1.5} className="text-[var(--text-300)]" />
              )}
            </button>

            {/* Favicon: desktop */}
            <Favicon domain={domain} className="hidden h-9 w-9 rounded-[10px] md:flex" imgClassName="h-[18px] w-[18px]" />

            {/* Two lines: the short link and what makes it special, then where it goes. */}
            <div className="min-w-0 flex-1">
              <div className="flex min-w-0 items-center gap-1.5">
                {shortLink}
                <LinkBadges link={link} isExpired={isExpired} />
                <TagList tags={tags} className="hidden shrink-0 lg:flex" />
              </div>
              <div className="mt-0.5 flex min-w-0 items-center gap-1 text-[12.5px] text-[var(--text-400)]">
                {/* Phone: status only when it is not the normal case. */}
                {status !== "active" && <StatusLabel status={status} className="mr-1 shrink-0 md:hidden" />}
                <IconCornerDownRight size={13} stroke={1.5} className="shrink-0" aria-hidden />
                {destination}
                <span aria-hidden className="shrink-0 md:hidden">·</span>
                <span className="shrink-0 whitespace-nowrap md:hidden" title={createdTitle}>
                  {compactAgeShort(link.createdAt)}
                </span>
              </div>
            </div>

            {/* Phone: clicks as the row's one number, right-aligned like a balance. */}
            <div className="flex shrink-0 flex-col items-end md:hidden">
              <span className="text-[15px] font-semibold leading-none tabular-nums text-[var(--text-100)]">
                {link.clickCount.toLocaleString()}
              </span>
              <span className="mt-1 text-[11px] leading-none text-[var(--text-400)]">
                {link.clickCount === 1 ? "click" : "clicks"}
              </span>
            </div>

            {/* Desktop columns. Fixed widths, mirrored by the list header in
                app/(dashboard)/links/page.tsx, so every row lines up. */}
            <div className="hidden w-[88px] shrink-0 md:block">
              <StatusLabel status={status} />
            </div>
            <div className="hidden w-[116px] shrink-0 justify-end md:flex">
              <ClicksButton count={link.clickCount} onOpen={openAnalytics} />
            </div>
            {/* overflow-hidden: the cell is right-aligned and nowrap, so anything
                too long would spill left across Clicks. compactAge keeps it short;
                the title carries the full timestamp. */}
            <div
              title={createdTitle}
              className="hidden w-[72px] shrink-0 overflow-hidden whitespace-nowrap text-right text-[12px] text-[var(--text-400)] md:block"
            >
              {compactAge(link.createdAt)}
            </div>

            {/* Actions, always visible. Hover-only actions hid the two most common
                operations until the cursor found them. */}
            <div className="flex shrink-0 items-center justify-end gap-0.5 md:w-[60px]">
              {copyButton}
              {menu}
            </div>
          </div>
        )}
      </motion.div>
    </>
  );
});

export function LinkCardSkeleton() {
  // Same shape as the real row at both sizes, so the list does not jump when it loads.
  return (
    <div className="flex items-center gap-3 border-b border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-3.5 py-3 md:gap-4 md:px-4">
      <div className="hidden h-4 w-4 shrink-0 rounded-[4px] bg-[var(--bg-overlay)] shimmer md:block" />
      <div className="h-9 w-9 shrink-0 rounded-full bg-[var(--bg-overlay)] shimmer md:rounded-[10px]" />
      <div className="flex min-w-0 flex-1 flex-col gap-1.5">
        <div className="h-3.5 w-40 max-w-full rounded bg-[var(--bg-overlay)] shimmer" />
        <div className="h-3 w-56 max-w-full rounded bg-[var(--bg-overlay)] shimmer" />
      </div>
      <div className="h-6 w-8 shrink-0 rounded bg-[var(--bg-overlay)] shimmer md:hidden" />
      <div className="hidden h-3 w-[88px] shrink-0 rounded bg-[var(--bg-overlay)] shimmer md:block" />
      <div className="hidden w-[116px] shrink-0 justify-end md:flex">
        <div className="h-7 w-[92px] rounded-full bg-[var(--bg-overlay)] shimmer" />
      </div>
      <div className="hidden h-3 w-[72px] shrink-0 rounded bg-[var(--bg-overlay)] shimmer md:block" />
      <div className="hidden w-[60px] shrink-0 md:block" />
    </div>
  );
}
