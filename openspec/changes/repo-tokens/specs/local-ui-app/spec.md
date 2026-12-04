# Spec Delta

## MODIFIED Requirements

### Requirement: Batch ingest from the UI

The UI SHALL let the user batch-ingest by uploading the YAML manifest the CLI accepts, parse it
client-side, and preview the entries (with a type indicator per entry, and the token label of a
repository entry that names one) before starting. Each entry SHALL join a tracked operation. A
repository entry whose token cannot be used SHALL fail with the daemon's error, which names the
label, or that it was read without a token, and what to do.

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

The base detail SHALL list each repository ingest as an item among the base's sources, before the
web pages and uploaded files, showing its repository, branch, path filter, extensions, file count, last
check, files added upstream, and the most urgent state among its files with how many are in it,
each with "Check" and, for a writable base, "Update" (tooltips "Check for updates" and "Check and
apply updates") and "Forget", which after a confirmation removes the repository ingest and every
file ingested from it. The item SHALL open to list
the ingest's files, each named by its path in the repository; items start closed, and while the
health filter has a state chosen the repositories with matching files start open and the others
are not listed. A failed check's message SHALL be shown in full under its repository. Each item
SHALL have a "Token" action, highlighted in the information colour when a token is sent for the repository, whose tooltip
names the token in use ("Token: canonical (GitHub default)", "Token: ops") or says why none is
sent; for a writable base it SHALL change the ingest's choice (the forge's default, a stored
label, or no token) and can make the chosen label its forge's default.

#### Scenario: New files upstream

- **WHEN** a check found 3 files added to a repository ingest's selection
- **THEN** its item says "3 new files upstream" and offers "Update"

#### Scenario: Token in use

- **WHEN** a repository ingest has no token chosen and the GitHub default `canonical` applies to it
- **THEN** its Token action is highlighted and its tooltip says "Token: canonical (GitHub default)"

#### Scenario: Files under their repository

- **GIVEN** a base with the repository `canonical/maas-bot` holding `docs/RUNBOOK.md`
- **WHEN** the user opens the repository's item
- **THEN** `docs/RUNBOOK.md` is listed under it, not among the base's other sources

#### Scenario: Filtering opens matching repositories

- **GIVEN** a base where one repository has a file in error
- **WHEN** the user chooses Error in the health filter
- **THEN** only that repository is listed, open, showing only its file in error

#### Scenario: Changing an ingest's token

- **WHEN** the user picks the label `canonical` for a repository ingest
- **THEN** its Token tooltip says "Token: canonical" and the next check uses that token

## ADDED Requirements

### Requirement: Choosing a token when ingesting a repository

The repository ingest form SHALL offer a token choice listing the forge's default token (the
starting choice, naming the default or saying none is set), "No token", and each label the daemon
holds, with its forge, host and owner, and only labels whose forge matches the selected source
type. The form SHALL NOT accept a token value. When the daemon holds no tokens, the choice SHALL
say how to add one from the CLI (`rag-cli.rag k token add`).

#### Scenario: Picking a label

- **WHEN** the user ingests a GitHub repository with the label `canonical` selected
- **THEN** the ingest uses the `canonical` token and its repository ingest shows that label

#### Scenario: No tokens stored

- **WHEN** the daemon holds no tokens
- **THEN** the choice offers only the default (none set) and "No token", and names the CLI command
  that adds one
