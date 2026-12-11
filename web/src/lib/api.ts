// TRIMS API client
// Centralized fetch wrapper with typed endpoints for TanStack Query

import { API_ORIGIN, backendUrl } from "@/lib/backend";

// Same-origin ("") in local dev; the backend origin (e.g. https://api.trims.app)
// in production, since Cloudflare Pages can't proxy /api to an external origin.
const API_BASE = API_ORIGIN;

/** QR error-correction levels, matching the backend CHECK on qr_codes. */
type QRErrorLevel = "L" | "M" | "Q" | "H";

/**
 * A saved QR code as the list endpoint returns it.
 *
 * The design half (gradient, error correction, quiet zone, logo size) is only
 * persisted from migration 046 onward. The backend COALESCEs every one of those
 * columns, so rows created before it read back as the builder's defaults rather
 * than null, which is what they were effectively rendered with anyway.
 */
export interface QRCodeRecord {
  id: string;
  name: string;
  type: string;
  url: string;
  /** Legacy alias for foreground_color, kept because the QR list renders from it. */
  color: string;
  /** Attached link's internal analytics key. Not the path a visitor uses. */
  shortCode: string;
  /**
   * Attached link's user-facing slug: the one to display. Differs from shortCode
   * whenever the link has a custom alias. See lib/link-slug.ts.
   */
  linkSlug?: string;
  /** Attached link's custom-domain host, "" for the platform domain. */
  linkDomain?: string;
  /** True when the attached link has been deleted (the QR no longer redirects). */
  linkDeleted?: boolean;
  scans: number;
  status: string;
  createdAt: string;
  linkId?: string;
  foreground_color?: string;
  background_color?: string;
  dot_style?: string;
  eye_style?: string;
  logo_url?: string;
  gradient_enabled?: boolean;
  gradient_start?: string;
  gradient_end?: string;
  error_correction_level?: QRErrorLevel;
  quiet_zone?: number;
  logo_size?: number;
  /** Design options with no column of their own (migration 085). {} on older rows. */
  design_extra?: QRDesignExtra;
}

/**
 * The QR Studio options qr_codes has no flat column for, stored as one object.
 * Every key is optional; an absent key means the builder's default. The backend
 * validates each value against the same rules as the QR renderer.
 */
export interface QRDesignExtra {
  shape?: "square" | "circle";
  corner_dot_style?: "square" | "dot";
  /** Empty or absent: the corners follow the code colour. */
  corner_square_color?: string;
  corner_dot_color?: string;
  gradient_type?: "linear" | "radial";
  /** Degrees, 0-359. Linear gradients only. */
  gradient_rotation?: number;
  /** A third gradient stop, between gradient_start and gradient_end. */
  gradient_mid?: string;
  background_transparent?: boolean;
  background_gradient?: {
    type: "linear" | "radial";
    rotation: number;
    color_stops: { offset: number; color: string }[];
  };
  /** Space around the logo, in pixels at a 1000px render (0-40). */
  logo_margin?: number;
  /** Colour of a plate behind the logo; absent means no plate. */
  logo_background?: string;
}

/** Fields accepted by QR create and update. */
export interface QRCodeWriteBody {
  workspace_id?: string;
  link_id?: string;
  name?: string;
  qr_type?: "dynamic" | "static";
  destination_url?: string;
  dot_style?: string;
  eye_style?: string;
  foreground_color?: string;
  background_color?: string;
  logo_url?: string;
  gradient_enabled?: boolean;
  gradient_start?: string;
  gradient_end?: string;
  error_correction_level?: QRErrorLevel;
  quiet_zone?: number;
  logo_size?: number;
  /** Always sent by the builder, so a save also clears options that were turned off. */
  design_extra?: QRDesignExtra;
}

export class ApiError extends Error {
  constructor(
    public status: number,
    public statusText: string,
    public body?: unknown
  ) {
    // Surface the backend's precise message ({"error": "..."} or {"message": "..."})
    // instead of a generic "API Error 403: Forbidden". Callers that read
    // err.message now get the exact reason; body stays available for structured
    // handling (e.g. the upgrade-modal code check below).
    const b = body as { error?: unknown; message?: unknown } | null | undefined;
    const precise =
      b && typeof b.error === "string" && b.error.trim()
        ? b.error
        : b && typeof b.message === "string" && b.message.trim()
          ? b.message
          : `API Error ${status}: ${statusText}`;
    super(precise);
    this.name = "ApiError";
  }
}

async function fetcher<T>(
  url: string,
  options?: RequestInit,
  /** Internal: set on the single retry after a step-up prompt, to stop a loop. */
  _isStepUpRetry = false
): Promise<T> {
  const isFormData = typeof FormData !== "undefined" && options?.body instanceof FormData;
  const res = await fetch(`${API_BASE}${url}`, {
    credentials: "include",
    ...options,
    headers: {
      ...(isFormData ? {} : { "Content-Type": "application/json" }),
      ...(options?.headers ?? {}),
    },
  });

  if (!res.ok) {
    const body = await res.json().catch(() => null);

    // Operator step-up ({code:"step_up_required"}) opens the 2FA prompt and, on
    // success, replays the original request exactly once.
    //
    // This is handled centrally for the same reason `upgrade_required` is: doing
    // it per call site means every new privileged action has to remember, and
    // three of them already didn't. The link-takedown, domain re-verify and
    // login-lockout tools all fired straight at the server, got this 403, and
    // showed its message as a toast with no way to satisfy it, so those
    // features were completely unusable.
    if (
      res.status === 403 &&
      body &&
      (body as { code?: string }).code === "step_up_required" &&
      !_isStepUpRetry &&
      // A string body can be replayed; a stream or FormData cannot be re-read,
      // so those fall through to a normal error rather than sending
      // an empty second request.
      (options?.body === undefined || typeof options.body === "string")
    ) {
      try {
        const mod = await import("@/lib/store/step-up-store");
        // The server has just told us the window is closed, so its answer
        // overrides whatever the local timestamp believes.
        mod.useStepUpStore.getState().invalidate();
        const verified = await mod.ensureStepUp(true);
        if (verified) return fetcher<T>(url, options, true);
      } catch {
        /* fall through to the normal error path */
      }
    }

    // Plan-gate responses ({code:"upgrade_required"}) trigger the global upgrade
    // modal automatically, so any premium 403 surfaces a buy-plan prompt instead
    // of a generic error: no per-page wiring required.
    if (res.status === 403 && body && (body as { code?: string }).code === "upgrade_required") {
      const b = body as { feature?: string; requiredPlan?: string; error?: string };
      try {
        // Lazy import to avoid any load-order coupling with the store.
        const mod = await import("@/lib/store/upgrade-store");
        mod.triggerUpgrade({ feature: b.feature, requiredPlan: b.requiredPlan, message: b.error });
      } catch {
        /* no-op */
      }
    }
    throw new ApiError(res.status, res.statusText, body);
  }

  // A 204 or empty body is a success with nothing to parse, so res.json() is
  // not called on it.
  if (res.status === 204 || res.headers.get("content-length") === "0") {
    return undefined as T;
  }
  const text = await res.text();
  return (text ? JSON.parse(text) : undefined) as T;
}

export const apiFetch = fetcher;

/**
 * A campaign as the UI consumes it (camelCase).
 *
 * The API replies with snake_case keys and, for absent dates, PostgreSQL's zero
 * timestamp ("0001-01-01T00:00:00Z") rather than null, normalizeCampaign maps
 * both so callers never have to special-case either.
 *
 * `status` is a plain string: the API validates it against
 * active | paused | ended | scheduled, and the UI renders an unrecognised value
 * verbatim instead of guessing at a label.
 */
export interface Campaign {
  id: string;
  name: string;
  status: string;
  description: string;
  utmSource: string;
  utmMedium: string;
  utmCampaign: string;
  startDate?: string;
  endDate?: string;
  createdAt: string;
  updatedAt: string;
  linkCount: number;
  /** Clicks excluding detected bots, for the chosen window. */
  humanClicks: number;
  sales: number;
  /** Revenue in the headline currency (minor units); undefined when there were no sales. */
  revenue?: number;
  currency?: string;
  revenueByCurrency: CurrencyTotal[];
  mixedCurrency: boolean;
  parentId?: string;
  ownerId?: string;
  ownerName?: string;
  inactiveBehavior: CampaignInactiveBehavior;
}

export type CampaignInactiveBehavior = "keep" | "fallback";
export type CampaignStatus = "active" | "paused" | "ended" | "scheduled";
/** Reporting window. "all" is all time. */
export type CampaignDays = "7" | "30" | "90" | "365" | "all";

/** Revenue in one currency. Amounts in different currencies are never summed. */
export interface CurrencyTotal {
  currency: string;
  amount: number;
  sales: number;
  customers?: number;
}

interface RawCampaign {
  id: string;
  name: string;
  status: string;
  description?: string;
  utm_source?: string;
  utm_medium?: string;
  utm_campaign?: string;
  start_date?: string | null;
  end_date?: string | null;
  created_at?: string;
  updated_at?: string;
  link_count?: number;
  human_clicks?: number;
  sales?: number;
  revenue?: number;
  currency?: string;
  revenue_by_currency?: CurrencyTotal[] | null;
  mixed_currency?: boolean;
  parent_id?: string;
  owner_id?: string;
  owner_name?: string;
  inactive_behavior?: string;
}

/**
 * The campaign detail response. Every number covers the same window (`days`).
 * Money fields are minor units. Optional fields are omitted rather than sent as
 * 0/null, so a missing conversionRate means "no clicks yet" and a missing
 * roiPercent comes with `roiNote` saying why it can't be computed.
 */
export interface CampaignDetail {
  id: string;
  name: string;
  status: string;
  description?: string;
  utmSource: string;
  utmMedium: string;
  utmCampaign: string;
  createdAt: string;
  updatedAt?: string;
  startDate?: string;
  endDate?: string;
  /** 0 = all time. */
  days: number;
  /** All clicks including detected bots. */
  totalClicks: number;
  humanClicks: number;
  botClicks: number;
  uniqueVisitors: number;
  linkCount: number;
  leads: number;
  sales: number;
  customers: number;
  revenue: number;         // minor units, headline currency
  currency: string;
  revenueByCurrency: CurrencyTotal[];
  mixedCurrency: boolean;
  conversionRate?: number; // percent; absent when there are no clicks
  revenuePerClick?: number;// minor units; absent when there are no clicks
  budget?: number;         // minor units; absent when no budget set
  budgetCurrency?: string;
  adSpend?: number;        // minor units; spend synced from a connected ad account (0 when none)
  adSpendMixedCurrency?: boolean;
  costBasis?: "synced" | "budget"; // which cost ROI was computed from
  roiPercent?: number;
  /** Why ROI is missing, or what it does not cover. */
  roiNote?: string;
  cac?: number;            // minor units; absent when no cost or no customers
  inactiveBehavior: CampaignInactiveBehavior;
  fallbackUrl: string;
  defaultDomainId: string;
  defaultQrStyle?: Record<string, unknown>;
  owner?: { id: string; name: string; email: string };
  parent?: { id: string; name: string };
  children: Array<{ id: string; name: string; status: string }>;
}

export interface CampaignLinkRow {
  id: string;
  shortCode: string;
  alias: string;
  shortUrl: string;
  originalUrl: string;
  destination: string;
  title: string;
  /** Lifetime, including bots. */
  clickCount: number;
  /** Window, excluding bots. */
  humanClicks: number;
  sales: number;
  /** Minor units in the response's `currency`. */
  revenue: number;
  utmSource: string;
  utmMedium: string;
  utmCampaign: string;
  archived: boolean;
  hasPassword: boolean;
  createdAt: string;
}

export interface CampaignLinksPage {
  links: CampaignLinkRow[];
  total: number;
  limit: number;
  offset: number;
  currency: string;
  days: number;
}

export interface CampaignBreakdownRow {
  label: string;
  value: number;
}

export interface CampaignAnalytics {
  days: number;
  currency: string;
  timeseries: Array<{ date: string; clicks: number; unique: number }>;
  conversions: Array<{ date: string; sales: number; revenue: number }>;
  links: CampaignBreakdownRow[];
  countries: CampaignBreakdownRow[];
  devices: CampaignBreakdownRow[];
  referrers: CampaignBreakdownRow[];
  channels: CampaignBreakdownRow[];
}

export interface CampaignActivityItem {
  id: string;
  type: string;
  label: string;
  time: string;
  actor: string;
}

export type UTMField = "utm_source" | "utm_medium" | "utm_campaign";

export interface UTMRule {
  field: UTMField;
  allowedValues: string[];
  /** Matched against the whole value. */
  pattern: string;
  required: boolean;
}

/** Fields shared by campaign create and edit. Undefined means "leave unchanged". */
export interface CampaignInput {
  name?: string;
  status?: CampaignStatus;
  description?: string;
  utmSource?: string;
  utmMedium?: string;
  utmCampaign?: string;
  startDate?: string;
  endDate?: string;
  // Budget in minor units (cents), used to compute ROI and CAC.
  budgetMinor?: number;
  budgetCurrency?: string;
  ownerId?: string;
  parentId?: string;
  inactiveBehavior?: CampaignInactiveBehavior;
  fallbackUrl?: string;
  defaultDomainId?: string;
}

function campaignBody(data: CampaignInput): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  const map: Array<[keyof CampaignInput, string]> = [
    ["name", "name"], ["status", "status"], ["description", "description"],
    ["utmSource", "utm_source"], ["utmMedium", "utm_medium"], ["utmCampaign", "utm_campaign"],
    ["startDate", "start_date"], ["endDate", "end_date"],
    ["budgetMinor", "budget_minor"], ["budgetCurrency", "budget_currency"],
    ["ownerId", "owner_id"], ["parentId", "parent_id"],
    ["inactiveBehavior", "inactive_behavior"], ["fallbackUrl", "fallback_url"],
    ["defaultDomainId", "default_domain_id"],
  ];
  for (const [k, wire] of map) {
    if (data[k] !== undefined) out[wire] = data[k];
  }
  return out;
}

function daysParam(days?: CampaignDays): string {
  return days ? `days=${encodeURIComponent(days)}` : "";
}

/** One attribution model, as described by the backend catalogue. */
export interface AttributionModel {
  id: string;
  label: string;
  description: string;
  /** False for models that hand all credit to a single touch. */
  multiTouch: boolean;
}

/**
 * One dimension value's share of credit.
 *
 * `conversions` is fractional under multi-touch models: a conversion touched by three
 * channels contributes a third to each, so these must not be summed and expected to
 * be whole numbers.
 */
export interface AttributionCreditRow {
  key: string;
  label: string;
  conversions: number;
  revenueMinor: number;
  /** Unweighted touch count, showing reach independent of credit. */
  touches: number;
}

/** Whether multi-touch is even relevant to this workspace's data. */
export interface AttributionPathSummary {
  /** Conversions built into the ledger in the window, unattributed included. */
  conversions: number;
  attributed: number;
  unattributed: number;
  singleTouch: number;
  multiTouch: number;
  avgTouches: number;
  avgDaysToConvert: number;
  longestPath: number;
}

/** A model's un-limited total over the whole window. */
export interface AttributionTotals {
  conversions: number;
  revenueMinor: number;
  touches: number;
}

/** One model's headline numbers, for side-by-side comparison. */
export interface AttributionModelTotal {
  model: string;
  label: string;
  /** The dimension value this model credits most, where models disagree. */
  top?: string;
  topKey?: string;
  topRevenueMinor: number;
  /** Top value's credited conversions (lead reports have no revenue). */
  topConversions?: number;
  totalRevenueMinor: number;
  conversions: number;
}

interface AttributionJourneyStep {
  source: string;
  medium?: string;
  utmCampaign?: string;
  channel: string;
  shortCode?: string;
  campaign?: string;
  country?: string;
  device?: string;
  referrerHost?: string;
  occurredAt: string;
  isDirect: boolean;
}

export interface AttributionJourney {
  conversionId: string;
  conversionType: string;
  customerName?: string;
  customerEmail?: string;
  revenueMinor: number;
  currency: string;
  convertedAt: string;
  daysToConvert: number;
  steps: AttributionJourneyStep[];
}

/** Revenue retention for one acquisition cohort (report currency only). */
export interface RevenueCohort {
  cohort: string;
  size: number;
  payingCustomers: number;
  periods: Array<{ offset: number; active: number; percent: number; revenueMinor: number }>;
  totalRevenueMinor: number;
  avgRevenuePerCustomer: number;
  avgRevenuePerPayingCustomer: number;
}

/** Lifetime value grouped by the customer's first-touch source. */
export interface LifetimeValueRow {
  source: string;
  label?: string;
  customers: number;
  payingCustomers: number;
  totalRevenueMinor: number;
  /** Per acquired customer (non-payers count as 0). */
  avgRevenuePerCustomer: number;
  avgRevenuePerPayingCustomer: number;
  avgLifetimeMinor: number;
  repeatRate: number;
}

/** sale = revenue-bearing conversions, lead = signups, all = both. */
type AttributionType = "sale" | "lead" | "all";

/** Echoed by every windowed attribution response. */
export interface AttributionWindow {
  type: AttributionType;
  days: number;
  timezone: string;
}

/** Money reports cover one currency; others are listed, never summed in. */
export interface AttributionCurrency {
  currency: string;
  currencies: string[];
  mixedCurrency: boolean;
}

/** How much of the workspace's conversions attribution can explain. */
export interface AttributionCoverage extends AttributionWindow {
  conversions: number;
  withPath: number;
  multiTouch: number;
  unattributed: number;
  pending: number;
  coveragePct: number;
  trackingScriptSeen: boolean;
  identifiedVisitors: number;
  builder: { lastRunAt: string | null; lastError: string | null; cursorAt: string | null; processedTotal: number };
}

export interface AttributionSettings {
  lookbackDays: number;
  halfLifeDays: number;
  timezone: string;
  effectiveTimezone: string;
  updatedAt: string | null;
}

export interface AttributionParams {
  model?: string;
  dimension?: string;
  days?: number;
  type?: AttributionType;
  currency?: string;
  limit?: number;
}

/** A detected unusual movement in a metric. */
export interface AnomalyRow {
  id: string;
  metric: "clicks" | "conversions" | "revenue" | string;
  observedOn: string;
  direction: "spike" | "drop";
  actual: number;
  expected: number;
  score: number;
  severity: "info" | "warning" | "critical";
  summary: string;
  currency?: string;
  acknowledged: boolean;
  createdAt: string;
}

/** ok = enough history to judge; otherwise "nothing unusual" would mean nothing. */
export type AnomalyDetectorStatus = "ok" | "insufficient_data" | "no_data";

/** Net revenue in one currency (refunds subtracted). Never summed across currencies. */
interface CurrencyRevenue {
  currency: string;
  amount: number;
  sales: number;
}

export interface CustomerRow {
  id: string;
  name: string | null;
  email: string | null;
  externalId: string | null;
  leads: number;
  sales: number;
  /** Net revenue in the primary currency. */
  saleAmount: number;
  currency?: string;
  revenueByCurrency: CurrencyRevenue[];
  mixedCurrency: boolean;
  createdAt: string;
  country?: string | null;
  linkId?: string | null;
  link?: { id: string; shortCode: string; url?: string | null } | null;
}

export interface CustomerListParams {
  search?: string;
  page?: number;
  pageSize?: number;
  sortBy?: string;
  sortDir?: string;
  period?: string;
  linkId?: string;
  country?: string;
  hasSale?: boolean;
}

function attributionQS(workspaceId: string, p?: AttributionParams): string {
  const sp = new URLSearchParams({ workspace: workspaceId });
  if (p?.model) sp.set("model", p.model);
  if (p?.dimension) sp.set("dimension", p.dimension);
  if (p?.days) sp.set("days", String(p.days));
  if (p?.type) sp.set("type", p.type);
  if (p?.currency) sp.set("currency", p.currency);
  if (p?.limit) sp.set("limit", String(p.limit));
  return sp.toString();
}

function customerQS(workspaceId: string, p?: CustomerListParams): string {
  const sp = new URLSearchParams({ workspaceId });
  if (p?.search) sp.set("search", p.search);
  if (p?.page) sp.set("page", String(p.page));
  if (p?.pageSize) sp.set("pageSize", String(p.pageSize));
  if (p?.sortBy) sp.set("sortBy", p.sortBy);
  if (p?.sortDir) sp.set("sortDir", p.sortDir);
  if (p?.period) sp.set("period", p.period);
  if (p?.linkId) sp.set("linkId", p.linkId);
  if (p?.country) sp.set("country", p.country);
  if (p?.hasSale !== undefined) sp.set("hasSale", String(p.hasSale));
  return sp.toString();
}

/**
 * What one ad platform requires and supports, served by the backend registry.
 *
 * The connect form is generated from `fields` rather than hand-written per platform,
 * which is what keeps the UI from offering a credential the backend does not read, or
 * a platform it has no sender for.
 *
 * `requiresExternalApproval` distinguishes "built but waiting on Google/LinkedIn to
 * approve something" from "not implemented". Those are different states and conflating
 * them wastes a user's time on a form that could never have completed.
 */
export interface AdPlatformCapability {
  platform: string;
  label: string;
  auth: "token" | "oauth";
  delivery: boolean;
  spendSync: boolean;
  testEvents: boolean;
  /** True when the platform's conversion upload requires its own click ID (Google). */
  needsAdClickId: boolean;
  requiresExternalApproval: boolean;
  blockedReason?: string;
  fields: Array<{
    key: string;
    label: string;
    help: string;
    placeholder: string;
    required: boolean;
    secret: boolean;
  }>;
  eventNames?: Record<string, string>;
}

/**
 * One connected ad-platform account.
 *
 * Credentials are write-only: `connected` and `hasToken` report that a credential
 * exists, and the token itself is never returned by a read.
 */
export interface AdDestination {
  id: string;
  platform: string;
  name: string;
  accountId: string;
  adAccountId?: string;
  loginCustomerId?: string;
  hasToken: boolean;
  /** True when a usable credential exists: the refresh token for OAuth platforms. */
  connected: boolean;
  oauthScopes?: string;
  tokenExpiresAt?: string;
  testCode?: string;
  enabled: boolean;
  lastStatus?: string;
  lastDeliveredAt?: string;
  lastSpendSyncedAt?: string;
  lastSpendError?: string;
  lastError?: string;
  lastTestAt?: string;
  lastTestStatus?: string;
  lastTestError?: string;
  createdAt: string;
  delivered: number;
  pending: number;
  failed: number;
  dead: number;
  health: AdDestinationHealth;
  healthReason?: string;
}

/** Health is computed server-side so every surface agrees on what "healthy" means. */
type AdDestinationHealth =
  | "blocked"     // waiting on an external approval or server config
  | "setup"       // no credentials yet
  | "off"         // configured but switched off
  | "ready"       // tested successfully, not yet enabled
  | "waiting"     // live, no conversions yet
  | "delivering"  // working
  | "retrying"    // transient failures being retried
  | "error";      // conversions could not be delivered

/** Go's zero time, which the API emits for a NULL date column. */
function realDate(value?: string | null): string | undefined {
  if (!value) return undefined;
  return value.startsWith("0001-01-01") ? undefined : value;
}

function normalizeCampaign(raw: RawCampaign): Campaign {
  return {
    id: raw.id,
    name: raw.name,
    status: raw.status,
    description: raw.description ?? "",
    utmSource: raw.utm_source ?? "",
    utmMedium: raw.utm_medium ?? "",
    utmCampaign: raw.utm_campaign ?? "",
    startDate: realDate(raw.start_date),
    endDate: realDate(raw.end_date),
    createdAt: raw.created_at ?? new Date(0).toISOString(),
    updatedAt: raw.updated_at ?? raw.created_at ?? new Date(0).toISOString(),
    linkCount: raw.link_count ?? 0,
    humanClicks: raw.human_clicks ?? 0,
    sales: raw.sales ?? 0,
    revenue: raw.revenue,
    currency: raw.currency,
    revenueByCurrency: raw.revenue_by_currency ?? [],
    mixedCurrency: raw.mixed_currency ?? false,
    parentId: raw.parent_id || undefined,
    ownerId: raw.owner_id || undefined,
    ownerName: raw.owner_name || undefined,
    inactiveBehavior: raw.inactive_behavior === "fallback" ? "fallback" : "keep",
  };
}

export interface Link {
  id: string;
  /** Internal, globally-unique identifier (used for analytics endpoints). */
  shortCode: string;
  /** User-facing slug shown in the short URL; unique per (domain, alias). */
  alias?: string;
  shortUrl: string;
  originalUrl: string;
  destination?: string;
  description?: string;
  clickCount: number;
  clicks?: number;
  uniqueVisitors?: number;
  hasPassword: boolean;
  createdAt: string;
  updatedAt?: string;
  title?: string;
  status?: string;
  tags?: string[];
  domain?: string;
  folderId?: string;
  expiresAt?: string;
  archived?: boolean;
  utmSource?: string;
  utmMedium?: string;
  utmCampaign?: string;
  utmTerm?: string;
  utmContent?: string;
  password?: string;
  maxClicks?: number;
  androidRedirect?: string;
  iosRedirect?: string;
  macosRedirect?: string;
  windowsRedirect?: string;
  linuxRedirect?: string;
  geoRules?: { country: string; url: string }[];
  malwareScan?: boolean;
  botFilter?: boolean;
  domainId?: string;
  /** A/B split testing (only returned by `api.links.detail`). */
  abEnabled?: boolean;
  abVariants?: { name: string; url: string; weight: number; clickCount?: number }[];
  /** Round-robin rotation (only returned by `api.links.detail`). */
  rotationEnabled?: boolean;
  rotationUrls?: string[];
  /** False when the current user can read the link but not modify it. */
  canEdit?: boolean;
  // Enhancements
  image?: string;
  video?: string;
  expiredUrl?: string;
  comments?: string;
  externalId?: string;
  proxy?: boolean;
  rewrite?: boolean;
  doIndex?: boolean;
  publicStats?: boolean;
  trackConversion?: boolean;
  leads?: number;
  sales?: number;
  saleAmount?: number;
}

interface DailyClick {
  date: string;
  clicks: number;
  unique_visitors: number;
}

interface CountryData {
  country: string;
  country_code?: string;
  clicks: number;
  pct: number;
}

interface DeviceData {
  device: string;
  clicks: number;
  pct: number;
}

interface ReferrerData {
  referrer: string;
  clicks: number;
  pct: number;
}

export interface ActivityEvent {
  id: string;
  type: string;
  label: string;
  detail: string;
  time: string;
}

interface Notification {
  id: string;
  type: string;
  title: string;
  message: string;
  read: boolean;
  createdAt: string;
  link?: string;
}

interface TopLink {
  alias: string;
  title?: string;
  originalUrl?: string;
  clicks: number;
  uniqueClicks: number;
  createdAt?: string;
}

interface AnalyticsCity {
  country: string;
  city: string;
  clicks: number;
  uniqueVisitors: number;
}

// Advanced analytics responses

/** Recent click events from /api/analytics/recent-clicks */
export interface RecentClickEvent {
  time: string;
  url: string;
  country: string;
  city: string;
  device: string;
  /** Device model, e.g. "iPhone", "Galaxy S22". Falls back to device type when unknown. */
  device_name?: string;
  browser: string;
  os: string;
  referer: string;
}

/** ML insights: /api/analytics/ml/{shortCode}.
 *  Either the full features object or a status pending/insufficient response. */
export interface MLTrendBlock {
  slope: number;
  r2: number;
  direction: "rising" | "falling" | "stable";
  growth_rate_pct: number;
  p_value: number;
}

export interface MLAnomalyBlock {
  count: number;
  dates: string[];
  latest_score: number;
  rate: number;
}

export interface MLForecastBlock {
  next_7_days: number[];
  upper: number[];
  lower: number[];
  confidence: number;
}

export interface MLSegmentRow {
  label: string;
  count: number;
  pct: number;
}

export interface MLDecayBlock {
  half_life_days: number;
  decay_rate: number;
}

export interface MLPatternBlock {
  peak_hour: number;
  best_day_of_week: number;
  worst_day_of_week: number;
  weekend_boost_pct: number;
}

/**
 * Measured composition of a link's traffic.
 *
 * The four rate fields are `null` when they have not been measured, and that
 * distinction matters: a missing measurement has to look missing, while zero
 * is a claim. Filling gaps with `bot_pct: 0` and `human_click_pct: 100` would let the
 * panel call traffic clean that the Performance card on the same screen shows as
 * mostly bots.
 */
export interface MLAudienceBlock {
  return_visitor_rate: number | null;
  dark_social_pct: number | null;
  bot_pct: number | null;
  human_click_pct: number | null;
  geographic_reach: number;
  geographic_diversity: string;
}

export interface MLInsightsFeatures {
  trend?: MLTrendBlock;
  anomaly?: MLAnomalyBlock;
  forecast?: MLForecastBlock;
  segments?: MLSegmentRow[];
  decay?: MLDecayBlock;
  pattern?: MLPatternBlock;
  audience?: MLAudienceBlock;
  computed_at?: string;
}

export interface MLInsightsPending {
  status: "insufficient_data" | "pending";
  message: string;
  current_clicks?: number;
  required_clicks?: number;
}

export type MLInsightsResponse = MLInsightsFeatures | MLInsightsPending;

export function isMLPending(r: MLInsightsResponse): r is MLInsightsPending {
  return typeof (r as MLInsightsPending).status === "string";
}

/** Forecast: /api/analytics/forecast/{shortCode} */
export interface ForecastResponse {
  forecast: { next_7_days: number[]; upper: number[]; lower: number[]; confidence: number };
  trend: { slope: number; intercept: number; r2: number; growth_rate_pct: number };
  series_length: number;
}

/** Cohort row: /api/analytics/cohorts (aggregate). */
export interface CohortResponse {
  cohortLabel: string;
  cohortSize: number;
  retentionValues: number[];
  periodLabels: string[];
}

/** Retention: /api/analytics/retention (aggregate). */
export interface RetentionResponse {
  series: { name: string; data: number[] }[];
  periodLabels: string[];
}

/** Dark social classification: /api/analytics/dark-social/{shortCode}. */
export interface DarkSocialResponse {
  total_clicks: number;
  dark_social_clicks: number;
  dark_social_pct: number;
  sources: Record<string, number>;
}

/** Performance metrics: /api/analytics/performance/{shortCode}. */
export interface PerformanceResponse {
  total_clicks: number;
  human_clicks: number;
  bot_percentage: number;
  avg_click_score: number;
  unique_sessions: number;
  percentile_rank: number;
  /**
   * How many links in the workspace have traffic. Required to interpret
   * percentile_rank: with two such links the busier one is the "100th percentile",
   * which says nothing. Optional so older cached responses still parse.
   */
  peer_count?: number;
}

/** Click alerts: /api/analytics/alerts/{shortCode}. */
export interface ClickAlert {
  id: string;
  alert_type: "spike" | "decay" | "bot_surge" | "milestone" | string;
  message: string;
  is_read: boolean;
  severity?: "low" | "medium" | "high" | "critical" | string;
  created_at: string;
}

interface BrowserData {
  browser: string;
  clicks: number;
  pct: number;
}

interface OSData {
  os: string;
  clicks: number;
  pct: number;
}

interface AnalyticsBreakdownRow {
  label?: string;
  source?: string;
  medium?: string;
  language?: string;
  name?: string;
  clicks?: number;
  count?: number;
  pct?: number;
  percentage?: number;
}

interface AnalyticsCampaignRow {
  name: string;
  status: string;
  clicks: number;
  unique_visitors: number;
  conversions: number;
  conversion_rate: number;
}

interface AnalyticsConversionRow {
  event: string;
  fires: number;
  unique: number;
  revenue: number;
  conversion_rate: number;
}

interface AnalyticsSecondaryData {
  languages?: AnalyticsBreakdownRow[];
  social_referrers?: AnalyticsBreakdownRow[];
  search_referrers?: AnalyticsBreakdownRow[];
  utm_sources?: AnalyticsBreakdownRow[];
  utm_mediums?: AnalyticsBreakdownRow[];
  campaigns?: AnalyticsCampaignRow[];
  conversion_events?: AnalyticsConversionRow[];
  referrer_categories?: AnalyticsBreakdownRow[];
}

export interface AnalyticsSummary {
  totalClicks: number;
  uniqueVisitors: number;
  activeLinks?: number;
  activeDays?: number;
  periodDays?: number;
  /** Backend `history_limited`: the plan's retention shortened the window. */
  historyLimited?: boolean;
  avgClicksPerDay?: number;
  avgClicksPerVisitor?: number;
  humanClicks?: number;
  /** Bots excluded from analytics. A link with bot filtering off reports 0 here. */
  botClicks?: number;
  /**
   * Bots the classifier saw, filtered or not. From bot_detected (migration 074).
   *
   * Undefined against a backend that predates the column, which is
   * distinguishable from 0: the traffic-quality panel falls back to the device
   * breakdown in that case.
   */
  botsDetected?: number;
  /** botsDetected - botClicks: bots the workspace is choosing to count. */
  botsUnfiltered?: number;
  /**
   * Share of classified traffic that was filtered as bots.
   *
   * Unchanged meaning. It reads 0 on a link with bot filtering off, which is why it
   * cannot answer "how much of this was human": botsDetectedPercentage does.
   */
  botPercentage?: number;
  /** Share of classified traffic the classifier identified as bots, filtered or not. */
  botsDetectedPercentage?: number;
  vpnClicks?: number;
  proxyClicks?: number;
  // Share of classified traffic that is anonymized, not share of all traffic.
  vpnPercentage?: number;
  // Coverage: how much traffic has been classified at all. A 3.5% VPN rate at
  // 98% coverage is a finding; the same rate at 5% coverage is noise.
  vpnClassifiedClicks?: number;
  vpnUnknownClicks?: number;
  vpnCoverage?: number;
  // False when ENABLE_VPN_DETECTION is off server-side, so the UI can tell "no
  // VPN traffic" apart from "detection never ran".
  vpnDetectionEnabled?: boolean;
  daily: DailyClick[];
  countries: CountryData[];
  devices: DeviceData[];
  referrers: ReferrerData[];
  browsers?: BrowserData[];
  operating_systems?: OSData[];
  hourlyDistribution?: number[][];
  secondary?: AnalyticsSecondaryData;
  prevPeriod?: {
    totalClicks: number;
    uniqueVisitors: number;
    activeLinks?: number;
    activeDays?: number;
    avgClicksPerDay?: number;
    avgClicksPerVisitor?: number;
    humanClicks?: number;
    botClicks?: number;
    botPercentage?: number;
  };
  darkSocialPercentage?: number;
  darkSocialClicks?: number;
  raw?: unknown;
}

export interface LinkAnalytics {
  shortCode: string;
  totalClicks: number;
  uniqueVisitors: number;
  activeLinks?: number;
  activeDays?: number;
  periodDays?: number;
  historyLimited?: boolean;
  avgClicksPerDay?: number;
  avgClicksPerVisitor?: number;
  daily: DailyClick[];
  countries: CountryData[];
  devices: DeviceData[];
  referrers: ReferrerData[];
  browsers?: BrowserData[];
  operating_systems?: OSData[];
  hourlyDistribution?: number[][];
  secondary?: AnalyticsSecondaryData;
  raw?: unknown;
}

export interface LinksResponse {
  links: Link[];
  total: number;
}

/**
 * Everything PATCH /api/links/:id accepts, in camelCase. `api.links.update`
 * maps these to the snake_case body the Go handler expects and omits any key
 * left `undefined`, so partial updates stay partial (sending `undefined` for a
 * field leaves it untouched; sending `""` clears it).
 */
export interface UpdateLinkPayload {
  destination?: string;
  title?: string;
  description?: string;
  comments?: string;
  externalId?: string;
  tags?: string[];
  folderId?: string;
  /** RFC3339 timestamp, or "" to remove the expiry. */
  expiresAt?: string;
  expiredUrl?: string;
  /** "" clears the password. Omit to leave it unchanged. */
  password?: string;
  image?: string;
  video?: string;
  proxy?: boolean;
  rewrite?: boolean;
  doIndex?: boolean;
  publicStats?: boolean;
  trackConversion?: boolean;
  archived?: boolean;
  malwareScan?: boolean;
  botFilter?: boolean;
  utmSource?: string;
  utmMedium?: string;
  utmCampaign?: string;
  utmTerm?: string;
  utmContent?: string;
  androidRedirect?: string;
  iosRedirect?: string;
  macosRedirect?: string;
  windowsRedirect?: string;
  linuxRedirect?: string;
  /** Replaces the full rule set. `[]` removes every rule. */
  geoRules?: { country: string; url: string }[];
}

export interface LinkListParams {
  page?: number;
  limit?: number;
  search?: string;
  workspaceId?: string;
  tags?: string[];
  domain?: string;
  folder?: string;
  statuses?: string[];
  from?: string;
  to?: string;
}

export interface CreateLinkPayload {
  url: string;
  customCode?: string;
  title?: string;
  password?: string;
  expiresInDays?: number;
  /** Exact expiry (RFC3339). Takes precedence over expiresInDays. */
  expiresAt?: string;
  captchaToken?: string;
  workspaceId?: string;
  domainId?: string;
  folderId?: string;
  tags?: string[];
  androidRedirect?: string;
  iosRedirect?: string;
  // Enhancements
  description?: string;
  image?: string;
  video?: string;
  expiredUrl?: string;
  comments?: string;
  externalId?: string;
  proxy?: boolean;
  rewrite?: boolean;
  doIndex?: boolean;
  publicStats?: boolean;
  trackConversion?: boolean;
  archived?: boolean;
  utmSource?: string;
  utmMedium?: string;
  utmCampaign?: string;
  utmTerm?: string;
  utmContent?: string;
}

export interface CreateLinkResponse {
  shortCode: string;
  alias?: string;
  shortUrl: string;
  id: string;
}

/**
 * Maximum number of links the backend's POST /api/links/bulk-create accepts in
 * a single request. Mirrors Dub's `bulkCreateLinksBodySchema.max(100)` limit.
 */
const BULK_LINKS_LIMIT = 100;

interface BulkCreateLinkResult {
  index: number;
  status: number;
  success: boolean;
  error?: string;
  link?: CreateLinkResponse;
}

export interface BulkCreateLinksResponse {
  created: number;
  failed: number;
  total: number;
  results: BulkCreateLinkResult[];
}

export interface Workspace {
  id: string;
  name: string;
  slug: string;
  logo?: string;
  plan?: string;
  description?: string;
  createdAt?: string;
  updatedAt?: string;
  /**
   * The caller's effective role in this workspace.
   *   "owner"  – workspaces.owner_id match, full control.
   *   "admin"  – manage members and settings.
   *   "editor" – create/edit links & content.
   *   "viewer" – read-only.
   *   "client" – restricted read (marketing-agency-style scoped access).
   * Undefined only in older responses that predate this field.
   */
  role?: "owner" | "admin" | "editor" | "viewer" | "client";
  // Branding / white-label. All are optional: free plans leave them null.
  // brand_color is a `#RRGGBB` hex; favicon_url and custom_dashboard_domain are
  // arbitrary URL/hostname; white_label toggles the "hide Trims branding" mode.
  brand_color?: string;
  favicon_url?: string;
  custom_dashboard_domain?: string;
  white_label?: boolean;
  settings?: Record<string, unknown>;
  limits?: Record<string, unknown>;
  billing?: Record<string, unknown>;
  memberCount?: number;
  linkCount?: number;
}

export interface WorkspaceUsage {
  linksUsed: number;
  linksLimit: number;
  domainsUsed: number;
  domainsLimit: number;
  membersUsed: number;
  membersLimit: number;
}

export interface Domain {
  id: string;
  domain: string;
  verified: boolean;
  sslStatus?: "pending" | "active" | "failed" | "disabled" | "inactive" | "provisioning";
  isDefault?: boolean;
  createdAt?: string;
  verificationToken?: string;
  cnameTarget?: string;
  txtRecord?: string;
  txtValue?: string;
  expired_url?: string;
  not_found_url?: string;
  placeholder?: boolean;
  archived?: boolean;
  /** Number of active (non-deleted) links attached to this domain. */
  linkCount?: number;
}

function normalizeDomain(raw: {
  id: string;
  domain: string;
  verified: boolean;
  ssl_status?: string;
  is_default?: boolean;
  created_at?: string;
  verification_token?: string;
  cname_target?: string;
  txt_record?: string;
  txt_value?: string;
  expired_url?: string;
  not_found_url?: string;
  placeholder?: boolean;
  archived?: boolean;
  link_count?: number;
}): Domain {
  return {
    id: raw.id,
    domain: raw.domain,
    verified: raw.verified,
    sslStatus: (raw.ssl_status as Domain["sslStatus"]) ?? "pending",
    isDefault: raw.is_default ?? false,
    createdAt: raw.created_at,
    linkCount: raw.link_count ?? 0,
    verificationToken: raw.verification_token,
    cnameTarget: raw.cname_target,
    txtRecord: raw.txt_record,
    txtValue: raw.txt_value,
    expired_url: raw.expired_url,
    not_found_url: raw.not_found_url,
    placeholder: raw.placeholder,
    archived: raw.archived,
  };
}

export interface Folder {
  id: string;
  name: string;
  color: string;
}

export interface Tag {
  id: string;
  name: string;
  color: string;
}

export interface TeamMember {
  id: string;
  /** The user's id (id is the membership). Undefined from older APIs. */
  userId?: string;
  name: string;
  email: string;
  picture: string | null;
  role: string;
  joinedAt: string;
  /** Only set when the server reports real activity; never synthesised. */
  lastActiveAt?: string;
}

export interface TeamInvite {
  id: string;
  email: string;
  role: string;
  status?: string;
  sentAt: string;
  expiresAt?: string;
  /** Server-computed: the invite can no longer be accepted. */
  expired?: boolean;
}

/** Outcome of one POST /api/team invite. */
export interface TeamInviteResult {
  id: string;
  email: string;
  role: string;
  /** Link the invitee can open directly. Share it when emailSent is false. */
  inviteUrl: string;
  emailSent: boolean;
}

interface BackendBreakdownRow {
  name?: string;
  country?: string;
  country_code?: string;
  source?: string;
  count?: number;
  clicks?: number;
  percentage?: number;
  pct?: number;
}

interface BackendAnalyticsSummary {
  summary?: {
    total_clicks?: number;
    unique_visitors?: number;
    active_links?: number;
    active_days?: number;
    period_days?: number;
    /** True when the plan's retention shortened the requested window. */
    history_limited?: boolean;
    avg_clicks_per_day?: number;
    avg_clicks_per_visitor?: number;
    human_clicks?: number;
    /** Bots that were excluded from analytics. Not the same as bots that exist. */
    bot_clicks?: number;
    /**
     * Bots the classifier saw, whether or not the link filtered them.
     *
     * Added with migration 074. is_bot records the action taken, not the
     * classification: a link with bot filtering off forces it false, so bot_clicks
     * reads 0 on exactly the traffic that is mostly bots. Optional because an older
     * backend does not send it.
     */
    bots_detected?: number;
    /** bots_detected - bot_clicks. Bots being counted. */
    bots_unfiltered?: number;
    /** Detected share. bot_percentage is unchanged and still means the filtered share. */
    bots_detected_percentage?: number;
    vpn_clicks?: number;
    proxy_clicks?: number;
    vpn_percentage?: number;
    vpn_classified_clicks?: number;
    vpn_unknown_clicks?: number;
    vpn_coverage?: number;
    vpn_detection_enabled?: boolean;
    bot_percentage?: number;
    prev_period?: {
      total_clicks?: number;
      unique_visitors?: number;
      active_links?: number;
      active_days?: number;
      avg_clicks_per_day?: number;
      avg_clicks_per_visitor?: number;
      human_clicks?: number;
      bot_clicks?: number;
      bot_percentage?: number;
    };
  };
  /** Some builds send these at the top level rather than inside `summary`. */
  period_days?: number;
  history_limited?: boolean;
  trends?: {
    daily_clicks?: DailyClick[];
  };
  demographics?: {
    devices?: BackendBreakdownRow[];
    browsers?: BackendBreakdownRow[];
    os?: BackendBreakdownRow[];
    countries?: BackendBreakdownRow[];
  };
  referrers?: BackendBreakdownRow[];
  hourly_distribution?: number[][];
  secondary?: AnalyticsSecondaryData;
}

export interface AnalyticsQueryParams {
  domains?: string[];
  campaigns?: string[];
  tags?: string[];
  countries?: string[];
  devices?: string[];
  referrerType?: string[];
  workspaceId?: string;
  filters?: unknown;
}

function normalizeBreakdown(
  rows: BackendBreakdownRow[] | undefined,
  labelKey: string,
) {
  return (rows ?? []).map((row) => {
    const label = row[labelKey as keyof BackendBreakdownRow] ?? row.name ?? row.country ?? row.source ?? "Unknown";
    const clicks = row.clicks ?? row.count ?? 0;
    const pct = row.pct ?? row.percentage ?? 0;
    return {
      [labelKey]: label,
      clicks,
      pct,
      country_code: row.country_code,
    };
  });
}

function normalizeAnalyticsSummary(raw: BackendAnalyticsSummary): AnalyticsSummary {
  const summary = raw.summary ?? {};
  const prevPeriod = summary.prev_period ?? {};
  return {
    totalClicks: summary.total_clicks ?? 0,
    uniqueVisitors: summary.unique_visitors ?? 0,
    activeLinks: summary.active_links ?? 0,
    activeDays: summary.active_days ?? 0,
    periodDays: summary.period_days ?? raw.period_days ?? 0,
    historyLimited: summary.history_limited ?? raw.history_limited,
    avgClicksPerDay: summary.avg_clicks_per_day ?? 0,
    avgClicksPerVisitor: summary.avg_clicks_per_visitor ?? 0,
    daily: raw.trends?.daily_clicks ?? [],
    countries: normalizeBreakdown(raw.demographics?.countries, "country") as unknown as CountryData[],
    devices: normalizeBreakdown(raw.demographics?.devices, "device") as unknown as DeviceData[],
    referrers: normalizeBreakdown(raw.referrers, "referrer") as unknown as ReferrerData[],
    browsers: normalizeBreakdown(raw.demographics?.browsers, "browser") as unknown as BrowserData[],
    operating_systems: normalizeBreakdown(raw.demographics?.os, "os") as unknown as OSData[],
    humanClicks: summary.human_clicks ?? 0,
    botClicks: summary.bot_clicks ?? 0,
    // Left undefined rather than defaulted to 0 when the backend does not send them.
    // 0 would be indistinguishable from "no bots detected", and the UI falls back to
    // reading the device breakdown in that case: a default here would
    // disable that fallback against an older backend.
    botsDetected: summary.bots_detected,
    botsUnfiltered: summary.bots_unfiltered,
    botsDetectedPercentage: summary.bots_detected_percentage,
    vpnClicks: summary.vpn_clicks ?? 0,
    proxyClicks: summary.proxy_clicks ?? 0,
    vpnPercentage: summary.vpn_percentage ?? 0,
    vpnClassifiedClicks: summary.vpn_classified_clicks ?? 0,
    vpnUnknownClicks: summary.vpn_unknown_clicks ?? 0,
    vpnCoverage: summary.vpn_coverage ?? 0,
    vpnDetectionEnabled: summary.vpn_detection_enabled ?? false,
    botPercentage: summary.bot_percentage ?? 0,
    hourlyDistribution: raw.hourly_distribution ?? [],
    secondary: raw.secondary ?? {},
    prevPeriod: {
      totalClicks: prevPeriod.total_clicks ?? 0,
      uniqueVisitors: prevPeriod.unique_visitors ?? 0,
      activeLinks: prevPeriod.active_links ?? 0,
      activeDays: prevPeriod.active_days ?? 0,
      avgClicksPerDay: prevPeriod.avg_clicks_per_day ?? 0,
      avgClicksPerVisitor: prevPeriod.avg_clicks_per_visitor ?? 0,
      humanClicks: prevPeriod.human_clicks ?? 0,
      botClicks: prevPeriod.bot_clicks ?? 0,
      botPercentage: prevPeriod.bot_percentage ?? 0,
    },
    raw,
  };
}

function buildAnalyticsQuery(period: string, params?: AnalyticsQueryParams) {
  const search = new URLSearchParams({ period });
  const addList = (key: string, values?: string[]) => {
    const clean = (values ?? []).map((v) => v.trim()).filter(Boolean);
    if (clean.length > 0) search.set(key, clean.join(","));
  };
  addList("domains", params?.domains);
  addList("campaigns", params?.campaigns);
  addList("tags", params?.tags);
  addList("countries", params?.countries);
  addList("devices", params?.devices);
  addList("referrerType", params?.referrerType);
  if (params?.workspaceId) {
    search.set("workspace", params.workspaceId);
  }
  if (params?.filters) {
    search.set("filters", JSON.stringify(params.filters));
  }
  return search.toString();
}

function normalizeNotification(raw: {
  id: string;
  type: string;
  title: string;
  message?: string;
  desc?: string;
  read: boolean;
  createdAt?: string;
  time?: string;
  link?: string;
  href?: string;
}): Notification {
  return {
    id: raw.id,
    type: raw.type,
    title: raw.title,
    message: raw.message ?? raw.desc ?? "",
    read: raw.read,
    createdAt: raw.createdAt ?? raw.time ?? new Date().toISOString(),
    link: resolveNotificationHref(raw.link ?? raw.href),
  };
}

// Older notifications (and a few server paths) still point at settings pages
// that moved to top-level routes. Map them so a click lands on a real page.
const LEGACY_NOTIFICATION_HREFS: Record<string, string> = {
  "/settings/team": "/team",
  "/settings/billing": "/billing",
  "/settings/webhooks": "/webhooks",
};

/** Same-site path a notification should open, with legacy routes rewritten; undefined if none or unsafe. */
function resolveNotificationHref(href: string | null | undefined): string | undefined {
  const raw = (href ?? "").trim();
  if (!raw || !raw.startsWith("/") || raw.startsWith("//") || raw.startsWith("/\\")) return undefined;
  const match = raw.match(/^([^?#]*)(.*)$/);
  const path = (match?.[1] ?? raw).replace(/\/+$/, "") || "/";
  const rest = match?.[2] ?? "";
  for (const [from, to] of Object.entries(LEGACY_NOTIFICATION_HREFS)) {
    if (path === from) return to + rest;
    if (path.startsWith(from + "/")) return to + path.slice(from.length) + rest;
  }
  return raw;
}

function normalizeWorkspace(raw: Workspace): Workspace {
  // Preserve every field the server returns so callers can rely on
  // `activeWorkspace.role`, `activeWorkspace.brand_color`, etc. without a
  // second fetch. Historically this stripped fields to a hand-picked subset,
  // that was the root cause of the "Brand settings never load" bug.
  return {
    id: raw.id,
    name: raw.name,
    slug: raw.slug,
    logo: raw.logo,
    plan: raw.plan,
    description: raw.description,
    createdAt: raw.createdAt,
    updatedAt: raw.updatedAt,
    role: raw.role,
    brand_color: raw.brand_color,
    favicon_url: raw.favicon_url,
    custom_dashboard_domain: raw.custom_dashboard_domain,
    white_label: raw.white_label,
    settings: raw.settings,
    limits: raw.limits,
    billing: raw.billing,
    memberCount: raw.memberCount,
    linkCount: raw.linkCount,
  };
}

// The backend role is "editor" and the UI labels it "Editor", so it is passed
// through unchanged; screens are keyed on "editor".
function normalizeTeamRole(role: string) {
  return role;
}

function serializeTeamRole(role: string) {
  return role === "member" ? "editor" : role;
}

function normalizeTeamMember(raw: {
  id: string;
  user_id?: string;
  name: string;
  email: string;
  avatar?: string | null;
  picture?: string | null;
  role: string;
  joined_at?: string;
  joinedAt?: string;
  last_active_at?: string;
  lastActiveAt?: string;
}): TeamMember {
  return {
    id: raw.id,
    userId: raw.user_id || undefined,
    name: raw.name,
    email: raw.email,
    picture: raw.picture ?? raw.avatar ?? null,
    role: normalizeTeamRole(raw.role),
    joinedAt: raw.joinedAt ?? raw.joined_at ?? new Date().toISOString(),
    lastActiveAt: raw.lastActiveAt ?? raw.last_active_at ?? undefined,
  };
}

function normalizeTeamInvite(raw: {
  id: string;
  email: string;
  role: string;
  status?: string;
  sent_at?: string;
  sentAt?: string;
  expires_at?: string;
  expiresAt?: string;
  expired?: boolean;
}): TeamInvite {
  return {
    id: raw.id,
    email: raw.email,
    role: normalizeTeamRole(raw.role),
    status: raw.status,
    sentAt: raw.sentAt ?? raw.sent_at ?? new Date().toISOString(),
    expiresAt: raw.expiresAt ?? raw.expires_at,
    expired: raw.expired,
  };
}

type AnalyticsSummaryInput = string | ({ period?: string } & AnalyticsQueryParams);
type LinkAnalyticsInput = string | { period?: string };

function resolveSummaryInput(periodOrOptions: AnalyticsSummaryInput = "30d", params?: AnalyticsQueryParams) {
  if (typeof periodOrOptions === "string") {
    return {
      period: periodOrOptions,
      params,
    };
  }

  const { period = "30d", ...rest } = periodOrOptions;
  return {
    period,
    params: rest,
  };
}

function resolveLinkPeriod(periodOrOptions: LinkAnalyticsInput = "30d") {
  if (typeof periodOrOptions === "string") {
    return periodOrOptions;
  }
  return periodOrOptions.period ?? "30d";
}

function linkListSearch(params?: LinkListParams) {
  const searchParams = new URLSearchParams();
  if (params?.page) searchParams.set("page", String(params.page));
  if (params?.limit) searchParams.set("limit", String(params.limit));
  if (params?.search) searchParams.set("search", params.search);
  if (params?.workspaceId) searchParams.set("workspace", params.workspaceId);
  if (params?.domain) searchParams.set("domain", params.domain);
  if (params?.folder) searchParams.set("folder", params.folder);
  if (params?.from) searchParams.set("from", params.from);
  if (params?.to) searchParams.set("to", params.to);
  if (params?.tags?.length) searchParams.set("tags", params.tags.join(","));
  if (params?.statuses?.length) searchParams.set("status", params.statuses.join(","));
  return searchParams;
}

export const api = {
  // Links
  links: {
    /**
     * Download the full filtered link list as CSV from the server:
     * GET /api/links?export=all&workspace=... plus the list's current filters,
     * search, status and sort. Pagination params are dropped so the file is complete.
     */
    exportCsv: async (filters: URLSearchParams) => {
      const search = new URLSearchParams(filters);
      search.delete("limit");
      search.delete("offset");
      search.delete("page");
      search.set("export", "all");
      const res = await fetch(backendUrl(`/api/links?${search.toString()}`), {
        credentials: "include",
      });
      if (!res.ok) {
        const body = await res.json().catch(() => null);
        throw new ApiError(res.status, res.statusText, body);
      }
      return res.blob();
    },
    bulkUnarchive: (ids: string[]) =>
      fetcher<{ updated: number }>("/api/links/bulk-unarchive", {
        method: "POST",
        body: JSON.stringify({ ids }),
      }),
    list: (params?: LinkListParams) => {
      const qs = linkListSearch(params).toString();
      return fetcher<LinksResponse>(`/api/links${qs ? `?${qs}` : ""}`)
        .catch((err) => {
          if (err instanceof ApiError && err.status === 400) {
            return { links: [], total: 0 } as LinksResponse;
          }
          throw err;
        });
    },
    /**
     * Full state of a single link, including geo rules, A/B variants, rotation
     * URLs and tags, which the list endpoint does not carry. Use this (not a
     * row from the list) whenever the UI has to round-trip a link's settings.
     */
    detail: (id: string) => fetcher<Link>(`/api/links/${encodeURIComponent(id)}`),
    get: async (idOrShortCode: string) => {
      const response = await api.links.list({ search: idOrShortCode, limit: 50 });
      const match = response.links.find(
        (link) => link.id === idOrShortCode || link.shortCode === idOrShortCode
      );
      if (!match) {
        throw new ApiError(404, "Not Found", { error: "Link not found" });
      }
      return {
        ...match,
        destination: match.originalUrl,
        status: match.archived ? "archived" : "active",
        clicks: match.clickCount,
      };
    },
    create: (payload: CreateLinkPayload) =>
      fetcher<CreateLinkResponse>("/api/links", {
        method: "POST",
        body: JSON.stringify(payload),
      }),
    update: (id: string, payload: UpdateLinkPayload) => {
      // camelCase -> snake_case, dropping undefined keys so the PATCH stays a
      // true partial update.
      const map: Record<string, unknown> = {
        destination_url: payload.destination,
        title: payload.title,
        description: payload.description,
        comments: payload.comments,
        external_id: payload.externalId,
        tags: payload.tags,
        folder_id: payload.folderId,
        expires_at: payload.expiresAt,
        expired_url: payload.expiredUrl,
        password: payload.password,
        image: payload.image,
        video: payload.video,
        proxy: payload.proxy,
        rewrite: payload.rewrite,
        do_index: payload.doIndex,
        public_stats: payload.publicStats,
        track_conversion: payload.trackConversion,
        archived: payload.archived,
        malware_scan: payload.malwareScan,
        bot_filter: payload.botFilter,
        utm_source: payload.utmSource,
        utm_medium: payload.utmMedium,
        utm_campaign: payload.utmCampaign,
        utm_term: payload.utmTerm,
        utm_content: payload.utmContent,
        android_redirect: payload.androidRedirect,
        ios_redirect: payload.iosRedirect,
        macos_redirect: payload.macosRedirect,
        windows_redirect: payload.windowsRedirect,
        linux_redirect: payload.linuxRedirect,
        geo_rules: payload.geoRules?.map((rule) => ({
          country_code: rule.country,
          destination_url: rule.url,
        })),
      };
      const body = Object.fromEntries(
        Object.entries(map).filter(([, value]) => value !== undefined)
      );
      return fetcher<{ success: boolean }>(`/api/links/${encodeURIComponent(id)}`, {
        method: "PATCH",
        body: JSON.stringify(body),
      });
    },
    /** Replace a link's A/B split test. `enabled: false` turns the test off. */
    abVariants: (
      id: string,
      data: { enabled: boolean; variants: { destination_url: string; weight: number; name?: string }[] }
    ) =>
      fetcher<{ success: boolean }>(`/api/links/${encodeURIComponent(id)}/ab-variants`, {
        method: "POST",
        body: JSON.stringify(data),
      }),
    /**
     * Replace a link's round-robin rotation URLs.
     * Note: the redirect handler does not consult these yet, rotation is
     * persisted but not applied at redirect time.
     */
    rotation: (id: string, data: { enabled: boolean; urls: string[] }) =>
      fetcher<{ success: boolean }>(`/api/links/${encodeURIComponent(id)}/rotation`, {
        method: "POST",
        body: JSON.stringify(data),
      }),
    delete: (id: string) =>
      fetcher<void>(`/api/links/${id}`, { method: "DELETE" }),
    duplicate: (id: string) =>
      fetcher<Link>(`/api/links/${id}/duplicate`, { method: "POST" }),
    checkAlias: (alias: string, domainId?: string) =>
      fetcher<{ available: boolean; reason?: string }>(`/api/links/check-alias?alias=${encodeURIComponent(alias)}${domainId ? `&domain_id=${encodeURIComponent(domainId)}` : ""}`),
    bulk: (data: { action: 'delete' | 'archive' | 'tag'; ids: string[]; tagIds?: string[] }) =>
      fetcher<void>("/api/links/bulk", {
        method: "POST",
        body: JSON.stringify({
          action: data.action === "tag" ? "add_tags" : data.action,
          link_ids: data.ids,
          tag_ids: data.tagIds,
        }),
      }),
    /**
     * Create up to 100 links in a single request. Mirrors Dub's POST /links/bulk
     * behaviour: returns per-item results so callers can detect partial failures.
     */
    bulkCreate: (links: CreateLinkPayload[]) =>
      fetcher<BulkCreateLinksResponse>("/api/links/bulk-create", {
        method: "POST",
        body: JSON.stringify(links),
      }),
    /**
     * Convenience wrapper that splits an arbitrarily-large array into BULK_LINKS_LIMIT
     * (100) chunks and aggregates the responses. Calls onProgress between batches so
     * the UI can render a progress bar.
     */
    bulkCreateChunked: async (
      links: CreateLinkPayload[],
      onProgress?: (info: { processed: number; total: number; chunkIndex: number; chunks: number }) => void,
    ): Promise<BulkCreateLinksResponse> => {
      if (links.length === 0) {
        return { created: 0, failed: 0, total: 0, results: [] };
      }
      const chunks: CreateLinkPayload[][] = [];
      for (let i = 0; i < links.length; i += BULK_LINKS_LIMIT) {
        chunks.push(links.slice(i, i + BULK_LINKS_LIMIT));
      }
      let created = 0;
      let failed = 0;
      const results: BulkCreateLinkResult[] = [];
      for (let idx = 0; idx < chunks.length; idx++) {
        const chunk = chunks[idx];
        const offset = idx * BULK_LINKS_LIMIT;
        const res = await fetcher<BulkCreateLinksResponse>("/api/links/bulk-create", {
          method: "POST",
          body: JSON.stringify(chunk),
        });
        created += res.created;
        failed += res.failed;
        for (const r of res.results) {
          results.push({ ...r, index: r.index + offset });
        }
        onProgress?.({
          processed: Math.min((idx + 1) * BULK_LINKS_LIMIT, links.length),
          total: links.length,
          chunkIndex: idx,
          chunks: chunks.length,
        });
      }
      return { created, failed, total: links.length, results };
    },
  },

  // Domains
  domains: {
    list: async (workspaceId: string) => {
      const res = await fetcher<{ domains?: Array<{ id: string; domain: string; verified: boolean; ssl_status?: string; is_default?: boolean; created_at?: string; expired_url?: string; not_found_url?: string; placeholder?: boolean; archived?: boolean; link_count?: number }> }>(`/api/domains?workspace=${encodeURIComponent(workspaceId)}`);
      return (res.domains ?? []).map(normalizeDomain);
    },
    create: async (data: { domain: string; workspaceId: string }) => {
      const res = await fetcher<{ domain: { id: string; domain: string; verified: boolean; ssl_status?: string; is_default?: boolean; created_at?: string; verification_token?: string; cname_target?: string; txt_record?: string; txt_value?: string } }>("/api/domains", { method: "POST", body: JSON.stringify({ domain: data.domain, workspace_id: data.workspaceId }) });
      return normalizeDomain(res.domain);
    },
    verify: (id: string) =>
      // txt_required: this domain was held by another account before, so only the
      // TXT record can prove ownership; the CNAME/A record alone is not accepted.
      fetcher<{ verified: boolean; ssl_status?: string; txt_required?: boolean; points_to_us?: boolean }>(`/api/domains/${id}/verify`, { method: "POST" }),
    setDefault: (id: string) =>
      fetcher<void>(`/api/domains/${id}/default`, { method: "PATCH", body: JSON.stringify({ is_default: true }) }),
    // Delete a domain. When it has links, pass onLinks to decide their fate:
    //   "reassign" (+ optional target domain id; omit/"platform" = trims.app)
    //   "delete"   (soft-delete the attached links too)
    // Omitting onLinks preserves the safe behavior (409 if links exist).
    delete: (id: string, opts?: { onLinks?: "reassign" | "delete"; target?: string }) => {
      const qs = new URLSearchParams();
      if (opts?.onLinks) qs.set("onLinks", opts.onLinks);
      if (opts?.target) qs.set("target", opts.target);
      const suffix = qs.toString() ? `?${qs.toString()}` : "";
      return fetcher<{ success: boolean; links_affected?: number; action?: string }>(
        `/api/domains/${id}${suffix}`,
        { method: "DELETE" },
      );
    },
  },

  // Folders
  folders: {
    list: async (workspaceId: string) => {
      const res = await fetcher<{ folders?: Folder[] }>(`/api/folders?workspace=${encodeURIComponent(workspaceId)}`);
      return res.folders ?? [];
    },
    create: (data: { name: string; color: string; workspaceId: string }) =>
      fetcher<Folder>("/api/folders", { method: "POST", body: JSON.stringify(data) }),
    delete: (id: string) =>
      fetcher<void>(`/api/folders/${id}`, { method: "DELETE" }),
  },

  // Tags
  tags: {
    list: async (workspaceId: string) => {
      const res = await fetcher<{ tags?: Tag[] }>(`/api/tags?workspace=${encodeURIComponent(workspaceId)}`);
      return res.tags ?? [];
    },
    create: async (data: { name: string; color: string; workspaceId: string }) => {
      // The handler replies { tag: {...} }; accept a bare tag too.
      const res = await fetcher<{ tag?: Tag } & Partial<Tag>>("/api/tags", {
        method: "POST",
        body: JSON.stringify({ workspace_id: data.workspaceId, name: data.name, color: data.color }),
      });
      return (res.tag ?? res) as Tag;
    },
    delete: (id: string) =>
      fetcher<void>(`/api/tags/${id}`, { method: "DELETE" }),
  },

  // Analytics
  analytics: {
    summary: async (periodOrOptions: AnalyticsSummaryInput = "30d", params?: AnalyticsQueryParams) => {
      const resolved = resolveSummaryInput(periodOrOptions, params);
      return normalizeAnalyticsSummary(
        await fetcher<BackendAnalyticsSummary>(`/api/analytics/summary?${buildAnalyticsQuery(resolved.period, resolved.params)}`)
      );
    },
    link: async (shortCode: string, periodOrOptions: LinkAnalyticsInput = "30d") =>
      normalizeAnalyticsSummary(
        await fetcher<BackendAnalyticsSummary>(
          `/api/analytics/${encodeURIComponent(shortCode)}?period=${encodeURIComponent(resolveLinkPeriod(periodOrOptions))}`
        )
      ) as LinkAnalytics,
    topLinks: async (params: { period?: string; limit?: number; workspaceId?: string }) => {
      const search = new URLSearchParams({
        period: params.period ?? "30d",
        limit: String(params.limit ?? 5),
      });
      if (params.workspaceId) {
        search.set("workspace", params.workspaceId);
      }
      const res = await fetcher<{ links: { alias: string; title: string; original_url: string; clicks: number; unique_clicks: number; created_at?: string }[] }>(`/api/analytics/top-links?${search.toString()}`);
      return (res.links ?? []).map((link) => ({
        alias: link.alias,
        title: link.title,
        originalUrl: link.original_url,
        clicks: link.clicks,
        uniqueClicks: link.unique_clicks,
        createdAt: link.created_at,
      })) as TopLink[];
    },
    cities: async (params: { period?: string; workspaceId: string; country: string }) => {
      const search = new URLSearchParams({
        period: params.period ?? "30d",
        workspace: params.workspaceId,
        country: params.country,
      });
      const res = await fetcher<{ locations?: Array<{ country: string; city: string; clicks: number; unique_visitors: number }> }>(`/api/analytics/geographic/cities?${search.toString()}`);
      return (res.locations ?? []).map((location) => ({
        country: location.country,
        city: location.city,
        clicks: location.clicks,
        uniqueVisitors: location.unique_visitors,
      })) as AnalyticsCity[];
    },

    /** ML insights for a single short code (trend/anomaly/forecast/segments/pattern/audience). */
    ml: async (shortCode: string, params?: { workspaceId?: string }) => {
      const search = new URLSearchParams();
      if (params?.workspaceId) search.set("workspace", params.workspaceId);
      const qs = search.toString();
      return fetcher<MLInsightsResponse>(`/api/analytics/ml/${encodeURIComponent(shortCode)}${qs ? `?${qs}` : ""}`);
    },

    /** Holt-Winters forecast for a single short code. */
    forecast: async (shortCode: string, params?: { days?: number; workspaceId?: string }) => {
      const search = new URLSearchParams();
      if (params?.days) search.set("days", String(params.days));
      if (params?.workspaceId) search.set("workspace", params.workspaceId);
      const qs = search.toString();
      return fetcher<ForecastResponse>(`/api/analytics/forecast/${encodeURIComponent(shortCode)}${qs ? `?${qs}` : ""}`);
    },

    /** Aggregated cohort retention across all workspace links. */
    cohorts: async (params?: { period?: string; workspaceId?: string }) => {
      const search = new URLSearchParams();
      if (params?.period) search.set("period", params.period);
      if (params?.workspaceId) search.set("workspace", params.workspaceId);
      const qs = search.toString();
      const res = await fetcher<{ cohorts: CohortResponse[] }>(`/api/analytics/cohorts${qs ? `?${qs}` : ""}`);
      return res.cohorts ?? [];
    },

    /** Aggregated funnel across the workspace (Human -> Sessions -> Returners -> Conversions). */
    funnels: async (params?: { period?: string; workspaceId?: string }) => {
      const search = new URLSearchParams();
      if (params?.period) search.set("period", params.period);
      if (params?.workspaceId) search.set("workspace", params.workspaceId);
      const qs = search.toString();
      const res = await fetcher<{ steps: { name: string; value: number }[] }>(`/api/analytics/funnels${qs ? `?${qs}` : ""}`);
      return res.steps ?? [];
    },

    /** Aggregated retention chart series. */
    retention: async (params?: { period?: string; workspaceId?: string }) => {
      const search = new URLSearchParams();
      if (params?.period) search.set("period", params.period);
      if (params?.workspaceId) search.set("workspace", params.workspaceId);
      const qs = search.toString();
      return fetcher<RetentionResponse>(`/api/analytics/retention${qs ? `?${qs}` : ""}`);
    },

    /** Dark-social classification for a single short code. */
    darkSocial: async (shortCode: string, params?: { period?: string; workspaceId?: string }) => {
      const search = new URLSearchParams();
      if (params?.period) search.set("period", params.period);
      if (params?.workspaceId) search.set("workspace", params.workspaceId);
      const qs = search.toString();
      return fetcher<DarkSocialResponse>(`/api/analytics/dark-social/${encodeURIComponent(shortCode)}${qs ? `?${qs}` : ""}`);
    },

    /** Performance percentile, click score, bot %, percentile rank. */
    performance: async (shortCode: string, params?: { workspaceId?: string }) => {
      const search = new URLSearchParams();
      if (params?.workspaceId) search.set("workspace", params.workspaceId);
      const qs = search.toString();
      return fetcher<PerformanceResponse>(`/api/analytics/performance/${encodeURIComponent(shortCode)}${qs ? `?${qs}` : ""}`);
    },

    /** Recent click events (paginated). */
    recentClicks: async (params: { workspaceId: string; period?: string; limit?: number; alias?: string }) => {
      const search = new URLSearchParams({
        workspace: params.workspaceId,
        period: params.period ?? "30d",
        // The backend caps this at 100 and falls back to 20 above it.
        limit: String(Math.min(Math.max(1, params.limit ?? 50), 100)),
      });
      if (params.alias) search.set("alias", params.alias);
      const res = await fetcher<{ clicks: RecentClickEvent[]; total: number }>(`/api/analytics/recent-clicks?${search.toString()}`);
      return { clicks: res.clicks ?? [], total: res.total ?? 0 };
    },

    /** Build a download URL for the export endpoint (CSV or JSON). */
    /**
     * Omit `alias` to export the whole workspace scope (bots excluded) with
     * the same filter params the summary accepts.
     */
    exportUrl: (params: { alias?: string; format?: "csv" | "json"; period?: string } & AnalyticsQueryParams) => {
      const { alias, format, period, ...filters } = params;
      const search = new URLSearchParams(buildAnalyticsQuery(period ?? "30d", filters));
      search.set("format", format ?? "csv");
      if (alias) search.set("alias", alias);
      return `${API_BASE}/api/analytics/export?${search.toString()}`;
    },

    /** Click alerts for a single short code (spike, decay, bot surge, milestone). */
    alerts: async (shortCode: string) => {
      const res = await fetcher<{ alerts: ClickAlert[] }>(
        `/api/analytics/alerts/${encodeURIComponent(shortCode)}`,
      );
      return res.alerts ?? [];
    },

    /** Mark a single alert as read. */
    markAlertRead: (alertId: string) =>
      fetcher<{ success: boolean }>(
        `/api/analytics/alerts/${encodeURIComponent(alertId)}`,
        { method: "PATCH" },
      ),
  },

  // Activity
  activity: {
    list: async (params: { limit?: number; workspaceId: string }) => {
      const search = new URLSearchParams({
        limit: String(params.limit ?? 20),
        workspace: params.workspaceId,
      });
      const res = await fetcher<{ activity: ActivityEvent[] }>(`/api/activity?${search.toString()}`);
      return res.activity ?? [];
    },
  },

  // Notifications
  notifications: {
    list: async () => {
      const res = await fetcher<{ notifications: Array<{ id: string; type: string; title: string; desc?: string; message?: string; read: boolean; time?: string; createdAt?: string; href?: string; link?: string }> }>("/api/notifications");
      return (res.notifications ?? []).map(normalizeNotification);
    },
    // PATCH marks read. DELETE would delete the notification.
    markRead: (id: string) =>
      fetcher<{ success: boolean }>(`/api/notifications/${id}`, { method: "PATCH", body: JSON.stringify({ read: true }) }),
    remove: (id: string) => fetcher<{ success: boolean }>(`/api/notifications/${id}`, { method: "DELETE" }),
    markAllRead: () => fetcher<{ success: boolean }>("/api/notifications/read-all", { method: "POST" }),
  },

  // Workspaces
  workspaces: {
    list: async () => {
      const res = await fetcher<{ workspaces: Workspace[] }>("/api/workspaces");
      return (res.workspaces ?? []).map(normalizeWorkspace);
    },
    create: async (data: { name: string; slug: string }) => {
      const res = await fetcher<{ workspace: Workspace }>("/api/workspaces", { method: "POST", body: JSON.stringify(data) });
      return normalizeWorkspace(res.workspace);
    },
    checkSlug: (slug: string) =>
      fetcher<{ available: boolean }>(`/api/workspaces/check-slug?slug=${encodeURIComponent(slug)}`),
    usage: (id: string) =>
      fetcher<WorkspaceUsage>(`/api/workspaces/${id}/usage`),
    update: (id: string, data: Partial<Workspace>) =>
      fetcher<Workspace>(`/api/workspaces/${id}`, { method: "PATCH", body: JSON.stringify(data) }),
    // Upload a logo or favicon (multipart). Server accepts PNG/JPG/SVG/WebP/GIF
    // (favicon also accepts ICO). Returns { logo | favicon: dataURL }.
    uploadImage: (id: string, file: File, kind: "logo" | "favicon") => {
      const fd = new FormData();
      fd.append(kind, file);
      return fetcher<{ logo?: string; favicon?: string }>(
        `/api/workspaces/${id}`,
        { method: "PATCH", body: fd }
      );
    },
    // Owner only. The new owner must be a member; the previous owner becomes an admin.
    transferOwnership: (id: string, userId: string) =>
      fetcher<unknown>(`/api/workspaces/${id}/transfer`, { method: "POST", body: JSON.stringify({ user_id: userId }) }),
  },

  // Team
  team: {
    list: async (workspaceId: string) => {
      const response = await fetcher<{
        members?: Array<{
          id: string;
          user_id?: string;
          name: string;
          email: string;
          avatar?: string | null;
          picture?: string | null;
          role: string;
          joined_at?: string;
          joinedAt?: string;
          last_active_at?: string;
          lastActiveAt?: string;
        }>;
        invitations?: Array<{
          id: string;
          email: string;
          role: string;
          status?: string;
          sent_at?: string;
          sentAt?: string;
          expires_at?: string;
          expiresAt?: string;
          expired?: boolean;
        }>;
      }>(`/api/team?workspace=${encodeURIComponent(workspaceId)}`);

      return {
        members: (response.members ?? []).map(normalizeTeamMember),
        invitations: (response.invitations ?? []).map(normalizeTeamInvite),
      };
    },
    members: async (workspaceId: string) => (await api.team.list(workspaceId)).members,
    invites: async (workspaceId: string) => (await api.team.list(workspaceId)).invitations,
    /**
     * Sends one POST per address. Returns what the server reported for each, so
     * callers can tell an emailed invite from one that was created but whose
     * email failed (email_sent:false), where the link has to be shared by hand.
     */
    invite: async (data: { email?: string; emails?: string[]; role: string; workspaceId: string }): Promise<TeamInviteResult[]> => {
      const emails = (data.emails ?? (data.email ? [data.email] : [])).map((email) => email.trim()).filter(Boolean);
      const results = await Promise.all(
        emails.map((email) =>
          fetcher<{ invitation?: { id?: string; email?: string; role?: string; invite_url?: string; email_sent?: boolean; email_error?: string } }>(
            `/api/team?workspace=${encodeURIComponent(data.workspaceId)}`,
            {
              method: "POST",
              body: JSON.stringify({ email, role: serializeTeamRole(data.role) }),
            }
          )
        )
      );
      return results.map((res, i) => ({
        id: res?.invitation?.id ?? "",
        email: res?.invitation?.email ?? emails[i],
        role: res?.invitation?.role ?? serializeTeamRole(data.role),
        inviteUrl: res?.invitation?.invite_url ?? "",
        // Absent means an older server that did not report it; treat as sent.
        emailSent: res?.invitation?.email_sent !== false,
      }));
    },
    removeMember: (memberId: string) => fetcher<void>(`/api/team/members/${memberId}`, { method: "DELETE" }),
    updateRole: (memberId: string, role: string) => fetcher<void>(`/api/team/members/${memberId}`, { method: "PATCH", body: JSON.stringify({ role: serializeTeamRole(role) }) }),
    // Cancel a pending invite. Must use `fetcher` (not raw fetch) so it hits
    // API_ORIGIN: Cloudflare Pages can't proxy relative /api requests.
    cancelInvite: (inviteId: string) => fetcher<void>(`/api/team/invites/${inviteId}`, { method: "DELETE" }),
  },

  // Users
  users: {
    updateProfile: (formData: FormData) =>
      fetcher<{ id: string; name: string; email: string; picture: string }>("/api/users/me", {
        method: "POST",
        body: formData,
      }),
    /**
     * Patch scalar profile fields. `timezone` is an IANA name, or "" to clear the
     * preference and fall back to the browser's zone.
     */
    // Returns the updated user in the same shape as GET /auth/me.
    update: (data: { name?: string; avatar_url?: string; timezone?: string }) =>
      fetcher<{ id: string; email: string; name: string; picture?: string; timezone?: string; email_verified?: boolean }>(
        "/api/users/me",
        { method: "PATCH", body: JSON.stringify(data) }
      ),
    // Step 1: email the account owner a one-time confirmation code.
    requestDeletionCode: () =>
      fetcher<{ success: boolean; message: string }>("/api/users/me/delete-code", {
        method: "POST",
      }),
    // Step 2: confirm deletion with the emailed code.
    deleteAccount: (code: string) =>
      fetcher<void>("/api/users/me", {
        method: "DELETE",
        body: JSON.stringify({ code }),
      }),
    // Leave every workspace the user is a member of but does not own.
    leaveAllWorkspaces: () =>
      fetcher<{ success: boolean; left: number }>("/api/users/me/leave-workspaces", {
        method: "POST",
      }),
  },

  // Platform operator ("super admin") console
  admin: {
    overview: () =>
      fetcher<{
        totalUsers: number;
        newUsers7d: number;
        totalWorkspaces: number;
        totalLinks: number;
        totalClicks: number;
        bannedEmails: number;
        planBreakdown: Record<string, number>;
        activeSubscriptions: number;
        estimatedMrr: number;
        estimatedArr: number;
        mrrByPlan: Record<string, number>;
      }>("/api/admin/overview"),
    users: (search?: string) =>
      fetcher<{
        users: {
          id: string;
          email: string;
          name: string;
          platformRole: string | null;
          createdAt: string;
          workspaceCount: number;
          linkCount: number;
          banned: boolean;
        }[];
      }>(`/api/admin/users${search ? `?search=${encodeURIComponent(search)}` : ""}`),
    workspaces: (search?: string) =>
      fetcher<{
        workspaces: {
          id: string;
          name: string;
          slug: string;
          plan: string;
          createdAt: string;
          ownerEmail: string;
          memberCount: number;
          linkCount: number;
        }[];
      }>(`/api/admin/workspaces${search ? `?search=${encodeURIComponent(search)}` : ""}`),
    impersonate: (payload: { email?: string; userId?: string }) =>
      fetcher<{ success: boolean; email: string; impersonateUrl: string; expiresIn: string }>(
        "/api/admin/impersonate",
        { method: "POST", body: JSON.stringify(payload) }
      ),
    impersonateWorkspace: (workspaceId: string) =>
      fetcher<{ success: boolean; ownerEmail: string; workspaceSlug: string; impersonateUrl: string; expiresIn: string }>(
        "/api/admin/impersonate-workspace",
        { method: "POST", body: JSON.stringify({ workspaceId }) }
      ),
    banUser: (payload: { email?: string; userId?: string; reason?: string }) =>
      fetcher<{ success: boolean; bannedEmail: string }>("/api/admin/ban", {
        method: "POST",
        body: JSON.stringify(payload),
      }),
    unban: (email: string) =>
      fetcher<{ success: boolean; email: string }>("/api/admin/unban", {
        method: "POST",
        body: JSON.stringify({ email }),
      }),
    grantPlan: (workspaceId: string, plan: string) =>
      fetcher<{ success: boolean; plan: string }>("/api/admin/grant-plan", {
        method: "POST",
        body: JSON.stringify({ workspaceId, plan }),
      }),
    // `link` accepts a pasted short URL ("https://trims.app/scam",
    // "go.acme.com/promo") or a bare slug: the server resolves it against both
    // short_code and alias, because a pasted URL carries the alias.
    takedownLink: (link: string, reason?: string) =>
      fetcher<{ success: boolean; shortCode: string; alias: string; domain: string }>(
        "/api/admin/links/takedown",
        { method: "POST", body: JSON.stringify({ link, reason }) }
      ),
    verifyDomain: (domain: string) =>
      fetcher<{ verified: boolean; ssl_status: string }>("/api/admin/domains/verify", {
        method: "POST",
        body: JSON.stringify({ domain }),
      }),
    resetLoginAttempts: (email: string) =>
      fetcher<{ success: boolean; email: string; wasLocked: boolean }>("/api/admin/reset-login-attempts", {
        method: "POST",
        body: JSON.stringify({ email }),
      }),
    userDetail: (id: string) =>
      fetcher<{
        id: string;
        email: string;
        name: string;
        platformRole: string | null;
        emailVerified: boolean;
        createdAt: string;
        banned: boolean;
        linkCount: number;
        workspaces: { id: string; name: string; slug: string; plan: string; role: string; isOwner: boolean }[];
        recentLinks: { shortCode: string; url: string; clicks: number; createdAt: string }[];
      }>(`/api/admin/user?id=${encodeURIComponent(id)}`),
    audit: () =>
      fetcher<{
        logs: {
          id: string;
          actorEmail: string;
          action: string;
          targetType: string;
          targetId: string;
          targetLabel: string;
          metadata: unknown;
          ip: string;
          createdAt: string;
        }[];
      }>("/api/admin/audit"),
    stepUp: (code: string) =>
      fetcher<{ success: boolean; expiresInSeconds: number }>("/api/admin/step-up", {
        method: "POST",
        body: JSON.stringify({ code }),
      }),

    // Revenue
    // `mrr` is a list-price estimate: discounts (the founding rate) and tax are
    // not modelled, which the endpoint states in `basis`. Paddle is authoritative.
    revenue: () =>
      fetcher<{
        mrr: number;
        arr: number;
        mrrByPlan: Record<string, number>;
        countByPlan: Record<string, number>;
        countByStatus: Record<string, number>;
        atRiskCount: number;
        atRiskMrr: number;
        cancellingCount: number;
        newPaid30d: number;
        churned30d: number;
        basis: string;
        subscriptions: {
          workspaceId: string;
          workspaceName: string;
          workspaceSlug: string;
          ownerEmail: string;
          plan: string;
          status: string;
          priceId: string;
          subscriptionId: string;
          billingCycle: string;
          cancelAtPeriodEnd: boolean;
          monthlyUsd: number;
          entitled: boolean;
          atRisk: boolean;
          synthetic: boolean;
          createdAt: string;
          updatedAt?: string;
          currentPeriodEnd?: string;
          daysToRenewal?: number;
        }[];
      }>("/api/admin/revenue"),

    // Platform-wide links / moderation
    // filter: recent | top | flagged | removed | blocklist
    // `blocklist` re-runs the current malware/phishing lists over live links,
    // which catches destinations that were listed after the link was created.
    links: (params?: { search?: string; filter?: string; limit?: number }) => {
      const qs = new URLSearchParams();
      if (params?.search) qs.set("search", params.search);
      if (params?.filter) qs.set("filter", params.filter);
      if (params?.limit) qs.set("limit", String(params.limit));
      const suffix = qs.toString() ? `?${qs}` : "";
      return fetcher<{
        filter: string;
        scanned?: number;
        blocklistEnabled?: boolean;
        links: {
          id: string;
          shortCode: string;
          alias: string;
          originalUrl: string;
          title: string;
          clicks: number;
          isMalicious: boolean;
          maliciousReason: string;
          domain: string;
          workspaceId: string;
          workspaceName: string;
          workspaceSlug: string;
          ownerEmail: string;
          archived: boolean;
          malwareScan: boolean;
          removed: boolean;
          removedAt?: string;
          lastClicked?: string;
          createdAt: string;
          blocklistHit: boolean;
          blocklistCategories: string[] | null;
          blocklistMatchedHost: string;
        }[];
      }>(`/api/admin/links${suffix}`);
    },
    restoreLink: (link: string, reason?: string) =>
      fetcher<{ success: boolean; shortCode: string; alias: string; domain: string }>(
        "/api/admin/links/restore",
        { method: "POST", body: JSON.stringify({ link, reason }) }
      ),

    // Health
    health: () =>
      fetcher<{
        database: { ok: boolean; latencyMs: number; error?: string; connections?: Record<string, number> };
        redis: { configured: boolean; ok?: boolean; latencyMs?: number; error?: string };
        urlBlocklists: {
          enabled: boolean;
          malware_domains?: number;
          phishing_domains?: number;
          checks?: number;
          blocks?: number;
          loaded_at?: string;
          age_seconds?: number;
        };
        billing: {
          webhookSecretConfigured: boolean;
          monthlyPriceConfigured: boolean;
          annualPriceConfigured: boolean;
          lastSubscriptionWriteAt?: string;
          lastSubscriptionWriteAgeHours?: number;
        };
        outboundWebhooks: { deliveries24h: number; failed24h: number; lastError?: string; lastErrorAt?: string };
        activity: { linksCreated24h: number; clicks24h: number; flaggedLive: number; expiredStillLive: number };
        email: { senderConfigured: boolean; alertAddressSet: boolean };
      }>("/api/admin/health"),

    // Account unblock actions
    resetUser2FA: (payload: { userId?: string; email?: string; reason?: string }) =>
      fetcher<{ success: boolean; email: string; message: string }>("/api/admin/users/reset-2fa", {
        method: "POST",
        body: JSON.stringify(payload),
      }),
    verifyUserEmail: (payload: { userId?: string; email?: string }) =>
      fetcher<{ success: boolean; email: string }>("/api/admin/users/verify-email", {
        method: "POST",
        body: JSON.stringify(payload),
      }),

    // Operator message: email (Brevo), website notification, or both
    // Superadmin + 2FA step-up; the client replays it after the 2FA prompt.
    // The recipient is the account's own address, chosen by the server.
    messageUser: (payload: {
      userId: string;
      subject: string;
      message: string;
      sendEmail: boolean;
      sendNotification: boolean;
    }) =>
      fetcher<{
        success: boolean;
        to: string;
        emailSent: boolean;
        notificationSent: boolean;
        warning?: string;
      }>("/api/admin/users/message", {
        method: "POST",
        body: JSON.stringify(payload),
      }),

    // Messages to every user (the console's Messages page)
    // GET is open to any operator; sending needs superadmin + 2FA step-up, and
    // stopping needs superadmin. Emails go out in the background.
    broadcasts: () =>
      fetcher<{
        audience: { users: number; emailable: number };
        limits: { perDay: number; sentToday: number; maxEmails: number };
        emailConfigured: boolean;
        broadcasts: {
          id: string;
          sentBy: string;
          subject: string;
          message: string;
          sendEmail: boolean;
          sendNotification: boolean;
          status: "sending" | "done" | "stopped";
          emailRecipients: number;
          emailsSent: number;
          emailsFailed: number;
          notificationsCreated: number;
          lastError: string;
          createdAt: string;
          finishedAt?: string;
        }[];
      }>("/api/admin/broadcasts"),
    sendBroadcast: (payload: { subject: string; message: string; sendEmail: boolean; sendNotification: boolean }) =>
      fetcher<{
        success: boolean;
        id: string;
        status: "sending" | "done";
        emailRecipients: number;
        notificationsCreated: number;
      }>("/api/admin/broadcasts", {
        method: "POST",
        body: JSON.stringify(payload),
      }),
    stopBroadcast: (id: string) =>
      fetcher<{ success: boolean }>("/api/admin/broadcasts/stop", {
        method: "POST",
        body: JSON.stringify({ id }),
      }),

    // Platform controls (kill switches + status banner)
    // Values propagate to other instances within ~10s (in-process cache TTL),
    // which the endpoint reports as `propagationSeconds`.
    controls: () =>
      fetcher<{
        settings: Record<string, { enabled: boolean; reason?: string; message?: string; level?: string }>;
        meta: Record<string, { updatedBy: string; updatedAt: string }>;
        propagationSeconds: number;
      }>("/api/admin/controls"),
    setControl: (payload: {
      key: string;
      enabled: boolean;
      reason?: string;
      message?: string;
      level?: string;
    }) =>
      fetcher<{
        success: boolean;
        settings: Record<string, { enabled: boolean; reason?: string; message?: string; level?: string }>;
      }>("/api/admin/controls", { method: "POST", body: JSON.stringify(payload) }),

    // Operator role management
    operators: () =>
      fetcher<{
        operators: {
          id: string;
          email: string;
          name: string;
          platformRole: string;
          totpEnabled: boolean;
          consoleReachable: boolean;
          isSelf: boolean;
          createdAt: string;
        }[];
      }>("/api/admin/operators"),
    setOperatorRole: (payload: {
      userId?: string;
      email?: string;
      role: "support" | "superadmin" | "none";
      reason?: string;
    }) =>
      fetcher<{ success: boolean; email: string; role: string; warning?: string }>("/api/admin/operators", {
        method: "POST",
        body: JSON.stringify(payload),
      }),

    // Sessions
    userSessions: (id: string) =>
      fetcher<{
        activeCount: number;
        sessions: {
          id: string;
          deviceName: string;
          deviceType: string;
          browser: string;
          os: string;
          ip: string;
          country: string;
          city: string;
          active: boolean;
          lastActiveAt?: string;
          createdAt?: string;
        }[];
      }>(`/api/admin/user/sessions?id=${encodeURIComponent(id)}`),
    revokeUserSessions: (payload: { userId?: string; email?: string; reason?: string }) =>
      fetcher<{ success: boolean; email: string; message: string }>("/api/admin/users/revoke-sessions", {
        method: "POST",
        body: JSON.stringify(payload),
      }),

    // Growth
    growth: (days = 30) =>
      fetcher<{
        days: number;
        signupSeries: { date: string; count: number }[];
        totalUsers: number;
        activatedUsers: number;
        activationRate: number;
        signups7d: number;
        signupsPrev7d: number;
        totalWorkspaces: number;
        workspacesWithLinks: number;
        paidWorkspaces: number;
        paidConversionRate: number;
        topWorkspaces: {
          name: string;
          slug: string;
          ownerEmail: string;
          plan: string;
          links: number;
          clicks: number;
        }[];
        activationDefinition: string;
        excludes: string;
      }>(`/api/admin/growth?days=${days}`),

    // Audit (filters + paging; CSV via auditCsvUrl)
    auditSearch: (params?: {
      actor?: string;
      action?: string;
      target?: string;
      days?: number;
      limit?: number;
      offset?: number;
    }) => {
      const qs = new URLSearchParams();
      if (params?.actor) qs.set("actor", params.actor);
      if (params?.action) qs.set("action", params.action);
      if (params?.target) qs.set("target", params.target);
      if (params?.days) qs.set("days", String(params.days));
      if (params?.limit) qs.set("limit", String(params.limit));
      if (params?.offset) qs.set("offset", String(params.offset));
      const suffix = qs.toString() ? `?${qs}` : "";
      return fetcher<{
        total: number;
        limit: number;
        offset: number;
        actions: string[];
        logs: {
          id: string;
          actorEmail: string;
          action: string;
          targetType: string;
          targetId: string;
          targetLabel: string;
          metadata: unknown;
          ip: string;
          createdAt: string;
        }[];
      }>(`/api/admin/audit${suffix}`);
    },
  },

  /** Operator: promo code management. Lives under admin.* below too. */
  adminPromos: {
    list: () =>
      fetcher<{
        promos: {
          code: string;
          plan: string;
          durationDays: number;
          maxRedemptions: number;
          redemptionsUsed: number;
          seatsLeft: number;
          stillEntitled: number;
          active: boolean;
          note: string;
          createdAt: string;
          expiresAt?: string;
        }[];
      }>("/api/admin/promos"),
    upsert: (payload: {
      code: string;
      plan?: string;
      durationDays?: number;
      maxRedemptions?: number;
      note?: string;
      active?: boolean;
    }) =>
      fetcher<{ success: boolean; code: string; active?: boolean }>("/api/admin/promos", {
        method: "POST",
        body: JSON.stringify(payload),
      }),
  },

  /** Promo code redemption (launch cohorts). */
  promo: {
    redeem: (code: string, workspaceId?: string) =>
      fetcher<{
        success: boolean;
        plan: string;
        planLabel: string;
        expiresAt: string;
        durationDays: number;
        seat: number;
        seatsTotal: number;
        seatsLeft: number;
        message: string;
      }>("/api/promo/redeem", {
        method: "POST",
        body: JSON.stringify({ code, workspaceId }),
      }),
    /** Aggregate availability only: safe to call unauthenticated. */
    status: (code: string) =>
      fetcher<{
        available: boolean;
        plan?: string;
        planLabel?: string;
        durationDays?: number;
        seatsTotal?: number;
        seatsLeft?: number;
      }>(`/api/promo/status?code=${encodeURIComponent(code)}`),
  },

  /** Public operator status banner. No session required. */
  platform: {
    notice: () =>
      fetcher<{ active: boolean; message?: string; level?: "info" | "warn" | "critical" }>(
        "/api/platform/notice"
      ),
  },

  // Tracking pixels (Meta/Google/TikTok/LinkedIn) + real per-pixel activity
  pixels: {
    list: (workspaceId: string) =>
      fetcher<{
        pixels: {
          id: string;
          name: string;
          pixel_type: string;
          pixel_id: string;
          event_name: string;
          created_at: string;
          updated_at: string;
          // How many links this pixel is attached to via link_pixels. 0 means it
          // covers the whole workspace.
          link_count: number;
        }[];
      }>(`/api/pixels?workspace=${encodeURIComponent(workspaceId)}`),
    create: (data: { workspaceId: string; name: string; pixelType: string; pixelId: string; eventName?: string }) =>
      fetcher<{ pixel: { id: string } }>(`/api/pixels?workspace=${encodeURIComponent(data.workspaceId)}`, {
        method: "POST",
        body: JSON.stringify({
          workspace_id: data.workspaceId,
          name: data.name,
          pixel_type: data.pixelType,
          pixel_id: data.pixelId,
          event_name: data.eventName ?? "",
        }),
      }),
    // pixel_type is patchable, so a pixel created against the wrong platform can
    // be corrected instead of deleted and rebuilt.
    update: (
      id: string,
      data: { name?: string; pixelType?: string; pixelId?: string; eventName?: string },
    ) =>
      fetcher<{ success: boolean }>(`/api/pixels/${encodeURIComponent(id)}`, {
        method: "PATCH",
        body: JSON.stringify({
          ...(data.name !== undefined ? { name: data.name } : {}),
          ...(data.pixelType !== undefined ? { pixel_type: data.pixelType } : {}),
          ...(data.pixelId !== undefined ? { pixel_id: data.pixelId } : {}),
          ...(data.eventName !== undefined ? { event_name: data.eventName } : {}),
        }),
      }),
    remove: (id: string) => fetcher<void>(`/api/pixels/${encodeURIComponent(id)}`, { method: "DELETE" }),
    events: (workspaceId: string, period = "30d") =>
      fetcher<{
        events: {
          pixel_id: string;
          event_name: string;
          pixel_name: string;
          pixel_type: string;
          fires: number;
          unique: number;
          // "visitors" for page-view pixels (distinct sessions/IPs) vs "sessions"
          // for conversion pixels. The two are not the same unit, so the column is
          // labelled per row rather than pretending they are comparable.
          unique_basis: "visitors" | "sessions";
          revenue: number;
          // null for page-view pixels: fires is the click count there, so a ratio
          // would always read exactly 100%.
          conversion_rate: number | null;
          is_page_view: boolean;
          scope: { workspace_wide: boolean; link_count: number };
        }[];
        totalFires: number;
        totalRevenue: number;
        clicks: number;
        periodDays: number;
        // Totals de-duplicate activity across pixels, so the rows sum
        // to more than the headline when several pixels track one event.
        totalsDeduplicated: boolean;
      }>(`/api/pixels/events?workspace=${encodeURIComponent(workspaceId)}&period=${encodeURIComponent(period)}`),
  },

  // Campaigns.
  //
  // GET /api/campaigns requires ?workspace=<id>; without it the API replies 400
  // "workspace parameter required". It returns { campaigns: [...] } with
  // snake_case fields, not a bare array. A failed list must not fall through to
  // the "No campaigns yet" empty state, which looks identical to a
  // empty workspace.
  campaigns: {
    list: async (workspaceId: string, days?: CampaignDays): Promise<Campaign[]> => {
      if (!workspaceId) return [];
      const d = daysParam(days);
      const res = await fetcher<{ campaigns?: RawCampaign[] }>(
        `/api/campaigns?workspace=${encodeURIComponent(workspaceId)}${d ? "&" + d : ""}`
      );
      return (res.campaigns ?? []).map(normalizeCampaign);
    },
    // Body is snake_case to match campaignsHandler. `status` is omitted rather
    // than guessed: the API defaults it to "active".
    create: async (data: CampaignInput & { workspaceId: string; name: string; linkIds?: string[] }) => {
      const res = await fetcher<{ campaign: { id: string; name: string; status: string } }>(
        "/api/campaigns",
        {
          method: "POST",
          body: JSON.stringify({
            workspace_id: data.workspaceId,
            ...campaignBody(data),
            ...(data.linkIds?.length ? { link_ids: data.linkIds } : {}),
          }),
        }
      );
      return res.campaign;
    },
    // The id comes from the /campaigns/[id] URL, so every path below encodes it.
    // useParams happens to hand it over percent-encoded today; a decoded id such
    // as "../workspaces/<id>" would otherwise send the page's PATCH and DELETE to
    // /api/workspaces/<id>.
    update: (id: string, data: CampaignInput) =>
      fetcher<{ success?: boolean }>(`/api/campaigns/${encodeURIComponent(id)}`, {
        method: "PATCH",
        body: JSON.stringify(campaignBody(data)),
      }),
    // Links are released, not deleted; the reply says how many.
    delete: (id: string) =>
      fetcher<{ success: boolean; released_links: number }>(`/api/campaigns/${encodeURIComponent(id)}`, { method: "DELETE" }),
    attachLinks: (id: string, linkIds: string[]) =>
      fetcher<{ success: boolean; attached: number }>(`/api/campaigns/${encodeURIComponent(id)}/links`, {
        method: "POST",
        body: JSON.stringify({ link_ids: linkIds }),
      }),
    detachLink: (id: string, linkId: string) =>
      fetcher<{ success: boolean; removed: number }>(`/api/campaigns/${encodeURIComponent(id)}/links/${encodeURIComponent(linkId)}`, { method: "DELETE" }),
    detachLinks: (id: string, linkIds: string[]) =>
      fetcher<{ success: boolean; removed: number }>(`/api/campaigns/${encodeURIComponent(id)}/links`, {
        method: "DELETE",
        body: JSON.stringify({ link_ids: linkIds }),
      }),

    // Every number on the detail screen comes from the same `days` window.
    detail: (id: string, days?: CampaignDays) => {
      const d = daysParam(days);
      return fetcher<CampaignDetail>(`/api/campaigns/${encodeURIComponent(id)}${d ? "?" + d : ""}`);
    },
    links: (id: string, opts: { days?: CampaignDays; q?: string; limit?: number; offset?: number } = {}) => {
      const p = new URLSearchParams();
      if (opts.days) p.set("days", opts.days);
      if (opts.q) p.set("q", opts.q);
      if (opts.limit) p.set("limit", String(opts.limit));
      if (opts.offset) p.set("offset", String(opts.offset));
      const qs = p.toString();
      return fetcher<CampaignLinksPage>(`/api/campaigns/${encodeURIComponent(id)}/links${qs ? "?" + qs : ""}`);
    },
    analytics: (id: string, days?: CampaignDays) => {
      const d = daysParam(days);
      return fetcher<CampaignAnalytics>(`/api/campaigns/${encodeURIComponent(id)}/analytics${d ? "?" + d : ""}`);
    },
    activity: (id: string) =>
      fetcher<{ activity: CampaignActivityItem[] }>(`/api/campaigns/${encodeURIComponent(id)}/activity`),
    // A plain URL for an <a download>: the browser sends the session cookie.
    exportUrl: (id: string, days?: CampaignDays) => {
      const d = daysParam(days);
      return `${API_BASE}/api/campaigns/${encodeURIComponent(id)}/export${d ? "?" + d : ""}`;
    },
  },

  // Workspace UTM governance. Reading is open to members; saving needs admin.
  utmRules: {
    get: (workspaceId: string) =>
      fetcher<{ rules: UTMRule[] }>(`/api/utm-rules?workspace=${encodeURIComponent(workspaceId)}`),
    put: (workspaceId: string, rules: UTMRule[]) =>
      fetcher<{ success: boolean }>("/api/utm-rules", {
        method: "PUT",
        body: JSON.stringify({ workspace_id: workspaceId, rules }),
      }),
  },

  // QR Codes
  qr: {
    list: (workspaceId?: string) => {
      const qs = workspaceId ? `?workspace=${workspaceId}` : "";
      return fetcher<{ qr_codes: QRCodeRecord[] }>(`/api/qr-codes${qs}`);
    },
    create: (data: QRCodeWriteBody & { workspace_id: string; destination_url: string }) =>
      fetcher<{ qr_code: QRCodeRecord }>("/api/qr-codes", {
        method: "POST",
        body: JSON.stringify(data),
      }),
    // PATCH so omitted scalars keep their stored value server-side; the design
    // fields are always sent as a complete set.
    update: (id: string, data: QRCodeWriteBody) =>
      fetcher<{ success: boolean; id: string }>(`/api/qr-codes/${id}`, {
        method: "PATCH",
        body: JSON.stringify(data),
      }),
    delete: (id: string) => fetcher<void>(`/api/qr-codes/${id}`, { method: "DELETE" }),
  },

  // Webhooks
  webhooks: {
    list: (workspaceId?: string) => fetcher<{ webhooks: Array<{ id: string; url: string; events: string[]; active: boolean; disabled?: boolean; failure_count?: number; created_at: string; last_triggered_at: string | null; deliveries: Array<{ id: string; timestamp: string; event: string; status: "success" | "failed"; status_code: number; duration_ms: number }> }> }>(`/api/webhooks${workspaceId ? `?workspaceId=${workspaceId}` : ""}`),
    /** The response carries `secret` exactly once (generated when not supplied). */
    create: (data: { url: string; events: string[]; secret?: string; workspaceId?: string }) =>
      fetcher<{ secret?: string; webhook: { id: string; url: string; events: string[]; active: boolean; secret?: string; created_at: string; last_triggered_at: string | null; deliveries: [] } }>("/api/webhooks", {
        method: "POST",
        body: JSON.stringify(data),
      }),
    toggle: (id: string, active: boolean, workspaceId?: string) =>
      fetcher<void>(`/api/webhooks/${id}${workspaceId ? `?workspaceId=${workspaceId}` : ""}`, {
        method: "PATCH",
        body: JSON.stringify({ active }),
      }),
    /** Edit the endpoint URL and/or subscribed events. */
    update: (id: string, data: { url?: string; events?: string[] }, workspaceId?: string) =>
      fetcher<void>(`/api/webhooks/${id}${workspaceId ? `?workspaceId=${workspaceId}` : ""}`, {
        method: "PATCH",
        body: JSON.stringify(data),
      }),
    test: (id: string, workspaceId?: string) =>
      fetcher<{ success: boolean; statusCode: number; durationMs?: number }>(`/api/webhooks/${id}/test${workspaceId ? `?workspaceId=${workspaceId}` : ""}`, { method: "POST" }),
    delete: (id: string, workspaceId?: string) =>
      fetcher<void>(`/api/webhooks/${id}${workspaceId ? `?workspaceId=${workspaceId}` : ""}`, { method: "DELETE" }),
  },

  // Ad destinations: send conversions to ad platforms (Meta CAPI, etc).
  //
  // The access token is write-only: it is sent on create/update and never returned
  // by a read. A destination view carries only `hasToken`, so the dashboard can show
  // "connected" without ever holding the credential.
  adDestinations: {
    list: (workspaceId: string) =>
      fetcher<{
        destinations: AdDestination[];
      }>(`/api/ad-destinations?workspace=${encodeURIComponent(workspaceId)}`),
    create: (workspaceId: string, data: { platform: string; name?: string; accountId: string; adAccountId?: string; loginCustomerId?: string; accessToken?: string; testCode?: string }) =>
      fetcher<{ id: string }>(`/api/ad-destinations?workspace=${encodeURIComponent(workspaceId)}`, {
        method: "POST",
        body: JSON.stringify({
          platform: data.platform,
          name: data.name ?? "",
          account_id: data.accountId,
          ad_account_id: data.adAccountId ?? "",
          login_customer_id: data.loginCustomerId ?? "",
          access_token: data.accessToken ?? "",
          test_code: data.testCode ?? "",
        }),
      }),
    update: (workspaceId: string, id: string, data: { name?: string; accountId?: string; adAccountId?: string; loginCustomerId?: string; accessToken?: string; testCode?: string; enabled?: boolean }) =>
      fetcher<{ success: boolean }>(`/api/ad-destinations/${encodeURIComponent(id)}?workspace=${encodeURIComponent(workspaceId)}`, {
        method: "PATCH",
        body: JSON.stringify({
          ...(data.name !== undefined ? { name: data.name } : {}),
          ...(data.accountId !== undefined ? { account_id: data.accountId } : {}),
          ...(data.adAccountId !== undefined ? { ad_account_id: data.adAccountId } : {}),
          ...(data.loginCustomerId !== undefined ? { login_customer_id: data.loginCustomerId } : {}),
          ...(data.accessToken !== undefined ? { access_token: data.accessToken } : {}),
          ...(data.testCode !== undefined ? { test_code: data.testCode } : {}),
          ...(data.enabled !== undefined ? { enabled: data.enabled } : {}),
        }),
      }),
    remove: (workspaceId: string, id: string) =>
      fetcher<{ success: boolean }>(`/api/ad-destinations/${encodeURIComponent(id)}?workspace=${encodeURIComponent(workspaceId)}`, { method: "DELETE" }),

    // What each platform needs and can do, resolved against the server's own
    // configuration. The connect form is generated from this, so the UI can never
    // offer a platform the backend has no sender for, or ask for the wrong credential.
    platforms: () =>
      fetcher<{ platforms: AdPlatformCapability[] }>(`/api/ad-destinations/platforms`),

    // Send a real test conversion through the platform's test facility. Returns the
    // platform's own verdict; a rejection is still a 200 with ok:false, because the
    // request succeeded and the answer is the payload.
    test: (workspaceId: string, id: string) =>
      fetcher<{ result: { ok: boolean; message: string; detail?: string } }>(
        `/api/ad-destinations/${encodeURIComponent(id)}/test?workspace=${encodeURIComponent(workspaceId)}`,
        { method: "POST" },
      ),

    // Per-event delivery log for diagnosing "why is nothing arriving".
    deliveries: (workspaceId: string, id: string, limit = 50) =>
      fetcher<{
        deliveries: Array<{
          id: string;
          eventId: string;
          eventType: string;
          status: "pending" | "delivered" | "failed" | "dead" | "skipped";
          attempts: number;
          reason?: string;
          nextRetryAt?: string;
          createdAt: string;
          updatedAt: string;
        }>;
      }>(`/api/ad-destinations/${encodeURIComponent(id)}/deliveries?workspace=${encodeURIComponent(workspaceId)}&limit=${limit}`),

    // Begin an OAuth connection. Returns the provider consent URL for the caller to
    // open in a popup, rather than redirecting, so the dashboard keeps its state.
    oauthStart: (workspaceId: string, id: string, platform: string) =>
      fetcher<{ url: string }>(
        `/api/ad-destinations/oauth/start?workspace=${encodeURIComponent(workspaceId)}` +
        `&destination=${encodeURIComponent(id)}&platform=${encodeURIComponent(platform)}`,
      ),
  },

  // Multi-touch attribution.
  //
  // Every model reads the same touch ledger and differs only in weighting, which is what
  // makes the comparison meaningful: a difference between two models is a difference of
  // interpretation, not of collection.
  attribution: {
    models: () =>
      fetcher<{ models: AttributionModel[]; dimensions?: string[] }>(`/api/attribution/models`),

    credit: (workspaceId: string, params?: AttributionParams) =>
      fetcher<AttributionWindow & AttributionCurrency & {
        model: string;
        dimension: string;
        halfLifeDays: number;
        rows: AttributionCreditRow[];
        totals: AttributionTotals;
        summary: AttributionPathSummary;
      }>(`/api/attribution?${attributionQS(workspaceId, params)}`),

    compare: (workspaceId: string, params?: AttributionParams) =>
      fetcher<AttributionWindow & AttributionCurrency & { dimension: string; models: AttributionModelTotal[] }>(
        `/api/attribution/compare?${attributionQS(workspaceId, params)}`,
      ),

    journeys: (workspaceId: string, params?: AttributionParams) =>
      fetcher<AttributionWindow & { journeys: AttributionJourney[] }>(
        `/api/attribution/journeys?${attributionQS(workspaceId, params)}`,
      ),

    cohorts: (workspaceId: string, months = 12, currency?: string) =>
      fetcher<AttributionCurrency & { cohorts: RevenueCohort[]; months: number; timezone: string }>(
        `/api/attribution/cohorts?workspace=${encodeURIComponent(workspaceId)}&months=${months}${currency ? `&currency=${encodeURIComponent(currency)}` : ""}`,
      ),

    ltv: (workspaceId: string, limit = 25, currency?: string) =>
      fetcher<AttributionCurrency & { sources: LifetimeValueRow[] }>(
        `/api/attribution/ltv?workspace=${encodeURIComponent(workspaceId)}&limit=${limit}${currency ? `&currency=${encodeURIComponent(currency)}` : ""}`,
      ),

    coverage: (workspaceId: string, params?: AttributionParams) =>
      fetcher<AttributionCoverage>(`/api/attribution/coverage?${attributionQS(workspaceId, params)}`),

    // A plain URL for a download link; the browser sends the session cookie.
    exportUrl: (workspaceId: string, params?: AttributionParams) =>
      `${API_BASE}/api/attribution/export?${attributionQS(workspaceId, params)}`,

    settings: (workspaceId: string) =>
      fetcher<{ settings: AttributionSettings; limits: { lookbackDays: { min: number; max: number; default: number }; halfLifeDays: { min: number; max: number; default: number } } }>(
        `/api/attribution/settings?workspace=${encodeURIComponent(workspaceId)}`,
      ),
    saveSettings: (workspaceId: string, data: { lookbackDays?: number; halfLifeDays?: number; timezone?: string }) =>
      fetcher<{ settings: AttributionSettings }>(
        `/api/attribution/settings?workspace=${encodeURIComponent(workspaceId)}`,
        { method: "PUT", body: JSON.stringify(data) },
      ),
  },

  // Anomalies: unusual movements in the workspace's own metrics.
  anomalies: {
    list: (workspaceId: string, all = false) =>
      fetcher<{
        anomalies: AnomalyRow[];
        openCount: number;
        status: AnomalyDetectorStatus;
        historyDays: number;
        minHistoryDays: number;
        lastScannedOn: string;
        timezone: string;
        days: number;
      }>(
        `/api/anomalies?workspace=${encodeURIComponent(workspaceId)}${all ? "&all=true" : ""}`,
      ),
    acknowledge: (workspaceId: string, id: string) =>
      fetcher<{ success: boolean }>(
        `/api/anomalies/${encodeURIComponent(id)}/ack?workspace=${encodeURIComponent(workspaceId)}`,
        { method: "POST" },
      ),
  },

  // Ad campaigns: the platform campaigns spend sync has discovered, and which TRIMS
  // campaign each one's spend counts toward.
  //
  // Matching by name is only a fallback and refuses to guess between campaigns that
  // share a name, so anything unresolved shows up here to be mapped explicitly.
  adCampaigns: {
    list: (workspaceId: string) =>
      fetcher<{
        campaigns: Array<{
          id: string;
          destinationId: string;
          platform: string;
          platformCampaignId: string;
          name: string;
          campaignId?: string;
          campaignName?: string;
          ignored: boolean;
          matchSource: "manual" | "name";
          spendMinor: number;
          currency?: string;
          lastSeenAt?: string;
        }>;
      }>(`/api/ad-campaigns?workspace=${encodeURIComponent(workspaceId)}`),
    // Pass campaignId "" with ignored false to unmap and let the name fallback retry.
    map: (workspaceId: string, mapId: string, data: { campaignId?: string; ignored?: boolean }) =>
      fetcher<{ success: boolean }>(`/api/ad-campaigns/${encodeURIComponent(mapId)}?workspace=${encodeURIComponent(workspaceId)}`, {
        method: "PATCH",
        body: JSON.stringify({
          campaign_id: data.campaignId ?? "",
          ignored: data.ignored ?? false,
        }),
      }),
  },

  // Customers
  customers: {
    list: (workspaceId: string, params?: CustomerListParams) =>
      fetcher<{ customers: CustomerRow[]; total: number; page: number; pageSize: number }>(`/api/customers?${customerQS(workspaceId, params)}`),
    // Server-side CSV of every matching customer (not just one page).
    exportUrl: (workspaceId: string, params?: CustomerListParams) =>
      `${API_BASE}/api/customers/export?${customerQS(workspaceId, { ...params, page: undefined, pageSize: undefined })}`,
    get: (id: string, workspaceId: string) =>
      fetcher<{ customer: CustomerRow }>(`/api/customers/${id}?workspaceId=${workspaceId}`),
    events: (id: string, workspaceId: string) =>
      fetcher<{ events: Array<{ id: string; type: "lead" | "sale"; eventName: string; amount?: number; currency?: string; refund?: boolean; linkId?: string | null; shortCode?: string | null; metadata?: unknown; createdAt: string }>; total: number }>(`/api/customers/${id}/events?workspaceId=${workspaceId}`),
    delete: (id: string, workspaceId: string) =>
      fetcher<{ success: boolean }>(`/api/customers/${id}?workspaceId=${workspaceId}`, { method: "DELETE" }),
  },

  // Dashboards (shareable analytics)
  dashboards: {
    list: (workspaceId: string) =>
      fetcher<{ dashboards: Array<{ id: string; linkId: string | null; folderId: string | null; name: string | null; doIndex: boolean; hasPassword: boolean; showConversions: boolean; sections?: Record<string, boolean>; createdAt: string }> }>(`/api/dashboards?workspaceId=${workspaceId}`),
    create: (data: { linkId?: string; folderId?: string; name?: string; doIndex?: boolean; password?: string; showConversions?: boolean; sections?: Record<string, boolean>; workspaceId: string }) =>
      fetcher<{ id: string }>("/api/dashboards", { method: "POST", body: JSON.stringify(data) }),
    // Update an existing dashboard. Only provided fields change. Pass
    // password:"" to clear the password, or omit it to leave it unchanged.
    update: (id: string, data: { name?: string; doIndex?: boolean; showConversions?: boolean; sections?: Record<string, boolean>; password?: string }) =>
      fetcher<{ success: boolean }>(`/api/dashboards/${id}`, { method: "PATCH", body: JSON.stringify(data) }),
    delete: (id: string) =>
      fetcher<void>(`/api/dashboards/${id}`, { method: "DELETE" }),
  },

  // Audit Logs
  auditLogs: {
    list: (workspaceId: string, filters?: { resourceType?: string; action?: string }) => {
      const params = new URLSearchParams({ workspaceId });
      if (filters?.resourceType) params.set("resourceType", filters.resourceType);
      if (filters?.action) params.set("action", filters.action);
      return fetcher<{ logs: Array<{ id: string; action: string; resourceType: string; resourceId: string | null; description: string | null; userName: string | null; userEmail: string | null; createdAt: string; changeSet: unknown }>; total: number }>(`/api/audit-logs?${params.toString()}`);
    },
  },

  // Scoped API Tokens (developer API)
  tokens: {
    list: (workspaceId: string) =>
      fetcher<{
        tokens: Array<{ id: string; name: string; partialKey: string; scopes: string | null; expiresAt: string | null; lastUsedAt: string | null; createdAt: string }>;
        /**
         * This month's consumption against the plan's allowance. Sent with the
         * token list so a customer can see the monthly quota coming rather than
         * discovering it through 429s.
         *
         * quota/percentUsed/remaining are absent when the workspace has no
         * allowance to report against, so treat them as optional rather than
         * rendering "0".
         */
        usage?: {
          requestsThisMonth: number;
          resetsAt: string;
          quota?: number;
          ratePerMinute?: number;
          percentUsed?: number;
          remaining?: number;
        };
      }>(`/api/tokens?workspaceId=${workspaceId}`),
    create: (data: { name: string; scopes: string; expiresIn?: number; workspaceId: string }) =>
      fetcher<{ id: string; key: string; partialKey: string; scopes: string }>("/api/tokens", { method: "POST", body: JSON.stringify(data) }),
    delete: (id: string, workspaceId?: string) =>
      fetcher<void>(`/api/tokens/${id}${workspaceId ? `?workspaceId=${workspaceId}` : ""}`, { method: "DELETE" }),
    /** Issues a new key for the token and invalidates the old one. The key is returned once. */
    rotate: (id: string, workspaceId?: string) =>
      fetcher<{ id?: string; key: string; partialKey?: string }>(
        `/api/tokens/${encodeURIComponent(id)}/rotate${workspaceId ? `?workspaceId=${encodeURIComponent(workspaceId)}` : ""}`,
        { method: "POST" },
      ),
  },

  // API Keys
  apiKeys: {
    list: (workspaceId: string) =>
      fetcher<{ keys: Array<{ id: string; name: string; prefix: string; scopes: string[]; created_at: string; last_used_at: string | null }> }>(
        `/api/keys?workspace_id=${encodeURIComponent(workspaceId)}`
      ),
    create: (data: { name: string; scopes: string[]; workspaceId: string }) =>
      fetcher<{ key: string; id: string }>("/api/keys", {
        method: "POST",
        body: JSON.stringify({ name: data.name, scopes: data.scopes, workspace_id: data.workspaceId }),
      }),
    delete: (id: string) => fetcher<void>(`/api/keys/${id}`, { method: "DELETE" }),
  },

  // Branding / white-label helpers.
  branding: {
    /**
     * Ask the server to figure out a favicon URL from a domain. Server does a
     * SSRF-safe fetch of `https://<domain>/favicon.ico`, falls back to parsing
     * `<link rel="icon">` from the site's HTML, and finally to Google's public
     * favicon service, so this always returns something the UI can preview.
     */
    detectFavicon: (domain: string) =>
      fetcher<{ favicon_url: string; source: "direct" | "scrape" | "google" }>(
        "/api/branding/favicon-detect",
        { method: "POST", body: JSON.stringify({ domain }) }
      ),

    /**
     * Live provisioning status for a workspace's white-label dashboard domain,
     * plus the exact CNAME record the customer must add. `status` is one of
     * active | pending | initializing | manual | unknown | not_found.
     */
    domainStatus: (workspaceId: string) =>
      fetcher<{
        configured: boolean;
        domain: string;
        cname_name: string;
        cname_target: string;
        automated: boolean;
        status: string;
        active: boolean;
      }>(`/api/branding/domain-status?workspace=${encodeURIComponent(workspaceId)}`),
  },
} as const;

// TanStack Query key factory
// Consistent key structure for cache invalidation

export const queryKeys = {
  links: {
    all: ["links"] as const,
    list: (params?: Record<string, unknown>) =>
      ["links", "list", params] as const,
    detail: (id: string) => ["links", "detail", id] as const,
  },
  analytics: {
    all: ["analytics"] as const,
    summary: (period: string, params?: AnalyticsQueryParams) => ["analytics", "summary", period, params] as const,
    link: (shortCode: string, period: string) =>
      ["analytics", "link", shortCode, period] as const,
    topLinks: (workspaceId: string | undefined, period: string, limit?: number) =>
      ["analytics", "top-links", workspaceId, period, limit] as const,
    cities: (workspaceId: string, country: string, period: string) =>
      ["analytics", "cities", workspaceId, country, period] as const,
    ml: (shortCode: string, workspaceId?: string) =>
      ["analytics", "ml", shortCode, workspaceId] as const,
    forecast: (shortCode: string, days?: number, workspaceId?: string) =>
      ["analytics", "forecast", shortCode, days, workspaceId] as const,
    cohorts: (workspaceId: string | undefined, period: string) =>
      ["analytics", "cohorts", workspaceId, period] as const,
    funnels: (workspaceId: string | undefined, period: string) =>
      ["analytics", "funnels", workspaceId, period] as const,
    retention: (workspaceId: string | undefined, period: string) =>
      ["analytics", "retention", workspaceId, period] as const,
    darkSocial: (shortCode: string, period: string, workspaceId?: string) =>
      ["analytics", "dark-social", shortCode, period, workspaceId] as const,
    performance: (shortCode: string, workspaceId?: string) =>
      ["analytics", "performance", shortCode, workspaceId] as const,
    recentClicks: (workspaceId: string | undefined, period: string, limit?: number, alias?: string) =>
      ["analytics", "recent-clicks", workspaceId, period, limit, alias] as const,
    alerts: (shortCode: string) =>
      ["analytics", "alerts", shortCode] as const,
  },
  workspaces: {
    all: ["workspaces"] as const,
    list: () => ["workspaces", "list"] as const,
    usage: (id: string) => ["workspaces", "usage", id] as const,
  },
  activity: {
    all: ["activity"] as const,
    list: (limit?: number) => ["activity", "list", limit] as const,
  },
  notifications: {
    all: ["notifications"] as const,
    list: () => ["notifications", "list"] as const,
  },
  domains: {
    all: ["domains"] as const,
    list: (workspaceId: string) => ["domains", "list", workspaceId] as const,
  },
  folders: {
    all: ["folders"] as const,
    list: (workspaceId: string) => ["folders", "list", workspaceId] as const,
  },
  tags: {
    all: ["tags"] as const,
    list: (workspaceId: string) => ["tags", "list", workspaceId] as const,
  },
  team: {
    all: ["team"] as const,
    list: (workspaceId?: string) => ["team", "list", workspaceId] as const,
    invites: (workspaceId?: string) => ["team", "invites", workspaceId] as const,
  },
  campaigns: {
    all: ["campaigns"] as const,
    // Scoped by workspace: the list endpoint is per-workspace, so an unscoped key
    // would serve one workspace's campaigns to another after switching.
    list: (workspaceId?: string) => ["campaigns", "list", workspaceId] as const,
  },
  conversions: {
    all: ["conversions"] as const,
    summary: (workspaceId: string, period?: string) => ["conversions", "summary", workspaceId, period] as const,
    events: (workspaceId: string) => ["conversions", "events", workspaceId] as const,
  },
  customers: {
    all: ["customers"] as const,
    list: (workspaceId: string) => ["customers", "list", workspaceId] as const,
    detail: (id: string) => ["customers", "detail", id] as const,
    events: (id: string) => ["customers", "events", id] as const,
  },
  dashboards: {
    all: ["dashboards"] as const,
    list: (workspaceId: string) => ["dashboards", "list", workspaceId] as const,
  },
  auditLogs: {
    all: ["auditLogs"] as const,
    list: (workspaceId: string) => ["auditLogs", "list", workspaceId] as const,
  },
  tokens: {
    all: ["tokens"] as const,
    list: (workspaceId: string) => ["tokens", "list", workspaceId] as const,
  },
  workflows: {
    all: ["workflows"] as const,
    list: (workspaceId: string) => ["workflows", "list", workspaceId] as const,
  },
  embedTokens: {
    all: ["embedTokens"] as const,
    list: (workspaceId: string) => ["embedTokens", "list", workspaceId] as const,
  },
  auth: {
    me: ["auth", "me"] as const,
  },
} as const;
