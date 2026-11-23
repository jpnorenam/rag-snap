# Tasks

## 1. Spike

- [x] 1.1 With a real Drive folder (checksums read through `gdrive/resolve` after 2.0), confirm that `ListDriveArchives` returns every file when two share a name; that deleting a file and uploading a new one with the same name gives a new file ID and a later `modifiedTime`; that uploading a new version of one file (Manage versions) keeps its ID and changes its `md5Checksum`; and that re-uploading identical bytes gives the same `md5Checksum`; note the results in design.md ("Newest archive")
- [ ] 1.2 With a folder on a Shared Drive, confirm that today's `ListDriveArchives` returns nothing and that adding `supportsAllDrives`/`includeItemsFromAllDrives` lists its archives; note the result in design.md ("Drive calls include Shared Drives")

## 2. Subscription records and matching

- [x] 2.0 Add `supportsAllDrives=true` to `ListDriveArchives`, `GetDriveFile` and `DownloadDriveArchive`, plus `includeItemsFromAllDrives=true` to the listing, and request `md5Checksum` in the listing fields; return `modified` and `md5` from `gdrive/resolve` (handler test); unit-test the request parameters against a fake Drive server
- [x] 2.1 Add the subscription fields to `buildSourcesIndexBody` and an additive `PUT _mapping` run by init and before the first subscription write; verify with `GET rag-snap-sources/_mapping` on a sources index created before the change
- [x] 2.2 Add the subscription record type with create/get/list/update/delete keyed by `recordID("", "subscription", lower(kb))`, created with `_create` so a second subscribe to the same name gets the name-taken error; unit-test against the fake OpenSearch and verify export and generation cleanup leave subscription records alone (test)
- [x] 2.3 Request `createdTime` in the Drive listing and return it from `gdrive/resolve`, then confirm on the test folder that a fresh upload's `createdTime` is its upload time (record in design.md); add newest-archive selection (exact name, latest of `createdTime` and `modifiedTime`, tie broken by file ID) and the check result (`up_to_date`, `update_available`, `archive_missing`) comparing `md5Checksum` with `synced_md5`, falling back to `(file ID, modifiedTime)` without a checksum; unit-test each case, including two files with one name, a re-uploaded file whose `modifiedTime` is older than another's, a new version, an identical re-upload and a missing checksum

- [x] 2.4 Add apiclient methods for `gdrive/status`, `gdrive/connect`, `gdrive/resolve` and `gdrive/import`, and route `knowledge import --url` through the daemon when one runs (connect with the consent URL printed and opened, wait on status, resolve, picker, one import operation per archive with `waitWithProgress`); keep the in-process flow without a daemon; unit-test the apiclient methods against a fake daemon, and verify an import from the test Drive folder in both modes

## 3. Sync

- [x] 3.1 Split `Rebuild` into `acquireLock` plus an internal `rebuildLocked(ctx, lock, …)`, with `Rebuild` keeping its behaviour; extract `replaceFromArchive` (read, validate, `rebuildLocked` with load and counts) from `ImportKnowledgeBase` and make import call it under a lock it takes; verify the existing rebuild, lock, archive and import tests still pass unchanged
- [x] 3.2 Implement sync holding the lock throughout: skip when up to date unless forced, take the lock, record `syncing`, download, `replaceFromArchive` with `ReadOnly: true`, record `synced` (with `synced_md5` and the manifest's `exported_at`) or `failed` with the error, release the lock, always remove the temp file; unit-test the state transitions with a fake download, and that a second sync during the download gets `ErrRebuildInProgress`
- [x] 3.3 Report a `syncing` record with no live rebuild lock as `failed` ("the last sync was interrupted"); unit-test with a stale and a live lock
- [x] 3.4 Integration test against the live cluster with a local archive standing in for Drive: first sync creates a read-only base, a second sync while the first holds the lock is refused, and a search loop during a sync never errors or returns mixed results

## 4. Names, read-only and unsubscribe

- [x] 4.1 Treat subscription names as taken in subscribe, `knowledge create`, local import and Drive import, with an error naming the base; unit-test each refusal, including a subscription whose first sync failed
- [x] 4.2 Add `SubscribedError` (matches a new `ErrSubscribed`) and refuse `DeleteKnowledgeBase` on a subscribed base before the read-only check; unit-test the error and its message
- [x] 4.3 Implement unsubscribe under the rebuild lock (refused with `ErrRebuildInProgress` while a sync holds it): delete the base through the internal path that skips the read-only check, then delete the record (keep the record if the delete fails); integration-test against the live cluster
- [x] 4.4 Add the `Subscription` summary to `IndexInfo` from one search per list call; verify with an integration test that listing a subscribed and a local base issues one subscription query

## 5. CLI

- [x] 5.1 Add `knowledge subscription` (alias `sub`) with `list`, `add`, `check`, `sync`, `remove` in direct mode, after the existing `knowledge` subcommands in their fixed order; `remove` uses the type-to-confirm prompt; mark subscribed bases "(subscribed)" in `knowledge list`; verify each command against the live cluster
- [x] 5.2 Map `ErrSubscribed`, `ErrRebuildInProgress` and Drive errors to actionable CLI messages; verify the delete-refusal and already-syncing messages by running them
- [x] 5.3 Document the commands in `docs/usage.md` (subscriptions section: matching by folder and name, newest wins, read-only, unsubscribe deletes, the CLI uses the daemon's Drive connection when one runs and its own login otherwise, unsubscribe before downgrading), update `--help` text and `apps/completion.bash`; verify the documented commands run as written

## 6. REST API and daemon mode

- [x] 6.1 Add the `/1.0/knowledge-subscriptions` handlers (list, get, add as operation, check, sync as operation, delete) and routes; map `ErrSubscribed` and `ErrRebuildInProgress` to `409`, Drive errors as in resolve; handler tests for each status in the spec
- [x] 6.2 Add `subscription` to the knowledge list and detail responses and `409` on deleting a subscribed base; handler tests
- [x] 6.3 Add the apiclient methods and route `knowledge subscription` through the daemon when one runs (waiting on operations with `waitWithProgress`); verify each subcommand gives the same output in direct and daemon mode
- [x] 6.4 Add swagger annotations, regenerate `rest-api.yaml` (`make spec`, `make spec-check`), and document the endpoints in `docs/rest-api.md`; verify with `swagger validate`

## 7. UI: Knowledge tabs and Drive tab

- [x] 7.1 Add Local and Drive tabs to `/knowledge/` (`p-tabs`, roles, arrow keys, `?tab=`), with subscribed bases moved out of the Local list; add the tabs pattern to the `ui-conventions` skill table; unit-test the tab/URL helper
- [x] 7.2 Add `ui/lib/api/subscriptions.ts` and the Drive tab: four view states, not-configured and not-connected states, subscriptions table with state in words, check on open and "Check for updates"
- [x] 7.3 Add subscribing (folder URL → pick archives → names, reusing `GdriveImport`'s steps) with per-row name-taken errors that keep the other choices, and Sync and Unsubscribe (type-to-confirm) actions tracked through operations
- [x] 7.4 Show subscribed bases' detail as read-only with a link to the Drive tab and no write actions; update `docs/local-ui.md`

## 8. UI: syncing warnings

- [x] 8.1 Add a shared subscription-state chip suffix (word plus an icon whose shape differs per state) and a caution banner component naming the affected bases and their last sync date, linking failures to the Drive tab; unit-test the state-to-text helper
- [x] 8.2 Use them in chat, search and answer for the selected bases, refreshing the knowledge list on mount and through `useCompletedOps` when a sync operation ends; verify by syncing a base while each screen is open

## 9. Integration

- [x] 9.1 Verify `ui-conventions` compliance for the Knowledge tabs, Drive tab, chips and banners: both themes, 620px with no horizontal scroll, keyboard-only pass, `--vf-*` tokens only, all four view states
- [x] 9.2 Run `make all` (lint compared with `--new-from-rev` for issues predating the change), `make spec-check` and the UI tests, and verify they pass
- [ ] 9.3 Build and install the snap, then end to end with a real Drive folder: subscribe from the CLI and the UI, upload a newer archive, check and sync while chatting and searching (chip and banner shown, no errors), force a failed sync and see the failed state, refuse `knowledge delete`, unsubscribe
  - Done 2026-11-23 with the test folder: subscribe from the CLI (`fail-test`) and earlier from the UI (`drive-test`, with a refused `livepatch` row); upload a newer `drive-test-export.tar.gz`, check (update available), sync `drive-test-2` and `drive-test-3` from the Drive tab; chips and banners in chat, search and answer during a sync (verified with `maas-sub` on 11-23); `knowledge delete` refused for a subscribed base (CLI, both modes); unsubscribe from the CLI and the UI.
  - Deferred: subscribe once more from the installed snap's UI; upload the truncated `fail-test-export.tar.gz` (scratchpad `e2e/broken/`, or any truncated copy of an export), check and sync `fail-test`, and see "Sync failed" on the Drive tab, its chip and banner while it keeps serving its previous content; then remove `fail-test`, `drive-test-2` and `drive-test-3`.

## Workflow follow-up

- `v1-knowledge-storage` was archived on 2026-11-19, so the specs this change builds on are in place.
- Archive this change with `/opsx:archive` once implemented and verified.
