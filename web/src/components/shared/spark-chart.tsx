"use client";

import { useId, useMemo } from "react";
import { motion } from "framer-motion";
import { cn } from "@/lib/utils";

/*
   SparkChart: inline sparkline chart
   Reference: @tremor/react SparkChart
   Usage: <SparkChart data={[4, 8, 12, 6, 15, 9, 20]} />
*/

interface SparkChartProps {
  data: number[];
  width?: number;
  height?: number;
  color?: string;
  fillColor?: string;
  showFill?: boolean;
  strokeWidth?: number;
  animate?: boolean;
  className?: string;
}

export function SparkChart({
  data,
  width = 80,
  height = 24,
  color = "var(--chart-primary)",
  fillColor,
  showFill = true,
  strokeWidth = 1.5,
  animate = true,
  className,
}: SparkChartProps) {
  const path = useMemo(() => {
    if (data.length < 2) return "";
    const max = Math.max(...data, 1);
    const min = Math.min(...data, 0);
    const range = max - min || 1;
    const padding = 2;
    const w = width - padding * 2;
    const h = height - padding * 2;

    const points = data.map((val, i) => ({
      x: padding + (i / (data.length - 1)) * w,
      y: padding + h - ((val - min) / range) * h,
    }));

    // Create smooth bezier curve
    let d = `M${points[0].x},${points[0].y}`;
    for (let i = 0; i < points.length - 1; i++) {
      const curr = points[i];
      const next = points[i + 1];
      const cpx = (curr.x + next.x) / 2;
      d += ` C${cpx},${curr.y} ${cpx},${next.y} ${next.x},${next.y}`;
    }

    return d;
  }, [data, width, height]);

  const fillPath = useMemo(() => {
    if (!path || !showFill) return "";
    return `${path} L${width - 2},${height} L2,${height} Z`;
  }, [path, showFill, width, height]);

  // The gradient id was built from the colour, so "var(--x)" or "rgba(...)" put
  // brackets inside url(#...) and the fill never resolved. useId is unique per
  // chart; the colons it contains are dropped for the url() reference.
  const gradId = `spark-grad-${useId().replace(/:/g, "")}`;

  if (data.length < 2) return null;

  const fill = fillColor || color;

  return (
    <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`}
      className={cn("shrink-0", className)}>
      {/* Gradient fill */}
      {showFill && (
        <>
          <defs>
            <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stopColor={fill} stopOpacity={0.2} />
              <stop offset="100%" stopColor={fill} stopOpacity={0} />
            </linearGradient>
          </defs>
          <motion.path
            d={fillPath}
            fill={`url(#${gradId})`}
            initial={animate ? { opacity: 0 } : undefined}
            animate={{ opacity: 1 }}
            transition={{ duration: 0.6 }}
          />
        </>
      )}

      {/* Line */}
      <motion.path
        d={path}
        fill="none"
        stroke={color}
        strokeWidth={strokeWidth}
        strokeLinecap="round"
        strokeLinejoin="round"
        initial={animate ? { pathLength: 0 } : undefined}
        animate={{ pathLength: 1 }}
        transition={{ duration: 0.8, ease: "easeOut" }}
      />

      {/* End dot */}
      {data.length > 0 && (() => {
        const max = Math.max(...data, 1);
        const min = Math.min(...data, 0);
        const range = max - min || 1;
        const lastVal = data[data.length - 1];
        const x = width - 2;
        const y = 2 + (height - 4) - ((lastVal - min) / range) * (height - 4);
        return (
          <motion.circle
            cx={x} cy={y} r={2}
            fill={color}
            initial={animate ? { opacity: 0, scale: 0 } : undefined}
            animate={{ opacity: 1, scale: 1 }}
            transition={{ delay: 0.7, duration: 0.3 }}
          />
        );
      })()}
    </svg>
  );
}

