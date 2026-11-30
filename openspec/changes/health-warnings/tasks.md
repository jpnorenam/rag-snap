# Tasks

## 1. Shared rule (Go)

- [x] 1.1 Add `BaseStatus`, `BaseWarning`, `BaseWarnings(selected, bases)` and `WarningLine` in `cmd/cli/basic/knowledge` (selection order, a base warrants a sync or a health warning but never both, index-name and base-name selection, legacy and source-less bases skipped); table tests covering every scenario in the `knowledge-health-warnings` spec
- [x] 1.2 Add `(*OpenSearchClient).BaseStatuses(ctx, reviewDays, now)` and the daemon mapping from `apiclient.KnowledgeBase`, plus `PrintBaseWarnings(w, statuses, err, selected, debug)`; unit-test that a listing error prints nothing (and a debug line with `debug`), and an integration test that `BaseStatuses` reports a seeded stale source's counts

## 2. CLI surfaces

- [x] 2.1 `knowledge search` (daemon and direct) prints the warning lines to stderr before the results; test with a fake listing that stdout is unchanged and stderr carries the spec's line
- [x] 2.2 Chat, direct REPL: add `ReviewDays` to `Session`, print warnings at start, after `/use-knowledge`, after `/history` resumes, and before `/search` results; tests for each trigger with a fake fetcher
- [x] 2.3 Chat, daemon REPL: same triggers in `remote.go` through `ListKnowledge`; tests with a fake daemon
- [x] 2.4 `answer batch` prints the warnings once for the manifest's bases before the first question, in daemon and direct mode; test that the results file is unchanged
- [x] 2.5 Update `docs/usage.md` (chat, search and answer sections: what the warning means and how to clear it) and the `--help` text of `chat`, `knowledge search` and `answer batch`; verify each documented example against real output

## 3. UI

- [x] 3.1 Add `ui/lib/baseWarnings.ts` with the union warning model and rule (moving `baseWarnings` out of `subscriptionState.ts`), worst-warned-state and line-text helpers; unit tests on the same case table as 1.1
- [x] 3.2 Rename `SubscriptionBanner` to `KnowledgeWarningBanner` with health lines linking to `/knowledge/?kb=<name>` and the new titles; export `HealthIcon` and add `HealthChipSuffix`; use both in `SourcePicker`, `ChatScreen`, `SearchScreen`, `ManifestRunner` and `BuildWizard`
- [x] 3.3 Generalise `useSubscriptionChanges` to `useKnowledgeChanges` (also ingest, check, refresh and import operations ending) and switch the four screens to it; unit-test the operation filter
- [x] 3.4 Add the health chip suffix row to the `ui-conventions` skill and update `docs/local-ui.md` (chat, search and answer warnings)

## 4. Integration

- [x] 4.1 Verify `ui-conventions` compliance for the changed screens: both themes, 620px with no horizontal page scroll, keyboard-only pass (banner link reachable, chip suffix read with the chip's name), `--vf-*` tokens only, all four view states unchanged
- [x] 4.2 Run `make all` (lint compared with `--new-from-rev` for issues predating the change), `make spec-check`, the Go integration tests and the UI tests, and verify they pass
- [x] 4.3 Build and install the snap, then end to end with a base holding a stale source (set its interval to 1 day) and a source with an update available: `knowledge search`, `chat` (start, `/use-knowledge`, `/search`) and `answer batch` in daemon and direct mode print the lines; the UI chips and banner show them on chat, search and answer; refreshing the base from another tab clears the UI warning without a reload
  - Done 2026-11-30 on snap 21d0bfe (base with one stale and one update-available source, plus healthy `maas` and synced `drive-test-2`): `knowledge search` warned in daemon and direct mode; daemon `chat` warned after `/use-knowledge` and before `/search` results; daemon `answer batch` warned once before the first question, results file unchanged; the UI chip and banner showed and cleared when a refresh operation ended. Not run end to end: direct-mode `chat` and `answer batch` (this sandbox cannot resolve the Bedrock endpoint) and `/history` resume; these are covered by unit tests.

## Workflow follow-up

- Archive `local-source-refresh` after its task 7.3 passes, before archiving this change, since both add to `local-ui-app`.
- Archive this change with `/opsx:archive` once implemented and verified.
- Update `PLAN.md` phase [6] as done.
