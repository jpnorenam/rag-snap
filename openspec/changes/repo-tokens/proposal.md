# Proposal

## Why

Repository ingests read one `GITHUB_TOKEN` and one `GITEA_TOKEN` from the environment of the
process doing the work, so a base cannot mix repositories that need different credentials (a
Canonical token for some, a personal one for others, or two Gitea servers). The default
`GITEA_TOKEN` is also sent to whatever Gitea server an ingest names, so anyone who can start an
ingest can receive it on a server they control.

## What Changes

- **Labeled repository tokens.** `knowledge token add <label> --github | --gitea <host> [--owner
  <owner>]` reads a token from a hidden prompt (or stdin) and stores it under the label, bound to a
  forge and host and optionally an owner. `knowledge token list` shows label, forge, host, owner,
  the last four characters and when it was added; never the token. `knowledge token remove
  <label>` deletes it. Re-adding a label replaces its token.
- **Where tokens live.** Each store serves the process that reads repositories. `ragd`'s store
  (a root-owned mode-600 file under `$SNAP_COMMON/ragd/`) serves the UI, REST and daemon-mode
  checks and refreshes. A per-user store (a file in `$SNAP_USER_COMMON`, with the same owner-only
  checks as `credentials.json`) serves direct mode, including `knowledge ingest --batch`, which
  always runs in the CLI. The token commands use `ragd`'s store when it is running and the
  per-user one otherwise; `--local` picks the per-user store explicitly.
- **Adding and removing tokens only through the unix socket.** The REST endpoints that add or
  remove a token refuse the loopback (browser) listener; listing is allowed on both. No response
  ever carries a token.
- **Choosing a token per repository ingest.** Batch YAML jobs (`token: <label>`), REST ingest
  entries (`token_label`) and the UI's repository ingest form accept a label. The label (never the
  token) is saved on the repository ingest, and its checks and refreshes use it.
  `knowledge token assign <base> <group-id> (<label> | none | --default)` changes it on an
  existing ingest without re-ingesting.
- **Host binding.** A labeled token is only sent to its forge's hosts and, when it has an owner,
  only for that owner's repositories. A mismatch is refused before any request.
- **Default tokens.** One stored GitHub and one Gitea token can be the default
  (`knowledge token default`); ingests without a label use it where its binding fits, and are read
  without a token otherwise, which is all a public repository needs. `none` always reads without
  one. **BREAKING:** `GITHUB_TOKEN` and `GITEA_TOKEN` are no longer read; a private repository
  needs a stored token, as the default or chosen for its ingest, and its access error says how.
- **Exports.** Token labels are removed from archived repository ingest records.

## Capabilities

### New Capabilities
- `repository-tokens`: storing labeled repository tokens, binding them to a forge, host and
  owner, choosing one per repository ingest, and the default tokens' scope.

### Modified Capabilities
- `rest-api-knowledge`: repository batch entries accept a token label and use the labeled or
  default token; new token and repository-ingest token endpoints.
- `knowledge-archive-format`: archives never carry token labels.
- `local-ui-app`: a token picker in the repository ingest form and the token shown per
  repository ingest.

## Impact

- `cmd/cli/basic/knowledge/`: new token store and resolver (`repo_tokens.go`), `repo.go`
  (`ListRepo` takes the resolved token), `refresh.go`, `batch.go`, `export.go` (strip the label),
  `sources.go` (`RepoGroup.TokenLabel`).
- `cmd/cli/basic/`: new `knowledge token` subcommands (direct and daemon), `--groups` listing.
- `internal/api/`: token endpoints, ingest and repo-preview token resolution, group token PATCH;
  `internal/apiclient/` client methods; `rest-api.yaml`.
- `ui/`: repository ingest form (token picker), base detail repository ingests (token column),
  API client.
- Docs: `docs/usage.md`, `docs/local-ui.md`, `docs/rest-api.md`.
