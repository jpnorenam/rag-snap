# Spec Delta

## MODIFIED Requirements

### Requirement: Source health states

Every completed source in a custom (non-subscribed) base SHALL have a health state: `fresh`,
`aging` or `stale`, from its age against its base's review interval, or `update available` when
its last check found its origin changed or removed. A source whose ingest failed SHALL be
`error`. A source still being ingested SHALL have no health state.

#### Scenario: Fresh source

- **GIVEN** a base with a 30-day review interval
- **WHEN** a source last changed 10 days ago and was never verified
- **THEN** its state is `fresh`

#### Scenario: Failed ingest

- **WHEN** a source's ingest failed
- **THEN** its state is `error`, whatever its age

#### Scenario: Ingest in progress

- **WHEN** a source is still being ingested
- **THEN** it has no health state and is not counted in its base's summary

#### Scenario: Origin changed

- **GIVEN** a source last changed 2 days ago
- **WHEN** a check finds its origin changed
- **THEN** its state is `update available`, whatever its age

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

## ADDED Requirements

### Requirement: Update available until refreshed

A source SHALL stay `update available` until it is refreshed or re-ingested, or until a later
check finds it unchanged. Verifying it ("Looks good") SHALL NOT clear the state: the origin
still differs from what the base serves.

#### Scenario: Verifying does not hide a change

- **GIVEN** a source that is `update available`
- **WHEN** the user verifies it
- **THEN** its last-verified time is updated and its state is still `update available`

#### Scenario: Refreshed

- **WHEN** a source that is `update available` is refreshed successfully
- **THEN** its state follows its age again and is `fresh`
