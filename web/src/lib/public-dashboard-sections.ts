export const PUBLIC_DASHBOARD_SECTIONS = [
  { key: "overview", label: "Overview KPIs", group: "Core" },
  { key: "traffic", label: "Click volume", group: "Core" },
  { key: "quality", label: "Human & bot quality", group: "Core" },
  { key: "hourly", label: "Hourly heatmap", group: "Core" },
  { key: "top_links", label: "Top links", group: "Core" },
  { key: "geo", label: "Countries map", group: "Audience" },
  { key: "cities", label: "Cities", group: "Audience" },
  { key: "devices", label: "Devices", group: "Audience" },
  { key: "browsers", label: "Browsers", group: "Audience" },
  { key: "os", label: "Operating systems", group: "Audience" },
  { key: "languages", label: "Languages", group: "Audience" },
  { key: "referrers", label: "All referrers", group: "Attribution" },
  { key: "social", label: "Social traffic", group: "Attribution" },
  { key: "search", label: "Search traffic", group: "Attribution" },
  { key: "utm", label: "UTM attribution", group: "Attribution" },
  { key: "conversions", label: "Leads, sales & revenue", group: "Conversions" },
  { key: "funnel", label: "Conversion funnel", group: "Conversions" },
  { key: "retention", label: "Retention curves", group: "Conversions" },
  { key: "cohorts", label: "Cohort retention", group: "Conversions" },
  { key: "dark_social", label: "Dark social", group: "Intelligence" },
  { key: "performance", label: "Performance score", group: "Intelligence" },
  { key: "forecast", label: "Click forecast", group: "Intelligence" },
  { key: "smart_insights", label: "Smart insights", group: "Intelligence" },
  { key: "live", label: "Recent click stream", group: "Events" },
  { key: "click_log", label: "Click log", group: "Events" },
] as const;

export type PublicDashboardSectionKey = typeof PUBLIC_DASHBOARD_SECTIONS[number]["key"];

export function defaultPublicDashboardSections(): Record<PublicDashboardSectionKey, boolean> {
  return Object.fromEntries(PUBLIC_DASHBOARD_SECTIONS.map(({ key }) => [key, true])) as Record<PublicDashboardSectionKey, boolean>;
}

export function mergePublicDashboardSections(value?: Record<string, boolean>): Record<PublicDashboardSectionKey, boolean> {
  const defaults = defaultPublicDashboardSections();
  for (const key of Object.keys(defaults) as PublicDashboardSectionKey[]) {
    if (value && key in value) defaults[key] = value[key] !== false;
  }
  return defaults;
}
