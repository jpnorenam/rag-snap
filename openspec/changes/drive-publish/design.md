# Design

## Context

See proposal.md for why. What exists:

- **Drive auth** (`gdrive_auth.go`): one loopback OAuth flow with PKCE for the `drive.readonly`
  scope, the client ID and secret from `gdrive.client.id` / `gdrive.client.secret` (snapctl
  config), and one cached token file, `gdrive-token.json`, under `$SNAP_USER_DATA` (or
  `~/.config/rag-cli`). The daemon runs the flow in the background (`handlers_gdrive.go`, one
  pending flow, superseded by a new one) and reports it through `gdrive/status`.
- **Drive calls** (`gdrive.go`): list a folder's `.tar.gz` files (`trashed = false`,
  `supportsAllDrives` set), download, file metadata, account email. All GETs.
- **Export** (`export.go`): `ExportKnowledgeBase` writes an archive (v2, records scoped out) via
  the bundled elasticdump, compressed to `<base>-export.tar.gz`.
- **Subscriptions** pick the newest archive with a given name in a folder; `ArchiveStem` maps
  `<base>-export.tar.gz` to `<base>`.
- **Per-base lock** (`lock.go`) with action names (rebuild, check, refresh) and renewal.
- **Health warnings** (`warnings.go`): `BaseWarnings` and `WarningLine`.

## Goals / Non-Goals

**Goals:**
- One `PublishKnowledgeBase` in `cmd/cli/basic/knowledge`, used by the CLI's direct mode and by
  `ragd`.
- Subscribers never hold write access; publishers grant it once, separately.

**Non-Goals:**
- Publishing on a schedule, or publishing every base at once ([7] territory).
- Deleting archives other accounts or people uploaded (the scope cannot, by design).
- Google Picker, or the full `drive` scope (restricted: needs Google verification).
- Remembering a base's publish folder server-side (the archive's `_meta` travels to subscribers,
  so it must not carry the publisher's folder). The UI remembers it per browser.

## Decisions

### 1. A second token kind, not a second auth module

`gdrive_auth.go` gains a token kind (`readOnly`, `publish`) that selects the scope
(`drive.readonly` or `drive.file`) and the cache file (`gdrive-token.json` or
`gdrive-publish-token.json`, same directory, mode 0600). The flow, PKCE, refresh and storage code
take the kind; the existing exported functions keep their names and use `readOnly`, and
`…For(kind)` variants (`StartDriveOAuthFlowFor`, `DriveAccessTokenFor`, `SaveDriveTokenFor`,
`DeleteDriveTokenFor`, `LoadOrAuthenticateDriveFor`) take either kind. Token files are written
atomically (temporary file and rename), since both kinds are refreshed from several places. The daemon keeps a second flow slot so a publish consent never supersedes a
read-only one, and the reverse.

*Alternative:* one token asked for both scopes. Rejected (user decision): a subscriber's token
would then be able to write.

### 2. Resumable upload in 8 MiB chunks

`UploadDriveArchive(ctx, folderID, name, path, token, progress)` opens a resumable session
(`POST …/upload/drive/v3/files?uploadType=resumable&supportsAllDrives=true` with
`{name, parents: [folderID], mimeType: "application/gzip"}`), then `PUT`s 8 MiB chunks with
`Content-Range`. A chunk that fails on the network, with 5xx/429, with 401, or with a 308 that
takes no bytes is retried after asking the session how much it holds (`Content-Range: bytes
*/<size>`), up to five times in a row with backoff; any other 4xx ends the upload. The access
token comes from a token source asked before every request, so a token that expires during a long
export or upload is replaced (a 401 retries with the fresh one). Progress reports bytes sent. The result is the file's id, name, size and
`webViewLink`.

### 3. Trim to two, by trashing

After the upload succeeds, list `'<folder>' in parents and name = '<base>-export.tar.gz' and
trashed = false` with the publish token, newest `createdTime` first, and move all but the first
two to the trash (`PATCH {trashed: true}`) rather than deleting them: a mistaken trim is
recoverable for 30 days, and subscribers already ignore trashed files. The `drive.file` scope
only returns files this app created with this account, so others' uploads are never listed. A
trim failure is a warning in the report.

### 4. Publish = lock, export to a temp dir, upload, trim

`PublishKnowledgeBase(ctx, client, base, folderURL, opts)`:
1. Parse the folder URL (`ParseDriveURL`, folder kind only); refuse subscribed, legacy and
   empty bases; check the publish token exists (before any export).
2. Take the base lock with a new action `publish` ("a publish of 'docs' is running"), so a
   refresh or rebuild cannot change the base mid-export; a ticker renews it for the whole run
   (export and upload), and a renewal that finds it taken over stops the run. The base name is
   normalised to its canonical lowercase form first, so the archive name always matches what
   subscribers follow.
3. Export to a temp directory and compress (`ExportKnowledgeBase`, quietly: `ExportOptions.Out`),
   upload, trim, remove the temp directory.
4. Return a `PublishReport` (file id, name, size, link, removed count, warnings), including the
   base's health warning line when it has one.

The daemon runs it as an operation (`bytes_done` / `bytes_total`, report in metadata); the CLI
calls it directly in direct mode or waits on the operation in daemon mode, printing one report.

### 5. CLI and UI

- CLI: `knowledge publish <base> --folder <url>`, `knowledge publish connect`, `knowledge publish
  disconnect` (connect prints the consent URL and opens the browser, like Drive import's connect;
  in daemon mode it goes through the daemon's flow).
- UI: "Publish to Drive" (`p-button`) beside "Export" on a writable custom base. The modal is a
  `p-form` with the folder link (validated with `isDriveFolderUrl`), the base's health warning as
  a `p-notification--caution` when present, and either "Connect for publishing" or "Publish"
  (`p-button--positive`). The last folder per base is kept in `localStorage` (try/catch). The
  operation's end becomes a positive or negative notification with the file link, following the
  export flow on that page.

### 6. Checkpoint: can `drive.file` upload into a folder the user created?

`drive.file` grants per-file access: files the app created, or that the user opened with the
app. Whether a file can be *created* with a parent folder the app has never seen (one the user
made in the Drive web UI) is the open risk PLAN.md called "the spike". Task group 1 builds only
the consent and the upload, then verifies it on the installed snap against a folder made in the
Drive UI. If Drive refuses the parent:

- **Fallback:** `knowledge publish` creates the folder itself on first use (`--create-folder
  <name>`), which the app then owns and can always write to; the team shares that folder with
  subscribers. This changes the spec's folder requirement and the UI modal, so the change pauses
  for a decision before group 2.

**Result (2026-12-01, snap 81c494d):** Drive accepted the parent. With the publish connection
(daemon mode), `knowledge publish e2e-publish --folder <testing-rag-snap>` uploaded
`e2e-publish-export.tar.gz` (4.7 KB) into a folder made in the Drive web UI, and the read-only
connection's listing of that folder shows it beside the hand-uploaded archives. No fallback is
needed.

Verifying a folder owned by another account (shared with edit access) is out of reach for now
(no second account) and stays an open question; the fallback covers it too.

## Risks / Trade-offs

- [Parent folder not visible to `drive.file`] → Decision 6's checkpoint before building the rest.
- [Large archives] → resumable upload with retries; progress keeps the UI and CLI honest.
- [Lock held for a long upload] → renewed every five minutes as refresh does; if the process
  dies the lock lapses within the hour.
- [Hand-uploaded archives never trimmed] → documented: delete them by hand once (PLAN.md).
- [OAuth consent screen without `drive.file`] → Google refuses the consent with a clear error;
  the setup step is documented, and the error is shown as is.

## Migration Plan

None. The publish token file appears on first connect; rollback is a snap revert (the file is
then unused).

## Open Questions

- Does `drive.file` let one account upload into a folder another account owns? Deferred until a
  second account is available; the Decision 6 fallback works either way.
