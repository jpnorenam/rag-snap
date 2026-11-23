"use client";

import Link from "next/link";
import { knowledgeTabHref } from "@/lib/knowledgeTabs";
import { absoluteTime } from "@/lib/relativeTime";
import type { BaseWarning } from "@/lib/subscriptionState";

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

// SubscriptionBanner is the one caution banner a screen shows when selected
// subscribed bases are syncing or their last sync failed: it names each base
// and the version its output still comes from, and links failures to the
// Drive tab. It is a status, not an alert: the bases still work.
export default function SubscriptionBanner({ warnings, output }: Props) {
  if (warnings.length === 0) return null;
  const failed = warnings.some((w) => w.state === "failed");
  const title =
    warnings.length === 1
      ? warnings[0].state === "syncing"
        ? `“${warnings[0].name}” is being updated`
        : `The last update of “${warnings[0].name}” failed`
      : "Some selected knowledge bases are not up to date";
  return (
    <div className="p-notification--caution sub-banner" role="status">
      <div className="p-notification__content">
        <h3 className="p-notification__title">{title}</h3>
        <ul className="p-notification__message sub-banner__list">
          {warnings.map((w) => (
            <li key={w.name}>
              {w.state === "syncing" ? (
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
