"use client";

import { useCallback, useEffect, useId, useRef, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import type { Notice } from "@/components/KnowledgeScreen";
import IngestModal from "@/components/knowledge/IngestModal";
import BatchIngestModal from "@/components/knowledge/BatchIngestModal";
import EditLabelModal from "@/components/knowledge/EditLabelModal";
import MetadataModal from "@/components/knowledge/MetadataModal";
import RepoIngestTokenModal from "@/components/knowledge/RepoIngestTokenModal";
import ActionIcon from "@/components/common/ActionIcon";
import HealthBar from "@/components/common/HealthBar";
import SourceList from "@/components/knowledge/SourceList";
import ReviewIntervalModal from "@/components/knowledge/ReviewIntervalModal";
import PublishModal from "@/components/knowledge/PublishModal";
import { HealthIcon } from "@/components/common/SourceHealthLabel";
import ConfirmModal from "@/components/common/ConfirmModal";
import BaseStateBadge from "@/components/knowledge/BaseStateBadge";
import EmptyState from "@/components/common/EmptyState";
import Spinner from "@/components/common/Spinner";
import { errorMessage } from "@/lib/api/envelope";
import { absoluteTime, relativeTime } from "@/lib/relativeTime";
import { statusOf, type OperationView } from "@/lib/api/operations";
import {
  deleteKnowledge,
  downloadExportArchive,
  exportKnowledge,
  forgetRepoIngest,
  forgetSource,
  getKnowledge,
  listSources,
  verifySource,
  checkKnowledge,
  refreshKnowledge,
  listRepoIngests,
  type RefreshReport,
  type RefreshScope,
  type RepoIngest,
  type HealthState,
  type KnowledgeBaseDetail,
  type SourceMetadata,
} from "@/lib/api/knowledge";
import {
  HEALTH_STATES,
  ageText,
  countByState,
  filterByState,
  healthText,
  autoCheckText,
  intervalText,
  failureText,
  pendingUpdatesText,
  refreshable,
  reportText,
} from "@/lib/sourceHealth";
import { baseActions, baseState, type BaseActions } from "@/lib/kbState";
import { knowledgeTabHref } from "@/lib/knowledgeTabs";
import { healthWarning } from "@/lib/baseWarnings";
import { publishedText, uploadProgressText } from "@/lib/publish";
import type { PublishReport } from "@/lib/api/knowledge";
import { NO_TOKEN } from "@/lib/repoTokens";
import { useOperations } from "@/lib/useOperations";
import { useCompletedOps } from "@/lib/useCompletedOps";

interface Props {
  name: string;
  notify: (n: Notice) => void;
}

// NO_ACTIONS is offered until the base's detail (and so its state) is known.
const NO_ACTIONS: BaseActions = {
  open: false, export: false, delete: false, ingest: false, forget: false, editLabel: false,
};

// KbDetail shows one knowledge base's ingested sources with ingest, batch,
// export, metadata, and forget actions. A read-only base offers only export and
// metadata; a legacy (pre-v1) base offers only delete.
export default function KbDetail({ name, notify }: Props) {
  const router = useRouter();
  const { operations, track } = useOperations();
  const [detail, setDetail] = useState<KnowledgeBaseDetail | null>(null);
  const [sources, setSources] = useState<SourceMetadata[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);

  const [showIngest, setShowIngest] = useState(false);
  const [showBatch, setShowBatch] = useState(false);
  const [showEditLabel, setShowEditLabel] = useState(false);
  const [metaTarget, setMetaTarget] = useState<SourceMetadata | null>(null);
  // tokenTarget is the repository ingest whose token is being changed.
  const [tokenTarget, setTokenTarget] = useState<RepoIngest | null>(null);
  const checkTipId = useId();
  const updateAllTipId = useId();
  const shownCheckTipId = useId();
  const shownUpdateTipId = useId();
  const [forgetTarget, setForgetTarget] = useState<SourceMetadata | null>(null);
  const [forgetting, setForgetting] = useState(false);
  const [forgetRepo, setForgetRepo] = useState<RepoIngest | null>(null);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [showInterval, setShowInterval] = useState(false);
  const [showPublish, setShowPublish] = useState(false);
  // shownStates are the health states the filter shows (none: every source);
  // verifying holds the sources whose "Looks good" request is in flight.
  const [shownStates, setShownStates] = useState<ReadonlySet<HealthState>>(new Set());
  const [verifying, setVerifying] = useState<ReadonlySet<string>>(new Set());

  const exportOps = useRef<Set<string>>(new Set());
  // Check and refresh operations started here, so their report is shown when
  // they end.
  const refreshOps = useRef<Set<string>>(new Set());
  const publishOps = useRef<Set<string>>(new Set());
  const [ingests, setIngests] = useState<RepoIngest[] | null>(null);

  const load = useCallback(async () => {
    setLoadError(null);
    try {
      const [d, s] = await Promise.all([getKnowledge(name), listSources(name)]);
      setDetail(d);
      setSources(s);
      // Repository ingests are supplementary: the page works without them.
      listRepoIngests(name).then(setIngests, () => setIngests([]));
    } catch (e) {
      setSources(null);
      setLoadError(errorMessage(e));
    }
  }, [name]);

  useEffect(() => {
    void load();
  }, [load]);

  // Running ingest operations targeting this base drive the in-progress hint.
  const resourcePath = `/1.0/knowledge/${name}`;
  const runningIngests = operations.filter(
    (op) =>
      statusOf(op) === "running" &&
      op.description.startsWith("Ingesting") &&
      (op.resources.knowledge ?? []).includes(resourcePath)
  ).length;

  // A publish of this base running (started here or elsewhere), for the
  // button's in-flight label with upload progress.
  const runningPublish = operations.find(
    (op) =>
      statusOf(op) === "running" &&
      op.description.startsWith("Publishing ") &&
      (op.resources.knowledge ?? []).includes(resourcePath)
  );
  const publishLabel = runningPublish
    ? uploadProgressText(Number(runningPublish.metadata?.bytes_done ?? 0), Number(runningPublish.metadata?.bytes_total ?? 0)) ??
      "Exporting…"
    : null;

  // A check or refresh of this base running (started here or elsewhere)
  // disables the actions, which the base lock would refuse anyway.
  const runningRefresh = operations.some(
    (op) =>
      statusOf(op) === "running" &&
      /^(Checking|Refreshing) /.test(op.description) &&
      (op.resources.knowledge ?? []).includes(resourcePath)
  );

  const onComplete = useCallback(
    (op: OperationView) => {
      const succeeded = statusOf(op) === "succeeded";
      if (refreshOps.current.has(op.id)) {
        refreshOps.current.delete(op.id);
        const report = op.metadata as unknown as RefreshReport | undefined;
        if (report?.action) {
          const failures = (report.failures ?? []).map(failureText);
          notify({
            kind: !succeeded || failures.length > 0 ? "caution" : "positive",
            message: reportText(report) + (succeeded ? "" : ` It stopped early: ${op.err}`),
            details: failures,
          });
        } else {
          notify({ kind: "negative", message: op.err || "The check or refresh failed." });
        }
        void load();
        return;
      }
      if (publishOps.current.has(op.id)) {
        publishOps.current.delete(op.id);
        const report = op.metadata as unknown as PublishReport | undefined;
        if (!succeeded || !report?.file) {
          notify({ kind: "negative", message: op.err || "Publishing failed." });
          return;
        }
        notify({
          kind: "positive",
          message: publishedText(report),
          link: report.file.web_link ? { href: report.file.web_link, text: `Open ${report.file.name} in Drive` } : undefined,
          details: report.warnings,
        });
        return;
      }
      if (exportOps.current.has(op.id)) {
        exportOps.current.delete(op.id);
        if (!succeeded) {
          notify({ kind: "negative", message: op.err || "Export failed." });
          return;
        }
        void downloadExportArchive(name, op.id, `${name}.tar.gz`)
          .then(() => notify({ kind: "positive", message: `Export ready — downloading ${name}.tar.gz.` }))
          .catch((e) => notify({ kind: "negative", message: errorMessage(e) }));
        return;
      }
      // A check or refresh of this base started elsewhere (another tab, the
      // CLI, or ragd's automatic checks): show what it found.
      if (/^(Checking|Refreshing) /.test(op.description) && (op.resources.knowledge ?? []).includes(resourcePath)) {
        void load();
        return;
      }
      // Ingest/batch operations targeting this base: refresh the sources list.
      if (op.description.startsWith("Ingesting") && (op.resources.knowledge ?? []).includes(resourcePath)) {
        if (succeeded) {
          notify({ kind: "positive", message: "Ingestion complete." });
        } else {
          notify({ kind: "negative", message: op.err || "Ingestion failed." });
        }
        void load();
      }
      // Label backfill for this base: report and refresh the labels shown.
      if (op.description.startsWith("Backfilling label") && (op.resources.knowledge ?? []).includes(resourcePath)) {
        if (succeeded) {
          const n = op.metadata?.chunks_labeled;
          notify({
            kind: "positive",
            message:
              typeof n === "number"
                ? `Label backfill complete — ${n} chunk${n === 1 ? "" : "s"} labeled.`
                : "Label backfill complete.",
          });
        } else {
          notify({ kind: "negative", message: op.err || "Label backfill failed." });
        }
        void load();
      }
    },
    [name, notify, load, resourcePath]
  );

  useCompletedOps(onComplete);

  const onExport = async () => {
    try {
      const op = await exportKnowledge(name);
      exportOps.current.add(op.id);
      track(op);
      notify({ kind: "positive", message: `Exporting “${name}” — the download starts when it completes.` });
    } catch (e) {
      notify({ kind: "negative", message: errorMessage(e) });
    }
  };

  const onForget = async () => {
    if (!forgetTarget) return;
    setForgetting(true);
    try {
      await forgetSource(name, forgetTarget.source_id);
      // Remove the row optimistically: the metadata index is search-eventually-
      // consistent, so an immediate re-fetch would still return the just-forgotten
      // source. Keep local state authoritative for the removal.
      const forgottenId = forgetTarget.source_id;
      setSources((list) => (list ? list.filter((s) => s.source_id !== forgottenId) : list));
      setDetail((d) => (d ? { ...d, source_count: Math.max(0, d.source_count - 1) } : d));
      notify({ kind: "positive", message: `Forgot source “${forgottenId}”.` });
      setForgetTarget(null);
    } catch (e) {
      notify({ kind: "negative", message: errorMessage(e) });
    } finally {
      setForgetting(false);
    }
  };

  // onForgetRepo forgets a repository ingest and its files, then reloads:
  // many sources go at once.
  const onForgetRepo = async () => {
    if (!forgetRepo) return;
    setForgetting(true);
    try {
      const res = await forgetRepoIngest(name, forgetRepo.group_id);
      notify({
        kind: "positive",
        message: `Forgot ${res.repository} and its ${res.sources_removed} file${res.sources_removed === 1 ? "" : "s"}.`,
      });
      setForgetRepo(null);
      void load();
    } catch (e) {
      notify({ kind: "negative", message: errorMessage(e) });
    } finally {
      setForgetting(false);
    }
  };

  // onVerify marks an uploaded source as still right (web pages and
  // repository files are confirmed by a check of their origin instead). The row is updated from the
  // response (the sources index is search-eventually-consistent, so a re-fetch
  // could still show the old state); on failure the row keeps its state.
  const onVerify = async (src: SourceMetadata) => {
    const id = src.source_id;
    setVerifying((v) => new Set(v).add(id));
    try {
      const updated = await verifySource(name, id);
      setSources((list) => (list ? list.map((s) => (s.source_id === id ? { ...s, ...updated } : s)) : list));
      notify({ kind: "positive", message: `Marked “${id}” as still right. Its next review is due in ${detail?.source_health ? ageText(detail.source_health.review_interval_days) : "one interval"}.` });
    } catch (e) {
      notify({ kind: "negative", message: `Could not mark “${id}” as still right: ${errorMessage(e)}` });
    } finally {
      setVerifying((v) => {
        const next = new Set(v);
        next.delete(id);
        return next;
      });
    }
  };

  // startRefresh starts a check or refresh of the base, a source or an ingest.
  const startRefresh = async (action: "check" | "refresh", scope: RefreshScope = {}) => {
    try {
      const op = action === "check" ? await checkKnowledge(name, scope) : await refreshKnowledge(name, scope);
      refreshOps.current.add(op.id);
      track(op);
    } catch (e) {
      notify({ kind: "negative", message: errorMessage(e) });
    }
  };

  const toggleState = (state: HealthState) => {
    setShownStates((h) => {
      const next = new Set(h);
      if (next.has(state)) next.delete(state);
      else next.add(state);
      return next;
    });
  };

  const onDelete = async () => {
    setDeleting(true);
    try {
      await deleteKnowledge(name);
      notify({ kind: "positive", message: `Knowledge base “${name}” deleted.` });
      router.push("/knowledge/");
    } catch (e) {
      notify({ kind: "negative", message: errorMessage(e) });
      setDeleting(false);
    }
  };

  const count = detail?.source_count ?? sources?.length ?? 0;
  const state = baseState(detail ?? {});
  const actions = detail ? baseActions(state) : NO_ACTIONS;
  const health = detail?.source_health;
  const counts = countByState(sources ?? []);
  const hasHealth = HEALTH_STATES.some((h) => counts[h] > 0);
  const shownSources = sources ? filterByState(sources, shownStates) : null;
  const canRefresh = actions.forget && ((sources ?? []).some(refreshable) || (ingests ?? []).length > 0);
  // What the last checks found to apply: changed (or removed) sources, and
  // files new to a repository ingest. Updating is offered only then.
  const changed = counts.update_available;
  const newFiles = (ingests ?? []).reduce((n, g) => n + (g.check && !g.check.error ? g.check.added_upstream : 0), 0);
  const pendingText = pendingUpdatesText(changed, newFiles);
  // The filter bar's Check and Update cover the sources listed under it: the
  // whole base (new repository files included) when no state is chosen, or
  // the web pages and repository files shown. Uploaded files are skipped.
  const shownRefreshable = (shownSources ?? []).filter(refreshable);
  const shownScope: RefreshScope =
    shownStates.size === 0 ? {} : { sources: shownRefreshable.map((s) => s.source_id) };
  const shownText = `${shownRefreshable.length} web page${shownRefreshable.length === 1 ? "" : "s"} and repository file${shownRefreshable.length === 1 ? "" : "s"}`;

  return (
    <>
      <div className="kb-detail__breadcrumb">
        <Link className="p-button--base u-no-margin--bottom" href={detail?.subscription ? knowledgeTabHref("drive") : "/knowledge/"}>
          ← Knowledge bases
        </Link>
      </div>

      <div className="kb-detail__title-row">
        <h2 className="u-no-margin--bottom">
          {name}
          <BaseStateBadge state={state} />
        </h2>
        {canRefresh && (
          <div className="kb-detail__title-actions" role="group" aria-label="Updates">
            <button
              type="button"
              className="p-button u-no-margin--bottom action-button p-tooltip--btm-right app-tooltip"
              aria-describedby={checkTipId}
              disabled={runningRefresh}
              onClick={() => void startRefresh("check")}
            >
              {runningRefresh ? (
                <>
                  <i className="p-icon--spinner u-animation--spin" aria-hidden="true" /> Working…
                </>
              ) : (
                <>
                  <ActionIcon name="check" />
                  Check for updates
                </>
              )}
              <span className="p-tooltip__message" role="tooltip" id={checkTipId}>
                Compares every web page and repository in this base with its origin. Nothing is
                re-ingested: changed sources are marked Update available, and you choose when to
                update them.
              </span>
            </button>
            <button
              type="button"
              className="p-button u-no-margin--bottom action-button p-tooltip--btm-right app-tooltip"
              aria-describedby={updateAllTipId}
              disabled={runningRefresh}
              onClick={() => void startRefresh("refresh")}
            >
              <ActionIcon name="refresh" />
              Update all
              <span className="p-tooltip__message" role="tooltip" id={updateAllTipId}>
                Checks every web page and repository in this base and applies what changed: changed
                sources are re-ingested, new repository files added and deleted ones removed.
                Unchanged sources are not re-embedded, and uploaded files are left as they are.
              </span>
            </button>
          </div>
        )}
      </div>

      <div className="kb__header">
        <div className="kb-detail__heading">
          {state !== "legacy" && (
            <div className="kb-detail__summary">
              <p className="u-text--muted p-text--small u-no-margin--bottom">
                {count} source{count === 1 ? "" : "s"}
              </p>
              {health && <HealthBar counts={health.counts} size="large" />}
            </div>
          )}
          {detail?.default_label ? (
            <div className="kb-detail__label">
              <span className="kb-detail__label-term">Default label</span>
              <span className="p-chip u-no-margin--bottom">
                <span className="p-chip__value">{detail.default_label}</span>
              </span>
              {actions.editLabel && (
                <button
                  type="button"
                  className="p-button--base u-no-margin--bottom kb-detail__label-edit"
                  onClick={() => setShowEditLabel(true)}
                >
                  Edit
                </button>
              )}
            </div>
          ) : null}
          {health && (
            <div className="kb-detail__label">
              <span className="p-text--small u-no-margin--bottom">{intervalText(health)}</span>
              {actions.forget && (
                <button
                  type="button"
                  className="p-button--base u-no-margin--bottom kb-detail__label-edit"
                  aria-label={`Edit the review interval of ${name}`}
                  onClick={() => setShowInterval(true)}
                >
                  Edit
                </button>
              )}
            </div>
          )}
          {health && canRefresh && health.auto_check_hours !== undefined && (
            <div className="kb-detail__label">
              <span className="p-text--small u-no-margin--bottom">{autoCheckText(health.auto_check_hours)}</span>
            </div>
          )}
          {actions.ingest && (
            <p className="kb-detail__hint u-text--muted p-text--small u-no-margin--bottom">
              <code>rag-cli.rag k ingest {name} &lt;id&gt; --file &lt;path&gt;</code>
            </p>
          )}
        </div>
        <div className="kb__actions">
          {actions.ingest && (
            <div className="kb__action-group" role="group" aria-label="Add sources">
              <button
                type="button"
                className="p-button--positive u-no-margin--bottom action-button"
                onClick={() => setShowIngest(true)}
              >
                <ActionIcon name="ingest" />
                Add source
              </button>
              <button type="button" className="p-button u-no-margin--bottom action-button" onClick={() => setShowBatch(true)}>
                <ActionIcon name="batch" />
                Batch ingest
              </button>
            </div>
          )}
          {(actions.export || (actions.forget && (sources ?? []).length > 0)) && (
            <div className="kb__action-group" role="group" aria-label="Share this base">
              {actions.export && (
                <button type="button" className="p-button u-no-margin--bottom action-button" onClick={() => void onExport()}>
                  <ActionIcon name="export" />
                  Export
                </button>
              )}
              {actions.forget && (sources ?? []).length > 0 && (
                <button
                  type="button"
                  className="p-button u-no-margin--bottom action-button"
                  disabled={!!runningPublish}
                  onClick={() => setShowPublish(true)}
                >
                  {publishLabel ? (
                    <>
                      <i className="p-icon--spinner u-animation--spin" aria-hidden="true" /> {publishLabel}
                    </>
                  ) : (
                    <>
                      <ActionIcon name="publish" />
                      Publish to Drive
                    </>
                  )}
                </button>
              )}
            </div>
          )}
        </div>
      </div>

      {canRefresh && pendingText && (
        <div className="p-notification--information kb-updates" role="status">
          <div className="p-notification__content">
            <p className="p-notification__message">{pendingText}</p>
          </div>
        </div>
      )}

      {detail?.subscription && (
        <div className="p-notification--information" role="status">
          <div className="p-notification__content">
            <h3 className="p-notification__title">Subscribed to a Drive archive</h3>
            <p className="p-notification__message">
              This base is kept in step with an archive in a shared Google Drive folder and is
              read-only: you can search it, chat with it and export it, but not change or delete it
              here.{" "}
              {detail.subscription.state === "syncing" && "A sync is running; until it finishes the base serves its previous content. "}
              {detail.subscription.state === "failed" && "The last sync failed; the base still serves its previous content. "}
              {detail.subscription.synced_at && (
                <>
                  Last synced{" "}
                  <time dateTime={detail.subscription.synced_at} title={absoluteTime(detail.subscription.synced_at)}>
                    {relativeTime(detail.subscription.synced_at)}
                  </time>
                  .{" "}
                </>
              )}
              <Link href={knowledgeTabHref("drive")}>Manage it on the Google Drive tab</Link>.
            </p>
          </div>
        </div>
      )}

      {state === "read-only" && !detail?.subscription && (
        <div className="p-notification--information" role="status">
          <div className="p-notification__content">
            <h3 className="p-notification__title">Read-only knowledge base</h3>
            <p className="p-notification__message">
              This base is maintained elsewhere and replaced as a whole. You can search it, chat with
              it and export it, but not ingest into it, forget sources, change its label or delete it.
            </p>
          </div>
        </div>
      )}

      {state === "legacy" && (
        <div className="p-notification--caution" role="status">
          <div className="p-notification__content">
            <h3 className="p-notification__title">Created before v1</h3>
            <p className="p-notification__message">
              This knowledge base was created by an earlier release and can no longer be searched,
              changed or exported. Delete it, then re-create it and ingest its sources again, or import
              a current archive of it: <code>rag-cli.rag k delete {name}</code>
            </p>
            <div className="p-notification__meta">
              <div className="p-notification__actions">
                <button type="button" className="p-button u-no-margin--bottom" onClick={() => setConfirmDelete(true)}>
                  Delete knowledge base
                </button>
              </div>
            </div>
          </div>
        </div>
      )}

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

      {!sources && !loadError && <Spinner label="Loading sources…" />}

      {runningIngests > 0 && (
        <p className="kb-detail__progress u-text--muted p-text--small" aria-live="polite">
          <i className="p-icon--spinner u-animation--spin" aria-hidden="true" /> {runningIngests} ingest
          {runningIngests === 1 ? "" : "s"} in progress…
        </p>
      )}

      {sources && sources.length === 0 && !loadError && actions.ingest && (
        <EmptyState
          headline="No sources ingested yet."
          guidance="Ingest a document by upload or URL to start building this base."
          command={`rag-cli.rag k ingest ${name} <id> --file <path>`}
          action={
            <button
              type="button"
              className="p-button--positive u-no-margin--bottom"
              onClick={() => setShowIngest(true)}
            >
              Add source
            </button>
          }
        />
      )}

      {sources && sources.length === 0 && !loadError && state === "read-only" && (
        <EmptyState
          headline="This base has no sources."
          guidance="Its content is replaced by the feature that maintains it."
          command={`rag-cli.rag k list ${name} --sources`}
        />
      )}

      {sources && sources.length > 0 && state !== "legacy" && hasHealth && (
        <div className="source-filter" role="group" aria-label="Show sources by health">
          <p className="source-filter__title u-no-margin--bottom">Show only:</p>
          <div className="source-filter__chips">
            {HEALTH_STATES.map((h) => (
              <button
                key={h}
                type="button"
                aria-pressed={shownStates.has(h)}
                disabled={counts[h] === 0 && !shownStates.has(h)}
                onClick={() => toggleState(h)}
                className="p-chip u-no-margin--bottom"
              >
                <span className="p-chip__lead">
                  <HealthIcon state={h} />
                  {healthText(h)}
                </span>
                <span className="p-chip__value">{counts[h]}</span>
              </button>
            ))}
          </div>
          <p className="source-filter__summary p-text--small u-text--muted u-no-margin--bottom" aria-live="polite">
            {shownStates.size === 0
              ? `Showing all ${sources.length} source${sources.length === 1 ? "" : "s"}`
              : `Showing ${shownSources?.length ?? 0} of ${sources.length} sources`}
          </p>
          {shownStates.size > 0 && (
            <button
              type="button"
              className="p-button--base u-no-margin--bottom source-filter__reset"
              onClick={() => setShownStates(new Set())}
            >
              Show all
            </button>
          )}
          {canRefresh && shownRefreshable.length > 0 && (
            <div className="source-filter__actions" role="group" aria-label="Sources shown">
              <button
                type="button"
                className="p-button--base kb-action action-button u-no-margin--bottom p-tooltip--btm-right"
                aria-label={shownStates.size === 0 ? "Check every source for updates" : "Check the sources shown for updates"}
                aria-describedby={shownCheckTipId}
                disabled={runningRefresh}
                onClick={() => void startRefresh("check", shownScope)}
              >
                <ActionIcon name="check" />
                Check
                <span className="p-tooltip__message" role="tooltip" id={shownCheckTipId}>
                  {shownStates.size === 0 ? "Check every source below for updates" : `Check the ${shownText} below for updates`}
                </span>
              </button>
              <button
                type="button"
                className="p-button--base kb-action action-button u-no-margin--bottom p-tooltip--btm-right"
                aria-label={shownStates.size === 0 ? "Check every source and apply its updates" : "Check the sources shown and apply their updates"}
                aria-describedby={shownUpdateTipId}
                disabled={runningRefresh}
                onClick={() => void startRefresh("refresh", shownScope)}
              >
                <ActionIcon name="refresh" />
                Update
                <span className="p-tooltip__message" role="tooltip" id={shownUpdateTipId}>
                  {shownStates.size === 0
                    ? "Check every source below and apply updates"
                    : `Check the ${shownText} below and apply updates`}
                </span>
              </button>
            </div>
          )}
        </div>
      )}

      {shownSources && sources && sources.length > 0 && shownSources.length === 0 && state !== "legacy" && (
        <p className="u-text--muted">No sources in the chosen states. Choose Show all to see every source.</p>
      )}

      {shownSources && shownSources.length > 0 && state !== "legacy" && (
        <SourceList
          name={name}
          shown={shownSources}
          ingests={ingests ?? []}
          filtering={shownStates.size > 0}
          canChange={actions.forget}
          runningRefresh={runningRefresh}
          verifying={verifying}
          onRefresh={(action, scope) => void startRefresh(action, scope)}
          onVerify={(src) => void onVerify(src)}
          onMetadata={setMetaTarget}
          onForget={setForgetTarget}
          onForgetRepo={setForgetRepo}
          onToken={setTokenTarget}
        />
      )}

      {showPublish && (
        <PublishModal
          name={name}
          health={healthWarning(name, health)}
          onStarted={(op) => {
            setShowPublish(false);
            publishOps.current.add(op.id);
            track(op);
            notify({ kind: "positive", message: `Publishing “${name}” to Google Drive…` });
          }}
          onClose={() => setShowPublish(false)}
        />
      )}

      {tokenTarget && (
        <RepoIngestTokenModal
          name={name}
          ingest={tokenTarget}
          onSaved={(label) => {
            const id = tokenTarget.group_id;
            setTokenTarget(null);
            setIngests((list) => list?.map((g) => (g.group_id === id ? { ...g, token_label: label || undefined } : g)) ?? list);
            const choice = label === NO_TOKEN ? "no token" : label ? `the “${label}” token` : "the default token";
            notify({
              kind: "positive",
              message: `${tokenTarget.origin.location} now uses ${choice}. Check it to confirm access.`,
            });
            // The daemon says which token is now in use.
            void load();
          }}
          onClose={() => setTokenTarget(null)}
        />
      )}

      {showInterval && health && (
        <ReviewIntervalModal
          name={name}
          current={health}
          onSaved={() => {
            setShowInterval(false);
            notify({ kind: "positive", message: `Review interval for “${name}” saved.` });
            void load();
          }}
          onClose={() => setShowInterval(false)}
        />
      )}

      {showIngest && (
        <IngestModal
          name={name}
          defaultLabel={detail?.default_label}
          onStarted={(op) => {
            setShowIngest(false);
            track(op);
            notify({ kind: "positive", message: "Ingestion started…" });
          }}
          onClose={() => setShowIngest(false)}
        />
      )}

      {showEditLabel && (
        <EditLabelModal
          name={name}
          currentLabel={detail?.default_label}
          onSaved={(label, backfillOp) => {
            setShowEditLabel(false);
            if (backfillOp) {
              track(backfillOp);
              notify({ kind: "positive", message: `Default label set to “${label}” — backfilling existing sources…` });
            } else {
              notify({ kind: "positive", message: `Default label set to “${label}”.` });
            }
            void load();
          }}
          onClose={() => setShowEditLabel(false)}
        />
      )}

      {showBatch && (
        <BatchIngestModal
          name={name}
          onStarted={(op) => {
            setShowBatch(false);
            track(op);
            notify({ kind: "positive", message: "Batch ingestion started…" });
          }}
          onClose={() => setShowBatch(false)}
        />
      )}

      {metaTarget && <MetadataModal source={metaTarget} onClose={() => setMetaTarget(null)} />}

      {confirmDelete && (
        <ConfirmModal
          title="Delete knowledge base"
          confirmLabel="Delete"
          confirmPhrase={name}
          destructive
          busy={deleting}
          onConfirm={() => void onDelete()}
          onClose={() => setConfirmDelete(false)}
        >
          <p>
            Deletes this legacy knowledge base, its content and its old source records. This cannot be
            undone.
          </p>
        </ConfirmModal>
      )}

      {forgetTarget && (
        <ConfirmModal
          title="Forget source"
          confirmLabel="Forget"
          destructive
          busy={forgetting}
          onConfirm={() => void onForget()}
          onClose={() => setForgetTarget(null)}
        >
          <p>
            Removes all chunks and the metadata record for{" "}
            <strong>{forgetTarget.source_id}</strong> from <strong>{name}</strong>.
          </p>
        </ConfirmModal>
      )}

      {forgetRepo && (
        <ConfirmModal
          title="Forget repository"
          confirmLabel="Forget repository"
          destructive
          busy={forgetting}
          onConfirm={() => void onForgetRepo()}
          onClose={() => setForgetRepo(null)}
        >
          <p>
            Removes <strong>{forgetRepo.origin.location}</strong> from <strong>{name}</strong>: all{" "}
            {forgetRepo.files} file{forgetRepo.files === 1 ? "" : "s"} ingested from it, their chunks,
            and the repository itself, so checks and updates no longer read it. Ingest it again to
            bring it back.
          </p>
        </ConfirmModal>
      )}
    </>
  );
}
