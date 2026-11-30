"use client";

import type { SubscriptionState as State } from "@/lib/api/subscriptions";
import { chipSuffixText, subscriptionStateText, type WarnState } from "@/lib/subscriptionState";

// StateIcon draws a subscription state's icon. The shape differs per state (a
// tick circle, circling arrows, a cross octagon), so the state never rests on
// colour alone.
function StateIcon({ state }: { state: State }) {
  return (
    <svg
      className="sub-state__icon"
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
      {state === "synced" && (
        <>
          <circle cx="12" cy="12" r="9" />
          <path d="M8 12.5l2.5 2.5L16 9.5" />
        </>
      )}
      {state === "syncing" && (
        <>
          <path d="M20 12a8 8 0 0 1-14 5.3" />
          <path d="M4 12a8 8 0 0 1 14-5.3" />
          <path d="M18 3v4h-4" />
          <path d="M6 21v-4h4" />
        </>
      )}
      {state === "failed" && (
        <>
          <path d="M8 3h8l5 5v8l-5 5H8l-5-5V8z" />
          <path d="M9.5 9.5l5 5M14.5 9.5l-5 5" />
        </>
      )}
    </svg>
  );
}

// SubscriptionStateLabel names a subscription's state in a table: icon and
// word, with a semantic border colour as a third cue.
export function SubscriptionStateLabel({ state }: { state: State }) {
  return (
    <span className={`sub-state sub-state--${state}`}>
      <StateIcon state={state} />
      {subscriptionStateText(state)}
    </span>
  );
}

// SubscriptionChipSuffix follows a base's name on its chip when its
// subscription is syncing or failed: "syncing" or "sync failed", with the
// state's icon.
export function SubscriptionChipSuffix({ state }: { state: WarnState }) {
  return (
    <span className={`base-chip-suffix base-chip-suffix--${state}`}>
      <StateIcon state={state} />
      {chipSuffixText(state)}
    </span>
  );
}
