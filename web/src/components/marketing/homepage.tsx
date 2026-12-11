"use client";

import dynamic from "next/dynamic";
import Link from "next/link";
import {
  IconArrowRight, IconArrowUpRight, IconChartHistogram, IconLink, IconPlus,
  IconQrcode, IconWorld,
} from "@tabler/icons-react";
import { MarketingHeader, MarketingFooter } from "./marketing-chrome";
import { HeroShortener } from "./hero-shortener";
import { ProductShowcase } from "./product-showcase";
import { HomepagePricing } from "./homepage-pricing";
import { C, grotesk } from "./palette";
import styles from "./homepage.module.css";

const AnalyticsShowcase = dynamic(() => import("./analytics-showcase").then(module => module.AnalyticsShowcase));

// Seven sections: hero, facts, product, analytics, pricing, questions, sign-up.
// There were thirteen. The ones removed repeated the product tour (an overview grid,
// use cases), sold Pro extras the pricing cards already list (automation, the API),
// or sold conversion and revenue reporting, which is not live: the homepage shows
// only what works today.
const FOCUS = "focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-[var(--brand)]";
const EYEBROW = "text-xs font-semibold uppercase tracking-[0.16em] text-[var(--text-300)]";
const HEADING = "text-[36px] font-semibold leading-[1.12] tracking-[-0.045em] sm:text-[50px]";
const NAV = [{id:"exhibit",label:"Product"},{id:"analytics",label:"Analytics"},{id:"pricing",label:"Pricing"},{id:"faq",label:"FAQ"}];
const FACTS = [{icon:IconLink,value:"Unlimited",label:"links on your free account"},{icon:IconWorld,value:"Your domain",label:"one custom domain included"},{icon:IconChartHistogram,value:"30 days",label:"of free analytics history"},{icon:IconQrcode,value:"Branded QR",label:"connect online and offline"}];
const FAQS = [
  {q:"Is TRIMS more than a URL shortener?",a:"Yes. The quick tool lets you shorten a link without an account. Your free workspace adds branded links, a custom domain, QR codes, and click analytics. Pro brings advanced analytics, team workspaces, and automation."},
  {q:"What can I do on the free plan?",a:"Create unlimited short links, track clicks, connect one custom domain with SSL, design branded QR codes, and organize links with tags, folders, and UTMs. Your analytics history covers the last 30 days. Creation rate limits apply to prevent abuse; total saved links and tracked clicks are not capped."},
  {q:"Can I use my own domain?",a:"Yes. One custom domain is included on Free, and Pro includes five. Connect your domain through the dashboard, follow the DNS setup instructions, and create branded short links with automatic SSL."},
  {q:"What analytics do I get?",a:"Clicks and QR scans, with countries, devices, browsers, referrers and a searchable click log. Free keeps 30 days of history. Pro adds city, language and UTM breakdowns, forecasts and insights, and two years of history."},
  {q:"Can I manage links with my team?",a:"Pro includes three workspaces and five team members, with roles and permissions. Keep client work separate, share reporting, and collaborate without sharing your login."},
  {q:"Do I need a credit card to get started?",a:"No. You can create a free account without a credit card. Upgrade to Pro only when you need its advanced features. See the pricing page for billing details and the refund policy for paid plans."},
];

function FAQSection() {
  return (
    <section id="faq" aria-labelledby="faq-heading" className="mx-auto grid max-w-6xl scroll-mt-24 grid-cols-1 gap-8 border-t border-[var(--border-subtle)] px-5 py-16 sm:px-6 sm:py-24 lg:grid-cols-[minmax(0,0.7fr)_minmax(0,1fr)] lg:gap-20">
      <div><p className={EYEBROW}>A few things to know</p><h2 id="faq-heading" className={`${HEADING} mt-4`}>Good questions.<br /><span className="text-[var(--text-300)]">Clear answers.</span></h2><p className="mt-5 text-base text-[var(--text-200)]">Need a hand with something else?</p><Link href="/contact" className={`mt-3 inline-flex items-center gap-1.5 rounded text-base font-semibold hover:underline ${FOCUS}`}>Talk to us <IconArrowUpRight className="h-4 w-4" aria-hidden="true" /></Link></div>
      <div className="min-w-0">{FAQS.map(({q,a})=><details key={q} className="group border-b border-[var(--border-subtle)] first:border-t"><summary className={`flex min-h-16 cursor-pointer list-none items-center justify-between gap-5 py-5 text-[15px] font-semibold [&::-webkit-details-marker]:hidden sm:text-base ${FOCUS}`}>{q}<IconPlus className="h-4 w-4 shrink-0 text-[var(--text-300)] transition-transform group-open:rotate-45 motion-reduce:transition-none" aria-hidden="true" /></summary><p className="pb-5 pr-5 text-[15px] leading-relaxed text-[var(--text-200)]">{a}</p></details>)}</div>
    </section>
  );
}

export default function HomePage() {
  return (
    <div className={`${styles.page} min-h-screen selection:bg-[var(--brand)] selection:text-[var(--brand-ink)]`} style={{ background: C.paper, color: C.ink, ...grotesk }}>
      <a href="#main-content" className="sr-only z-[100] rounded-lg bg-[var(--brand)] p-3 text-sm text-[var(--brand-ink)] focus:fixed focus:left-4 focus:top-4 focus:not-sr-only">Skip to content</a>
      <MarketingHeader anchors={NAV} />
      <main id="main-content">
        <div className={styles.masthead}>
          <section aria-labelledby="hero-heading" className={styles.hero}>
            {/* The eyebrow names the product category, so the top of the page says what TRIMS is.
                Kept short: in small uppercase a longer line comes close to wrapping inside the 320px
                a 360px phone leaves for it. */}
            <p className={styles.eyebrow}><span aria-hidden="true" />Short links, QR codes and analytics</p>
            <h1 id="hero-heading" className={styles.heroHeading}>Small links. <span>Bigger impact.</span></h1>
            <p className={styles.heroDescription}>Short links on your own domain, QR codes you can repoint after printing, and analytics for every click.<br className="hidden sm:block" /> One workspace, free to start.</p>
            <div className={styles.quickTool}>
              <section id="quick-shortener" aria-labelledby="quick-shortener-heading" className={styles.toolCard}>
                <h2 id="quick-shortener-heading" className="sr-only">Shorten a link</h2>
                <HeroShortener />
              </section>
            </div>
            {/* Sign-up is a real button, because it is the page's main action. */}
            <div className={styles.heroActions}>
              <Link href="/signup" className={`${styles.heroButton} ${FOCUS}`}>Create a free workspace <IconArrowUpRight className="h-4 w-4" aria-hidden="true" /></Link>
              <Link href="#exhibit" className={`${styles.textLink} ${FOCUS}`}>Explore the product <IconArrowRight className="h-4 w-4" aria-hidden="true" /></Link>
            </div>
          </section>
        </div>

        <section aria-label="Included in your free workspace" className={styles.factsSection}>
          <div className={styles.facts}>
            {FACTS.map(({ icon: Icon, value, label }) => <div key={value} className={styles.fact}><Icon className="h-5 w-5 shrink-0" stroke={1.5} aria-hidden="true" /><div><p>{value}</p><span>{label}</span></div></div>)}
          </div>
        </section>

        <div className={styles.workspaceSection}>
          <div className={styles.sectionIntro}>
            <div><p className={styles.eyebrow}>THE BIGGER PICTURE</p><h2>One workspace.<br /><span>Every touchpoint.</span></h2></div>
            <p>From the link you share to the story your data tells. Explore a workspace that keeps it all connected.</p>
          </div>
          <ProductShowcase />
          <p className={styles.previewCaption}><span className={styles.captionLine} />Your links, your QR codes, your next good idea.<span className={styles.captionLine} /></p>
        </div>

        <AnalyticsShowcase />
        <HomepagePricing />
        <FAQSection />
        <section aria-labelledby="closing-heading" className={styles.closing}>
          <div className={styles.closingInner}>
            <p className={styles.closingEyebrow}><IconLink className="h-5 w-5" aria-hidden="true" />A SMALLER LINK. A STRONGER START.</p>
            <h2 id="closing-heading">Make something<br />worth clicking.</h2>
            <p>Your brand. Your links. Everything you need to take the next step.</p>
            <Link href="/signup" className={styles.closingButton}>Create your free workspace <IconArrowUpRight className="h-5 w-5" aria-hidden="true" /></Link>
            <span className={styles.closingNote}>No credit card. No complicated setup.</span>
          </div>
          <span className={styles.closingArrow} aria-hidden="true">↗</span>
        </section>
      </main>
      <MarketingFooter />
    </div>
  );
}
