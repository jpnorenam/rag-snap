# Spec Delta

## MODIFIED Requirements

### Requirement: Batch ingest from the UI

The UI SHALL let the user batch-ingest by uploading the YAML manifest the CLI accepts, parse it
client-side, and preview the entries (with a type indicator per entry, and the token label of a
repository entry that names one) before starting. Each entry SHALL join a tracked operation. A
repository entry whose token cannot be used SHALL fail with the daemon's error, which names the
label or default token and what to do.

#### Scenario: Previewing a manifest

- **WHEN** the user uploads a valid manifest
- **THEN** its entries are previewed with type indicators before the batch starts

#### Scenario: Running a batch

- **WHEN** the user starts the batch
- **THEN** the entries are ingested as tracked operations with progress

#### Scenario: Missing token for a repo entry

- **WHEN** a github or gitea entry names a token label the daemon does not hold
- **THEN** that entry fails with an error naming the label and the rest proceed

### Requirement: Repository ingests in the base detail

The base detail SHALL list the base's repository ingests (repository, branch, path filter,
extensions, file count, token, last check and files added upstream), each with "Check for updates"
and "Refresh" for a writable base. The token column SHALL show the ingest's label, or "Default"
when it has none, and a writable base SHALL offer an action to change it to another stored label
or back to the default.

#### Scenario: New files upstream

- **WHEN** a check found 3 files added to a repository ingest's selection
- **THEN** its row says "3 new files upstream" and offers "Refresh"

#### Scenario: Changing an ingest's token

- **WHEN** the user picks the label `canonical` for a repository ingest
- **THEN** the row shows `canonical` and the next check uses that token

## ADDED Requirements

### Requirement: Choosing a token when ingesting a repository

The repository ingest form SHALL offer a token choice listing "Default" and each label the daemon
holds, with its forge, host and owner, and only labels whose forge matches the selected source
type. The form SHALL NOT accept a token value. When the daemon holds no tokens, the choice SHALL
say how to add one from the CLI (`rag-cli.rag k token add`).

#### Scenario: Picking a label

- **WHEN** the user ingests a GitHub repository with the label `canonical` selected
- **THEN** the ingest uses the `canonical` token and its repository ingest shows that label

#### Scenario: No tokens stored

- **WHEN** the daemon holds no tokens
- **THEN** the choice offers only "Default" and names the CLI command that adds one
