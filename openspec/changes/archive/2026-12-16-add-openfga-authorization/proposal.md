## Why

`add-oidc-authentication` lets remote users reach `ragd` with a verified identity, but admits only administrators: authentication alone can't tell a docs curator from an RFP writer. Teams want to curate their own knowledge bases on one shared instance. Some users should edit a single base, others only search, and running batch answers (which spends LLM budget) should be a granted capability. Several roles, scoped per team and per knowledge base, need a relationship-based authorization model. OpenFGA is that model, and it is what LXD and the Canonical Identity Platform use. The OpenFGA server is external and is provided to the charm through the `openfga` relation.

**Depends on** `add-oidc-authentication`, which must be implemented and archived first.

## What Changes

- **Optional OpenFGA backend** (`auth.openfga.api.url`, `auth.openfga.store.id`, plus the `OPENFGA_API_TOKEN` environment variable). The resulting modes:

  | OIDC | OpenFGA | Result |
  |---|---|---|
  | off | — | today's local-only behaviour |
  | on | off | remote access for admins only (from change 1) |
  | on | on | full multiuser |

  An incomplete OpenFGA configuration keeps the remote listener down (fail closed).
- **ragd owns its authorization model.** The model is embedded in the binary, written to the store at startup when it differs from the stored one, and every check is pinned to the resulting model ID.
- **Model** (types `user`, `idp_group`, `instance`, `team`, `knowledge_base`):
  - Every knowledge base belongs to one team.
  - Teams have `maintainer` / `curator` / `member` roles.
  - Knowledge bases have `manager` / `editor` / `viewer`. `editor` can be granted per base, which is the *knowledge-editor* role. `viewer` can be granted to everyone (`user:*`).
  - Instance-wide roles: `team_creator`, `rfp_answerer` and `prompt_editor`.
- **Group membership is never stored.** The token's groups become OpenFGA *contextual tuples* on every check, so membership stays in the IdP and removals apply as soon as the token or session refreshes.
- **Admins are not modelled in OpenFGA.** `auth.admin.groups` (from change 1) stays the only source, and admins skip OpenFGA checks entirely. Local principals (socket, loopback, charm actions) are admins.
- **Authorization on every `/1.0` route** for non-admin principals:
  - Inaccessible knowledge bases are hidden: listing filters them out, and direct access returns `404`.
  - Requests that are visible but lack the relation return `403`.
  - Answer-batch runs are checked before the operation starts (`rfp_answerer` plus `viewer` on every knowledge base the manifest routes to).
- **New teams and grants API**:
  - `/1.0/teams`, `/1.0/teams/{team}`, `/1.0/teams/{team}/grants`
  - `/1.0/knowledge/{name}/grants`, `PUT /1.0/knowledge/{name}/team`
  - `/1.0/grants` for instance roles
- **BREAKING (when OpenFGA is enabled):**
  - `POST /1.0/knowledge` and import require a `team` for non-admins.
  - Knowledge bases with no team are visible only to admins until an admin assigns one.
- **Responses report the caller's permissions:** `access` on knowledge bases and teams, and instance capabilities in `GET /1.0` `identity`, so the UI can hide actions the user can't perform.
- **CLI**: `rag knowledge create|import --team <team>`.
- **UI**: a team selector on knowledge-base creation and import; teams pages; grants panels for teams, knowledge bases and the instance; actions hidden according to `access`.

## Capabilities

### New Capabilities
- `authorization-model`: OpenFGA configuration, ownership of the embedded model, contextual group tuples, admin bypass, and fail-closed behaviour.
- `rest-api-authorization`: route-to-relation enforcement, the hide-versus-deny rules, preflight checks for multi-resource requests, and permission reporting.
- `rest-api-teams`: team lifecycle and the grants API for teams, knowledge bases and instance roles, including subject syntax and team assignment.

### Modified Capabilities
- `rest-api-knowledge`: list and create (filtering, `team`), inspect and delete (tuple cleanup), and import (`team`).
- `rest-api-oidc-auth`: remote admission moves from admin-only to authorization-based once OpenFGA is configured.

## Impact

- **External services**:
  - OpenSearch: no protocol changes. The OpenSearch index stays the source of truth for whether a knowledge base exists; OpenFGA holds who may access it.
  - Inference server and Tika: untouched.
  - **New**: an external OpenFGA server.
- **Config keys** (`package` scope, rendered by the charm, not registered in `apps/package-config.sh`): `auth.openfga.api.url`, `auth.openfga.store.id`.
- **Secret (environment)**: `OPENFGA_API_TOKEN`.
- **Code**:
  - New `internal/authz` package: client, model, checks.
  - `internal/api`: per-route authorization, the teams and grants handlers, knowledge create/delete/import, the answer-batch preflight, the chat-turn checks.
  - CLI: `knowledge create|import`.
  - `ui/`.
- **Dependency**: `github.com/openfga/go-sdk`.
- **User-facing surfaces and docs**:
  - New `--team` flag.
  - New REST routes, and the `team` and `access` fields.
  - UI teams and grants pages.
  - Docs to update:
    - `docs/usage.md`: a new "Teams and permissions" section, plus the knowledge commands;
    - `--help` text;
    - `apps/completion.bash`;
    - `rest-api.yaml`;
    - the rock README.
