# knowledge-health-warnings Specification

## Purpose
Warn, wherever knowledge bases are used to answer or search, when a selected base's content
may be out of date or incomplete, so the user can weigh the results and fix the base on the
Knowledge page.

## Requirements

### Requirement: Which selected bases warrant a warning

A selected custom base SHALL warrant a health warning when at least one of its sources is
stale, has an update available, or is in error. The warning SHALL carry the base's number of
sources with a state and the count of each warned state. Fresh and aging sources SHALL NOT
cause a warning. A subscribed base SHALL warrant a sync warning when its subscription is
syncing or its last sync failed, carrying the date of its last successful sync, and never a
health warning. Legacy bases and bases without sources SHALL NOT warrant a warning. Warnings
SHALL be listed in the order the bases were selected.

#### Scenario: Stale and update-available sources

- **GIVEN** base `docs` has 14 sources: 10 fresh, 1 aging, 2 stale and 1 update available
- **WHEN** `docs` is selected
- **THEN** it warrants a health warning with 14 sources, 2 stale and 1 update available

#### Scenario: Aging only

- **GIVEN** base `docs` has 12 fresh and 2 aging sources
- **WHEN** `docs` is selected
- **THEN** no warning is raised for it

#### Scenario: Failed ingest

- **GIVEN** base `docs` has one source whose ingest failed
- **WHEN** `docs` is selected
- **THEN** it warrants a health warning with 1 in error

#### Scenario: Syncing subscribed base

- **GIVEN** subscribed base `commercial` is syncing and was last synced on 20 Nov 2026
- **WHEN** `commercial` is selected
- **THEN** it warrants a sync warning naming 20 Nov 2026 and no health warning

### Requirement: Warnings never block

A warning SHALL NOT stop, delay for input, or change the result of a chat turn, search or
answer run. When the base listing needed to compute warnings cannot be read, the request SHALL
proceed without warnings.

#### Scenario: Listing fails

- **WHEN** the base listing cannot be read before a search
- **THEN** the search runs and prints its results with no warning

### Requirement: CLI warns on chat, search and answer

The CLI SHALL print one line per warned base to standard error, prefixed `Warning:`, in both
daemon and direct mode:

- `chat`: when the session starts with its initial bases, after `/use-knowledge` changes the
  active bases, and after `/history` resumes a chat;
- the in-chat `/search` and `knowledge search`: before the results;
- `answer batch` running a manifest: once, for the manifest's bases, before the first
  question.

A health line SHALL name the base, give the counts of the warned states out of its sources,
and say how to review them (`knowledge list <base> --sources`). A sync line SHALL say the base
is syncing, or that its last sync failed, and that results come from the version synced on its
last sync date (or that there is no earlier version). Standard output, JSON output and the
batch results file SHALL NOT change.

#### Scenario: Searching a base with stale sources

- **GIVEN** base `docs` has 14 sources, 2 stale and 1 update available
- **WHEN** the user runs `knowledge search "pricing" --bases docs`
- **THEN** stderr shows `Warning: knowledge base 'docs': 2 of 14 sources stale, 1 with an update available; review them with 'knowledge list docs --sources'`
- **AND** the results print on stdout as before

#### Scenario: Switching bases in chat

- **WHEN** the user selects `docs` and `commercial` with `/use-knowledge`, `docs` has a failed
  ingest and `commercial` is syncing
- **THEN** one warning line is printed for each, `docs` first

#### Scenario: Healthy bases

- **WHEN** every selected base is fresh or aging and no subscription is syncing or failed
- **THEN** nothing is printed to stderr for health or sync
