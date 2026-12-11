"use client";

import { useMemo } from "react";
import { useAuth } from "@/lib/auth-context";
import { formattersFor, type DateFormatters } from "@/lib/datetime";

/**
 * Date formatters bound to the signed-in user's chosen time zone.
 *
 * Reads the preference from the auth profile rather than localStorage, so the
 * choice follows the user between browsers: the old picker only ever wrote to
 * localStorage, and nothing read it back.
 *
 * While the profile is loading, `user` is null and this falls back to the
 * browser's zone. For someone whose saved zone matches their machine (the common
 * case) nothing visibly changes; for anyone else the timestamps settle once the
 * profile arrives. That beats blocking every table on an auth round trip.
 */
export function useDateFormat(): DateFormatters {
  const { user } = useAuth();
  const preferred = user?.timezone ?? "";
  return useMemo(() => formattersFor(preferred), [preferred]);
}
