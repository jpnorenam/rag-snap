"use client";

import { useId, useState } from "react";
import RepoTokenSelect from "@/components/knowledge/RepoTokenSelect";
import { errorMessage } from "@/lib/api/envelope";
import { setRepoIngestToken, type RepoIngest } from "@/lib/api/knowledge";
import { useModalDialog } from "@/lib/useModalDialog";

interface Props {
  name: string;
  ingest: RepoIngest;
  onSaved: (label: string) => void;
  onClose: () => void;
}

// RepoIngestTokenModal changes which stored token a repository ingest is
// checked and refreshed with, without re-ingesting it. A failed save keeps
// the modal open with the choice.
export default function RepoIngestTokenModal({ name, ingest, onSaved, onClose }: Props) {
  const titleId = useId();
  const selectId = useId();
  const { dialogRef, onKeyDown } = useModalDialog(onClose);
  const [label, setLabel] = useState(ingest.token_label ?? "");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const submit = async () => {
    setError(null);
    setBusy(true);
    try {
      await setRepoIngestToken(name, ingest.group_id, label);
      onSaved(label);
    } catch (e) {
      setError(errorMessage(e));
      setBusy(false);
    }
  };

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
            Repository token
          </h2>
        </header>
        <form
          className="p-form p-form--stacked"
          onSubmit={(e) => {
            e.preventDefault();
            void submit();
          }}
        >
          <p className="u-text--muted">
            The token <strong>{ingest.origin.location}</strong> is read with when it is checked or
            refreshed. Nothing is re-ingested.
          </p>
          <div className={`p-form__group ${error ? "p-form-validation is-error" : ""}`}>
            <label htmlFor={selectId}>Token</label>
            <RepoTokenSelect id={selectId} forge={ingest.origin.kind} value={label} onChange={setLabel} disabled={busy} />
            {error && (
              <p className="p-form-validation__message" role="alert">
                {error}
              </p>
            )}
          </div>
          <footer className="p-modal__footer">
            <button type="button" className="p-button u-no-margin--bottom" onClick={onClose}>
              Cancel
            </button>
            <button type="submit" className="p-button--positive u-no-margin--bottom" disabled={busy}>
              {busy ? "Saving…" : "Save token"}
            </button>
          </footer>
        </form>
      </div>
    </div>
  );
}
