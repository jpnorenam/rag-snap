"use client";

import { useCallback, useEffect, useId, useRef, useState } from "react";
import Link from "next/link";
import type { Notice } from "@/components/KnowledgeScreen";
import CreateKbModal from "@/components/knowledge/CreateKbModal";
import ImportModal from "@/components/knowledge/ImportModal";
import ConfirmModal from "@/components/common/ConfirmModal";
import BaseStateBadge from "@/components/knowledge/BaseStateBadge";
import SourceHealthLabel from "@/components/common/SourceHealthLabel";
import HealthBar from "@/components/common/HealthBar";
import ActionIcon from "@/components/common/ActionIcon";
import EmptyState from "@/components/common/EmptyState";
import Spinner from "@/components/common/Spinner";
import { errorMessage } from "@/lib/api/envelope";
import { statusOf, type OperationView } from "@/lib/api/operations";
import {
  checkKnowledge,
  deleteKnowledge,
  downloadExportArchive,
  exportKnowledge,
  listKnowledge,
  type KnowledgeBase,
  type RefreshReport,
} from "@/lib/api/knowledge";
import { autoCheckText, checkAllText, failureText } from "@/lib/sourceHealth";
import { baseActions, baseState } from "@/lib/kbState";
import { useOperations } from "@/lib/useOperations";
import { useCompletedOps } from "@/lib/useCompletedOps";

interface Props {
  notify: (n: Notice) => void;
  onError: (e: unknown) => void;
}

// KbList is the knowledge-bases list: a table of bases (each name opens it)
// with source counts, health and per-row export/delete actions, plus create
// and import, and a check for updates of every base. Export, import and the
// checks run as tracked operations. Legacy (pre-v1) bases offer only Delete; read-only
// bases offer Open and Export but not Delete.
export default function KbList({ notify, onError }: Props) {
  const { track } = useOperations();
  const [bases, setBases] = useState<KnowledgeBase[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);

  const [showCreate, setShowCreate] = useState(false);
  const [showImport, setShowImport] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<KnowledgeBase | null>(null);
  const [deleting, setDeleting] = useState(false);
  const createTipId = useId();
  const importTipId = useId();
  const checkTipId = useId();

  // A check of every base: one check operation per base, summed up in one
  // notification when the last one finishes.
  const checkAll = useRef<{ pending: Set<string>; reports: RefreshReport[]; problems: string[] } | null>(null);
  const [checkingAll, setCheckingAll] = useState(false);

  // Track which operation id belongs to which flow, so completion can download
  // (export) or refresh (import) appropriately.
  const opKinds = useRef<Record<string, { kind: "export" | "import"; name: string }>>({});

  const load = useCallback(async () => {
    setLoadError(null);
    try {
      // Subscribed bases are listed on the Google Drive tab.
      setBases((await listKnowledge()).filter((b) => !b.subscription));
    } catch (e) {
      setBases(null);
      setLoadError(errorMessage(e));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  // finishCheckAll reports a finished check of every base and reloads the
  // list, whose health now shows what the checks found.
  const finishCheckAll = useCallback(() => {
    const run = checkAll.current;
    checkAll.current = null;
    setCheckingAll(false);
    if (!run) return;
    notify({
      kind: run.problems.length > 0 ? "caution" : "positive",
      message: checkAllText(run.reports),
      details: run.problems,
    });
    void load();
  }, [notify, load]);

  const onComplete = useCallback(
    (op: OperationView) => {
      const run = checkAll.current;
      if (run?.pending.has(op.id)) {
        run.pending.delete(op.id);
        const report = op.metadata as unknown as RefreshReport | undefined;
        if (report?.action) {
          run.reports.push(report);
          run.problems.push(...(report.failures ?? []).map((f) => `${report.base}: ${failureText(f)}`));
        }
        if (statusOf(op) !== "succeeded") run.problems.push(op.err || op.description);
        if (run.pending.size === 0) finishCheckAll();
        return;
      }
      // An automatic check by ragd: show its findings in the health column.
      if (/^Checking .*\(automatic\)$/.test(op.description)) {
        void load();
        return;
      }
      const entry = opKinds.current[op.id];
      if (!entry) return;
      delete opKinds.current[op.id];
      if (statusOf(op) !== "succeeded") {
        notify({ kind: "negative", message: op.err || `${entry.kind} failed.` });
        return;
      }
      if (entry.kind === "export") {
        void downloadExportArchive(entry.name, op.id, `${entry.name}.tar.gz`)
          .then(() => notify({ kind: "positive", message: `Export ready — downloading ${entry.name}.tar.gz.` }))
          .catch((e) => notify({ kind: "negative", message: errorMessage(e) }));
      } else {
        notify({ kind: "positive", message: "Knowledge base imported." });
        void load();
      }
    },
    [notify, load, finishCheckAll]
  );

  useCompletedOps(onComplete);

  // onCheckAll starts a check of every base that can be checked: not legacy,
  // not read-only and not empty. Uploaded files are skipped by each check.
  const onCheckAll = async () => {
    const targets = (bases ?? []).filter((b) => !b.legacy && !b.read_only && b.source_count > 0);
    if (targets.length === 0) {
      notify({ kind: "positive", message: "There are no sources to check." });
      return;
    }
    const run = { pending: new Set<string>(), reports: [] as RefreshReport[], problems: [] as string[] };
    checkAll.current = run;
    setCheckingAll(true);
    for (const b of targets) {
      try {
        const op = await checkKnowledge(b.name);
        run.pending.add(op.id);
        track(op);
      } catch (e) {
        run.problems.push(`${b.name}: ${errorMessage(e)}`);
      }
    }
    if (run.pending.size === 0) finishCheckAll();
  };

  const onExport = async (name: string) => {
    try {
      const op = await exportKnowledge(name);
      opKinds.current[op.id] = { kind: "export", name };
      track(op);
      notify({ kind: "positive", message: `Exporting “${name}” — the download starts when it completes.` });
    } catch (e) {
      onError(e);
    }
  };

  const onDelete = async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await deleteKnowledge(deleteTarget.name);
      notify({ kind: "positive", message: `Knowledge base “${deleteTarget.name}” deleted.` });
      setDeleteTarget(null);
      await load();
    } catch (e) {
      notify({ kind: "negative", message: errorMessage(e) });
    } finally {
      setDeleting(false);
    }
  };

  const legacyCount = bases?.filter((b) => b.legacy).length ?? 0;
  const autoHours = bases?.find((b) => b.source_health)?.source_health?.auto_check_hours;

  return (
    <>
      <div className="kb__header">
        <p className="kb__intro u-text--muted">
          Build local knowledge bases and chat with them. Create one here or with{" "}
          <code>rag-cli.rag k create &lt;name&gt;</code>.
        </p>
        <div className="kb__actions">
          {bases && bases.some((b) => !b.legacy && !b.read_only && b.source_count > 0) && (
            <button
              type="button"
              className="p-button u-no-margin--bottom action-button p-tooltip--btm-right app-tooltip"
              aria-describedby={checkTipId}
              disabled={checkingAll}
              onClick={() => void onCheckAll()}
            >
              {checkingAll ? (
                <>
                  <i className="p-icon--spinner u-animation--spin" aria-hidden="true" /> Checking…
                </>
              ) : (
                <>
                  <ActionIcon name="check" />
                  Check for updates
                </>
              )}
              <span className="p-tooltip__message" role="tooltip" id={checkTipId}>
                Compares every web page and repository in every base with its origin. Nothing is
                re-ingested: open a base to update its changed sources.
                {autoHours !== undefined && ` ${autoCheckText(autoHours)}.`}
              </span>
            </button>
          )}
          <button
            type="button"
            className="p-button--positive u-no-margin--bottom action-button p-tooltip--btm-right app-tooltip"
            aria-describedby={createTipId}
            onClick={() => setShowCreate(true)}
          >
            <ActionIcon name="create" />
            Create
            <span className="p-tooltip__message" role="tooltip" id={createTipId}>
              Create an empty knowledge base, then ingest documents, web pages or repositories into it.
            </span>
          </button>
          <button
            type="button"
            className="p-button u-no-margin--bottom action-button p-tooltip--btm-right app-tooltip"
            aria-describedby={importTipId}
            onClick={() => setShowImport(true)}
          >
            <ActionIcon name="import" />
            Import
            <span className="p-tooltip__message" role="tooltip" id={importTipId}>
              Restore a knowledge base from an archive exported from this app or the CLI.
            </span>
          </button>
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

      {!bases && !loadError && <Spinner label="Loading knowledge bases…" />}

      {legacyCount > 0 && (
        <div className="p-notification--caution" role="status">
          <div className="p-notification__content">
            <h3 className="p-notification__title">
              {legacyCount} knowledge base{legacyCount === 1 ? " was" : "s were"} created before v1
            </h3>
            <p className="p-notification__message">
              Legacy bases can no longer be searched, changed or exported. Delete each one, then
              re-create it and ingest its sources again, or import a current archive of it:{" "}
              <code>rag-cli.rag k delete &lt;name&gt;</code>
            </p>
          </div>
        </div>
      )}

      {bases && bases.length === 0 && !loadError && (
        <EmptyState
          headline="No custom knowledge bases yet."
          guidance="Create one to start ingesting documents and chatting with them."
          command="rag-cli.rag k create <name>"
          action={
            <button
              type="button"
              className="p-button--positive u-no-margin--bottom action-button"
              onClick={() => setShowCreate(true)}
            >
              <ActionIcon name="create" />
              Create
            </button>
          }
        />
      )}

      {bases && bases.length > 0 && (
        <div className="kb__table-wrap kb__table-wrap--list">
          <table aria-label="Knowledge bases">
            <thead>
              <tr>
                <th>Name</th>
                <th className="u-align--right">Sources</th>
                <th>Health</th>
                <th className="u-align--right kb__actions-col">Actions</th>
              </tr>
            </thead>
            <tbody>
              {bases.map((base) => {
                const state = baseState(base);
                const actions = baseActions(state);
                return (
                  <tr key={base.name}>
                    <td>
                      {actions.open ? (
                        <Link href={{ pathname: "/knowledge/", query: { kb: base.name } }}>{base.name}</Link>
                      ) : (
                        <span className="kb-list__name--legacy">{base.name}</span>
                      )}
                      <BaseStateBadge state={state} />
                    </td>
                    <td className="u-align--right">{state === "legacy" ? "—" : base.source_count}</td>
                    <td className="kb-list__health-cell">
                      {base.source_health?.worst ? (
                        // The worst state in words, and the split across
                        // states as a bar with its numbers in a tooltip.
                        <span className="kb-list__health">
                          <SourceHealthLabel state={base.source_health.worst} />
                          <HealthBar counts={base.source_health.counts} />
                        </span>
                      ) : (
                        "—"
                      )}
                    </td>
                    <td className="u-align--right kb__actions-col">
                      <div className="kb-actions-cell">
                        {actions.export && (
                          <button
                            type="button"
                            className="p-button--base kb-action action-button u-no-margin--bottom"
                            aria-label={`Export ${base.name}`}
                            onClick={() => void onExport(base.name)}
                          >
                            <ActionIcon name="export" />
                            Export
                          </button>
                        )}
                        {actions.delete && (
                          <button
                            type="button"
                            className="p-button--base kb-action kb-action--danger u-no-margin--bottom"
                            aria-label={`Delete ${base.name}`}
                            onClick={() => setDeleteTarget(base)}
                          >
                            Delete
                          </button>
                        )}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      {showCreate && (
        <CreateKbModal
          onCreated={(name) => {
            setShowCreate(false);
            notify({ kind: "positive", message: `Knowledge base “${name}” created.` });
            void load();
          }}
          onClose={() => setShowCreate(false)}
        />
      )}

      {showImport && (
        <ImportModal
          onStarted={(op) => {
            setShowImport(false);
            opKinds.current[op.id] = { kind: "import", name: "" };
            track(op);
            notify({ kind: "positive", message: "Importing knowledge base…" });
          }}
          onClose={() => setShowImport(false)}
        />
      )}

      {deleteTarget && (
        <ConfirmModal
          title="Delete knowledge base"
          confirmLabel="Delete"
          confirmPhrase={deleteTarget.name}
          destructive
          busy={deleting}
          onConfirm={() => void onDelete()}
          onClose={() => setDeleteTarget(null)}
        >
          {deleteTarget.legacy ? (
            <p>
              Deletes this legacy knowledge base, its content and its old source records. This cannot
              be undone.
            </p>
          ) : (
            <p>
              Deletes the index and all {deleteTarget.source_count} ingested source
              {deleteTarget.source_count === 1 ? "" : "s"}. This cannot be undone.
            </p>
          )}
        </ConfirmModal>
      )}
    </>
  );
}
