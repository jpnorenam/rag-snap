"use client";

import type { GdriveStatus } from "@/lib/api/gdrive";

// formatBytes renders a byte count compactly (parity with the CLI's humanBytes).
export function formatBytes(bytes: number): string {
  if (bytes < 0) return "";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let n = bytes;
  let i = 0;
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024;
    i += 1;
  }
  return `${i === 0 ? n : n.toFixed(1)} ${units[i]}`;
}

// ConnectStep renders the first step: the not-configured info state, the connect
// card, the waiting state, or a recoverable error. The Drive tab reuses it
// outside a modal: without onClose there is no Cancel footer, and purpose
// says what the connection is for.
export function ConnectStep({
  status,
  waiting,
  error,
  onConnect,
  onCancelWaiting,
  onClose,
  onRetry,
  purpose = "import knowledge-base archives from Drive",
  reopenHint = "then reopen this modal",
}: {
  status: GdriveStatus | null;
  waiting: boolean;
  error: string | null;
  onConnect: () => void;
  onCancelWaiting: () => void;
  onClose?: () => void;
  // onRetry checks the status again after it could not be read.
  onRetry?: () => void;
  purpose?: string;
  reopenHint?: string;
}) {
  // The status could not be read (e.g. the daemon is unreachable): say so
  // instead of waiting forever.
  if (status === null && error) {
    return (
      <div className="p-notification--negative" role="alert">
        <div className="p-notification__content">
          <p className="p-notification__message">{error}</p>
          {onRetry && (
            <button type="button" className="p-button u-no-margin--bottom" onClick={onRetry}>
              Retry
            </button>
          )}
        </div>
      </div>
    );
  }

  if (status === null) {
    return (
      <p className="gdrive-import__loading">
        <i className="p-icon--spinner u-animation--spin" aria-hidden="true" /> Checking Google Drive…
      </p>
    );
  }

  if (!status.configured) {
    return (
      <div className="p-notification--information">
        <div className="p-notification__content">
          <h3 className="p-notification__title">Google Drive isn’t configured</h3>
          <p className="p-notification__message">
            Set <code>gdrive.client.id</code> and <code>gdrive.client.secret</code> (package config),
            {" "}{reopenHint}. See the Status page for the current configuration.
          </p>
        </div>
      </div>
    );
  }

  if (waiting) {
    return (
      <div className="gdrive-import__waiting">
        <p>
          <i className="p-icon--spinner u-animation--spin" aria-hidden="true" /> Waiting for Google
          authorization… Complete the consent screen in the new tab.
        </p>
        <div className={onClose ? "p-modal__footer" : "gdrive-import__inline-actions"}>
          <button type="button" className="p-button u-no-margin--bottom" onClick={onCancelWaiting}>
            Cancel
          </button>
        </div>
      </div>
    );
  }

  return (
    <div className="gdrive-import__connect">
      {error && (
        <div className="p-notification--negative" role="alert">
          <div className="p-notification__content">
            <p className="p-notification__message">{error}</p>
          </div>
        </div>
      )}
      <div className="gdrive-import__connect-card">
        <GoogleDriveIcon />
        <p>Connect a Google account to {purpose}.</p>
        <button type="button" className="p-button--positive u-no-margin--bottom" onClick={onConnect}>
          {error ? "Try again" : "Connect Google Drive"}
        </button>
      </div>
      <p className="u-text--muted p-text--small">
        The authorization token is stored by the daemon on this machine and used only to read the
        archives you select.
      </p>
      {onClose && (
        <footer className="p-modal__footer">
          <button type="button" className="p-button u-no-margin--bottom" onClick={onClose}>
            Cancel
          </button>
        </footer>
      )}
    </div>
  );
}

// GoogleDriveIcon is a decorative line-icon (the Drive triangle mark).
function GoogleDriveIcon() {
  return (
    <svg
      className="gdrive-import__icon"
      width="28"
      height="28"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M8 3h8l5 9-4 0-5-9z" />
      <path d="M3 18l4-7 4 7-4 0-4 0z" />
      <path d="M8 21l4-7 4 7-8 0z" />
    </svg>
  );
}
