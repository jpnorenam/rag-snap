# Spec Delta

## ADDED Requirements

### Requirement: Knowledge page has Custom sources and Google Drive tabs

The `/knowledge/` screen SHALL show keyboard-operable tabs **Custom sources** and **Google Drive**. Custom sources SHALL
hold the existing knowledge base list without subscribed bases; Google Drive SHALL hold subscriptions.
The selected tab SHALL round-trip through the URL, and Custom sources SHALL be the default.

#### Scenario: Opening the Knowledge page

- **WHEN** the user opens `/knowledge/`
- **THEN** the Custom sources tab is selected and lists the bases that are not subscribed

#### Scenario: Linking to the Google Drive tab

- **WHEN** the user opens `/knowledge/?tab=drive` or selects the Google Drive tab
- **THEN** the Google Drive tab is shown and the URL carries `tab=drive`

#### Scenario: Switching tabs by keyboard

- **WHEN** focus is on a tab and the user presses the left or right arrow key
- **THEN** focus and selection move to the neighbouring tab

### Requirement: Google Drive tab lists subscriptions

The Google Drive tab SHALL list subscriptions in a table with the base name, archive, folder, state,
synced archive time and last check result, implement the four standard view states, and show a
not-configured or not-connected state with the way to fix it when Drive cannot be used. Subscriptions SHALL be grouped by their Drive folder, each group headed by the folder's name
(recorded when subscribing and refreshed by each check), its number of bases and a link to the
folder.

#### Scenario: Subscriptions exist

- **WHEN** the user opens the Google Drive tab and subscriptions exist
- **THEN** each subscription is listed with its state in words and its last sync time

#### Scenario: Subscriptions from two folders

- **WHEN** the user follows archives from a general folder and a specific folder
- **THEN** the table shows one group per folder, each headed by the folder's name with a link to it

#### Scenario: No subscriptions

- **WHEN** the user opens the Google Drive tab and there are no subscriptions
- **THEN** an empty state explains subscriptions, names `knowledge subscription add`, and offers to subscribe

#### Scenario: Drive is not connected

- **WHEN** Drive credentials are configured but no account is connected
- **THEN** the Google Drive tab offers to connect Google Drive before listing subscriptions

### Requirement: Subscribe from the Google Drive tab

The Google Drive tab SHALL let the user enter a Drive folder URL, pick one or more archives from it, and
subscribe to each under its derived or an edited name. A name clash SHALL be shown on that
archive's row with the server's error, without losing the other choices.

#### Scenario: Subscribing to two archives

- **WHEN** the user picks two archives from a folder and confirms
- **THEN** two subscriptions are added and their first syncs appear as operations

#### Scenario: A picked name is taken

- **WHEN** one picked archive's name is already used by a base
- **THEN** that row shows the name-taken error and an editable name, and the other subscription proceeds

### Requirement: Check, sync and unsubscribe from the Google Drive tab

The Google Drive tab SHALL offer "Check for updates" for all subscriptions, and per subscription "Sync"
when an update is available or the last sync failed, and "Unsubscribe" through a type-to-confirm
dialog stating that the base will be deleted. Sync SHALL run as a tracked operation.

#### Scenario: An update is available

- **WHEN** a check reports an update for `commercial`
- **THEN** the row shows "Update available" in words and a Sync action

#### Scenario: Unsubscribing

- **WHEN** the user chooses Unsubscribe on `commercial` and types the name to confirm
- **THEN** the subscription and the base are removed and the row disappears

### Requirement: Syncing and failed bases are flagged where they are used

In chat, search and answer, a selected subscribed base that is syncing or whose last sync failed
SHALL show its state on its chip in words, and a banner SHALL say that answers still use the
previous version and when it was synced. The warning SHALL not use colour alone.

#### Scenario: Chatting while a base syncs

- **WHEN** `commercial` is active in chat and its subscription is syncing
- **THEN** its chip shows "syncing" and a banner says answers use the version synced on its last sync date until the update finishes

#### Scenario: Searching a base whose sync failed

- **WHEN** the user searches with `commercial` selected and its last sync failed
- **THEN** its chip shows "sync failed" and a banner says results come from the version synced on its last sync date, with a link to the Google Drive tab

### Requirement: Subscribed bases are marked read-only in the UI

A subscribed base's detail SHALL show it as read-only with a link to its subscription on the
Google Drive tab, offer no ingest, forget, label or delete actions, and keep search and export.

#### Scenario: Opening a subscribed base

- **WHEN** the user opens the detail of a subscribed base
- **THEN** it shows the read-only state and a link to its subscription, and no write actions

### Requirement: Sources are picked in labelled, collapsible rows

In chat and search, the sources to draw on SHALL be picked in labelled rows: **Custom sources**
(bases built here), **Google Drive** (subscribed bases, shown only when there are any) and
**kapa.ai**. A bar above the rows SHALL show the knowledge store's status in words and a one-line
summary of the selection, and SHALL collapse and expand the rows; the browser SHALL remember the
choice. The answer wizard SHALL use the same rows without collapsing.

#### Scenario: Collapsing the picker

- **WHEN** the user has chosen sources in chat and collapses the picker
- **THEN** the rows are hidden, the summary counts the selected sources in each pool (custom, Google Drive, kapa.ai), and the picker stays collapsed on the next visit
