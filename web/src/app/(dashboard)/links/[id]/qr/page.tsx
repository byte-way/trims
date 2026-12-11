import { redirect } from "next/navigation";

export const runtime = "edge";

/**
 * Everything QR Studio offered is in the Create QR card, on the QR Codes page and
 * under "Get QR Code" on a link, and a code's scan analytics open from its details
 * on the QR Codes page. This route sends old bookmarks to that list instead of a
 * 404.
 */
export default function QRStudioMoved() {
  redirect("/qr");
}
