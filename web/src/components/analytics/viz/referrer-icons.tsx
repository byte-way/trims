"use client";

import { useState } from "react";
import { cn } from "@/lib/utils";

interface SourceMeta {
  label: string;
  /** Tinted block icon (when no favicon is available) */
  glyph: string;
  /** Brand-ish color for the tinted block */
  color: string;
}

const SOURCE_META: Record<string, SourceMeta> = {
  "google.com": { label: "Google", glyph: "G", color: "#4285F4" },
  "google":     { label: "Google", glyph: "G", color: "#4285F4" },
  "t.co":       { label: "X / Twitter", glyph: "𝕏", color: "#1D9BF0" },
  "twitter.com":{ label: "X / Twitter", glyph: "𝕏", color: "#1D9BF0" },
  "x.com":      { label: "X / Twitter", glyph: "𝕏", color: "#1D9BF0" },
  "linkedin.com":{ label: "LinkedIn", glyph: "in", color: "#0A66C2" },
  "lnkd.in":    { label: "LinkedIn", glyph: "in", color: "#0A66C2" },
  "facebook.com":{ label: "Facebook", glyph: "f", color: "#1877F2" },
  "fb.com":     { label: "Facebook", glyph: "f", color: "#1877F2" },
  "instagram.com":{ label: "Instagram", glyph: "◈", color: "#E1306C" },
  "youtube.com":{ label: "YouTube", glyph: "▶", color: "#FF0033" },
  "youtu.be":   { label: "YouTube", glyph: "▶", color: "#FF0033" },
  "tiktok.com": { label: "TikTok", glyph: "♪", color: "#69C9D0" },
  "reddit.com": { label: "Reddit", glyph: "◉", color: "#FF4500" },
  // These three are third-party brand marks whose brand colour is white. Fine on
  // black, invisible on white, so they take the page ink instead of their own.
  "github.com": { label: "GitHub", glyph: "⌥", color: "var(--text-100)" },
  "producthunt.com":{ label: "Product Hunt", glyph: "▲", color: "#DA552F" },
  "news.ycombinator.com":{ label: "Hacker News", glyph: "Y", color: "#FF6600" },
  "discord.com":{ label: "Discord", glyph: "◇", color: "#5865F2" },
  "discord.gg": { label: "Discord", glyph: "◇", color: "#5865F2" },
  "slack.com":  { label: "Slack", glyph: "#", color: "#4A154B" },
  "whatsapp.com":{ label: "WhatsApp", glyph: "✉", color: "#25D366" },
  "telegram.org":{ label: "Telegram", glyph: "✈", color: "#229ED9" },
  "t.me":       { label: "Telegram", glyph: "✈", color: "#229ED9" },
  "medium.com": { label: "Medium", glyph: "M", color: "var(--text-100)" },
  "dev.to":     { label: "DEV", glyph: "‹›", color: "var(--text-100)" },
  // "Direct", not "Direct / Dark social".
  //
  // Dark social is a separate measured flag (analytics_events.dark_social), set by
  // isLikelyDarkSocial() from the referer, Sec-Fetch-Site and user agent. Labelling
  // every empty referrer as dark social asserted something the data had not concluded,
  // and it contradicted the Dark social card on the same page: every row of the click
  // log read "Direct / Dark social" while the card correctly read 0.0% and "No dark
  // social traffic detected in this period". An absent referrer means direct; whether
  // it was privately shared is a different question, already answered elsewhere.
  "(direct)":   { label: "Direct", glyph: "→", color: "#71717A" },
  "direct":     { label: "Direct", glyph: "→", color: "#71717A" },
  "(none)":     { label: "Direct", glyph: "→", color: "#71717A" },
  "(email)":    { label: "Email", glyph: "✉", color: "#A78BFA" },
  "email":      { label: "Email", glyph: "✉", color: "#A78BFA" },
};

function normalizeReferrer(input?: string): string {
  if (!input || input.toLowerCase() === "direct" || input === "(direct)") {
    return "(direct)";
  }
  let host = input.trim().toLowerCase();
  try {
    host = new URL(host.startsWith("http") ? host : `https://${host}`)
      .hostname.replace(/^www\./, "");
  } catch {
    /* keep raw */
  }
  return host;
}

export function getReferrerLabel(input?: string): string {
  const host = normalizeReferrer(input);
  const meta = SOURCE_META[host];
  if (meta) return meta.label;
  if (host === "(direct)") return "Direct";
  return host;
}

interface ReferrerIconProps {
  /** Raw referrer URL or hostname */
  referrer?: string;
  size?: number;
  className?: string;
}

/**
 * Tries the favicon CDN first, falls back to a tinted glyph block. Works for
 * known platforms (Twitter/X, LinkedIn, etc.) and unknown domains.
 */
export function ReferrerIcon({
  referrer,
  size = 16,
  className,
}: ReferrerIconProps) {
  const host = normalizeReferrer(referrer);
  const [errored, setErrored] = useState(false);
  const meta = SOURCE_META[host];

  if (host === "(direct)" || host === "(none)") {
    return (
      <GlyphBlock
        glyph={meta?.glyph ?? "→"}
        color={meta?.color ?? "#71717A"}
        size={size}
        className={className}
      />
    );
  }

  if (errored || !host || host === "unknown") {
    return (
      <GlyphBlock
        glyph={meta?.glyph ?? host.charAt(0).toUpperCase()}
        color={meta?.color ?? "#A1A1AA"}
        size={size}
        className={className}
      />
    );
  }

  return (
    <span
      className={cn("inline-flex items-center justify-center rounded-[3px] overflow-hidden ring-1 ring-[rgba(var(--wash-rgb),0.05)] bg-[var(--bg-elevated)]", className)}
      style={{ width: size, height: size }}
    >
      {/* eslint-disable-next-line @next/next/no-img-element */}
      <img
        src={`https://www.google.com/s2/favicons?domain=${host}&sz=64`}
        alt=""
        width={size}
        height={size}
        className="block"
        loading="lazy"
        onError={() => setErrored(true)}
      />
    </span>
  );
}

function GlyphBlock({
  glyph,
  color,
  size,
  className,
}: {
  glyph: string;
  color: string;
  size: number;
  className?: string;
}) {
  return (
    <span
      className={cn("inline-flex items-center justify-center rounded-[3px] font-mono font-semibold", className)}
      style={{
        width: size,
        height: size,
        background: `${color}1F`,
        color,
        fontSize: size * 0.55,
        lineHeight: 1,
      }}
    >
      {glyph}
    </span>
  );
}
