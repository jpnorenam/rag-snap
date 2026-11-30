"use client";

import Link from "next/link";
import { baseHref, healthLineText, type BaseWarning } from "@/lib/baseWarnings";
import { knowledgeTabHref } from "@/lib/knowledgeTabs";
import { absoluteTime } from "@/lib/relativeTime";

interface Props {
  warnings: BaseWarning[];
  // what the screen produces from the bases: "answers" or "results".
  output: "answers" | "results";
}

// SyncedOn renders a last sync date, or says there was none.
function SyncedOn({ value }: { value?: string }) {
  if (!value) return <>no earlier version</>;
  return (
    <>
      the version synced on <time dateTime={value}>{absoluteTime(value)}</time>
    </>
  );
}

// bannerTitle names what the banner is about: one base's problem, or several.
function bannerTitle(warnings: BaseWarning[]): string {
  if (warnings.length > 1) return "Some selected knowledge bases are not up to date";
  const w = warnings[0];
  if (w.kind === "health") return `“${w.name}” has sources that need attention`;
  return w.state === "syncing" ? `“${w.name}” is being updated` : `The last update of “${w.name}” failed`;
}

// KnowledgeWarningBanner is the one caution banner a screen shows for its
// selected bases: those whose Drive subscription is syncing or failed to sync
// (with the version its output still comes from, failures linking to the
// Drive tab), then those with stale, update-available or failed sources
// (with their counts, linking to the base). It is a status, not an alert: the
// bases still work.
export default function KnowledgeWarningBanner({ warnings, output }: Props) {
  if (warnings.length === 0) return null;
  const failed = warnings.some((w) => w.kind === "sync" && w.state === "failed");
  return (
    <div className="p-notification--caution knowledge-warnings" role="status">
      <div className="p-notification__content">
        <h3 className="p-notification__title">{bannerTitle(warnings)}</h3>
        <ul className="p-notification__message knowledge-warnings__list">
          {warnings.map((w) => (
            <li key={w.name}>
              {w.kind === "health" ? (
                <>
                  “{w.name}”: {healthLineText(w)}. <Link href={baseHref(w.name)}>Review “{w.name}”</Link>
                </>
              ) : w.state === "syncing" ? (
                <>
                  “{w.name}” is syncing: {output} use <SyncedOn value={w.syncedAt} /> until the update
                  finishes.
                </>
              ) : (
                <>
                  “{w.name}” failed to sync: {output} come from <SyncedOn value={w.syncedAt} />.
                </>
              )}
            </li>
          ))}
        </ul>
        {failed && (
          <p className="p-notification__message">
            <Link href={knowledgeTabHref("drive")}>See the error and retry on the Google Drive tab</Link>.
          </p>
        )}
      </div>
    </div>
  );
}
