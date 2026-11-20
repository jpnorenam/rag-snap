# Spec Delta

## MODIFIED Requirements

### Requirement: Resolve a Google Drive URL into archives

The daemon SHALL expose `POST /1.0/knowledge/gdrive/resolve` (authenticated) accepting a Drive folder or file URL in the forms the CLI accepts, returning the resource `kind` (`file` or `folder`) and the list of discovered `.tar.gz` archives with `id`, `name`, `size`, and, when Drive reports them, `modified` (the file's modified time) and `md5` (its content checksum). A single-file URL SHALL resolve to exactly one archive. Resolution failures SHALL return specific, actionable errors distinguishing not found, no access with the connected account, and not a recognised Drive URL. Folders on a Shared Drive SHALL resolve the same way as folders in My Drive.

#### Scenario: Folder with archives

- **WHEN** the UI resolves a Drive folder URL containing archives
- **THEN** the daemon returns `kind: folder` and the list of archives with names and sizes

#### Scenario: Archives report their modified time and checksum

- **WHEN** a client resolves a folder holding two archives with the same name
- **THEN** both are listed, each with its own `id`, `modified` and `md5`

#### Scenario: Single file

- **WHEN** the UI resolves a Drive single-file URL
- **THEN** the daemon returns `kind: file` and one archive, skipping the picker

#### Scenario: Unrecognised URL

- **WHEN** the UI resolves a string that is not a recognised Drive URL
- **THEN** the daemon returns a client error explaining the accepted URL forms

#### Scenario: Not connected

- **WHEN** the UI resolves a URL while no valid token is stored
- **THEN** the daemon returns an error indicating the account is not connected

## ADDED Requirements

### Requirement: The CLI imports from Drive through a running daemon

When a daemon is running, `knowledge import --url` SHALL use the daemon's Drive connection and
these endpoints, as other knowledge commands use the daemon, so the CLI and the UI share one
Drive login. When the daemon is not connected, the CLI SHALL start the daemon's consent flow,
show the consent URL, and continue once the daemon reports it is connected. Without a running
daemon, the CLI SHALL import in-process with its own Drive login.

#### Scenario: Importing from the CLI with the daemon running

- **WHEN** the daemon is running and connected to Drive, and a user runs `knowledge import --url <folder-url>`
- **THEN** the CLI lists the folder's archives through the daemon, imports the picked ones as daemon operations, and does not ask the user to sign in to Drive

#### Scenario: The daemon is not connected yet

- **WHEN** the daemon is running but not connected to Drive, and a user runs `knowledge import --url`
- **THEN** the CLI shows the daemon's consent URL and continues the import once the daemon is connected

#### Scenario: No daemon running

- **WHEN** no daemon is running and a user runs `knowledge import --url`
- **THEN** the CLI imports in-process with its own Drive login, as before
