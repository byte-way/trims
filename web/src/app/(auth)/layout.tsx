"use client";

import Link from "next/link";
import { motion, useReducedMotion } from "framer-motion";
import { IconCheck } from "@tabler/icons-react";
import { LogoMark } from "@/components/brand/logo";

// Editorial auth shell: matches the marketing site: warm paper canvas,
// Fraunces display serif, hairline surfaces, a custom "signal" graphic.

const serif = { fontFamily: "var(--font-jakarta), ui-sans-serif, system-ui" } as const;
const grotesk = { fontFamily: "var(--font-jakarta), ui-sans-serif, system-ui" } as const;

// Same shapes as before, drawn in the theme tokens. The globe was an indigo-to-
// violet radial gradient with amber pins, the last piece of the old indigo
// palette after the brand went monochrome, and it sat on a white panel in the
// light theme. The looping pulse and orbit also ran forever regardless of the
// visitor's reduced-motion setting; they stop now when that setting is on.
function AuthGraphic() {
  const reduceMotion = useReducedMotion();
  const pins = [
    { cx: 150, cy: 78, d: 0 }, { cx: 190, cy: 112, d: 0.7 },
    { cx: 128, cy: 132, d: 1.3 }, { cx: 206, cy: 156, d: 1.0 },
  ];
  return (
    <svg viewBox="0 0 300 280" className="h-full w-full" fill="none" aria-hidden>
      <motion.path d="M58 214 C 104 214, 104 132, 168 132" stroke="var(--text-300)" strokeOpacity="0.6" strokeWidth="2" strokeDasharray="5 7" strokeLinecap="round"
        initial={{ pathLength: reduceMotion ? 1 : 0 }} animate={{ pathLength: 1 }} transition={{ duration: 1.1, delay: 0.4 }} />
      <g>
        <circle cx="168" cy="130" r="62" fill="var(--brand)" />
        {[-34, -11, 12, 35].map((o, i) => (
          <ellipse key={i} cx="168" cy={130 + o} rx="62" ry={Math.max(7, 60 - Math.abs(o))} fill="none" stroke="var(--brand-ink)" strokeOpacity="0.26" strokeWidth="1" />
        ))}
        <ellipse cx="168" cy="130" rx="30" ry="62" fill="none" stroke="var(--brand-ink)" strokeOpacity="0.2" strokeWidth="1" />
        <line x1="168" y1="68" x2="168" y2="192" stroke="var(--brand-ink)" strokeOpacity="0.2" strokeWidth="1" />
        {pins.map((p, i) => (
          <g key={i}>
            <motion.circle cx={p.cx} cy={p.cy} r="3.2" fill="var(--brand-ink)" animate={reduceMotion ? undefined : { scale: [1, 1.35, 1] }} transition={{ duration: 2, repeat: Infinity, delay: p.d }} style={{ transformOrigin: `${p.cx}px ${p.cy}px` }} />
            {!reduceMotion && (
              <motion.circle cx={p.cx} cy={p.cy} r="3.2" fill="none" stroke="var(--brand-ink)" strokeWidth="1.2" animate={{ r: [3.2, 12], opacity: [0.7, 0] }} transition={{ duration: 2, repeat: Infinity, delay: p.d }} />
            )}
          </g>
        ))}
      </g>
      <motion.g animate={reduceMotion ? undefined : { rotate: 360 }} transition={{ duration: 26, repeat: Infinity, ease: "linear" }} style={{ transformOrigin: "168px 130px" }}>
        <ellipse cx="168" cy="130" rx="84" ry="34" fill="none" stroke="var(--text-300)" strokeOpacity="0.35" strokeWidth="1.4" strokeDasharray="2 8" />
        <circle cx="252" cy="130" r="4" fill="var(--brand)" />
      </motion.g>
      <motion.g initial={{ opacity: 0, y: 12 }} animate={{ opacity: 1, y: 0 }} transition={{ duration: 0.6, delay: 0.2 }}>
        <rect x="14" y="192" width="140" height="44" rx="12" fill="var(--bg-elevated)" stroke="var(--border-strong)" strokeWidth="1.4" />
        <circle cx="34" cy="214" r="8.5" fill="var(--brand)" />
        <path d="M30 214h8M34 210v8" stroke="var(--brand-ink)" strokeWidth="1.6" strokeLinecap="round" />
        <text x="50" y="211" fontFamily="monospace" fontSize="10.5" fill="var(--text-300)">trims.app/</text>
        <text x="50" y="226" fontFamily="monospace" fontSize="12.5" fontWeight="700" fill="var(--text-100)">launch</text>
      </motion.g>
    </svg>
  );
}

export default function AuthLayout({ children }: { children: React.ReactNode }) {
  return (
    <div className="min-h-screen flex" style={{ background: "var(--bg-base)", color: "var(--text-100)", ...grotesk }}>
      {/* Left: editorial branding */}
      <div className="hidden lg:flex lg:w-[46%] relative overflow-hidden border-r border-[var(--bg-overlay)] bg-[var(--bg-elevated)]">
        <div className="relative z-10 flex flex-col justify-between p-12 w-full">
          <Link href="/" className="flex items-center gap-2.5 w-fit">
            <LogoMark size={34} decorative />
            <span className="text-[21px] tracking-[-0.03em]" style={{ ...serif, fontWeight: 700 }}>TRIMS</span>
          </Link>

          <div className="max-w-md">
            <div className="mb-8 w-full max-w-[320px]"><AuthGraphic /></div>
            <h1 style={{ ...serif, fontWeight: 700, letterSpacing: "-0.025em", lineHeight: 1.02, fontSize: "44px" }}>
              Where every link<br />tells a <span className="text-[var(--text-100)]">story</span>.
            </h1>
            {/* No competitor names and no edge-network claim: redirects resolve on a single origin
                behind Cloudflare. */}
            <p className="mt-4 text-[15px] leading-relaxed text-[var(--text-200)]">
              Branded links, dynamic QR codes, click analytics and conversion attribution, in one workspace.
            </p>
            <div className="mt-6 flex flex-wrap gap-2">
              {["Analytics", "Custom domains", "QR codes", "Workspaces", "API access"].map((f) => (
                <span key={f} className="inline-flex items-center gap-1.5 rounded-full border border-[var(--bg-overlay)] bg-[rgba(var(--wash-rgb),0.06)] px-3 py-1.5 text-[12px] font-semibold text-[var(--text-200)]">
                  <IconCheck className="h-3.5 w-3.5 text-[var(--text-100)]" stroke={3} /> {f}
                </span>
              ))}
            </div>
          </div>

          <p className="text-xs text-[var(--text-300)]">Unlimited links on every plan. No card required to start.</p>
        </div>
      </div>

      {/* Right: form */}
      <div className="flex-1 flex items-center justify-center p-6 sm:p-12 relative">
        <div className="relative w-full max-w-[400px]">
          <div className="lg:hidden mb-8">
            <Link href="/" className="flex items-center gap-2.5 w-fit">
              <LogoMark size={30} decorative />
              <span className="text-[19px] tracking-[-0.03em]" style={{ ...serif, fontWeight: 700 }}>TRIMS</span>
            </Link>
          </div>
          {children}
        </div>
      </div>
    </div>
  );
}
