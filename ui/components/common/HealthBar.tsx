"use client";

import { useId } from "react";
import type { HealthCounts } from "@/lib/api/knowledge";
import { healthLines, healthSegments } from "@/lib/sourceHealth";

interface Props {
  counts: HealthCounts;
  // size is the bar's width: "small" in a table row, "large" on a base's page.
  size?: "small" | "large";
  className?: string;
}

// HealthBar shows how a base's sources split across health states: one
// segment per state with sources, as wide as its share. The numbers are in a
// tooltip on hover or focus and in the bar's accessible name, so the split
// never rests on colour alone; screens show the worst state's word and icon
// beside it.
export default function HealthBar({ counts, size = "small", className }: Props) {
  const tipId = useId();
  const segments = healthSegments(counts);
  if (segments.length === 0) return null;
  const lines = healthLines(counts);
  const classes = ["health-bar", `health-bar--${size}`, "p-tooltip--btm-center", className].filter(Boolean).join(" ");
  return (
    <span className={classes} tabIndex={0} role="img" aria-label={`Source health: ${lines.join(", ")}`} aria-describedby={tipId}>
      {/* The message comes first: Vanilla shows the first span child. */}
      <span className="p-tooltip__message" role="tooltip" id={tipId}>
        {lines.join("\n")}
      </span>
      <span className="health-bar__track" aria-hidden="true">
        {segments.map((s) => (
          <span
            key={s.state}
            className={`health-bar__segment health-bar__segment--${s.state.replace("_", "-")}`}
            // Grown by count from a 3px minimum, so a single stale source still shows.
            style={{ flexGrow: s.count }}
          />
        ))}
      </span>
    </span>
  );
}
