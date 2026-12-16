## Context

After `add-oidc-authentication`, every request carries a `Principal`, and remote admission is admins-only (`auth.admin.groups`). Operations, events and chats are already owned per principal. What remains is authorization: which non-admin principals may do what to which knowledge base.

Facts about the system that constrain the design:
- **Knowledge base names are OpenSearch index names.** One global namespace per instance. Creating an index is atomic and conflicts on duplicates.
- **ragd uses a single OpenSearch service account.** ragd is the only place authorization is enforced.
- **No database, single unit.** Grants must live somewhere durable outside the pod. OpenFGA provides that.
- **Read-only config in the rock.** `juju config` is the source of truth for settings (and admins). Grants are runtime data that teams change through the API, not configuration.
- **The snap never enables any of this** (keys unregistered, as in change 1).

## Goals / Non-Goals

**Goals:**
- Teams curate their own knowledge bases, and grant per-base edit or view access to individuals, IdP groups or other teams.
- Running batch answers, editing prompts and creating teams are grantable instance capabilities.
- Group membership stays in the IdP. Admins stay in `juju config`.
- Fail closed whenever OpenFGA is misconfigured or unavailable, for every non-admin principal.

**Non-Goals:**
- Projects or multiple instances in one store (only `instance:default`).
- Prompts per team, and Drive connections per user.
- Authorization enforced inside OpenSearch (document-level security).
- A user directory or user search. Grants name IdP groups or subjects directly.
- Rate limits or quotas per user or team.

## Decisions

### D1. The authorization model (embedded in the binary as `internal/authz/model.fga`)

```
model
  schema 1.1

type user

type idp_group                         # membership supplied only as contextual tuples
  relations
    define member: [user]

type instance                          # single object: instance:default
  relations
    define team_creator:  [user, idp_group#member]
    define rfp_answerer:  [user, idp_group#member, team#member]
    define prompt_editor: [user, idp_group#member]

type team
  relations
    define instance:   [instance]      # existence marker: team:x#instance@instance:default
    define maintainer: [user, idp_group#member]
    define curator:    [user, idp_group#member] or maintainer
    define member:     [user, idp_group#member] or curator

type knowledge_base
  relations
    define team:    [team]
    define manager: maintainer from team
    define editor:  [user, idp_group#member, team#member] or curator from team or manager
    define viewer:  [user, idp_group#member, team#member, user:*] or member from team or editor
```

Role meanings:

| Relation | Grants |
|---|---|
| `team.maintainer` | manage the team and its grants; create, delete and export the team's KBs; manage KB grants |
| `team.curator` | edit (ingest into, remove sources from) every KB of the team |
| `team.member` | view (search, chat with) every KB of the team |
| `knowledge_base.editor` | per-KB *knowledge-editor*: ingest, forget sources, set labels |
| `knowledge_base.viewer` | search, chat, list sources. `user:*` makes a KB visible to every authenticated user |
| `instance.rfp_answerer` | run answer batch, build, analyze and check. Can be granted to whole teams (`team#member`) |
| `instance.prompt_editor` | edit prompt templates and variants (prompts stay instance-wide) |
| `instance.team_creator` | create teams (becomes the new team's maintainer) |

*Why there is no `admin` relation.* Admins come from `auth.admin.groups`, and ragd skips OpenFGA for them. Modelling admin as well would create a second source of truth, and still wouldn't let admins see KBs that have no team. OpenFGA only ever answers questions about non-admins.

*Why `rfp_answerer` is instance-wide.* A batch run routes questions across several teams' KBs and spends shared LLM and Gemini budget. KB access is still enforced separately (see D6).

*Alternative considered:* a `project` level above `team`. Rejected for now. Adding a parent type later only means new tuples for existing teams, not rewriting KB tuples.

### D2. Groups as contextual tuples; principals as object IDs
For every Check, BatchCheck and ListObjects call, ragd sends one contextual tuple per group in the principal's (already filtered) groups: `user:<sub> member idp_group:<group>`. Nothing about membership is written to the store.

Identifiers are built as follows:
- **Users:** `user:<sub>`. One issuer per instance (`auth.oidc.issuer`), so the subject is unique.
- **Groups:** `idp_group:<group>`.
- **Escaping:** IDs are percent-encoded for `%`, `#`, `:`, `/` and whitespace, which keeps them inside OpenFGA's ID grammar.

OpenFGA's default limit is 100 contextual tuples per request. ragd sends at most 100 groups and logs a warning past that. `auth.oidc.groups.filter` (change 1) is the documented remedy.

### D3. ragd owns and pins the model (LXD-style)
At startup and on reload, when `auth.openfga.api.url` is set:
1. read the latest model in `auth.openfga.store.id`;
2. if it is missing or differs from the embedded model (compared semantically as JSON), call `WriteAuthorizationModel`;
3. pin every call to the resulting `authorization_model_id`.

Older and newer ragd versions therefore each pin their own model, and a rollback is safe. Model changes in later versions must stay backward compatible with existing tuples. Renaming a relation requires a migration step in that change.

### D4. Configuration and failure modes

| Situation | Behaviour |
|---|---|
| `auth.openfga.api.url` unset | Authorization off: change 1's admin-only remote admission applies |
| URL set, but store ID or `OPENFGA_API_TOKEN` missing, or the model write fails at startup | Remote listener **not bound**, reason in `GET /1.0/status`. Local listeners serve |
| OpenFGA unreachable at runtime | Non-admin remote requests → `503`. Admin and local requests continue, except writes that need a tuple (e.g. KB create → `503`) |

We bind nothing rather than silently falling back to admin-only, so a misconfiguration is loud. Secrets come only from the environment (`OPENFGA_API_TOKEN`, injected by the charm from the `openfga` relation). Store ID and URL are config keys rendered by the charm. The read-only config store is unaffected, since grants live in OpenFGA, not in config.

### D5. Route enforcement and hide-versus-deny
A table in `internal/api` (next to `registerAPI`) maps each route to a check: `(relation, object resolver)`, `admin`, `authenticated`, or a custom preflight. A test asserts that every route has an entry, so a new route can't ship unprotected.

- **Hidden:** a KB the caller can't view returns `404` on every per-KB route and is filtered out of lists and search scopes. Its existence isn't revealed.
- **Denied:** a KB the caller can view but lacks the needed relation on returns `403`, with the missing relation named in the message.
- **Admin-only routes** (knowledge engine, models, config writes, Drive) return `403` for non-admins.

**Listing.** `GET /1.0/knowledge` calls `ListObjects(viewer, knowledge_base)` and intersects the result with the OpenSearch indexes. `access` flags (`edit`, `manage`) come from one BatchCheck over the listed KBs.

### D6. Preflight for multi-resource requests
- **`POST /1.0/search` and chat turns:** `viewer` is checked on every requested KB. One that isn't visible fails the request with `404` naming it. KBs are not dropped silently, so the user can't mistake partial results for complete ones. Chat sessions re-check at each question, so a revocation applies within one turn.
- **`POST /1.0/answer/batch` and `/build`:** the manifest is parsed and its domain routing resolved into the set of KBs it targets. Then `rfp_answerer` plus `viewer` on each KB are checked in one BatchCheck, **before** the operation is created.
- **`answer/analyze*` and `answer/check`:** `rfp_answerer` only, since they touch no KB.

### D7. KB lifecycle: OpenSearch arbitrates names, OpenFGA records ownership
**Create** (`POST /1.0/knowledge`, and import):
1. Check `maintainer` on `team` (admins skip this).
2. Read the tuples on `knowledge_base:<name>`. If any exist, answer `409` "name reserved by leftover grants; an admin must delete it".
3. Create the index. OpenSearch's atomic create settles races, returning `409` on a duplicate.
4. Write `knowledge_base:<name>#team@team:<team>`. If that write fails, delete the index and answer `503`.

The exploration notes proposed using the tuple write as the name reservation. That doesn't work: OpenFGA only rejects an exact duplicate tuple, and a tuple naming a different team would be accepted.

**Delete:**
1. Delete the index.
2. Read all tuples whose object is `knowledge_base:<name>` (paginated) and delete them in batches.

If step 2 fails, the leftover tuples make a later create return `409`. `DELETE /1.0/knowledge/<name>` by an admin also succeeds when only tuples remain, which is the cleanup path.

**Team rules:**
- **Optional for admins and local principals.** If omitted, the KB has no team and only admins can see it.
- **Required for non-admins.**
- **Rejected when OpenFGA is off,** with `400 authorization is not configured`.

**Existing KBs** (created before OpenFGA was enabled) have no team. Admins list them with `team: null` and assign one with `PUT /1.0/knowledge/{name}/team`, which the charm also wraps as an action.

### D8. Teams and grants API
- **Team existence** is the tuple `team:<t>#instance@instance:default`.
- **Team names** must match `^[a-z0-9][a-z0-9-]{1,62}$`.
- **No other team metadata** in v1, so no second store is needed.

**Subject syntax in grant bodies:**
- `group:<name>` → `idp_group:<name>#member`
- `user:<sub>` → `user:<sub>`
- `team:<t>` → `team:<t>#member`
- `*` → `user:*` (KB `viewer` only)

The handlers validate each subject against the relation's allowed types before writing. Grants are idempotent: re-granting an existing tuple succeeds, and revoking a missing one returns `404`.

**Deleting a team** requires that it owns no KBs (otherwise `409`). Then:
1. delete the tuples on the team object;
2. delete the tuples where `team:<t>#member` is the user, on the `knowledge_base` and `instance` types;
3. delete the existence tuple.

### D9. Permissions in responses, for the UI
- **`GET /1.0` `identity`** gains `capabilities: {team_creator, rfp_answerer, prompt_editor, admin}`, all `true` for admins.
- **Knowledge bases** gain `team` and `access: {view, edit, manage}`.
- **Teams** gain `access: {maintain, curate}`.

The UI hides or disables controls from these flags and never infers permissions itself. Enforcement stays on the server regardless.

### D10. CLI and UI
**CLI:** `rag knowledge create <name> [--team <t>]` and `rag knowledge import … [--team <t>]`, added to the existing commands without reordering the root. Over the unix socket the caller is a local admin, so `--team` is optional.

**UI:**
- a team selector in the create and import dialogs (teams where the caller is `maintainer`; any team for admins);
- a *Teams* page (list, detail with grants and owned KBs);
- an *Access* tab on each KB (grants);
- an *Instance roles* panel under Settings, for admins only.

All of it follows the `ui-conventions` skill.

### D11. Notes from implementation
- **SDK and model build.** `github.com/openfga/go-sdk` is pinned to v0.7.5, the last release supporting Go 1.24. The OpenFGA language package has no stable release for Go 1.24, so `model.fga` is compiled to `model.json` with the `fga` CLI (`make authz-model`), and CI runs `make authz-check` (the `.fga.yaml` model tests, and a check that `model.json` is current).
- **Model reuse.** Sync reuses the newest of the store's recent models (first page) that equals the embedded one, so a restart, or a rollback to a version whose model is still recent, writes nothing.
- **Domain routing names no bases.** Manifest domains select prompt context only, so an answer batch targets exactly `knowledge_bases`; `answer/build` produces a manifest and touches no base.
- **More places that name bases.** The analysis catalogue and the manifest check list only viewable bases, and source routes check that the source belongs to the base in the path (source IDs are global).
- **Case.** Knowledge-base object IDs are lowercased, as the index names are.
- **Import.** A name is required whenever a team is involved, since the reservation is written before the archive is read; a failed import releases it.
- **Status.** `GET /1.0/status` reports `authorization` (`disabled` or `openfga`) and the pinned `authorization_model` on the remote listener; the `teams` API extension is advertised only when OpenFGA is enabled.
- **Open questions settled with the proposed answers:** moving a base between teams is admin-only (`PUT /1.0/knowledge/{name}/team`), and export (and its archive download) needs `manager`.
- **UI placement.** The UI has no Settings page and no tab pattern, so the instance roles panel and the "Unassigned knowledge bases" view live on the Teams page (administrators only), and a base's access is an "Access" section under its sources rather than a tab. The Teams nav entry appears only when the daemon advertises the `teams` extension. Controls follow `access` and `capabilities`: ingest, batch, label edit and forget need `editor`; export and delete need `manager`; prompt changes need `prompt_editor` (prompts stay readable); the Answer page's build and run cards stay visible but disabled without `rfp_answerer`, with the reason given.

## Risks / Trade-offs

- **[A single OpenSearch account bypasses ragd]** → Documented. The charm restricts OpenSearch network access to ragd.
- **[ListObjects latency on large stores]** → Bounded by the number of KBs, which is small (tens). OpenFGA's check cache helps. Measure in compose with a few hundred tuples before release.
- **[More than 100 groups per user]** → Capped at 100 with a warning. Use `auth.oidc.groups.filter`.
- **[Leftover tuples after a partial failure]** → Create refuses on leftover tuples, and admin delete cleans up. Every failure path is logged with the KB name.
- **[Model evolution]** → Pinned IDs make rollback safe. Changes that aren't additive need a migration task in their own change.
- **[Revocation delay]** → Group changes apply at token expiry or session refresh (≤10 minutes for the UI). Direct tuple revocations apply immediately.
- **[Admins can't be scoped down]** → Intended: admin is break-glass. Keep `auth.admin.groups` small.

## Migration Plan

1. Deploy with OpenFGA unset: behaviour identical to change 1.
2. Relate the charm to `openfga-k8s`. ragd writes the model and pins it.
3. Admins create teams, grant maintainers, and assign existing KBs to teams (`PUT /1.0/knowledge/{name}/team`, or the charm action).
4. Grant instance roles (`rfp_answerer`, `prompt_editor`, `team_creator`).
5. Rollback: unset `auth.openfga.api.url` and reload. The remote listener goes back to admins-only. Tuples stay in the store for re-enablement.

## Open Questions

- **Should a team maintainer be able to move a KB to another team** (needs `maintainer` on both teams), or is that admin-only? Proposed: admin-only in v1.
- **Should `export` require `manager` (current proposal) or only `editor`?** An export is a full data copy, so `manager` is the conservative choice.
