# Spec Delta

## ADDED Requirements

### Requirement: Check and refresh as operations

The API SHALL provide `POST /1.0/knowledge/<name>/check` and `POST /1.0/knowledge/<name>/refresh`,
each taking an optional `source` or `group` (not both) and returning an operation. They SHALL
return 404 for an unknown base, source or group, 400 for an uploaded source or for both fields,
and 409 for a read-only or legacy base or while a check or refresh of the base runs.

#### Scenario: Refreshing a base

- **WHEN** a client posts `{}` to `/1.0/knowledge/docs/refresh`
- **THEN** the response is 202 with an operation that refreshes every refreshable source of `docs`

#### Scenario: Refreshing an uploaded file

- **WHEN** a client posts `{"source": "sku-book"}` to the refresh endpoint and `sku-book` was uploaded
- **THEN** the API returns 400 saying uploaded files cannot be refreshed

### Requirement: Check and refresh results

A finished check or refresh operation's metadata SHALL report the counts `updated`, `added`,
`removed`, `unchanged`, `skipped` and `failed` (a check reports `update_available`,
`removed_upstream`, `added_upstream`, `up_to_date`, `skipped` and `failed`), and a `failures`
list of each failed source or repository ingest with its error.

#### Scenario: One failure

- **WHEN** a base refresh updates 2 sources and fails to fetch 1
- **THEN** the operation succeeds with `updated` 2, `failed` 1 and a `failures` entry naming the source and its error

### Requirement: Check fields on sources and repository ingests

Source responses SHALL include `check` (`result`, `checked_at`, and `error` when the last check
failed) once a refreshable source has been checked or refreshed. `GET /1.0/knowledge/<name>/groups`
SHALL list the base's repository ingests with their repository, branch, path filter, extensions,
file count and last check (`checked_at`, `added_upstream`, `error`).

#### Scenario: Source after a check

- **WHEN** a client lists sources after a check found `pricing-page` changed
- **THEN** its `check.result` is `update_available` and its `health.state` is `update_available`

#### Scenario: Listing repository ingests

- **WHEN** a client requests `GET /1.0/knowledge/docs/groups`
- **THEN** each repository ingest of `docs` is listed with its selection, file count and last check

### Requirement: Update available in health counts

`source_health.counts` SHALL include `update_available`, and `worst` and a source's
`health.state` SHALL use `update_available` for that state.

#### Scenario: Counts after a check

- **WHEN** a check finds 2 sources of a base changed
- **THEN** the base's `source_health.counts.update_available` is 2
