"use client";

import { useState } from "react";
import Link from "next/link";
import { MarketingShell, serif, Kicker } from "@/components/marketing/marketing-chrome";
import { IconClock, IconArrowUpRight } from "@tabler/icons-react";
import { POSTS, AUTHOR, readTime } from "@/lib/blog/posts";

const CATEGORIES = ["All", "Guides", "Product", "Growth", "Engineering"];

// Decorative: the author's name is printed right after it, so a screen reader
// heard "Z Zayd".
function Avatar() {
  return <span aria-hidden="true" className="flex h-6 w-6 items-center justify-center rounded-full bg-[var(--bg-overlay)] text-[11px] font-semibold text-[var(--text-200)]">{AUTHOR.initials}</span>;
}

export default function BlogPage() {
  const [cat, setCat] = useState("All");
  const [featured, ...rest] = POSTS;
  const list = cat === "All" ? rest : POSTS.filter((p) => p.category === cat);

  return (
    <MarketingShell>
      <section className="mx-auto max-w-4xl px-5 sm:px-6 pt-20 pb-8 sm:pt-28">
        <Kicker>Blog</Kicker>
        <h1 className="mt-6" style={{ ...serif, fontWeight: 700, letterSpacing: "-0.025em", lineHeight: 1.05, fontSize: "clamp(36px, 6vw, 58px)" }}>
          Notes on links, data &amp; <span className="text-[var(--brand-soft)]">growth</span>.
        </h1>
        <div role="group" aria-label="Filter posts by category" className="mt-8 flex flex-wrap gap-2">
          {CATEGORIES.map((c) => (
            <button key={c} type="button" aria-pressed={cat === c} onClick={() => setCat(c)} className={`rounded-full px-3.5 py-1.5 text-[13px] font-medium transition-colors ${cat === c ? "bg-[var(--brand)] text-[var(--brand-ink)]" : "text-[var(--text-200)] hover:text-[var(--text-100)]"}`}>{c}</button>
          ))}
        </div>
      </section>

      {/* Featured lead */}
      {cat === "All" && (
        <section className="mx-auto max-w-4xl px-5 sm:px-6">
          <Link href={`/blog/${featured.slug}`} className="group block border-y border-[var(--border-subtle)] py-7">
            <div className="mb-3 text-[12px] font-semibold uppercase tracking-[0.16em] text-[var(--text-300)]">Featured: {featured.category}</div>
            <h2 className="text-[27px] leading-tight text-[var(--text-100)] transition-colors group-hover:text-[var(--text-100)]" style={{ ...serif, fontWeight: 700 }}>{featured.title}</h2>
            <p className="mt-2.5 max-w-2xl text-[15px] leading-relaxed text-[var(--text-200)]">{featured.excerpt}</p>
            <div className="mt-4 flex items-center gap-2.5 text-[12px] text-[var(--text-300)]">
              <Avatar /><span className="text-[var(--text-200)]">{AUTHOR.name}</span><span>·</span><span>{featured.date}</span><span>·</span><span className="inline-flex items-center gap-1"><IconClock className="h-3 w-3" aria-hidden="true" />{readTime(featured)}</span>
            </div>
          </Link>
        </section>
      )}

      {/* List. Post titles are h2, like the featured one: as h3 they sat under the
          featured post in the outline, and under the h1 with nothing between once a
          category filter hid the featured post. */}
      <section className="mx-auto max-w-4xl px-5 sm:px-6 pb-24">
        <div className="divide-y divide-[var(--border-subtle)]">
          {list.map((p) => (
            <Link key={p.slug} href={`/blog/${p.slug}`} className="group flex flex-col gap-2.5 py-6 sm:flex-row sm:gap-8">
              <div className="w-28 shrink-0 pt-0.5">
                <div className="text-[12px] font-semibold uppercase tracking-[0.12em] text-[var(--text-300)]">{p.category}</div>
                <div className="mt-1 text-[12px] text-[var(--text-400)]">{p.date}</div>
              </div>
              <div className="min-w-0 flex-1">
                <h2 className="flex items-start gap-1.5 text-[19px] leading-snug text-[var(--text-100)] transition-colors group-hover:text-[var(--text-100)]" style={{ ...serif, fontWeight: 700 }}>
                  {p.title}<IconArrowUpRight aria-hidden="true" className="mt-1.5 h-4 w-4 shrink-0 text-[var(--text-400)] transition-all group-hover:translate-x-0.5 group-hover:-translate-y-0.5 group-hover:text-[var(--brand-soft)]" />
                </h2>
                <p className="mt-1.5 text-[14px] leading-relaxed text-[var(--text-200)]">{p.excerpt}</p>
                <div className="mt-2.5 flex items-center gap-2 text-[12px] text-[var(--text-300)]"><Avatar /><span className="text-[var(--text-200)]">{AUTHOR.name}</span><span>·</span><span className="inline-flex items-center gap-1"><IconClock className="h-3 w-3" aria-hidden="true" />{readTime(p)}</span></div>
              </div>
            </Link>
          ))}
        </div>
      </section>
    </MarketingShell>
  );
}
