"use client";

import { useId, useMemo } from "react";
import { motion } from "framer-motion";

interface InlineSparklineProps {
  data: number[];
  color?: string;
  /** Height in px (default 24) */
  height?: number;
  /** Width is responsive: set this to override */
  width?: number;
  showFill?: boolean;
  showEndDot?: boolean;
  strokeWidth?: number;
  className?: string;
  /** Invert color based on trend (last vs first) */
  trendColored?: boolean;
}

/**
 * Tiny inline sparkline used inside KPI cards, table rows, and live counters.
 * Pure SVG (no recharts overhead) so it renders fast in lists of 50+ rows.
 */
export function InlineSparkline({
  data,
  color = "#A78BFA",
  height = 24,
  width = 100,
  showFill = true,
  showEndDot = true,
  strokeWidth = 1.25,
  className,
  trendColored = false,
}: InlineSparklineProps) {
  const id = useId().replace(/:/g, "");
  const cleanData = useMemo(
    () =>
      Array.isArray(data) && data.length > 1
        ? data.map((v) => (Number.isFinite(v) ? Number(v) : 0))
        : null,
    [data],
  );

  const accent = useMemo(() => {
    if (!cleanData || !trendColored) return color;
    const first = cleanData[0] ?? 0;
    const last = cleanData[cleanData.length - 1] ?? 0;
    if (last > first) return "#34D399";
    if (last < first) return "#F87171";
    return color;
  }, [cleanData, trendColored, color]);

  const paths = useMemo(() => {
    if (!cleanData) return null;
    const max = Math.max(...cleanData, 1);
    const min = Math.min(...cleanData, 0);
    const range = max - min || 1;
    const padding = 1;
    const w = width - padding * 2;
    const h = height - padding * 2;

    const points = cleanData.map((val, i) => ({
      x: padding + (i / (cleanData.length - 1)) * w,
      y: padding + h - ((val - min) / range) * h,
    }));

    let line = `M ${points[0].x.toFixed(2)} ${points[0].y.toFixed(2)}`;
    for (let i = 0; i < points.length - 1; i++) {
      const p0 = points[i];
      const p1 = points[i + 1];
      const cpx = (p0.x + p1.x) / 2;
      line += ` C ${cpx.toFixed(2)} ${p0.y.toFixed(2)} ${cpx.toFixed(
        2,
      )} ${p1.y.toFixed(2)} ${p1.x.toFixed(2)} ${p1.y.toFixed(2)}`;
    }

    const fill = `${line} L ${points[points.length - 1].x.toFixed(2)} ${
      height - padding
    } L ${points[0].x.toFixed(2)} ${height - padding} Z`;

    const last = points[points.length - 1];
    return { line, fill, last };
  }, [cleanData, width, height]);

  if (!cleanData || !paths) {
    return (
      <div
        aria-hidden
        className={className}
        style={{
          width: "100%",
          height,
          background: `linear-gradient(90deg, transparent 0%, ${color}11 50%, transparent 100%)`,
          borderRadius: 2,
        }}
      />
    );
  }

  return (
    <svg
      viewBox={`0 0 ${width} ${height}`}
      preserveAspectRatio="none"
      className={className}
      style={{ width: "100%", height, display: "block" }}
    >
      <defs>
        <linearGradient id={`sl-${id}`} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stopColor={accent} stopOpacity={0.28} />
          <stop offset="100%" stopColor={accent} stopOpacity={0} />
        </linearGradient>
      </defs>
      {showFill && <path d={paths.fill} fill={`url(#sl-${id})`} />}
      <motion.path
        d={paths.line}
        fill="none"
        stroke={accent}
        strokeWidth={strokeWidth}
        strokeLinecap="round"
        strokeLinejoin="round"
        initial={{ pathLength: 0, opacity: 0 }}
        animate={{ pathLength: 1, opacity: 1 }}
        transition={{ duration: 0.6, ease: "easeOut" }}
      />
      {showEndDot && (
        <motion.circle
          cx={paths.last.x}
          cy={paths.last.y}
          r={1.6}
          fill={accent}
          initial={{ opacity: 0, scale: 0 }}
          animate={{ opacity: 1, scale: 1 }}
          transition={{ delay: 0.5, duration: 0.2 }}
        />
      )}
    </svg>
  );
}
