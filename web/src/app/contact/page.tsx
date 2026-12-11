"use client";

import { useEffect, useRef, useState } from "react";
import { MarketingShell, serif, Kicker } from "@/components/marketing/marketing-chrome";
import { IconArrowRight, IconMail, IconHeadset, IconCheck } from "@tabler/icons-react";

const CHANNELS = [
  { icon: IconHeadset, t: "General & support", d: "Questions, account help, sales, or anything else.", a: "info@trims.app" },
  { icon: IconMail, t: "Partnerships & press", d: "Collaborations, media, and brand enquiries.", a: "trims@trims.app" },
];

const TOPICS = ["General question", "Sales & pricing", "Technical support", "Security", "Partnership / press", "Careers"];
const FORMSPREE_ENDPOINT = "https://formspree.io/f/mvzeklba";
const field = "w-full rounded-lg border border-[var(--border-subtle)] bg-transparent px-4 py-2.5 text-[15px] text-[var(--text-100)] placeholder:text-[var(--text-400)] focus:border-[var(--brand)] focus:outline-none";

export default function ContactPage() {
  const [sent, setSent] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const doneHeading = useRef<HTMLHeadingElement>(null);
  const nameInput = useRef<HTMLInputElement>(null);
  const wasSent = useRef(false);
  // The form and the confirmation replace each other, so the focused button is
  // removed both ways and focus fell back to the top of the page. Move it to what
  // took its place instead.
  useEffect(() => {
    if (sent) doneHeading.current?.focus();
    else if (wasSent.current) nameInput.current?.focus();
    wasSent.current = sent;
  }, [sent]);

  const handleSubmit = async (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    setError(null);
    setSubmitting(true);
    try {
      const res = await fetch(FORMSPREE_ENDPOINT, {
        method: "POST",
        headers: { Accept: "application/json" },
        body: new FormData(e.currentTarget),
      });
      if (!res.ok) {
        const data = await res.json().catch(() => null);
        throw new Error(data?.errors?.[0]?.message || "Something went wrong. Please try again.");
      }
      setSent(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Something went wrong. Please try again.");
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <MarketingShell>
      <section className="mx-auto max-w-5xl px-5 sm:px-6 pt-20 pb-10 sm:pt-28">
        <Kicker>Contact</Kicker>
        <h1 className="mt-6" style={{ ...serif, fontWeight: 700, letterSpacing: "-0.025em", lineHeight: 1.05, fontSize: "clamp(36px, 6vw, 58px)" }}>
          Let&apos;s <span className="text-[var(--brand-soft)]">talk</span>.
        </h1>
        <p className="mt-5 max-w-xl text-[16px] leading-[1.7] text-[var(--text-200)]">Pick the fastest route, or send a message below. We reply within one business day.</p>
      </section>

      <section className="mx-auto max-w-5xl px-5 sm:px-6 pb-20">
        <div className="grid gap-12 border-t border-[var(--border-subtle)] pt-10 md:grid-cols-[minmax(0,0.85fr)_minmax(0,1.15fr)] md:gap-16">
          {/* Channels */}
          <div>
            <div className="divide-y divide-[var(--border-subtle)]">
              {CHANNELS.map((c) => {
                const Icon = c.icon;
                return (
                  <a key={c.t} href={`mailto:${c.a}`} className="group flex items-center gap-4 py-4 first:pt-0">
                    <Icon className="h-[18px] w-[18px] shrink-0 text-[var(--text-300)]" stroke={1.6} aria-hidden="true" />
                    <div className="min-w-0 flex-1">
                      <div className="text-[15px] font-medium text-[var(--text-100)]">{c.t}</div>
                      <div className="text-[13px] text-[var(--text-200)]">{c.d}</div>
                    </div>
                    <span className="hidden font-mono text-[12px] text-[var(--text-300)] transition-colors group-hover:text-[var(--brand-soft)] sm:block">{c.a}</span>
                  </a>
                );
              })}
            </div>
            <p className="mt-6 text-[13px] text-[var(--text-300)]">Prefer self-serve? <a href="/docs" className="font-medium text-[var(--brand-soft)] hover:underline">Search the docs</a>.</p>
          </div>

          {/* Form */}
          <div>
            {sent ? (
              <div role="status" className="flex flex-col items-start py-8">
                <div className="mb-4 flex h-11 w-11 items-center justify-center rounded-full bg-[var(--brand-subtle)]"><IconCheck className="h-5 w-5 text-[var(--brand-soft)]" aria-hidden /></div>
                <h2 ref={doneHeading} tabIndex={-1} className="outline-none" style={{ ...serif, fontWeight: 700, fontSize: "22px" }}>Message sent</h2>
                <p className="mt-2 max-w-sm text-[15px] text-[var(--text-200)]">Thanks for reaching out. We&apos;ll get back to you within one business day.</p>
                <button type="button" onClick={() => setSent(false)} className="mt-5 rounded-lg border border-[var(--border-subtle)] px-5 py-2.5 text-sm font-semibold text-[var(--text-100)] hover:bg-[rgba(var(--wash-rgb),0.04)] transition-colors">Send another</button>
              </div>
            ) : (
              <form onSubmit={handleSubmit} className="space-y-4">
                <div className="grid gap-4 sm:grid-cols-2">
                  <div>
                    <label htmlFor="name" className="mb-1.5 block text-[12px] font-semibold uppercase tracking-[0.1em] text-[var(--text-300)]">Name</label>
                    <input ref={nameInput} id="name" name="name" required autoComplete="name" placeholder="Jane Doe" className={field} />
                  </div>
                  <div>
                    <label htmlFor="email" className="mb-1.5 block text-[12px] font-semibold uppercase tracking-[0.1em] text-[var(--text-300)]">Work email</label>
                    <input id="email" name="email" required type="email" autoComplete="email" placeholder="jane@company.com" className={field} />
                  </div>
                </div>
                <div>
                  <label htmlFor="topic" className="mb-1.5 block text-[12px] font-semibold uppercase tracking-[0.1em] text-[var(--text-300)]">Topic</label>
                  <select id="topic" name="topic" className={field}>{TOPICS.map((t) => <option key={t} className="bg-[var(--bg-elevated)]">{t}</option>)}</select>
                </div>
                <div>
                  <label htmlFor="message" className="mb-1.5 block text-[12px] font-semibold uppercase tracking-[0.1em] text-[var(--text-300)]">Message</label>
                  <textarea id="message" name="message" required rows={5} placeholder="How can we help?" className={`${field} resize-none`} />
                </div>
                <input type="hidden" name="_subject" value="New TRIMS contact message" />
                {/* #F0603B measured about 3:1 on the light page; announced now as well. */}
                {error && <p role="alert" className="text-[13px] text-[var(--danger)]">{error}</p>}
                <button type="submit" disabled={submitting} className="inline-flex w-full items-center justify-center gap-1.5 rounded-lg bg-[var(--brand)] py-3 text-[15px] font-semibold text-[var(--brand-ink)] hover:bg-[var(--brand-hover)] transition-colors disabled:opacity-60">
                  {submitting ? "Sending…" : <>Send message <IconArrowRight className="h-4 w-4" aria-hidden="true" /></>}
                </button>
                <p className="text-[12px] text-[var(--text-300)]">By submitting, you agree to our <a href="/privacy" className="text-[var(--brand-soft)] hover:underline">Privacy Policy</a>.</p>
              </form>
            )}
          </div>
        </div>
      </section>
    </MarketingShell>
  );
}
