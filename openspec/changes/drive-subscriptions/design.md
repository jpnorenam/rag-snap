# Design

## Context

v1 knowledge storage (see `openspec/specs/knowledge-storage/` and the archived `v1-knowledge-storage` change) gives every base a stable
alias over a generation index, `Rebuild` (lock, build a new generation, verify, swap, delete the
old one after a grace period), read-only bases (`_meta.read_only` plus `index.blocks.write`),
archive v2 with an embedding-model check, and Drive import in the CLI and the daemon. Nothing
sets a base read-only yet; `Rebuild` only carries the flag across generations.

Records live in `rag-snap-sources` with a `record_type` (source, group, lock). Source and group
records belong to a generation and are deleted with it; the lock record has no generation.

The CLI talks to OpenSearch directly unless a daemon is running. Drive import is the exception:
`knowledge import --url` always runs in the CLI with the CLI's own Drive token, so the CLI and the
daemon hold separate Drive logins (the token file lives under `$SNAP_USER_DATA`, which is the
user's home for the CLI and root's for the daemon service). Both read `gdrive.client.id` / `gdrive.client.secret` from package config
through snapctl; no new keys or secrets are needed.

## Goals / Non-Goals

**Goals:**
- One sync path shared by the CLI, the daemon and the first sync of a new subscription.
- A sync that dies half-way (killed process, daemon restart) never leaves a base in a state the
  user cannot see or recover from.
- Agree the Knowledge page tab structure so source-health-ui (phase [4]) adds to it, not
  rearranges it.

**Non-Goals:**
- Automatic or scheduled checks (phase [7]); checks run when the user asks or opens the Drive tab.
- Subscribing to a single Drive file URL: subscriptions are folder plus name, because the team
  replaces files.
- Publishing to Drive (phase [P]).

## Decisions

### Subscription records live in `rag-snap-sources` as `record_type: subscription`

One record per subscription, with no generation, id `recordID("", "subscription", lower(kb))`.
Fields: `kb`, `folder_id`, `folder_url`, `archive_name`, `synced_file_id`, `synced_md5`,
`synced_exported_at`, `synced_modified_at`, `synced_at`, `state`, `sync_started_at`, `last_check_result`,
`last_checked_at`, `last_error`, `created_at`.

- **Why not the index `_meta`:** a sync replaces the generation, and with it `_meta`; and a
  failed first sync has no base to carry it.
- **Why not a new index:** `rag-snap-sources` already holds generation-less records (the lock),
  has explicit mappings and is created by init. A new index would need its own template,
  sweep and export exclusions.
- The new fields are added to `buildSourcesIndexBody`. Init and the first subscription write put
  them with an additive `PUT _mapping`, so an existing sources index gains them without a
  rebuild.
- Export and generation cleanup filter on `record_type` already, so subscription records never
  travel in an archive and are never swept with a generation. A test pins both.

### "Syncing" is the rebuild lock, held for the whole sync

A sync takes the existing per-base rebuild lock (`ErrRebuildInProgress` for a second taker). That
gives "one sync at a time" (and blocks a forced import racing a sync) with no new mechanism.

The lock must cover the download and the state writes, not only the rebuild. `Rebuild` takes the
lock itself after its caller has prepared, so a sync that downloads first and then calls
`Rebuild` would run its download unlocked. Three things then break: a second sync during the
download is not refused; a reader sees `syncing` with no live lock and reports a healthy sync as
interrupted; and an unsubscribe during the download deletes the base and record, after which
the sync's `Rebuild` builds the base again as a new one and writes the record back. So `Rebuild`
is split into `acquireLock` plus an internal `rebuildLocked(ctx, lock, …)`. `Rebuild` keeps its
behaviour, and sync runs:

    acquireLock → record syncing → download → validate → rebuildLocked → record synced/failed → release

The record's `state` is therefore only `syncing` while a live lock exists, except when the process
dies. Readers report `syncing` with no live lock as `failed`, with the error "the last sync was
interrupted", so the UI never shows a sync that will not finish. For the same reason subscribe
takes the lock before creating the record (as `syncing`) and runs the first sync under it, so a
new subscription is never reported as interrupted before its first sync starts. Unsubscribe takes the same lock
before deleting, rather than checking for it, so it cannot race a sync that starts in between.

- **Alternative:** a separate subscription lock. Rejected: two locks for the same base could
  disagree, and a forced `knowledge import` must also be excluded.
- **Lock expiry:** the lock expires after an hour, and now covers the download as well. A sync
  that runs longer loses its lock, `verifyLock` fails it before the switch, and the base keeps
  its previous content. The sync is then reported as failed. A lock heartbeat can be added if
  real archives get that large.

### Sync reuses the import core, not `ImportKnowledgeBase`

`ImportKnowledgeBase` refuses read-only targets, which every subscribed base is. The archive
steps (`readArchive`, `validateManifest`, `importRecords`, counts) move into an internal
`replaceFromArchive(ctx, kb, path, opts)` that calls `Rebuild` with `ReadOnly: &true`.
`ImportKnowledgeBase` keeps its checks and calls the same function, so local imports and syncs
validate archives identically.

`replaceFromArchive` takes the held lock and calls `rebuildLocked`, while `ImportKnowledgeBase`
keeps calling `Rebuild`.

Sync steps: take the newest matching file (below); skip when it is the synced one unless forced;
take the lock; mark `syncing`; download to a temp file; `replaceFromArchive`; record
`synced_file_id`, `synced_md5`, `synced_modified_at`, `synced_at`, `state: synced`; release the
lock; remove the temp file. Any error records `state: failed` and `last_error`, keeping the
previous synced fields.

### Newest archive: exact name, last upload; changed means different content

`ListDriveArchives(folder)` returns `modifiedTime`, and is extended to request `md5Checksum` (also
returned by `gdrive/resolve`), which
Drive keeps for every uploaded (non-Google-Docs) file. Matching is on the exact file name,
case-sensitive, as Drive shows it. Among matches, the last upload wins: the latest of each file's
`createdTime` and `modifiedTime`, ties broken by file ID for a stable answer. `modifiedTime` alone
is not the upload time (see the spike below): a browser upload keeps the file's own date from the
uploader's disk, so a re-uploaded older export would lose to a newer one uploaded before it.
`createdTime` is the upload time of a fresh upload, and a new version (Manage versions) sets
`modifiedTime` to its upload time, so the later of the two is the last upload in both cases.

A check reports `update_available` when the winner's `md5Checksum` differs from the recorded
`synced_md5`. That counts a re-upload of new content and a new version of the same file as
updates. A metadata-only edit (a rename back, a description) or a re-upload of the same archive
is not counted. When Drive gives no checksum, the check falls back to comparing
`(file ID, modifiedTime)`.

- **Spike 1.1 (2026-11-20), through `gdrive/resolve` on a My Drive folder:**
  - Two files with one name: both listed, with distinct IDs and `modifiedTime`s, and the same
    `md5Checksum` (identical bytes), so an identical re-upload reads as up to date.
  - Deleting `livepatch-export.tar.gz` and uploading it again: new file ID, same checksum, and a
    `modifiedTime` equal to the local file's mtime to the millisecond (16:29:24.688Z), not the
    upload time.
  - A new version of `landscape-export.tar.gz` through Manage versions: same file ID, same
    checksum (same bytes), and `modifiedTime` set to the upload time (17:17:17Z).
  - So the checksum detects changes as designed, and `modifiedTime` alone does not give "last
    upload wins".
- **Task 2.3 (2026-11-20), `gdrive/resolve` returning `createdTime` on the same folder:**
  - The re-uploaded `livepatch-export.tar.gz` has `createdTime` 17:16:33Z (its upload) and
    `modifiedTime` 16:29:24Z (the disk's date), so `createdTime` is the upload time of a fresh
    upload and the rule picks it up.
  - The new version of `landscape-export.tar.gz` keeps `createdTime` 16:33:08Z (the first
    upload) with `modifiedTime` 17:17:17Z (the new version), so the later of the two is its last
    upload.
  - Of the two `drive-test-export.tar.gz` files, the one uploaded on 11-20 (`createdTime`
    16:34:10Z) wins over the one uploaded on 11-19.
- **Alternative:** reading `exported_at` from each archive's manifest. Rejected: it needs a
  download per candidate. `modifiedTime` is what the team controls by uploading.

### Drive calls include Shared Drives

Team folders often live on a Shared Drive. Drive's `files.list` leaves out Shared Drive items
unless the request sets `supportsAllDrives=true&includeItemsFromAllDrives=true`, and `files.get`
returns 404 for them without `supportsAllDrives=true`. Today's `ListDriveArchives`,
`GetDriveFile` and `DownloadDriveArchive` set neither. For a folder on a Shared Drive, a
subscription would therefore see "archive missing" for an archive that is there. This change adds
the parameters to all three calls, which fixes Drive import for such folders too.

### Names: one namespace for bases and subscriptions

A name is taken if a base (v1 or legacy) or a subscription record has it. Subscribe checks
both; `knowledge create`, local import and Drive import also check subscriptions, so a
subscription whose first sync failed still reserves its name and the retry cannot clash.

Subscription names follow the existing knowledge base name rules. The default is
`ArchiveStem(archive_name)`, as Drive import does today. The record is written with `_create`, so
two subscribes racing for one name cannot both succeed; the loser gets the name-taken error.
Ingest does not need the check: it already refuses a base that does not exist.

### Read-only and delete

Sync always rebuilds with `ReadOnly: &true`, so read-only holds from the first generation on.
`DeleteKnowledgeBase` checks for a subscription before the read-only check and returns a
`SubscribedError` ("… is subscribed to a Drive archive; remove the subscription with `knowledge
subscription remove <name>`"), mapped to `409` like `ReadOnlyError`. Unsubscribe deletes through
an internal path that skips the read-only check (the write block does not stop index deletion;
see v1's spike), then deletes the record. If deleting the base fails, the record stays, so the
user can retry.

### One Drive connection: the CLI uses the daemon's when one runs

Other knowledge commands go through the daemon when it runs (`daemonClient`), and Drive import
now does too, so the CLI and the UI share the daemon's Drive connection. `knowledge import --url`
in daemon mode calls the existing routes: `gdrive/status`; when not connected, `gdrive/connect`,
printing (and trying to open) the consent URL and waiting on `status` until connected or the flow
fails; `gdrive/resolve` and the existing picker; then `gdrive/import` per archive, waiting on each
operation with `waitWithProgress`. Without a daemon it keeps today's in-process flow and the CLI's
own token. `knowledge subscription` follows the same rule.

- **Why not one shared token file:** the daemon runs as root and the CLI as the user. A token
  file both can read would have to be readable by every local account, exposing the Google login.
- **Local import stays in the CLI:** it reads files from the user's home, which the confined
  daemon cannot reach. Drive import has no such limit; the daemon downloads the archive itself.
- The consent flow uses the daemon's loopback callback, so it works when the browser runs on the
  same machine, which is the same limit the UI has today.

### Daemon and CLI

- **REST:** routes under `/1.0/knowledge-subscriptions` (like `/1.0/knowledge-engine`), so no
  literal segment under `/1.0/knowledge/{name}` shadows a base name. Sync and add return
  operations through the existing operations manager; check and remove are synchronous.
- **CLI:** `knowledge subscription` (alias `sub`) with `list`, `add`, `check`, `sync`, `remove`.
  In daemon mode it calls the API and waits on operations with `waitWithProgress`. In direct
  mode it runs the same Go functions in-process with a spinner, using the CLI's Drive token.
  `remove` uses the existing type-to-confirm prompt.
- **Knowledge list/detail:** `IndexInfo` gains `Subscription *SubscriptionSummary` (state,
  synced_at, synced_modified_at), filled from one search of subscription records per list call,
  not one per base.

### UI: tabs and where the warning lives

- **Tabs:** Vanilla `p-tabs` with `role="tablist"`/`tab`/`tabpanel`, arrow-key movement and
  `?tab=local|drive` in the URL (static export, `useSearchParams`). The detail view
  (`?kb=<name>`) stays outside the tabs, so links into a base keep working. source-health-ui
  extends the Local tab's table and adds no new tab; Kapa will be a third tab. The pattern is
  added to the `ui-conventions` table.
- **Names:** the tabs are labelled **Custom sources** and **Google Drive** (`?tab=drive`); the
  keys stay `local` and `drive` so links keep working.
- **Folder groups:** the Google Drive tab groups subscriptions by folder under a header row with
  the folder's name. Records carry `folder_name`, fetched through an optional `FolderNamer` on the
  Drive source when subscribing and refreshed by each check (one call per folder), best-effort: a
  folder Drive cannot name keeps its old name or shows the start of its ID.
- **Source picker:** chat, search and the answer wizard pick sources with one `SourcePicker`:
  labelled rows for Custom sources, Google Drive and kapa.ai, under a collapsible bar with the
  store status and a summary of the selection.
- **Drive tab:** reuses `GdriveImport`'s connect, resolve and pick steps for subscribing, then a
  subscriptions table. Checks run when the tab opens and on "Check for updates", never on a
  timer.
- **Warnings:** chat, search and answer already load the knowledge list for their chips. A chip
  for a base with `subscription.state` `syncing` or `failed` gets the word ("syncing", "sync
  failed") and an icon whose shape differs per state. One `p-notification--caution` banner per
  screen lists the affected selected bases with their last sync date; for failures it links to
  the Drive tab. The list is refetched on mount and when a subscription operation starts or
  ends (`useSubscriptionChanges`, over the shared operations feed), with no polling. A base
  with a running sync operation shows as syncing even if the list says synced: the daemon
  announces the operation before the sync records its state, so a list reloaded at that moment
  still reads synced (found when verifying 8.2).

## Risks / Trade-offs

- [A CLI sync in direct mode is not a daemon operation] → The UI's operations panel never shows it,
  and `useCompletedOps` never fires for it. The record's `syncing` state reaches the knowledge
  list, so chips and banners show it when a screen next loads its list. A screen that was already
  open shows it only after a reload. A sync from the UI, or from the CLI in daemon mode, is a
  daemon operation and updates open screens.
- [Sync downloads an archive the size of the base into the snap's temp space] → Same as Drive
  import today. The temp file is removed in every outcome, and the error says when the disk is
  full.
- [Without a daemon, the CLI uses its own Drive login] → A subscription added through the
  daemon and later synced by the CLI with no daemon running uses the CLI's account. A "no
  access" error names the connected account, and usage.md says which login each mode uses.
- [The team uploads an older archive after a newer one] → The latest upload wins, so the base
  goes back to the older content. Matching on upload time (not `modifiedTime`, which keeps the
  uploader's file date) is what makes "replace the file" work,
  and the manifest's `exported_at` is shown on the Drive tab after a sync so a step back is
  visible.
- [A legacy base with the subscribed name] → Counted as taken. The error tells the user to
  delete the legacy base first, as the upgrade note already says.

## Migration Plan

Additive. No existing data changes: the sources mapping gains fields, and existing bases are not
subscribed. Rolling back to a release without subscriptions leaves subscribed bases as ordinary
read-only bases. Such a base cannot be deleted there, so the docs tell users to unsubscribe
before downgrading.

## Open Questions

- Whether "Check for updates" on tab open should be rate-limited when a folder has many
  archives. Drive listing is one paged call per folder, so this is probably moot. It can be
  added later without changing the specs.
