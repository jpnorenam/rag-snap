# Spec Delta

## Purpose

Lets a user keep a knowledge base in step with an archive a team publishes in a shared Google
Drive folder: subscribe to it, see when a newer archive is available, take it without
interrupting search or chat, and remove it again.

## ADDED Requirements

### Requirement: Subscribe a knowledge base to a Drive archive

A user SHALL be able to subscribe to an archive in a Drive folder they can read, under a local
knowledge base name that defaults to the name derived from the archive file name. Subscribing
SHALL record the subscription and run a first sync that creates the base.

#### Scenario: Subscribing to an archive in a folder

- **WHEN** a user subscribes to `commercial-export.tar.gz` in a Drive folder without giving a name
- **THEN** a subscription for that folder and archive name is recorded under the name `commercial`
- **AND** a first sync creates the knowledge base `commercial` from the archive

#### Scenario: Subscribing under another local name

- **WHEN** a user subscribes to an archive and gives the local name `team-commercial`
- **THEN** the subscription and the knowledge base use the name `team-commercial`

#### Scenario: The folder is on a Shared Drive

- **WHEN** a user subscribes to an archive in a folder on a Shared Drive they can read
- **THEN** the archive is found and the subscription is recorded as for a folder in My Drive

#### Scenario: Archive not found in the folder

- **WHEN** a user subscribes to an archive name that no archive in the folder matches
- **THEN** the subscription is refused with an error naming the folder and the archive name
- **AND** nothing is recorded

### Requirement: Subscriptions match by folder and archive name

A subscription SHALL identify its archive by Drive folder and archive file name, not by Drive
file ID, so that replacing the file in the folder keeps the subscription. When several files in
the folder have the subscribed name, the one uploaded most recently (as a new file or as a new
version of a file) SHALL be used.

#### Scenario: The team replaces the archive

- **WHEN** the team deletes `commercial-export.tar.gz` and uploads a new file with the same name
- **THEN** the next check finds the new file as the subscription's archive

#### Scenario: Several archives with the same name

- **WHEN** a folder holds two files named `commercial-export.tar.gz`
- **THEN** the subscription uses the one uploaded most recently

#### Scenario: An older export is uploaded after a newer one

- **WHEN** a folder holds `commercial-export.tar.gz` exported today, and the team then uploads an
  archive with the same name exported last week
- **THEN** the subscription uses last week's archive, because it was uploaded last

### Requirement: Check a subscription for an update

A user SHALL be able to check one subscription or all of them. A check SHALL compare the content
of the newest matching archive with the content last synced and report the subscription as up to
date, update available, or archive missing, without changing the knowledge base.

#### Scenario: A newer archive is available

- **WHEN** the newest matching archive differs from the one last synced, and the user checks
- **THEN** the subscription is reported as update available, with the archive's modified time
- **AND** the knowledge base is unchanged

#### Scenario: Nothing has changed

- **WHEN** the newest matching archive is the one last synced, and the user checks
- **THEN** the subscription is reported as up to date

#### Scenario: The same archive is uploaded again

- **WHEN** the team re-uploads an archive identical to the one last synced, and the user checks
- **THEN** the subscription is reported as up to date

#### Scenario: The archive was removed from the folder

- **WHEN** no file in the folder matches the subscription's archive name, and the user checks
- **THEN** the subscription is reported as archive missing
- **AND** the knowledge base keeps serving its current content

### Requirement: Sync replaces the base without interrupting it

Syncing SHALL download the newest matching archive, apply the same validation as an import, and
replace the knowledge base through a generation rebuild. Until the swap, search, chat and answer
SHALL use the previous content; a failed sync SHALL leave the previous content in place.

#### Scenario: Successful sync

- **WHEN** a user syncs a subscription with an update available
- **THEN** the base's content is replaced by the archive's content in one step
- **AND** the subscription records the synced archive and the sync time

#### Scenario: Searching during a sync

- **WHEN** a search runs against a subscribed base while it is syncing
- **THEN** the search returns results from the previous content, never an error or a mix of both

#### Scenario: Sync fails

- **WHEN** a sync fails (download error, incompatible archive, or rebuild error)
- **THEN** the base keeps its previous content
- **AND** the subscription records the error and keeps the previously synced archive and time

#### Scenario: Syncing a subscription that is up to date

- **WHEN** a user syncs a subscription whose newest archive is already synced, without forcing
- **THEN** nothing is downloaded and the subscription is reported as up to date

### Requirement: One sync at a time per subscription

A subscription SHALL have at most one sync running. A second sync request for the same
subscription while one runs SHALL be refused with an error saying a sync is in progress.

#### Scenario: Two syncs of one subscription

- **WHEN** a sync of `commercial` is running and another sync of `commercial` is requested
- **THEN** the second request is refused with an error saying `commercial` is already syncing

#### Scenario: A second sync while the first is downloading

- **WHEN** a sync of `commercial` is still downloading its archive and another sync of `commercial` is requested
- **THEN** the second request is refused in the same way

### Requirement: Subscription state is reported

Each subscription SHALL report its folder, archive name, knowledge base name, state (`synced`,
`syncing`, `failed`), the synced archive's modified time and export date, the last sync time, the
last check result and time, and the last error when the state is `failed`.

#### Scenario: Listing subscriptions

- **WHEN** a user lists subscriptions
- **THEN** each subscription is shown with its folder, archive, base, state and last sync time

#### Scenario: A failed sync is visible

- **WHEN** the last sync of a subscription failed
- **THEN** the subscription's state is `failed` and its error is reported

### Requirement: Subscribed bases are read-only

A subscribed knowledge base SHALL be read-only from its first sync and stay read-only after
every sync. `knowledge delete` SHALL be refused for it with an error pointing to unsubscribe.

#### Scenario: Ingesting into a subscribed base

- **WHEN** a user ingests a file into a subscribed base
- **THEN** the ingest is refused with the read-only error

#### Scenario: Deleting a subscribed base

- **WHEN** a user runs `knowledge delete` on a subscribed base
- **THEN** the delete is refused with an error saying to unsubscribe instead

### Requirement: Name clashes are refused

Subscribing under a name that an existing knowledge base or another subscription already uses
SHALL be refused with an error naming the base and telling the user to choose another name or
remove the existing base.

#### Scenario: A local base has the name

- **WHEN** a local base `commercial` exists and a user subscribes to `commercial-export.tar.gz` without a name
- **THEN** the subscription is refused with an error naming `commercial`
- **AND** the local base is unchanged

#### Scenario: Creating a local base with a subscribed name

- **WHEN** a user creates or imports a local base named like an existing subscription
- **THEN** the operation is refused with the existing name-taken error

### Requirement: Unsubscribe deletes the base

Unsubscribing SHALL delete the subscribed knowledge base and the subscription. It SHALL be
refused while a sync of that subscription is running.

#### Scenario: Unsubscribing

- **WHEN** a user unsubscribes from `commercial`
- **THEN** the knowledge base `commercial` and its subscription are removed

#### Scenario: Unsubscribing during a sync

- **WHEN** a user unsubscribes from a subscription that is syncing
- **THEN** the request is refused with an error saying the sync is in progress
- **AND** the knowledge base and the subscription are unchanged

### Requirement: Subscription commands in the CLI

The CLI SHALL provide `knowledge subscription list`, `add <folder-url> <archive-name> [--name]`,
`check [name]`, `sync <name> [--force]` and `remove <name>`, working both directly against
OpenSearch and through a running daemon, with the same results.

#### Scenario: Checking all subscriptions from the CLI

- **WHEN** a user runs `knowledge subscription check` with no name
- **THEN** every subscription is checked and listed with its result

#### Scenario: Removing asks for confirmation

- **WHEN** a user runs `knowledge subscription remove commercial`
- **THEN** the CLI states that the knowledge base will be deleted and asks for confirmation before removing it
