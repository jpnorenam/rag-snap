# Proposal

## Why

v1 storage records, for every source, when its content last changed and fields for verification
and a review interval, but nothing reads them: a pricing PDF ingested a year ago looks exactly
like one ingested yesterday. Users need to see which sources are getting old, confirm the ones
that are still right, and spot bases whose content needs attention, before stale answers reach
an RFP.

## What Changes

- **Source health states.** Every source in a custom (non-subscribed) base gets a health state
  computed from its age against its base's review interval: `fresh`, `aging` (the last 25% of the
  interval), `stale` (past the interval) or `error` (the ingest failed). Age runs from the later
  of the source's last-changed and last-verified times. A source still being ingested has no
  health state. One Go function owns the rule, so the CLI, REST API and UI always agree.
- **Base health summary.** Each custom base reports its worst source state and counts per state
  ("12/14 fresh"). Subscribed (Google Drive) bases keep their sync state instead: their content
  age is the publishing team's concern, and they are read-only.
- **"Looks good to me".** A user can confirm a source is still correct, which sets its
  last-verified time to now and restarts its clock. Only the time is recorded; `verified_by`
  stays empty so no personal data travels in exported archives. Refused on read-only and legacy
  bases.
- **Review intervals.** A global default of 30 days in new snap config key
  `knowledge.review.days` (`package` scope, user-overridable), and an optional per-base override
  stored with the base. The per-source `review_interval_days` field stays unused for now.
- **CLI:** `knowledge list` shows each base's health summary; `knowledge list <base> --sources`
  and `knowledge metadata` show each source's state and when it becomes due; new
  `knowledge verify <base> <source-id>...` and `knowledge review-interval <base> [days|--clear]`.
- **REST API:** health on the knowledge list/detail and source list/detail responses;
  `POST /1.0/knowledge/{name}/sources/{id}/verify`; `review_interval_days` on
  `PATCH /1.0/knowledge/{name}`.
- **UI:** a health summary per base on the Custom sources tab; a Health column, a filter by
  state and a "Looks good" action on the base detail sources table; a review interval setting on
  the base detail; a knowledge health card on the Status page.
- **Out of scope:** `update available` (needs the origin re-checks of local-refresh [5]);
  warnings on chat, search and answer (health-warnings [6]); per-source and per-label intervals.

## Capabilities

### New Capabilities

- `knowledge-source-health`: how a source's health state and a base's health summary are
  derived (states, review interval resolution, aging threshold), and verifying a source.

### Modified Capabilities

- `rest-api-knowledge`: health fields on knowledge base and source responses, the verify
  endpoint, and the per-base review interval on PATCH.
- `local-ui-app`: health on the knowledge list and base detail, the "Looks good" action, the
  review interval setting, and the Status page knowledge health card.

## Impact

- **Services:** OpenSearch only (reads and updates source records in `rag-snap-sources`; stores
  the per-base interval in the generation's mapping `_meta`, beside the default label). No
  inference server or Tika changes.
- **Config:** new key `knowledge.review.days`, `package` scope with default `30`, registered in
  `apps/package-config.sh` (install and post-refresh), overridable with `rag set`.
- **Code:** `cmd/cli/basic/knowledge/` (health rule, verify, interval), `cmd/cli/basic/`
  (list/metadata output, two new subcommands for both direct and daemon modes),
  `internal/api/` and `internal/apiclient/`, `ui/lib/api/`, `ui/components/knowledge/`,
  `ui/components/StatusScreen.tsx`.
- **User-facing surfaces:** two new CLI subcommands and changed `knowledge list` /
  `knowledge metadata` output; new UI column, filter, action, setting and Status card; new REST
  endpoint and fields. Documentation to update: `docs/usage.md`, `docs/local-ui.md`,
  `docs/rest-api.md`, and the `ui-conventions` skill for any new visual pattern.
- **Exports:** last-verified times already travel in archives (existing metadata requirement);
  the per-base interval does not, so an imported base uses the importer's default.
