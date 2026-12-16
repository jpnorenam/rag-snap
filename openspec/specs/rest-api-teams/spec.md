# rest-api-teams Specification

## Purpose
The REST API for teams and grants: creating and deleting teams, the uniform grant subject syntax, team grants managed by maintainers, knowledge-base grants managed by managers, instance roles managed by administrators, and assigning knowledge bases to a team.
## Requirements
### Requirement: Teams can be listed, created, inspected and deleted

When authorization is enabled, the API SHALL provide the following team endpoints:

- **`GET /1.0/teams`** lists the teams on which the caller is a `member` (administrators see all teams).
- **`POST /1.0/teams`** creates a team. It accepts `name`, matching `^[a-z0-9][a-z0-9-]{1,62}$`, and optional initial `maintainers` (a list of subjects) and requires `team_creator`. When `maintainers` is omitted, the creating principal SHALL become the team's maintainer.
- **`GET /1.0/teams/{team}`** requires `member`. It returns the team's grants and the knowledge bases it owns.
- **`DELETE /1.0/teams/{team}`** requires `maintainer`.
  - If the team still owns knowledge bases, the API SHALL answer `409` and delete nothing.
  - Otherwise it SHALL remove all tuples on the team, and all tuples that name the team's members as a subject.

A team that does not exist, or that the caller cannot see, SHALL return `404`. When authorization is disabled, these endpoints SHALL answer `400` stating that authorization is not configured.

#### Scenario: Team creator creates a team

- **WHEN** a principal with `team_creator` creates team `docs` with maintainer `group:rag-docs-leads`
- **THEN** the team exists and members of `rag-docs-leads` are its maintainers

#### Scenario: Creator becomes maintainer by default

- **WHEN** a principal with `team_creator` creates team `bids` without `maintainers`
- **THEN** that principal is the team's maintainer

#### Scenario: Duplicate team refused

- **WHEN** a team named `docs` already exists and another is created with the same name
- **THEN** the API answers `409`

#### Scenario: Non-empty team cannot be deleted

- **WHEN** a maintainer deletes a team that still owns a knowledge base
- **THEN** the API answers `409` and the team is unchanged

### Requirement: Grants use a uniform subject syntax

Grant requests SHALL name subjects using these forms:
- `group:<name>` for an IdP group;
- `user:<sub>` for an individual OIDC subject;
- `team:<team>` for every member of a team;
- `*` for all authenticated users.

The API SHALL reject, with `400`, a subject form that the target relation does not accept:
- `*` is accepted only for knowledge-base `viewer`;
- `team:` is accepted only for knowledge-base `editor` and `viewer`, and instance `rfp_answerer`.

Granting an existing grant SHALL succeed without change. Revoking a grant that does not exist SHALL return `404`.

#### Scenario: Wildcard limited to viewer

- **WHEN** a manager grants `editor` on a knowledge base to `*`
- **THEN** the API answers `400`

#### Scenario: Idempotent grant

- **WHEN** the same grant is posted twice
- **THEN** both requests succeed and a single grant exists

### Requirement: Team grants are managed by maintainers

The API SHALL provide `GET`, `POST` and `DELETE` on `/1.0/teams/{team}/grants` for the relations `maintainer`, `curator` and `member`, with body `{relation, subject}`. Listing SHALL require `member`; changes SHALL require `maintainer`. The API SHALL refuse to remove a team's last maintainer grant with `409`.

#### Scenario: Maintainer adds a curator group

- **WHEN** a maintainer of `docs` grants `curator` to `group:rag-docs`
- **THEN** members of `rag-docs` can ingest into every `docs` knowledge base

#### Scenario: Last maintainer protected

- **WHEN** a maintainer revokes the only `maintainer` grant on a team
- **THEN** the API answers `409`

### Requirement: Knowledge base grants are managed by managers

The API SHALL provide `GET`, `POST` and `DELETE` on `/1.0/knowledge/{name}/grants` for the relations `editor` and `viewer`, with body `{relation, subject}`. Listing SHALL require `viewer`; changes SHALL require `manager`. Inherited access, from team roles, SHALL be reported separately from direct grants.

#### Scenario: Grant a knowledge-editor on one base

- **WHEN** a manager of `ubuntu-docs` grants `editor` to `user:abc`
- **THEN** that principal can ingest into `ubuntu-docs` and into no other base of the team

#### Scenario: Make a base visible to everyone

- **WHEN** a manager grants `viewer` on `public-faq` to `*`
- **THEN** every authenticated principal sees `public-faq` in their listing

#### Scenario: Cross-team edit access

- **WHEN** a manager of `docs-kb` grants `editor` to `team:support`
- **THEN** every member of `support` can ingest into `docs-kb`

### Requirement: Instance roles are managed by administrators

The API SHALL provide `GET`, `POST` and `DELETE` on `/1.0/grants` for the instance relations `team_creator`, `rfp_answerer` and `prompt_editor`, with body `{relation, subject}`, restricted to administrators.

#### Scenario: Grant RFP answering to a team

- **WHEN** an administrator grants `rfp_answerer` to `team:bids`
- **THEN** every member of `bids` can start answer batches on knowledge bases they can view

### Requirement: Knowledge bases can be assigned to a team

The API SHALL provide `PUT /1.0/knowledge/{name}/team` with body `{team}`, restricted to administrators. Knowledge-base names are compared case-insensitively, as the backing index name is lowercase. It SHALL set the knowledge base's owning team, replacing any previous assignment. It SHALL be usable on knowledge bases that have no team, for example bases created before authorization was enabled.

#### Scenario: Adopt a pre-existing knowledge base

- **WHEN** an administrator assigns the unassigned base `legacy-docs` to team `docs`
- **THEN** maintainers, curators and members of `docs` gain their corresponding access to `legacy-docs`

