# Spec Delta

## Purpose
ragd keeps source health current by checking custom knowledge bases and Drive subscriptions
for upstream changes on a schedule, without ever applying an update itself.

## ADDED Requirements

### Requirement: Automatic check interval

ragd SHALL read the package config key `knowledge.check.hours` (whole hours from 0 to 8760,
default 24) on every scheduling pass, so a change applies without a restart. `0` SHALL turn
automatic checks off. An invalid value SHALL fall back to 24 hours with a single warning per
value.

#### Scenario: Turning automatic checks off

- **WHEN** an administrator sets `knowledge.check.hours=0`
- **THEN** ragd starts no automatic check from its next pass on

### Requirement: Automatic checks of custom bases

ragd SHALL periodically check each writable custom knowledge base (not legacy, read-only or
subscribed) that has web page or repository sources and is due: a base is due when one of its
web pages, repository files or repository ingests was last read from its origin longer ago than
the interval, a manual check counting as a read and a failed read counting too. Automatic checks
SHALL run one base at a time as ordinary check operations described as automatic, SHALL skip a
base whose lock is held (to be retried by a later pass), and SHALL NOT check a base that has only
uploaded files.

#### Scenario: A due base is checked

- **GIVEN** the interval is 24 hours and the web pages of `docs` were last checked 30 hours ago
- **WHEN** ragd runs a pass
- **THEN** a check operation of `docs` described as automatic runs and records each source's result

#### Scenario: A manual check postpones the automatic one

- **GIVEN** the user checked `docs` 2 hours ago and the interval is 24 hours
- **WHEN** ragd runs a pass
- **THEN** `docs` is not checked

#### Scenario: A base being refreshed

- **WHEN** a pass finds `docs` due while a refresh of `docs` holds its lock
- **THEN** `docs` is skipped in that pass and checked by a later one

### Requirement: Automatic checks never apply updates

Automatic checks SHALL only compare sources with their origin and record the result. They SHALL
NOT re-ingest, add or remove sources, and SHALL NOT sync a Drive subscription.

#### Scenario: A changed page

- **WHEN** an automatic check finds that a web page changed
- **THEN** the page shows "Update available" and keeps serving its previous content until the
  user updates it

### Requirement: Automatic checks of Drive subscriptions

When Drive is connected, ragd SHALL check the Drive subscriptions whose last check is older than
the interval, or that were never checked, recording whether a newer archive is available. When
Drive is not connected it SHALL skip them.

#### Scenario: A newer archive

- **GIVEN** a newer archive of `commercial` was uploaded to its folder
- **WHEN** an automatic pass checks the subscription
- **THEN** the subscription reports an update available and is not synced
