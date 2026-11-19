"use client";

import { BASE_STATE_LABEL, type BaseState } from "@/lib/kbState";

interface Props {
  state: BaseState;
  className?: string;
}

// BaseStateBadge marks a legacy or read-only knowledge base. The state is
// carried by the word and the icon's shape (an archive box for legacy, a
// padlock for read-only), not by the border colour alone. Writable bases get
// no badge.
export default function BaseStateBadge({ state, className }: Props) {
  if (state === "writable") return null;
  const classes = ["kb-state", `kb-state--${state}`, className].filter(Boolean).join(" ");
  return (
    <span className={classes}>
      <svg
        className="kb-state__icon"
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
        {state === "legacy" ? (
          <>
            <rect x="3" y="4" width="18" height="5" rx="1" />
            <path d="M5 9v10a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1V9" />
            <path d="M10 13h4" />
          </>
        ) : (
          <>
            <rect x="5" y="11" width="14" height="10" rx="2" />
            <path d="M8 11V7a4 4 0 0 1 8 0v4" />
          </>
        )}
      </svg>
      {BASE_STATE_LABEL[state]}
    </span>
  );
}
