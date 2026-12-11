"use client";

import { useParams, useSearchParams } from "next/navigation";
import { useEffect, useMemo, useState } from "react";
import { motion } from "framer-motion";
import {
  IconClick,
  IconCurrencyDollar,
  IconGlobe,
  IconLink,
  IconLock,
  IconShoppingCart,
  IconTarget,
  IconTrendingUp,
  IconUsers,
} from "@tabler/icons-react";
import { backendUrl } from "@/lib/backend";
import {
  ChartCard,
  type ClickPoint,
  BreakdownList,
  type BreakdownItem,
  type GeoCountry,
  ReferrerIcon,
  getReferrerLabel,
  resolveCountryCode,
} from "@/components/analytics/viz";
import { CountryFlag } from "@/components/analytics/country-flag";
import {
  SharedAnalyticsView,
  getVisibleAnalyticsTabs,
  type AnalyticsViewData,
} from "@/components/analytics/analytics-view";

/**
 * Public shared dashboard (white-label). Fetches the public payload and renders
 * it through the same <SharedAnalyticsView> used by the authenticated
 * /analytics page, so the two never drift. Branding (name/logo/color/favicon)
 * is applied around the shared view.
 */
export default function PublicDashboardPage() {
  const params = useParams();
  const searchParams = useSearchParams();
  const id = params.id as string;
  const passwordParam = searchParams.get("password") || "";

  const [data, setData] = useState<any>(null);
  const [meta, setMeta] = useState<any>(null);
  const [error, setError] = useState<string | null>(null);
  const [needsPassword, setNeedsPassword] = useState(false);
  const [password, setPassword] = useState("");
  const [loading, setLoading] = useState(true);
  const [wrongPassword, setWrongPassword] = useState(false);
  // Server and network failures can be retried; a missing dashboard cannot.
  const [retryable, setRetryable] = useState(false);
  const [tab, setTab] = useState("traffic");

  const fetchDashboard = async (pwd?: string) => {
    setLoading(true);
    setError(null);
    setWrongPassword(false);
    setRetryable(false);
    try {
      const usePwd = pwd ?? passwordParam;
      const url = backendUrl(`/d/${encodeURIComponent(id)}`);
      const res = await fetch(
        url,
        usePwd
          ? {
              method: "POST",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify({ password: usePwd }),
            }
          : undefined,
      );
      if (res.status === 401 || res.status === 429) {
        const body = await res.json().catch(() => ({}));
        setMeta(body);
        if (body.needs_password) {
          setNeedsPassword(true);
          if (pwd) setWrongPassword(res.status === 401);
          if (res.status === 429)
            setError("Too many attempts. Please wait 15 minutes before trying again.");
        } else {
          setError("You don't have access to this dashboard.");
        }
        setLoading(false);
        return;
      }
      if (!res.ok) {
        setError(res.status >= 500 ? "Analytics are temporarily unavailable." : "This dashboard doesn't exist or is no longer shared.");
        setRetryable(res.status >= 500);
        setLoading(false);
        return;
      }
      const json = await res.json();
      setData(json);
      setMeta(json);
      setNeedsPassword(false);
      if (usePwd && passwordParam && typeof window !== "undefined") {
        window.history.replaceState({}, "", `/d/${id}`);
      }
    } catch {
      setError("Couldn't load the dashboard. Check your connection and try again.");
      setRetryable(true);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (id) fetchDashboard();
  }, [id]); // eslint-disable-line react-hooks/exhaustive-deps

  // Apply white-label document chrome (title + favicon) from safe metadata,
  // even before a protected dashboard is unlocked. Restores on unmount.
  useEffect(() => {
    const source = data ?? meta;
    if (!source) return;
    const b = source.branding ?? {};
    if (!b.white_label) return;
    const previousTitle = document.title;
    const wsName = (b.workspace_name || "").trim();
    const dashName = (source.dashboard?.name || "").trim();
    const title = dashName || (wsName ? `${wsName} Analytics` : "Analytics");
    document.title = title;
    const fav = (b.favicon || "").trim();
    let link = document.querySelector<HTMLLinkElement>('link[rel="icon"]');
    const previousFavicon = link?.href;
    if (fav) {
      if (!link) {
        link = document.createElement("link");
        link.rel = "icon";
        document.head.appendChild(link);
      }
      link.href = fav;
    }
    return () => {
      document.title = previousTitle;
      if (link && previousFavicon) link.href = previousFavicon;
    };
  }, [data, meta]);

  const shellBranding = (data ?? meta)?.branding ?? {};
  const shellAccent = /^#[0-9a-fA-F]{6}$/.test(shellBranding.brand_color || "")
    ? shellBranding.brand_color
    : "#A1A1AA";
  const shellName = (shellBranding.workspace_name || "").trim();
  const shellLogo = (shellBranding.logo || "").trim();
  // Label colour for a button filled with the workspace's brand colour. It was
  // always --text-100, which is near-black in the light theme, so a dark brand
  // colour (navy, black) made "View Dashboard" unreadable. Black or white is
  // picked from the fill's luminance (WCAG relative luminance, 0.179 crossover).
  const shellAccentInk = (() => {
    const hex = (shellAccent || "#A1A1AA").slice(1);
    const [r, g, b] = [0, 2, 4].map((i) => {
      const c = parseInt(hex.slice(i, i + 2), 16) / 255;
      return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
    });
    return 0.2126 * r + 0.7152 * g + 0.0722 * b > 0.179 ? "#000000" : "#FFFFFF";
  })();

  // Loading
  // Not while a password is being checked: the prompt stays on screen with a
  // pending button, instead of being swapped for a full-page spinner and back.
  if (loading && !needsPassword) {
    return (
      <div role="status" className="min-h-screen bg-[var(--bg-base)] flex items-center justify-center">
        <div className="text-center space-y-3">
          {shellLogo && (
            // eslint-disable-next-line @next/next/no-img-element
            <img src={shellLogo} alt={shellName || "Logo"} className="mx-auto h-9 w-9 rounded-lg object-contain" />
          )}
          <div
            className="h-8 w-8 mx-auto rounded-full border-2 border-t-transparent animate-spin"
            style={{ borderColor: `${shellAccent} transparent ${shellAccent} ${shellAccent}` }}
          />
          <p className="text-sm text-[var(--text-300)] font-mono">Loading {shellName ? `${shellName} ` : ""}analytics…</p>
        </div>
      </div>
    );
  }

  // Password prompt
  if (needsPassword) {
    return (
      <div className="min-h-screen bg-[var(--bg-base)] flex items-center justify-center p-4">
        <motion.div initial={{ opacity: 0, y: 10 }} animate={{ opacity: 1, y: 0 }} className="w-full max-w-sm space-y-5">
          <div className="text-center space-y-2">
            {shellLogo ? (
              // eslint-disable-next-line @next/next/no-img-element
              <img src={shellLogo} alt={shellName || "Logo"} className="mx-auto h-12 w-12 rounded-xl object-contain ring-1 ring-[rgba(var(--wash-rgb),0.1)]" />
            ) : (
              <div className="h-12 w-12 mx-auto rounded-xl flex items-center justify-center ring-1" style={{ background: `${shellAccent}12`, boxShadow: `inset 0 0 0 1px ${shellAccent}28` }}>
                <IconLock size={20} style={{ color: shellAccent }} />
              </div>
            )}
            <h1 className="text-lg font-semibold text-[var(--text-100)]">{shellName ? `${shellName} analytics` : "Protected dashboard"}</h1>
            <p className="text-sm text-[var(--text-300)]">Enter the password to view analytics.</p>
          </div>
          <form onSubmit={(e) => { e.preventDefault(); fetchDashboard(password); }} className="space-y-3">
            {/* The field had only a placeholder, which screen readers do not
                reliably announce and which disappears once typing starts. */}
            <label htmlFor="dashboard-password" className="sr-only">Dashboard password</label>
            <input
              id="dashboard-password"
              type="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              aria-invalid={wrongPassword}
              aria-describedby={wrongPassword || error ? "dashboard-password-error" : undefined}
              placeholder="Enter password"
              className="w-full h-10 rounded-lg border border-[var(--border-default)] bg-[var(--bg-base)] px-3 text-sm text-[var(--text-100)] placeholder:text-[var(--text-300)] focus:outline-none focus:ring-1"
              style={{ borderColor: password ? `${shellAccent}55` : undefined }}
              autoFocus
            />
            <button
              type="submit"
              className="w-full h-10 rounded-lg text-sm font-medium transition-opacity hover:opacity-90 disabled:opacity-50"
              style={{ background: shellAccent, color: shellAccentInk }}
              disabled={loading || !password}
              aria-busy={loading}
            >
              {loading ? "Checking…" : "View dashboard"}
            </button>
          </form>
          {(wrongPassword || error) && (
            <p id="dashboard-password-error" role="alert" className="text-center text-sm text-[var(--danger)]">{error || "Incorrect password"}</p>
          )}
        </motion.div>
      </div>
    );
  }

  // Error
  if (error) {
    return (
      <div className="min-h-screen bg-[var(--bg-base)] flex items-center justify-center p-4">
        <div className="text-center space-y-3">
          <h1 className="text-lg font-semibold text-[var(--text-100)]">Dashboard unavailable</h1>
          <p className="text-sm text-[var(--text-300)]">{error}</p>
          {retryable && (
            <button
              type="button"
              onClick={() => fetchDashboard()}
              className="h-10 rounded-lg border border-[var(--border-default)] px-4 text-sm font-medium text-[var(--text-100)] transition-colors hover:bg-[rgba(var(--wash-rgb),0.04)]"
            >
              Try again
            </button>
          )}
        </div>
      </div>
    );
  }

  if (!data) return null;

  return <PublicDashboardBody data={data} tab={tab} setTab={setTab} accent={shellAccent} />;
}

/*
   Body: extracted so all data-shaping hooks run unconditionally (never after
   an early return). Renders the shared analytics view with branding chrome.
*/
function PublicDashboardBody({
  data,
  tab,
  setTab,
  accent,
}: {
  data: any;
  tab: string;
  setTab: (v: string) => void;
  accent: string;
}) {
  const summary = data.summary ?? {};
  const daily = data.daily ?? [];
  const countries = data.countries ?? [];
  const referrers = data.referrers ?? [];
  const devices = data.devices ?? [];
  const browsers = data.browsers ?? [];
  const operatingSystems = data.operating_systems ?? [];
  const conversions = data.conversions ?? null;
  const topLinks = data.top_links ?? [];
  const hourly = data.hourly_distribution ?? [];
  const cities = data.cities ?? [];
  const languages = data.languages ?? [];
  const utmSources = data.utm_sources ?? [];
  const utmMediums = data.utm_mediums ?? [];
  const socialReferrers = data.social_referrers ?? [];
  const searchReferrers = data.search_referrers ?? [];
  const funnel = data.funnel ?? [];
  const retention = data.retention ?? null;
  const cohorts = data.cohorts ?? [];
  const darkSocial = data.dark_social ?? null;
  const performance = data.performance ?? null;
  const forecast = data.forecast ?? null;
  const smartInsights = data.smart_insights ?? null;
  const recentClicks = data.recent_clicks ?? [];
  const focusCode = data.focus_code ?? "";

  const dashboard = data.dashboard ?? {};
  const sections: Record<string, boolean> = dashboard.sections ?? {};
  const dashboardName: string = (dashboard.name || "").trim();
  const isLinkScoped: boolean = !!dashboard.is_link_scoped;
  const scopedLink: string = dashboard.scoped_link || "";

  const branding = data.branding ?? {};
  const whiteLabel: boolean = !!branding.white_label;
  const brandLogo: string = (branding.logo || "").trim();
  const brandName: string = (branding.workspace_name || "").trim();

  const show = (key: string) => sections[key] !== false;

  const chartData: ClickPoint[] = daily.map((d: any) => ({
    date: d.date,
    clicks: d.clicks ?? 0,
    unique: d.unique_visitors ?? 0,
  }));

  const geoData: GeoCountry[] = countries.map((c: any) => ({
    name: c.country,
    code: resolveCountryCode(c.country_code || c.country),
    clicks: c.clicks,
    percentage: c.pct ?? 0,
  }));

  const countryItems: BreakdownItem[] = geoData.map((c) => ({
    id: c.code,
    label: c.name,
    icon: <CountryFlag code={c.code} name={c.name} />,
    value: c.clicks,
  }));

  const referrerItems: BreakdownItem[] = referrers.map((r: any) => ({
    id: r.referrer || "direct",
    label: getReferrerLabel(r.referrer || "(direct)"),
    icon: <ReferrerIcon referrer={r.referrer} size={16} />,
    value: r.clicks,
  }));

  const socialItems: BreakdownItem[] = socialReferrers.map((r: any) => ({
    id: r.source || r.referrer || "(other)",
    label: getReferrerLabel(r.source || r.referrer || "Other"),
    icon: <ReferrerIcon referrer={r.source || r.referrer} size={16} />,
    value: r.clicks ?? 0,
  }));

  const searchItems: BreakdownItem[] = searchReferrers.map((r: any) => ({
    id: r.source || r.referrer || "(other)",
    label: getReferrerLabel(r.source || r.referrer || "Other"),
    icon: <ReferrerIcon referrer={r.source || r.referrer} size={16} />,
    value: r.clicks ?? 0,
  }));

  const utmItems: BreakdownItem[] = utmSources.map((u: any) => ({
    id: u.name,
    label: u.name,
    icon: <IconTarget size={12} className="text-[var(--text-300)]" />,
    value: u.clicks,
  }));

  const utmMediumItems: BreakdownItem[] = utmMediums.map((u: any) => ({
    id: u.name,
    label: u.name,
    icon: <IconTarget size={12} className="text-[var(--text-300)]" />,
    value: u.clicks,
  }));

  const browserItems: BreakdownItem[] = browsers.map((b: any) => ({
    id: b.name,
    label: b.name,
    value: b.clicks,
  }));

  const langItems: BreakdownItem[] = languages.map((l: any) => ({
    id: l.name,
    label: l.name,
    icon: <IconGlobe size={12} className="text-[var(--text-300)]" />,
    value: l.clicks,
  }));

  const topLinkItems: BreakdownItem[] = topLinks.map((l: any) => ({
    id: l.alias,
    label: `/${l.alias}`,
    secondary: hostnameOf(l.original_url),
    icon: (
      <span className="flex h-4 w-4 shrink-0 items-center justify-center rounded-[3px] bg-[rgba(var(--brand-rgb),0.15)] font-mono text-[11px] font-bold text-[var(--brand)]">
        /
      </span>
    ),
    value: l.clicks,
  }));

  const totalClicks = summary.total_clicks ?? 0;
  const uniqueVisitors = summary.unique_visitors ?? 0;
  const ctr = totalClicks > 0 ? (uniqueVisitors / totalClicks) * 100 : 0;

  const insightsAnalytics = {
    totalClicks,
    uniqueVisitors,
    humanClicks: summary.human_clicks ?? totalClicks,
    botClicks: summary.bot_clicks ?? 0,
    botPercentage: summary.bot_percentage ?? 0,
    countries: geoData.map((c) => ({ country: c.name, clicks: c.clicks, pct: c.percentage })),
    hourlyDistribution: hourly,
    daily: daily.map((d: any) => ({ date: d.date, clicks: d.clicks, unique_visitors: d.unique_visitors })),
    devices: devices.map((d: any) => ({ device: d.device, clicks: d.clicks, pct: d.pct })),
    referrers: referrers.map((r: any) => ({ referrer: r.referrer, clicks: r.clicks, pct: r.pct })),
    prevPeriod: {
      totalClicks: summary.prev_period?.total_clicks ?? 0,
      uniqueVisitors: summary.prev_period?.unique_visitors ?? 0,
      activeLinks: summary.prev_period?.active_links ?? 0,
    },
  };

  const dailyHistory = daily.map((d: any) => d.clicks ?? 0);

  // Cities card (public flat top-cities list; auth uses a country drilldown).
  const citiesNode = (
    <ChartCard title="Top cities" subtitle="Geographic breakdown by city">
      {cities.length > 0 ? (
        <BreakdownList
          items={cities.map((c: any) => ({
            id: c.name,
            label: c.name,
            icon: <IconGlobe size={12} className="text-[var(--text-300)]" />,
            value: c.clicks,
          }))}
          limit={10}
          searchable
        />
      ) : (
        <div className="py-10 text-center text-[12px] text-[var(--text-300)]">No city data yet</div>
      )}
    </ChartCard>
  );

  const conversionsNode =
    show("conversions") && conversions ? (
      <ChartCard title="Conversions" subtitle="Leads, sales and revenue over the last 30 days">
        <div className="grid grid-cols-2 gap-3 p-1 lg:grid-cols-4">
          <ConversionTile label="Leads" value={(conversions.leads ?? 0).toLocaleString()} icon={IconTarget} />
          <ConversionTile label="Sales" value={(conversions.sales ?? 0).toLocaleString()} icon={IconShoppingCart} />
          <ConversionTile
            label="Revenue"
            value={new Intl.NumberFormat("en-US", { style: "currency", currency: "USD", maximumFractionDigits: 2 }).format((conversions.revenue ?? 0) / 100)}
            icon={IconCurrencyDollar}
            emphasis
          />
          <ConversionTile label="Conversion rate" value={`${(conversions.conversion_rate ?? 0).toFixed(1)}%`} icon={IconTrendingUp} />
        </div>
      </ChartCard>
    ) : undefined;

  const liveSummaryNode = (
    <ChartCard title="Last 30 days" subtitle="Totals and top regions">
      <div className="space-y-3">
        <div className="grid grid-cols-2 gap-2">
          <div className="rounded-[8px] border border-[rgba(var(--wash-rgb),0.06)] bg-[rgba(var(--wash-rgb),0.015)] p-3">
            <div className="font-mono text-[11px] uppercase tracking-wider text-[var(--text-300)]">Clicks</div>
            <div className="mt-1 font-mono text-[20px] font-semibold tabular-nums leading-none text-[var(--text-100)]">{totalClicks.toLocaleString()}</div>
          </div>
          <div className="rounded-[8px] border border-[rgba(var(--wash-rgb),0.06)] bg-[rgba(var(--wash-rgb),0.015)] p-3">
            <div className="font-mono text-[11px] uppercase tracking-wider text-[var(--text-300)]">Unique</div>
            <div className="mt-1 font-mono text-[20px] font-semibold tabular-nums leading-none text-[var(--text-100)]">{uniqueVisitors.toLocaleString()}</div>
          </div>
        </div>
        {geoData.length > 0 && (
          <div>
            <div className="mb-1.5 font-mono text-[11px] uppercase tracking-wider text-[var(--text-300)]">Top regions</div>
            <div className="space-y-1">
              {geoData.slice(0, 5).map((c) => (
                <div key={c.code} className="flex items-center gap-2 text-[12px]">
                  <CountryFlag code={c.code} name={c.name} size="sm" />
                  <span className="flex-1 truncate text-[var(--text-200)]">{c.name}</span>
                  <span className="font-mono tabular-nums text-[var(--text-300)]">{c.clicks.toLocaleString()}</span>
                </div>
              ))}
            </div>
          </div>
        )}
      </div>
    </ChartCard>
  );

  const viewData: AnalyticsViewData = {
    totalClicks,
    uniqueVisitors,
    ctr,
    activeLinks: summary.active_links ?? 0,
    sparkClicks: daily.slice(-14).map((d: any) => d.clicks ?? 0),
    sparkUnique: daily.slice(-14).map((d: any) => d.unique_visitors ?? 0),
    insightsAnalytics,
    topCountryName: geoData[0]?.name,
    chartData,
    range: "30d",
    humanClicks: summary.human_clicks ?? totalClicks,
    botClicks: summary.bot_clicks ?? 0,
    botPct: summary.bot_percentage ?? 0,
    hourly,
    geoData,
    countryItems,
    citiesNode,
    topLinkItems,
    topLinksCount: topLinks.length,
    devices: devices.map((d: any) => ({ device: d.device, clicks: d.clicks })),
    browsers: browsers.map((b: any) => ({ browser: b.name, clicks: b.clicks })),
    operatingSystems: operatingSystems.map((o: any) => ({ os: o.name, clicks: o.clicks })),
    browserItems,
    langItems,
    referrerItems,
    socialItems,
    searchItems,
    utmItems,
    utmMediumItems,
    conversionsNode,
    funnelStages: funnel,
    retentionData: retention,
    cohortsData: cohorts,
    focusAlias: focusCode,
    darkSocial,
    performance,
    forecast,
    dailyHistory,
    resolvedML: smartInsights,
    recentClicks,
    liveSummaryNode,
  };

  // Keep the active tab valid for the sections this dashboard exposes.
  const visibleTabs = useMemo(() => getVisibleAnalyticsTabs("public", sections), [sections]);
  useEffect(() => {
    if (visibleTabs.length > 0 && !visibleTabs.includes(tab)) setTab(visibleTabs[0]);
  }, [visibleTabs, tab, setTab]);

  const wrapperStyle = { ["--brand" as string]: accent } as React.CSSProperties;

  return (
    <div className="min-h-screen bg-[var(--bg-base)]" style={wrapperStyle}>
      <div
        className="pointer-events-none fixed inset-x-0 top-0 h-[400px] z-0"
        style={{ background: `radial-gradient(ellipse 80% 50% at 50% -20%, ${accent}0f, transparent 70%)` }}
      />

      <div className="relative z-10 mx-auto max-w-[1280px] px-4 sm:px-6 py-8 space-y-5">
        {/* Header */}
        <header className="flex items-center justify-between gap-3">
          <div className="flex items-center gap-3 min-w-0">
            {whiteLabel && brandLogo && (
              // eslint-disable-next-line @next/next/no-img-element
              <img src={brandLogo} alt={brandName || "Logo"} className="h-9 w-9 rounded-lg object-contain ring-1 ring-[rgba(var(--wash-rgb),0.1)] bg-[rgba(var(--wash-rgb),0.03)] shrink-0" />
            )}
            <div className="min-w-0">
              <div className="flex items-center gap-2">
                <h1 className="text-[22px] font-semibold leading-none tracking-[-0.02em] text-[var(--text-100)] truncate">
                  {dashboardName || (whiteLabel && brandName ? `${brandName} Analytics` : "Shared Analytics")}
                </h1>
                {isLinkScoped ? (
                  <span className="inline-flex items-center gap-1 rounded-full px-2 py-0.5 font-mono text-[11px]" style={{ border: `1px solid ${accent}33`, background: `${accent}10`, color: accent }}>
                    <IconLink size={10} />/{scopedLink}
                  </span>
                ) : (
                  <span className="font-mono text-[12px] text-[var(--text-300)]">· Public</span>
                )}
              </div>
              <p className="mt-1.5 text-[12px] text-[var(--text-300)]">
                {isLinkScoped ? "Link performance" : "Performance"} over the last 30 days
                {!whiteLabel && (
                  <>
                    {" · Powered by "}
                    <a href="https://trims.app" className="hover:underline" style={{ color: accent }} target="_blank" rel="noopener noreferrer">
                      TRIMS
                    </a>
                  </>
                )}
              </p>
            </div>
          </div>
          {/* A pulsing "Live" pill sat here. The page is fetched once and never
              refreshes, so it claimed a stream the viewer does not get. The footer's
              "Enterprise URL Shortener" went for the reason given in app/layout.tsx. */}
        </header>

        <SharedAnalyticsView
          data={viewData}
          options={{ variant: "public", sections, tab, onTabChange: setTab }}
        />

        {/* Footer: platform attribution hidden entirely when white-labeled. */}
        <footer className="pt-6 text-center">
          {whiteLabel ? (
            brandName ? (
              <p className="text-[12px] text-[var(--text-400)]">&copy; {new Date().getFullYear()} {brandName}</p>
            ) : null
          ) : (
            <p className="text-[12px] text-[var(--text-400)]">
              Powered by{" "}
              <a href="https://trims.app" className="hover:underline" style={{ color: accent }} target="_blank" rel="noopener noreferrer">
                TRIMS
              </a>
            </p>
          )}
        </footer>
      </div>
    </div>
  );
}

function hostnameOf(url?: string | null): string | undefined {
  if (!url) return undefined;
  try {
    return new URL(url.startsWith("http") ? url : `https://${url}`).hostname.replace(/^www\./, "");
  } catch {
    return url.length > 32 ? `${url.slice(0, 32)}…` : url;
  }
}

function ConversionTile({
  label,
  value,
  icon: Icon,
  emphasis,
}: {
  label: string;
  value: string;
  icon: React.ComponentType<{ size?: number | string; className?: string }>;
  emphasis?: boolean;
}) {
  return (
    <div className="rounded-[10px] border border-[rgba(var(--wash-rgb),0.06)] bg-[var(--bg-base)] p-4">
      <div className="flex items-center justify-between">
        <span className="text-[12px] font-medium uppercase tracking-wide text-[var(--text-300)]">{label}</span>
        <Icon size={15} className={emphasis ? "text-[var(--success)]" : "text-[rgba(var(--brand-rgb),0.7)]"} />
      </div>
      <div className={`mt-2 text-[22px] font-semibold tabular-nums ${emphasis ? "text-[var(--success)]" : "text-[var(--text-100)]"}`}>{value}</div>
    </div>
  );
}
