"use client";

import { motion } from "framer-motion";

interface LivePulseDotProps {
  /** Color of the dot: defaults to emerald-400 */
  color?: string;
  /** Size in px */
  size?: number;
  /** Disable the pulse ring (e.g. when status is "disconnected") */
  paused?: boolean;
  className?: string;
}

/**
 * Pulsing live indicator. The outer ring expands and fades to give the
 * "data is flowing" feel. Used in the realtime strip and on live cards.
 */
export function LivePulseDot({
  color = "#34D399",
  size = 8,
  paused,
  className,
}: LivePulseDotProps) {
  return (
    <span
      className={className}
      style={{
        position: "relative",
        display: "inline-flex",
        width: size,
        height: size,
        flexShrink: 0,
      }}
    >
      {!paused && (
        <motion.span
          aria-hidden
          animate={{ scale: [1, 2.2, 1], opacity: [0.55, 0, 0] }}
          transition={{
            duration: 1.6,
            repeat: Infinity,
            ease: "easeOut",
          }}
          style={{
            position: "absolute",
            inset: 0,
            borderRadius: "50%",
            background: color,
          }}
        />
      )}
      <span
        style={{
          position: "relative",
          width: size,
          height: size,
          borderRadius: "50%",
          background: color,
          boxShadow: `0 0 8px ${color}`,
          display: "inline-block",
          flexShrink: 0,
        }}
      />
    </span>
  );
}
