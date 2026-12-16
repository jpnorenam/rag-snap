## 1. Authorization package

- [ ] 1.1 Add `github.com/openfga/go-sdk`. Create `internal/authz` with config resolution (`auth.openfga.api.url`, `auth.openfga.store.id`, `OPENFGA_API_TOKEN`); keep the keys out of `apps/package-config.sh`.
- [ ] 1.2 Embed `model.fga` (design D1). Compile it to JSON at build time, or with the OpenFGA language package at startup.
- [ ] 1.3 Implement model sync: read the latest model, compare semantically, write it if it differs, and pin the model ID. Re-run on `SIGHUP`.
- [ ] 1.4 Implement `Check`, `BatchCheck` and `ListObjects` wrappers that add contextual group tuples (capped at 100, with a warning), percent-encode IDs, and return errors that fail closed.
- [ ] 1.5 Implement tuple helpers: read the tuples on an object (paginated), batch delete, and idempotent write.
- [ ] 1.6 Extend fail-closed startup: an incomplete config or a failed model sync keeps the remote listener down, with the reason shown in `GET /1.0/status`.
- [ ] 1.7 Write tests against a real OpenFGA server (`openfga/openfga` container in CI, or the in-memory server package), with a model test file (`.fga.yaml`) covering every role path in design D1.

## 2. Route enforcement

- [ ] 2.1 Build the route → rule table next to `registerAPI`, and a `requireAuthz(rule)` wrapper. Admins and local principals skip it.
- [ ] 2.2 Add a route-coverage test that fails when any registered `/1.0` route lacks a rule.
- [ ] 2.3 Implement hide-versus-deny: `404` for KBs that aren't viewable, `403` naming the missing relation otherwise.
- [ ] 2.4 Filter `GET /1.0/knowledge` with `ListObjects(viewer)`, intersect with the indexes, and add `team` and `access` through one BatchCheck.
- [ ] 2.5 Add preflight checks: `POST /1.0/search`, the chat set-knowledge message and each chat question, and answer batch/build (resolve manifest routing to KBs, then check `rfp_answerer` plus `viewer` in one batch before creating the operation).
- [ ] 2.6 Add `capabilities` to `GET /1.0` `identity`.
- [ ] 2.7 Switch remote admission from admin-only to authorization-based when OpenFGA is configured.

## 3. Knowledge lifecycle

- [ ] 3.1 Add the `team` field to create and import. Implement the creation order from design D7 (leftover check, index create, tuple write, compensating delete) and the `400` when authorization is off.
- [ ] 3.2 Make delete remove all of the KB's tuples, and let an admin delete clean up leftover tuples when no index exists.
- [ ] 3.3 Add `PUT /1.0/knowledge/{name}/team` (admin), and show unassigned KBs to admins with `team: null`.

## 4. Teams and grants API

- [ ] 4.1 Implement `/1.0/teams` list, create, get and delete (name validation, default maintainer, `409` while the team owns KBs, tuple cleanup).
- [ ] 4.2 Parse and validate subjects (`group:`, `user:`, `team:`, `*`) against the types each relation allows.
- [ ] 4.3 Implement `/1.0/teams/{team}/grants`, including last-maintainer protection.
- [ ] 4.4 Implement `/1.0/knowledge/{name}/grants`, reporting direct grants separately from inherited access.
- [ ] 4.5 Implement `/1.0/grants` for instance roles (admin).
- [ ] 4.6 Write handler tests for every scenario in `rest-api-teams` and `rest-api-authorization`.

## 5. CLI

- [ ] 5.1 Add `--team` to `rag knowledge create` and `rag knowledge import`, without changing the order of root commands in `cmd/cli/main.go`.
- [ ] 5.2 Update `docs/usage.md`, the command `--help` text and `apps/completion.bash` for `--team`.

## 6. UI

- [ ] 6.1 Add a team selector to the create and import dialogs (teams the caller maintains; all teams for admins). Hide it when authorization is off.
- [ ] 6.2 Add a Teams page: list, detail with grants and owned KBs, create and delete.
- [ ] 6.3 Add an Access tab on knowledge bases (direct grants, inherited access, grant and revoke dialogs with subject input).
- [ ] 6.4 Add an Instance roles panel under Settings (admins only), and an "Unassigned knowledge bases" view with team assignment.
- [ ] 6.5 Gate controls on the `access` and `capabilities` flags: ingest, delete, export, answer batch, prompt editing.
- [ ] 6.6 Verify compliance with the `ui-conventions` skill: both themes, a keyboard-only pass, `--vf-*` tokens, and all four view states.

## 7. Docs, spec and validation

- [ ] 7.1 Regenerate `rest-api.yaml` with the teams and grants routes and the `team`, `access` and `capabilities` fields, and pass `make spec-check`.
- [ ] 7.2 Add a "Teams and permissions" section to `docs/usage.md`: the role table, subject syntax, the admin bypass, the revocation window, adopting existing KBs, and the shared OpenSearch account caveat.
- [ ] 7.3 Add an OpenFGA service to the rock's compose example, and document the `openfga` relation inputs for the charm in `../charmed-rag-snap-rock`.
- [ ] 7.4 Run `make all`.
- [ ] 7.5 Build and install the snap, and verify that local behaviour is unchanged and that `--team` returns "authorization is not configured".
- [ ] 7.6 In the rock with compose (IdP + OpenFGA), run an end-to-end check with two non-admin users in different teams: listing isolation, per-KB editor, cross-team viewer, an answer batch refused for an unviewable routed KB, revocation through IdP group removal, and an OpenFGA outage returning `503`.
