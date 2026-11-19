# Spec Delta

## Purpose

Exposes Drive subscriptions over the daemon API so the browser UI and the CLI in daemon mode can
list, add, check, sync and remove subscriptions, with syncs tracked as operations.

## ADDED Requirements

### Requirement: List and inspect subscriptions

The API SHALL provide `GET /1.0/knowledge-subscriptions` and
`GET /1.0/knowledge-subscriptions/<name>` (authenticated), returning each subscription's folder
ID and URL, archive name, knowledge base name, state, synced archive modified time and export date, last sync
time, last check result and time, and last error. An unknown name SHALL return `404`.

#### Scenario: Listing subscriptions

- **WHEN** a client requests `GET /1.0/knowledge-subscriptions`
- **THEN** the response synchronously lists every subscription with its state and times

#### Scenario: Unknown subscription

- **WHEN** a client requests a subscription name that does not exist
- **THEN** the API returns `404`

### Requirement: Add a subscription

The API SHALL provide `POST /1.0/knowledge-subscriptions` accepting a Drive folder URL, an
archive name and an optional knowledge base name. It SHALL validate synchronously, then record
the subscription and start the first sync as an async operation.

#### Scenario: Adding a subscription

- **WHEN** a client posts a folder URL and an archive name that matches a file in the folder
- **THEN** the API records the subscription and returns an async operation for the first sync

#### Scenario: Name already in use

- **WHEN** the knowledge base name is already used by a base or another subscription
- **THEN** the API returns `409` with an error naming the base, and nothing is recorded

#### Scenario: Drive not connected

- **WHEN** the daemon has no valid Drive token
- **THEN** the API returns the same not-connected error as Drive resolve

#### Scenario: Archive not in the folder

- **WHEN** no file in the folder matches the archive name
- **THEN** the API returns `404` with an error naming the folder and archive

### Requirement: Check subscriptions for updates

The API SHALL provide `POST /1.0/knowledge-subscriptions/check` accepting an optional list of
names (all when empty). It SHALL synchronously check each subscription against Drive, record the
result and time, and return each result: `up_to_date`, `update_available` or `archive_missing`.

#### Scenario: Checking all subscriptions

- **WHEN** a client posts to check with no names
- **THEN** every subscription is checked and the response lists each result

#### Scenario: One subscription cannot be checked

- **WHEN** checking one subscription fails (for example, the folder is no longer shared)
- **THEN** that subscription's result carries the error and the others are still checked

### Requirement: Sync a subscription as an operation

The API SHALL provide `POST /1.0/knowledge-subscriptions/<name>/sync` with an optional `force`
flag, starting the sync as an async operation. A sync request while one is running for the same
subscription SHALL return `409`.

#### Scenario: Starting a sync

- **WHEN** a client posts to sync a subscription with an update available
- **THEN** the API returns an async operation that replaces the base and records the sync

#### Scenario: A sync is already running

- **WHEN** a client posts to sync a subscription that is syncing
- **THEN** the API returns `409` with an error saying the subscription is already syncing

### Requirement: Remove a subscription

The API SHALL provide `DELETE /1.0/knowledge-subscriptions/<name>`, deleting the subscribed base
and the subscription synchronously, and returning `409` while the subscription is syncing.

#### Scenario: Removing a subscription

- **WHEN** a client deletes a subscription that is not syncing
- **THEN** the base and the subscription are removed and the response is synchronous

#### Scenario: Removing during a sync

- **WHEN** a client deletes a subscription that is syncing
- **THEN** the API returns `409` and nothing is removed

### Requirement: Knowledge bases report their subscription

The knowledge list and detail responses SHALL include, for a subscribed base, a `subscription`
object with its state, last sync time and synced archive modified time; for other bases it SHALL
be absent. `DELETE /1.0/knowledge/<name>` on a subscribed base SHALL return `409`.

#### Scenario: A subscribed base in the list

- **WHEN** a client lists knowledge bases and `commercial` is subscribed and syncing
- **THEN** the `commercial` entry carries `subscription.state: syncing` and its last sync time

#### Scenario: Deleting a subscribed base through the knowledge endpoint

- **WHEN** a client sends `DELETE /1.0/knowledge/commercial` for a subscribed base
- **THEN** the API returns `409` with an error saying to remove the subscription instead
