# knowledge-source-refresh Specification

## Purpose
Keep sources that came from a web page or a repository in step with their origin: check whether
the origin changed, and refresh only what changed, without losing content when a refresh fails.

## Requirements

### Requirement: Refreshable sources

A source ingested from a URL, and the files of a repository ingest, SHALL be refreshable. An
uploaded file SHALL NOT be: it has no origin to read again. Checking or refreshing a read-only
(subscribed) or legacy base SHALL be refused.

#### Scenario: Uploaded file

- **WHEN** a user checks or refreshes a base that holds an uploaded file and a URL source
- **THEN** the URL source is checked or refreshed and the uploaded file is reported as skipped

#### Scenario: Subscribed base

- **WHEN** a user refreshes a base subscribed from Google Drive
- **THEN** the request is refused with an error stating the base is read-only

### Requirement: Checking a repository ingest

Checking a repository ingest SHALL list the repository again with the ingest's branch, path
filter and extensions, and compare each file's blob hash with its source's recorded version.
Each source SHALL get `up to date`, `update available` or `removed upstream`, and the ingest
SHALL record how many matching files are not yet ingested.

#### Scenario: Changed, removed and new files

- **GIVEN** a repository ingest of `docs/` with files `a.md`, `b.md` and `c.md`
- **WHEN** upstream `a.md` changed, `b.md` was deleted and `d.md` was added, and the ingest is checked
- **THEN** `a.md` is `update available`, `b.md` is `removed upstream`, `c.md` is `up to date`
- **AND** the ingest records 1 file added upstream

### Requirement: Checking a URL source

Checking a URL source SHALL fetch the page, extract its main content as ingest does, and compare
the content's checksum with the source's recorded checksum: equal is `up to date`, different is
`update available`.

#### Scenario: Page changed

- **WHEN** a page's main text changed since it was ingested and its source is checked
- **THEN** the source is `update available`

### Requirement: A check changes no content

A check SHALL NOT re-embed, replace or remove any content. It SHALL record, per source and per
repository ingest, the result and the time of the check. A source or ingest that cannot be
checked SHALL record the error and keep its previous result, and the others SHALL still be
checked.

#### Scenario: Unreachable page

- **WHEN** one URL source's page returns HTTP 404 during a base check
- **THEN** that source records the error and keeps its previous result, and the base's other sources are checked

### Requirement: An unchanged check verifies the source

A check or refresh that finds a source unchanged SHALL set its last-verified time to the time of
the check, leaving its verified-by value empty, so its review clock restarts.

#### Scenario: Unchanged URL source

- **GIVEN** a stale URL source whose page has not changed
- **WHEN** it is checked
- **THEN** it is `up to date`, its last-verified time is the check time, and its health is `fresh`

### Requirement: Refresh re-ingests only what changed

Refreshing SHALL compare each source with its origin as a check does. An unchanged source SHALL
NOT be re-embedded. A changed source SHALL be re-ingested, keeping its source ID, label, first
ingest time, verification and description.

#### Scenario: Unchanged source is not re-embedded

- **WHEN** a URL source whose page did not change is refreshed
- **THEN** its chunks are untouched and only its check and verification times change

#### Scenario: Changed source

- **WHEN** a repository file changed upstream and its ingest is refreshed
- **THEN** its chunks hold the new content and its last-changed time is the refresh time

### Requirement: Refresh mirrors a repository selection

Refreshing a repository ingest SHALL ingest files that now match its selection and are not yet
ingested, and SHALL forget the sources of files that were deleted upstream or no longer match.

#### Scenario: Added and removed files

- **GIVEN** a file added upstream and a file deleted upstream in an ingest's selection
- **WHEN** the ingest is refreshed
- **THEN** the added file becomes a source of the base and the deleted file's source and chunks are removed

### Requirement: A failed refresh keeps the old content

When fetching, extracting or indexing a changed source fails, the source SHALL keep serving its
previous content and SHALL record the error. New chunks SHALL replace the old ones only once all
of them are written.

#### Scenario: Indexing fails part-way

- **WHEN** indexing a changed source's new chunks fails after some were written
- **THEN** the written new chunks are removed, the old chunks remain searchable, and the source records the error

### Requirement: Refresh scope and summary

A check or refresh SHALL cover one URL source, one repository ingest, or every refreshable source
of one base. It SHALL report how many sources were updated, added, removed, unchanged, skipped
and failed, with each failure's source and error.

#### Scenario: Refreshing a base

- **WHEN** a user refreshes a base with two URL sources, one repository ingest and one uploaded file
- **THEN** both URL sources and every file of the ingest are refreshed, the upload is skipped, and the summary counts each outcome

### Requirement: One check or refresh per base at a time

A check or refresh of a base SHALL be refused while another check or refresh of the same base is
running, with an error saying one is already running.

#### Scenario: Second refresh

- **WHEN** a user starts a refresh of a base while a check of it is running
- **THEN** the refresh is refused and the running check is unaffected

### Requirement: Check and refresh from the command line

`knowledge check <base>` and `knowledge refresh <base>`, each with an optional `--source <id>` or
`--group <id>`, SHALL work in direct and daemon mode with the same output. `knowledge list <base>
--groups` SHALL list repository ingests with their IDs; source listings SHALL show the last check.

#### Scenario: Finding a repository ingest's ID

- **WHEN** a user runs `knowledge list docs --groups`
- **THEN** each repository ingest of `docs` is listed with its ID, repository, branch, files and last check

#### Scenario: Checking one source

- **WHEN** a user runs `knowledge check docs --source pricing-page`
- **THEN** only that source is checked and its result is printed

#### Scenario: Refreshing a non-refreshable source

- **WHEN** a user runs `knowledge refresh docs --source sku-book` for an uploaded file
- **THEN** the command fails saying uploaded files cannot be refreshed and suggests re-ingesting or verifying it
