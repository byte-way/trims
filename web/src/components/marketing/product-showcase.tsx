"use client";

import { useState, type KeyboardEvent } from "react";
import dynamic from "next/dynamic";
import Link from "next/link";
import {
  IconArrowUpRight, IconChartHistogram, IconChevronDown, IconCircleCheck,
  IconFolder, IconLink, IconQrcode, IconShieldCheck, IconWorld,
} from "@tabler/icons-react";
import { LogoMark } from "@/components/brand/logo";
import { DemoQR } from "./qr-demo";
import { QR_DEMOS } from "./qr-demos";

const AnalyticsWorkspacePreview = dynamic(() => import("./analytics-showcase").then(module => module.AnalyticsWorkspacePreview));

// Live features only. A Conversions view stood here, selling conversion reporting
// that does not exist yet; it comes back when the feature ships.
const VIEWS = [
  { id: "links", label: "Branded links", icon: IconLink, title: "A little link. A lot of control.", description: "Your domain, your destinations, your campaigns. All in one place.", href: "/features#links" },
  { id: "analytics", label: "Analytics", icon: IconChartHistogram, title: "Less guessing. More understanding.", description: "See the people, places, and channels behind every click.", href: "/features#analytics" },
  { id: "qr", label: "QR codes", icon: IconQrcode, title: "Offline meets measurable.", description: "Put your brand on every scan. Update destinations without reprinting.", href: "/features#qr" },
] as const;
type View = typeof VIEWS[number]["id"];
const FOCUS = "focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-[var(--brand)]";
const LINK_ROWS = [
  { name: "Summer collection", code: "summer", destination: "northlight.example/collections/summer", tag: "Social", clicks: "12,840", icon: IconWorld },
  { name: "Product launch", code: "launch", destination: "northlight.example/launch", tag: "Campaign", clicks: "8,216", icon: IconLink },
  { name: "The weekly edit", code: "weekly", destination: "northlight.example/newsletter", tag: "Email", clicks: "4,092", icon: IconFolder },
];

function LinksPreview() {
  const [search, setSearch] = useState("");
  const [status, setStatus] = useState("All");
  const rows = LINK_ROWS.filter(row => (status === "All" || status === "Active") && `${row.name} ${row.code} ${row.destination} ${row.tag}`.toLowerCase().includes(search.toLowerCase()));
  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3"><span className="text-[13px] text-[var(--text-300)]">3 links · Northlight workspace</span><Link href="/signup" className={`rounded-md bg-[var(--brand)] px-3 py-2 text-sm font-semibold text-[var(--brand-ink)] ${FOCUS}`}>Create your own link</Link></div>
      <input type="search" aria-label="Search sample links" placeholder="Search links, destinations, or tags…" value={search} onChange={event => setSearch(event.target.value)} className={`min-h-11 w-full min-w-0 rounded-lg border border-[var(--border-default)] bg-[var(--bg-base)] px-3 text-sm ${FOCUS}`} />
      <div role="group" aria-label="Sample link status" className="flex flex-wrap gap-1 border-b border-[var(--border-subtle)] pb-2">
        {["All", "Active", "Archived", "Expired"].map(item => <button key={item} type="button" aria-pressed={status === item} onClick={() => setStatus(item)} className={`min-h-10 rounded-md px-3 text-[13px] ${FOCUS} ${status === item ? "bg-[var(--bg-overlay)] font-semibold" : "text-[var(--text-300)]"}`}>{item}</button>)}
      </div>
      <div className="overflow-hidden rounded-xl border border-[var(--border-subtle)]">
        <div className="flex items-center justify-between border-b border-[var(--border-subtle)] bg-[var(--bg-base)] px-4 py-3 text-[12px] text-[var(--text-300)] sm:px-5"><span>LINK / DESTINATION</span><span>CLICKS</span></div>
        {rows.map(({name,code,destination,tag,clicks,icon:Icon}) => <div key={code} className="flex min-w-0 items-center gap-3 border-b border-[var(--border-subtle)] px-4 py-4 last:border-0 sm:gap-4 sm:px-5">
          <span className="hidden h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-base)] sm:flex"><Icon className="h-4 w-4" aria-hidden="true" /></span>
          <div className="min-w-0 flex-1"><p className="truncate text-[13px] font-semibold sm:text-sm" title={name}>go.northlight.example/{code}</p><p className="mt-1 truncate text-[12px] text-[var(--text-300)] sm:text-[13px]" title={destination}>{destination}</p><p className="mt-2 text-[12px] text-[var(--text-300)]">Active · Created Aug 01, 2026</p></div>
          <span className="hidden rounded-md border border-[var(--border-subtle)] px-2 py-1 text-[12px] text-[var(--text-200)] md:block">{tag}</span>
          <span className="ml-1 shrink-0 font-mono text-[13px] sm:ml-5">{clicks}</span>
        </div>)}
        {rows.length === 0 && <p role="status" className="px-4 py-8 text-center text-sm text-[var(--text-300)]">No sample links match this filter.</p>}
      </div>
      <div className="flex items-center gap-2 text-[13px] text-[var(--text-300)]"><IconShieldCheck className="h-4 w-4 shrink-0" aria-hidden="true" /> Branded domains. Secure connections. One organized workspace.</div>
    </div>
  );
}

/**
 * Real styled codes, drawn with the same library as the product, instead of a plain
 * black one. Each sample's colours are checked for contrast at build time
 * (qr-demos.ts, scripts/check-qr-plate-contrast.mjs).
 */
function QRPreview() {
  const [pick, setPick] = useState(0);
  const demo = QR_DEMOS[pick] ?? QR_DEMOS[0];
  return (
    <div className="grid min-w-0 grid-cols-1 items-center gap-6 sm:grid-cols-2 sm:gap-8">
      <div className="flex min-h-56 flex-col items-center justify-center rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-base)] p-5 sm:min-h-80">
        <div className="rounded-2xl border border-black/10 p-4 shadow-sm" style={{ backgroundColor: demo.background }}>
          <DemoQR design={demo} size={168} label={`Sample ${demo.name.toLowerCase()} QR code linking to trims.app`} />
        </div>
        <span className="mt-4 text-[13px] text-[var(--text-300)]">Scan to visit trims.app</span>
      </div>
      <div className="min-w-0 space-y-5">
        <div><p className="text-[12px] uppercase tracking-wider text-[var(--text-300)]">Campaign</p><p className="mt-2 text-lg font-semibold">From print to possibility.</p><p className="mt-2 text-[15px] leading-relaxed text-[var(--text-200)]">Packaging, posters, or your next event. Give every touchpoint a measurable destination.</p></div>
        <fieldset>
          <legend className="mb-2 text-sm text-[var(--text-200)]">Try a style</legend>
          <div className="flex flex-wrap gap-2">
            {QR_DEMOS.map((item, index) => (
              <button key={item.name} type="button" aria-label={`${item.name} style`} aria-pressed={pick === index} onClick={() => setPick(index)}
                className={`flex flex-col items-center gap-1.5 rounded-lg border p-1.5 transition-colors ${FOCUS} ${pick === index ? "border-[var(--brand)] bg-[var(--bg-overlay)]" : "border-[var(--border-subtle)] hover:border-[var(--border-default)]"}`}>
                <DemoQR design={item} size={46} />
                <span className="text-[12px] text-[var(--text-200)]">{item.name}</span>
              </button>
            ))}
          </div>
        </fieldset>
        <div className="space-y-2 text-sm text-[var(--text-200)]">{["42 ready-made styles", "Your logo, colors and shapes", "Editable destinations", "Scan analytics"].map(text=><p key={text} className="flex items-center gap-2"><IconCircleCheck className="h-4 w-4 shrink-0" aria-hidden="true" />{text}</p>)}</div>
      </div>
    </div>
  );
}

export function ProductShowcase() {
  const [view,setView] = useState<View>("links");
  const selected=VIEWS.find(item=>item.id===view)!;
  const keyboard = (event: KeyboardEvent<HTMLButtonElement>, index: number) => {
    let next=index;
    if(event.key==="ArrowRight") next=(index+1)%VIEWS.length;
    else if(event.key==="ArrowLeft") next=(index+VIEWS.length-1)%VIEWS.length;
    else if(event.key==="Home") next=0;
    else if(event.key==="End") next=VIEWS.length-1;
    else return;
    event.preventDefault(); setView(VIEWS[next].id);
    event.currentTarget.parentElement?.querySelectorAll<HTMLButtonElement>('[role="tab"]')[next]?.focus();
  };
  return (
    <section id="exhibit" aria-label="Explore the TRIMS workspace" className="mx-auto mt-12 max-w-6xl scroll-mt-24 sm:mt-16">
      <div role="tablist" aria-label="Product preview" className="mx-auto mb-5 grid max-w-xl grid-cols-3 gap-1 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-overlay)] p-1">
        {VIEWS.map(({id,label,icon:Icon},index)=><button type="button" key={id} id={`preview-tab-${id}`} role="tab" aria-selected={view===id} aria-controls={`preview-panel-${id}`} tabIndex={view===id?0:-1} onClick={()=>setView(id)} onKeyDown={event=>keyboard(event,index)} className={`flex min-h-11 items-center justify-center gap-2 rounded-lg px-2 py-2.5 text-[13px] font-medium transition-colors sm:text-sm ${FOCUS} ${view===id ? "bg-[var(--bg-elevated)] text-[var(--text-100)] shadow-sm" : "text-[var(--text-300)] hover:text-[var(--text-100)]"}`}><Icon className="h-4 w-4 shrink-0" stroke={1.7} aria-hidden="true" />{label}</button>)}
      </div>
      <div className="overflow-hidden rounded-2xl border border-[var(--border-default)] bg-[var(--bg-elevated)] p-1.5 shadow-[0_24px_80px_-32px_rgba(0,0,0,0.2)] sm:rounded-[20px] sm:p-2">
        <div className="flex items-center justify-between gap-3 rounded-t-xl border-b border-[var(--border-subtle)] bg-[var(--bg-base)] px-4 py-3 sm:px-5">
          <div className="flex items-center gap-2 text-[13px] font-semibold"><LogoMark size={18} decorative /><span>TRIMS <span className="ml-2 hidden font-normal text-[var(--text-300)] sm:inline">/ Northlight workspace</span></span></div>
          <span className="flex items-center gap-1.5 rounded-full border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-2.5 py-1 text-[11px] font-medium uppercase tracking-wide text-[var(--text-300)]"><span className="h-1 w-1 rounded-full bg-current" />Interactive preview</span>
        </div>
        <div className="grid grid-cols-1 lg:grid-cols-[180px_minmax(0,1fr)]">
          <aside aria-label="Preview context" className="hidden flex-col border-r border-[var(--border-subtle)] bg-[var(--bg-base)] p-4 lg:flex">
            <div className="mb-6 flex items-center gap-2 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-2.5 py-2.5"><span className="flex h-6 w-6 items-center justify-center rounded-md bg-[var(--brand)] text-[11px] font-semibold text-[var(--brand-ink)]">N</span><span className="text-[13px] font-medium">Northlight</span><IconChevronDown className="ml-auto h-3 w-3" aria-hidden="true" /></div>
            <p className="mb-3 px-2 text-[11px] uppercase tracking-widest text-[var(--text-300)]">Workspace</p>
            {VIEWS.map(({id,label,icon:Icon})=><div key={id} className={`mb-1 flex items-center gap-2.5 rounded-lg px-2.5 py-2.5 text-[13px] ${view===id ? "bg-[var(--bg-overlay)] font-semibold" : "text-[var(--text-300)]"}`}><Icon className="h-3.5 w-3.5" aria-hidden="true" />{label}</div>)}
            <div className="mt-auto border-t border-[var(--border-subtle)] pt-4 text-[12px] leading-relaxed text-[var(--text-300)]"><IconShieldCheck className="mb-2 h-4 w-4" aria-hidden="true" />Your links. Your data.<br />Your workspace.</div>
          </aside>
          <div role="tabpanel" id={`preview-panel-${view}`} aria-labelledby={`preview-tab-${view}`} tabIndex={0} className={`min-w-0 p-3 sm:p-6 lg:min-h-[465px] lg:px-8 ${FOCUS}`}>
            <div className="mb-5 flex items-center justify-between gap-3"><div><h3 className="text-base font-semibold capitalize sm:text-lg">{view==="qr" ? "QR codes" : view==="links" ? "Your links" : view}</h3><p className="mt-1 text-[12px] text-[var(--text-300)] sm:text-[13px]">An overview of your workspace</p></div><span className="shrink-0 rounded-md border border-[var(--border-subtle)] px-2 py-1 font-mono text-[11px] text-[var(--text-300)]">SAMPLE DATA</span></div>
            {view==="links" && <LinksPreview />}{view==="analytics" && <AnalyticsWorkspacePreview compact />}{view==="qr" && <QRPreview />}
          </div>
        </div>
      </div>
      <div className="mt-5 flex flex-col items-center justify-between gap-3 text-center sm:flex-row sm:text-left"><div><p className="text-base font-semibold">{selected.title}</p><p className="mt-1 max-w-xl text-[15px] leading-relaxed text-[var(--text-300)]">{selected.description}</p></div><Link href={selected.href} className={`inline-flex shrink-0 items-center gap-1.5 rounded text-sm font-semibold hover:underline ${FOCUS}`}>Explore {view==="qr"?"QR codes":view}<IconArrowUpRight className="h-4 w-4" aria-hidden="true" /></Link></div>
    </section>
  );
}
