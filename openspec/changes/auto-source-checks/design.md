# Design

## Context

Checks already exist as `Refresher.Begin` + `Run` under the base lock (`LockCheck`), and the
REST handlers run them as tracked operations whose description starts with "Checking", which
the UI uses to disable its buttons. Every check stamps `check_at` on each source it read
(success or failure) and on a fully checked repository ingest. Drive subscriptions have
`CheckSubscriptions`, which records `last_checked_at` per subscription. ragd already runs one
background loop (backend probes) from `Server.Serve`. Config is snapctl-only; package keys are
registered in `apps/package-config.sh`, and `knowledge.review.days` shows the "read on every
call" pattern.

## Goals / Non-Goals

**Goals:**
- Keep health current without anyone clicking, at a predictable, configurable cost.
- Reuse the manual check path exactly, so results, locks and UI behave the same.

**Non-Goals:**
- Applying updates or syncing automatically.
- Per-base intervals (one global interval; a per-base override can come later).
- Desktop or e-mail notifications; the UI's existing health states are the signal.
- The CLI without ragd: automatic checks are a daemon feature.

## Decisions

- **Due-ness from existing records, no new state.** A base is due when any web page or
  repository file in it, or any repository ingest, has its latest read (`check_at`, falling
  back to `last_checked_at`, which ingest sets) older than the interval. A manual check resets
  it; a restart loses nothing. Alternative: a per-base "last automatic run" record — rejected
  as a second clock that disagrees with manual checks.
- **A failed read counts as a read.** `check_at` is stamped on failures too, so a repository
  that needs a token is retried once per interval, not every pass.
- **One pass every 10 minutes, one base at a time.** The pass reads the interval, lists bases,
  and runs each due base's check to completion before the next, so at most one automatic check
  runs and GitHub/Gitea and web servers see a gentle load. The first pass waits 2 minutes after
  start, so startup work and the backend probes settle first.
- **Same operation as a manual check**, described "Checking knowledge base "x" (automatic)",
  so the UI shows and disables it the same way and its report is in the operation metadata.
  A base already locked (a manual check, refresh, import, sync or publish) is skipped and
  picked up by a later pass. The lock owner is ragd's usual process owner.
- **Which bases:** writable custom bases (not legacy, not read-only, not subscribed) with at
  least one web page or repository source. Bases with only uploads are never checked: there is
  no origin.
- **Drive:** in the same pass, subscriptions whose `last_checked_at` is older than the interval
  (or never set) are checked with `CheckSubscriptions` when Drive is connected; when it is not,
  the pass skips Drive without logging every time.
- **Config `knowledge.check.hours`:** package key, default `24`, whole hours `0`–`8760`; `0`
  disables. An invalid value falls back to 24 with one warning (as `knowledge.review.days`).
  Hours rather than days so a team can choose e.g. 6.
- **UI:** `auto_check_hours` on each base's `source_health` (0 when off). The base page shows
  it beside the review interval; the list's tooltip mentions it. No new pattern.

## Risks / Trade-offs

- [Rate limits on unauthenticated GitHub reads (60/hour)] → one listing call per repository
  ingest per interval; a base with dozens of repositories without a token could hit it, which
  shows as Error on those repositories until the next pass. Default tokens avoid it.
- [A long check holds the base lock] → only one automatic check at a time; a user action on
  that base gets the usual "being checked" 409 and the UI shows the running operation.
- [Laptop asleep] → the pass runs on wake; due-ness is computed from timestamps, not ticks.

## Migration Plan

New package key registered by `package-config.sh` on install and refresh; existing
installations get the default (24 hours) on the next refresh. Rollback: set it to `0`.
