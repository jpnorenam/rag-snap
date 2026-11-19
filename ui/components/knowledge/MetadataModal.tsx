"use client";

import { useId, type ReactNode } from "react";
import type { SourceMetadata } from "@/lib/api/knowledge";
import { absoluteTime, relativeTime } from "@/lib/relativeTime";
import {
  isRepoOrigin,
  originKindLabel,
  reviewIntervalText,
  splitRepoLocation,
  verifiedText,
} from "@/lib/kbState";
import { useModalDialog } from "@/lib/useModalDialog";

interface Props {
  source: SourceMetadata;
  onClose: () => void;
}

// Fact is one row of a section: a label and its value. Rows whose value is
// empty are left out; every recorded field also appears in the raw JSON.
interface Fact {
  label: string;
  value: ReactNode;
}

// SOURCE_FIELDS lists the extraction fields, in reading order.
const SOURCE_FIELDS: { key: keyof SourceMetadata; label: string }[] = [
  { key: "source_id", label: "Source ID" },
  { key: "title", label: "Title" },
  { key: "file_name", label: "File name" },
  { key: "content_type", label: "Content type" },
  { key: "author", label: "Author" },
  { key: "language", label: "Language" },
  { key: "label", label: "Label" },
  { key: "status", label: "Status" },
  { key: "chunk_count", label: "Chunks" },
  { key: "content_length", label: "Content length" },
];

function present(v: unknown): boolean {
  return v !== undefined && v !== null && v !== "";
}

// When renders a stored time absolutely, with how long ago it was.
function When({ at }: { at: string }) {
  const ago = relativeTime(at);
  return (
    <>
      {absoluteTime(at)}
      {ago && <span className="u-text--muted"> ({ago})</span>}
    </>
  );
}

function originFacts(src: SourceMetadata): Fact[] {
  const origin = src.origin;
  const facts: Fact[] = [{ label: "Kind", value: originKindLabel(origin) }];
  if (!origin?.location) return facts;
  if (isRepoOrigin(origin)) {
    const { repository, path } = splitRepoLocation(origin.location);
    facts.push({ label: "Repository", value: repository });
    if (path) facts.push({ label: "Path", value: path });
    if (origin.version) facts.push({ label: "Blob hash", value: <code>{origin.version}</code> });
    if (origin.group_id) facts.push({ label: "Repository ingest", value: <code>{origin.group_id}</code> });
  } else if (origin.kind === "url") {
    facts.push({
      label: "URL",
      value: (
        <a href={origin.location} target="_blank" rel="noopener noreferrer">
          {origin.location}
        </a>
      ),
    });
  } else {
    facts.push({ label: "File", value: origin.location });
  }
  return facts;
}

function freshnessFacts(src: SourceMetadata): Fact[] {
  const facts: Fact[] = [];
  if (src.ingested_at) facts.push({ label: "First ingested", value: <When at={src.ingested_at} /> });
  if (src.last_checked_at) facts.push({ label: "Last checked", value: <When at={src.last_checked_at} /> });
  if (src.last_changed_at) facts.push({ label: "Last changed", value: <When at={src.last_changed_at} /> });
  facts.push({ label: "Last verified", value: verifiedText(src, absoluteTime) });
  facts.push({ label: "Review interval", value: reviewIntervalText(src.review_interval_days) });
  if (src.description) {
    const by = src.description_source === "ai" ? " (generated)" : "";
    facts.push({ label: "Description", value: `${src.description}${by}` });
  }
  return facts;
}

function Section({ title, facts }: { title: string; facts: Fact[] }) {
  if (facts.length === 0) return null;
  return (
    <>
      <h3 className="kb-meta__section">{title}</h3>
      <dl className="kb-meta__list">
        {facts.map(({ label, value }) => (
          <div className="kb-meta__row" key={label}>
            <dt className="u-text--muted">{label}</dt>
            <dd>{value}</dd>
          </div>
        ))}
      </dl>
    </>
  );
}

// MetadataModal renders a source's stored record in three fact lists (the
// extracted source, where it came from, and its freshness and review fields)
// plus the raw JSON in a copyable block (parity with `k metadata`).
export default function MetadataModal({ source, onClose }: Props) {
  const titleId = useId();
  const { dialogRef, onKeyDown } = useModalDialog(onClose);

  const sourceFacts: Fact[] = SOURCE_FIELDS.filter(({ key }) => present(source[key])).map(({ key, label }) => ({
    label,
    value: String(source[key]),
  }));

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
            Source metadata
          </h2>
        </header>

        <Section title="Source" facts={sourceFacts} />
        <Section title="Origin" facts={originFacts(source)} />
        <Section title="Freshness and review" facts={freshnessFacts(source)} />

        <p className="u-text--muted p-text--small u-no-margin--bottom">Raw JSON</p>
        <div className="p-code-snippet">
          <pre className="p-code-snippet__block">
            <code>{JSON.stringify(source, null, 2)}</code>
          </pre>
        </div>

        <footer className="p-modal__footer">
          <button type="button" className="p-button u-no-margin--bottom" onClick={onClose}>
            Close
          </button>
        </footer>
      </div>
    </div>
  );
}
