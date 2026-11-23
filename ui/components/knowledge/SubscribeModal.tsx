"use client";

import { useId, useState } from "react";
import { formatBytes } from "@/components/knowledge/GdriveImport";
import { errorMessage } from "@/lib/api/envelope";
import { gdriveResolve, type GdriveArchive } from "@/lib/api/gdrive";
import type { OperationView } from "@/lib/api/operations";
import { addSubscription, type Subscription } from "@/lib/api/subscriptions";
import { absoluteTime, relativeTime } from "@/lib/relativeTime";
import { archiveStem, isDriveFolderUrl, newestByName } from "@/lib/subscriptionState";
import { useModalDialog } from "@/lib/useModalDialog";

interface Props {
  // existing subscriptions, to say which archives are already followed.
  existing: Subscription[];
  // onStarted is called for each subscription whose first sync started.
  onStarted: (op: OperationView, name: string) => void;
  onClose: () => void;
}

interface Row {
  archive: GdriveArchive;
  selected: boolean;
  name: string;
  // error is the server's refusal for this row, shown under its name.
  error?: string;
}

// SubscribeModal subscribes to archives in a Drive folder: locate the folder,
// pick archives and their base names, then subscribe to each. Each archive is
// its own request, so a refused one (a taken name) stays in the list with its
// error and an editable name while the others start their first sync.
export default function SubscribeModal({ existing, onStarted, onClose }: Props) {
  const titleId = useId();
  const urlId = useId();
  const { dialogRef, onKeyDown } = useModalDialog(onClose);

  const [step, setStep] = useState<"locate" | "pick">("locate");
  const [url, setUrl] = useState("");
  const [folderUrl, setFolderUrl] = useState("");
  const [resolving, setResolving] = useState(false);
  const [locateError, setLocateError] = useState<string | null>(null);
  const [rows, setRows] = useState<Row[]>([]);
  const [submitting, setSubmitting] = useState(false);

  const onResolve = async () => {
    const u = url.trim();
    if (!isDriveFolderUrl(u)) {
      setLocateError("Enter a Google Drive folder URL. A subscription follows an archive name in a folder, so a file link cannot be used.");
      return;
    }
    setLocateError(null);
    setResolving(true);
    try {
      const res = await gdriveResolve(u);
      const archives = newestByName(res.archives);
      if (archives.length === 0) {
        setLocateError("No .tar.gz archives found in that folder.");
        return;
      }
      setFolderUrl(u);
      setRows(archives.map((a) => ({ archive: a, selected: false, name: archiveStem(a.name) })));
      setStep("pick");
    } catch (e) {
      setLocateError(errorMessage(e));
    } finally {
      setResolving(false);
    }
  };

  const update = (id: string, change: Partial<Row>) =>
    setRows((prev) => prev.map((r) => (r.archive.id === id ? { ...r, ...change } : r)));

  const selected = rows.filter((r) => r.selected);
  const blank = selected.some((r) => r.name.trim() === "");

  const onSubscribe = async () => {
    if (selected.length === 0 || blank) return;
    setSubmitting(true);
    const results = await Promise.allSettled(
      selected.map((r) => addSubscription(folderUrl, r.archive.name, r.name.trim()))
    );
    const started = new Set<string>();
    const errors = new Map<string, string>();
    results.forEach((res, i) => {
      const row = selected[i];
      if (res.status === "fulfilled") {
        started.add(row.archive.id);
        onStarted(res.value, row.name.trim());
      } else {
        errors.set(row.archive.id, errorMessage(res.reason));
      }
    });
    if (errors.size === 0) {
      onClose();
      return;
    }
    // Keep the refused rows, with their errors, and every unpicked choice.
    setRows((prev) =>
      prev
        .filter((r) => !started.has(r.archive.id))
        .map((r) => ({ ...r, error: errors.get(r.archive.id) }))
    );
    setSubmitting(false);
  };

  const followedAs = (archiveName: string): string[] =>
    existing
      .filter((s) => s.archive_name === archiveName && folderUrl.includes(s.folder_id))
      .map((s) => s.name);

  return (
    <div className="p-modal app-modal" onClick={onClose} onKeyDown={onKeyDown}>
      <div
        className="p-modal__dialog sub-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        ref={dialogRef}
        onClick={(e) => e.stopPropagation()}
      >
        <header className="p-modal__header">
          <h2 className="p-modal__title" id={titleId}>
            Subscribe to Drive archives
          </h2>
          <button type="button" className="p-modal__close" aria-label="Close dialog" onClick={onClose}>
            Close
          </button>
        </header>

        {step === "locate" && (
          <form
            className="p-form p-form--stacked"
            onSubmit={(e) => {
              e.preventDefault();
              void onResolve();
            }}
          >
            <div className={["p-form__group", locateError ? "p-form-validation is-error" : ""].filter(Boolean).join(" ")}>
              <label htmlFor={urlId}>Drive folder URL</label>
              <input
                id={urlId}
                type="url"
                value={url}
                autoComplete="off"
                placeholder="https://drive.google.com/drive/folders/…"
                aria-describedby={`${urlId}-help`}
                onChange={(e) => setUrl(e.target.value)}
              />
              <p id={`${urlId}-help`} className={locateError ? "p-form-validation__message" : "p-form-help-text u-text--muted"}>
                {locateError ??
                  "The folder where the archives are published. Each subscription follows one archive name; when a newer archive with that name is uploaded, syncing replaces the base with it."}
              </p>
            </div>
            <footer className="p-modal__footer">
              <button type="button" className="p-button u-no-margin--bottom" onClick={onClose}>
                Cancel
              </button>
              <button type="submit" className="p-button--positive u-no-margin--bottom" disabled={resolving}>
                {resolving ? (
                  <>
                    <i className="p-icon--spinner u-animation--spin is-light" aria-hidden="true" /> Listing archives…
                  </>
                ) : (
                  "List archives"
                )}
              </button>
            </footer>
          </form>
        )}

        {step === "pick" && (
          <>
            <p className="u-text--muted p-text--small">
              Pick the archives to follow. Each becomes a read-only knowledge base under the name you
              give it; the name must not be in use.
            </p>
            <fieldset className="sub-pick">
              <legend className="u-off-screen">Archives to subscribe to</legend>
              {rows.map((r) => {
                const nameId = `${titleId}-name-${r.archive.id}`;
                const followed = followedAs(r.archive.name);
                return (
                  <div key={r.archive.id} className={["sub-pick__row", r.error ? "sub-pick__row--refused" : ""].filter(Boolean).join(" ")}>
                    <label className="p-checkbox sub-pick__check">
                      <input
                        type="checkbox"
                        className="p-checkbox__input"
                        checked={r.selected}
                        onChange={(e) => update(r.archive.id, { selected: e.target.checked })}
                      />
                      <span className="p-checkbox__label">{r.archive.name}</span>
                    </label>
                    <span className="u-text--muted p-text--small sub-pick__meta">
                      {r.archive.size >= 0 ? formatBytes(r.archive.size) : ""}
                      {r.archive.modified && (
                        <>
                          {" · "}
                          <time dateTime={r.archive.modified} title={absoluteTime(r.archive.modified)}>
                            {relativeTime(r.archive.modified)}
                          </time>
                        </>
                      )}
                      {followed.length > 0 && <> · Already subscribed as {followed.join(", ")}</>}
                    </span>
                    {r.selected && (
                      <div className={["p-form__group sub-pick__name", r.error || r.name.trim() === "" ? "p-form-validation is-error" : ""].filter(Boolean).join(" ")}>
                        <label htmlFor={nameId}>Knowledge base name</label>
                        <input
                          id={nameId}
                          type="text"
                          value={r.name}
                          autoComplete="off"
                          aria-invalid={Boolean(r.error) || r.name.trim() === ""}
                          aria-describedby={r.error ? `${nameId}-error` : undefined}
                          onChange={(e) => update(r.archive.id, { name: e.target.value, error: undefined })}
                        />
                        {r.error && (
                          <p id={`${nameId}-error`} className="p-form-validation__message" role="alert">
                            {r.error}
                          </p>
                        )}
                        {!r.error && r.name.trim() === "" && (
                          <p className="p-form-validation__message">Enter a name.</p>
                        )}
                      </div>
                    )}
                  </div>
                );
              })}
            </fieldset>
            <footer className="p-modal__footer">
              <button type="button" className="p-button--base u-no-margin--bottom" onClick={() => setStep("locate")}>
                ← Back
              </button>
              <button type="button" className="p-button u-no-margin--bottom" onClick={onClose}>
                Cancel
              </button>
              <button
                type="button"
                className="p-button--positive u-no-margin--bottom"
                disabled={submitting || selected.length === 0 || blank}
                onClick={() => void onSubscribe()}
              >
                {submitting ? (
                  <>
                    <i className="p-icon--spinner u-animation--spin is-light" aria-hidden="true" /> Subscribing…
                  </>
                ) : selected.length <= 1 ? (
                  "Subscribe"
                ) : (
                  `Subscribe to ${selected.length} archives`
                )}
              </button>
            </footer>
          </>
        )}
      </div>
    </div>
  );
}
