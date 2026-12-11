import type { ForecastResponse, RecentClickEvent } from "@/lib/api";

// Fictional, deterministic data only. No customer or workspace API is used by the tour.
export const SAMPLE_TOTAL = 25148;
export const SAMPLE_VISITORS = 18362;
export const SAMPLE_BOTS = 1248;

/** Allocate a total across weights without rounding drift in charts/breakdowns. */
export function allocate(total: number, weights: readonly number[]) {
  const sum = weights.reduce((a, b) => a + b, 0);
  let assigned = 0;
  return weights.map((weight, index) => {
    const value = index === weights.length - 1 ? total - assigned : Math.floor(total * weight / sum);
    assigned += value;
    return value;
  });
}

const weights = [48, 52, 57, 51, 65, 44, 38, 62, 70, 68, 76, 81, 52, 47, 78, 84, 92, 89, 101, 66, 60, 92, 108, 98, 116, 122, 79, 72, 119, 126];
const clicks = allocate(SAMPLE_TOTAL, weights);
const bots = allocate(SAMPLE_BOTS, weights);
export const SAMPLE_DAYS = clicks.map((value, index) => ({
  date: `2026-08-${String(index + 1).padStart(2, "0")}`,
  clicks: value,
  // Daily unique counts can include returning visitors on different days.
  unique: Math.round(value * 0.82),
  bots: bots[index],
}));

export const SAMPLE_COUNTRIES = [
  { code: "US", name: "United States", weight: 38, cities: ["New York", "Los Angeles", "Chicago"] },
  { code: "GB", name: "United Kingdom", weight: 19, cities: ["London", "Manchester", "Bristol"] },
  { code: "DE", name: "Germany", weight: 16, cities: ["Berlin", "Munich", "Hamburg"] },
  { code: "IN", name: "India", weight: 15, cities: ["Mumbai", "Bengaluru", "Delhi"] },
  { code: "CA", name: "Canada", weight: 12, cities: ["Toronto", "Vancouver", "Montreal"] },
];
export const SAMPLE_FORECAST: ForecastResponse = {
  forecast: { next_7_days: [1260, 1320, 1380, 1290, 1440, 980, 910], upper: [1480, 1570, 1670, 1610, 1800, 1380, 1350], lower: [1040, 1070, 1090, 970, 1080, 580, 470], confidence: 0.82 },
  trend: { slope: 25.8, intercept: 460, r2: 0.74, growth_rate_pct: 12.4 },
  series_length: 30,
};

export const SAMPLE_EVENTS: RecentClickEvent[] = [
  { time: "2026-08-30T14:32:18Z", url: "summer", country: "US", city: "New York", device: "mobile", browser: "Safari", os: "iOS", referer: "https://instagram.com" },
  { time: "2026-08-30T14:32:12Z", url: "launch", country: "GB", city: "London", device: "desktop", browser: "Chrome", os: "Windows", referer: "https://google.com" },
  { time: "2026-08-30T14:32:05Z", url: "weekly", country: "DE", city: "Berlin", device: "desktop", browser: "Firefox", os: "Linux", referer: "" },
  { time: "2026-08-30T14:31:58Z", url: "summer", country: "IN", city: "Mumbai", device: "mobile", browser: "Chrome", os: "Android", referer: "https://instagram.com" },
  { time: "2026-08-30T14:31:41Z", url: "launch", country: "CA", city: "Toronto", device: "tablet", browser: "Safari", os: "iPadOS", referer: "https://google.com" },
  { time: "2026-08-30T14:31:30Z", url: "weekly", country: "US", city: "Chicago", device: "desktop", browser: "Edge", os: "Windows", referer: "" },
];
