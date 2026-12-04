"use client";

import { useEffect, useId, useState, type ReactNode } from "react";
import ActionIcon from "@/components/common/ActionIcon";
import SourceHealthLabel from "@/components/common/SourceHealthLabel";
import type { RefreshScope, RepoIngest, SourceMetadata } from "@/lib/api/knowledge";
import { absoluteTime, relativeTime } from "@/lib/relativeTime";
import { ageText, dueText, refreshable } from "@/lib/sourceHealth";
import { groupSources, pathInRepo, type RepoGroup } from "@/lib/sourceGroups";
import { tokenInUseText } from "@/lib/repoTokens";

interface Props {
  name: string;
  // shown are the sources the health filter lets through; filtering is true
  // while the filter has a state chosen.
  shown: SourceMetadata[];
  ingests: RepoIngest[];
  filtering: boolean;
  // canChange offers the actions that change the base (check, refresh,
  // verify, forget, token); a read-only base only offers Metadata.
  canChange: boolean;
  runningRefresh: boolean;
  verifying: ReadonlySet<string>;
  onRefresh: (action: "check" | "refresh", scope: RefreshScope) => void;
  onVerify: (src: SourceMetadata) => void;
  onMetadata: (src: SourceMetadata) => void;
  onForget: (src: SourceMetadata) => void;
  onToken: (ingest: RepoIngest) => void;
}

function sourceKind(src: SourceMetadata): string {
  const kind = src.origin?.kind ?? "";
  if (kind === "" || kind === "upload") return "File";
  if (kind === "url") return "Web page";
  return kind === "github" ? "GitHub" : kind === "gitea" ? "Gitea" : kind;
}

// SourceList lists a base's sources as items of two lines: what the source is
// on the first, the smaller facts about it on the second, so a name keeps the
// width of the row. Files from a repository ingest are nested under their
// repository, which carries the repository's own check, refresh and token.
// Tip puts a tooltip on a row button: the message, shown on hover and focus,
// that the button names with aria-describedby.
function Tip({ id, children }: { id: string; children: ReactNode }) {
  return (
    <span className="p-tooltip__message" role="tooltip" id={id}>
      {children}
    </span>
  );
}

const TIP_BUTTON = "p-button--base kb-action action-button u-no-margin--bottom p-tooltip--btm-right app-tooltip";

const CHECK_TIP = "Compares it with its origin. Nothing is re-ingested: if it changed, it is marked Update available.";
const UPDATE_TIP = "Re-ingests what changed upstream. Unchanged content is not re-embedded.";

export default function SourceList(props: Props) {
  const { shown, ingests, filtering, name } = props;
  const { groups, others } = groupSources(shown, ingests, filtering);
  // toggled holds the repositories opened (or, while filtering, closed) by
  // hand: repositories start closed, and open while a filter is chosen so the
  // matching files show. Choosing a filter starts over.
  const [toggled, setToggled] = useState<ReadonlySet<string>>(new Set());
  useEffect(() => setToggled(new Set()), [filtering]);
  const toggle = (id: string) =>
    setToggled((t) => {
      const next = new Set(t);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });

  return (
    <ul className="source-list" aria-label={`Sources in ${name}`}>
      {groups.map((g) => (
        <RepoItem
          key={g.ingest.group_id}
          group={g}
          open={filtering !== toggled.has(g.ingest.group_id)}
          onToggle={() => toggle(g.ingest.group_id)}
          {...props}
        />
      ))}
      {others.map((src) => (
        <SourceItem key={src.source_id} src={src} {...props} />
      ))}
    </ul>
  );
}

function RepoItem({
  group,
  open,
  onToggle,
  canChange,
  runningRefresh,
  onRefresh,
  onToken,
  ...rest
}: Props & { group: RepoGroup<SourceMetadata>; open: boolean; onToggle: () => void }) {
  const filesId = useId();
  const checkTip = useId();
  const updateTip = useId();
  const tokenTip = useId();
  const g = group.ingest;
  const repo = g.origin.location;
  const worstCount = group.worst ? group.counts[group.worst] : 0;
  // Update is offered once a check found something to apply: changed or
  // removed files, or new files upstream.
  const pending = !g.check?.error && (group.counts.update_available > 0 || (g.check?.added_upstream ?? 0) > 0);
  const tokenText = tokenInUseText(g);
  return (
    <li className="source-list__group">
      <div className="source-item source-item--repo">
        <div className="source-item__main">
          <button
            type="button"
            className="source-item__toggle"
            aria-expanded={open}
            aria-controls={filesId}
            disabled={group.sources.length === 0}
            onClick={onToggle}
          >
            <svg
              className="source-item__chevron"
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
              <path d="m9 6 6 6-6 6" />
            </svg>
            <span className="source-item__name">{repo}</span>
          </button>
          <div className="source-item__meta">
            <span>{g.branch}</span>
            <span>
              {g.path_filter || "whole repository"}
              {g.extensions && g.extensions.length > 0 && ` (${g.extensions.join(", ")})`}
            </span>
            <span>
              {group.sources.length === g.files || !rest.filtering
                ? `${g.files} file${g.files === 1 ? "" : "s"}`
                : `${group.sources.length} of ${g.files} files`}
            </span>
            <span title={g.check ? absoluteTime(g.check.checked_at) : undefined}>
              {g.check ? `Checked ${relativeTime(g.check.checked_at)}` : "Never checked"}
            </span>
            {g.check && g.check.added_upstream > 0 && (
              <strong>
                {g.check.added_upstream} new file{g.check.added_upstream === 1 ? "" : "s"} upstream
              </strong>
            )}
            <span className="source-item__id">ID {g.group_id}</span>
          </div>
        </div>
        <div className="source-item__health">
          {g.check?.error ? (
            <SourceHealthLabel state="error" />
          ) : (
            group.worst && <SourceHealthLabel state={group.worst} />
          )}
          {group.worst && !g.check?.error && group.sources.length > 0 && (
            <span className="p-text--small u-text--muted u-no-margin--bottom">
              {worstCount === group.sources.length ? "all files" : `${worstCount} of ${group.sources.length} files`}
            </span>
          )}
        </div>
        {canChange && (
          <div className="source-item__actions">
            {pending && (
              <button
                type="button"
                className={TIP_BUTTON}
                aria-label={`Update ${repo}`}
                aria-describedby={updateTip}
                disabled={runningRefresh}
                onClick={() => onRefresh("refresh", { group: g.group_id })}
              >
                <ActionIcon name="refresh" />
                Update
                <Tip id={updateTip}>
                  Re-ingests the files that changed, adds new files and removes files deleted
                  upstream. Unchanged files are not re-embedded.
                </Tip>
              </button>
            )}
            <button
              type="button"
              className={TIP_BUTTON}
              aria-label={`Check ${repo} for changes`}
              aria-describedby={checkTip}
              disabled={runningRefresh}
              onClick={() => onRefresh("check", { group: g.group_id })}
            >
              <ActionIcon name="check" />
              Check
              <Tip id={checkTip}>
                Compares the repository with its files here. Nothing is re-ingested: changed files are
                marked Update available.
              </Tip>
            </button>
            <button
              type="button"
              className={[TIP_BUTTON, g.token_in_use && "kb-action--set"].filter(Boolean).join(" ")}
              aria-label={`Change the token for ${repo}`}
              aria-describedby={tokenTip}
              onClick={() => onToken(g)}
            >
              <ActionIcon name="token" />
              Token
              <Tip id={tokenTip}>{tokenText}</Tip>
            </button>
          </div>
        )}
      </div>
      {g.check?.error && (
        <p className="source-item__error" role="note">
          <strong>Check failed:</strong> {g.check.error}
        </p>
      )}
      {open && group.sources.length > 0 && (
        <ul className="source-list source-list--nested" id={filesId} aria-label={`Files from ${repo}`}>
          {group.sources.map((src) => (
            <SourceItem
              key={src.source_id}
              src={src}
              repository={repo}
              canChange={canChange}
              runningRefresh={runningRefresh}
              onRefresh={onRefresh}
              onToken={onToken}
              {...rest}
            />
          ))}
        </ul>
      )}
    </li>
  );
}

function SourceItem({
  src,
  repository,
  canChange,
  runningRefresh,
  verifying,
  onRefresh,
  onVerify,
  onMetadata,
  onForget,
}: Props & { src: SourceMetadata; repository?: string }) {
  const checkTip = useId();
  const updateTip = useId();
  const confirmTip = useId();
  const metaTip = useId();
  const h = src.health;
  const title = repository ? pathInRepo(src, repository) : src.title || src.file_name || src.source_id;
  // The ID is worth showing when the name does not already say it.
  const showId = !repository && title !== src.source_id;
  const healthTitle =
    src.check?.result === "removed_upstream"
      ? "Removed upstream: refreshing removes it from this base"
      : h
        ? dueText(h, absoluteTime(h.due_at))
        : undefined;
  return (
    <li className="source-item">
      <div className="source-item__lead">
        <button
          type="button"
          className="p-button--base kb-action kb-action--icon u-no-margin--bottom p-tooltip"
          aria-label={`Metadata of ${src.source_id}`}
          aria-describedby={metaTip}
          onClick={() => onMetadata(src)}
        >
          <span className="p-tooltip__message" role="tooltip" id={metaTip}>
            Metadata
          </span>
          <ActionIcon name="metadata" />
        </button>
      </div>
      <div className="source-item__main">
        <div className="source-item__name">{title}</div>
        <div className="source-item__meta">
          {!repository && <span>{sourceKind(src)}</span>}
          {src.label && <span>Label: {src.label}</span>}
          {src.ingested_at && <span title={absoluteTime(src.ingested_at)}>Ingested {relativeTime(src.ingested_at)}</span>}
          {src.origin?.kind === "url" && src.origin.location !== title && (
            <span className="source-item__location" title={src.origin.location}>
              {src.origin.location}
            </span>
          )}
          {showId && <span className="source-item__id">ID {src.source_id}</span>}
        </div>
      </div>
      <div className="source-item__health" title={healthTitle}>
        {h ? (
          <>
            <SourceHealthLabel state={h.state} />
            {src.check?.error ? (
              <span className="p-text--small u-text--muted u-no-margin--bottom" title={src.check.error}>
                Last check failed
              </span>
            ) : (
              h.state !== "error" && (
                <span className="p-text--small u-text--muted u-no-margin--bottom">{h.age_days === 0 ? "Changed today" : `${ageText(h.age_days)} old`}</span>
              )
            )}
          </>
        ) : (
          src.status === "processing" && <span className="p-text--small u-text--muted u-no-margin--bottom">Ingesting…</span>
        )}
      </div>
      <div className="source-item__actions">
        {canChange && h?.state === "update_available" && (
          <button
            type="button"
            className={TIP_BUTTON}
            aria-label={`Update ${src.source_id} from its origin`}
            aria-describedby={updateTip}
            disabled={runningRefresh}
            onClick={() => onRefresh("refresh", { source: src.source_id })}
          >
            <ActionIcon name="refresh" />
            Update
            <Tip id={updateTip}>
              {src.check?.result === "removed_upstream"
                ? "Removes it from this base: it was deleted upstream."
                : UPDATE_TIP}
            </Tip>
          </button>
        )}
        {canChange && h && refreshable(src) && h.state !== "update_available" && (h.state !== "error" || !!src.check?.error) && (
          <button
            type="button"
            className={TIP_BUTTON}
            aria-label={`Check ${src.source_id} against its origin`}
            aria-describedby={checkTip}
            disabled={runningRefresh}
            onClick={() => onRefresh("check", { source: src.source_id })}
          >
            <ActionIcon name="check" />
            Check
            <Tip id={checkTip}>{CHECK_TIP}</Tip>
          </button>
        )}
        {canChange && h && !refreshable(src) && h.state !== "error" && h.state !== "update_available" && (
          <button
            type="button"
            className={TIP_BUTTON}
            aria-label={`Confirm ${src.source_id} is current`}
            aria-describedby={confirmTip}
            disabled={verifying.has(src.source_id)}
            onClick={() => onVerify(src)}
          >
            {verifying.has(src.source_id) ? (
              <>
                <i className="p-icon--spinner u-animation--spin" aria-hidden="true" /> Saving…
              </>
            ) : (
              <>
                <ActionIcon name="confirm" />
                Confirm current
              </>
            )}
            <Tip id={confirmTip}>
              You checked it and it is still accurate: restarts its review clock. The content is not
              changed.
            </Tip>
          </button>
        )}
        {canChange && (
          <button
            type="button"
            className="p-button--base kb-action kb-action--danger u-no-margin--bottom"
            aria-label={`Forget ${src.source_id}`}
            onClick={() => onForget(src)}
          >
            Forget
          </button>
        )}
      </div>
    </li>
  );
}
