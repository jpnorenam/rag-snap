"use client";

import { useEffect, useId, useState } from "react";
import KapaSourcePicker from "@/components/common/KapaSourcePicker";
import { HealthChipSuffix } from "@/components/common/SourceHealthLabel";
import { SubscriptionChipSuffix } from "@/components/common/SubscriptionState";
import type { KnowledgeBase } from "@/lib/api/knowledge";
import { healthWarning } from "@/lib/baseWarnings";
import { sourceSummary, splitBases } from "@/lib/sourcePicker";
import { warnState } from "@/lib/subscriptionState";

// COLLAPSED_KEY remembers, per browser, whether the picker is collapsed. It is
// a convenience: without storage the picker simply starts expanded.
const COLLAPSED_KEY = "sourcePickerCollapsed";

interface Props {
  // bases are the knowledge bases to offer (null while loading).
  bases: KnowledgeBase[] | null;
  selected: string[];
  onToggle: (name: string) => void;
  // status is the knowledge store's reachability, shown in words.
  status?: "connected" | "unavailable" | "unknown";
  // empty is shown in the Custom sources row when there are no bases.
  empty?: React.ReactNode;
  // kapa adds the kapa.ai row.
  kapa?: { selected: string[]; onChange: (ids: string[]) => void; disabled?: boolean };
  // bar holds controls shown beside the toggle, e.g. the Results select.
  bar?: React.ReactNode;
  // hint follows the rows, e.g. "select at least one source".
  hint?: React.ReactNode;
  // collapsible adds the toggle and the summary (default true).
  collapsible?: boolean;
  disabled?: boolean;
}

// ChipRow is one labelled row of knowledge base chips.
function ChipRow({
  label,
  bases,
  selected,
  onToggle,
  disabled,
  children,
}: {
  label: string;
  bases: KnowledgeBase[];
  selected: string[];
  onToggle: (name: string) => void;
  disabled?: boolean;
  children?: React.ReactNode;
}) {
  const labelId = useId();
  return (
    <div className="source-picker__row">
      <span className="source-picker__label" id={labelId}>
        {label}
      </span>
      <div className="source-picker__chips" role="group" aria-labelledby={labelId}>
        {bases.map((b) => {
          const on = selected.includes(b.name);
          const state = warnState(b.subscription);
          const health = !b.subscription && !b.legacy ? healthWarning(b.name, b.source_health) : null;
          return (
            <button
              key={b.name}
              type="button"
              className={["p-chip", "u-no-margin--bottom", on ? "p-chip--positive" : ""].filter(Boolean).join(" ")}
              aria-pressed={on}
              disabled={disabled}
              onClick={() => onToggle(b.name)}
            >
              <span className="p-chip__value">{b.name}</span>
              {state && <SubscriptionChipSuffix state={state} />}
              {health && <HealthChipSuffix warning={health} />}
            </button>
          );
        })}
        {children}
      </div>
    </div>
  );
}

// SourcePicker selects what chat, search and answer draw on, in labelled
// rows: Custom sources (bases built here), Google Drive (subscribed bases)
// and kapa.ai. A bar above them shows the knowledge store's status and a
// summary of the selection, and collapses the rows so they do not take up the
// screen once chosen.
export default function SourcePicker({
  bases,
  selected,
  onToggle,
  status = "unknown",
  empty,
  kapa,
  bar,
  hint,
  collapsible = true,
  disabled,
}: Props) {
  const rowsId = useId();
  const [collapsed, setCollapsed] = useState(false);

  useEffect(() => {
    if (!collapsible) return;
    try {
      setCollapsed(localStorage.getItem(COLLAPSED_KEY) === "true");
    } catch {
      // Storage unavailable: start expanded.
    }
  }, [collapsible]);

  const toggleCollapsed = () => {
    setCollapsed((c) => {
      try {
        localStorage.setItem(COLLAPSED_KEY, String(!c));
      } catch {
        // Not remembered; the toggle still works.
      }
      return !c;
    });
  };

  const { custom, drive } = splitBases(bases ?? []);
  const summary = sourceSummary(selected, bases ?? [], kapa?.selected.length ?? 0);
  const showRows = !collapsible || !collapsed;

  return (
    <section className="source-picker" aria-label="Sources">
      {(collapsible || bar || status !== "unknown") && (
        <div className="source-picker__bar">
          {collapsible && (
            <button
              type="button"
              className="p-button--base u-no-margin--bottom source-picker__toggle"
              aria-expanded={showRows}
              aria-controls={rowsId}
              onClick={toggleCollapsed}
            >
              <i className={showRows ? "p-icon--chevron-up" : "p-icon--chevron-down"} aria-hidden="true" />
              <span>Sources</span>
            </button>
          )}
          {status !== "unknown" && (
            <span className="source-picker__status">
              <span className={["app-status-dot", status === "connected" ? "is-connected" : "is-error"].join(" ")} />
              {status === "connected" ? "Connected" : "Knowledge store unavailable"}
            </span>
          )}
          {kapa && (
            <span className="source-picker__status">
              <span className={["app-status-dot", kapa.selected.length > 0 ? "is-connected" : ""].filter(Boolean).join(" ")} />
              {kapa.selected.length > 0 ? "kapa.ai active" : "kapa.ai not queried"}
            </span>
          )}
          {collapsible && (
            <span className="source-picker__summary" aria-live="polite">
              {summary}
            </span>
          )}
          {bar && <div className="source-picker__extra">{bar}</div>}
        </div>
      )}

      {showRows && (
        <div className="source-picker__rows" id={rowsId}>
          <ChipRow label="Custom sources" bases={custom} selected={selected} onToggle={onToggle} disabled={disabled}>
            {custom.length === 0 && empty}
          </ChipRow>
          {drive.length > 0 && (
            <ChipRow label="Google Drive" bases={drive} selected={selected} onToggle={onToggle} disabled={disabled} />
          )}
          {kapa && (
            <KapaSourcePicker
              selected={kapa.selected}
              onChange={kapa.onChange}
              disabled={kapa.disabled}
              label="kapa.ai"
              hideNoneHint
            />
          )}
        </div>
      )}
      {hint}
    </section>
  );
}
