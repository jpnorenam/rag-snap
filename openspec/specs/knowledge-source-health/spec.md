# knowledge-source-health Specification

## Purpose
Tell users how fresh each source in a custom knowledge base is, how healthy each base is as a
whole, and let them confirm a source is still correct so its clock restarts.

## Requirements

### Requirement: Source health states

Every completed source in a custom (non-subscribed) base SHALL have a health state: `fresh`,
`aging` or `stale`, from its age against its base's review interval, or `update available` when
its last check found its origin changed or removed. A source whose ingest failed, or whose last
check or refresh could not read its origin, SHALL be `error` until a check or refresh succeeds. A
source still being ingested SHALL have no health state.

#### Scenario: Fresh source

- **GIVEN** a base with a 30-day review interval
- **WHEN** a source last changed 10 days ago and was never verified
- **THEN** its state is `fresh`

#### Scenario: Failed ingest

- **WHEN** a source's ingest failed
- **THEN** its state is `error`, whatever its age

#### Scenario: Check could not read the origin

- **GIVEN** a source of a private repository last changed 3 days ago
- **WHEN** a check of its repository fails with HTTP 404
- **THEN** its state is `error` and it is counted as an error in its base's summary
- **AND** a later successful check returns it to a state from its age or check result

#### Scenario: Ingest in progress

- **WHEN** a source is still being ingested
- **THEN** it has no health state and is not counted in its base's summary

#### Scenario: Origin changed

- **GIVEN** a source last changed 2 days ago
- **WHEN** a check finds its origin changed
- **THEN** its state is `update available`, whatever its age

### Requirement: Age runs from the later of change and verification

A source's age SHALL be measured from the later of its last-changed time and its last-verified
time. A source with neither SHALL be measured from its ingested time.

#### Scenario: Verified after the last change

- **GIVEN** a source that last changed 40 days ago and was verified 5 days ago
- **WHEN** its health is computed with a 30-day interval
- **THEN** its age is 5 days and its state is `fresh`

#### Scenario: Changed after verification

- **GIVEN** a source verified 40 days ago whose content changed 3 days ago
- **WHEN** its health is computed with a 30-day interval
- **THEN** its age is 3 days

### Requirement: Aging is the last quarter of the interval

A source SHALL be `aging` once its age passes 75% of the review interval, and `stale` once its
age passes the whole interval. Each source SHALL report the date it becomes due (its age
reference plus the interval).

#### Scenario: Thresholds for a 30-day interval

- **GIVEN** a 30-day review interval
- **WHEN** sources are 22, 23, 30 and 31 days old
- **THEN** their states are `fresh`, `aging`, `aging` and `stale`

#### Scenario: Due date reported

- **WHEN** a source last changed on 2026-11-01 and its interval is 30 days
- **THEN** it reports it is due on 2026-12-01

### Requirement: Review interval resolution

A base's review interval SHALL be its own override when set, otherwise the
`knowledge.review.days` config value, whose package default is 30 days. The interval SHALL be a
whole number of days from 1 to 3650; other values SHALL be refused.

#### Scenario: Global default

- **WHEN** neither the base nor the user sets an interval
- **THEN** the base's interval is 30 days

#### Scenario: Base override

- **GIVEN** `knowledge.review.days` is 30 and base `pricing` overrides it with 14
- **WHEN** health is computed for `pricing`
- **THEN** its sources are judged against 14 days

#### Scenario: Clearing an override

- **WHEN** a user clears `pricing`'s override
- **THEN** its sources are judged against `knowledge.review.days` again

#### Scenario: Invalid interval

- **WHEN** a user sets an interval of 0 or a non-number
- **THEN** the request is refused with an error naming the allowed range

### Requirement: Base health summary

Every custom base SHALL report the number of its sources in each health state and its worst
state, ordered `error`, `update available`, `stale`, `aging`, `fresh`. A base with no sources
that have a health state SHALL report no worst state.

#### Scenario: Mixed base

- **WHEN** a base has 12 fresh sources, 1 aging and 1 stale
- **THEN** its summary reports 12 fresh, 1 aging, 1 stale, 0 update available, 0 error, and worst state `stale`

#### Scenario: Empty base

- **WHEN** a base has no completed or failed sources
- **THEN** its summary reports zero counts and no worst state

#### Scenario: Update available outranks stale

- **WHEN** a base has 1 stale source and 1 source with an update available
- **THEN** its worst state is `update available`

### Requirement: Subscribed bases report sync state, not content age

A base subscribed from Google Drive SHALL NOT report source health states or a health summary.
Its subscription sync state SHALL remain its only health signal.

#### Scenario: Subscribed base

- **WHEN** a client lists knowledge bases including a subscribed base
- **THEN** the subscribed base carries its subscription state and no health summary

### Requirement: Verifying a source

A user SHALL be able to verify a source, which sets its last-verified time to the current time
and leaves its verified-by value empty. Only uploaded files can be verified: a source from a web
page or a repository is confirmed by checking its origin, and a check that finds it unchanged
restarts its clock. Verifying SHALL be refused for a web page or repository source, for a source
in a read-only or legacy base, and for a source still being ingested.

#### Scenario: Verifying a stale source

- **GIVEN** a source that is `stale`
- **WHEN** the user verifies it
- **THEN** its last-verified time is now, its verified-by value is empty, and its state is
  `fresh`

#### Scenario: Read-only base

- **WHEN** a user verifies a source in a subscribed (read-only) base
- **THEN** the request is refused with an error stating the base is read-only

#### Scenario: Web page or repository source

- **WHEN** a user verifies a source ingested from a URL or a repository
- **THEN** the request is refused with an error pointing to `knowledge check`, and the source is
  unchanged

### Requirement: Health from the command line

`knowledge list` SHALL show each custom base's health summary. `knowledge list <base> --sources`
and `knowledge metadata` SHALL show each source's state and due date. `knowledge verify <base>
<source-id>...` SHALL verify one or more sources, and `knowledge review-interval <base>` SHALL
show, set (`<days>`) or clear (`--clear`) a base's override. All SHALL work in direct and daemon
mode with the same output.

#### Scenario: Verifying several sources

- **WHEN** a user runs `knowledge verify docs a.pdf b.pdf`
- **THEN** both sources are verified and the command reports each one

#### Scenario: Unknown source in a verify list

- **WHEN** one of the named sources does not exist in the base
- **THEN** the command verifies the others, reports the missing one, and exits non-zero

### Requirement: Update available until refreshed

A source SHALL stay `update available` until it is refreshed or re-ingested, or until a later
check finds it unchanged. It cannot be verified (only uploaded files can), so the state cannot
be hidden while the origin still differs from what the base serves.

#### Scenario: Verifying does not hide a change

- **GIVEN** a source that is `update available`
- **WHEN** the user verifies it
- **THEN** the request is refused and its state is still `update available`

#### Scenario: Refreshed

- **WHEN** a source that is `update available` is refreshed successfully
- **THEN** its state follows its age again and is `fresh`
