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

// groupSources splits a base's shown sources into its repository ingests
// (each holding the files it produced, by origin.group_id) and the other
// sources (uploads, web pages, and repository files whose ingest is not
// listed). While filtering, a repository with no shown file is left out;
// otherwise every repository is listed, even one with no files.
export function groupSources<S extends Pick<SourceMetadata, "origin" | "health">>(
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
    const sources = byId.get(ingest.group_id) ?? [];
    if (filtering && sources.length === 0) continue;
    const counts = countByState(sources);
    groups.push({ ingest, sources, counts, worst: worstState(counts) });
  }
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
