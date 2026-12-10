import {
  deleteSync,
  downloadFile,
  getSync,
  patchAsync,
  patchSync,
  postAsync,
  postAsyncForm,
  postSync,
  putSync,
} from "./envelope";
import type { OperationView } from "./operations";
import type { SubscriptionSummary } from "./subscriptions";

// HealthState is a source's health: fresh, aging (the last quarter of its
// review interval), stale (past it), update_available (its last check found
// the origin changed or the file gone upstream) or error (its ingest failed).
export type HealthState = "fresh" | "aging" | "stale" | "update_available" | "error";

// SourceHealth is a source's health state, age in whole days and the time it
// passes its review interval (UTC "YYYY-MM-DD HH:MM:SS").
export interface SourceHealth {
  state: HealthState;
  age_days: number;
  due_at: string;
}

// CheckResult is what a check found for a source.
export type CheckResult = "up_to_date" | "update_available" | "removed_upstream";

// SourceCheck is a source's last check against its origin; error is set when
// the last attempt failed (result is then the previous one).
export interface SourceCheck {
  result?: CheckResult;
  checked_at: string;
  error?: string;
}

// HealthCounts is the number of a base's sources in each state.
export interface HealthCounts {
  fresh: number;
  aging: number;
  stale: number;
  update_available: number;
  error: number;
}

// BaseHealth summarises a custom base's source health. worst is absent when
// no source has a state.
export interface BaseHealth {
  review_interval_days: number;
  interval_overridden: boolean;
  counts: HealthCounts;
  worst?: HealthState;
  // auto_check_hours: how often ragd checks web pages and repositories on its
  // own (knowledge.check.hours); 0 when it does not.
  auto_check_hours?: number;
}

// KnowledgeBase is the API view of a knowledge base from GET /1.0/knowledge,
// matching the daemon's knowledgeBaseSummary.
export interface KnowledgeBase {
  name: string;
  index: string;
  health?: string;
  status?: string;
  docs_count?: string;
  store_size?: string;
  source_count: number;
  // legacy: created before v1 knowledge storage; it can only be deleted.
  legacy?: boolean;
  // read_only: maintained by the feature that owns it; it can be searched and
  // exported, but not changed or deleted.
  read_only?: boolean;
  // subscription: set for a base kept in step with a Drive archive; it is
  // listed on the Google Drive tab, not the Custom sources one.
  subscription?: SubscriptionSummary;
  // source_health: a custom base's source health; absent for subscribed and
  // legacy bases. (health is OpenSearch's index health.)
  source_health?: BaseHealth;
}

// KnowledgeBaseDetail is the view from GET /1.0/knowledge/{name}.
export interface KnowledgeBaseDetail {
  name: string;
  index: string;
  chunk_count: number;
  source_count: number;
  default_label?: string;
  default_label_stored?: boolean;
  legacy?: boolean;
  read_only?: boolean;
  subscription?: SubscriptionSummary;
  source_health?: BaseHealth;
}

// SourceOrigin is where a source's content came from: an uploaded file, a web
// page, or a file in a GitHub or Gitea repository (with its blob hash and the
// repository group it was ingested with).
export interface SourceOrigin {
  kind: "upload" | "url" | "github" | "gitea" | string;
  location: string;
  version?: string;
  group_id?: string;
}

// SourceMetadata mirrors the daemon's stored source record. Fields beyond the
// core few are optional because older/partial records may omit them.
export interface SourceMetadata {
  source_id: string;
  file_name?: string;
  origin?: SourceOrigin;
  content_type?: string;
  title?: string;
  author?: string;
  language?: string;
  index_name?: string;
  chunk_count?: number;
  content_length?: number;
  label?: string;
  status?: string;
  ingested_at?: string;
  updated_at?: string;
  last_checked_at?: string;
  last_changed_at?: string;
  last_verified_at?: string | null;
  verified_by?: string;
  review_interval_days?: number | null;
  description?: string;
  description_source?: string;
  // health: absent while the source is being ingested and in a subscribed base.
  health?: SourceHealth;
  // check: the last check against the origin, for URL and repository
  // sources; absent until the first.
  check?: SourceCheck;
  [key: string]: unknown;
}

// EngineInitResult carries the model IDs reported by the engine-init operation.
// The daemon reports each ID as soon as it resolves it — so they are present on a
// failed operation too — and flags whether it managed to persist the ID to the
// package configuration itself.
export interface EngineInitResult {
  embedding_model_id?: string;
  rerank_model_id?: string;
  embedding_model_id_persisted?: boolean;
  rerank_model_id_persisted?: boolean;
}

// BatchItem is one entry of a batch ingest request (JSON), mirroring the
// daemon's ingestItem.
export interface BatchItem {
  source_id?: string;
  type: "url" | "github" | "gitea" | "file";
  url?: string;
  source?: string;
  branch?: string;
  path?: string;
  extensions?: string[];
  label?: string;
  // token_label names a stored repository token (github/gitea); unset reads
  // the repository without a token.
  token_label?: string;
}

// listKnowledge fetches the available knowledge bases, sorted alphabetically by
// name (case-insensitive). Returns an empty array when the knowledge backend is
// unconfigured or empty.
export async function listKnowledge(): Promise<KnowledgeBase[]> {
  const bases = await getSync<KnowledgeBase[] | null>("/1.0/knowledge");
  return (bases ?? []).sort((a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: "base" }));
}

// getKnowledge fetches a single base's detail (chunk + source counts).
export async function getKnowledge(name: string): Promise<KnowledgeBaseDetail> {
  return getSync<KnowledgeBaseDetail>(`/1.0/knowledge/${encodeURIComponent(name)}`);
}

// createKnowledge creates a base (sync). Rejects with ApiError on conflict.
// defaultLabel optionally sets the base's default knowledge label.
export async function createKnowledge(name: string, defaultLabel?: string): Promise<KnowledgeBase> {
  return postSync<KnowledgeBase>("/1.0/knowledge", {
    name,
    default_label: defaultLabel || undefined,
  });
}

// deleteKnowledge removes a base and its source metadata (sync).
export async function deleteKnowledge(name: string): Promise<void> {
  await deleteSync(`/1.0/knowledge/${encodeURIComponent(name)}`);
}

// setKnowledgeLabel sets a base's default knowledge label. Without backfill the
// update is synchronous and resolves to null; with applyToExisting the daemon
// backfills unlabeled chunks and sources, and the operation to track is
// returned.
export async function setKnowledgeLabel(
  name: string,
  label: string,
  applyToExisting: boolean
): Promise<OperationView | null> {
  const path = `/1.0/knowledge/${encodeURIComponent(name)}`;
  const body = { default_label: label, apply_to_existing: applyToExisting };
  if (applyToExisting) {
    const { metadata } = await patchAsync<OperationView>(path, body);
    return metadata;
  }
  await patchSync(path, body);
  return null;
}

// setReviewInterval sets a base's own review interval in days, or clears it
// (null) so the base uses the knowledge.review.days default (sync).
export async function setReviewInterval(name: string, days: number | null): Promise<void> {
  await patchSync(`/1.0/knowledge/${encodeURIComponent(name)}`, { review_interval_days: days });
}

// verifySource records that a source was checked and is still right, which
// restarts its review clock, and returns its updated metadata with health.
export async function verifySource(name: string, id: string): Promise<SourceMetadata> {
  return postSync<SourceMetadata>(
    `/1.0/knowledge/${encodeURIComponent(name)}/sources/${encodeURIComponent(id)}/verify`,
    {}
  );
}

// listSources returns a base's ingested sources ([] when none).
export async function listSources(name: string): Promise<SourceMetadata[]> {
  const sources = await getSync<SourceMetadata[] | null>(
    `/1.0/knowledge/${encodeURIComponent(name)}/sources`
  );
  return sources ?? [];
}

// getSource returns one source's metadata.
export async function getSource(name: string, id: string): Promise<SourceMetadata> {
  return getSync<SourceMetadata>(
    `/1.0/knowledge/${encodeURIComponent(name)}/sources/${encodeURIComponent(id)}`
  );
}

// forgetSource removes a source's chunks and metadata (sync).
export async function forgetSource(name: string, id: string): Promise<void> {
  await deleteSync(
    `/1.0/knowledge/${encodeURIComponent(name)}/sources/${encodeURIComponent(id)}`
  );
}

// ForgottenRepoIngest is what forgetting a repository ingest removed.
export interface ForgottenRepoIngest {
  group_id: string;
  repository: string;
  sources_removed: number;
  chunks_removed: number;
}

// forgetRepoIngest forgets a repository ingest and every file ingested from it.
export async function forgetRepoIngest(name: string, groupId: string): Promise<ForgottenRepoIngest> {
  return deleteSync<ForgottenRepoIngest>(
    `/1.0/knowledge/${encodeURIComponent(name)}/groups/${encodeURIComponent(groupId)}`
  );
}

// initEngine starts the knowledge-engine initialization operation, returning the
// operation view to track.
export async function initEngine(): Promise<OperationView> {
  const { metadata } = await postAsync<OperationView>("/1.0/knowledge-engine");
  return metadata;
}

// ingestFile uploads a document to a base and returns the operation to track.
// label optionally overrides the base's default knowledge label.
export async function ingestFile(
  name: string,
  file: File,
  sourceId: string,
  force: boolean,
  label?: string
): Promise<OperationView> {
  const form = new FormData();
  form.append("file", file);
  if (sourceId) form.append("source_id", sourceId);
  if (force) form.append("force", "true");
  if (label) form.append("label", label);
  const { metadata } = await postAsyncForm<OperationView>(
    `/1.0/knowledge/${encodeURIComponent(name)}/sources`,
    form
  );
  return metadata;
}

// ingestUrl ingests a URL into a base and returns the operation to track.
// label optionally overrides the base's default knowledge label.
export async function ingestUrl(
  name: string,
  url: string,
  sourceId: string,
  force: boolean,
  label?: string
): Promise<OperationView> {
  const { metadata } = await postAsync<OperationView>(
    `/1.0/knowledge/${encodeURIComponent(name)}/sources`,
    { url, source_id: sourceId || undefined, force, label: label || undefined }
  );
  return metadata;
}

// RepoPreview is the daemon's view of the files a repo ingest would match:
// a bounded sample of paths, the full match count, and whether the upstream
// listing was truncated.
export interface RepoPreview {
  files: string[];
  total: number;
  truncated: boolean;
}

// previewRepo lists the files a github/gitea batch item would ingest, without
// ingesting. Fails when its token label is unknown or not bound to the
// repository, or (for a private repository) with a hint naming the token.
export async function previewRepo(
  item: Pick<BatchItem, "type" | "source" | "branch" | "path" | "extensions" | "token_label">
): Promise<RepoPreview> {
  const preview = await postSync<RepoPreview>("/1.0/knowledge/repo-preview", {
    type: item.type,
    source: item.source,
    branch: item.branch || undefined,
    path: item.path || undefined,
    extensions: item.extensions?.length ? item.extensions : undefined,
    token_label: item.token_label || undefined,
  });
  return { ...preview, files: preview.files ?? [] };
}

// ingestBatch runs a batch of items as a single operation.
export async function ingestBatch(
  name: string,
  batch: BatchItem[],
  force: boolean
): Promise<OperationView> {
  const { metadata } = await postAsync<OperationView>(
    `/1.0/knowledge/${encodeURIComponent(name)}/sources`,
    { batch, force }
  );
  return metadata;
}

// exportKnowledge starts an export operation and returns the operation to track.
export async function exportKnowledge(name: string): Promise<OperationView> {
  const { metadata } = await postAsync<OperationView>(
    `/1.0/knowledge/${encodeURIComponent(name)}/export`,
    {}
  );
  return metadata;
}

// publishKnowledge starts publishing a base to a Drive folder as a tracked
// operation.
export async function publishKnowledge(name: string, folderUrl: string): Promise<OperationView> {
  const { metadata } = await postAsync<OperationView>(`/1.0/knowledge/${encodeURIComponent(name)}/publish`, {
    folder_url: folderUrl,
  });
  return metadata;
}

// PublishReport is a finished publish's operation metadata.
export interface PublishReport {
  base: string;
  file: { id: string; name: string; size: number; web_link: string };
  folder_id: string;
  removed: number;
  warnings?: string[];
}

// downloadExportArchive fetches a completed export's archive to the browser.
// opId is the bare operation id (not the /1.0/operations/ path).
export async function downloadExportArchive(
  name: string,
  opId: string,
  filename: string
): Promise<void> {
  await downloadFile(
    `/1.0/knowledge/${encodeURIComponent(name)}/export/${encodeURIComponent(opId)}/archive`,
    filename
  );
}

// importKnowledge uploads an archive and starts an import operation.
export async function importKnowledge(
  archive: File,
  targetName: string,
  force: boolean
): Promise<OperationView> {
  const form = new FormData();
  form.append("archive", archive);
  if (targetName) form.append("name", targetName);
  if (force) form.append("force", "true");
  const { metadata } = await postAsyncForm<OperationView>("/1.0/knowledge/import", form);
  return metadata;
}

// RefreshScope limits a check or refresh to one source, a list of sources
// (uploaded files among them are skipped) or one repository ingest; empty
// covers every refreshable source of the base.
export interface RefreshScope {
  source?: string;
  sources?: string[];
  group?: string;
}

// RefreshReport is a finished check or refresh operation's metadata.
export interface RefreshReport {
  action: "check" | "refresh";
  base: string;
  up_to_date?: number;
  update_available?: number;
  removed_upstream?: number;
  added_upstream?: number;
  updated?: number;
  added?: number;
  removed?: number;
  unchanged?: number;
  skipped: number;
  failed: number;
  failures?: { source?: string; group?: string; error: string }[];
}

// checkKnowledge starts a check of a base (or one source or repository
// ingest) against the origin, as an operation.
export async function checkKnowledge(name: string, scope: RefreshScope = {}): Promise<OperationView> {
  const { metadata } = await postAsync<OperationView>(`/1.0/knowledge/${encodeURIComponent(name)}/check`, scope);
  return metadata;
}

// refreshKnowledge starts a refresh of a base (or one source or repository
// ingest) from the origin, as an operation.
export async function refreshKnowledge(name: string, scope: RefreshScope = {}): Promise<OperationView> {
  const { metadata } = await postAsync<OperationView>(`/1.0/knowledge/${encodeURIComponent(name)}/refresh`, scope);
  return metadata;
}

// RepoIngest is a repository ingest of a base, from GET .../groups.
export interface RepoIngest {
  group_id: string;
  origin: { kind: string; location: string };
  source?: string;
  // token_label is the chosen token: a stored label, "none" for no token,
  // or unset for the forge's default.
  token_label?: string;
  // token_in_use is the label its checks actually send (unset: none), and
  // token_default whether that is the forge's default token.
  token_in_use?: string;
  token_default?: boolean;
  branch: string;
  path_filter: string;
  extensions: string[] | null;
  files: number;
  ingested_at: string;
  last_checked_at: string;
  check?: { checked_at: string; added_upstream: number; error?: string };
}

// listRepoIngests lists a base's repository ingests ([] when none).
export async function listRepoIngests(name: string): Promise<RepoIngest[]> {
  return (await getSync<RepoIngest[] | null>(`/1.0/knowledge/${encodeURIComponent(name)}/groups`)) ?? [];
}

// RepoToken is a stored repository token as the daemon lists it: its label
// and where it may be sent, never the token itself.
export interface RepoToken {
  label: string;
  forge: "github" | "gitea";
  host: string;
  owner?: string;
  last4: string;
  added_at: string;
  // default marks the token used by repositories on its forge that have no
  // token chosen.
  default?: boolean;
}

// listRepoTokens lists the daemon's repository tokens ([] when none). Tokens
// are added only from the CLI (`rag-cli.rag k token add`).
export async function listRepoTokens(): Promise<RepoToken[]> {
  return (await getSync<RepoToken[] | null>("/1.0/repo-tokens")) ?? [];
}

// setRepoTokenDefault makes a stored token the default of its forge.
export async function setRepoTokenDefault(forge: string, label: string): Promise<void> {
  await putSync(`/1.0/repo-token-defaults/${encodeURIComponent(forge)}`, { label });
}

// setRepoIngestToken sets a repository ingest's token label (a stored label,
// "none" for no token, or "" for the forge's default) without re-ingesting it.
export async function setRepoIngestToken(name: string, groupId: string, label: string): Promise<void> {
  await patchSync(
    `/1.0/knowledge/${encodeURIComponent(name)}/groups/${encodeURIComponent(groupId)}`,
    { token_label: label }
  );
}
