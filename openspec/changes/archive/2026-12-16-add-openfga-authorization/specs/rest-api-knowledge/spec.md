## MODIFIED Requirements

### Requirement: List and create knowledge bases

The API SHALL provide `GET /1.0/knowledge` to list knowledge bases and `POST /1.0/knowledge` to create one. Listing and creation SHALL be synchronous. The list response for each base SHALL include a `source_count` (the number of ingested sources) alongside the index-level statistics, computed server-side in a single aggregation, so that clients do not need a per-base fan-out.

When authorization is enabled:
- **Listing.** Non-admin principals SHALL be shown only the bases they can view. Each base SHALL include its `team` (or `null`) and the caller's `access`.
- **Team field.** Creation SHALL accept a `team` field. It SHALL be required for non-admin principals, and optional for administrators and local principals. A base created without a team is visible only to administrators.
- **Creation order.** The daemon SHALL:
  1. refuse with `409` when tuples already exist for the name;
  2. create the index, refusing a duplicate with `409`;
  3. record the team. If recording the team fails, the daemon SHALL delete the newly created index and answer `503`.

When authorization is disabled, a request carrying `team` SHALL be rejected with `400`.

#### Scenario: Listing knowledge bases

- **WHEN** a client requests `GET /1.0/knowledge`
- **THEN** the response synchronously lists the existing knowledge bases visible to the caller
- **AND** each listed base includes its `source_count`

#### Scenario: Creating a knowledge base

- **WHEN** a client sends `POST /1.0/knowledge` with a base name
- **THEN** the base is created and the response is synchronous

#### Scenario: Creating a duplicate knowledge base

- **WHEN** a client creates a base whose name already exists
- **THEN** the API returns a conflict error

#### Scenario: Maintainer creates a base for their team

- **WHEN** a maintainer of `docs` creates `ubuntu-docs` with `team: "docs"`
- **THEN** the base is created and owned by `docs`

#### Scenario: Non-admin must name a team

- **WHEN** a non-admin principal creates a base without `team`
- **THEN** the API answers `400`

#### Scenario: Team recording failure rolls back the index

- **WHEN** the index is created but writing the team tuple fails
- **THEN** the index is deleted and the API answers `503`

#### Scenario: Leftover grants block reuse of a name

- **WHEN** tuples remain for a deleted base's name and a maintainer creates a base with that name
- **THEN** the API answers `409` stating an administrator must delete the leftovers

### Requirement: Inspect and delete a knowledge base

The API SHALL provide `GET /1.0/knowledge/<name>` to return a base's detail and `DELETE /1.0/knowledge/<name>` to delete a base and its source metadata. Both SHALL be synchronous. Deletion SHALL NOT require an interactive confirmation at the API layer (the confirmation is a CLI-client concern).

When authorization is enabled, deletion SHALL also remove every authorization tuple on the base. An administrator's `DELETE` SHALL succeed when only leftover tuples remain for the name and no index exists, removing those tuples.

#### Scenario: Inspecting a knowledge base

- **WHEN** a client requests `GET /1.0/knowledge/<name>` for an existing base
- **THEN** the response returns its detail synchronously

#### Scenario: Deleting a knowledge base

- **WHEN** a client sends `DELETE /1.0/knowledge/<name>` for an existing base
- **THEN** the base and its source metadata are removed and the response is synchronous

#### Scenario: Operating on a missing knowledge base

- **WHEN** a client targets a base name that does not exist
- **THEN** the API returns a `404` error

#### Scenario: Deleting removes grants

- **WHEN** a manager deletes `ubuntu-docs`, which had direct `editor` and `viewer` grants
- **THEN** no tuples remain for `knowledge_base:ubuntu-docs`

#### Scenario: Admin cleans up leftover tuples

- **WHEN** an administrator deletes a name for which tuples remain but no index exists
- **THEN** the tuples are removed and the API answers success

### Requirement: Export and import as operations

The API SHALL provide endpoints to export a knowledge base and to import one. Both SHALL run as asynchronous operations because they move bulk data.

**Export:**
- An export SHALL produce a portable compressed archive.
- The archive SHALL be retrievable by an HTTP client (for example a browser) through an authenticated download keyed to the completed operation, so the client needs no access to the daemon's filesystem.

**Import:**
- Import SHALL accept a previously exported archive as an uploaded file (`multipart/form-data`), in addition to the existing daemon-local directory form.
- An uploaded archive SHALL be staged and unpacked server-side before import.
- When authorization is enabled, import SHALL follow the same `team` rules as knowledge-base creation, and the target name SHALL be reserved before the operation starts (so a `name` SHALL be required whenever a team is involved). A reservation whose import fails SHALL be released. Replacing an existing base (`force`) SHALL require `manager` on it and SHALL keep its team; naming a different team SHALL be refused with `409`.

The interactive Google Drive authentication flow is a CLI-client concern and is NOT part of this API capability.

#### Scenario: Exporting a knowledge base

- **WHEN** a client requests an export of a base
- **THEN** the API returns an asynchronous operation that produces a portable compressed archive

#### Scenario: Downloading an exported archive

- **WHEN** a client requests the archive of a completed export operation
- **THEN** the API streams the archive as a file download without requiring filesystem access

#### Scenario: Importing an uploaded archive

- **WHEN** a client uploads a previously exported archive to the import endpoint
- **THEN** the API returns an asynchronous operation that stages, unpacks, and restores the base without re-embedding

#### Scenario: Import requires team maintainership

- **WHEN** a non-admin principal imports an archive with `team: "docs"` without being a maintainer of `docs`
- **THEN** the API answers `403` and no operation is created
