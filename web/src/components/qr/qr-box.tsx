"use client";

import { useState } from "react";
import { IconDownload, IconPencil } from "@tabler/icons-react";
import { StyledQR } from "./styled-qr";
import { QRBuilder } from "./qr-builder";
import { buildQROptions, DEFAULT_STYLES, qrSurfaceStyle, stylesFromRecord, type QRStyles } from "./qr-style";
import { toScanUrl } from "@/lib/link-slug";
import type { QRCodeRecord } from "@/lib/api";
import { cn } from "@/lib/utils";
import { toast } from "sonner";
import { useFeature } from "@/lib/hooks/use-plan-features";
import { useUpgrade } from "@/components/billing/premium-lock";

/**
 * Compact QR card for placing inside another screen.
 *
 * The code sits in a labelled box where it belongs, and the designer is one click
 * away behind the pencil for the minority of people who want to style it. A
 * full-height side panel would read as "you have gone somewhere" rather than "here
 * is your code", and would stack on top of the panel it was opened from.
 *
 * Encodes the /q/ scan URL, not the plain short link, so a scan is attributed as a
 * scan. The box is a preview of a real artefact, so it has to encode what the
 * download encodes.
 */
export function QRBox({
  /** Short link to encode, e.g. https://trims.app/spring. The /q/ prefix is added. */
  shortUrl,
  /** A saved QR whose stored design should be reflected. Omit for a default code. */
  record,
  /**
   * Design to render when there is no saved record yet.
   *
   * The create-link dialog needs this: the user designs a code before the link
   * exists, so there is no record to read from, and without it the success panel
   * would show a plain black code seconds after they picked a gradient. A record,
   * when present, still wins: it is the persisted truth.
   */
  styles: stylesOverride,
  label = "QR Code",
  /**
   * Rendered edge length of the code.
   *
   * Defaults small because the box is also used inline next to form fields. The
   * link-created panel passes a large value: there the QR is one of the two things
   * on screen worth looking at, and a 76px code centred in a full-width box read as
   * an afterthought.
   */
  size = 76,
  className,
}: {
  shortUrl: string;
  record?: QRCodeRecord | null;
  styles?: QRStyles;
  label?: string;
  size?: number;
  className?: string;
}) {
  const [builderOpen, setBuilderOpen] = useState(false);
  const [downloading, setDownloading] = useState(false);
  const canQR = useFeature("qr_code");
  const openUpgrade = useUpgrade();
  const styles = record ? stylesFromRecord(record) : (stylesOverride ?? DEFAULT_STYLES);
  const encoded = toScanUrl(shortUrl);

  // Downloads directly at print resolution instead of opening the designer. The
  // icon promises a file, so it has to produce one: routing it to a dialog is the
  // kind of small dishonesty that teaches people not to trust the buttons.
  const download = async () => {
    // Gated like saving: the record this box shows is only created on plans with
    // qr_code, and when that save was refused the box still holds the design the
    // user picked. Downloading it anyway handed out the Pro-styled file the server
    // had just declined.
    if (!canQR) {
      openUpgrade({ feature: "qr_code", requiredPlan: "pro" });
      return;
    }
    setDownloading(true);
    try {
      const { default: QRCodeStyling } = await import("qr-code-styling");
      const instance = new QRCodeStyling(buildQROptions({ value: encoded, size: 1024, styles }));
      await instance.download({ name: record?.name || "qr-code", extension: "png" });
    } catch {
      toast.error("Could not generate the file");
    } finally {
      setDownloading(false);
    }
  };

  return (
    <div className={cn("space-y-1.5", className)}>
      <div className="flex items-center justify-between">
        <span className="text-[12px] font-medium uppercase tracking-[0.05em] text-[var(--text-300)]">
          {label}
        </span>
      </div>

      <div className="relative flex items-center justify-center rounded-[var(--r-lg)] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-3">
        {/* The code is rendered on its own background colour rather than the card's,
            because that is what a scanner sees and what the exported file contains.
            A white code floated on a tinted card looks like it has a border that the
            download will not have. */}
        <div
          className="rounded-[var(--r-sm)] p-2"
          style={qrSurfaceStyle(styles)}
        >
          <StyledQR value={encoded} size={size} styles={styles} renderAs="svg" />
        </div>

        {/* Edit and download sit in the corner rather than as a button row, so the
            box stays the size of a QR code and not the size of a toolbar. */}
        <div className="absolute right-2 top-2 flex flex-col gap-1">
          <button
            type="button"
            onClick={() =>
              canQR ? setBuilderOpen(true) : openUpgrade({ feature: "qr_code", requiredPlan: "pro" })
            }
            title="Customize QR code"
            aria-label="Customize QR code"
            className="flex h-7 w-7 items-center justify-center rounded-[var(--r-sm)] border border-[var(--border-subtle)] bg-[var(--bg-base)] text-[var(--text-300)] transition-colors hover:border-[var(--border-default)] hover:text-[var(--text-100)]"
          >
            <IconPencil size={13} stroke={1.6} />
          </button>
          <button
            type="button"
            onClick={download}
            disabled={downloading}
            title={canQR ? "Download PNG" : "Download PNG (Pro)"}
            aria-label="Download QR code as PNG"
            className="flex h-7 w-7 items-center justify-center rounded-[var(--r-sm)] border border-[var(--border-subtle)] bg-[var(--bg-base)] text-[var(--text-300)] transition-colors hover:border-[var(--border-default)] hover:text-[var(--text-100)] disabled:opacity-50"
          >
            <IconDownload size={13} stroke={1.6} />
          </button>
        </div>
      </div>

      {/* Rendered as a sibling, not a child of the box, so the dialog is not inside a
          container that scrolls or clips. */}
      <QRBuilder
        open={builderOpen}
        onOpenChange={setBuilderOpen}
        initialUrl={encoded}
        editQR={record ?? null}
      />
    </div>
  );
}
