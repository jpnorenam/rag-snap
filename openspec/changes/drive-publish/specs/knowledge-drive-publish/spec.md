# Spec Delta

## Purpose

Publish a knowledge base to a Google Drive folder as an archive that subscribers can follow, in
one step and under a stable name, keeping one earlier version as a fallback and never giving
subscribers write access to Drive.

## ADDED Requirements

### Requirement: Publish consent is separate from the read-only connection

Publishing SHALL use its own Google consent with the `drive.file` scope, stored in its own token
file beside the read-only token, with the same file permissions. The read-only connection used by
import and subscriptions SHALL NOT gain write access. Connecting or disconnecting one SHALL NOT
change the other. Tokens SHALL never be printed or returned by the API.

#### Scenario: Connecting for publishing

- **GIVEN** Drive is connected read-only
- **WHEN** the user runs `knowledge publish connect` and completes consent
- **THEN** a publish token is stored, and the read-only token is unchanged

#### Scenario: Disconnecting publishing

- **WHEN** the user runs `knowledge publish disconnect`
- **THEN** the publish token is deleted and subscriptions keep syncing with the read-only token

#### Scenario: Publishing without the publish consent

- **WHEN** the user publishes before connecting for publishing
- **THEN** the command fails naming `knowledge publish connect` (or, in the UI, offers to connect), and nothing is exported or uploaded

### Requirement: Publishing uploads the base's archive under a stable name

`knowledge publish <base> --folder <url>` SHALL export the base as `knowledge export` does and
upload the archive to the Drive folder the URL names as `<base>-export.tar.gz`. The folder URL
SHALL be a Drive folder link; a file link or other URL SHALL be refused before exporting. The
upload SHALL be resumable, so a dropped connection resumes rather than restarting. The command
SHALL report the uploaded file's name, size and Drive link. The local archive SHALL be removed
afterwards.

#### Scenario: Publishing a base

- **GIVEN** the publish consent is connected and `docs` has sources
- **WHEN** the user runs `knowledge publish docs --folder https://drive.google.com/drive/folders/<id>`
- **THEN** `docs-export.tar.gz` is uploaded to that folder and a subscriber to that folder and archive name sees it as the newest archive

#### Scenario: A file link

- **WHEN** `--folder` is a Drive file link
- **THEN** the command fails saying a folder link is needed, before exporting

### Requirement: Older uploads are trimmed to one fallback

After a successful upload, this account's files named `<base>-export.tar.gz` in that folder
SHALL be trimmed to the newest two (the new one and the previous one); older ones SHALL be
deleted. Files the publish consent cannot see (uploaded by another account or by hand) SHALL NOT
be deleted. A failed upload SHALL delete nothing. The report SHALL say how many older uploads were
removed, and a failure to delete one SHALL be reported as a warning without failing the publish.

#### Scenario: Third publish

- **GIVEN** this account published `docs` twice before into the folder
- **WHEN** it publishes `docs` again
- **THEN** the folder holds this account's two newest `docs-export.tar.gz` uploads and the oldest is deleted

#### Scenario: Upload fails

- **WHEN** the upload fails partway and cannot be resumed
- **THEN** the command fails and the folder's existing uploads are unchanged

### Requirement: What can be published

Subscribed and legacy bases SHALL be refused, naming why. A base with no sources SHALL be
refused. A base whose sources warrant a health warning (stale, update available, or a failed
ingest) SHALL be published with that warning shown, since subscribers inherit its content.

#### Scenario: Subscribed base

- **WHEN** the user publishes a base subscribed from Drive
- **THEN** the command fails saying a subscribed base is published by its owner

#### Scenario: Stale sources

- **GIVEN** `docs` has 2 stale sources
- **WHEN** the user publishes it
- **THEN** it is published and the warning line for `docs` is printed before the upload
