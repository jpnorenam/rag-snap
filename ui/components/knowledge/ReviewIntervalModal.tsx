"use client";

import { useEffect, useId, useRef, useState } from "react";
import { errorMessage } from "@/lib/api/envelope";
import { setReviewInterval, type BaseHealth } from "@/lib/api/knowledge";
import { parseIntervalInput } from "@/lib/sourceHealth";
import { useModalDialog } from "@/lib/useModalDialog";

interface Props {
  name: string;
  current: Pick<BaseHealth, "review_interval_days" | "interval_overridden">;
  onSaved: () => void;
  onClose: () => void;
}

// ReviewIntervalModal sets how many days a base's sources stay fresh, or
// returns the base to the knowledge.review.days default. An invalid number is
// shown beside the field and never sent; a failed save keeps the modal open
// with the entered value.
export default function ReviewIntervalModal({ name, current, onSaved, onClose }: Props) {
  const titleId = useId();
  const ownId = useId();
  const defaultId = useId();
  const daysId = useId();
  const inputRef = useRef<HTMLInputElement>(null);
  const { dialogRef, onKeyDown } = useModalDialog(onClose);
  const [useOwn, setUseOwn] = useState(current.interval_overridden);
  const [days, setDays] = useState(String(current.review_interval_days));
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (useOwn) {
      inputRef.current?.focus();
      inputRef.current?.select();
    }
  }, [useOwn]);

  const submit = async () => {
    setError(null);
    let value: number | null = null;
    if (useOwn) {
      const parsed = parseIntervalInput(days);
      if ("error" in parsed) {
        setError(parsed.error);
        return;
      }
      value = parsed.days;
    }
    setBusy(true);
    try {
      await setReviewInterval(name, value);
      onSaved();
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
            Review interval
          </h2>
        </header>

        <form
          className="p-form p-form--stacked"
          // The range is checked here, so the error shows in the form's own
          // validation style rather than as a browser tooltip.
          noValidate
          onSubmit={(e) => {
            e.preventDefault();
            void submit();
          }}
        >
          <p className="u-text--muted">
            How many days a source in <strong>{name}</strong> stays fresh before it needs review. A
            source is aging in the last quarter of the interval and stale after it.
          </p>
          <fieldset className="review-interval">
            <legend className="u-off-screen">Interval for {name}</legend>
            <label className="p-radio" htmlFor={ownId}>
              <input
                type="radio"
                className="p-radio__input"
                id={ownId}
                name="review-interval"
                checked={useOwn}
                onChange={() => setUseOwn(true)}
              />
              <span className="p-radio__label">Set an interval for this base</span>
            </label>
            <div className={`p-form__group review-interval__days ${error && useOwn ? "p-form-validation is-error" : ""}`}>
              <label htmlFor={daysId}>Days</label>
              <input
                id={daysId}
                ref={inputRef}
                type="number"
                inputMode="numeric"
                min={1}
                max={3650}
                step={1}
                className={error && useOwn ? "p-form-validation__input" : ""}
                value={days}
                disabled={!useOwn}
                onChange={(e) => setDays(e.target.value)}
              />
              {error && useOwn && <p className="p-form-validation__message">{error}</p>}
            </div>
            <label className="p-radio" htmlFor={defaultId}>
              <input
                type="radio"
                className="p-radio__input"
                id={defaultId}
                name="review-interval"
                checked={!useOwn}
                onChange={() => setUseOwn(false)}
              />
              <span className="p-radio__label">Use the default</span>
            </label>
            <p className="p-form-help-text u-text--muted review-interval__help">
              The default is the <code>knowledge.review.days</code> setting (30 days unless changed on
              the Status page).
            </p>
          </fieldset>
          {error && !useOwn && (
            <div className="p-notification--negative" role="alert">
              <div className="p-notification__content">
                <p className="p-notification__message">{error}</p>
              </div>
            </div>
          )}

          <footer className="p-modal__footer">
            <button type="button" className="p-button u-no-margin--bottom" onClick={onClose}>
              Cancel
            </button>
            <button type="submit" className="p-button--positive u-no-margin--bottom" disabled={busy}>
              {busy ? "Saving…" : "Save interval"}
            </button>
          </footer>
        </form>
      </div>
    </div>
  );
}
