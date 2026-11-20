# Proposal

## Why

A team maintains the shared "main set" of commercial knowledge (past RFPs, SKU books, deployment
templates, SOWs) as pre-built archives in a Google Drive folder. Today each user imports an
archive once with `knowledge import --url` and then has no way to know that a newer archive has
been uploaded, no safe way to take it while the base is in use, and nothing stops them from
ingesting into or deleting what should be the team's copy. v1 knowledge storage added the pieces
this needs (generation rebuild-and-swap, read-only bases, archive v2 with a model check), so
users can now subscribe to a team archive and keep it current without re-embedding anything.

## What Changes

- **Subscribe to a Drive archive.** A user picks archives from a Drive folder and subscribes to
  each one. A subscription is matched by folder and archive name, not by Drive file ID, so it
  survives the team deleting an old tarball and uploading a new one. When several archives in
  the folder match, the most recently uploaded one wins.
- **Subscribed bases are read-only.** The first sync creates the base read-only, and every sync
  keeps it read-only. All existing read-only refusals apply (ingest, forget, label changes,
  `knowledge delete`).
- **Check and sync on demand.** The user checks a subscription (or all of them) for an update:
  a newer matching archive than the one last synced. Syncing downloads the archive and replaces
  the base through rebuild-and-swap, so the previous version keeps answering until the swap. A
  failed sync leaves the previous version in place and records the error. Automatic background
  checks are out of scope (roadmap phase [7]).
- **Syncing warning.** While a subscribed base is syncing or its last sync failed, chat, search
  and answer show the base's state on its chip and a banner saying answers still come from the
  previous version and when it was synced.
- **Name clash is refused.** Subscribing under a name that a local base already uses is refused
  with an error naming the base; the user picks another local name or removes the local base.
- **Unsubscribe deletes the base.** Unsubscribing is the only way to remove a subscribed base;
  it deletes the base and the subscription.
- **Knowledge page tabs.** The Knowledge page gets tabs: **Local** (today's list and detail,
  unchanged) and **Drive** (subscriptions: folder, archive, state, synced version and time,
  update available, actions). A Kapa tab is left for later. The tab structure is the one
  source-health-ui (phase [4]) builds on.
- **CLI parity.** New `knowledge subscription` subcommands (`list`, `add`, `check`, `sync`,
  `remove`), working in direct and daemon mode.
- **One Drive connection.** When a daemon is running, the CLI's Drive import goes through it,
  as other knowledge commands already do, so the CLI and the UI use the daemon's Drive
  connection. Without a daemon, the CLI keeps its own Drive login.
- **REST.** New `/1.0/knowledge-subscriptions` endpoints; sync is an async operation. The
  knowledge list and detail report whether a base is subscribed.

## Capabilities

### New Capabilities

- `knowledge-drive-subscriptions`: subscribing a knowledge base to a Drive archive, matching
  the newest archive by folder and name, checking for and syncing updates through
  rebuild-and-swap, sync state and errors, read-only for subscribed bases, name clashes, and
  unsubscribing; the CLI `knowledge subscription` commands.
- `rest-api-drive-subscriptions`: the REST surface for subscriptions (list, create, check, sync
  as an operation, delete) and the subscription fields on the knowledge list and detail.

### Modified Capabilities

- `rest-api-gdrive-import`: resolve reports each archive's modified time and checksum, and the
  CLI's Drive import uses the daemon's Drive connection when a daemon is running.
- `local-ui-app`: the Knowledge page gains Local and Drive tabs, the Drive tab manages
  subscriptions, and chat, search and answer show a subscribed base's syncing or failed state
  on its chip and in a banner.

## Impact

- **Services:** OpenSearch (subscription records, rebuild-and-swap of subscribed bases) and
  Google's Drive and OAuth APIs (folder listing, download). No change to the inference server
  or Tika.
- **Code:** a new subscription store and sync in `cmd/cli/basic/knowledge/` (reusing
  `Rebuild`, `ImportKnowledgeBase`'s archive validation, `ListDriveArchives`,
  `DownloadDriveArchive`, read-only); new CLI commands in `cmd/cli/basic/`; new handlers and
  routes in `internal/api/` and `internal/apiclient/`, with apiclient methods for the existing
  Drive routes so `knowledge import --url` uses the daemon; Knowledge page tabs, a Drive tab and
  chip/banner states in `ui/`.
- **Config:** no new keys. Drive access reuses `gdrive.client.id` / `gdrive.client.secret`
  (package scope), the daemon's Drive token when a daemon runs, and the CLI's own token only
  without one.
- **User-facing surfaces and docs:** new CLI commands (`docs/usage.md`), new REST endpoints
  (`docs/rest-api.md`, regenerated `rest-api.yaml`), the Knowledge page tabs and chips
  (`docs/local-ui.md`), and the tab pattern in the `ui-conventions` skill.
- **Out of scope:** publishing to Drive (phase [P]), automatic checks (phase [7]), per-source
  health (phases [4]–[6]).
