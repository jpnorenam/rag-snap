import { test } from "node:test";
import assert from "node:assert/strict";
import { groupSources, pathInRepo, worstState } from "./sourceGroups";
import type { RepoIngest, SourceMetadata } from "./api/knowledge";

const ingest = (group_id: string, location: string): RepoIngest => ({
  group_id,
  origin: { kind: "github", location },
  branch: "main",
  path_filter: "",
  extensions: [".md"],
  files: 0,
  ingested_at: "",
  last_checked_at: "",
});

const src = (source_id: string, group_id: string | undefined, state?: "fresh" | "error" | "update_available"): SourceMetadata => ({
  source_id,
  origin: { kind: group_id ? "github" : "upload", location: source_id, group_id },
  health: state ? { state, age_days: 1, due_at: "" } : undefined,
});

const ingests = [ingest("b", "owner/zeta"), ingest("a", "owner/alpha"), ingest("c", "owner/empty")];
const sources = [
  src("owner/zeta/README.md", "b", "fresh"),
  src("owner/alpha/docs/x.md", "a", "error"),
  src("owner/alpha/y.md", "a", "fresh"),
  src("report.pdf", undefined, "fresh"),
  src("owner/gone/z.md", "missing", "fresh"),
];

test("sources are grouped under their repository, sorted by repository", () => {
  const { groups, others } = groupSources(sources, ingests, false);
  assert.deepEqual(groups.map((g) => g.ingest.origin.location), ["owner/alpha", "owner/empty", "owner/zeta"]);
  assert.deepEqual(groups[0].sources.map((s) => s.source_id), ["owner/alpha/docs/x.md", "owner/alpha/y.md"]);
  assert.equal(groups[0].worst, "error");
  assert.equal(groups[0].counts.fresh, 1);
  assert.equal(groups[1].worst, null);
  // Uploads, and files whose ingest is not listed, stay outside any group:
  // the repository file first, the upload last.
  assert.deepEqual(others.map((s) => s.source_id), ["owner/gone/z.md", "report.pdf"]);
});

test("outside repositories, web pages come before uploads, each by name", () => {
  const page = (id: string, title: string): SourceMetadata => ({ source_id: id, title, origin: { kind: "url", location: `https://x/${id}` } });
  const file = (id: string, file_name: string): SourceMetadata => ({ source_id: id, file_name, origin: { kind: "upload", location: file_name } });
  const mixed = [file("u2", "zeta.pdf"), page("p2", "Pricing"), file("u1", "Alpha.md"), page("p1", "about"), src("owner/zeta/b.md", "b"), src("owner/zeta/a.md", "b")];
  const { groups, others } = groupSources(mixed, ingests, false);
  assert.deepEqual(others.map((s) => s.source_id), ["p1", "p2", "u1", "u2"]);
  // A repository's files are sorted by path.
  assert.deepEqual(groups.find((g) => g.ingest.group_id === "b")?.sources.map((s) => s.source_id), ["owner/zeta/a.md", "owner/zeta/b.md"]);
});

test("while filtering, a repository with no shown file is left out", () => {
  const { groups } = groupSources(sources.filter((s) => s.health?.state === "error"), ingests, true);
  assert.deepEqual(groups.map((g) => g.ingest.group_id), ["a"]);
});

test("the worst state is the most urgent one present", () => {
  assert.equal(worstState({ fresh: 3, aging: 0, stale: 1, update_available: 2, error: 0 }), "update_available");
  assert.equal(worstState({ fresh: 0, aging: 0, stale: 0, update_available: 0, error: 0 }), null);
});

test("a repository file is named by its path in the repository", () => {
  assert.equal(pathInRepo({ source_id: "canonical/maas-bot/docs/RUNBOOK.md" }, "canonical/maas-bot"), "docs/RUNBOOK.md");
  assert.equal(pathInRepo({ source_id: "custom-id", file_name: "a.md" }, "canonical/maas-bot"), "a.md");
  assert.equal(pathInRepo({ source_id: "canonical/maas-bot/" }, "canonical/maas-bot"), "canonical/maas-bot/");
});
