# Spec Delta

## Purpose

Repository credentials kept by rag-cli under labels, each bound to the forge, host and owner it may
be sent to, so one base can mix repositories that need different tokens without exposing any token
to a server it was not meant for.

## ADDED Requirements

### Requirement: Labeled repository tokens

A user SHALL be able to store a repository token under a label, bound to a forge (GitHub or Gitea),
a host and optionally an owner. For GitHub the host SHALL be `github.com`; for Gitea it SHALL be the
server's host, including a port when it has one. A label SHALL be 1 to 40 characters of lowercase
letters, digits and hyphens, starting with a letter or digit. Adding a label that exists SHALL
replace its token and binding. A user SHALL be able to list and remove tokens; a listing SHALL NOT
show any token.

#### Scenario: Adding a token

- **WHEN** a user runs `knowledge token add canonical --github --owner canonical` and enters a token
  at the prompt
- **THEN** the token is stored under `canonical`, bound to GitHub, `github.com` and owner `canonical`
- **AND** the token is not echoed or printed

#### Scenario: Listing tokens

- **WHEN** a user runs `knowledge token list`
- **THEN** each token is listed with its label, forge, host, owner, last four characters and added
  time, and no token value appears in the output

#### Scenario: Invalid label

- **WHEN** a user adds a token labelled `Canonical Token`
- **THEN** the command is refused and nothing is stored

### Requirement: Token storage

Tokens SHALL be stored only in files readable by their owner alone: the daemon's store owned by
root with mode 600, the direct-mode store a per-user file refused unless it is a regular file owned
by the current user with no group or other access. Writes SHALL be atomic. The token commands SHALL
use the daemon's store when the daemon is running, and the per-user store otherwise or with
`--local`.

#### Scenario: Store with loose permissions

- **GIVEN** a per-user token store readable by its group
- **WHEN** a direct-mode command needs a labeled token
- **THEN** it fails with an error naming the file and the `chmod 600` that fixes it, and no token is
  used

#### Scenario: Batch ingest uses the local store

- **WHEN** a user runs `knowledge ingest --batch` with a job naming a token label
- **THEN** the label is resolved from the per-user store, even while the daemon is running

### Requirement: Tokens are added only through the CLI

The API SHALL accept adding and removing tokens only from clients on the unix socket. The loopback
listener, which the browser UI uses, SHALL refuse those requests with 403. Listing tokens SHALL be
allowed on both listeners. No API response SHALL contain a token.

#### Scenario: Adding a token from the loopback listener

- **WHEN** a client on the loopback listener posts a new token
- **THEN** the request is refused with 403 and nothing is stored

### Requirement: Choosing a token per repository ingest

A repository ingest SHALL accept an optional token label. The label SHALL be saved on the
repository ingest record; the token SHALL NOT be. Checks and refreshes of that ingest SHALL use its
saved label. The label `none` SHALL be reserved: it records that the repository is read without a
token, and SHALL NOT be stored as a token's label. A user SHALL be able to set the label of an
existing repository ingest, set it to `none`, or return it to the forge's default, without
re-ingesting it. A label that is not in the store used for the operation SHALL fail that
repository with an error naming the label and the store, before any request to the forge.

#### Scenario: Ingesting with a label

- **WHEN** a batch job ingests `canonical/maas-bot` with token `canonical`
- **THEN** the repository is listed and fetched with the `canonical` token
- **AND** its repository ingest record carries the label `canonical`

#### Scenario: Refresh uses the saved label

- **GIVEN** a repository ingest saved with the label `canonical`
- **WHEN** the base is checked or refreshed
- **THEN** that repository is read with the `canonical` token

#### Scenario: Assigning a label to an existing ingest

- **WHEN** a user runs `knowledge token assign maas 31f4365cb2284775 canonical`
- **THEN** the ingest's later checks and refreshes use the `canonical` token, and no content is
  re-ingested

#### Scenario: Unknown label

- **WHEN** a repository ingest names a label that the store does not hold
- **THEN** that repository fails with an error naming the missing label, and no request is sent

### Requirement: Tokens are sent only where they are bound

A labeled token SHALL be sent only to its forge's hosts: for GitHub, the GitHub API and raw content
hosts; for Gitea, its bound host. When the token has an owner, it SHALL be used only for that
owner's repositories (compared without regard to case). A repository outside the binding SHALL be
refused before any request is sent.

#### Scenario: Wrong host

- **GIVEN** a Gitea token bound to `git.example.com`
- **WHEN** an ingest uses it for a repository on `git.other.org`
- **THEN** the repository fails with an error naming the token's host, and no request reaches
  `git.other.org`

#### Scenario: Wrong owner

- **GIVEN** a GitHub token bound to owner `canonical`
- **WHEN** an ingest uses it for `jessi/notes`
- **THEN** the repository fails with an error naming the token's owner

### Requirement: Default tokens

Each store SHALL hold at most one default token for GitHub and one for Gitea, set with `knowledge
token default <label>` (or the API), and cleared with `--clear --github|--gitea` or by removing
the token. A repository ingest without a label SHALL be read with its forge's default when the
default's binding allows that repository, and without a token otherwise; the default SHALL NOT be
sent outside its binding. An ingest labeled `none` SHALL be read without a token even when a
default is set. The `GITHUB_TOKEN` and `GITEA_TOKEN` environment variables SHALL NOT be read. An
access error (401, 403 or 404) on a repository read without a token SHALL say that it was read
without one and how to add a token, make it the default or choose it for the repository.

#### Scenario: Default applies

- **GIVEN** the GitHub default `canonical`, bound to owner `canonical`
- **WHEN** `canonical/maas` is ingested without a label
- **THEN** it is read with the `canonical` token, and its view names `canonical` as the default
  in use

#### Scenario: Default outside its binding

- **GIVEN** the GitHub default `canonical`, bound to owner `canonical`
- **WHEN** `openstack/nova` is ingested without a label
- **THEN** it is read without a token, and an access error says the default is not for this
  repository

#### Scenario: No default set

- **WHEN** a public repository is ingested without a label and no default is set
- **THEN** it is read without a token, even when `GITHUB_TOKEN` is set in the environment

#### Scenario: Explicitly no token

- **GIVEN** a GitHub default is set
- **WHEN** a repository ingest is labeled `none`
- **THEN** it is read without a token

#### Scenario: Removing the default token

- **WHEN** the default GitHub token is removed
- **THEN** no GitHub default is set, and ingests without a label are read without a token
