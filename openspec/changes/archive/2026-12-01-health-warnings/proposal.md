# Proposal

## Why

Source health (phases [4] and [5]) is visible only on the Knowledge and Status pages, but
nobody asks questions there. A user chatting with, searching or answering an RFP from a base
whose sources are stale, have an update upstream or failed to ingest gets answers from old or
missing content, with no hint of it. The Drive sync warning already does this for subscribed
bases in the UI; the same warning should cover source health, and the CLI should say it too.

## What Changes

- Chat, search and answer warn about each selected custom base that has sources **stale**,
  **update available** or **error** (failed ingest). Aging does not warn. The warning gives
  counts per base ("3 of 14 sources stale, 1 with an update available") and points to where to fix
  it; it never blocks the request.
- **UI:** the base's chip on the source picker (chat, search) and on the answer runner's
  manifest preview gains a suffix naming its worst warned state with a count ("3 stale"),
  with that state's icon. The existing caution banner (`SubscriptionBanner`) becomes one
  banner for both kinds of warning: a line per warned base, sync lines unchanged, health
  lines linking to the base's page on the Knowledge page.
- **CLI:** `chat` (at start, and after `/use-knowledge` or resuming a chat with
  `/history`), the in-chat `/search`, `knowledge search` and `answer batch` (before the run)
  print one `Warning:` line per warned base to stderr, in daemon and direct mode. The
  same lines cover subscribed bases that are syncing or whose last sync failed, which the
  CLI does not report today. Standard output and the batch results file are unchanged.
- No new config keys, REST endpoints or response fields: the warning is computed from the
  base listing (`source_health`, `subscription`) that already exists.

## Capabilities

### New Capabilities

- `knowledge-health-warnings`: which selected bases warrant a warning when they are used
  (states, counts, subscribed bases), and how the CLI reports it on chat, search and answer.

### Modified Capabilities

- `local-ui-app`: chat, search and the answer runner show source-health warnings on base
  chips and in the shared caution banner, alongside the Drive sync warning.

## Impact

- **Services:** OpenSearch only (one base listing with the existing health aggregation per
  warning check). No change to the inference server or Tika.
- **Code:** shared warning rule and formatter in `cmd/cli/basic/knowledge`; CLI call sites in
  `cmd/cli/basic/chat` (direct and remote REPL), `knowledge.go` (`search`) and `answer.go`;
  UI `ui/lib/subscriptionState.ts` (or a sibling `baseWarnings` module),
  `SubscriptionBanner`, `SourcePicker`, `ManifestRunner`, `ChatScreen`, `SearchScreen`.
- **User-facing surfaces:** new stderr warning lines on `chat`, `/search`,
  `knowledge search` and `answer batch`; new chip suffixes and banner lines in the UI. Docs to
  update: `docs/usage.md` (chat, search and answer sections) and `docs/local-ui.md`
  (chat, search and answer warnings); the `ui-conventions` skill if the chip suffix pattern
  changes. No new flags, so `apps/completion.bash` is unchanged.
- **Config:** none added. The review interval (`knowledge.review.days`, package scope, and
  per-base overrides) still decides staleness.
