# Tasks

## 1. Publish consent and upload (then checkpoint)

- [x] 1.1 Add a token kind to `gdrive_auth.go` (scope and cache file per kind) with publish twins (`StartPublishOAuthFlow`, `PublishAccessToken`, `DeletePublishToken`), keeping the read-only functions' behaviour; unit tests that each kind uses its own scope and file, and that deleting one leaves the other
- [x] 1.2 Add `UploadDriveArchive` (resumable session, 8 MiB chunks, resume after a failed chunk by querying the session, five retries with backoff, progress callback, returns id/name/size/link); unit tests against a fake upload server covering a clean upload, a dropped chunk resumed, a 4xx ending it, and progress totals
- [x] 1.3 Daemon: `POST /1.0/knowledge/gdrive/publish/connect` and `/disconnect`, a second flow slot, `publish` in `gdrive/status`; CLI `knowledge publish connect` / `disconnect` in both modes; handler tests that the two flows do not supersede each other and that disconnect removes only the publish token
- [x] 1.4 Add an upload-only path (`knowledge publish <base> --folder <url>` exporting and uploading, no trim yet) in direct and daemon mode, and verify it on the installed snap: connect for publishing, then publish a small base into a folder created in the Drive web UI. Record in design.md (Decision 6) whether Drive accepted the parent; if it refused, stop and agree the fallback before group 2
  - Done 2026-12-01: accepted (design.md, Decision 6). Daemon mode only: direct mode on the snap needs its own publish token in the confined CLI's data and the client secret in a local config file, so it was not run here; its path is the one `TestIntegrationPublish` covers.

## 2. Publish

- [x] 2.1 Add `ListOwnUploads` and `TrashDriveFile`, and the trim to the newest two after a successful upload (trash, not delete; failures become report warnings); unit tests against a fake Drive for 0, 1, 2 and 4 earlier uploads and for a trash failure
- [x] 2.2 Complete `PublishKnowledgeBase`: refusals (non-folder URL, subscribed, legacy, empty base, no publish token) before exporting, the `publish` lock action with renewal during the upload, temp-dir cleanup on every path, the health warning in the report; unit tests for each refusal and an integration test against OpenSearch with a fake Drive that the archive uploaded is the base's export and the lock is released
- [x] 2.3 `POST /1.0/knowledge/{name}/publish` as an operation (404, 400, 409 as specified; `bytes_done`/`bytes_total`; report in metadata); handler tests for each status
- [x] 2.4 CLI report printer shared by both modes (file, size, link, removed count, warnings); printer tests

## 3. UI

- [x] 3.1 API types and verbs (`publishKnowledge`, publish connect/disconnect, `publish` in the status) and a report-to-text helper; unit tests
- [x] 3.2 "Publish to Drive" on a writable custom base's page and its modal (folder link validated, health caution, connect-or-publish, last folder per base in `localStorage`), tracked as an operation with progress and an end notification with the file link
- [x] 3.3 Update the `ui-conventions` skill if the modal adds a pattern, and `docs/local-ui.md`

## 4. Docs and integration

- [x] 4.1 Document `knowledge publish` (connect, publish, disconnect, trimming, what is refused) and the one-time OAuth consent-screen step for `drive.file` in `docs/usage.md`; swagger annotations, `make spec`, `docs/rest-api.md`; `apps/completion.bash` if needed; verify each documented command's output
- [x] 4.2 Verify `ui-conventions` compliance for the modal: both themes, 620px, keyboard-only pass (modal focus trap, Escape), `--vf-*` tokens only, all four view states
  - Checked 2026-12-01 against the installed daemon: light and dark, 620px with no page scroll, focus starting in the folder field (focus trap and Escape come from the shared `useModalDialog`), no new styles. Loading and connected states seen live; the not-configured and not-connected states were not, since this account is configured and connected (checking them means disconnecting the publish token).
- [x] 4.3 Run `make all`, `make spec-check`, the Go integration tests and the UI tests, and verify they pass
- [ ] 4.4 Build and install the snap, then end to end: publish a base three times from the CLI (daemon and direct) and the UI into one folder and confirm two uploads remain and the oldest is in the trash; then use these archives to run `drive-subscriptions` task 9.3 (subscribe, publish a newer version, check and sync while chatting and searching, a failed sync, refused delete, unsubscribe)

## Workflow follow-up

- Archive `drive-subscriptions` after 9.3 passes, with its task 1.2 (Shared Drive listing) moved to a follow-up change.
- Archive this change with `/opsx:archive` once implemented and verified.
- Update `PLAN.md` phase [P] as done.
