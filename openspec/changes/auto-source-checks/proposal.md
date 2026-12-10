# Proposal

## Why

Sources only learn that their origin changed when someone clicks Check for updates. A base
nobody opens for weeks drifts silently, and the health states it shows are only as fresh as
the last manual check. The roadmap's phase [7] asks ragd to run those checks itself while
leaving every update to the user.

## What Changes

- ragd runs a check of each writable custom base whose web pages and repository ingests were
  not all checked within the configured interval, one base at a time, as ordinary tracked
  check operations. A manual check counts, so nothing is checked twice.
- ragd checks Drive subscriptions on the same interval (is a newer archive in the folder?),
  only when Drive is connected. It never syncs.
- Automatic checks never re-ingest, add or remove anything: applying updates stays a user
  action (Update all, Update, Sync).
- New config key `knowledge.check.hours` (**package** scope, default `24`; `0` turns
  automatic checks off), read on every pass so a change applies without restarting ragd.
- A base's source health in the REST API gains `auto_check_hours`, and the UI says
  "Checked automatically every 24 hours" (or that automatic checks are off) on a base's page
  and in the list's Check for updates tooltip.
- Touches OpenSearch (source and group records, base locks) and the origins (web pages,
  GitHub/Gitea, Drive). Not the inference server or Tika: a check does not extract or embed.
- User-facing surfaces: the knowledge base page and list (UI) and a new config key.
  Documentation to change: `docs/usage.md` (configuration), `docs/local-ui.md`,
  `docs/rest-api.md`.

## Capabilities

### New Capabilities
- `knowledge-auto-check`: ragd's periodic checks of custom bases and Drive subscriptions,
  their interval setting, and the guarantee that they never apply updates.

### Modified Capabilities
- `rest-api-knowledge`: a base's source health reports the automatic check interval.
- `local-ui-app`: a base's page and the list say how often sources are checked automatically.

## Impact

- `internal/api`: a scheduler started with the server; health views carry the interval.
- `cmd/cli/basic/knowledge`: a "when was this base last checked" query and the config reader.
- `apps/package-config.sh`: registers `knowledge.check.hours`.
- `ui/`: one line on a base's page and in a tooltip.
