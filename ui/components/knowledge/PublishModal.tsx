"use client";

import { useId, useState } from "react";
import { errorMessage } from "@/lib/api/envelope";
import { publishKnowledge } from "@/lib/api/knowledge";
import type { OperationView } from "@/lib/api/operations";
import { healthLineText, type HealthWarning } from "@/lib/baseWarnings";
import { rememberedFolder, rememberFolder } from "@/lib/publish";
import { isDriveFolderUrl } from "@/lib/subscriptionState";
import { useGdriveConnection } from "@/lib/useGdriveConnection";
import { useModalDialog } from "@/lib/useModalDialog";

interface Props {
  name: string;
  // health is the base's health warning, shown before publishing since
  // subscribers inherit its content.
  health: HealthWarning | null;
  onStarted: (op: OperationView) => void;
  onClose: () => void;
}

// PublishModal publishes a base to a Google Drive folder. Publishing has its
// own Google consent (drive.file), so until it is connected the modal offers
// that instead of the submit action. The folder link is checked here and the
// last one used for the base is remembered in this browser.
export default function PublishModal({ name, health, onStarted, onClose }: Props) {
  const titleId = useId();
  const folderId = useId();
  const { dialogRef, onKeyDown } = useModalDialog(onClose);
  const drive = useGdriveConnection("publish");
  const [folder, setFolder] = useState(() => rememberedFolder(name));
  const [fieldError, setFieldError] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const submit = async () => {
    setError(null);
    const url = folder.trim();
    if (!isDriveFolderUrl(url)) {
      setFieldError("Enter a Google Drive folder link, like https://drive.google.com/drive/folders/…");
      return;
    }
    setFieldError(null);
    setBusy(true);
    try {
      const op = await publishKnowledge(name, url);
      rememberFolder(name, url);
      onStarted(op);
    } catch (e) {
      setError(errorMessage(e));
      setBusy(false);
    }
  };

  const conn = drive.connection;
  const configured = drive.status?.configured ?? false;

  return (
    <div className="p-modal app-modal" onClick={onClose} onKeyDown={onKeyDown}>
      <div
        className="p-modal__dialog"
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        ref={dialogRef}
        onClick={(e) => e.stopPropagation()}
      >
        <header className="p-modal__header">
          <h2 className="p-modal__title" id={titleId}>
            Publish to Google Drive
          </h2>
        </header>

        <form
          className="p-form p-form--stacked"
          noValidate
          onSubmit={(e) => {
            e.preventDefault();
            if (conn?.connected) void submit();
          }}
        >
          <p className="u-text--muted">
            Exports <strong>{name}</strong> and uploads it to a Drive folder as{" "}
            <code>{name}-export.tar.gz</code>, the archive people subscribed to that folder follow. Your
            previous upload is kept as a fallback; older ones go to the Drive trash.
          </p>

          {health && (
            <div className="p-notification--caution" role="status">
              <div className="p-notification__content">
                <p className="p-notification__message">
                  Subscribers will receive “{name}” as it is: {healthLineText(health)}. You can still
                  publish, or review the sources first.
                </p>
              </div>
            </div>
          )}

          {drive.status === null && !drive.error ? (
            <p>
              <i className="p-icon--spinner u-animation--spin" aria-hidden="true" /> Checking the Drive
              connection…
            </p>
          ) : !configured && drive.status ? (
            <div className="p-notification--information" role="status">
              <div className="p-notification__content">
                <p className="p-notification__message">
                  Google Drive is not configured for this daemon. Set the OAuth client with{" "}
                  <code>sudo rag-cli.rag set gdrive.client.id=…</code> and{" "}
                  <code>gdrive.client.secret=…</code>.
                </p>
              </div>
            </div>
          ) : conn?.connected ? (
            <div className={["p-form__group", fieldError ? "p-form-validation is-error" : ""].filter(Boolean).join(" ")}>
              <label htmlFor={folderId}>Drive folder link</label>
              <input
                id={folderId}
                type="url"
                className={fieldError ? "p-form-validation__input" : ""}
                placeholder="https://drive.google.com/drive/folders/…"
                value={folder}
                autoFocus
                onChange={(e) => setFolder(e.target.value)}
              />
              {fieldError ? (
                <p className="p-form-validation__message">{fieldError}</p>
              ) : (
                conn.account && <p className="p-form-help-text u-text--muted">Publishing as {conn.account}.</p>
              )}
            </div>
          ) : (
            <p>
              Publishing needs its own permission from Google: it can only create and manage files this
              app uploads, and your read-only connection for subscriptions is not changed. The same as{" "}
              <code>rag-cli.rag k publish connect</code>.
            </p>
          )}

          {drive.waiting && (
            <p aria-live="polite">
              <i className="p-icon--spinner u-animation--spin" aria-hidden="true" /> Waiting for Google
              sign-in in the other tab…
            </p>
          )}

          {(error || drive.error) && (
            <div className="p-notification--negative" role="alert">
              <div className="p-notification__content">
                <p className="p-notification__message">{error ?? drive.error}</p>
              </div>
            </div>
          )}

          <footer className="p-modal__footer">
            <button type="button" className="p-button u-no-margin--bottom" onClick={onClose}>
              Cancel
            </button>
            {conn?.connected ? (
              <button type="submit" className="p-button--positive u-no-margin--bottom" disabled={busy}>
                {busy ? (
                  <>
                    <i className="p-icon--spinner u-animation--spin is-light" aria-hidden="true" /> Starting…
                  </>
                ) : (
                  "Publish"
                )}
              </button>
            ) : (
              configured && (
                <button
                  type="button"
                  className="p-button--positive u-no-margin--bottom"
                  disabled={drive.waiting}
                  onClick={() => void drive.connect()}
                >
                  {drive.waiting ? "Waiting for sign-in…" : "Connect for publishing"}
                </button>
              )
            )}
          </footer>
        </form>
      </div>
    </div>
  );
}
