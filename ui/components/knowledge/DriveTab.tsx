"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import Link from "next/link";
import type { Notice } from "@/components/KnowledgeScreen";
import ConfirmModal from "@/components/common/ConfirmModal";
import EmptyState from "@/components/common/EmptyState";
import Spinner from "@/components/common/Spinner";
import ActionIcon from "@/components/common/ActionIcon";
import { SubscriptionStateLabel } from "@/components/common/SubscriptionState";
import { ConnectStep } from "@/components/knowledge/GdriveImport";
import SubscribeModal from "@/components/knowledge/SubscribeModal";
import { errorMessage } from "@/lib/api/envelope";
import { statusOf, type OperationView } from "@/lib/api/operations";
import {
  checkSubscriptions,
  isSubscriptionOp,
  listSubscriptions,
  removeSubscription,
  syncSubscription,
  type Subscription,
} from "@/lib/api/subscriptions";
import { absoluteTime, relativeTime } from "@/lib/relativeTime";
import { checkResultText, groupByFolder } from "@/lib/subscriptionState";
import { useCompletedOps } from "@/lib/useCompletedOps";
import { useGdriveConnection } from "@/lib/useGdriveConnection";
import { useKnowledgeChanges } from "@/lib/useKnowledgeChanges";
import { useOperations } from "@/lib/useOperations";

interface Props {
  notify: (n: Notice) => void;
}

// FolderIcon is a decorative line-icon for a Drive folder group.
function FolderIcon() {
  return (
    <svg
      className="drive-tab__folder-icon"
      width="16"
      height="16"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M3 6a1 1 0 0 1 1-1h5l2 2h9a1 1 0 0 1 1 1v10a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1z" />
    </svg>
  );
}

// Time renders a daemon timestamp relative, with the absolute time in title.
function Time({ value }: { value?: string }) {
  if (!value) return <span className="u-text--muted">—</span>;
  return (
    <time dateTime={value} title={absoluteTime(value)}>
      {relativeTime(value)}
    </time>
  );
}

// DriveTab lists Drive subscriptions: bases kept in step with an archive in a
// shared Drive folder. It needs the daemon's Drive connection, so it offers
// to connect first. Subscriptions are checked for updates when the tab opens
// and on "Check for updates", never on a timer; subscribing and syncing run
// as tracked operations, and the list reloads when one ends.
export default function DriveTab({ notify }: Props) {
  const { track } = useOperations();
  const drive = useGdriveConnection();
  const connected = drive.status?.connected === true;

  const [subs, setSubs] = useState<Subscription[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [checking, setChecking] = useState(false);
  // checkErrors are per-subscription check failures from the last check.
  const [checkErrors, setCheckErrors] = useState<Record<string, string>>({});
  const [showSubscribe, setShowSubscribe] = useState(false);
  const [syncing, setSyncing] = useState<Set<string>>(new Set());
  const [removeTarget, setRemoveTarget] = useState<Subscription | null>(null);
  const [removing, setRemoving] = useState(false);
  const checkedOnOpen = useRef(false);

  const load = useCallback(async () => {
    setLoadError(null);
    try {
      setSubs(await listSubscriptions());
    } catch (e) {
      setSubs(null);
      setLoadError(errorMessage(e));
    }
  }, []);

  const check = useCallback(async () => {
    setChecking(true);
    try {
      const results = await checkSubscriptions();
      setCheckErrors(Object.fromEntries(results.filter((r) => r.error).map((r) => [r.name, r.error as string])));
      const updates = results.filter((r) => r.result === "update_available").length;
      if (updates > 0) {
        notify({ kind: "caution", message: `${updates} subscription${updates === 1 ? " has" : "s have"} a newer archive in Drive.` });
      }
    } catch (e) {
      notify({ kind: "negative", message: errorMessage(e) });
    } finally {
      setChecking(false);
      // The check records its results; reload to show them.
      await load();
    }
  }, [load, notify]);

  // Load once connected, then check once per visit to the tab.
  useEffect(() => {
    if (!connected) return;
    void load().then(() => {
      if (!checkedOnOpen.current) {
        checkedOnOpen.current = true;
        void check();
      }
    });
  }, [connected, load, check]);

  const onComplete = useCallback(
    (op: OperationView) => {
      if (!isSubscriptionOp(op)) return;
      const name = typeof op.metadata?.name === "string" ? op.metadata.name : "";
      setSyncing((prev) => {
        const next = new Set(prev);
        next.delete(name);
        return next;
      });
      if (statusOf(op) === "succeeded") {
        notify({
          kind: "positive",
          message: op.metadata?.up_to_date ? `“${name}” is already up to date.` : `“${name}” is synced.`,
        });
      } else {
        notify({ kind: "negative", message: op.err || `Syncing “${name}” failed.` });
      }
      void load();
    },
    [load, notify]
  );
  useCompletedOps(onComplete);
  // A sync started elsewhere (another tab, or the CLI through the daemon)
  // shows as syncing while its operation runs.
  const reloadQuietly = useCallback(() => void load(), [load]);
  const runningSyncs = useKnowledgeChanges(reloadQuietly);

  const onSync = async (name: string) => {
    setSyncing((prev) => new Set(prev).add(name));
    try {
      track(await syncSubscription(name));
      await load();
    } catch (e) {
      setSyncing((prev) => {
        const next = new Set(prev);
        next.delete(name);
        return next;
      });
      notify({ kind: "negative", message: errorMessage(e) });
    }
  };

  const onRemove = async () => {
    if (!removeTarget) return;
    setRemoving(true);
    try {
      await removeSubscription(removeTarget.name);
      notify({ kind: "positive", message: `Unsubscribed from “${removeTarget.archive_name}” and deleted “${removeTarget.name}”.` });
      setRemoveTarget(null);
      await load();
    } catch (e) {
      notify({ kind: "negative", message: errorMessage(e) });
    } finally {
      setRemoving(false);
    }
  };

  const subscribeButton = (
    <button type="button" className="p-button--positive u-no-margin--bottom action-button" onClick={() => setShowSubscribe(true)}>
      <ActionIcon name="create" />
      Subscribe to archives
    </button>
  );

  if (!connected) {
    return (
      <div className="drive-tab">
        <p className="kb__intro u-text--muted">
          Follow knowledge bases that a maintainer publishes as archives in a shared Google Drive folder.
        </p>
        <ConnectStep
          status={drive.status}
          waiting={drive.waiting}
          error={drive.error}
          onConnect={() => void drive.connect()}
          onCancelWaiting={drive.cancelWaiting}
          onRetry={() => void drive.refresh()}
          purpose="subscribe to knowledge-base archives in Drive"
          reopenHint="then reload this page"
        />
      </div>
    );
  }

  return (
    <div className="drive-tab">
      <div className="kb__header">
        <p className="kb__intro u-text--muted">
          Bases kept in step with an archive in a Drive folder. They are read-only; syncing replaces a
          base with the newest archive. {drive.status?.account && <>Connected as {drive.status.account}.</>}
        </p>
        <div className="kb__actions">
          {subs && subs.length > 0 && subscribeButton}
          {subs && subs.length > 0 && (
            <button type="button" className="p-button u-no-margin--bottom action-button" disabled={checking} onClick={() => void check()}>
              {checking ? (
                <>
                  <i className="p-icon--spinner u-animation--spin" aria-hidden="true" /> Checking…
                </>
              ) : (
                <>
                  <ActionIcon name="refresh" />
                  Check for updates
                </>
              )}
            </button>
          )}
        </div>
      </div>

      {loadError && (
        <div className="p-notification--negative" role="alert">
          <div className="p-notification__content">
            <p className="p-notification__message">{loadError}</p>
            <button type="button" className="p-button u-no-margin--bottom" onClick={() => void load()}>
              Retry
            </button>
          </div>
        </div>
      )}

      {!subs && !loadError && <Spinner label="Loading subscriptions…" />}

      {subs && subs.length === 0 && (
        <EmptyState
          headline="No Drive subscriptions yet."
          guidance="Subscribe to an archive in a shared Drive folder to keep a read-only knowledge base in step with it."
          command="rag-cli.rag k subscription add <folder-url> <archive-name>"
          action={subscribeButton}
        />
      )}

      {subs && subs.length > 0 && (
        <div className="kb__table-wrap" aria-live="polite">
          <table aria-label="Google Drive subscriptions">
            <thead>
              <tr>
                <th>Knowledge base</th>
                <th>Archive</th>
                <th>State</th>
                <th>Version in use</th>
                <th>Last check</th>
                <th className="u-align--right kb__actions-col drive-tab__actions-col">Actions</th>
              </tr>
            </thead>
            {groupByFolder(subs).map((group) => (
            <tbody key={group.folderId} className="drive-tab__group">
              <tr className="drive-tab__folder-row">
                <th colSpan={6} scope="rowgroup">
                  <span className="drive-tab__folder-heading">
                    <FolderIcon />
                    <span className={group.named ? "drive-tab__folder-name" : "drive-tab__folder-name u-text--muted"}>
                      {group.label}
                    </span>
                    <span className="drive-tab__folder-count">
                      {group.subs.length} knowledge base{group.subs.length === 1 ? "" : "s"}
                    </span>
                    <a className="drive-tab__folder-link" href={group.folderUrl} target="_blank" rel="noopener noreferrer">
                      Open in Google Drive<span className="u-off-screen"> ({group.label})</span>
                    </a>
                  </span>
                </th>
              </tr>
              {group.subs.map((s) => {
                const busy = s.state === "syncing" || syncing.has(s.name) || runningSyncs.includes(s.name);
                const canSync = !busy && (s.last_check_result === "update_available" || s.state === "failed");
                const checkError = checkErrors[s.name];
                return (
                  <tr key={s.name}>
                    <td>
                      {s.synced_at ? (
                        <Link href={{ pathname: "/knowledge/", query: { kb: s.name } }}>{s.name}</Link>
                      ) : (
                        s.name
                      )}
                    </td>
                    <td>
                      <span className="drive-tab__archive">{s.archive_name}</span>
                    </td>
                    <td>
                      <SubscriptionStateLabel state={busy ? "syncing" : s.state} />
                      {s.state === "failed" && s.last_error && (
                        <p className="p-text--small drive-tab__error">{s.last_error}</p>
                      )}
                    </td>
                    <td>
                      {/* The archive this base holds: when it was published to
                          Drive, and when it was synced here. */}
                      {s.synced_modified_at ? (
                        <>
                          Published <Time value={s.synced_modified_at} />
                          {s.synced_at && (
                            <p className="p-text--small u-text--muted u-no-margin--bottom">
                              Synced <Time value={s.synced_at} />
                            </p>
                          )}
                        </>
                      ) : (
                        <span className="u-text--muted">Not synced yet</span>
                      )}
                    </td>
                    <td>
                      {checkError ? (
                        <span className="drive-tab__error p-text--small">Could not check: {checkError}</span>
                      ) : (
                        <>
                          {checkResultText(s.last_check_result)}
                          {s.last_checked_at && (
                            <p className="p-text--small u-text--muted u-no-margin--bottom">
                              <Time value={s.last_checked_at} />
                            </p>
                          )}
                        </>
                      )}
                    </td>
                    <td className="u-align--right kb__actions-col">
                      <div className="kb-actions-cell">
                        {canSync && (
                          <button
                            type="button"
                            className="p-button--base kb-action u-no-margin--bottom"
                            aria-label={`Sync ${s.name}`}
                            onClick={() => void onSync(s.name)}
                          >
                            Sync
                          </button>
                        )}
                        <button
                          type="button"
                          className="p-button--base kb-action kb-action--danger u-no-margin--bottom"
                          aria-label={`Unsubscribe ${s.name}`}
                          disabled={busy}
                          title={busy ? "Wait for the sync to finish" : undefined}
                          onClick={() => setRemoveTarget(s)}
                        >
                          Unsubscribe
                        </button>
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
            ))}
          </table>
        </div>
      )}

      {showSubscribe && (
        <SubscribeModal
          existing={subs ?? []}
          onStarted={(op, name) => {
            track(op);
            setSyncing((prev) => new Set(prev).add(name));
            notify({ kind: "positive", message: `Subscribed as “${name}” — the first sync is running.` });
            void load();
          }}
          onClose={() => setShowSubscribe(false)}
        />
      )}

      {removeTarget && (
        <ConfirmModal
          title="Unsubscribe"
          confirmLabel="Unsubscribe and delete"
          confirmPhrase={removeTarget.name}
          destructive
          busy={removing}
          onConfirm={() => void onRemove()}
          onClose={() => setRemoveTarget(null)}
        >
          <p>
            Stops following <strong>{removeTarget.archive_name}</strong> and deletes the knowledge base{" "}
            <strong>{removeTarget.name}</strong> with all its content. You can subscribe to the archive
            again later.
          </p>
        </ConfirmModal>
      )}
    </div>
  );
}
