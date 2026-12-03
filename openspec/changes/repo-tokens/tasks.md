## 1. Token store and resolver

- [x] 1.1 Add `repo_tokens.go` in `cmd/cli/basic/knowledge`: entry type, label/host validation, `TokenStore` (load with owner-only checks, atomic 0600 put/delete), unit tests for permissions, replace, delete and corrupt files
- [x] 1.2 Add `RepoAuth` resolution: labeled tokens with forge/host/owner binding, default `GITHUB_TOKEN`, `GITEA_TOKEN` only for `repo.gitea.host`, anonymous otherwise; access hints per case; unit tests including wrong host, wrong owner, unknown label, Gitea default on and off its host
- [x] 1.3 Change `ListRepo` to take the resolved token and the label; record `RepoGroup.TokenLabel`; keep an existing label on re-ingest without one; strip `token_label` on export (test)
- [x] 1.4 Seed `repo.gitea.host` (empty) in `apps/package-config.sh`

## 2. Ingest, preview, check and refresh

- [x] 2.1 Batch YAML `token` field resolved from the per-user store; direct-mode refresh uses the per-user store and the group's label
- [x] 2.2 Daemon: ingest entries accept `token_label`; repo preview accepts it; daemon refresh uses the daemon store; drop the hard default-token requirement
- [x] 2.3 Integration test: a labeled group's refresh reads with its token; an unknown label fails before any request

## 3. API and CLI

- [x] 3.1 `GET/PUT/DELETE /1.0/repo-tokens[/{label}]` with unix-socket-only writes and no token in responses; `PATCH /1.0/knowledge/{name}/groups/{id}` for `token_label`; `token_label` on group views; swagger annotations and `make spec`; handler tests (loopback 403, list has no token)
- [x] 3.2 `internal/apiclient` methods
- [x] 3.3 `knowledge token add|list|remove|assign` (hidden prompt or stdin, `--local`, daemon or direct); `--groups` listing shows the token; CLI tests

## 4. UI

- [x] 4.1 API client (`repoTokens`, `setGroupToken`), token `<select>` in the repository ingest form with the empty state, token in the batch preview
- [x] 4.2 Repository ingests table: Token column and a change-token modal; UI tests for the option filtering

## 5. Docs and checks

- [x] 5.1 `docs/usage.md` (token commands, batch `token`, `repo.gitea.host`, Gitea breaking change), `docs/local-ui.md`, `docs/rest-api.md`, ui-conventions if a new pattern is used
- [ ] 5.2 `make all`, integration suites, UI tests and build
- [ ] 5.3 On the installed snap: add a token to `ragd`, assign it to the maas private repository ingests, check `maas` from the UI; confirm a loopback PUT is refused and `token list` shows no values
