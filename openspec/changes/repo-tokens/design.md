# Design

## Context

Repository reads happen in two places: `ragd` (UI and REST ingests, repo preview, and checks and
refreshes started through the daemon) and the CLI in direct mode (`knowledge ingest --batch`,
which always runs locally, and every command when `ragd` is not running or `--debug` is set). Both
call `knowledge.ListRepo`, which reads `GITHUB_TOKEN` / `GITEA_TOKEN` from its own environment and
returns the token used to fetch each file. Repository ingests are stored as `RepoGroup` records,
which refresh already reads to list the repository again (`SpecForGroup`).

Existing secret handling sets the bar: the CLI's `credentials.json` is refused unless it is a
regular file owned by the user with no group or other access; Drive tokens are written atomically
with mode 600; `ragd` is authenticated by peer credentials on the unix socket (root or the access
group) and by a localhost token on the loopback listener used by the browser.

## Goals / Non-Goals

**Goals:**
- Several repository tokens at once, chosen per repository ingest; no token unless one is chosen.
- A token only ever reaches the host (and owner) it was added for.
- Tokens enter only through the CLI and never leave the store through the API or an archive.

**Non-Goals:**
- Encryption at rest or an OS keyring. `ragd` is a system service with no login session to unlock
  a keyring, and a key stored next to an encrypted file adds nothing over file permissions.
- GitHub Enterprise hosts (the GitHub API host is fixed today).
- Per-user tokens inside `ragd`: the daemon's store is shared by everyone allowed to use `ragd`,
  as its environment is today.

## Decisions

**One resolver, two stores.** A `TokenStore` (load, put, delete; JSON file of entries
`{label, forge, host, owner, token, added_at}`) is opened at `$SNAP_COMMON/ragd/repo-tokens.json`
by `ragd` and at `$SNAP_USER_COMMON/repo-tokens.json` by the CLI. Reads apply the credentials
file's checks (regular file, owner = current uid, no group/other bits). Writes go to a temp file
in the same directory with mode 600, then rename. A `RepoAuth` value resolves a `RepoSpec` plus an
optional label to a token: labeled → look up, check binding, return; unlabeled → the default rules.
`ListRepo` takes the resolved token instead of reading the environment, so ingest, preview, batch
and refresh all go through the same check. *Alternative:* a token-name-per-ingest pointing at
environment variables; rejected because any label could then name another secret (e.g.
`OPENSEARCH_PASSWORD`) and tokens would need a daemon restart to rotate.

**Binding checked before the first request.** Resolution parses the repository's host and owner
from the spec (`ParseGitHubSource` / `ParseGiteaSource`) and compares them to the entry: GitHub
entries are always host `github.com`; Gitea hosts compare lowercase `host[:port]`; owners compare
case-insensitively. File fetches use URLs built from the same listing (GitHub raw content host,
or the same Gitea host), and Go's HTTP client drops `Authorization` on a redirect to another host,
so the check on the spec covers every request.

**Default tokens, chosen by the user.** Each store can hold one default per forge (`defaults` in
the store file, set with `knowledge token default <label>`). An ingest without a label is read
with its forge's default where the default's binding fits, and without a token otherwise; `none`
records an ingest that is always read without one. Every ingest starts on the default, so one
change to the default changes the token many repositories use, with nothing to re-ingest. A
default is chosen among stored tokens, so setting it is allowed from the browser too; it never
widens where a token can be sent. Removing the default token clears the default.

**No environment tokens.** `GITHUB_TOKEN` and `GITEA_TOKEN` are not read at all. Not every repository needs a token, and an environment default
was a second, hidden way to choose one (an earlier draft bound `GITEA_TOKEN` to a
`repo.gitea.host` setting; dropping the variables removes the need). This is the breaking change:
a private repository that relied on an environment token fails until a stored token is chosen
for its ingest, and the access hint says how. The daemon's hard requirement that the default
token be set before a repository ingest is removed; public repositories work anonymously.
Anonymous GitHub API calls are limited to 60 an hour per address; each repository check lists
the repository with one or two API calls (files themselves come from raw.githubusercontent.com,
which the limit does not cover).

**Adding tokens: unix socket only.** `PUT`/`DELETE /1.0/repo-tokens/{label}` check
`transportFromRequest(r) == transportUnix` and return 403 otherwise. The CLI reads the token with
`term.ReadPassword` when stdin is a terminal, else one line from stdin (`--stdin` is implied), and
never takes it as an argument, so it stays out of shell history and `ps`.

**Command placement.** `knowledge token add|list|remove|assign`, appended after the existing
`knowledge` subcommands. They use the daemon when `daemonClient` returns one and `--local` is not
set; otherwise the per-user store. `assign` uses the daemon or direct OpenSearch like other
commands (`PATCH /1.0/knowledge/{name}/groups/{id}`), and checks the label exists in the store of
the mode it runs in. Batch ingest always resolves labels from the per-user store.

**Label on the group record.** `RepoGroup.TokenLabel` (`token_label,omitempty`). Re-ingesting the
same selection with a label sets it; without one keeps the existing label (as `RecordRepoGroup`
keeps `IngestedAt`), so a re-ingest from the UI does not silently drop a label. `assign` updates
the field in place. `token_label` is added to the fields `stripRecordScope` removes on export.

**UI.** `GET /1.0/repo-tokens` feeds a `<select>` in the repository ingest form ("Default" first,
then labels for the selected forge as `label — host (owner)`) and in a small modal opened from a
"Token" action on each repository ingest row. The batch preview shows a job's `token`. No input
ever accepts a token; the empty state names `rag-cli.rag k token add`.

## Risks / Trade-offs

- [The daemon store is shared] → everyone in the access group can ingest with any stored token;
  binding limits where it can be sent. Documented.
- [Two stores can disagree] → a label added to `ragd` is not visible to `--batch`. Errors name the
  store that was searched, and `token list --local` shows the per-user one.
- [Dropping the environment tokens breaks private repositories that used them] → the access hint
  says how to add and choose a stored token; called out in the usage docs.
- [Anonymous GitHub API limit (60 an hour)] → checking many public repositories at once can hit
  it; choosing a token for them raises the limit. Called out in the usage docs.
- [A token removed while an ingest still names it] → its next check fails with "label not found",
  keeping content (refresh failures already keep content); `assign` fixes it.
