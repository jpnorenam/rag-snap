# Proposal

## Why

Drive subscriptions ([3]) let users follow a team's knowledge bases, but publishing them is
manual: a maintainer exports a base, uploads the tarball to the shared folder in a browser, and
deletes old copies by hand. Mistakes there (an old upload left behind, a renamed file) are what
subscribers end up syncing. The CLI and UI should publish a base to a Drive folder in one step,
with the same archive name every time and old uploads cleaned up, and without giving
subscribers any write access to Drive.

## What Changes

- **Publish a base:** `knowledge publish <base> --folder <drive-folder-url>` (direct and daemon
  mode) and "Publish to Drive" on a base's page in the UI export the base and upload the archive
  to the folder as `<base>-export.tar.gz`, the name `knowledge export` produces and subscriptions
  match. In the daemon it runs as a tracked operation with upload progress. Uploads are
  resumable, so large archives survive a dropped request.
- **Old uploads:** after a successful upload, this account's uploads of the same archive name in
  that folder are trimmed to the newest two: subscribers take the newest, and one earlier
  version stays as a fallback. Files uploaded by other accounts or by hand are never touched
  (the scope cannot see them). A failed upload deletes nothing.
- **Separate publish consent:** publishing uses its own Google consent with the `drive.file`
  scope (only files this app created), stored in its own token file. The existing read-only
  connection used for import and subscriptions is unchanged; connecting or disconnecting one
  does not affect the other. CLI: `knowledge publish connect` / `disconnect`; daemon and UI:
  connect and disconnect alongside the existing Drive status.
- **Refusals and warnings:** subscribed, legacy and empty bases are refused. A base with stale,
  update-available or failed sources is published with a warning (the `knowledge-health-warnings`
  rule), since subscribers inherit its content.
- **REST API:** `POST /1.0/knowledge/{name}/publish` (operation), `POST
  /1.0/knowledge/gdrive/publish/connect` and `/disconnect`; `GET /1.0/knowledge/gdrive/status`
  gains a `publish` object (connected, pending, account).
- No new config keys: publishing uses the existing `gdrive.client.id` / `gdrive.client.secret`.
  The Google Cloud OAuth consent screen must list the `drive.file` scope (a one-time setup step,
  documented).

## Capabilities

### New Capabilities

- `knowledge-drive-publish`: publishing a knowledge base as an archive to a Drive folder, the
  publish consent, trimming this account's older uploads, and what is refused or warned about.

### Modified Capabilities

- `rest-api-gdrive-import`: Drive status reports the publish connection; publish connect and
  disconnect endpoints; the publish operation.
- `local-ui-app`: "Publish to Drive" on a base's page, with the publish connection.

## Impact

- **Services:** OpenSearch (export, as today) and Google Drive (upload, list and delete through
  the `drive.file` scope). No inference server or Tika change.
- **Code:** `cmd/cli/basic/knowledge` (publish token and OAuth scope parameter beside
  `gdrive_auth.go`, resumable upload and trim beside `gdrive.go`, `PublishKnowledgeBase` on top
  of `ExportKnowledgeBase`); `cmd/cli/basic` (`knowledge publish` subcommands, appended after
  the existing knowledge subcommands); `internal/api` (handlers, routes, swagger); `internal/apiclient`;
  UI `ui/lib/api/gdrive.ts`, a publish modal on the base page.
- **Secrets:** a second token file, `gdrive-publish-token.json`, beside `gdrive-token.json`
  (same directory and permissions). No new environment variables.
- **User-facing surfaces:** new `knowledge publish` command group, new UI action and modal.
  Docs: `docs/usage.md` (new section, plus the OAuth consent-screen setup), `docs/local-ui.md`,
  `docs/rest-api.md`, `rest-api.yaml`, `apps/completion.bash` if it lists subcommands.
