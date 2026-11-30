# Tasks

## 1. Storage: check fields and chunk revisions

- [x] 1.1 Add the check fields to source records (`check_result`, `check_error`, `check_at`) and repository groups (`added_upstream`, `check_error`, `check_at`), with their mappings added on first use; unit-test that records round-trip and that records without them read as never checked
- [x] 1.2 Add the `revision` keyword to chunks (index template plus `EnsureRevisionMapping` for existing generations) and a replace path: write new chunks with a new revision, then delete the source's other revisions, or delete the new ones on failure, writing the source record last; integration test that a bulk failure mid-way leaves the old chunks searchable and the record unchanged
- [x] 1.3 Move forced re-ingest (`IngestSource`) onto the replace path, skipping re-embedding when the checksum is unchanged (only the check, last-checked and verification times move); integration tests for an unchanged and a changed forced re-ingest, and for a pre-revision source being replaced

## 2. Health: update available

- [x] 2.1 Add `update_available` to `ComputeSourceHealth` (from `check_result`), to `HealthCounts` and to the worst-state order (between stale and error); table tests for each scenario in the `knowledge-source-health` delta, including verify not clearing it
- [x] 2.2 Add the `update` bucket to the base-summary aggregation and exclude it from the age histogram; extend the agreement integration test with a source whose check found a change

## 3. Check and refresh

- [x] 3.1 Move repository listing and per-file ingest out of `knowledge/batch.go` and `internal/api/handlers_ingest.go` into shared helpers in `cmd/cli/basic/knowledge`, used by both; verify existing batch and API ingest tests still pass unchanged
- [x] 3.2 Add `renewLock` (version-guarded) and lock owners that name the action; unit-test renewal and that a taken-over lock is reported
- [x] 3.3 Implement `Refresher.Check` for a base, a source or a group: repository ingests by blob hash (updated, removed and added upstream), URL sources by extracted-content checksum, unchanged sources verified, errors recorded per source or group without stopping the run, uploads skipped or refused by scope; unit tests with fake repository and page servers
- [x] 3.4 Implement `Refresher.Refresh` on the replace path: changed sources re-ingested, added files ingested, removed files forgotten, unchanged ones verified, the lock renewed every five minutes, and a `RefreshReport` with counts and failures; unit tests with fake servers, and an integration test against OpenSearch that a failed fetch leaves a source's content and record in place

## 4. REST API

- [x] 4.1 Add `POST /1.0/knowledge/{name}/check` and `/refresh` as operations (404, 400, 409 as specified; report in the operation metadata; progress in `sources_done`/`sources_total`) and `GET /1.0/knowledge/{name}/groups`; handler tests for each status
- [x] 4.2 Add `check` to source views and `update_available` to health counts; handler tests for a checked source and the counts
- [x] 4.3 Add swagger annotations, regenerate `rest-api.yaml` (`make spec`, `make spec-check`), and document the endpoints and fields in `docs/rest-api.md`; verify with `swagger validate`

## 5. CLI

- [x] 5.1 Add `knowledge check` and `knowledge refresh` (`--source`, `--group`), appended to the knowledge subcommands, in direct mode (refresher) and daemon mode (operation with progress), printing the report through one printer; tests for argument handling, the printer and an uploaded-source refusal
- [x] 5.2 Add `knowledge list <base> --groups`, the last check in `list --sources` and `metadata`, and `update available` in the health text; printer tests
- [x] 5.3 Update `docs/usage.md`, the commands' `--help` text and `apps/completion.bash` if needed; run each documented command against a real repository and page and verify the output matches

## 6. UI

- [x] 6.1 Add the API types and verbs (`checkKnowledge`, `refreshKnowledge`, `listGroups`), the `update_available` state to `ui/lib/sourceHealth.ts` (text, order, summary) and a report-to-text helper; unit tests
- [x] 6.2 Add the "Update available" state to `SourceHealthLabel` with its own icon shape and caution border, to the filter strip and the Status card; update the `ui-conventions` skill row
- [x] 6.3 Add "Check for updates" and "Refresh" to the base header (writable bases with refreshable sources only), and "Refresh" in place of "Looks good" for an update-available source, tracked as operations with in-flight states, reloading health when they end
- [x] 6.4 Add the repository ingests table to the base detail with per-row check and refresh, and the positive or caution summary notification when a check or refresh ends
- [x] 6.5 Update `docs/local-ui.md` for checking, refreshing, update available and repository ingests

## 7. Integration

- [x] 7.1 Verify `ui-conventions` compliance for the new UI: both themes, 620px with no horizontal page scroll, keyboard-only pass, `--vf-*` tokens only, all four view states
- [x] 7.2 Run `make all` (lint compared with `--new-from-rev` for issues predating the change), `make spec-check` and the UI tests, and verify they pass
- [x] 7.3 Build and install the snap, then end to end with a real GitHub repository ingest and a URL source: check (nothing changed, sources verified), change upstream (or point at a moving branch) and check again (update available, new and removed files), refresh from the CLI in both modes and from the UI, confirm unchanged sources were not re-embedded (chunk ids unchanged) and a failing URL keeps its content
  - Done 2026-11-30 on snap 21d0bfe with `octocat/Spoon-Knife` (.md/.css/.html) and two pages. Upstream changes were simulated on our side (a README blob hash altered, `styles.css` forgotten, an `old.md` record added, a page checksum altered, a page pointed at an unreachable address), then compared against the real GitHub listing and real fetches. Check: 5 up to date before; after, 2 update available, 1 removed upstream, 1 new file upstream, 1 failed (direct mode, exit 1). Refresh: one source from the UI (1 updated), the repository ingest from the CLI in daemon mode (1 updated, 1 added, 1 removed, 1 unchanged), the whole base in direct mode (4 unchanged, 1 failed). Unchanged sources kept their chunk ids; the failing page kept its chunk and record.
  - Found and fixed `f316faf`: in daemon mode `knowledge forget` and `knowledge metadata` failed for repository sources (unescaped slashes in the source ID).

## Workflow follow-up

- `source-health-ui` specs were synced to the main specs on 2026-11-23 and the change archived on 2026-11-30.
- Archive this change with `/opsx:archive` once implemented and verified.
- Update `PLAN.md` phase [5] as done; [6] health-warnings and [7] refresh-all build on the refresher and the update-available state.
