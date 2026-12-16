"use client";

import { useId, useState } from "react";
import FileDropzone from "@/components/knowledge/FileDropzone";
import GdriveImport from "@/components/knowledge/GdriveImport";
import { errorMessage } from "@/lib/api/envelope";
import type { OperationView } from "@/lib/api/operations";
import { importKnowledge } from "@/lib/api/knowledge";
import { useAccess } from "@/lib/useAccess";
import { useModalDialog } from "@/lib/useModalDialog";
import TeamSelect from "@/components/common/TeamSelect";

interface Props {
  onStarted: (op: OperationView) => void;
  onClose: () => void;
}

type Source = "file" | "gdrive";

// ImportModal restores a knowledge base from an archive. The source is chosen
// between a local file upload and Google Drive; the file path uploads a
// previously exported archive with an optional target name and force-overwrite.
export default function ImportModal({ onStarted, onClose }: Props) {
  const titleId = useId();
  const nameId = useId();
  const forceId = useId();
  const { dialogRef, onKeyDown } = useModalDialog(onClose);
  const [source, setSource] = useState<Source>("file");
  // The Drive connection is shared by the whole instance, so the daemon serves
  // it only to administrators when the caller is an OIDC principal. Local
  // callers are always administrators.
  const access = useAccess();
  const driveAllowed = access.identity ? access.identity.admin : true;
  const admin = access.capabilities.admin;
  const [team, setTeam] = useState("");
  const [teamError, setTeamError] = useState<string | null>(null);
  const [teamAvailable, setTeamAvailable] = useState(true);
  const [nameError, setNameError] = useState<string | null>(null);
  const [archive, setArchive] = useState<File | null>(null);
  const [name, setName] = useState("");
  const [force, setForce] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const submit = async () => {
    if (!archive) {
      setError("Choose an exported archive to import.");
      return;
    }
    setTeamError(null);
    setNameError(null);
    // With teams, the name is reserved for its team before the archive is
    // read, so it must be given whenever a team is involved.
    if (access.teams && !admin && !team) {
      setTeamError("Choose the team that will own the knowledge base.");
      return;
    }
    if (access.teams && team && !name.trim()) {
      setNameError("Enter the name to import under: it is reserved for the team before the import starts.");
      return;
    }
    setBusy(true);
    setError(null);
    try {
      onStarted(await importKnowledge(archive, name.trim(), force, access.teams ? team : undefined));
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
            Import knowledge base
          </h2>
        </header>

        <div className="p-form__group" role="radiogroup" aria-label="Import source">
          <div className="kb-ingest__tabs">
            <label className="p-radio kb-ingest__tab">
              <input
                type="radio"
                className="p-radio__input"
                name="import-source"
                checked={source === "file"}
                onChange={() => setSource("file")}
              />
              <span className="p-radio__label">From file</span>
            </label>
            <label className="p-radio kb-ingest__tab">
              <input
                type="radio"
                className="p-radio__input"
                name="import-source"
                checked={source === "gdrive"}
                disabled={!driveAllowed}
                onChange={() => setSource("gdrive")}
              />
              <span className="p-radio__label">From Google Drive</span>
            </label>
          </div>
          {!driveAllowed && (
            <div className="p-notification--information">
              <div className="p-notification__content">
                <p className="p-notification__message">
                  Google Drive import is available to administrators only, because the Drive
                  connection is shared by the whole instance. Import from a file instead.
                </p>
              </div>
            </div>
          )}
        </div>

        {source === "file" ? (
          <form
            className="p-form p-form--stacked"
            onSubmit={(e) => {
              e.preventDefault();
              void submit();
            }}
          >
            <div className={`p-form__group ${error ? "p-form-validation is-error" : ""}`}>
              <FileDropzone
                accept=".tar.gz,.tgz"
                label="Exported archive"
                hint="Drop a .tar.gz archive here, or click to choose one."
                file={archive}
                onFile={(f) => setArchive(f)}
              />
              {error && <p className="p-form-validation__message">{error}</p>}
            </div>

            <div className={["p-form__group", nameError ? "p-form-validation is-error" : ""].filter(Boolean).join(" ")}>
              <label htmlFor={nameId}>{access.teams && team ? "Target name" : "Target name (optional)"}</label>
              <input
                id={nameId}
                type="text"
                className={nameError ? "p-form-validation__input" : ""}
                value={name}
                autoComplete="off"
                onChange={(e) => setName(e.target.value)}
              />
              {nameError ? (
                <p className="p-form-validation__message">{nameError}</p>
              ) : (
                <p className="p-form-help-text">Defaults to the name recorded in the archive.</p>
              )}
            </div>

            {access.teams && (
              <TeamSelect
                value={team}
                onChange={setTeam}
                admin={admin}
                error={teamError}
                onAvailable={setTeamAvailable}
              />
            )}

            <div className="p-form__group">
              <label className="p-checkbox">
                <input
                  type="checkbox"
                  className="p-checkbox__input"
                  id={forceId}
                  checked={force}
                  onChange={(e) => setForce(e.target.checked)}
                />
                <span className="p-checkbox__label">Overwrite an existing knowledge base</span>
              </label>
              {force && (
                <p className="p-form-help-text u-text--muted">
                  A base with the same name will be replaced. This cannot be undone.
                </p>
              )}
            </div>

            <footer className="p-modal__footer">
              <button type="button" className="p-button u-no-margin--bottom" onClick={onClose}>
                Cancel
              </button>
              <button
                type="submit"
                className="p-button--positive u-no-margin--bottom"
                disabled={busy || !teamAvailable}
              >
                {busy ? "Starting…" : "Import"}
              </button>
            </footer>
          </form>
        ) : (
          <GdriveImport onStarted={onStarted} onClose={onClose} />
        )}
      </div>
    </div>
  );
}
