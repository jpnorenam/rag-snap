"use client";

import { useEffect, useId, useRef, useState } from "react";
import { errorMessage } from "@/lib/api/envelope";
import { createKnowledge } from "@/lib/api/knowledge";
import { useAccess } from "@/lib/useAccess";
import { useModalDialog } from "@/lib/useModalDialog";
import TeamSelect from "@/components/common/TeamSelect";

interface Props {
  onCreated: (name: string) => void;
  onClose: () => void;
}

// NAME_PATTERN is a cheap client-side guard mirroring the daemon's naming rules
// (lowercase letters, digits, and hyphens). The daemon remains the authority.
const NAME_PATTERN = /^[a-z0-9][a-z0-9-]*$/;

// LABEL_PATTERN mirrors the daemon's knowledge-label format.
const LABEL_PATTERN = /^[a-z0-9][a-z0-9-]{0,31}$/;

// CreateKbModal is the create-knowledge-base dialog: a validated name field
// plus an optional default knowledge label. On error it keeps the modal open
// with the entered values preserved.
export default function CreateKbModal({ onCreated, onClose }: Props) {
  const titleId = useId();
  const inputId = useId();
  const labelId = useId();
  const inputRef = useRef<HTMLInputElement>(null);
  const { dialogRef, onKeyDown } = useModalDialog(onClose);
  const [name, setName] = useState("");
  const [label, setLabel] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [labelError, setLabelError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const access = useAccess();
  const [team, setTeam] = useState("");
  const [teamError, setTeamError] = useState<string | null>(null);
  const [teamAvailable, setTeamAvailable] = useState(true);
  const admin = access.capabilities.admin;

  useEffect(() => {
    inputRef.current?.focus();
  }, []);

  const submit = async () => {
    const trimmed = name.trim();
    const trimmedLabel = label.trim();
    setError(null);
    setLabelError(null);
    setTeamError(null);
    if (access.teams && !admin && !team) {
      setTeamError("Choose the team that will own the knowledge base.");
      return;
    }
    if (!NAME_PATTERN.test(trimmed)) {
      setError("Use lowercase letters, digits, and hyphens; start with a letter or digit.");
      return;
    }
    if (trimmedLabel && !LABEL_PATTERN.test(trimmedLabel)) {
      setLabelError(
        "Use lowercase letters, digits, and hyphens; start with a letter or digit (max 32 characters)."
      );
      return;
    }
    setBusy(true);
    try {
      await createKnowledge(trimmed, trimmedLabel || undefined, access.teams ? team : undefined);
      onCreated(trimmed);
    } catch (e) {
      // Keep the modal open with the entered values intact.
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
            Create knowledge base
          </h2>
        </header>

        <form
          className="p-form p-form--stacked"
          onSubmit={(e) => {
            e.preventDefault();
            void submit();
          }}
        >
          <div className={`p-form__group ${error ? "p-form-validation is-error" : ""}`}>
            <label htmlFor={inputId}>Name</label>
            <input
              id={inputId}
              ref={inputRef}
              type="text"
              className={error ? "p-form-validation__input" : ""}
              value={name}
              autoComplete="off"
              onChange={(e) => setName(e.target.value)}
            />
            {error && <p className="p-form-validation__message">{error}</p>}
          </div>

          <div className={`p-form__group ${labelError ? "p-form-validation is-error" : ""}`}>
            <label htmlFor={labelId}>Default label (optional)</label>
            <input
              id={labelId}
              type="text"
              className={labelError ? "p-form-validation__input" : ""}
              value={label}
              autoComplete="off"
              placeholder="canonical"
              onChange={(e) => setLabel(e.target.value)}
            />
            {labelError ? (
              <p className="p-form-validation__message">{labelError}</p>
            ) : (
              <p className="p-form-help-text">
                Knowledge label sources inherit at ingest. Reference it in your prompts to
                prioritize this base&rsquo;s content.
              </p>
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

          <footer className="p-modal__footer">
            <button type="button" className="p-button u-no-margin--bottom" onClick={onClose}>
              Cancel
            </button>
            <button
              type="submit"
              className="p-button--positive u-no-margin--bottom"
              disabled={busy || !teamAvailable}
            >
              {busy ? "Creating…" : "Create"}
            </button>
          </footer>
        </form>
      </div>
    </div>
  );
}
