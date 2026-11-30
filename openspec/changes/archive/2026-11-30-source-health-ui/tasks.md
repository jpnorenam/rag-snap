# Tasks

## 1. Health rule and storage

- [x] 1.1 Add `SourceHealth` and `BaseHealth` (pure, taking `now`) in `cmd/cli/basic/knowledge/health.go`: states, age from the later of changed/verified (else ingested), whole-day ages, aging past 75%, stale past 100%, due date, worst-state ordering; table tests cover every scenario in `knowledge-source-health` (22/23/30/31 days, verified-after-change, changed-after-verify, failed, processing, empty base)
- [x] 1.2 Register `knowledge.review.days` (`30`) in `apps/package-config.sh`, and add a reader that validates 1–3650 and falls back to 30 with one warning; unit-test the parsing and fallback
- [x] 1.3 Store the per-base override as `review_interval_days` in the generation `_meta` (set, clear, read; refuse read-only and legacy), and resolve a base's interval (override, else config); integration test against OpenSearch that set/clear round-trips and that a label update keeps the interval
- [x] 1.4 Add `VerifySource` (sets only `last_verified_at`, leaves `verified_by` empty; refuses read-only, legacy and `processing`); integration test that a stale source becomes fresh and a subscribed base refuses
- [x] 1.5 Compute base summaries with one aggregation (sources counted per base by age in days), skipping subscribed bases; integration test with a mixed base that also checks the aggregation agrees with the rule on every base, and time the knowledge list on the test cluster (13-30 ms added)

## 2. REST API

- [x] 2.1 Add `health` to the knowledge list and detail views (omitted for subscribed bases) and to the source list and detail views (omitted for `processing` and subscribed); handler tests for both presences and omissions
- [x] 2.2 Add `POST /1.0/knowledge/{name}/sources/{id}/verify` (200 with metadata, 404, 409); handler tests for each status in the spec
- [x] 2.3 Make `PATCH /1.0/knowledge/{name}` a partial update with `review_interval_days` (number or `null`), 400 when no field or an invalid value is sent, existing `default_label` clients unchanged; handler tests including the label-only patch keeping the interval
- [x] 2.4 Add swagger annotations, regenerate `rest-api.yaml` (`make spec`, `make spec-check`), document the fields and endpoint in `docs/rest-api.md`; verify with `swagger validate`

## 3. CLI

- [x] 3.1 Add the health summary to `knowledge list` and the state and due date to `knowledge list <base> --sources` and `knowledge metadata`, in the shared printers for direct and daemon mode; printer tests
- [x] 3.2 Add `knowledge verify <base> <source-id>...` (reports each ID, non-zero exit if any failed) and `knowledge review-interval <base> [days|--clear]`, appended to the knowledge subcommands without reordering, with daemon and direct backends and the apiclient methods; tests for argument handling and partial failure
- [x] 3.3 Update `docs/usage.md`, the commands' `--help` text and `apps/completion.bash`; verify each documented command runs as written

## 4. UI

- [x] 4.1 Add `ui/lib/sourceHealth.ts` (state text, "N/M fresh", filtering) with tests, the health types in `ui/lib/api/knowledge.ts`, and `verifySource` / `setReviewInterval` API verbs
- [x] 4.2 Add a shared `SourceHealthLabel` (word plus an icon whose shape differs per state, `--vf-*` border tokens) and show the base summary on the Custom sources tab; add the pattern to the `ui-conventions` skill table
- [x] 4.3 In the base detail, add the Health column (age, due date as title), the state filter chip strip with counts and an empty-result message, and the per-row "Looks good" action with in-flight and failure handling, hidden for read-only bases
- [x] 4.4 Add the review interval line and modal to the base detail (number input, "use the default" option, validation error without sending)
- [x] 4.5 Add the knowledge health card to the Status page from the knowledge list, linking to the Knowledge tabs, with the connection message when the daemon is unreachable
- [x] 4.6 Update `docs/local-ui.md` for the health summary, column, filter, "Looks good", interval setting and Status card

## 5. Integration

- [x] 5.1 Verify `ui-conventions` compliance for the new UI: both themes, 620px with no horizontal page scroll, keyboard-only pass, `--vf-*` tokens only, all four view states
- [x] 5.2 Run `make all` (lint compared with `--new-from-rev` for issues predating the change), `make spec-check` and the UI tests, and verify they pass
- [x] 5.3 Build and install the snap, then end to end: `rag set knowledge.review.days=1` makes older sources stale in the CLI, REST and UI without restarting ragd; "Looks good" in the UI and `knowledge verify` in both modes make a source fresh; set and clear a base interval from the CLI and the UI; a subscribed base shows no health and refuses verify; revert the override from the UI config table (revert to package value) or with `rag set knowledge.review.days=30`
  - Done 2026-11-30 on the installed snap (commit da090f1), through ragd and in direct mode: setting `knowledge.review.days=1` (UI config route) turned older sources stale in the CLI, REST and UI without restarting ragd; `knowledge verify` (both modes) and "Looks good" made sources fresh; a base interval was set and cleared from the CLI (both modes) and the UI; `drive-test-2` showed no health, refused verify and reported no interval; the override was reverted to the package value. A throwaway base was used and deleted.
  - Found: a listing right after `verify` could still show the old state (search lag); verify now waits until the change is searchable. Snap commands print nothing when their stdout is a file outside the user's home (AppArmor), which is an environment quirk, not a bug.

## Workflow follow-up

- Archive this change with `/opsx:archive` once implemented and verified.
- Update `PLAN.md` phase [4] as done; health-warnings [6] reuses `SourceHealthLabel` and the base summaries.
