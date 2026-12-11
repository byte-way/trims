"use client";

/**
 * Shared documentation primitives.
 *
 * These components were defined twice, verbatim, in src/app/docs/page.tsx and
 * src/app/api-reference/page.tsx: CodeBlock, Callout, PropTable, Endpoint,
 * METHOD_COLORS, Section, P, H3, Code, Li, with a third near-identical set in
 * src/components/legal/legal-shell.tsx. Two copies of a component do not stay
 * identical: the moment one page's Callout gains a variant or its CodeBlock changes
 * padding, the two documentation surfaces start looking like different products,
 * which is the drift this pass exists to remove.
 *
 * One definition, imported by both pages. The palette values match the marketing
 * tokens in marketing-chrome.
 */

import React, { useState } from "react";
import {
  IconAlertTriangle, IconBulb, IconCheck, IconCopy, IconInfoCircle, IconKey,
} from "@tabler/icons-react";

const serif = { fontFamily: "var(--font-jakarta), ui-sans-serif, system-ui" } as const;

/** Accent palette shared with the marketing pages. */
// Token references, not literals. Same reasoning as the C objects in
// web/src/app/docs/page.tsx and web/src/app/api-reference/page.tsx: these feed
// inline style objects, so only var() can theme them.
//
// The semantic keys point at semantic tokens rather than raw hues, so an HTTP
// DELETE badge uses --danger and a success note uses --success. They also darken
// correctly for light mode, where the dark-theme green and amber fail contrast as
// text on white.
const DOC_C = {
  ink: "var(--text-100)",
  brand: "var(--brand)",
  coral: "var(--danger)",
  mint: "var(--success)",
  amber: "var(--warning)",
  // Was var(--accent). In the light theme the shadcn block in globals.css redefines
  // --accent as an HSL triplet ("240 5% 96%"), which is not a colour, so info
  // callouts had no colour of their own. Notes use the brand ink instead.
  sky: "var(--brand)",
};

// A CSS variable cannot take a hex alpha suffix: `${"var(--danger)"}33` is not a
// colour, so the callout and method-badge tints below use color-mix, which keeps
// the token and the transparency.
const tintOf = (color: string, percent: number) => `color-mix(in srgb, ${color} ${percent}%, transparent)`;

export function CodeBlock({ code, lang = "bash", title }: { code: string; lang?: string; title?: string }) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(code);
      setCopied(true);
      setTimeout(() => setCopied(false), 1600);
    } catch {
      /* clipboard refused: the code is selectable */
    }
  };
  return (
    <div className="my-5 overflow-hidden rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-elevated)]">
      <div className="flex items-center justify-between border-b border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-4 py-2">
        <span className="font-mono text-[12px] uppercase tracking-[0.14em] text-[var(--text-300)]">{title ?? lang}</span>
        <button
          type="button"
          onClick={copy}
          aria-label={copied ? "Code copied" : `Copy ${title ?? lang} code`}
          className="inline-flex items-center gap-1.5 rounded-md border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.03)] px-2 py-1 text-[12px] font-medium text-[var(--text-200)] transition-colors hover:text-[var(--text-100)]"
        >
          {copied ? <IconCheck className="h-3.5 w-3.5 text-[var(--success)]" aria-hidden /> : <IconCopy className="h-3.5 w-3.5" aria-hidden />}
          <span aria-live="polite">{copied ? "Copied" : "Copy"}</span>
        </button>
      </div>
      <pre className="overflow-x-auto p-4 text-[13px] leading-relaxed">
        <code className="whitespace-pre font-mono text-[var(--text-100)]">{code}</code>
      </pre>
    </div>
  );
}

export function Callout({
  type = "info",
  title,
  children,
}: {
  type?: "info" | "warning" | "tip";
  title?: string;
  children: React.ReactNode;
}) {
  const map = {
    info: { icon: IconInfoCircle, tint: DOC_C.sky, label: "Note" },
    warning: { icon: IconAlertTriangle, tint: DOC_C.amber, label: "Important" },
    tip: { icon: IconBulb, tint: DOC_C.mint, label: "Tip" },
  } as const;
  const { icon: Icon, tint, label } = map[type];
  return (
    <div className="my-5 flex gap-3 rounded-xl border p-4" style={{ borderColor: tintOf(tint, 20), background: tintOf(tint, 6) }}>
      <Icon className="mt-0.5 h-5 w-5 shrink-0" style={{ color: tint }} aria-hidden />
      <div className="min-w-0">
        <div className="text-[13px] font-semibold" style={{ color: tint }}>{title ?? label}</div>
        <div className="mt-1 text-[14px] leading-relaxed text-[var(--text-200)]">{children}</div>
      </div>
    </div>
  );
}

export function PropTable({ rows }: { rows: { name: string; type: string; required?: boolean; desc: string }[] }) {
  return (
    <div className="my-5 overflow-hidden rounded-xl border border-[var(--border-subtle)]">
      <table className="w-full border-collapse text-left text-[13px]">
        <thead className="bg-[var(--bg-elevated)]">
          <tr className="text-[12px] uppercase tracking-wider text-[var(--text-300)]">
            <th className="px-4 py-2.5 font-semibold">Field</th>
            <th className="px-4 py-2.5 font-semibold">Type</th>
            <th className="px-4 py-2.5 font-semibold">Description</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={r.name} className="border-t border-[var(--border-subtle)] align-top">
              <td className="px-4 py-3 font-mono text-[12.5px] text-[var(--brand-soft)]">
                {r.name}{r.required && <><span className="ml-1 text-[var(--danger)]" aria-hidden>*</span><span className="sr-only"> (required)</span></>}
              </td>
              <td className="px-4 py-3 font-mono text-[12px] text-[var(--text-200)]">{r.type}</td>
              <td className="px-4 py-3 text-[var(--text-200)]">{r.desc}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

const METHOD_COLORS: Record<string, string> = {
  GET: DOC_C.mint,
  POST: DOC_C.brand,
  PUT: DOC_C.amber,
  PATCH: DOC_C.amber,
  DELETE: DOC_C.coral,
};

export function Endpoint({ method, path, scope }: { method: string; path: string; scope?: string }) {
  return (
    <div className="my-4 flex flex-wrap items-center gap-3 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-3 py-2.5">
      <span
        className="rounded-md px-2 py-0.5 text-[12px] font-bold tracking-wide"
        style={{ color: METHOD_COLORS[method] ?? DOC_C.ink, background: tintOf(METHOD_COLORS[method] ?? DOC_C.ink, 10) }}
      >
        {method}
      </span>
      <code className="font-mono text-[13px] text-[var(--text-100)]">{path}</code>
      {scope && (
        <span className="ml-auto inline-flex items-center gap-1 rounded-md border border-[var(--border-subtle)] bg-[rgba(var(--wash-rgb),0.03)] px-2 py-0.5 font-mono text-[12px] text-[var(--text-200)]">
          <IconKey className="h-3 w-3" /> {scope}
        </span>
      )}
    </div>
  );
}

export function Section({
  id,
  eyebrow,
  title,
  children,
}: {
  id: string;
  eyebrow?: string;
  title: string;
  children: React.ReactNode;
}) {
  return (
    <section id={id} className="scroll-mt-24 border-t border-[var(--border-subtle)] pt-14 first:border-t-0 first:pt-0">
      {eyebrow && <div className="mb-2 text-[12px] font-semibold uppercase tracking-[0.16em] text-[var(--text-100)]">{eyebrow}</div>}
      <h2 style={{ ...serif, fontWeight: 700, fontSize: "clamp(26px, 4vw, 38px)", letterSpacing: "-0.02em", lineHeight: 1.1 }}>{title}</h2>
      <div className="mt-5">{children}</div>
    </section>
  );
}

export const P = ({ children }: { children: React.ReactNode }) => (
  <p className="mb-4 text-[15px] leading-[1.75] text-[var(--brand-soft)]">{children}</p>
);

// `id` is optional because /docs anchors its H3s for deep links while
// /api-reference does not. That difference was the only thing that made the two
// copies non-identical, so it is preserved as a prop rather than as a second
// component.
export const H3 = ({ children, id }: { children: React.ReactNode; id?: string }) => (
  <h3 id={id} className="mb-3 mt-8 scroll-mt-24 text-[19px] font-semibold tracking-[-0.01em] text-[var(--text-100)]" style={serif}>{children}</h3>
);

export const Code = ({ children }: { children: React.ReactNode }) => (
  <code className="rounded-[5px] border border-[var(--border-subtle)] bg-[var(--bg-elevated)] px-1.5 py-0.5 font-mono text-[12.5px] text-[var(--brand-soft)]">{children}</code>
);

export const Li = ({ children }: { children: React.ReactNode }) => (
  <li className="flex gap-2.5 text-[15px] leading-[1.7] text-[var(--brand-soft)]">
    <IconCheck className="mt-1 h-4 w-4 shrink-0 text-[var(--text-100)]" stroke={3} />
    <span>{children}</span>
  </li>
);
