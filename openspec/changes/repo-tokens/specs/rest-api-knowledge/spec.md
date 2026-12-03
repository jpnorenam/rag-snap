# Spec Delta

## MODIFIED Requirements

### Requirement: Ingest sources as an operation

The API SHALL provide `POST /1.0/knowledge/<name>/sources` to ingest content into a base. The
request SHALL accept a file upload or a URL to crawl, and a batch mode covering multiple
sources. The batch mode SHALL accept `url`, `github`, and `gitea` source entries; `github` and
`gitea` entries SHALL be fetched server-side, and each MAY name a `token_label`. An entry with a
label SHALL be read with that token from the daemon's token store, within the token's binding; an
entry without one SHALL be read with the daemon's default token for its forge (see
`repository-tokens`), or without a token when no default applies. Ingestion SHALL run as an
asynchronous operation that downloads, extracts text via Tika, chunks, embeds, and indexes the
content, updating the source's status as it progresses.

The request SHALL accept a `force` flag. When a source with the same identifier already exists
in the target base and is completed and `force` is not set, ingestion SHALL skip that source
without re-indexing. When `force` is set, ingestion SHALL first remove the existing source's
chunks and then re-index, so that a forced re-ingest **replaces** the source rather than
appending duplicate chunks. Sources in other bases SHALL NOT affect these checks. The daemon and
CLI ingest paths SHALL share one implementation so their re-ingest semantics do not diverge.

Ingesting into a read-only base SHALL be refused with a conflict error stating the base is
read-only, before any operation starts.

The operation's metadata SHALL convey ingestion progress, and the operation SHALL be cancellable.

#### Scenario: Ingesting a single document

- **WHEN** a client posts a document to `POST /1.0/knowledge/<name>/sources`
- **THEN** the API returns an asynchronous operation
- **AND** the operation extracts, chunks, embeds, and indexes the document
- **AND** the source's metadata status reflects processing then completion

#### Scenario: Ingesting from a URL

- **WHEN** a client posts a URL to ingest
- **THEN** the operation crawls the URL and ingests the retrieved content

#### Scenario: Batch ingestion

- **WHEN** a client posts a batch describing multiple `url`, `github`, or `gitea` sources
- **THEN** a single operation ingests each source and reports overall progress

#### Scenario: Batch entry requires a missing token

- **WHEN** a batch contains a `github` or `gitea` entry whose `token_label` is not in the daemon's
  store, or whose repository is outside the token's binding
- **THEN** that entry fails with an error naming the label and the reason, before any request to
  the forge
- **AND** the remaining entries in the batch still proceed

#### Scenario: Private repository without a token

- **WHEN** a `github` or `gitea` entry without a label is refused by the forge (401, 403 or 404)
  and no default token applied
- **THEN** that entry fails with an error naming the default variable or setting and suggesting a
  labeled token

#### Scenario: Re-ingesting an existing source without force

- **WHEN** a client ingests a source whose identifier already exists in the base and is completed, without `force`
- **THEN** the source is skipped and no duplicate chunks are added

#### Scenario: Same identifier in another base

- **WHEN** a client ingests a source whose identifier exists only in a different base
- **THEN** the source is ingested into the target base

#### Scenario: Re-ingesting an existing source with force

- **WHEN** a client ingests an existing source identifier with `force` set
- **THEN** the source's prior chunks are removed before re-indexing
- **AND** the base contains only the chunks from the new ingestion, with no orphaned duplicates

#### Scenario: Ingesting into a read-only base

- **WHEN** a client posts a source to a read-only base
- **THEN** the API returns a conflict error stating the base is read-only and no operation starts

#### Scenario: Cancelling an ingest

- **WHEN** a client cancels a running ingest operation
- **THEN** ingestion stops cooperatively and the operation reports cancellation

## ADDED Requirements

### Requirement: Repository token endpoints

The API SHALL provide `GET /1.0/repo-tokens` listing the daemon's tokens (label, forge, host,
owner, last four characters, added time), `PUT /1.0/repo-tokens/<label>` adding or replacing a
token from a JSON body (`forge`, `host`, `owner`, `token`), and `DELETE /1.0/repo-tokens/<label>`
removing one. No response SHALL contain a token.

#### Scenario: Writes from the loopback listener

- **WHEN** a client on the loopback listener puts or deletes a token
- **THEN** the request is refused with 403 and the store is unchanged

#### Scenario: Invalid input

- **WHEN** a client puts a token with an invalid label, forge or host, or deletes an unknown label
- **THEN** the request is refused with 400 (invalid input) or 404 (unknown label)

#### Scenario: Listing without values

- **WHEN** a client lists repository tokens
- **THEN** each entry carries its label, forge, host, owner, last four characters and added time,
  and no token

#### Scenario: Adding over the socket

- **WHEN** a client on the unix socket puts a token under `canonical`
- **THEN** it is stored and later ingests and refreshes can use it

### Requirement: A repository ingest's token label

Repository ingest views SHALL carry the ingest's `token_label` (empty for the default token). The
API SHALL provide `PATCH /1.0/knowledge/<name>/groups/<id>` accepting `token_label` (a label, or
empty to clear) that sets the label without re-ingesting. A label that is not in the daemon's
store SHALL be refused with 400; a read-only or legacy base with 409; an unknown group with 404.

#### Scenario: Assigning a label

- **WHEN** a client patches a repository ingest with `token_label: "canonical"`
- **THEN** the ingest's view shows the label and its next check uses that token
