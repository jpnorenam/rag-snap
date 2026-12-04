"use client";

// ActionName names the actions that carry an icon on their button.
export type ActionName =
  | "ingest"
  | "batch"
  | "check"
  | "refresh"
  | "export"
  | "publish"
  | "token"
  | "metadata"
  | "create"
  | "import"
  | "files"
  | "drive"
  | "confirm";

// ActionIcon is the small line glyph in front of an action button's label
// (line-SVG like NavIcon: currentColor stroke, viewBox 0 0 24 24), so buttons
// that share a colour can be told apart at a glance. It is decorative: the
// button's text names the action.
export default function ActionIcon({ name }: { name: ActionName }) {
  return (
    <svg
      className="action-icon"
      width="16"
      height="16"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      {name === "ingest" && (
        // A document with a plus.
        <>
          <path d="M14 3H6a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9z" />
          <path d="M14 3v6h6M12 12v6M9 15h6" />
        </>
      )}
      {name === "batch" && (
        // A stack of layers.
        <>
          <path d="M12 3 2 8l10 5 10-5z" />
          <path d="m2 13 10 5 10-5M2 18l10 5 10-5" />
        </>
      )}
      {name === "check" && (
        // A magnifier with a tick: compare, without changing anything.
        <>
          <circle cx="10.5" cy="10.5" r="7" />
          <path d="m21 21-5.5-5.5M7.5 10.5l2 2 3.5-3.5" />
        </>
      )}
      {name === "refresh" && (
        // Two arrows chasing each other.
        <>
          <path d="M21 12a9 9 0 0 1-15.5 6.2L3 16" />
          <path d="M3 21v-5h5M3 12a9 9 0 0 1 15.5-6.2L21 8" />
          <path d="M21 3v5h-5" />
        </>
      )}
      {name === "export" && (
        // An arrow down into a tray.
        <>
          <path d="M12 3v12M7 10l5 5 5-5" />
          <path d="M4 17v2a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-2" />
        </>
      )}
      {name === "publish" && (
        // A cloud with an arrow up.
        <>
          <path d="M7 18a5 5 0 1 1 1.1-9.9A6 6 0 0 1 19.5 10 4 4 0 0 1 18 18" />
          <path d="M12 12v9M8.5 15.5 12 12l3.5 3.5" />
        </>
      )}
      {name === "token" && (
        // A key.
        <>
          <circle cx="7.5" cy="15.5" r="4.5" />
          <path d="m10.7 12.3 9.8-9.8M17 6l3 3M14.5 8.5l2 2" />
        </>
      )}
      {name === "create" && (
        // A plus.
        <path d="M12 5v14M5 12h14" />
      )}
      {name === "import" && (
        // An arrow up out of a tray: an archive from this computer.
        <>
          <path d="M12 15V3M7 8l5-5 5 5" />
          <path d="M4 17v2a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-2" />
        </>
      )}
      {name === "files" && (
        // A document with a folded corner and lines.
        <>
          <path d="M14 3H6a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9z" />
          <path d="M14 3v6h6M8 13h8M8 17h5" />
        </>
      )}
      {name === "drive" && (
        // The Drive triangle, as a line drawing.
        <>
          <path d="M8.5 3h7l6 10.5h-7z" />
          <path d="M8.5 3 2.5 13.5 6 19.5l6-10.5" />
          <path d="M6 19.5h12l3.5-6h-12z" />
        </>
      )}
      {name === "confirm" && (
        // A clock: restarts the review clock.
        <>
          <circle cx="12" cy="12" r="9" />
          <path d="M12 7v5l3 2" />
        </>
      )}
      {name === "metadata" && (
        // An information circle.
        <>
          <circle cx="12" cy="12" r="9" />
          <path d="M12 11v6M12 7.5v.01" />
        </>
      )}
    </svg>
  );
}
