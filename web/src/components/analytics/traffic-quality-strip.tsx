"use client";

import { motion } from "framer-motion";
import { IconShield, IconShieldOff } from "@tabler/icons-react";
import { cn } from "@/lib/utils";

/**
 * Traffic quality: how much of this traffic was human, and how much of it was filtered.
 *
 * One component, used by both analytics screens, so they cannot drift apart.
 *
 * `is_bot` means "was filtered", not "is a bot". In ingestion
 * (internal/analytics/ingestion.go):
 *
 *     isBot := IsBotUA(c.UserAgent)
 *     if c.BotFilterDisabled { isBot = false }   // per-link opt-out
 *     ...
 *     DeviceType: ua.device                     // still "bot"
 *     Browser:    ua.browser                    // still "Bot"
 *
 * When a link has bot filtering switched off, `is_bot` is forced false so the traffic is
 * counted as normal, which is what that toggle is for, but the user-agent parser still labels
 * the device and browser as a bot. A strip that computed humanity from `is_bot` alone would
 * report 100% human on exactly the links where bots are being counted, while the Device donut
 * on the same screen reads "bot 99%".
 *
 * So this takes the bot-labelled click count from the device breakdown (the same array that
 * feeds the donut) and reconciles the two. Whichever is larger is the count of bots detected;
 * `bots` remains the count filtered. When they disagree the strip says so, rather than
 * picking the flattering number.
 *
 * This is a reconciliation in the UI, not a correction of the data. The database is not
 * wrong; "what fraction of this was human" cannot be answered from `is_bot` alone once that
 * column is overloaded.
 */

export interface TrafficQualityProps {
  /** Clicks with is_bot = false. Includes unfiltered bots, which is the whole problem. */
  human: number;
  /** Clicks with is_bot = true, i.e. bots that were filtered out. */
  bots: number;
  /** Bot percentage as the backend computed it, from is_bot. */
  botPct: number;
  /**
   * Bots the classifier saw, from the backend's bot_detected column (migration 074).
   *
   * This is the authoritative figure and is preferred when present. Undefined means the
   * backend predates the column, in which case the device breakdown below is the only
   * surviving evidence and is used instead.
   */
  botsDetected?: number;
  /**
   * Detected bots as a share of classified traffic, from the backend.
   *
   * Preferred over anything computed here because the backend divides by the same
   * denominator it uses everywhere else. `botPct` is not this: it is the filtered share and
   * reads 0 on a link with bot filtering off, which is what made this panel claim 100% human.
   */
  botDetectedPct?: number;
  /**
   * The device breakdown, straight from the donut. Counts clicks the user-agent parser
   * labelled as a bot.
   *
   * Kept as a fallback even though the backend reports detection directly, for two reasons:
   * rows written before migration 074 have bot_detected = false unless the backfill could
   * recover them from these very labels, and a frontend deployed ahead of its backend would
   * otherwise report 100% human.
   */
  devices?: { device?: string | null; name?: string | null; clicks?: number | null }[];
  vpn?: number;
  vpnPct?: number;
  vpnEnabled?: boolean;
  vpnCoverage?: number;
}

/**
 * Device labels the UA parser uses for non-humans.
 *
 * Matched exactly rather than by substring: "robot" would be a false positive on a device
 * named that, and more importantly a substring test on "bot" matches nothing else
 * useful while risking real device names.
 */
const BOT_DEVICE_LABELS = new Set(["bot", "crawler", "spider", "robot"]);

function countBotLabelledClicks(
  devices: TrafficQualityProps["devices"],
): number {
  if (!devices?.length) return 0;
  return devices.reduce((sum, d) => {
    const label = (d.device ?? d.name ?? "").trim().toLowerCase();
    if (!BOT_DEVICE_LABELS.has(label)) return sum;
    return sum + (d.clicks ?? 0);
  }, 0);
}

export function TrafficQualityStrip({
  human,
  bots,
  botPct,
  botsDetected,
  botDetectedPct,
  devices,
  vpn = 0,
  vpnPct = 0,
  vpnEnabled = false,
  vpnCoverage = 0,
}: TrafficQualityProps) {
  const botLabelled = countBotLabelledClicks(devices);
  // Bots the platform can see, as opposed to bots it removed. These are equal on a link with
  // filtering on, and differ by the whole bot volume on a link with it off.
  //
  // Three sources, and the max of all of them. `bots` is a floor because a filtered bot is a
  // detected bot by definition; the device labels stay in the calculation because
  // bot_detected is false on rows written before migration 074 wherever its backfill could
  // not recover them.
  const detectedBots = Math.max(bots, botsDetected ?? 0, botLabelled);
  const unfilteredBots = Math.max(0, detectedBots - bots);
  const filteringOff = unfilteredBots > 0;

  // The denominator is every click the platform saw, not just the ones it kept. Using
  // human + bots (both from is_bot) is what produced a 100% that could not be wrong.
  const total = Math.max(human + bots, detectedBots, 1);
  const realHuman = Math.max(0, total - detectedBots);

  // Prefer the backend's detected share; fall back to deriving it here.
  //
  // The fallback is not decoration. botDetectedPct arrives only from a backend that has
  // migration 074, and the derived figure also covers the case where detection came from the
  // device labels rather than the column. `botPct` is used only when nothing suggests there
  // are unfiltered bots, because it is the filtered share and answers a different question.
  const humanPct =
    botDetectedPct !== undefined
      ? 100 - botDetectedPct
      : filteringOff
        ? (realHuman / total) * 100
        : 100 - botPct;
  const botBarPct = Math.min(100, Math.max(0, 100 - humanPct));

  const good = !filteringOff;

  return (
    <div className="flex items-center justify-between gap-4 rounded-[10px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-4 py-3">
      <div className="flex min-w-0 items-center gap-3">
        {/* The icon follows the finding. A green shield above "99% of this is bots" is the
            same dishonesty as the percentage was. */}
        <span
          className={cn(
            "flex h-9 w-9 shrink-0 items-center justify-center rounded-[8px] ring-1",
            good
              ? "bg-emerald-500/10 ring-emerald-500/20"
              : "bg-amber-500/10 ring-amber-500/20",
          )}
        >
          {good ? (
            <IconShield size={15} className="text-[var(--success)]" />
          ) : (
            <IconShieldOff size={15} className="text-[var(--warning)]" />
          )}
        </span>
        <div className="min-w-0">
          <div className="text-[12px] font-medium text-[var(--text-100)]">
            <span
              className={cn(
                "font-mono tabular-nums",
                good ? "text-[var(--success)]" : "text-[var(--warning)]",
              )}
            >
              {humanPct.toFixed(0)}%
            </span>{" "}
            human traffic
          </div>
          <div className="text-[12px] text-[var(--text-300)]">
            {filteringOff ? (
              <>
                {/* Named plainly: "0 bot clicks filtered" is true but reads as good news when it
                    means the opposite. */}
                {detectedBots.toLocaleString()} bot click
                {detectedBots === 1 ? "" : "s"} detected
                {bots > 0
                  ? <> · {bots.toLocaleString()} filtered</>
                  : <> · none filtered, bot filtering is off for this traffic</>}
              </>
            ) : (
              <>
                {bots.toLocaleString()} bot click{bots === 1 ? "" : "s"} filtered
              </>
            )}
            {/* VPN is stated here rather than as a sibling stat. Next to Human and Bots it would
                read as a third bucket that sums with them. It is a property of traffic, not a
                category of it: a click is human or bot, and separately may or may not have arrived
                over a VPN, proxy, Tor or hosting IP. Hosting is why this number tracks the bot count
                so closely. */}
            {vpnEnabled && vpn > 0 && (
              <> · {vpn.toLocaleString()} of all clicks via VPN/proxy ({vpnPct.toFixed(1)}% of classified)</>
            )}
            {vpnEnabled && vpnCoverage > 0 && vpnCoverage < 99 && (
              <> · {vpnCoverage.toFixed(0)}% IP coverage</>
            )}
          </div>
        </div>
      </div>

      {/* Two segments, so the bar cannot disagree with the numbers beside it. */}
      <div className="hidden flex-1 max-w-xs items-center sm:flex">
        <div className="relative flex h-1.5 w-full overflow-hidden rounded-full bg-[rgba(var(--wash-rgb),0.06)]">
          <motion.div
            initial={{ width: 0 }}
            animate={{ width: `${humanPct}%` }}
            transition={{ duration: 0.8, ease: [0.16, 1, 0.3, 1] }}
            className="h-full bg-emerald-400"
          />
          <motion.div
            initial={{ width: 0 }}
            animate={{ width: `${botBarPct}%` }}
            transition={{ duration: 0.8, ease: [0.16, 1, 0.3, 1] }}
            className="h-full bg-rose-400"
          />
        </div>
      </div>

      <div className="hidden items-center gap-3 sm:flex">
        <QualityStat label="Human" value={realHuman} dotColor="bg-emerald-400" />
        <div className="h-4 w-px bg-[rgba(var(--wash-rgb),0.08)]" />
        <QualityStat
          label={filteringOff ? "Bots seen" : "Bots"}
          value={detectedBots}
          dotColor="bg-rose-400"
        />
      </div>
    </div>
  );
}

function QualityStat({
  label,
  value,
  dotColor,
}: {
  label: string;
  value: number;
  dotColor: string;
}) {
  return (
    <div className="flex items-center gap-1.5">
      <span className={cn("h-1.5 w-1.5 rounded-full", dotColor)} />
      <span className="text-[11px] font-medium uppercase tracking-wider text-[var(--text-300)]">
        {label}
      </span>
      <span className="font-mono text-[12px] font-semibold tabular-nums text-[var(--text-100)]">
        {value.toLocaleString()}
      </span>
    </div>
  );
}

