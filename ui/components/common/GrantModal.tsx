"use client";

import { useId, useState } from "react";
import { errorMessage } from "@/lib/api/envelope";
import type { Grant } from "@/lib/api/teams";
import { RELATION_LABEL, relationName, subjectHint, validateSubject } from "@/lib/access";
import { useModalDialog } from "@/lib/useModalDialog";

interface Props {
  // title names what is granted on, e.g. "Grant access to docs".
  title: string;
  // relations the dialog offers, in order; the first is preselected.
  relations: string[];
  onSubmit: (grant: Grant) => Promise<void>;
  onGranted: (grant: Grant) => void;
  onClose: () => void;
}

// GrantModal adds one grant: a relation and a subject in grant syntax
// (group:<name>, user:<subject>, team:<team>, *). The subject is checked
// against the relation before submit; the daemon validates it again. On error
// the dialog stays open with the input kept.
export default function GrantModal({ title, relations, onSubmit, onGranted, onClose }: Props) {
  const titleId = useId();
  const relationId = useId();
  const subjectId = useId();
  const { dialogRef, onKeyDown } = useModalDialog(onClose);
  const [relation, setRelation] = useState(relations[0] ?? "");
  const [subject, setSubject] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const submit = async () => {
    const problem = validateSubject(relation, subject);
    if (problem) {
      setError(problem);
      return;
    }
    const grant = { relation, subject: subject.trim() };
    setError(null);
    setBusy(true);
    try {
      await onSubmit(grant);
      onGranted(grant);
    } catch (e) {
      setError(errorMessage(e));
      setBusy(false);
    }
  };

  const allows = RELATION_LABEL[relation]?.allows;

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
            {title}
          </h2>
        </header>

        <form
          className="p-form p-form--stacked"
          onSubmit={(e) => {
            e.preventDefault();
            void submit();
          }}
        >
          <div className="p-form__group">
            <label htmlFor={relationId}>Role</label>
            <select
              id={relationId}
              value={relation}
              onChange={(e) => {
                setRelation(e.target.value);
                setError(null);
              }}
            >
              {relations.map((r) => (
                <option key={r} value={r}>
                  {relationName(r)}
                </option>
              ))}
            </select>
            {allows && <p className="p-form-help-text">A {relationName(relation).toLowerCase()} {allows}.</p>}
          </div>

          <div className={["p-form__group", error ? "p-form-validation is-error" : ""].filter(Boolean).join(" ")}>
            <label htmlFor={subjectId}>Subject</label>
            <input
              id={subjectId}
              type="text"
              className={error ? "p-form-validation__input" : ""}
              value={subject}
              autoComplete="off"
              spellCheck={false}
              placeholder="group:rag-docs"
              onChange={(e) => setSubject(e.target.value)}
            />
            {error ? (
              <p className="p-form-validation__message" role="alert">
                {error}
              </p>
            ) : (
              <p className="p-form-help-text">Use {subjectHint(relation)}.</p>
            )}
          </div>

          <footer className="p-modal__footer">
            <button type="button" className="p-button u-no-margin--bottom" onClick={onClose}>
              Cancel
            </button>
            <button type="submit" className="p-button--positive u-no-margin--bottom" disabled={busy}>
              {busy ? "Granting…" : "Grant role"}
            </button>
          </footer>
        </form>
      </div>
    </div>
  );
}
