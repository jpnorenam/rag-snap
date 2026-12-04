"use client";

import { useId, useState } from "react";
import RepoTokenSelect from "@/components/knowledge/RepoTokenSelect";
import { errorMessage } from "@/lib/api/envelope";
import { setRepoIngestToken, setRepoTokenDefault, type RepoIngest, type RepoToken } from "@/lib/api/knowledge";
import { NO_TOKEN, forgeText } from "@/lib/repoTokens";
import { useModalDialog } from "@/lib/useModalDialog";

interface Props {
  name: string;
  ingest: RepoIngest;
  onSaved: (label: string) => void;
  onClose: () => void;
}

// RepoIngestTokenModal changes which stored token a repository ingest is
// checked and refreshed with, without re-ingesting it, and can make a chosen
// token its forge's default. A failed save keeps the modal open with the
// choice.
export default function RepoIngestTokenModal({ name, ingest, onSaved, onClose }: Props) {
  const titleId = useId();
  const selectId = useId();
  const { dialogRef, onKeyDown } = useModalDialog(onClose);
  const defaultId = useId();
  const [label, setLabel] = useState(ingest.token_label ?? "");
  const [tokens, setTokens] = useState<RepoToken[]>([]);
  const [makeDefault, setMakeDefault] = useState(false);
  const forge = ingest.origin.kind;
  const chosen = tokens.find((t) => t.label === label);
  // A stored token that is not yet its forge's default can be made it.
  const canMakeDefault = label !== "" && label !== NO_TOKEN && !!chosen && !chosen.default;
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const submit = async () => {
    setError(null);
    setBusy(true);
    try {
      if (canMakeDefault && makeDefault) await setRepoTokenDefault(forge, label);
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
            <RepoTokenSelect
              id={selectId}
              forge={forge}
              value={label}
              onChange={setLabel}
              onTokens={setTokens}
              disabled={busy}
            />
            {error && (
              <p className="p-form-validation__message" role="alert">
                {error}
              </p>
            )}
          </div>
          {canMakeDefault && (
            <div className="p-form__group">
              <label className="p-checkbox">
                <input
                  type="checkbox"
                  className="p-checkbox__input"
                  id={defaultId}
                  checked={makeDefault}
                  onChange={(e) => setMakeDefault(e.target.checked)}
                  disabled={busy}
                />
                <span className="p-checkbox__label">
                  Also make <strong>{label}</strong> the default {forgeText(forge)} token
                </span>
              </label>
              <p className="p-form-help-text">
                Repositories with the default token chosen are then read with it, where it may be
                sent. Clear it with <code>rag-cli.rag k token default --clear --{forge}</code>.
              </p>
            </div>
          )}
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
