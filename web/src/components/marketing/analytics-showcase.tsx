"use client";

import { useId, useState } from "react";
import dynamic from "next/dynamic";
import Link from "next/link";
import {
  IconActivity, IconArrowRight, IconBolt, IconBrain, IconChartArea,
  IconCheck, IconClipboardList, IconDeviceMobile,
  IconShieldCheck, IconTrendingUp, IconWorld,
} from "@tabler/icons-react";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { ChartCard } from "@/components/analytics/viz/chart-card";
import { ClickVolumeChart } from "@/components/analytics/viz/click-volume-chart";
import { BreakdownList } from "@/components/analytics/viz/breakdown-list";
import { HourlyHeatmap } from "@/components/analytics/viz/hourly-heatmap";
import { DonutStat } from "@/components/analytics/viz/donut-stat";
import { ForecastCard } from "@/components/analytics/viz/forecast-card";
import { RawClickLog } from "@/components/analytics/raw-click-log";
import { CountryFlag } from "@/components/analytics/country-flag";
import {
  allocate, SAMPLE_BOTS, SAMPLE_COUNTRIES, SAMPLE_DAYS,
  SAMPLE_EVENTS, SAMPLE_FORECAST, SAMPLE_TOTAL, SAMPLE_VISITORS,
} from "./analytics-demo-data";

const FOCUS = "focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-[var(--brand)]";
const GeoMap = dynamic(() => import("@/components/analytics/viz/geo-map").then(module => module.GeoMap), {
  loading: () => <p className="flex h-64 items-center justify-center text-xs text-[var(--text-300)]">Loading geographic view…</p>,
});
const fmt = (value: number) => value.toLocaleString("en-US");
// Pro markers follow the backend: languages, UTM, social and search breakdowns come
// from the summary's `secondary` block, which internal/app fills only with
// advanced_analytics, and Free gets the top five rows of the rest. The KPI row showed
// "Click-through rate · 251,480 sample impressions"; nothing records impressions, so
// it shows human clicks, which the summary does report.
const AREAS = [
  { id: "traffic", label: "Traffic", icon: IconChartArea, title: "Understand the activity. Separate the noise.", description: "Compare clicks and unique visitors, inspect bot traffic, and find the hours your audience is most active.", features: ["Click volume & unique visitors", "Human / bot traffic", "Hourly heatmaps & top links"], pro: false },
  { id: "geo", label: "Geography", icon: IconWorld, title: "See where your audience actually is.", description: "Explore countries, then drill into cities to understand where a campaign is finding its audience.", features: ["Country breakdowns", "City-level drilldowns · Pro", "Visitor languages · Pro"], pro: false },
  { id: "devices", label: "Devices", icon: IconDeviceMobile, title: "Build for the screens your visitors use.", description: "Compare devices, browsers, and operating systems before choosing a destination or refining a campaign.", features: ["Mobile, desktop & tablet", "Browser breakdowns", "Operating systems"], pro: false },
  { id: "referrers", label: "Referrers", icon: IconTrendingUp, title: "Know which channels bring people in.", description: "Read social, search, direct, and tagged traffic together. Go deeper with UTM source and medium breakdowns.", features: ["Top referrers", "Social, search & UTM breakdowns · Pro", "Direct & unattributed traffic"], pro: false },
  // No Conversions view: conversion and revenue reporting is not live yet, and the
  // homepage shows only what works today. It returns when the feature ships.
  { id: "insights", label: "Insights", icon: IconBrain, title: "Make the patterns easier to act on.", description: "Explore forecasts, traffic quality, dark-social estimates, and smart insights. Spot changes worth investigating.", features: ["Forecasts & trend analysis", "Anomaly and bot-surge alerts", "Smart insights · Beta"], pro: true },
  { id: "live", label: "Live", icon: IconBolt, title: "Watch a campaign find its audience.", description: "The dashboard streams incoming clicks with location, device, and source context. This tour uses a recorded sample, not live visitor data.", features: ["Live click stream", "Country & device context", "Current top links"], pro: false },
  { id: "log", label: "Click log", icon: IconClipboardList, title: "Go beyond the aggregate.", description: "Inspect individual events, filter by device or search for a city, then export the matching rows for deeper analysis.", features: ["Event-level metadata", "Search & device filters", "CSV export"], pro: false },
] as const;

function breakdown(labels: string[], weights: number[], total: number) {
  const values = allocate(total, weights);
  return labels.map((label, i) => ({ label, value: values[i] }));
}

/** Uses the same chart components as /analytics, with isolated fictional fixtures. */
export function AnalyticsWorkspacePreview({ compact = false }: { compact?: boolean }) {
  const id = useId();
  const [tab, setTab] = useState<string>("traffic");
  const [showBots, setShowBots] = useState(false);
  const [country, setCountry] = useState("US");
  const [eventCount, setEventCount] = useState(3);
  const area = AREAS.find(item => item.id === tab)!;
  const selectedCountry = SAMPLE_COUNTRIES.find(item => item.code === country)!;
  const countryCounts = allocate(SAMPLE_TOTAL, SAMPLE_COUNTRIES.map(item => item.weight));
  const hourlyValues = allocate(SAMPLE_TOTAL, Array.from({ length: 168 }, (_, i) => {
    const hour = i % 24;
    return (hour >= 9 && hour <= 18 ? 8 + (hour % 4) : 2) * (Math.floor(i / 24) < 5 ? 1.4 : 0.7);
  }));
  const hourly = Array.from({ length: 7 }, (_, day) => hourlyValues.slice(day * 24, day * 24 + 24));
  const traffic = (
    <>
      <ChartCard title="Click volume" subtitle="Total vs unique · Aug 01–30, 2026"
        action={<button type="button" aria-pressed={showBots} onClick={() => setShowBots(!showBots)} className={`rounded-md border border-[var(--border-default)] px-3 py-2 text-xs ${FOCUS}`}>{showBots ? "Hide bots" : "Show bots"}</button>}>
        <ClickVolumeChart data={SAMPLE_DAYS} range="sample" showUnique showBots={showBots} height={compact ? 180 : 235} />
        <div className="mt-3 flex flex-wrap gap-x-5 gap-y-2 text-[12px] text-[var(--text-200)]"><span>━ Total clicks</span><span>┄ Unique visitors</span>{showBots && <span>Bots: {fmt(SAMPLE_BOTS)}</span>}</div>
      </ChartCard>
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-4 py-3 text-xs"><span className="flex items-center gap-2 font-medium"><IconShieldCheck size={16} aria-hidden="true" />Traffic quality</span><span>{fmt(SAMPLE_TOTAL - SAMPLE_BOTS)} human clicks</span><span className="text-[var(--text-300)]">{fmt(SAMPLE_BOTS)} detected bots · {(SAMPLE_BOTS / SAMPLE_TOTAL * 100).toFixed(1)}%</span></div>
    </>
  );
  if (compact) return <div className="space-y-4"><div className="grid grid-cols-2 gap-3">{[["Total clicks", fmt(SAMPLE_TOTAL)], ["Unique visitors", fmt(SAMPLE_VISITORS)]].map(([label, value]) => <div key={label} className="min-w-0 rounded-lg border border-[var(--border-subtle)] p-3"><p className="text-[12px] text-[var(--text-300)]">{label}</p><p className="mt-2 text-2xl font-semibold tabular-nums">{value}</p></div>)}</div>{traffic}<Link href="#analytics" className={`inline-flex min-h-11 items-center gap-2 text-xs font-semibold ${FOCUS}`}>Explore all seven analytics views <IconArrowRight size={14} aria-hidden="true" /></Link></div>;

  return (
    <div className="min-w-0 overflow-hidden rounded-2xl border border-[var(--border-default)] bg-[var(--bg-base)] shadow-[0_24px_70px_-45px_rgba(0,0,0,0.25)]">
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-4 py-4 sm:px-6"><div><p className="text-sm font-semibold">Analytics <span className="ml-2 text-xs font-normal text-[var(--text-300)]">/ Northlight</span></p><p className="mt-1 text-[12px] text-[var(--text-300)]">Explore the workspace. No account required.</p></div><div className="flex flex-wrap gap-2 text-[11px]"><span className="rounded-md border border-[var(--border-default)] px-2.5 py-1.5">Aug 01–30, 2026</span><span className="rounded-md bg-[var(--brand)] px-2.5 py-1.5 text-[var(--brand-ink)]">Sample workspace</span></div></div>
      <div className="p-3 sm:p-6">
        <div className="mb-5 grid grid-cols-2 gap-2 lg:grid-cols-4 sm:gap-3">{[["Total clicks", fmt(SAMPLE_TOTAL), "Across 3 active links"], ["Unique visitors", fmt(SAMPLE_VISITORS), "Distinct visitors in this period"], ["Human clicks", fmt(SAMPLE_TOTAL - SAMPLE_BOTS), `After ${fmt(SAMPLE_BOTS)} detected bots`], ["Active links", "3", "Summer · Launch · Weekly"]].map(([label, value, detail]) => <div key={label} className="min-w-0 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-elevated)] p-3 sm:p-4"><p className="text-[12px] text-[var(--text-300)]">{label}</p><p className="mt-2 text-2xl font-semibold tracking-tight tabular-nums sm:text-3xl">{value}</p><p className="mt-2 text-[11px] leading-relaxed text-[var(--text-300)]">{detail}</p></div>)}</div>
        <Tabs value={tab} onValueChange={setTab}>
          <div className="min-w-0 overflow-x-auto border-b border-[var(--border-subtle)] pb-1">
            <TabsList aria-label="Analytics areas" className="h-auto w-max justify-start gap-1 rounded-none bg-transparent p-0">{AREAS.map(({ id: key, label, icon: Icon }) => <TabsTrigger key={key} value={key} className={`min-h-11 gap-1.5 rounded-md px-3 text-xs data-[state=active]:bg-[var(--brand)] data-[state=active]:text-[var(--brand-ink)] ${FOCUS}`}><Icon size={14} aria-hidden="true" />{label}</TabsTrigger>)}</TabsList>
          </div>
          <div className="mt-5 grid min-w-0 grid-cols-1 gap-5 lg:grid-cols-[minmax(0,1fr)_230px] lg:gap-6">
            <div className="min-w-0 [&_[role=tabpanel]]:mt-0">
              <TabsContent value="traffic" className="space-y-4">{traffic}<ChartCard title="When do your links get clicked?" subtitle="Hourly traffic pattern · UTC"><div className="overflow-x-auto"><div className="min-w-[450px]"><HourlyHeatmap data={hourly} /></div></div></ChartCard></TabsContent>
              <TabsContent value="geo" className="space-y-4">
                <ChartCard title="Global reach" subtitle="Click a highlighted country or use the selector below">
                  <GeoMap height={280} data={SAMPLE_COUNTRIES.map((item, i) => ({ code: item.code, name: item.name, clicks: countryCounts[i], percentage: countryCounts[i] / SAMPLE_TOTAL * 100 }))} onCountryClick={item => { if (SAMPLE_COUNTRIES.some(sample => sample.code === item.code)) setCountry(item.code); }} />
                </ChartCard>
                <ChartCard title="Top countries" subtitle="Click distribution across five sample countries"><BreakdownList items={SAMPLE_COUNTRIES.map((item, i) => ({ label: item.name, value: countryCounts[i], icon: <CountryFlag code={item.code} name={item.name} size="sm" /> }))} /></ChartCard>
                <ChartCard title="City-level breakdown" subtitle="Drill into a country · Pro">
                  <label htmlFor={`${id}-country`} className="mb-2 block text-xs text-[var(--text-200)]">Select a sample country</label>
                  <select id={`${id}-country`} value={country} onChange={event => setCountry(event.target.value)} className={`mb-4 min-h-11 w-full rounded-md border border-[var(--border-default)] bg-[var(--bg-base)] px-3 text-xs ${FOCUS}`}>{SAMPLE_COUNTRIES.map(item => <option key={item.code} value={item.code}>{item.name}</option>)}</select>
                  <BreakdownList items={breakdown([...selectedCountry.cities, "Other cities"], [40, 27, 18, 15], countryCounts[SAMPLE_COUNTRIES.indexOf(selectedCountry)])} />
                </ChartCard>
              </TabsContent>
              <TabsContent value="devices" className="space-y-4"><div className="grid min-w-0 grid-cols-1 gap-4 sm:grid-cols-2">{[{title:"Device type", labels:["Mobile", "Desktop", "Tablet"], weights:[58, 36, 6]}, {title:"Browser", labels:["Chrome", "Safari", "Firefox", "Edge"], weights:[49, 32, 11, 8]}].map(item => <ChartCard key={item.title} title={item.title}><DonutStat data={breakdown(item.labels, item.weights, SAMPLE_TOTAL).map(row => ({ name: row.label, value: row.value }))} centerLabel="Clicks" size={145} /></ChartCard>)}</div><ChartCard title="Operating system"><BreakdownList items={breakdown(["iOS / iPadOS", "Android", "Windows", "macOS", "Linux"], [34, 30, 21, 12, 3], SAMPLE_TOTAL)} /></ChartCard><ChartCard title="Languages"><BreakdownList items={breakdown(["English", "German", "Hindi", "Other"], [65, 16, 10, 9], SAMPLE_TOTAL)} /></ChartCard></TabsContent>
              <TabsContent value="referrers" className="space-y-4"><ChartCard title="All sources" subtitle="Referrers recorded in the sample period"><BreakdownList items={breakdown(["Instagram", "Google", "Direct / unknown", "LinkedIn", "Bing"], [36, 25, 23, 12, 4], SAMPLE_TOTAL)} /></ChartCard><div className="grid grid-cols-1 gap-4 sm:grid-cols-2"><ChartCard title="UTM sources" subtitle="Tagged clicks only"><BreakdownList items={breakdown(["newsletter", "instagram", "launch"], [50, 30, 20], 10000)} /></ChartCard><ChartCard title="UTM mediums" subtitle="Same 10,000 tagged clicks"><BreakdownList items={breakdown(["email", "social", "cpc"], [50, 30, 20], 10000)} /></ChartCard></div><p className="text-xs leading-relaxed text-[var(--text-300)]">Direct traffic has no recorded referrer. Dark-social analysis provides estimates, not proof of a specific private app.</p></TabsContent>
              <TabsContent value="insights" className="space-y-4"><ForecastCard data={SAMPLE_FORECAST} history={SAMPLE_DAYS.map(day => day.clicks)} height={230} /><ChartCard title="Alerts & smart insights" subtitle="Illustrative findings · Smart insights is in Beta"><div className="space-y-4">{[["Traffic spike", "Investigate a rise in clicks against the recent baseline."], ["Bot surge", "Separate automated activity before judging campaign quality."], ["Link decay", "Watch for slowing traffic and links that may need attention."]].map(([title, text]) => <div key={title} className="flex items-start gap-3 border-b border-[var(--border-subtle)] pb-4 last:border-0 last:pb-0"><IconActivity size={16} className="mt-0.5 shrink-0 text-[var(--text-300)]" aria-hidden="true" /><div><p className="text-xs font-semibold">{title}</p><p className="mt-1 text-xs leading-relaxed text-[var(--text-200)]">{text}</p></div></div>)}</div></ChartCard><p className="text-xs leading-relaxed text-[var(--text-300)]">Forecasts and dark-social classifications are estimates based on available history. Sample values here are illustrative, not predictions for your business.</p></TabsContent>
              <TabsContent value="live" className="space-y-4"><ChartCard title="Live click stream" subtitle="Recorded sample · no live connection"><ol className="divide-y divide-[var(--border-subtle)]">{SAMPLE_EVENTS.slice(0, eventCount).map(event => <li key={event.time} className="flex min-w-0 flex-wrap items-center gap-3 py-4"><CountryFlag code={event.country} name={event.country} size="sm" /><div className="min-w-0 flex-1"><p className="text-xs font-semibold">{event.city} <span className="font-normal text-[var(--text-300)]">· {event.device}</span></p><p className="mt-1 font-mono text-[12px] text-[var(--text-200)]">/{event.url}</p></div><time className="font-mono text-[11px] text-[var(--text-300)]" dateTime={event.time}>{event.time.slice(11, 19)} UTC</time></li>)}</ol><button type="button" onClick={() => setEventCount(eventCount === SAMPLE_EVENTS.length ? 3 : eventCount + 1)} className={`mt-3 min-h-11 rounded-md border border-[var(--border-default)] px-4 text-xs font-semibold ${FOCUS}`}>{eventCount === SAMPLE_EVENTS.length ? "Reset sample stream" : "Show another sample event"}</button><p role="status" className="mt-3 text-[12px] text-[var(--text-300)]">{eventCount} of {SAMPLE_EVENTS.length} recorded sample events</p></ChartCard><ChartCard title="Top links in this sample"><BreakdownList items={[{ label: "/summer", value: 12840 }, { label: "/launch", value: 8216 }, { label: "/weekly", value: 4092 }]} /></ChartCard></TabsContent>
              <TabsContent value="log"><ChartCard title="Click log" subtitle="Search, filter, or export these fictional sample events"><div className="overflow-x-auto pb-2"><div className="md:min-w-[620px]"><RawClickLog events={SAMPLE_EVENTS} pageSize={6} /></div></div></ChartCard></TabsContent>
            </div>
            <aside className="min-w-0 border-t border-[var(--border-subtle)] pt-5 lg:border-l lg:border-t-0 lg:pl-6 lg:pt-1" aria-label="About this analytics view">
              <span className="text-[11px] font-semibold uppercase tracking-[0.14em] text-[var(--text-300)]">{area.pro ? "Advanced analytics · Pro" : "Inside your analytics"}</span><h3 className="mt-3 text-xl font-semibold leading-snug tracking-tight">{area.title}</h3><p className="mt-3 text-[15px] leading-relaxed text-[var(--text-200)]">{area.description}</p><ul className="mt-5 space-y-3">{area.features.map(feature => <li key={feature} className="flex items-start gap-2 text-sm leading-relaxed"><IconCheck size={15} className="mt-0.5 shrink-0 text-[var(--text-300)]" aria-hidden="true" />{feature}</li>)}</ul><Link href="/features#analytics" className={`mt-7 inline-flex min-h-11 items-center gap-2 text-sm font-semibold ${FOCUS}`}>Analytics features <IconArrowRight size={14} aria-hidden="true" /></Link>
            </aside>
          </div>
        </Tabs>
      </div>
      <p className="border-t border-[var(--border-subtle)] px-4 py-3 text-[13px] leading-relaxed text-[var(--text-300)] sm:px-6">Interactive tour using fictional sample data and dashboard chart components. Not a live account. Free shows the top five rows of each basic breakdown; full depth, cities, languages, social, search and UTM breakdowns, and insights require Pro.</p>
    </div>
  );
}

export function AnalyticsShowcase() {
  return <section id="analytics" aria-labelledby="analytics-heading" className="scroll-mt-24 border-y border-[var(--border-subtle)] bg-[var(--bg-overlay)]"><div className="mx-auto max-w-6xl px-5 py-16 sm:px-6 sm:py-24"><div className="mb-9 grid grid-cols-1 items-end gap-5 lg:grid-cols-[minmax(0,1.2fr)_minmax(0,0.8fr)]"><div><p className="text-[11px] font-semibold uppercase tracking-[0.18em] text-[var(--text-300)]">Built to answer the next question</p><h2 id="analytics-heading" className="mt-4 text-[34px] font-semibold leading-[1.12] tracking-[-0.04em] sm:text-[46px]">Not just how many clicks.<br /><span className="text-[var(--text-300)]">The whole picture.</span></h2></div><p className="max-w-md text-base leading-relaxed text-[var(--text-200)]">Audience, acquisition, devices and live clicks. Explore seven connected views, from a campaign overview down to a single click.</p></div><AnalyticsWorkspacePreview /></div></section>;
}
