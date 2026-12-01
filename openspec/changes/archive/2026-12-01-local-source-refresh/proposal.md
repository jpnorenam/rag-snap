# Proposal

## Why

Sources ingested from a web page or a repository go stale silently: the page or the docs change,
and the base keeps answering from the old text until someone re-ingests by hand, one source at a
time. Source health ([4]) now says *when* a source is old; users need to see *whether* its origin
actually changed, and update just what changed, without re-embedding everything.

## What Changes

- **Check for updates.** A check compares URL sources and repository ingests with their origin
  without re-embedding anything: a repository ingest is listed again and each file's blob hash
  compared (one listing per repository ingest); a web page is fetched and its extracted content's
  checksum compared. The result is recorded per source (`up to date`, `update available`,
  `removed upstream`) and per repository ingest (files added upstream), with any check error.
- **Update available is a health state.** A source whose origin changed is `update available`
  until it is refreshed, whatever its age, and ranks between `stale` and `error` in a base's
  summary. A check that finds a source unchanged verifies it, restarting its review clock.
- **Refresh.** Refreshing re-fetches and re-ingests only what changed: unchanged sources are not
  re-embedded (today a forced re-ingest re-embeds them), changed ones are replaced, files added to
  a repository selection are ingested, and files removed upstream (or no longer matching the
  selection) are forgotten. Refresh does its own comparison, so a check first is optional.
- **Old content survives a failed refresh.** A changed source's new chunks are written before its
  old ones are removed; if fetching, extraction or indexing fails, the source keeps serving its
  previous content and records the error.
- **Scope:** one URL source, one repository ingest (all its files), or every refreshable source of
  one base. Uploaded files are not refreshable (they have no origin to re-read); they keep
  "Looks good" and re-upload. Subscribed (Drive) bases are refused: they are read-only.
- **CLI:** `knowledge check <base> [--source <id> | --group <id>]` and
  `knowledge refresh <base> [--source <id> | --group <id>]`, in direct and daemon mode;
  `knowledge list --sources` and `knowledge metadata` show the last check.
- **REST API:** `POST /1.0/knowledge/{name}/check` and `POST /1.0/knowledge/{name}/refresh`
  (optionally scoped to a source or group) as operations; check fields on source responses;
  `GET /1.0/knowledge/{name}/groups` listing repository ingests with their check results.
- **UI:** "Check for updates" and "Refresh" on the base detail (whole base) and per refreshable
  source and repository ingest; "Update available" in the Health column and filter; a refresh
  summary (updated, added, removed, unchanged, failed).
- **Out of scope:** refreshing every base and automatic checks by `ragd` ([7]); warnings on chat,
  search and answer ([6]); re-checking uploaded files; authenticated or JavaScript-rendered pages.

## Capabilities

### New Capabilities

- `knowledge-source-refresh`: checking URL sources and repository ingests against their origin,
  recording the result, and refreshing them (what is compared, what is replaced, added and
  removed, and how a failure leaves the base).

### Modified Capabilities

- `knowledge-source-health`: adds the `update available` state and its place in the summary
  order, and counts an unchanged check as verification. (This capability is introduced by
  `source-health-ui`; its specs are synced to the main specs before this change is implemented.)
- `rest-api-knowledge`: the check and refresh operations, check fields on sources, and the
  repository ingest listing.
- `local-ui-app`: check and refresh actions, the update available state and the refresh summary.

## Impact

- **Services:** OpenSearch (source and group records gain check fields; chunks gain a revision
  marker so a replacement can be committed after it is fully written). No inference server
  change. Tika: refreshing a changed source extracts it as ingest does; checking does not use
  Tika (web pages are extracted with the bundled trafilatura library). Outbound HTTP to GitHub,
  Gitea and the source URLs, as ingest already does.
- **Config:** none. Repository access keeps using `GITHUB_TOKEN` / `GITEA_TOKEN`.
- **Code:** `cmd/cli/basic/knowledge/` (check, refresh, chunk revisions), `cmd/cli/basic/processing/`
  (hash-only page fetch), `cmd/cli/basic/` (two commands, list and metadata output),
  `internal/api/`, `internal/apiclient/`, `ui/lib/`, `ui/components/knowledge/`.
- **User-facing surfaces:** two new CLI commands and changed list/metadata output; new REST
  endpoints and fields; new UI actions and state. Documentation to update: `docs/usage.md`,
  `docs/local-ui.md`, `docs/rest-api.md` (and `rest-api.yaml`), and the `ui-conventions` skill
  for any new pattern.
- **Data:** existing chunks have no revision marker; they are treated as the source's current
  revision, so no migration or re-ingest is needed.
