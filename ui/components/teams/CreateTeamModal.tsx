"use client";

import { useEffect, useId, useRef, useState } from "react";
import { errorMessage } from "@/lib/api/envelope";
import { createTeam } from "@/lib/api/teams";
import { TEAM_NAME, validateSubject } from "@/lib/access";
import { useModalDialog } from "@/lib/useModalDialog";

interface Props {
  // requireMaintainers is true for a local administrator, who has no OIDC
  // identity to become the team's maintainer.
  requireMaintainers: boolean;
  onCreated: (name: string) => void;
  onClose: () => void;
}

// splitSubjects reads a comma- or newline-separated subject list.
function splitSubjects(text: string): string[] {
  return text
    .split(/[\n,]/)
    .map((s) => s.trim())
    .filter(Boolean);
}

// CreateTeamModal creates a team. Without maintainers the caller becomes its
// maintainer; otherwise each listed subject does. Input is kept on error.
export default function CreateTeamModal({ requireMaintainers, onCreated, onClose }: Props) {
  const titleId = useId();
  const nameId = useId();
  const maintainersId = useId();
  const inputRef = useRef<HTMLInputElement>(null);
  const { dialogRef, onKeyDown } = useModalDialog(onClose);
  const [name, setName] = useState("");
  const [maintainers, setMaintainers] = useState("");
  const [nameError, setNameError] = useState<string | null>(null);
  const [maintainersError, setMaintainersError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    inputRef.current?.focus();
  }, []);

  const submit = async () => {
    const trimmed = name.trim();
    const subjects = splitSubjects(maintainers);
    setNameError(null);
    setMaintainersError(null);
    if (!TEAM_NAME.test(trimmed)) {
      setNameError("Use 2–63 lowercase letters, digits and hyphens; start with a letter or digit.");
      return;
    }
    if (requireMaintainers && subjects.length === 0) {
      setMaintainersError("Name at least one maintainer: you are signed in locally, with no identity to become one.");
      return;
    }
    for (const s of subjects) {
      const problem = validateSubject("maintainer", s);
      if (problem) {
        setMaintainersError(`${s}: ${problem}`);
        return;
      }
    }
    setBusy(true);
    try {
      await createTeam(trimmed, subjects);
      onCreated(trimmed);
    } catch (e) {
      setNameError(errorMessage(e));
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
            Create team
          </h2>
        </header>

        <form
          className="p-form p-form--stacked"
          onSubmit={(e) => {
            e.preventDefault();
            void submit();
          }}
        >
          <div className={["p-form__group", nameError ? "p-form-validation is-error" : ""].filter(Boolean).join(" ")}>
            <label htmlFor={nameId}>Name</label>
            <input
              id={nameId}
              ref={inputRef}
              type="text"
              className={nameError ? "p-form-validation__input" : ""}
              value={name}
              autoComplete="off"
              onChange={(e) => setName(e.target.value)}
            />
            {nameError && (
              <p className="p-form-validation__message" role="alert">
                {nameError}
              </p>
            )}
          </div>

          <div
            className={["p-form__group", maintainersError ? "p-form-validation is-error" : ""]
              .filter(Boolean)
              .join(" ")}
          >
            <label htmlFor={maintainersId}>
              Maintainers{requireMaintainers ? "" : " (optional)"}
            </label>
            <textarea
              id={maintainersId}
              rows={3}
              className={maintainersError ? "p-form-validation__input" : ""}
              value={maintainers}
              spellCheck={false}
              placeholder="group:rag-docs-leads"
              onChange={(e) => setMaintainers(e.target.value)}
            />
            {maintainersError ? (
              <p className="p-form-validation__message" role="alert">
                {maintainersError}
              </p>
            ) : (
              <p className="p-form-help-text">
                One per line or comma-separated: group:&lt;name&gt; or user:&lt;subject&gt;.
                {requireMaintainers ? "" : " Leave empty to become the maintainer yourself."}
              </p>
            )}
          </div>

          <footer className="p-modal__footer">
            <button type="button" className="p-button u-no-margin--bottom" onClick={onClose}>
              Cancel
            </button>
            <button type="submit" className="p-button--positive u-no-margin--bottom" disabled={busy}>
              {busy ? "Creating…" : "Create team"}
            </button>
          </footer>
        </form>
      </div>
    </div>
  );
}
