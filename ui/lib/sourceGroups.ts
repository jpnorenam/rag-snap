import type { HealthCounts, HealthState, RepoIngest, SourceMetadata } from "@/lib/api/knowledge";
import { countByState } from "@/lib/sourceHealth";

// RepoGroup is a repository ingest with the shown sources it produced.
export interface RepoGroup<S> {
  ingest: RepoIngest;
  sources: S[];
  counts: HealthCounts;
  // worst is the most urgent state among its shown sources; null when none
  // has a state.
  worst: HealthState | null;
}

// Most urgent first: the order a group's summary picks its state in.
const URGENCY: HealthState[] = ["error", "update_available", "stale", "aging", "fresh"];

export function worstState(c: HealthCounts): HealthState | null {
  return URGENCY.find((s) => c[s] > 0) ?? null;
}

// sourceName is how a source is named in the list, and sorted by.
export function sourceName(src: Pick<SourceMetadata, "source_id" | "title" | "file_name">): string {
  return src.title || src.file_name || src.source_id;
}

// kindRank orders the sources outside a listed repository: repository files
// whose ingest is not listed, then web pages, then uploaded files.
function kindRank(src: Pick<SourceMetadata, "origin">): number {
  const kind = src.origin?.kind ?? "";
  if (kind === "github" || kind === "gitea") return 0;
  if (kind === "url") return 1;
  return 2;
}

const byName = (a: string, b: string) => a.localeCompare(b, undefined, { sensitivity: "base", numeric: true });

// groupSources splits a base's shown sources into its repository ingests
// (each holding the files it produced, by origin.group_id, sorted by path)
// and the other sources: web pages, then uploaded files, each sorted by
// name, so the list keeps one order however the sources were ingested
// (repository files whose ingest is not listed come first). While filtering,
// a repository with no shown file is left out; otherwise every repository is
// listed, even one with no files.
export function groupSources<S extends Pick<SourceMetadata, "origin" | "health" | "source_id" | "title" | "file_name">>(
  shown: S[],
  ingests: RepoIngest[],
  filtering: boolean
): { groups: RepoGroup<S>[]; others: S[] } {
  const byId = new Map<string, S[]>(ingests.map((g) => [g.group_id, []]));
  const others: S[] = [];
  for (const s of shown) {
    const list = s.origin?.group_id ? byId.get(s.origin.group_id) : undefined;
    if (list) list.push(s);
    else others.push(s);
  }
  const groups: RepoGroup<S>[] = [];
  for (const ingest of [...ingests].sort((a, b) => a.origin.location.localeCompare(b.origin.location))) {
    const sources = (byId.get(ingest.group_id) ?? []).sort((a, b) => byName(a.source_id, b.source_id));
    if (filtering && sources.length === 0) continue;
    const counts = countByState(sources);
    groups.push({ ingest, sources, counts, worst: worstState(counts) });
  }
  others.sort((a, b) => kindRank(a) - kindRank(b) || byName(sourceName(a), sourceName(b)));
  return { groups, others };
}

// pathInRepo names a repository file by its path in the repository
// ("docs/RUNBOOK.md" for "canonical/maas-bot/docs/RUNBOOK.md"), falling back to
// its file name or ID when its ID does not start with the repository.
export function pathInRepo(src: Pick<SourceMetadata, "source_id" | "file_name">, repository: string): string {
  const prefix = `${repository}/`;
  if (src.source_id.startsWith(prefix) && src.source_id.length > prefix.length) {
    return src.source_id.slice(prefix.length);
  }
  return src.file_name || src.source_id;
}
