# Design

## Context

v1 storage (archived `v1-knowledge-storage`) gives every source record in `rag-snap-sources`
`ingested_at`, `last_changed_at`, `last_verified_at` (nullable), `verified_by` and
`review_interval_days` (nullable), plus `status` (`processing`, `completed`, `failed`). Each
base name is an alias over a generation index whose mapping `_meta` already holds per-base
settings (`default_label`, `read_only`). Subscribed bases are read-only and carry a
`subscription` summary from drive-subscriptions. Config is read only through `snapctl`, with
`package` then `user` precedence; package keys are registered by `apps/package-config.sh`
from the install and post-refresh hooks.

The CLI talks to OpenSearch directly in direct mode and to `ragd` in daemon mode, and both
modes render through shared printers. The UI follows `ui-conventions`.

## Goals / Non-Goals

**Goals:**
- One health rule in Go (with its age arithmetic mirrored in one aggregation script, see
  decision 2), used by the CLI, the REST API and (through the API) the UI.
- Health for every list and detail view without extra round trips per base.
- No new storage: reuse source records and the generation `_meta`.

**Non-Goals:**
- Persisting the health state. It is derived on read, so it can never go out of date.
- `update available`, origin re-checks and refreshing (local-refresh [5]).
- Warnings on chat, search and answer (health-warnings [6]).
- Using the per-source `review_interval_days` field, and per-label intervals.
- Carrying the per-base interval in export archives.

## Decisions

### 1. Health is computed on read by one pure function

`knowledge.SourceHealth(meta SourceMetadata, interval int, now time.Time) *Health` returns
`nil` for `processing`, `error` for `failed`, else `fresh`/`aging`/`stale` from the age rule
(spec: age from the later of `last_changed_at` and `last_verified_at`, else `ingested_at`;
`aging` past 75% of the interval, `stale` past 100%). Ages are whole days, rounded down, so the
spec's 22/23/30/31 thresholds hold exactly: `aging` when `age > 0.75·interval`, `stale` when
`age > interval`. `BaseHealth` folds a base's source healths into counts and a worst state. Both
take `now` so they are deterministic in tests.

*Alternative:* store the state on the record and update it with a background job. Rejected: a
job is needed only because the stored value goes stale, and ragd is not always running in
direct mode.

### 2. Base summaries come from one aggregation

The knowledge list adds two requests however many bases and sources there are: one mapping read
for every generation's `_meta` (the per-base intervals), and one aggregation over
`rag-snap-sources` that counts, per generation, the failed sources and the finished sources by
age in whole days. A Painless script computes each record's age (the later of `last_changed_at`
and `last_verified_at`, else `ingested_at`); Go then applies the interval to each day bucket
with the same `stateForAge` the per-source rule uses. An integration test checks that the
aggregation and the rule over the listed records agree on every base.

*Alternative tried first:* fetch every source record and compute in Go. With about 7,000
records on the test cluster it added 120-210 ms per list, even with `_source` trimmed or doc
values, because the cost is fetching the hits. The aggregation adds 13-30 ms, and grows with
the number of distinct ages, not records. The price is the age arithmetic existing twice (Go and
Painless), which the agreement test guards.

### 3. The per-base interval lives in the generation `_meta`

Key `review_interval_days` beside `default_label`, written with the existing `updateMeta`
(which merges, since OpenSearch replaces `_meta` whole). An absent key means "use the default".
Read-only and legacy bases refuse the write through the existing read-only check.

The interval is not added to the export manifest: subscribed bases never use it, and an
imported local base falling back to the importer's default is acceptable. Revisit if users ask.

### 4. Global default is a package config key

`knowledge.review.days`, registered as `30` in `apps/package-config.sh`. Because it is a
package key, `rag set knowledge.review.days=14` works as a user override and `rag config`
shows its provenance. Both the CLI and `ragd` read it on each request rather than caching it,
so a change applies without restarting the daemon. An unparsable or out-of-range value falls
back to 30 and is reported once as a warning, so a bad config cannot break listing.

No new secrets, snap interfaces, plugs or bundled binaries. The only hook change is the one
new `register_package_key` line, which runs on install and post-refresh, so existing installs
pick it up on refresh.

### 5. Verify is a partial update of one record

`VerifySource(ctx, kb, sourceID, now)` updates only `last_verified_at` on the current
generation's record, leaving `verified_by` empty (decided: timestamp only, no personal data in
archives). It refuses read-only and legacy bases and `processing` sources. The CLI's
`knowledge verify` loops over the IDs and reports each, exiting non-zero if any failed, the
same pattern as existing multi-target commands.

### 6. PATCH becomes a partial update

Today `PATCH /1.0/knowledge/{name}` requires `default_label`. It changes to optional fields
decoded with presence tracking: `default_label` (string), `apply_to_existing` (only with a
label) and `review_interval_days` (number or `null`; `null` clears). At least one field must
be present, else 400. Existing clients that send `default_label` keep working unchanged.

### 7. Field names: `source_health` on bases, `health` on sources

Knowledge base responses already have a string `health` field: OpenSearch's index health
(green, yellow, red). Renaming it would break API clients, so the base summary is
`source_health`. Source responses have no such field, so their state is `health`.

### 8. UI follows existing patterns

- **State display:** a bordered tag like the subscription state (`.sub-state`): the state in
  words plus a line-SVG icon whose shape differs per state (fresh: tick circle; aging: clock; stale:
  warning triangle; error: cross octagon), coloured with `--vf-color-border-{positive,caution,
  negative}`. Colour is never the only signal. A shared `SourceHealthLabel` component, like
  `SubscriptionStateLabel`.
- **Filter:** the sanctioned "filter by category with counts" chip strip (`JudgeStrip`), with
  neutral chips, never `p-chip--positive`.
- **"Looks good":** a quiet bordered button in the source's Health cell, under its state, since
  it acts on that state. As a third row action beside Metadata and Forget it squeezed the fixed-
  layout table until buttons overlapped the Health column; the sources table now also gives its
  short columns explicit widths. Per-row in-flight state; the row is updated from the response,
  not by reloading the list.
- **Interval modal:** follows `EditLabelModal`: two `p-radio`s ("Set an interval for this base"
  with a number field, or "Use the default"), validated in the browser (`noValidate`, so the
  error shows as `p-form-validation`, not a browser tooltip). The default's value is not in the
  API response when a base overrides it, so the modal names the setting rather than a number.
- **Status card:** a "Knowledge health" zone between Services and Configuration, a fact list
  (`analysis-triage`) built from the `GET /1.0/knowledge` list the page fetches with the
  services on load and Refresh; no new endpoint. It loads and fails on its own, so an
  unreachable knowledge store does not hide the service cards. Counts link to
  `knowledgeTabHref()`.
- The `ui-conventions` skill gains a row for the source health label.

Pure helpers (state text, "N/M fresh", filtering, the interval field, the Status summary) go in
`ui/lib/sourceHealth.ts` with tests,
like `subscriptionState.ts`.

## Risks / Trade-offs

- [The Painless age script drifts from the Go rule] → both are small and documented as twins,
  and `TestIntegrationSourceHealthByBase` compares them on every base of the test cluster.
- [Clock skew between the CLI host and OpenSearch] → none: all times are written and compared
  by the CLI or ragd host in UTC.
- [Users press "Looks good" without checking] → accepted. The action is a deliberate statement
  and its time is visible in the metadata; recording who would add personal data to archives.
- [Imported sources look stale immediately] → expected: imports keep the exporter's times (an
  existing requirement), so a base exported long after its last change arrives stale. That is
  accurate, and "Looks good" fixes it per source.
- [Knowledge list gets slower] → two extra requests per list call: 13-30 ms on the test
  cluster (13 bases, about 7,000 records).

## Migration Plan

No data migration: the fields already exist and are empty or set. Shipping order: Go rule and
storage, then REST and CLI, then UI. Rollback is a snap revert; the only persisted additions
are `last_verified_at` values and the `_meta` key, which older code ignores.
