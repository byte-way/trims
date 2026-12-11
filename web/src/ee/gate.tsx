import { notFound } from "next/navigation";
import { whiteLabelEnabled } from "./flags";

/** Layout for the (ee) route groups: their pages 404 when white-label is off. */
export default function WhiteLabelGate({ children }: { children: React.ReactNode }) {
  if (!whiteLabelEnabled) notFound();
  return <>{children}</>;
}
