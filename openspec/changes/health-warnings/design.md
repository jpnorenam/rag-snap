# Design

## Context

See proposal.md for why. What exists:

- **The base listing carries everything needed.** `GET /1.0/knowledge` (daemon) and
  `OpenSearchClient.ListIndexes` + `SourceHealthByBase` (direct mode) give each base's
  `source_health` (counts per state, from one aggregation) and `subscription` (state,
  `synced_at`). Subscribed bases have no `source_health`.
- **UI:** chat, search, the answer runner and the build wizard's run step already load that
  listing for their chips and show `SubscriptionBanner` from `baseWarnings(selected, bases)`
  in `ui/lib/subscriptionState.ts`. Chips get `SubscriptionChipSuffix` in `SourcePicker` and
  `ManifestRunner`. `useSubscriptionChanges` reloads the listing when a sync starts or ends.
  `SourceHealthLabel` draws a per-state icon (`HealthIcon`, not exported).
- **CLI:** no surface warns about bases today. `knowledge search` already prints `Warning:`
  lines to stderr (kapa.ai fallbacks). Chat has two REPLs: direct (`chat/client.go`,
  `Session.ActiveIndexes`, `/use-knowledge` in `commands.go`, resume in `turn.go`) and daemon
  (`chat/remote.go`, `remoteSetActiveBases`, `remoteHistory`). `answer batch` runs in the
  daemon (`runBatchRemote`) or directly (`chat.ProcessBatchChat`).

## Goals / Non-Goals

**Goals:**
- One rule for which bases warn and one line format, shared by every CLI surface and mirrored
  (and tested against the same cases) in the UI.
- No change to the REST API, the chat websocket protocol or any result format.

**Non-Goals:**
- Warnings for REST API clients (search or answer responses carrying warnings). API clients
  can read the listing; adding them would make the UI show each warning twice.
- Warnings inside the batch results file or answer review.
- Naming the affected sources, dismissing a warning, or asking for confirmation.
- Warning on kapa.ai groups.

## Decisions

### 1. The rule lives in `cmd/cli/basic/knowledge`, computed client-side

`knowledge.BaseWarnings(selected []string, bases []BaseStatus) []BaseWarning`, where
`BaseStatus{Name, Legacy, Health *BaseHealth, Subscription *SubscriptionSummary}` and
`BaseWarning` is either a sync warning (`State`, `SyncedAt`) or a health warning (`Total`,
`Stale`, `UpdateAvailable`, `Error`). `WarningLine(BaseWarning) string` formats the stderr
line. Both are pure and table-tested on the spec's scenarios. Selected names are matched with
and without the `rag-snap-context-` prefix, since the direct chat session holds index names.

*Alternative:* the daemon computes warnings and returns them with search results and chat
frames. Rejected: the UI already has the listing, direct mode has no daemon, and the websocket
would need a new frame.

### 2. Two small fetchers, one printer

- Direct mode: `(*OpenSearchClient).BaseStatuses(ctx, reviewDays, now)` = `ListIndexes`
  (which attaches subscriptions) plus `SourceHealthByBase`.
- Daemon mode: `apiclient.ListKnowledge` mapped with the existing `fromAPIBaseHealth`.

Both are wrapped as a `knowledge.StatusFetcher` (`DirectStatuses(client, reviewDays)`,
`DaemonStatuses(dc)`), and `WarnAboutBases(ctx, w, fetch, selected, debug)` prints the lines,
swallowing a listing error (shown only with `--debug`, or `--verbose` in chat), per the
"never blocks" requirement. The direct chat `Session` holds a `Statuses` fetcher, built where
the session is created from `knowledge.ReviewDays(cfg)`; the daemon REPL builds one from the
`apiclient.Client` it already holds. Everything lives in `knowledge`, so `chat` can call it
without importing `basic`, and tests swap in a fake fetcher.

### 3. When the CLI checks

Only when the selection changes, never per chat turn: chat start (initial bases), after
`/use-knowledge`, after `/history` resumes, and each one-shot command (`knowledge search`,
`/search`, `answer batch` before the first question). Each check is one listing (the health
aggregation measured 13–30 ms), so search latency is unaffected in practice.

### 4. UI: one warning model, one banner

`baseWarnings` in `ui/lib/subscriptionState.ts` moves to a new `ui/lib/baseWarnings.ts` and
returns a union: `{ kind: "sync", name, state, syncedAt }` or `{ kind: "health", name, total,
stale, update_available, error }`, using the same rule as Decision 1 (shared case table in the
unit tests). Sync warnings come first in selection order, then health warnings, so the
existing Drive lines keep their place.

`SubscriptionBanner` becomes `KnowledgeWarningBanner` (same `p-notification--caution`,
`role="status"`). Health lines read "“docs”: 2 of 14 sources stale, 1 with an update available"
and link to `/knowledge/?kb=docs`. Title: one sync warning keeps today's titles; one health
warning reads "“docs” has sources that need attention"; several warnings keep "Some selected
knowledge bases are not up to date".

### 5. UI: the chip names the worst warned state

`HealthIcon` is exported from `SourceHealthLabel` and a `HealthChipSuffix` shows the worst
warned state (error, then update available, then stale) with its icon and count: "3 stale",
"1 update available", "1 error". The icon shape, the word and the count carry the state, so
colour is not needed (the chip stays neutral or `p-chip--positive` when selected, as today).
A base never has both suffixes (subscribed bases have no health). This extends the existing
chip-suffix pattern; the `ui-conventions` skill gains a row for it.

### 6. UI reloads when health may have changed

`useSubscriptionChanges` generalises to `useKnowledgeChanges`: besides syncs it reloads the
listing when an ingest, check, refresh or Drive import operation ends, so a warning clears
after a refresh started from another tab. Verify ("Looks good") is synchronous and happens
on the Knowledge page; screens pick it up on their next load.

## Risks / Trade-offs

- [Warning fatigue on bases with many old uploads] → aging never warns; the line points to
  `knowledge list <base> --sources`, where "Looks good" (`knowledge verify`) or a longer
  per-base interval silences it at the source rather than in the warning.
- [A stale listing in a long chat session] → the CLI checks only when the selection changes,
  so a base that goes stale mid-session is reported at the next change. Accepted: staleness
  moves in days.
- [Rule drift between Go and TypeScript] → both test the same case table (copied into each
  test file with a comment naming its twin).

## Migration Plan

None: no stored data or API changes. Rollback is a snap revert.
