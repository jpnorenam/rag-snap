# authorization-model Specification

## Purpose
How ragd authorizes remote, non-admin callers against an OpenFGA store: optional and configured by the charm, a model ragd writes and pins itself, group membership passed as contextual tuples, an administrator and local-principal bypass, and failing closed when OpenFGA is unavailable.
## Requirements
### Requirement: OpenFGA authorization is optional and configured by the charm

Authorization SHALL be enabled when `auth.openfga.api.url` is set. When it is enabled, `auth.openfga.store.id` and the `OPENFGA_API_TOKEN` environment variable SHALL be required. If either is missing, the daemon SHALL NOT bind the remote listener, and SHALL report the reason in `GET /1.0/status` while continuing to serve the local listeners. When `auth.openfga.api.url` is unset, remote admission SHALL follow the admin-only rule of `rest-api-oidc-auth`. These keys SHALL be `package`-scoped and SHALL NOT be registered by the snap's package-config script.

#### Scenario: Authorization disabled

- **WHEN** `auth.openfga.api.url` is unset and OIDC is configured
- **THEN** only administrators are admitted on the remote listener

#### Scenario: Incomplete configuration fails closed

- **WHEN** `auth.openfga.api.url` is set but `OPENFGA_API_TOKEN` is empty
- **THEN** the remote listener is not bound and `GET /1.0/status` names the missing secret

### Requirement: The daemon owns and pins its authorization model

The daemon SHALL embed its OpenFGA authorization model. At startup and on reload, it SHALL compare the embedded model with the latest model in the configured store. If the stored model is missing or differs, it SHALL write the embedded model. It SHALL then pin every authorization call to the resulting model ID. If the model cannot be written or read, the daemon SHALL treat authorization as unavailable and SHALL NOT bind the remote listener.

#### Scenario: First start writes the model

- **WHEN** the daemon starts against an empty store
- **THEN** it writes the embedded model and uses the new model ID for all checks

#### Scenario: Unchanged model is not rewritten

- **WHEN** the daemon restarts and the store's latest model equals the embedded model
- **THEN** no new model is written

#### Scenario: Rollback keeps its own model

- **WHEN** an older daemon version starts after a newer one wrote a different model
- **THEN** the older daemon writes or reuses its own model and pins its ID, without deleting tuples

### Requirement: Group membership is supplied as contextual tuples

For every authorization call about an OIDC principal, the daemon SHALL send one contextual tuple per group of the principal, (`user:<sub>`, `member`, `idp_group:<group>`), and SHALL NOT write group membership to the store. At most 100 groups SHALL be sent; when a principal has more, the daemon SHALL log a warning naming `auth.oidc.groups.filter`. User and group identifiers SHALL be percent-encoded for `%`, `#`, `:`, `/` and whitespace.

#### Scenario: Grant to an IdP group applies to its members

- **WHEN** `idp_group:rag-docs#member` is a curator of `team:docs` and a principal whose token lists group `rag-docs` ingests into a `team:docs` knowledge base
- **THEN** the check succeeds without any membership tuple in the store

#### Scenario: Group removal revokes access

- **WHEN** the same principal is removed from `rag-docs` at the IdP and their session refreshes
- **THEN** further ingest requests are denied

### Requirement: Administrators and local principals bypass authorization

Principals with admin rights (local principals, and OIDC principals in `auth.admin.groups`) SHALL be authorized for every route without an OpenFGA check. The model SHALL NOT contain an administrator relation. Administrators SHALL see knowledge bases with no team.

#### Scenario: Admin sees unassigned knowledge bases

- **WHEN** an administrator lists knowledge bases and one has no team
- **THEN** it is listed with `team: null`

#### Scenario: Charm action works while OpenFGA is down

- **WHEN** OpenFGA is unreachable and the charm runs an action over the unix socket
- **THEN** read and non-tuple operations succeed

### Requirement: Authorization fails closed for non-admins

When an authorization call fails or times out, the daemon SHALL answer `503` to the non-admin request and SHALL NOT fall back to allowing it. Requests that must write tuples (knowledge base creation, team and grant changes) SHALL answer `503`, even for administrators, when OpenFGA is unreachable.

#### Scenario: OpenFGA outage

- **WHEN** OpenFGA is unreachable and a non-admin principal searches a knowledge base
- **THEN** the daemon answers `503`

