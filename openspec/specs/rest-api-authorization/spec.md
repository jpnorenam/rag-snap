# rest-api-authorization Specification

## Purpose
How every REST API route declares and enforces its authorization rule: knowledge bases the caller cannot view are hidden (404) while insufficient access is denied (403), multi-resource requests are checked before any work starts, and responses report the caller's access and capabilities.
## Requirements
### Requirement: Every API route declares its authorization rule

When authorization is enabled, every `/1.0` route SHALL be authorized for non-admin principals according to the following table. A route with no declared rule SHALL NOT be servable; an automated test SHALL fail when a registered route has no rule.

| Routes | Rule |
|---|---|
| `GET /1.0`, `GET /1.0/status`, `GET /1.0/kapa/source-groups`, `GET /1.0/prompts*`, `/1.0/operations*`, `/1.0/events`, `/1.0/chats*` | authenticated (ownership rules of `rest-api-operations` and `rest-api-chats` apply) |
| `GET /1.0/knowledge` | authenticated, results filtered to `viewer` |
| `POST /1.0/knowledge`, `POST /1.0/knowledge/import` | `maintainer` on the requested team |
| `GET /1.0/knowledge/{name}`, `GET …/sources`, `GET …/sources/{id}` | `viewer` |
| `POST …/sources`, `DELETE …/sources/{id}`, `PATCH /1.0/knowledge/{name}` | `editor` |
| `DELETE /1.0/knowledge/{name}`, `POST …/export`, `GET …/export/{opId}/archive` | `manager` |
| `POST /1.0/knowledge/repo-preview` | authenticated (egress restrictions apply) |
| `POST /1.0/search`, `POST /1.0/chat` and each chat question | `viewer` on every requested knowledge base |
| `POST /1.0/answer/batch` | `rfp_answerer`, and `viewer` on every knowledge base in the manifest's `knowledge_bases` |
| `POST /1.0/answer/build`, `POST /1.0/answer/build/extract`, `/1.0/answer/analyze*`, `POST /1.0/answer/check` | `rfp_answerer` (the analysis catalogue and the check list only bases the caller can view) |
| `PUT`/`DELETE`/`PATCH /1.0/prompts*`, `POST …/variants*` | `prompt_editor` |
| `/1.0/knowledge-engine*`, `PUT`/`DELETE /1.0/config/*`, `GET /1.0/config`, `/1.0/knowledge/gdrive/*`, `/1.0/grants*`, `PUT /1.0/knowledge/{name}/team` | admin |
| `/1.0/teams*`, `/1.0/knowledge/{name}/grants*` | as defined by `rest-api-teams` |

#### Scenario: Viewer cannot ingest

- **WHEN** a principal who is only a `viewer` of `ubuntu-docs` posts a source to it
- **THEN** the API answers `403` naming the required `editor` relation

#### Scenario: Per-KB editor can ingest

- **WHEN** a principal granted `editor` directly on `ubuntu-docs`, with no team role, posts a source to it
- **THEN** the ingest operation starts

#### Scenario: Non-admin cannot initialize the engine

- **WHEN** a non-admin principal calls `POST /1.0/knowledge-engine`
- **THEN** the API answers `403`

#### Scenario: Unprotected route fails the test suite

- **WHEN** a developer registers a new `/1.0` route without an authorization rule
- **THEN** the route-coverage test fails

### Requirement: Inaccessible knowledge bases are hidden, insufficient access is denied

For a non-admin principal, a knowledge base on which the principal has no `viewer` relation SHALL be treated as nonexistent:
- it SHALL be omitted from `GET /1.0/knowledge`;
- every per-knowledge-base route SHALL return `404` for it.

When the principal is a `viewer` but lacks the relation the route requires, the API SHALL answer `403` with a message naming the missing relation.

Hidden bases SHALL also be left out of every other listing that names knowledge bases: the analysis catalogue (so analysis neither reveals nor routes to them) and the reference check of `POST /1.0/answer/check`, which reports them as missing. Source IDs are global, so a source SHALL be served or deleted only through the knowledge base that contains it; through any other base it SHALL return `404`.

#### Scenario: Listing is filtered

- **WHEN** a non-admin principal lists knowledge bases and can view two of five
- **THEN** the response lists exactly those two

#### Scenario: A source is reachable only through its own base

- **WHEN** a principal who is an `editor` of `docs` deletes `/1.0/knowledge/docs/sources/<id>` for a source of `finance`
- **THEN** the API answers `404` and the source is unchanged

#### Scenario: Hidden base returns not found

- **WHEN** a non-admin principal requests `GET /1.0/knowledge/finance` without `viewer` on it
- **THEN** the API answers `404`

### Requirement: Multi-resource requests are checked before any work starts

For search, each chat question, and answer batch requests, the daemon SHALL resolve the full set of targeted knowledge bases (for an answer batch, the manifest's `knowledge_bases`: domain routing selects context, never bases) and check all of them in one batch before doing any work or creating an operation. If any targeted knowledge base is not viewable, the request SHALL fail with `404` naming that base. The daemon SHALL NOT silently drop inaccessible bases from the request.

#### Scenario: Batch routed to an inaccessible base is refused upfront

- **WHEN** an `rfp_answerer` submits a manifest whose routing targets `pricing`, which they cannot view
- **THEN** the API answers `404` naming `pricing`, and no operation is created

#### Scenario: Revocation applies within a chat session

- **WHEN** a principal's `viewer` grant on an active knowledge base is revoked during a chat session
- **THEN** their next question fails with an error naming that base

#### Scenario: Search is not silently narrowed

- **WHEN** a principal searches `docs` and `finance` but can view only `docs`
- **THEN** the request fails with `404` naming `finance`, rather than returning only `docs` results

### Requirement: Responses report the caller's permissions

When authorization is enabled, responses SHALL report the caller's permissions:
- `GET /1.0` `identity` SHALL include `capabilities` with booleans `admin`, `team_creator`, `rfp_answerer` and `prompt_editor`.
- Each knowledge base in list and detail responses SHALL include `team` (or `null`) and `access` with booleans `view`, `edit` and `manage`.
- Each team in team responses SHALL include `access` with booleans `maintain` and `curate`.

For administrators, all flags SHALL be `true`. These flags SHALL be informational only; the server SHALL enforce every rule independently.

#### Scenario: UI can hide ingest for viewers

- **WHEN** a viewer-only principal lists knowledge bases
- **THEN** each base reports `access.edit: false`

#### Scenario: Capabilities reflect instance roles

- **WHEN** a principal granted `rfp_answerer` through their team requests `GET /1.0`
- **THEN** `identity.capabilities.rfp_answerer` is `true` and `identity.capabilities.prompt_editor` is `false`

