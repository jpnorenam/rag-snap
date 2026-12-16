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
  // team and access are present only when the daemon has OpenFGA
  // authorization: the owning team (null when unassigned) and what the caller
  // may do. Absent means no restriction beyond the daemon's own checks.
  team?: string | null;
  access?: KbAccess;
}

// KbAccess is the caller's access to a knowledge base. Informational: the
// daemon enforces every rule on its own.
export interface KbAccess {
  view: boolean;
  edit: boolean;
  manage: boolean;
}

// KnowledgeBaseDetail is the view from GET /1.0/knowledge/{name}.
export interface KnowledgeBaseDetail {
  name: string;
  index: string;
  chunk_count: number;
  source_count: number;
  default_label?: string;
  default_label_stored?: boolean;
  team?: string | null;
  access?: KbAccess;
}

// SourceMetadata mirrors the daemon's stored source record. Fields beyond the
// core few are optional because older/partial records may omit them.
export interface SourceMetadata {
  source_id: string;
  file_name?: string;
  file_path?: string;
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
// defaultLabel optionally sets the base's default knowledge label; team names
// the owning team (OpenFGA authorization only).
export async function createKnowledge(
  name: string,
  defaultLabel?: string,
  team?: string
): Promise<KnowledgeBase> {
  return postSync<KnowledgeBase>("/1.0/knowledge", {
    name,
    default_label: defaultLabel || undefined,
    team: team || undefined,
  });
}

// setKnowledgeTeam assigns a base to a team (administrators only).
export async function setKnowledgeTeam(name: string, team: string): Promise<void> {
  await putSync(`/1.0/knowledge/${encodeURIComponent(name)}/team`, { team });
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
// ingesting. Fails with the daemon's env-var hint when its token is missing.
export async function previewRepo(
  item: Pick<BatchItem, "type" | "source" | "branch" | "path" | "extensions">
): Promise<RepoPreview> {
  const preview = await postSync<RepoPreview>("/1.0/knowledge/repo-preview", {
    type: item.type,
    source: item.source,
    branch: item.branch || undefined,
    path: item.path || undefined,
    extensions: item.extensions?.length ? item.extensions : undefined,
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
  force: boolean,
  team?: string
): Promise<OperationView> {
  const form = new FormData();
  form.append("archive", archive);
  if (targetName) form.append("name", targetName);
  if (force) form.append("force", "true");
  if (team) form.append("team", team);
  const { metadata } = await postAsyncForm<OperationView>("/1.0/knowledge/import", form);
  return metadata;
}
