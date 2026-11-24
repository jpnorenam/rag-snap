"use client";

import Link from "next/link";
import SourceHealthLabel from "@/components/common/SourceHealthLabel";
import { SubscriptionStateLabel } from "@/components/common/SubscriptionState";
import Spinner from "@/components/common/Spinner";
import type { HealthCounts } from "@/lib/api/knowledge";
import type { SubscriptionState } from "@/lib/api/subscriptions";
import { knowledgeTabHref } from "@/lib/knowledgeTabs";
import { HEALTH_STATES, type KnowledgeHealthSummary } from "@/lib/sourceHealth";

interface Props {
  summary: KnowledgeHealthSummary | null;
  error: string | null;
  onRetry: () => void;
}

const SYNC_STATES: readonly SubscriptionState[] = ["synced", "syncing", "failed"];

// HealthCountList lists the non-zero states of a count, each as its label
// and number, linking to the tab where they can be acted on.
function HealthCountList({ counts, href, unit }: { counts: HealthCounts; href: string; unit: string }) {
  const shown = HEALTH_STATES.filter((s) => counts[s] > 0);
  if (shown.length === 0) return <span className="u-text--muted">None</span>;
  return (
    <ul className="knowledge-health__counts">
      {shown.map((s) => (
        <li key={s}>
          <Link href={href} className="knowledge-health__count" aria-label={`${counts[s]} ${s} ${unit}`}>
            <SourceHealthLabel state={s} />
            <span className="knowledge-health__number">{counts[s]}</span>
          </Link>
        </li>
      ))}
    </ul>
  );
}

// KnowledgeHealthCard summarises knowledge health on the Status page: custom
// bases by their worst state, their sources per state, and Google Drive
// subscriptions by sync state. Each count links to the Knowledge tab where it
// can be dealt with. It refreshes with the rest of the page.
export default function KnowledgeHealthCard({ summary, error, onRetry }: Props) {
  if (error) {
    return (
      <div className="p-notification--negative" role="alert">
        <div className="p-notification__content">
          <p className="p-notification__message">{error}</p>
          <button type="button" className="p-button u-no-margin--bottom" onClick={onRetry}>
            Retry
          </button>
        </div>
      </div>
    );
  }
  if (!summary) return <Spinner label="Checking knowledge bases…" />;

  const subscriptions = SYNC_STATES.reduce((n, s) => n + summary.subscriptions[s], 0);
  if (summary.customBases === 0 && subscriptions === 0) {
    return (
      <p className="u-text--muted">
        No knowledge bases yet. <Link href={knowledgeTabHref("local")}>Create one on the Knowledge page</Link>{" "}
        or with <code>rag-cli.rag k create &lt;name&gt;</code>.
      </p>
    );
  }

  const local = knowledgeTabHref("local");
  const drive = knowledgeTabHref("drive");
  return (
    <dl className="analysis-triage knowledge-health">
      <dt>Custom knowledge bases ({summary.customBases})</dt>
      <dd>
        <HealthCountList counts={summary.basesByWorst} href={local} unit="bases" />
        {summary.basesWithoutSources > 0 && (
          <p className="p-text--small u-text--muted u-no-margin--bottom">
            {summary.basesWithoutSources} with no sources yet
          </p>
        )}
      </dd>
      <dt>Sources in custom bases</dt>
      <dd>
        <HealthCountList counts={summary.sources} href={local} unit="sources" />
      </dd>
      <dt>Google Drive subscriptions ({subscriptions})</dt>
      <dd>
        {subscriptions === 0 ? (
          <span className="u-text--muted">None</span>
        ) : (
          <ul className="knowledge-health__counts">
            {SYNC_STATES.filter((s) => summary.subscriptions[s] > 0).map((s) => (
              <li key={s}>
                <Link href={drive} className="knowledge-health__count" aria-label={`${summary.subscriptions[s]} ${s} subscriptions`}>
                  <SubscriptionStateLabel state={s} />
                  <span className="knowledge-health__number">{summary.subscriptions[s]}</span>
                </Link>
              </li>
            ))}
          </ul>
        )}
      </dd>
    </dl>
  );
}
