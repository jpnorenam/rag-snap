"use client";

import type { HealthState } from "@/lib/api/knowledge";
import { healthChipText, worstWarned, type HealthWarning } from "@/lib/baseWarnings";
import { healthText } from "@/lib/sourceHealth";

// HealthIcon draws a health state's icon. The shape differs per state (a tick
// circle, a clock, a warning triangle, an arrow into a tray, a cross octagon),
// so the state never rests on colour alone.
export function HealthIcon({ state }: { state: HealthState }) {
  return (
    <svg
      className="source-health__icon"
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      {state === "fresh" && (
        <>
          <circle cx="12" cy="12" r="9" />
          <path d="M8 12.5l2.5 2.5L16 9.5" />
        </>
      )}
      {state === "aging" && (
        <>
          <circle cx="12" cy="12" r="9" />
          <path d="M12 7v5l3 2" />
        </>
      )}
      {state === "stale" && (
        <>
          <path d="M12 3l9.5 17h-19z" />
          <path d="M12 10v4.5M12 17.5v.01" />
        </>
      )}
      {state === "update_available" && (
        <>
          <path d="M12 3v11" />
          <path d="M7.5 9.5L12 14l4.5-4.5" />
          <path d="M4 15v4a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-4" />
        </>
      )}
      {state === "error" && (
        <>
          <path d="M8 3h8l5 5v8l-5 5H8l-5-5V8z" />
          <path d="M9.5 9.5l5 5M14.5 9.5l-5 5" />
        </>
      )}
    </svg>
  );
}

// SourceHealthLabel names a health state in a table: icon and word, with a
// semantic border colour as a third cue.
export default function SourceHealthLabel({ state }: { state: HealthState }) {
  return (
    <span className={`source-health source-health--${state.replace("_", "-")}`}>
      <HealthIcon state={state} />
      {healthText(state)}
    </span>
  );
}

// HealthChipSuffix follows a base's name on its chip when its sources need
// attention: its worst warned state's icon and count ("3 stale",
// "1 update available", "1 error").
export function HealthChipSuffix({ warning }: { warning: HealthWarning }) {
  const { state } = worstWarned(warning);
  return (
    <span className={`base-chip-suffix base-chip-suffix--${state.replace("_", "-")}`}>
      <HealthIcon state={state} />
      {healthChipText(warning)}
    </span>
  );
}
