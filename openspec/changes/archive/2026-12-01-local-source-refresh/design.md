# Design

## Context

See proposal.md for why. What exists:

- **Source records** (`rag-snap-sources`, per generation) hold `origin` (`kind`, `location`, and
  for a repository file its blob hash in `version` and its ingest in `group_id`), `checksum`,
  `last_checked_at` (origin last read), `last_changed_at` and `last_verified_at`.
- **Repository groups** record each repository ingest's repository, resolved branch, path filter
  and extensions. `processing.ListGitHubRepoFiles` / `ListGiteaRepoFiles` return every matching
  file with its blob hash in one listing.
- **URL ingest** fetches the page, extracts the main content with trafilatura, writes it to a
  temp file and hashes that file: the stored checksum covers extracted content, not raw HTML.
- **Forced re-ingest** extracts first, then deletes the source's chunks, then bulk-indexes the new
  ones and writes the record with status `processing` → `completed`/`failed`. A bulk failure
  leaves the source with no chunks and status `failed`. Unchanged content is still re-embedded.
- **Repository orchestration is duplicated**: `knowledge/batch.go` (CLI) and
  `internal/api/handlers_ingest.go` (daemon) each list a repository and ingest its files.
- **Source health** (`health.go`, `health_list.go`) computes states on read; base summaries use
  one aggregation whose Painless script mirrors the Go age rule.
- **Per-base lock** (`lock.go`): the rebuild lock with owner and expiry, used by Drive sync.

## Goals / Non-Goals

**Goals:**
- One implementation of check and refresh in `cmd/cli/basic/knowledge`, used by the CLI's direct
  mode and by `ragd`.
- Checks that cost one listing per repository ingest and one page fetch per URL, with no Tika and
  no embedding.
- A changed source is replaced only once its new chunks are all written.

**Non-Goals:**
- Conditional HTTP (ETag / If-Modified-Since) for pages: the extracted-content checksum is the
  comparison; conditional requests can be added later without changing behaviour.
- Making a whole-base refresh atomic: each source is replaced on its own (see Risks).
- Refreshing every base or scheduling checks ([7]).

## Decisions

### 1. Check results live on the records, beside the freshness times

Source records gain `check_result` (`up_to_date`, `update_available`, `removed_upstream`),
`check_error` and `check_at` (the last attempt). A successful check also moves
`last_checked_at` (the origin was read); a failed one leaves it and sets `check_error`, keeping
the previous `check_result`. Repository groups gain `added_upstream` (count), `check_error` and
`check_at`, beside their existing `last_checked_at`.

Records are partial-updated (`updateSourceFields`), so a check never rewrites a record it did not
need to. The fields are added to the sources index mapping (keywords and dates) the way the
subscription fields were.

*Alternative:* a separate check-results record type. Rejected: health and listings already read
source records, and a second record per source doubles the reads.

### 2. "Update available" in the health rule and its aggregation

`ComputeSourceHealth`: `failed` → `error`; else `check_result` in (`update_available`,
`removed_upstream`) → `update_available`; else the age rule. `healthOrder` becomes fresh <
aging < stale < update_available < error, and `HealthCounts` gains `UpdateAvailable`.

The base-summary aggregation gains a third filter bucket, `update` (finished sources whose
`check_result` is one of the two), and the age histogram excludes them. The agreement test that
compares the aggregation with the Go rule covers the new state by seeding a source with a check
result.

Verifying ("Looks good") does not clear `check_result`; a refresh, a re-ingest or a later check
that finds the source unchanged does.

### 3. An unchanged result verifies

When a check or refresh finds a source unchanged it sets `last_verified_at` to the check time
(leaving `verified_by` empty), in the same partial update as the check fields. This uses the
existing age rule rather than adding `last_checked_at` to it, so uploads are unaffected and the
Painless script does not change.

### 4. Chunk revisions make a replacement safe

Chunks gain a `revision` keyword (added to the index template and, for existing generations,
by an `EnsureRevisionMapping` call like `EnsureLabelMapping`). Replacing a source:

1. Fetch and extract (as today). On error: record `check_error`, keep everything.
2. Bulk-index the new chunks with `revision = <new id>` (a timestamp-based id).
3. On any bulk error: `delete_by_query` `source_id = S AND revision = new`; record the error;
   the old chunks were never touched.
4. On success: `delete_by_query` `source_id = S AND NOT revision = new` (this also removes
   pre-revision chunks, which have no `revision`), then write the source record with the new
   checksum, version and times, `status: completed`, and clear the check fields.

The record is written last, so a failure leaves the previous record (status `completed`, old
checksum) and the source keeps its health. `IngestSource`'s forced re-ingest moves to the same
path, so `knowledge ingest --force` also stops losing content on an indexing failure, and also
skips re-embedding when the checksum is unchanged.

*Alternative:* rebuild the whole base into a new generation and swap the alias, as Drive sync
does. Rejected for a refresh: it re-embeds every unchanged source, which is what refresh exists
to avoid. Kept in mind for a later "rebuild base" action.

### 5. Comparing with the origin

- **Repository ingest:** list once with the group's recorded branch, path filter and extensions;
  compare each listed file's blob hash with `origin.version` of the source whose ID
  `RepoSourceID` gives. Listed but no source → added upstream; source but not listed → removed
  upstream (deleted, renamed, or no longer matching). The group's recorded branch is the resolved
  one, so a changed default branch is not followed (see Open Questions).
- **URL source:** `processing.CrawlURL` (fetch + trafilatura), then hash the extracted file as
  ingest does. A refresh of a changed page reuses that file for extraction, so the page is fetched
  once.

### 6. One `Refresher`, two front ends

`knowledge.Refresher{Client, TikaURL, Tokens, Progress}` with `Check(ctx, base, Scope)` and
`Refresh(ctx, base, Scope)` returning a `RefreshReport` (counts and failures). `Scope` is the
whole base, one source ID, or one group ID. Repository listing and per-file ingest move out of
`batch.go` and `handlers_ingest.go` into shared helpers the refresher also uses, so the three
callers cannot drift.

The daemon runs both as operations (`runTask`, resources `knowledge: /1.0/knowledge/<name>`),
reporting progress (`sources_done` / `sources_total`) and putting the report in the operation
metadata. The CLI calls the refresher directly in direct mode, or waits on the operation in
daemon mode, and both print the report through one printer.

### 7. One check or refresh per base: the base lock

Check and refresh take the existing per-base lock (`acquireLock`, with its one-hour expiry, so a
crashed run cannot wedge the base). A refresh can outlast an hour (re-embedding a large
repository), and the lock has no renewal today, so a new `renewLock` rewrites the lock's start
time, guarded by the lock's document version as `verifyLock` already is; the refresher renews
after each source once five minutes have passed since the last renewal. A renewal that finds the
lock taken over stops the run and reports it. Its owner names the action, so the conflict error says "a refresh of
'docs' is running" rather than "rebuild". Ingest and forget do not take the lock today and still
do not; a user who ingests into a base while refreshing it may see the refresh report that source
as changed or failed, which is harmless.

### 8. Uploads and subscribed bases

A scope that names an uploaded source is refused (400 / CLI error) with "re-ingest it or mark it
as still right". A whole-base scope skips uploads and counts them as `skipped`. Read-only and
legacy bases are refused through the existing `CheckWritable` and `RefuseLegacy`.

### 9. UI

- **Base header:** "Check for updates" (`p-button`) and "Refresh" (`p-button`; "Ingest document"
  stays the one `p-button--positive`), shown when the base is writable and has a URL source or a
  repository ingest. Both are tracked operations; while one runs both are disabled with a spinner
  and label change.
- **Health cell:** "Update available" uses a new `SourceHealthLabel` state with its own icon shape
  (a downward arrow into a tray) and the caution border; its cell offers "Refresh" (this source)
  instead of "Looks good". The filter strip gains the state. A removed-upstream source's title
  says "Removed upstream; refreshing removes it from this base".
- **Repository ingests:** a table under the sources (repository, branch, path filter, extensions,
  files, last check, "N new files upstream") with per-row "Check for updates" and "Refresh". Its
  data comes from the new groups endpoint.
- **Failed checks:** a source whose last check failed keeps its state and shows a muted "Last
  check failed" under it, with the error on hover, so a stale-looking "Fresh" is not mistaken for
  a confirmed one.
- **Summary:** the operation's report becomes a positive notification ("Refreshed docs: 2 updated,
  1 added, 4 unchanged") or, with failures, a caution notification listing each failure. Follows
  the existing `useCompletedOps` pattern in `KbDetail`.

## Risks / Trade-offs

- [Search briefly sees old and new chunks of a source while it is replaced] → between steps 2 and
  4 a query can return both; the window is one `delete_by_query`. Accepted; the alternative is a
  generation swap per refresh.
- [A whole-base refresh is not atomic] → sources are replaced one by one, so a base can be half
  refreshed if the run is cancelled or fails. Each source is consistent on its own, and the
  report says exactly what changed; running refresh again finishes the rest.
- [Pages that change on every load] → the checksum covers extracted main content, which drops
  most boilerplate, but a page with a timestamp or counter in its main text will always read as
  changed. Refresh still re-ingests correctly; the cost is a re-embed. Document it.
- [GitHub rate limits] → a base check makes one listing call per repository ingest (plus the
  branch lookup), within the unauthenticated limit for a handful of ingests; `GITHUB_TOKEN`
  raises it, as for ingest.
- [Painless/Go drift for the new bucket] → the existing agreement test gains a source with a check
  result.
- [A refresh outlives the lock] → renewed every five minutes (Decision 7); if the process dies,
  the lock lapses within the hour as it does today.

## Migration Plan

No data migration: existing chunks have no `revision` and are treated as the current one;
existing records have no check fields and read as never checked. New mapping fields are added on
first use. Rollback is a snap revert; older code ignores the new fields, and chunks carry an
extra keyword it does not read.

## Open Questions

- Should a repository ingest follow its repository's default branch when that changes? Today the
  resolved branch is recorded and kept; following the default would need the group to record
  that it was unspecified. Deferrable: it changes no spec here.
