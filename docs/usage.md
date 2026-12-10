# RAG Snap Usage Guide

> Prefer a browser to the terminal? `ragd` can serve a local web UI for chatting with your
> knowledge bases over an opt-in loopback listener. See the
> [Local web UI guide](local-ui.md) (`rag-cli.rag ui`).

`rag-cli.rag --version` prints the snap version and the commit the CLI was built from, for example
`rag-cli 0.0.9 (commit cd3ac8925556)`. Include it when reporting a problem.

## Services

`rag-cli` orchestrates three services. Only the first is mandatory for every command:

| Service | Provides | Default port |
|---|---|---|
| `opensearch.daemon` | the knowledge store — required by every `knowledge`, `chat` and `answer` command | 9200 |
| `rag-cli.tika-server` | text extraction — required to ingest anything other than plain text | 9998 |
| `rag-cli.ragd` | the optional REST API and web UI | unix socket |

Check them all at once with `rag-cli.rag status`, which reports reachability rather than just
process state.

### Enabling the services at boot

Both the Tika and `ragd` daemons ship as `install-mode: disable`, and the OpenSearch snap does the
same. That means snapd creates their systemd units but never enables them, so **a freshly installed
machine comes back from every reboot with all services down** until they are enabled once:

```bash
sudo snap start --enable opensearch
sudo snap start --enable rag-cli.tika-server
sudo snap start --enable rag-cli.ragd      # only if you use the REST API or web UI
```

Verify — both columns must read `enabled active`:

```bash
snap services | grep -E 'opensearch|rag-cli'
```

```
opensearch.daemon     enabled  active  -
rag-cli.tika-server   enabled  active  -
rag-cli.ragd          enabled  active  -
```

This is a one-time operation per machine. It survives reboots and snap refreshes: `install-mode`
applies only to a service being installed for the first time, never to a refresh of one that is
already enabled.

> **`snap enable` is not the command you want.** `snap enable <snap>` controls whether the whole
> snap is available at all, and reports `already enabled` when it has nothing to do — it does not
> touch service startup. Likewise, plain `snap start <service>` starts the service *for the current
> boot only* and leaves the `Startup` column at `disabled`, so the service disappears again at the
> next reboot. Only `snap start --enable` changes boot behaviour.

### Restarting after an unclean shutdown

If the services are not enabled at boot (see above), or the VM was powered off hard, bring the
stack up in dependency order and wait for each one:

```bash
# 1. The knowledge store. Needs 30-90s before it answers, even though snap start returns at once.
sudo snap start opensearch
curl -sk -u "$OPENSEARCH_USERNAME:$OPENSEARCH_PASSWORD" \
  https://localhost:9200/_cluster/health | jq .status

# 2. Text extraction.
sudo snap start rag-cli.tika-server
curl -s localhost:9998/tika

# 3. The REST API, if you use it.
sudo snap start rag-cli.ragd

# 4. Confirm the CLI can reach all three.
rag-cli.rag status
```

Boot ordering between snaps cannot be declared — snapcraft's `after:`/`before:` only order services
*within* a single snap, so at boot systemd starts all of them in parallel. `ragd` will therefore be
listening well before OpenSearch is green. This is harmless, because both the CLI and `ragd` connect
per request rather than at startup, but a query issued in the first minute after a reboot can fail
with a connection error. Treat `rag-cli.rag status` as the readiness gate.

## Knowledge base management

The `knowledge` command (alias `k`) manages the OpenSearch-backed knowledge bases used for
Retrieval-Augmented Generation. A **knowledge base** holds chunked, vector-embedded documents.
You can maintain multiple independent bases and search across them.

**How a base is stored.** Each base has a stable name in OpenSearch, the alias
`rag-snap-context-<name>`, which points at one *generation* index,
`rag-snap-gen-<name>-<timestamp>`, holding the content. Search, ingest and export use the name;
the generation behind it can be rebuilt and swapped in one step without the base ever being empty.
Bases created before v1 are concrete `rag-snap-context-<name>` indexes and are listed as
**legacy**. A legacy base can only be deleted; everything else (search, chat, ingest, forget,
labels, export, import) fails with `delete '<name>' with 'knowledge delete <name>' and re-create
it`, and creating a base with a legacy base's name is refused until it is deleted. See
[Upgrading to v1 knowledge storage](../INSTALL.md#upgrading-to-v1-knowledge-storage).

<a id="read-only-bases"></a>
**Read-only bases.** A base can be read-only. A read-only base is maintained by the feature
that owns it, which replaces its content as a whole: today, a [Drive subscription](#knowledge-subscription).
You cannot mark a base read-only yourself; no command sets it. For a read-only base:

| Still works | Refused |
|---|---|
| `knowledge search`, `chat`, `answer` | `knowledge ingest` (single and `--batch`), including `--force` re-ingest |
| `knowledge list`, `knowledge metadata` | `knowledge forget` |
| `knowledge label <name>` (show) | `knowledge label <name> <label>` (set) |
| `knowledge export` | `knowledge delete` |
| | `knowledge import` into the base, with or without `--force` |
| | `knowledge verify`, `knowledge review-interval <name> <days>` |
| | `knowledge check`, `knowledge refresh` |

A refused command changes nothing and fails with:

```
Error: knowledge base 'docs' is read-only: it can be searched, used in chat and exported, but its sources, labels and the base itself cannot be changed or deleted
```

When the CLI talks to `ragd`, the same message is prefixed with `ragd: `, and the REST API
answers `409 Conflict` with that message. OpenSearch also rejects document writes sent directly to a
read-only base's index, so the content cannot be changed by going around `rag-cli`.

### Prerequisites

The OpenSearch snap must be running and reachable. Run `rag-cli.rag status` to verify connectivity before
using any `knowledge` sub-command. If it is unreachable after a reboot, see [Services](#services) —
the daemons are not enabled at boot until you enable them once.

---

### Sub-commands at a glance

| Command | Description |
|---|---|
| `knowledge init` | Create ingest/search pipelines and the shared index template |
| `knowledge models` | List the engine's registered models, their state and memory use |
| `knowledge models prune` | Undeploy and delete models the engine no longer uses |
| `knowledge models remove <id>` | Undeploy and delete one model |
| `knowledge list` | List knowledge bases (indexes) |
| `knowledge list --sources` | List ingested source documents |
| `knowledge create <name>` | Create a new knowledge base |
| `knowledge label <name> [<label>]` | Show or set a knowledge base's default label |
| `knowledge ingest <name> <source-id>` | Ingest a document into a knowledge base |
| `knowledge ingest <name> <source-id> --format rfp` | Ingest a CSV of previous RFP question/answer pairs, one chunk per row |
| `knowledge ingest --batch <config.yaml>` | Ingest multiple documents from a YAML config file |
| `knowledge search <query>` | Semantic + lexical search across one or more bases |
| `knowledge metadata <name> <source-id>` | Show metadata for an ingested source |
| `knowledge forget <name> <source-id>` | Remove a source and all its chunks (`--group <id>`: a whole repository ingest) |
| `knowledge delete <name>` | Delete an entire knowledge base |
| `knowledge export <name>` | Back up a knowledge base to a directory or `.tar.gz` archive |
| `knowledge import [name]` | Restore a knowledge base from a local export or a Google Drive folder/file |
| `knowledge subscription list` | List Drive subscriptions (alias `sub`) |
| `knowledge subscription add <folder-url> <archive>` | Keep a read-only base in step with an archive in a Drive folder |
| `knowledge subscription check [name]` | Check subscriptions for newer archives |
| `knowledge subscription sync <name>` | Replace a subscribed base with the newest archive |
| `knowledge subscription remove <name>` | Remove a subscription and delete its base |
| `knowledge verify <name> <source-id>...` | Mark uploaded files as checked and still right, restarting their review clock |
| `knowledge review-interval <name> [<days>]` | Show or set how often a base's sources are reviewed (`--clear` for the default) |
| `knowledge check <name>` | Check URL and repository sources for changes at their origin |
| `knowledge refresh <name>` | Re-ingest what changed at the origin, add new repository files, remove deleted ones |
| `knowledge list <name> --groups` | List a base's repository ingests, their IDs and tokens |
| `knowledge token add <label> --github\|--gitea <host>` | Store a repository token under a label, bound to where it may be sent |
| `knowledge token list` / `remove <label>` | List tokens (never their values) / remove one |
| `knowledge token assign <name> <group-id> <label>` | Choose the token a repository ingest is checked and refreshed with |
| `knowledge token default <label>` | Make a token the default for its forge (GitHub or Gitea) |

---

### Typical workflow

```
1. knowledge init          # once per OpenSearch cluster
2. knowledge create <name> # once per topic / project
3. knowledge ingest …          # repeat for each document
4. knowledge ingest --batch <yaml>  # or ingest many at once from a YAML file
5. knowledge search …      # ad-hoc or used by chat
6. knowledge forget …      # when a source is outdated
7. knowledge delete …      # when a whole base is no longer needed
8. knowledge export …      # back up a base before migration or deletion
9. knowledge import …      # restore a base from a backup
```

---

### `knowledge init`

Registers the ML models and creates the ingest and search pipelines that every knowledge base
relies on. Run this **once** after the snap is installed or after OpenSearch is reset.

```
rag-cli.rag knowledge init
```

The embedding and re-ranking models are fixed. Re-running is safe: an already-registered model is
reused (nothing is re-downloaded or deployed twice) and the pipelines are rewired to it — which is
how you recover after OpenSearch is reset. See `knowledge models` to check what is deployed.

**Example**

```bash
rag-cli.rag knowledge init
```

It reports the model IDs it resolved as soon as it has them — so a failure in a later step still
tells you what was registered. When the `ragd` daemon is running it also writes them to the
package configuration for you:

```
Embedding model ID: d13rX58Bao98vwZu4-qa
  Saved to the package configuration (knowledge.model.embedding).
Rerank model ID: el3sX58Bao98vwZuduqL
  Saved to the package configuration (knowledge.model.rerank).
```

Without the daemon (or if the daemon could not write the configuration), it prints the command to
run instead: `sudo rag-cli.rag set --package knowledge.model.embedding="<id>"`.

Init also removes generation indexes that no knowledge base uses, with their source records.
These are left behind when a rebuild of a base (for example a forced import) is interrupted
before it finishes cleaning up. A generation that a rebuild is still working on is locked and
kept; a lock older than one hour is treated as abandoned. When run directly, init lists what it
removed:

```
Removed 1 unused generation index(es) left by an interrupted rebuild: rag-snap-gen-docs-1763496000000
```

When `ragd` runs the init, the same list goes to the daemon log (`sudo snap logs rag-cli.ragd`).

---

### `knowledge models`

List the models registered in the engine's model group, with their deployment state, size, and the
role they serve.

```
rag-cli.rag knowledge models
rag-cli.rag knowledge models prune [--yes]
rag-cli.rag knowledge models remove <model_id> [--force]
```

A **deployed** model is held in memory on every ML worker node whether or not the engine still
refers to it, and nothing removes one implicitly. Strays appear when an init is interrupted and
re-run inside the model index's refresh window, when two inits run at once, or when the model
version the engine targets changes — `init` reuses only an exact name-and-version match, so the
previous model is left deployed.

| Flag | Short | Default | Description |
|---|---|---|---|
| `--yes` (prune) | `-y` | `false` | Skip the confirmation prompt |
| `--force` (remove) | `-f` | `false` | Remove a model the engine currently uses |

`prune` removes every model no configuration key points at; the embedding and rerank models in use
are never touched. `remove` refuses an in-use model unless `--force` is given — after that, ingest
and search fail until `knowledge init` runs again.

**Example**

```bash
rag-cli.rag knowledge models
```

```
MODEL ID                 NAME                                                 VERSION    STATE      SIZE       IN USE
d13rX58Bao98vwZu4-qa     huggingface/sentence-transformers/msmarco-distil…     1.0.2      DEPLOYED   253.6 MB   embedding
el3sX58Bao98vwZuduqL     huggingface/cross-encoders/ms-marco-MiniLM-L-12-v2    1.0.2      DEPLOYED   127.2 MB   rerank
csgcXJ8BFkzJBtapkxyO     huggingface/sentence-transformers/msmarco-distil…     1.0.2      DEPLOYED   253.6 MB   -

1 unused model(s) are deployed, holding about 253.6 MB per worker node.
Run 'knowledge models prune' to undeploy and delete them.
```

---

### `knowledge list`

List all knowledge bases, or list the source documents within a base.

```
rag-cli.rag knowledge list [index_name] [--sources | --groups]
```

| Flag | Short | Default | Description |
|---|---|---|---|
| `--sources` | `-s` | `false` | List ingested sources instead of indexes |
| `--groups` | | `false` | List a base's repository ingests (needs a base name); their IDs scope [`knowledge check` and `knowledge refresh`](#knowledge-check-and-knowledge-refresh) |

**Example — list all knowledge bases**

```bash
$ rag-cli.rag knowledge list

KNOWLEDGE BASE                 HEALTH     STATUS     DOCS         SIZE       SOURCES
docs                           green      open       142          4.3mb      12/14 fresh, 1 aging, 1 stale
maas (subscribed)              green      open       2554         29.9mb     -
wiki-rag                       green      open       318          9.1mb      3/3 fresh
```

`HEALTH` is OpenSearch's index health. `SOURCES` is the [source health](#source-health) of the
base: how many of its sources are fresh, then any aging, stale or failed (`error`) ones. It is `-`
for a subscribed or legacy base.

A base created before v1 is shown as `<name> (legacy)`, followed by a reminder to delete and
re-create it. A [subscribed base](#knowledge-subscription) is shown as `<name> (subscribed)`, or
`(subscribed, syncing)` / `(subscribed, sync failed)` while a sync runs or after one failed.

**Example — list sources within a specific base**

```bash
$ rag-cli.rag knowledge list docs --sources
SOURCE ID                                          KNOWLEDGE BASE                 LABEL            ORIGIN   STATUS       CHUNKS   LAST CHECKED         LAST CHANGED         HEALTH                   CHECK
snap-docs                                          docs                           canonical        upload   completed    142      2026-11-18 10:02:40  2026-11-02 09:14:03  fresh (21d)              -
```

**Example — list sources across all bases**

```bash
$ rag-cli.rag knowledge list --sources
SOURCE ID                                          KNOWLEDGE BASE                 LABEL            ORIGIN   STATUS       CHUNKS   LAST CHECKED         LAST CHANGED         HEALTH                   CHECK
snap-docs                                          docs                           canonical        upload   completed    142      2026-11-18 10:02:40  2026-11-02 09:14:03  fresh (21d)              -
rag-wiki                                           wiki-rag                       canonical        url      completed    318      2026-11-17 14:22:10  2026-11-17 14:22:10  update available (6d)    update available
```

`ORIGIN` is where the content came from (`upload`, `url`, `github` or `gitea`). `LAST CHECKED` is
when the source was last read from its origin; `LAST CHANGED` is when its content last changed. A
forced re-ingest of unchanged content moves only `LAST CHECKED`. `HEALTH` is the source's
[health state](#source-health) and its age in days (`-` while it is being ingested and in a
subscribed base). `CHECK` is the last [check](#knowledge-check-and-knowledge-refresh) against the
origin: `up to date`, `update available`, `removed upstream`, `check failed`, or `-` if never
checked (uploaded files are never checked). Times are UTC.

**Example — list a base's repository ingests**

```bash
$ rag-cli.rag knowledge list docs --groups
ID               REPOSITORY                               BRANCH         PATH             EXTENSIONS     FILES  LAST CHECK
dc28e8734f15bc83 canonical/lxd                            main           doc/             .md,.rst       120    2026-11-24 02:51:21 (1 new file upstream)
```

---

### `knowledge create`

Create a new, empty knowledge base index.

```
rag-cli.rag knowledge create <knowledge_base_name> [--label <label>]
```

| Flag | Short | Default | Description |
|---|---|---|---|
| `--label` | `-l` | _(convention)_ | Default knowledge label for sources ingested into this base |

The name must be a short identifier (letters, numbers, hyphens). It becomes the base's alias,
`rag-snap-context-<name>`, created together with the first generation index that holds its
content. Creating a base that already exists is a no-op.

Without `--label`, the base's default label follows the naming convention: `upstream` when the
name contains "upstream", otherwise `canonical`.

**Example**

```bash
$ rag-cli.rag knowledge create docs
Knowledge base 'docs' created successfully.

$ rag-cli.rag knowledge create partner-docs --label partner
Knowledge base 'partner-docs' created successfully.
```

---

### `knowledge label`

Show or set a knowledge base's **default knowledge label**. Every ingested source carries exactly
one label; it is stamped onto the source's metadata and onto every chunk, and retrieved chunks are
tagged with it (uppercased, e.g. `[PARTNER]`) in search results and in the context sent to the LLM.

Labels have **no built-in meaning** — they are plain markers you define. To make the LLM prefer
one label over another, reference the tags in your system prompts (see the `prompt` command and
its named variants). The built-in default prompts already prioritise the default label set:
`[CANONICAL]` > `[KAPA-CANONICAL]` > `[UPSTREAM]`.

```
rag-cli.rag knowledge label <knowledge_base_name> [<label>] [--apply-to-existing]
```

| Flag | Default | Description |
|---|---|---|
| `--apply-to-existing` | `false` | Also stamp the new label onto already-ingested chunks and sources **that have no label yet**. Sources ingested with an explicit `--label` are never overwritten. |

With no `<label>` argument the effective default is printed, together with whether it is stored or
derived from the naming convention. Setting a label affects future ingests only, unless
`--apply-to-existing` is given.

**Example**

```bash
$ rag-cli.rag knowledge label docs
Default label: canonical (derived from the base name (not stored))

$ rag-cli.rag knowledge label docs internal --apply-to-existing
Default label of 'docs' set to 'internal'.
Labeled 142 existing chunk(s) that had no label.
```

Labels must be lowercase letters, digits, and hyphens, starting with a letter or digit, at most
32 characters.

---

### `knowledge ingest`

Ingest a document into a knowledge base. The document is parsed, converted to Markdown, split into
overlapping chunks, embedded, and stored in OpenSearch. Provide the document either as a local file
or a URL.

```
rag-cli.rag knowledge ingest <knowledge_base_name> <source_id> (--file <path> | --url <url>)
```

| Flag | Short | Required | Description |
|---|---|---|---|
| `--file` | `-f` | one of three | Local file path (PDF, HTML, plain text, …) |
| `--url` | `-u` | one of three | URL of a static HTML page to fetch and extract |
| `--batch` | `-B` | one of three | YAML batch config file — ingest multiple documents at once |
| `--format` | | No | Input format. Use `rfp` to ingest a CSV of question/answer/source rows (requires `--file`). Default auto-detects via Tika. |
| `--label` | `-l` | No | Knowledge label for this source. Defaults to the base's default label (see `knowledge label`). Not allowed with `--batch` — set per-job `label:` fields in the YAML instead. |
| `--force` | | No | Re-ingest the source even if it is already recorded as `completed`. The source's existing chunks are removed before re-indexing, so a forced re-ingest **replaces** the source rather than leaving duplicate chunks behind. |

`<source_id>` is a human-readable identifier you choose (e.g. `snap-docs`, `rag-wiki`). It is used
to reference the source in `metadata`, `forget`, and search results. It must be unique within the
knowledge base; different bases can use the same ID independently. Ingesting an ID the base already
holds is refused unless you pass `--force`.

Each source records its origin: an uploaded file (`--file`) is recorded as `upload` with its file
name, a page (`--url`) as `url` with the URL. See [`knowledge metadata`](#knowledge-metadata).

**Example — ingest a local PDF**

```bash
$ rag-cli.rag knowledge ingest docs snap-docs --file ~/Downloads/snapcraft-docs.pdf
Ingested source 'snap-docs' into knowledge base 'docs'
```

**Example — ingest a web page**

```bash
$ rag-cli.rag knowledge ingest wiki-rag rag-wiki \
    --url https://en.wikipedia.org/wiki/Retrieval-augmented_generation
Ingested source 'rag-wiki' into knowledge base 'wiki-rag'
```

> **Note on JavaScript-heavy pages:** `--url` fetches and extracts static HTML. Pages that render
> their content entirely in JavaScript (SPAs) will produce an error with a suggestion to save the
> rendered page locally and use `--file` instead.

---

### `knowledge ingest --format rfp`

Ingest a CSV of previous RFP/RFI question-and-answer pairs. Each row becomes its own chunk that
keeps the question and answer together, so a search for a similar future question retrieves the
matching answer as a single unit — instead of the chunker splitting the question and answer apart
or mixing unrelated rows into one chunk.

```
rag-cli.rag knowledge ingest <knowledge_base_name> <source_id> --file <path.csv> --format rfp
```

#### CSV layout

The first row is treated as a header and skipped. Columns are read positionally:

| Column | Content |
|---|---|
| A | Question |
| B | Answer |
| C | Source / reference (optional — e.g. the original document the answer came from) |

Extra columns are ignored. Rows where both the question and answer are empty are skipped.

#### Chunking behaviour

Each row is rendered as a single chunk:

```
Question: <question text>

Answer: <answer text>

Reference: <source>
```

(the `Reference:` line is omitted if column C is empty). If the rendered chunk exceeds the default
chunk size, the answer is split into multiple chunks, with the `Question:` and `Reference:` lines
repeated on every segment so each chunk remains self-contained and embeddings stay anchored to the
original question. No overlap is applied between chunks — `knowledge metadata` reports
`overlap=0` for sources ingested this way.

**Example**

```bash
$ rag-cli.rag knowledge ingest sales master-rfp --file MasterRFP.csv --format rfp
Ingested source 'master-rfp' into knowledge base 'sales'
```

`--format rfp` requires `--file` (CSV input); it cannot be combined with `--url` or `--batch`.

---

### `knowledge ingest --batch`

Ingest multiple documents in a single command using a YAML configuration file. Each job is
processed sequentially; a failure on one job is reported and skipped — the remaining jobs
continue.

Supported job types: local files, static web pages, GitHub repositories, and Gitea (Opendev)
repositories. Repository jobs walk the entire tree and ingest every file that matches the
configured extensions and optional path filter.

> **Tip:** the [local web UI](local-ui.md) can build this manifest visually (with a per-repository
> file preview), run it directly, or download it for use with this command.

```
rag-cli.rag knowledge ingest --batch <config.yaml> [--force]
```

| Flag | Default | Description |
|---|---|---|
| `--force` | `false` | Re-ingest sources that are already present in the knowledge base. By default, any source whose `source_id` is already recorded with status `completed` is skipped silently. Pass `--force` to override this and re-ingest regardless — the existing chunks are removed first, so the source is replaced rather than duplicated. |

> **Default deduplication behaviour:** Each source is identified by its `source_id` (the file path,
> URL, or repo-qualified path for repository jobs) within its target knowledge base. On every run the
> system checks whether that ID is already marked as `completed` in that base. If it is, the source is skipped and a message
> is printed. This makes repeated runs of the same batch file safe — only new or previously-failed
> sources are ingested. Use `--force` when you want to refresh content that has changed since the
> last ingest.

> **Source IDs are per knowledge base.** The same ID can exist in several bases, and `forget` or a
> forced re-ingest in one base never touches another. Repository jobs qualify each file with its
> repository (`owner/repo/<path>` for `github-repo`, `host/owner/repo/<path>` for `gitea-repo`), so
> that `README.md` from two repositories ingested into one base does not collapse onto one ID.

> **Repository groups.** A repository job also records a *repository group*: the repository, the
> branch that was actually read (the default branch when `branch` is omitted), the path filter and
> the extensions. Every file it ingests references the group, and records its git blob hash as its
> version, so a later refresh can tell which files changed. Running the same job again updates the
> same group.

#### YAML schema

```yaml
version: "1.0"
jobs:
  - type: file | url | github-repo | gitea-repo
    source: <path, URL, or repo identifier>
    name: <source_id>         # optional; defaults to filename or path within the repo
    target_kb: <name>         # optional; defaults to "default"
    branch: <branch-name>     # github-repo / gitea-repo only — defaults to the repo's default branch
    path: <subdir>            # github-repo / gitea-repo only — restrict to a subdirectory
    extensions:               # github-repo / gitea-repo only — file extensions to include
      - .md
      - .txt
    label: <label>            # optional; knowledge label for the job's sources
```

| Field | Applies to | Required | Description |
|---|---|---|---|
| `type` | all | Yes | Job type: `file`, `url`, `github-repo`, or `gitea-repo` |
| `source` | all | Yes | For `file`: absolute or relative path. For `url`: `https://` URL. For `github-repo`: `"owner/repo"` or `"https://github.com/owner/repo"`. For `gitea-repo`: full URL `"https://{host}/{owner}/{repo}"`. |
| `name` | all | No | Source identifier used in `metadata`, `forget`, and search results. Defaults to the filename (for `file`/`url`) or the repo-qualified path — `owner/repo/<path>`, `host/owner/repo/<path>` for Gitea — for repository jobs. Must be unique within the target knowledge base. |
| `target_kb` | all | No | Knowledge base name. Defaults to `default`. The base must already exist (`knowledge create`). |
| `branch` | repo types | No | Branch to read from. Defaults to the repository's default branch. |
| `path` | repo types | No | Restrict ingestion to files under this subdirectory (e.g. `docs/`). Omit to process the entire repository. |
| `extensions` | repo types | Yes* | List of file extensions to ingest (e.g. `.md`, `.rst`, `.txt`). At least one extension is required — files that do not match are skipped. |
| `label` | all | No | Knowledge label stamped onto the job's sources and chunks. Defaults to the target base's default label (see `knowledge label`). |

**Example config — all four job types**

```yaml
version: "1.0"
jobs:
  # Local file
  - type: file
    source: "/home/user/docs/api-reference.pdf"
    name: "api-reference"
    target_kb: "project-docs"

  # Static web page
  - type: url
    source: "https://example.com/blog/release-notes"
    name: "release-notes"
    target_kb: "project-docs"

  # GitHub repository — ingest only Markdown files under the docs/ subdirectory
  # from a specific branch; a private one needs a token (see below)
  - type: github-repo
    source: "https://github.com/canonical/snapcraft"
    branch: "main"
    path: "docs/"
    extensions:
      - .md
    target_kb: "project-docs"

  # A private repository read with a stored token (`knowledge token add canonical …`)
  - type: github-repo
    source: "canonical/maas-bot"
    extensions:
      - .md
    token: "canonical"
    target_kb: "project-docs"

  # Gitea / Opendev repository — ingest reStructuredText and Markdown files
  # from the entire default branch; a private one needs a token (see below)
  - type: gitea-repo
    source: "https://opendev.org/openstack/nova"
    path: "doc/source/"
    extensions:
      - .rst
      - .md
    target_kb: "openstack-docs"
```

**Example — run a batch**

```bash
$ rag-cli.rag knowledge ingest --batch ~/docs/batch.yaml

Found 4 jobs in batch file version 1.0
[1/4] Processing: /home/user/docs/api-reference.pdf
✅ Success: /home/user/docs/api-reference.pdf
[2/4] Processing: https://example.com/blog/release-notes
✅ Success: https://example.com/blog/release-notes
[3/4] Processing: https://github.com/canonical/snapcraft
Found 42 files in canonical/snapcraft
  [1/42] docs/explanation/bases.md
  [2/42] docs/explanation/architectures.md
  …
✅ Success: https://github.com/canonical/snapcraft
[4/4] Processing: https://opendev.org/openstack/nova
Found 118 files in openstack/nova
  [1/118] doc/source/install/index.rst
  …
✅ Success: https://opendev.org/openstack/nova
```

> **Note on errors:** A failed job prints the reason and moves on to the next job. Run
> `knowledge list --sources` after the batch to verify which sources were successfully indexed.

> **Note on authentication:** A job with `token: <label>` is read with that stored token (see
> [`knowledge token`](#knowledge-token)). A batch always runs in the CLI, so the label must be in
> your own store (`knowledge token add --local …`), not only in `ragd`'s. A job without `token`
> is read without a token, which is all a public repository needs (a token does raise GitHub's
> API rate limit).

> **Note on URLs:** The same restriction as `knowledge ingest --url` applies — pages that require
> JavaScript to render will fail. Save the rendered HTML locally and use `type: file` instead.

---

### `knowledge search`

Run a hybrid semantic + lexical search across one or more knowledge bases.

```
rag-cli.rag knowledge search <query> [--bases <name,...>] [--top <k>] [--kapa-groups <id,...>] [--show-similar]
```

| Flag | Short | Default | Description |
|---|---|---|---|
| `--bases` | `-b` | `default` | Comma-separated list of knowledge base names to search |
| `--top` | `-k` | `10` | Maximum number of results, in total across all searched bases. kapa.ai adds up to as many again |
| `--kapa-groups` | | | Comma-separated kapa.ai source group **ids** to search as well (see [`/use-kapa`](#use-kapa)) |
| `--show-similar` | | off | Also show the similar results that don't match the query |

With `--kapa-groups`, kapa.ai results (index `kapa-canonical`, tag `[KAPA-CANONICAL]`) are listed
after the local ones. They always count as matches: kapa.ai has already picked them as relevant,
so they are never hidden as similar results. kapa.ai is searched only for the groups you name; if
it is not configured or its request fails, a `Warning:` line says so and the local results are
still shown. The same works the other way: if the local search fails but kapa.ai answers, the
kapa.ai results are shown with a warning. The command fails only when no source returned results.
A base with stale, update-available or failed sources, or a Drive base that is syncing, also gets
a [warning line](#warnings-where-bases-are-used) before the results.

Search always finds the chunks *nearest* to your query, even for a term that appears nowhere in
your bases, so each result is checked against the reranker: a result **matches** when its
relevance score is above 0, meaning the reranker judges it relevant to the query. Only matching
results are shown. The others are **similar results**: the command says how many there are and
hides them unless you pass `--show-similar`, which lists them after the matches under a
separator. The total then follows them and says how it splits, e.g.
`Total: 10 results (4 matching, 6 similar)`.

**Example: search the default base**

```bash
$ rag-cli.rag knowledge search "how does vector search work"

--- Result 1 (score: 7.4120, index: rag-snap-context-default) [CANONICAL] ---
  Source: rag-wiki
  Date:   2025-06-02T14:22:10Z
  Vector search (also called semantic search) finds documents by comparing high-dimensional …

Total: 4 results

6 similar results don't match the query. Use --show-similar to show them.
```

**Example: a term that isn't in the base**

```bash
$ rag-cli.rag knowledge search kafka
No results match "kafka".

10 similar results don't match the query. Use --show-similar to show them.
```

**Example: search across multiple bases**

```bash
$ rag-cli.rag knowledge search "snap confinement" --bases docs,wiki-rag --top 5
```

`--top 5` returns the best 5 results across both bases, not 5 from each. To see more, raise
`--top`.

---

### `knowledge metadata`

Show the stored metadata record for a specific ingested source.

```
rag-cli.rag knowledge metadata <knowledge_base_name> <source_id>
```

**Example — a file from a GitHub repository**

```bash
$ rag-cli.rag knowledge metadata docs canonical/lxd/doc/howto/instances_create.md
Source ID:      canonical/lxd/doc/howto/instances_create.md
Knowledge base: docs
Status:         completed
Origin:         github canonical/lxd:doc/howto/instances_create.md
Version:        e69de29bb2d1d6434b8b29ae775ad8c2e48c5391
Group:          5d41402abc4b2a76
File name:      instances_create.md
Content type:   text/markdown; charset=UTF-8
Content length: 18432 bytes
Label:          canonical
Checksum:       3f2a…
Chunks:         14 (size=1000, overlap=200)
Ingested at:    2026-11-02 09:14:03
Last checked:   2026-11-18 10:02:40
Last changed:   2026-11-02 09:14:03
Updated at:     2026-11-18 10:02:41
Last verified:  never
Review:         every 30 days (default)
Health:         fresh, 21 days old, due for review on 2026-12-02
Description:    -
```

| Field | Meaning |
|---|---|
| `Origin` | Where the content came from: `upload` and the file name, `url` and the URL, or `github`/`gitea` and `<repository>:<path>` (the repository is `owner/repo`, or `host/owner/repo` for Gitea). |
| `Version` | The origin's own version marker, when it has one: the git blob hash of a repository file. |
| `Group` | The repository group the file was ingested with (see [batch ingestion](#knowledge-ingest---batch)). |
| `Ingested at` | When the source first entered the base. A forced re-ingest keeps it. |
| `Last checked` | When the source was last read from its origin. |
| `Last changed` | When its content last changed. A forced re-ingest with identical content leaves it unchanged. |
| `Last verified` | When someone last confirmed the source is still correct with [`knowledge verify`](#knowledge-verify) (or "Looks good" in the UI), or when a check last found it unchanged; `never` until then. Only the time is recorded. |
| `Review` | The base's [review interval](#knowledge-review-interval): its own (`this base`) or `knowledge.review.days` (`default`). |
| `Health` | The source's [health state](#source-health), its age, and when it is or was due for review. Not shown while the source is being ingested or for a subscribed base. |
| `Check result` | The last [check or refresh](#knowledge-check-and-knowledge-refresh) against the origin and when it ran, with the error if the last attempt failed. Shown once a URL or repository source has been checked. |
| `Description` | A short description of the source and whether it was written by hand or generated. Always empty for now. |

`Last verified` and `Description` survive a forced re-ingest. For an uploaded file or a URL,
`Version` and `Group` are not shown. Times are UTC.

---

### `knowledge forget`

Remove a single source document and all its chunks from a knowledge base. The source metadata
record is also deleted. Use this to replace outdated content: forget the old source, then ingest
the updated file under the same `source_id`. Refused for a [read-only base](#read-only-bases).

```
rag-cli.rag knowledge forget <knowledge_base_name> <source_id>
rag-cli.rag knowledge forget <knowledge_base_name> --group <group-id>
```

With `--group`, it forgets a whole repository ingest (its ID from `knowledge list <base>
--groups`): every file ingested from it, their chunks and the ingest itself, so checks and
refreshes no longer read the repository. Forgetting a single file of a repository is undone by
the next refresh, which adds it back.

**Example**

```bash
$ rag-cli.rag knowledge forget docs snap-docs
Deleted 89 chunks and metadata for source 'snap-docs' from knowledge base 'docs'
```

**Refresh a source with updated content**

```bash
rag-cli.rag knowledge forget docs snap-docs
rag-cli.rag knowledge ingest docs snap-docs --file ~/Downloads/snapcraft-docs-v2.pdf
```

---

### `knowledge export`

Back up a knowledge base — all document chunks (with their pre-computed embeddings), its source
records and its settings — to a local directory or a compressed `.tar.gz` archive.
The export uses [elasticdump](https://github.com/ElasticTools/elasticdump) bundled in the snap and
preserves the embeddings so that an import requires no re-embedding.

```
rag-cli.rag knowledge export <knowledge_base_name> [--output <path>] [--compress]
```

| Flag | Short | Default | Description |
|---|---|---|---|
| `--output` | `-o` | `./<name>-export` | Output directory (or archive base name when used with `--compress`) |
| `--compress` | `-c` | `false` | Produce a `.tar.gz` archive and remove the intermediate directory |

The output directory (or archive) contains three files (archive format version 2):

| File | Contents |
|---|---|
| `data.json` | All document chunks with embeddings (NDJSON, elasticdump format) |
| `sources.json` | Source records and repository groups, one JSON object per line: origin, freshness, verification and description fields, without the name of the base they came from |
| `manifest.json` | Format version, knowledge base name, export time, source and chunk counts, the embedding model that produced the vectors, and the base's settings |

```json
{
  "version": "2",
  "kb_name": "project-docs",
  "index_name": "rag-snap-context-project-docs",
  "exported_at": "2026-11-18 10:00:00",
  "source_count": 3,
  "chunk_count": 228,
  "embedding_model": {
    "name": "huggingface/sentence-transformers/msmarco-distilbert-base-tas-b",
    "version": "1.0.2"
  },
  "settings": {
    "default_label": "canonical"
  }
}
```

The manifest is written last: a missing `manifest.json` marks an incomplete export, and
`knowledge import` rejects it. The export reads one consistent snapshot of the base, even if the
base is being replaced at the same time. Archives from releases before v1 (format version 1,
with a `mapping.json`) cannot be imported; see [Archive checks](#archive-checks).

**Example — export to a directory**

```bash
$ rag-cli.rag knowledge export project-docs
Exporting document data to ./project-docs-export/data.json...
Exporting source metadata to ./project-docs-export/sources.json...

Export complete.
  Sources:  3
  Chunks:   228
  Location: ./project-docs-export
```

**Example — export to a compressed archive**

```bash
$ rag-cli.rag knowledge export project-docs --compress
Exporting document data to ./project-docs-export/data.json...
Exporting source metadata to ./project-docs-export/sources.json...
Compressing to ./project-docs-export.tar.gz...

Export complete.
  Sources:  3
  Chunks:   228
  Location: ./project-docs-export.tar.gz
```

**Example — custom output path**

```bash
rag-cli.rag knowledge export project-docs --output /mnt/backups/project-docs --compress
# → /mnt/backups/project-docs.tar.gz
```

---

### `knowledge import`

Restore a knowledge base from an export produced by `knowledge export`. Pre-computed embeddings
are imported as-is — no re-embedding step is needed and no ML models need to be running during
import. The archive's default label is applied to the base.

**Import replaces, it does not merge.** After an import the base holds exactly the archive's
sources and chunks:

- **New base** — it is created with the archive's content.
- **Existing base with content** — refused unless you pass `--force`. With `--force`, the archive
  is loaded next to the current content and the base switches to it in one step once it is
  complete. Sources the base has but the archive lacks are gone afterwards. Until the switch,
  searches and chat keep using the previous content; if the import fails or is interrupted, the
  base is left exactly as it was.
- **Existing empty base** (for example one just made with `knowledge create`) — filled without
  `--force`.
- **[Read-only base](#read-only-bases)** — refused, with or without `--force`.

Only one import (or other rebuild) of a base runs at a time; a second one is refused with a
message naming the process that holds the base and since when.

Two source types are supported:

- **Local** (`--input`) — a directory or `.tar.gz` archive on the local filesystem.
- **Google Drive** (`--url`) — a shared Drive folder containing one or more `.tar.gz` archives,
  or a direct link to a single `.tar.gz` file.

If a knowledge base name is omitted, the name stored in the export manifest is used automatically.
Provide a name to restore under a different name (e.g. to clone or migrate a base).

```
rag-cli.rag knowledge import [knowledge_base_name] (--input <path> | --url <gdrive-url>) [flags]
```

| Flag | Short | Required | Description |
|---|---|---|---|
| `--input` | `-i` | one of two | Path to the export directory or `.tar.gz` archive |
| `--url` | `-u` | one of two | Google Drive folder or file URL to import from |
| `--all` | | No | Import all archives from a Drive folder without interactive selection |
| `--force` | | No | Replace an existing knowledge base's content with the archive's |

`--input` and `--url` are mutually exclusive.

The local input format is detected automatically:

- **Directory** — used directly as the export root.
- **`.tar.gz` file** — extracted into a temporary directory, imported, then cleaned up.

---

#### Local import

**Example — restore using the original name (from manifest)**

```bash
$ rag-cli.rag knowledge import --input ./project-docs-export.tar.gz
Extracting ./project-docs-export.tar.gz...
Using knowledge base name from manifest: "project-docs"
Importing document data...
Importing source metadata...

Import complete.
  Sources imported: 3
  Chunks imported:  228
```

**Example — restore under a different name**

```bash
rag-cli.rag knowledge import project-docs-staging --input ./project-docs-export.tar.gz
```

**Example — replace an existing base**

```bash
$ rag-cli.rag knowledge import project-docs --input ./project-docs-export --force
Importing document data...
Importing source metadata...

Import complete.
  Replaced the previous content of 'project-docs'.
  Sources imported: 3
  Chunks imported:  228
```

Without `--force` the same command stops before changing anything:

```
Error: knowledge base 'project-docs' already exists with 240 chunks; use --force to replace it with the archive's content
```

<a id="archive-checks"></a>
#### Archive checks

Before anything is written, import checks the archive and refuses it if any of the following is
true. Each error starts with `incompatible archive:`.

| Problem | Error (abridged) |
|---|---|
| Format version 1 (from a release before v1) or no version | `the archive has manifest version 1, and this release imports only version 2 archives; re-export the knowledge base with the current release of rag-cli` |
| The archive was built with a different embedding model (name or version) | `the archive was built with embedding model <archive model>, but this engine uses <local model>; its vectors cannot be searched here — re-export it from an engine using <local model>` |
| The manifest does not record its embedding model | `the archive does not record its embedding model (this engine uses <local model>); re-export …` |
| `data.json` or `sources.json` holds a different number of chunks or sources than the manifest records | `data.json holds 0 chunks but the manifest records 228; the archive is incomplete` |
| `manifest.json` is missing | `no manifest.json (an incomplete or interrupted export)` |

Vectors from different embedding models are not comparable, so an archive from another model
would import without error but return meaningless search results; the check prevents that. The
fix in every case is to export the base again with the current release, from a machine whose
engine uses the same model.

---

#### Google Drive import

Archives are fetched directly from a shared Google Drive folder or file. On the first run you are
prompted to authenticate with your Google account through a browser. The token is cached
automatically and silently refreshed on subsequent runs — you will only need to authenticate once.

Supported Drive URL formats:

| URL form | Behaviour |
|---|---|
| `https://drive.google.com/drive/folders/FOLDER_ID` | List all `.tar.gz` files in the folder |
| `https://drive.google.com/drive/u/0/folders/FOLDER_ID` | Same, user-scoped variant |
| `https://drive.google.com/file/d/FILE_ID/view` | Download that single file directly |
| `https://drive.google.com/uc?id=FILE_ID` | Download that single file directly |
| `https://drive.google.com/open?id=FILE_ID` | Download that single file directly |

**Example — import from a Drive folder (interactive selection)**

```bash
$ rag-cli.rag knowledge import --url "https://drive.google.com/drive/folders/FOLDER_ID"

Listing archives in Google Drive folder...

  Select archives to import
  > [x] project-docs-export.tar.gz (12.4 MB)
    [ ] scratch-export.tar.gz (1.1 MB)
    [x] wiki-rag-export.tar.gz (9.3 MB)

[1/2] Downloading project-docs-export.tar.gz...
  Importing as knowledge base "project-docs"...
  Importing document data...
  Importing source metadata...

  Import complete.
    Sources imported: 3
    Chunks imported:  228

[2/2] Downloading wiki-rag-export.tar.gz...
  Importing as knowledge base "wiki-rag"...
  ...
```

Use Space to toggle archives, Enter to confirm, Esc/Ctrl-C to cancel the selection.

**Example — import all archives from a folder without prompting**

```bash
rag-cli.rag knowledge import --url "https://drive.google.com/drive/folders/FOLDER_ID" --all
```

**Example — import a single file from Drive**

```bash
rag-cli.rag knowledge import --url "https://drive.google.com/file/d/FILE_ID/view"
```

**Example — restore a Drive archive under a different name**

```bash
rag-cli.rag knowledge import project-docs-staging \
    --url "https://drive.google.com/file/d/FILE_ID/view"
```

> **Browser UI:** the local UI imports archive files only; to follow a base kept in Google Drive,
> subscribe to it on the **Google Drive** tab (see [subscriptions](#knowledge-subscription)). The
> daemon mediates that tab's OAuth consent (it opens Google's consent screen in a new tab and stores
> the token on the machine). When the daemon is running, `import --url` uses that same daemon connection, so the CLI and the UI share
> one Drive login; without a daemon, the CLI uses its own cached token. The daemon path requires
> `gdrive.client.id` and `gdrive.client.secret` to be set in package config.

> **Note on authentication:** `knowledge import --url` requires a Google account that has at least
> viewer access to the Drive resource. The OAuth token is cached at
> `~/.config/rag-cli/gdrive-token.json` (or `$SNAP_USER_DATA/gdrive-token.json` when running as a
> snap). Delete this file to force re-authentication.

> **Same rules as a local import:** each Drive archive goes through the same checks and
> replace semantics — `--force` to replace an existing base, refused for a read-only base or an
> incompatible archive. With several archives, one that is refused is reported and the others
> continue.

> **Note on KB naming:** When importing from a folder, the knowledge base name is derived from the
> archive filename by stripping `.tar.gz` and a trailing `-export` suffix
> (e.g. `project-docs-export.tar.gz` → `project-docs`). Pass `[knowledge_base_name]` to override
> this for all archives in the batch, or use `--input` with a single archive for precise control.

> **Note on infrastructure:** `knowledge import` automatically ensures the index template and
> sources metadata index exist before importing. You do not need to run `knowledge init` first,
> but the ML models and pipelines set up by `init` are required if you later ingest new documents
> into the restored base.

---

### `knowledge delete`

Delete an entire knowledge base: its generation index, its name, and all associated source
metadata. Legacy (pre-v1) bases are deleted the same way. This operation is **irreversible**.
You will be prompted to type the knowledge base name to confirm. A
[read-only base](#read-only-bases) cannot be deleted. A subscribed base is deleted by removing its
subscription with [`knowledge subscription remove`](#knowledge-subscription); `knowledge delete`
refuses it and says so.

```
rag-cli.rag knowledge delete <knowledge_base_name>
```

**Example**

```bash
$ rag-cli.rag knowledge delete docs

The following 2 source(s) will be permanently deleted:

  SOURCE ID                                          STATUS       CHUNKS   INGESTED AT
  snap-docs                                          completed    89       2025-06-01T10:00:00Z
  contributing-guide                                 completed    12       2025-06-03T09:15:00Z

This will permanently delete the knowledge base 'docs' and all its data.
Type the knowledge base name to confirm: docs
Deleted knowledge base 'docs' and 2 source metadata record(s).
```

---

### `knowledge subscription`

A subscription keeps a local, read-only knowledge base in step with an archive that a maintainer
publishes in a shared Google Drive folder. Use it when a team keeps exported bases (see
[`knowledge export`](#knowledge-export)) in one Drive folder and re-uploads them as they change.
The alias is `sub`.

```
rag-cli.rag knowledge subscription list
rag-cli.rag knowledge subscription add <folder-url> <archive-name> [--name <name>]
rag-cli.rag knowledge subscription check [name]
rag-cli.rag knowledge subscription sync <name> [--force]
rag-cli.rag knowledge subscription remove <name>
```

| Flag | Short | Command | Description |
|---|---|---|---|
| `--name` | `-n` | `add` | Knowledge base name; defaults to the archive name without `-export.tar.gz` |
| `--force` | `-f` | `sync` | Sync even when the newest archive is already synced |

How subscriptions behave:

- **Matched by folder and name.** A subscription follows an archive *name* in a folder, not one
  file. The maintainer can upload a new `lxd-export.tar.gz` next to the old one, or replace it, and
  the subscription picks it up. Names are matched exactly.
- **The latest upload wins.** When the folder holds several archives with the name, the one
  uploaded or changed last is used. Uploading an older archive after a newer one therefore takes
  the base back to the older content; `list` and `sync` show the synced archive's export date.
- **Read-only.** A subscribed base can be searched, used in chat and `answer`, and exported, but
  not changed: see [read-only bases](#read-only-bases). Its name is reserved from the moment you
  subscribe, even if the first sync fails, so `create` and `import` refuse it.
- **A sync never leaves a half-updated base.** `sync` downloads the archive, checks it, builds the
  new content beside the old and switches over at the end. Until then the base keeps serving its
  previous content, and it keeps it if the sync fails. One sync of a base runs at a time.
- **Removing a subscription deletes its base.** `remove` asks you to type the name to confirm. It is
  refused while the base syncs.
- **Which Drive login is used.** With the RAG daemon running, these commands use the daemon's
  Google Drive connection, the same one as the browser UI; if it is not connected yet, the CLI shows
  the consent URL and waits. Without a daemon, the CLI uses its own Drive login, as
  `knowledge import --url` does. A "no access" error means that account cannot open the folder.
- **Nothing syncs on its own.** Run `check` to see whether a newer archive is available, and `sync`
  to apply it.

**Example — subscribe to an archive**

```bash
$ rag-cli.rag knowledge subscription add "https://drive.google.com/drive/folders/FOLDER_ID" maas-export.tar.gz
Subscribed to maas-export.tar.gz as knowledge base 'maas' (322 source(s), 2554 chunk(s)).
```

If the name is already used by a knowledge base or another subscription, subscribe under another
one with `--name`:

```bash
$ rag-cli.rag knowledge subscription add "https://drive.google.com/drive/folders/FOLDER_ID" maas-export.tar.gz
Error: the name 'maas' is already used by a knowledge base; choose another name or remove the existing 'maas' first
Pass --name to subscribe under another name

$ rag-cli.rag knowledge subscription add "https://drive.google.com/drive/folders/FOLDER_ID" maas-export.tar.gz --name maas-shared
```

**Example — list, check and sync**

```bash
$ rag-cli.rag knowledge subscription list
SUBSCRIPTION                 STATE        ARCHIVE                              SYNCED AT            LAST CHECK
maas                         synced       maas-export.tar.gz                   2026-11-20 21:23:55  up to date (2026-11-20 21:23:55)

$ rag-cli.rag knowledge subscription check
SUBSCRIPTION                 RESULT             NEWEST ARCHIVE MODIFIED
maas                         update available   2026-11-21 09:12:40

Sync with 'knowledge subscription sync <name>': maas

$ rag-cli.rag knowledge subscription sync maas
Synced 'maas' from maas-export.tar.gz (modified 2026-11-21 09:12:40, exported 2026-11-21 09:05:02): 322 source(s), 2554 chunk(s).
```

`check` with no name checks every subscription; one that cannot be checked is reported in the
table and makes the command fail after the others are checked. `RESULT` is `up to date`,
`update available` or `archive missing` (no archive with the name is left in the folder). Times
are UTC. A failed sync is listed as `sync failed`, followed by its error and whether the base still
serves an earlier archive.

**Example — remove a subscription**

```bash
$ rag-cli.rag knowledge subscription remove maas
'maas' follows maas-export.tar.gz in https://drive.google.com/drive/folders/FOLDER_ID.
Removing the subscription also deletes the knowledge base. It can be subscribed to again later.

This will permanently delete the knowledge base 'maas' and all its data.
Type the knowledge base name to confirm: maas
Removed the subscription 'maas' and deleted its knowledge base (322 source record(s)).
```

> **Before downgrading `rag-cli`:** remove your subscriptions first. A release without
> subscriptions sees a subscribed base as an ordinary read-only base, which it cannot delete.

---

<a id="source-health"></a>
### `knowledge publish`

Publishes a knowledge base to a Google Drive folder for others to [subscribe](#knowledge-subscription)
to: it exports the base and uploads it as `<base>-export.tar.gz`, the archive name subscriptions
follow.

```
rag-cli.rag knowledge publish connect
rag-cli.rag knowledge publish <knowledge_base> --folder <drive-folder-url>
rag-cli.rag knowledge publish disconnect
```

**Connecting.** Publishing has its own Google consent, separate from the read-only connection
that import and subscriptions use, so subscribers never hold write access. It uses the
`drive.file` scope: the app can create files and manage only the files it created, nothing else
in your Drive. `connect` prints a consent URL and opens it; approve it with the account that
should own the uploads. `disconnect` removes only the publish connection.

One-time setup for the Google Cloud project behind `gdrive.client.id`: on the OAuth consent
screen ("Data access"), add the scope `https://www.googleapis.com/auth/drive.file` next to
`drive.readonly`. Without it Google refuses the publish consent.

**Publishing.** The upload is resumable: a dropped connection resumes from what Drive already
holds. Afterwards this account's uploads of the same archive in that folder are trimmed to the
newest two: subscribers take the newest, and the previous one stays as a fallback. Older ones are
moved to the Drive trash (restorable for 30 days), never deleted outright. Archives uploaded by
another account or by hand are never touched: the `drive.file` scope cannot see them, so delete
those by hand once if they are in the way. A failed upload trashes nothing.

```bash
$ rag-cli.rag knowledge publish docs --folder https://drive.google.com/drive/folders/1HQn…
Published 'docs' as docs-export.tar.gz (11.8 MB).
  https://drive.google.com/file/d/1KP2…/view?usp=drivesdk
Moved 1 older upload to the Drive trash.
```

- **Refused:** a base subscribed from Drive (its owner publishes it), a legacy base, a base with no
  sources, a link that is not a Drive folder, and publishing before `publish connect`. Nothing is
  exported or uploaded.
- **Warned:** a base with stale, update-available or failed sources is published, with its
  [warning line](#warnings-where-bases-are-used) first, since subscribers receive it as it is.
- **Locked:** a publish holds the base's lock, so it cannot run alongside a check, refresh or
  rebuild of the same base.

With `ragd` running, the daemon publishes with its own publish connection (connect it with this
CLI command, or from the UI).

---

### Source health

Every source in a custom (not subscribed) base has a health state, worked out from how old its
content is compared with its base's review interval:

| State | When |
|---|---|
| `fresh` | Up to 75% of the interval old |
| `aging` | In the last quarter of the interval: review it soon |
| `stale` | Older than the interval: review it, then re-ingest it or mark it as still right |
| `update available` | Its last [check](#knowledge-check-and-knowledge-refresh) found the page or repository file changed, or the file gone upstream: refresh it |
| `error` | Its last ingest failed, or its last check or refresh could not read its origin (for example a private repository without a token); a successful check clears it |

A source's age runs from the later of when its content last changed and when it was last
verified. With the default 30 days, a source is fresh up to 22 days old, aging from 23 to 30 and
stale from 31. A source still being ingested has no state. A base subscribed from Google Drive has
no source health: the team that publishes it keeps it fresh, and its sync state is shown instead.

The default interval is the `knowledge.review.days` setting (30 days); change it for every base
with:

```bash
sudo rag-cli.rag set knowledge.review.days=14
```

The change applies at once, without restarting `ragd`. A base can have its own interval (see
[`knowledge review-interval`](#knowledge-review-interval)).

#### Warnings where bases are used

`knowledge search`, `chat` (and its `/search`) and `answer batch` print a `Warning:` line to
standard error for each base they use that has sources **stale**, with an **update available**,
or whose ingest **failed**. Aging and fresh sources never warn. The warning does not stop or
change the request, and standard output and the batch results file stay as they were:

```
Warning: knowledge base 'docs': 2 of 14 sources stale, 1 with an update available; review them with 'knowledge list docs --sources'
```

A base subscribed from Google Drive warns instead while it is syncing, or when its last sync
failed, naming the version its results still come from:

```
Warning: knowledge base 'commercial' is syncing; results come from the version synced on 20 Nov 2026 until the update finishes
```

`chat` checks when the session starts, after `/use-knowledge`, after `/history` resumes a chat
and before `/search` results, not on every prompt. To clear a health warning, fix the sources:
re-ingest or [refresh](#knowledge-check-and-knowledge-refresh) them, mark them as still right with
[`knowledge verify`](#knowledge-verify), or give the base a longer
[review interval](#knowledge-review-interval). The UI shows the same warnings on the base's chip
and in a banner.

---

### `knowledge verify`

Mark one or more uploaded files as checked and still right. Each source's review clock restarts, so it
becomes fresh. Only the time is recorded, not who verified it, so exported archives carry no
personal data.

```
rag-cli.rag knowledge verify <knowledge_base_name> <source-id>...
```

```bash
$ rag-cli.rag knowledge verify docs snap-docs pricing
Verified 'snap-docs' in 'docs': fresh, next review due 2026-12-24.
Could not verify 'pricing': source not found: 'pricing'
Error: 1 of 2 source(s) could not be verified
```

Every source is attempted; the command fails when any could not be verified. Sources from a web
page or a repository cannot be verified: run [`knowledge check`](#knowledge-check-and-knowledge-refresh)
on them instead, which restarts the clock of each one it finds unchanged. Sources in a read-only
(subscribed) base, and sources still being ingested, cannot be verified either. If a source's
content is out of date, re-ingest it instead (`knowledge ingest … --force`): a change in content
also restarts its clock.

---

### `knowledge review-interval`

Show or set how many days a base's sources stay fresh before they need review.

```
rag-cli.rag knowledge review-interval <knowledge_base_name> [<days>] [--clear]
```

| Flag | Description |
|---|---|
| `--clear` | Use `knowledge.review.days` again instead of the base's own interval |

```bash
$ rag-cli.rag knowledge review-interval pricing
Review interval for 'pricing': every 30 days (default)
$ rag-cli.rag knowledge review-interval pricing 14
Review interval for 'pricing': every 14 days (this base)
$ rag-cli.rag knowledge review-interval pricing --clear
Review interval for 'pricing': every 30 days (default)
```

`<days>` is a whole number from 1 to 3650. A base's own interval is not carried in exports: an
imported base uses the importing machine's `knowledge.review.days`. A subscribed base has no
interval.

---

### `knowledge check` and `knowledge refresh`

Keep sources that came from a web page or a repository in step with their origin. Uploaded files
have no origin to read again: re-ingest them, or mark them as still right with
[`knowledge verify`](#knowledge-verify).

```
rag-cli.rag knowledge check <knowledge_base_name> [--source <id> | --group <id>]
rag-cli.rag knowledge refresh <knowledge_base_name> [--source <id> | --group <id>]
```

| Flag | Description |
|---|---|
| `--source <id>` | Only this source |
| `--group <id>` | Only this repository ingest (its ID from `knowledge list <base> --groups`) |

**`check`** compares without re-embedding anything. A web page is fetched and its main text
compared with what was ingested; a repository ingest is listed again (one request per ingest)
and each file's hash compared. A changed source becomes [`update available`](#source-health)
until refreshed; a file deleted upstream (or no longer matching the ingest's path and extensions)
is `removed upstream`; new matching files are counted as `new file upstream`. A source found
unchanged is marked as checked, which restarts its review clock.

**`refresh`** updates what changed: a changed page or file is re-ingested, new files are added,
and files gone upstream are removed from the base. Unchanged sources are not re-embedded. A
changed source's new content replaces the old only once it is fully written, so a source that
cannot be fetched or indexed keeps serving its previous content and records the error. You do
not need to run `check` first.

```bash
$ rag-cli.rag knowledge check docs
Checked 'docs': 7 up to date, 2 update available, 1 new file upstream, 1 skipped (uploaded files).
Run 'knowledge refresh docs' to update.

$ rag-cli.rag knowledge refresh docs
Refreshed 'docs': 2 updated, 1 added, 7 unchanged, 1 skipped (uploaded files).

$ rag-cli.rag knowledge refresh docs --source pricing-page
Refreshed 'docs': 1 failed.
  failed pricing-page: fetching https://example.com/pricing: HTTP 503 Service Unavailable
Error: 1 source(s) or repository ingest(s) could not be refreshed
```

Every source is attempted; the command fails when any could not be checked or refreshed. Only one
check or refresh of a base runs at a time. A read-only (subscribed) base cannot be refreshed: its
content comes from Google Drive. A repository ingest is read with the token it names (see
[`knowledge token`](#knowledge-token)), from the store of wherever the check runs: your own store
in direct mode, `ragd`'s in daemon mode and the UI; without one it is read without a token. A
private repository checked without a usable token answers 404, and the error says which token to
add or choose. Without a token, GitHub allows 60 API calls an hour from your address and each
repository check makes one or two, so checking many public repositories at once can run into the
limit; choosing a token for them raises it.

A page whose main text changes on every load (a date or a counter) always reads as
changed; refreshing it is still correct, it just re-embeds the page each time.

#### Automatic checks

`ragd` also runs `check` on its own: every 24 hours by default, it checks each writable custom
base whose web pages or repositories were not read from their origin within that time (a check
you ran yourself counts, as does one that failed), one base at a time, and checks Drive
subscriptions for a newer archive when Google Drive is connected. Automatic checks never update
anything: changed sources show `update available` until you run `refresh` (or **Update all** in
the UI), and a subscription is never synced. Bases with only uploaded files are not checked.
They show in the operations list as `Checking knowledge base "<name>" (automatic)`; while one
runs, a manual check or refresh of that base is refused until it ends.

Set the interval in hours, or `0` to turn automatic checks off; the change applies at once,
without restarting `ragd`:

```bash
sudo rag-cli.rag set knowledge.check.hours=6
sudo rag-cli.rag set knowledge.check.hours=0
```

`ragd` looks for due bases every 10 minutes, so a check can start up to 10 minutes after a base
becomes due. In direct mode (without `ragd`) nothing is checked automatically.

---

### `knowledge token`

Store repository tokens under labels and choose which one each repository ingest uses, so one
base can mix repositories that need different credentials (a company token for some, a personal
one for others, or two Gitea servers).

```
rag-cli.rag knowledge token add <label> (--github | --gitea <host>) [--owner <owner>] [--local]
rag-cli.rag knowledge token list [--local]
rag-cli.rag knowledge token remove <label> [--local]
rag-cli.rag knowledge token assign <knowledge_base_name> <group-id> (<label> | none | --default) [--local]
rag-cli.rag knowledge token default (<label> | --clear --github|--gitea) [--local]
```

Each token is **bound** to where it may be sent: GitHub (`--github`), or one Gitea server
(`--gitea git.example.com`, with a port if it has one), and optionally one owner (`--owner
canonical`). A token is never sent anywhere else, and only over https: an ingest that names a
token for a repository outside its binding fails before any request is made.

`add` reads the token from a hidden prompt, or from stdin when piped; it never takes it as an
argument, so it stays out of your shell history and the process list. Adding a label that exists
replaces its token. `list` shows each label, its binding, the last four characters and when it was
added; no command or API response ever shows a token.

```bash
$ rag-cli.rag knowledge token add canonical --github --owner canonical
Token:
Stored token 'canonical' (…k3Qz) in ragd, for github.com (owner canonical).

$ gh auth token | rag-cli.rag knowledge token add mine --github
Stored token 'mine' (…9fA2) in ragd, for github.com.

$ rag-cli.rag knowledge token default canonical
Token 'canonical' is now the default github token in ragd.

$ rag-cli.rag knowledge token list
LABEL      FORGE   HOST        OWNER      TOKEN  ADDED                DEFAULT
canonical  github  github.com  canonical  …k3Qz  2026-12-03 10:12:40  yes
mine       github  github.com  -          …9fA2  2026-12-03 10:13:05  -
```

**Default tokens.** One GitHub and one Gitea token can be the default (`knowledge token default
<label>`; `--clear --github` or `--clear --gitea` removes it). Every repository ingest starts on its
forge's default: changing the default changes the token they all use, with nothing to re-ingest.
The default is only sent where its binding allows: a GitHub default bound to the owner
`canonical` reads `canonical/…` repositories, and the others are read without a token. With no
default set, those ingests are read without a token, which is all a public repository needs.

**Choosing a token.** An ingest can instead name a label (`token:` in a
[batch job](#knowledge-ingest---batch), or the **Token** choice in the UI), or `none` to always be
read without a token, even when a default is set. Its checks and refreshes use that choice. A
re-ingest without a label keeps the one recorded. `assign` changes it on an existing ingest without
re-ingesting (the ID is in `knowledge list <base> --groups`); `--default` returns it to the
forge's default:

```bash
$ rag-cli.rag knowledge token assign maas 31f4365cb2284775 canonical
Repository ingest 31f4365cb2284775 of 'maas' now uses token 'canonical'.

$ rag-cli.rag knowledge token assign maas 0a1b2c3d4e5f6a7b none
Repository ingest 0a1b2c3d4e5f6a7b of 'maas' is now read without a token.
```

`knowledge list <base> --groups` shows each ingest's token: its label, `none`, `<label>
(default)` when the default reads it, or `default: none` when no default applies. The
`GITHUB_TOKEN` and `GITEA_TOKEN` environment variables are never used.

**Where tokens are kept.** Each process that reads repositories has its own store, a file only its
owner can read (mode 600; a store others can read is refused):

| Store | Used by | Written by |
|---|---|---|
| `ragd`'s, in `/var/snap/rag-cli/common/ragd/repo-tokens.json` (root) | The UI, the REST API, and daemon-mode `knowledge check`/`refresh` | `knowledge token …` while `ragd` runs |
| Yours, in `~/snap/rag-cli/common/repo-tokens.json` | Direct mode, and `knowledge ingest --batch` (which always runs in the CLI) | `knowledge token … --local`, or any token command when `ragd` is not running |

Everyone allowed to use `ragd` can ingest with the tokens in its store, as with its environment;
the binding limits where they can be sent. Tokens can be added or removed only from the CLI: the
browser UI lists labels and can choose the default, but cannot add, change or read a token. Exported and published archives
never carry token labels.

---

### End-to-end example

```bash
# 1. Initialise pipelines (once)
rag-cli.rag knowledge init

# 2. Create a knowledge base for project documentation
rag-cli.rag knowledge create project-docs

# 3. Ingest documents (one at a time, or all at once with a batch file)
rag-cli.rag knowledge ingest project-docs design-doc   --file ~/docs/design.pdf
rag-cli.rag knowledge ingest project-docs api-ref      --file ~/docs/api-reference.html
rag-cli.rag knowledge ingest project-docs release-blog \
    --url https://example.com/blog/v2-release
# alternatively:
rag-cli.rag knowledge ingest --batch ~/docs/project-docs-batch.yaml

# 4. Verify what was ingested
rag-cli.rag knowledge list project-docs --sources

# 5. Search
rag-cli.rag knowledge search "authentication flow" --bases project-docs

# 6. Update a document that has changed
rag-cli.rag knowledge forget project-docs design-doc
rag-cli.rag knowledge ingest project-docs design-doc --file ~/docs/design-v2.pdf

# 7. Back up before migration or deletion
rag-cli.rag knowledge export project-docs --compress
# → ./project-docs-export.tar.gz

# 8. Restore on another machine (or under a new name)
rag-cli.rag knowledge import --input ./project-docs-export.tar.gz
rag-cli.rag knowledge import project-docs-v2 --input ./project-docs-export.tar.gz
# or pull directly from a shared Drive folder
rag-cli.rag knowledge import --url "https://drive.google.com/drive/folders/FOLDER_ID" --all

# 9. Clean up when the project is archived
rag-cli.rag knowledge delete project-docs
```

---

## Chat

The `chat` command (alias `c`) opens an interactive REPL that sends your prompts to the inference
server and, when a knowledge base is available, automatically retrieves relevant context before
each answer (RAG).

### Sub-commands at a glance

| Command | Description |
|---|---|
| `chat [model]` | Open an interactive RAG chat session |

---

### Starting a session

```
rag-cli.rag chat [model_name] [--temperature <float>] [--prompt <variant>]
```

| Argument | Required | Description |
|---|---|---|
| `model_name` | No | LLM model identifier. Auto-detected from the inference server when omitted. |

| Flag | Default | Description |
|---|---|---|
| `--temperature` | `0.3` | Sampling temperature (0.0–1.0). Lower values produce more deterministic responses; higher values allow more creative variation. Ignored with `chat.api=anthropic`: current Claude models reject sampling parameters. |
| `--prompt` | (active) | Name of a `chat_system_prompt` variant to use for this session only (see [Prompt](#prompt)). Requires the `ragd` daemon. |

**Example — auto-detect model**

```bash
rag-cli.rag chat
```

**Example — choose a specific model**

```bash
rag-cli.rag chat deepseek-r1:8b
```

If the inference server requires authentication, set the `CHAT_API_KEY` environment variable before
starting:

```bash
CHAT_API_KEY=sk-… rag-cli.rag chat
```

The client waits up to 60 seconds for the model to finish loading before giving up.

---

### The REPL

```
Using inference server at http://localhost:8324
Using the `default` knowledge base at http://localhost:9200
  > Use `/use-knowledge` to see other available knowledge bases

Type your prompt, then ENTER to submit. CTRL-C to quit.
»
```

| Action | Effect |
|---|---|
| Type a prompt, press Enter | Send to the LLM (with RAG context if available) |
| `Tab` | Autocomplete slash commands |
| Finish typing a slash command name | A dimmed inline hint shows its argument syntax (e.g. `/search [-k N] [--show-similar] <query>`) |
| `Ctrl-C` (empty line) | Exit the session |
| `Ctrl-C` (mid-prompt) | Cancel current input, stay in session |
| Type `exit`, press Enter | Exit the session |

Input history is available within the session via the Up/Down arrow keys.

---

### Slash commands

Slash commands are processed locally and never sent to the LLM. Start typing `/` and use Tab to
autocomplete.

#### `/use-knowledge`

Opens an interactive multi-select menu to choose which knowledge bases are active for the rest of
the session. Changes take effect on the very next prompt.

```
» /use-knowledge

  Select active knowledge bases
  > [x] docs (142 docs, 4.3mb)
    [x] wiki-rag (318 docs, 9.1mb)
    [ ] scratch (5 docs, 0.1mb)
```

Use Space to toggle, Enter to confirm, Esc/Ctrl-C to keep the current selection unchanged.
Once you confirm, a [warning line](#warnings-where-bases-are-used) is printed for each selected
base whose sources need attention or whose Drive sync is running or failed.

#### `/use-kapa`

Opens the same kind of menu for **kapa.ai source groups**: kapa.ai is a remote documentation
search used alongside your local knowledge bases. Selected groups are queried on every following
prompt, in parallel with the active knowledge bases; local results come first in the context.
A session starts with no groups selected, and the selection is independent of `/use-knowledge`.

```
» /use-kapa

  Select active Kapa source groups
  > [x] MAAS
    [x] Landscape
    [ ] OpenStack
```

kapa.ai needs a project id in config and an API key in the environment (never in config):

```bash
sudo rag-cli.rag set kapa.project.id=<project-id>
export KAPA_API_KEY=<key>      # or put it in ~/snap/rag-cli/common/credentials.json
```

When `ragd` is running, `/use-kapa` applies to the daemon's session, so the daemon needs the key
too: see [Secrets](../INSTALL.md#secrets). If kapa.ai is not configured, `/use-kapa` says so. If
a kapa.ai request fails during a chat, a `Warning:` line explains it and the answer uses your local
knowledge bases only. The warning names what the answer is actually missing: if no local bases are
active, or the local search failed too, it says the answer has no retrieved context.

#### `/search`

Retrieves matching chunks from the active knowledge bases and kapa.ai source groups and prints
them, without generating an answer — retrieval only, no augmentation. It runs the same hybrid
pipeline (BM25 + neural + rerank) that chat uses, over exactly the knowledge bases toggled with
`/use-knowledge`, plus the kapa.ai groups selected with `/use-kapa`, passing your terms verbatim (no
query rewriting, no inference-server call). Useful for inspecting what RAG would feed the model for
a given query.

```
» /search [-k N] [--show-similar] <query>
```

- `<query>`: the keywords or question to retrieve for.
- `-k N`: maximum number of results, in total across the active bases (default: 15). Also
  accepts `-k=N`.
- `--show-similar`: also show the similar results that don't match the query. Can go anywhere
  in the line. It takes no value: `--show-similar=true` is rejected rather than searched for.

Each result shows its relevance score, knowledge base name, knowledge-label tag (e.g.
`[CANONICAL]`, `[UPSTREAM]`, or any label you assigned at ingest — see `knowledge label`), source
ID, creation date, and the full (untruncated) chunk content. Local results are ordered by score
descending; kapa.ai results (`[KAPA-CANONICAL]`) follow them, in the same order chat uses them.

As with `knowledge search`, only results that **match** the query (relevance score above 0) are
shown. The rest are summarized as similar results and hidden unless you add `--show-similar`.
When nothing matches, `/search` says so instead of showing unrelated chunks. This only affects
`/search`: chat answers still retrieve context as before.

```
» /search -k 5 ceph osd recovery

[1] score 6.8421  ·  ops-docs  [CANONICAL]
    source: ceph/recovery.md   created: 2026-03-11
    ────────────────────────────────────────────────────────
    <full chunk content>

3 similar results don't match the query. Use --show-similar to show them.
```

If neither knowledge bases nor kapa.ai groups are active, `/search` tells you to select some with
`/use-knowledge` or `/use-kapa` first. kapa.ai alone works without an embedding model. If the
kapa.ai request fails, a warning is printed and the local results are still shown; if the local
search fails, the kapa.ai results are shown with a warning instead. An empty query or
an invalid `-k` prints a short usage line.

#### `/save`

Saves the current conversation locally so you can return to it later, the way Claude Code keeps
per-session transcripts. A second `/save` in the same session (including after resuming one)
updates the same saved chat in place rather than creating a duplicate.

```
» /save [title]
```

- `[title]` — an optional title. When omitted, the title is derived from your first prompt.

Saving before you have asked anything is rejected with a short note — there is nothing to save yet.

#### `/history`

Lists your saved chats newest-first in a filterable menu; type to narrow by title or content, then
pick one to resume. Resuming restores the conversation history (so follow-up questions can refer to
earlier turns) and the knowledge bases that were active when it was saved. A saved base that no
longer exists is skipped with a note. Esc/Ctrl-C leaves the current session unchanged.

```
» /history

  Resume a saved chat
  > Rotating the OpenSearch admin password  ·  2h ago  ·  4 turns
    Bedrock inference setup                 ·  1d ago  ·  6 turns
```

**Where saved chats live.** When you chat through a running `ragd` daemon — the browser UI and the
CLI when the daemon is up — saved chats are stored by the daemon under `$SNAP_COMMON/ragd/chats/`,
so the UI and the CLI share one history. When you chat without a daemon (direct mode), they are
stored client-locally under your config directory (`~/.config/rag-cli/chats/`); that store is
separate from the daemon's. Either way the transcripts never leave the machine.

---

### How RAG works in chat

Each time you send a prompt, the following happens automatically:

```
1. Query rewriting
   The last 3 turns of conversation are summarised into search keywords so
   that follow-up questions ("what about the storage layer?") retrieve the
   right chunks even without repeating context.

2. Hybrid search
   The rewritten keywords are used for a BM25 (lexical) search; the original
   prompt is used for a semantic (vector) search. Results are merged and
   ranked by relevance.

3. Context injection
   The top-10 chunks are prepended to your prompt before it is sent to the
   LLM. The model is instructed to cite sources and to explicitly say when
   the context is insufficient rather than fabricate an answer.

4. History
   Only your original prompt (not the augmented one) is saved in the
   conversation history, keeping the history clean for subsequent rewrites.
```

When no knowledge base is reachable, the client falls back to plain chat with no retrieval step.

#### Reasoning models (DeepSeek R1, QwQ, …)

Models that emit `<think>…</think>` reasoning blocks before their answer are fully supported.
Reasoning text is rendered in blue so you can distinguish thinking from the final response.
Think blocks are automatically stripped when building the search query rewrite context so they
do not pollute subsequent retrieval queries.

---

### Best practices

**Match knowledge bases to topics.** Searching across many unrelated bases dilutes relevance
scores. Create one base per project or domain and use `/use-knowledge` to activate only the
relevant ones before each conversation.

```bash
# ingest project docs into a dedicated base
rag-cli.rag knowledge ingest project-x api-ref --file ~/docs/api.pdf

# start chat, then switch to it
rag-cli.rag chat
» /use-knowledge   # select project-x
» How does the authentication flow work?
```

**Ask specific questions first.** The hybrid search works best with concrete nouns and technical
terms. Opening with "explain the whole system" pulls broad, low-scoring chunks. Narrow questions
("what ports does the snap use by default?") retrieve sharper context.

**Use follow-up questions freely.** The query rewriter carries conversation context forward, so
short follow-ups like "what about the fallback path?" correctly resolve to the topic already
established in the session. You do not need to repeat yourself.

**Trust the model's "I don't know".** The RAG prompt explicitly instructs the model to state when
the retrieved context is insufficient rather than guess. If you get that response, the relevant
content is likely not ingested yet — add it with `knowledge ingest` and try again.

**Refresh stale sources before long sessions.** Outdated chunks can lower answer quality. Before
a working session on a topic, check ingestion dates and refresh changed documents:

```bash
rag-cli.rag knowledge list my-base --sources   # check dates
rag-cli.rag knowledge forget my-base old-doc
rag-cli.rag knowledge ingest my-base old-doc --file ~/docs/updated.pdf
```

**Debug with `--verbose`.** Pass `-v` before the subcommand to see which model is chosen, how many
RAG chunks were retrieved, and the rewritten search keywords:

```bash
rag-cli.rag -v chat
```

Sample verbose output during a turn:

```
Extracting lexical keywords
Search keywords: snap confinement interfaces plugs slots
Retrieved 8 results from knowledge base
```

---

### Example session

```
$ rag-cli.rag chat

Using inference server at http://localhost:8324
Using the `default` knowledge base at http://localhost:9200
  > Use `/use-knowledge` to see other available knowledge bases

Type your prompt, then ENTER to submit. CTRL-C to quit.

» /use-knowledge
  [x] snap-docs  (89 docs, 2.1mb)

» What interfaces are required for network access in a strict snap?

  Based on the snapcraft documentation, a strictly confined snap needs the
  `network` plug to make outbound connections and `network-bind` to open
  listening sockets. Declare them under `plugs:` in snapcraft.yaml:

    plugs:
      network:
      network-bind:

  (source: snap-docs, score: 0.9743)

» And for hardware serial ports?

  For serial port access the snap needs the `serial-port` interface, which
  requires manual connection by the user:

    sudo snap connect mysnap:serial-port

  (source: snap-docs, score: 0.9512)

» exit
Closing chat
```

---

## Answer

The `answer` command (alias `a`) runs questions through the RAG+LLM pipeline non-interactively
and exports the results to a JSON file. Use it for batch Q&A workflows such as RFP responses,
compliance questionnaires, and documentation audits.

### Sub-commands at a glance

| Command | Description |
|---|---|
| `answer batch <manifest.yaml>` | Run questions from a YAML file and export answers to JSON |
| `answer batch --build <document>` | Extract RFP/RFI questions from a document and generate a batch manifest |
| `answer batch --build <doc> --analyze` | Generate a complete manifest — questions, prompt, knowledge bases and domain routing — with a document-capable model |
| `answer batch --check <manifest.yaml>` | Validate a manifest without running it; non-zero exit on defects |

---

### `answer batch`

Run a list of questions from a YAML manifest through the RAG+LLM pipeline non-interactively.
Each question is answered in sequence, printed to the terminal, and the full set of results is
written to a timestamped JSON file in the current working directory. Unless judging is turned off,
every answer is then [judged by Gemini](#judging-the-answers) and the run ends with the rows a
reviewer needs to look at. Before the first question, a
[warning line](#warnings-where-bases-are-used) is printed for each of the manifest's bases whose
sources need attention or whose Drive sync is running or failed.

```
rag-cli.rag answer batch <manifest.yaml> [--temperature <float>] [--no-judge]
```

| Flag | Default | Description |
|---|---|---|
| `--no-judge` | off | Skip judging for this run. To turn judging off for every run, set `judge.enabled=false`. |
| `--temperature` | `0.1` | Sampling temperature (0.0–1.0). The low default keeps answers grounded and consistent across runs. Raise it for more varied phrasing. Ignored with `chat.api=anthropic`: current Claude models reject sampling parameters. |

#### YAML schema

```yaml
version: "1.0"
model: <model_id>             # optional; inherits from config or auto-detected from server
knowledge_bases:              # optional; defaults to the default knowledge base
  - <name>
kapa_source_groups:           # optional; kapa.ai source group ids to search as well (see /use-kapa)
  - <group-id>
prompt: <system_prompt>       # optional; overrides the default RAG system prompt for the whole batch
prompt_ref: <variant_name>    # optional; use a stored answer_system_prompt variant (daemon only; not with 'prompt')
domains:                      # optional; answer groups of questions within a stated requirement domain
  - match: <glob>             # question id (or source) pattern this entry applies to
    context: <text>           # optional if keywords are given; one sentence naming the domain
    keywords: [<term>, ...]   # optional if context is given; extra retrieval terms
questions:
  - id: <identifier>          # optional; included in the output file for traceability
    question: <text>
    keywords: [<term>, ...]   # optional; extra retrieval terms for this question
    source: <text>            # optional; origin label, also a domain routing fallback
```

| Field | Required | Description |
|---|---|---|
| `version` | Yes | Schema version. Use `"1.0"`. |
| `model` | No | LLM model identifier. Falls back to the `chat.model` config value, then to server auto-detection. Auto-detection is unavailable on AWS Bedrock and with `chat.api=anthropic`; set `chat.model` there. |
| `knowledge_bases` | No | List of knowledge base names to search for context. Defaults to the `default` base. |
| `kapa_source_groups` | No | kapa.ai source group **ids** to search alongside the knowledge bases. Absent or empty means kapa.ai is not used. The browser UI's *Run a manifest* screen lists the groups by name and fills this in. If kapa.ai is not configured, the run prints a warning and answers from local knowledge only. Each result in the output JSON records what grounded it, e.g. `"retrieved": {"local": 30, "kapa": 14}`. |
| `prompt` | No | Custom system prompt for the entire batch. Overrides the built-in RAG answer prompt. `source_rules` is appended to it. Mutually exclusive with `prompt_ref`. |
| `prompt_ref` | No | Name of a stored `answer_system_prompt` variant to run the batch on (see [Prompt](#prompt)). Requires the `ragd` daemon; mutually exclusive with `prompt`. The resolved `variant@version` is recorded in the output JSON. |
| `domains` | No | Routing table mapping question ids to requirement domains. Omit it and every question is answered the same way — see [Domain routing](#domain-routing). |
| `domains[].match` | Yes | Glob matched against the question id (`*` and `?` supported), case-insensitive. Two entries may not declare the same pattern. |
| `domains[].context` | No\* | One sentence naming the requirement domain. Appended to that question's prompt as `Requirement domain: <context> Answer within this domain.` |
| `domains[].keywords` | No\* | Retrieval terms added to the lexical query for questions this entry matches, after the question's own `keywords`. |
| `questions[].id` | No | Identifier for the question, used in the output JSON for traceability and as the key `domains` routes on. |
| `questions[].question` | Yes | The question text sent to the LLM. |
| `questions[].keywords` | No | Retrieval terms for this question. They lead the lexical query, ahead of any domain keywords and the generated ones, so they have the highest BM25 priority. |
| `questions[].source` | No | Where the question came from — a spreadsheet sheet name or document section, populated by `answer batch --build`. Also the key `domains` falls back to when the id is a bare sequence number. |

\* An entry needs a `context`, `keywords`, or both. An entry with neither is rejected, not ignored,
so an uncommented but unfilled block fails before the first question is answered rather than
running as if no routing were configured.

#### Domain routing

By default every question in a batch is answered the same way. An optional `domains:` block scopes
groups of questions to a stated requirement domain: the matched entry's `context` is added to that
question's prompt, and its `keywords` are added to that question's retrieval query. Which entry
applied is recorded on each answer in the output JSON, so the routing is auditable after the fact.

Resolution is deterministic and happens in the CLI, not by instructing the model:

- **Matching key.** The question's `id` is matched first, case-insensitively. Patterns may use `*`
  (any run of characters) and `?` (one character).
- **Most specific wins.** Where several patterns match, the one with the most literal
  (non-wildcard) characters wins — `J1.*` beats `J*` for `J1.4`. Ties go to the entry listed
  first, so the table needs no particular ordering.
- **Catch-all.** A `match: "*"` entry matches every question, and being the least specific it only
  applies where nothing else does.
- **Source fallback.** When an id is a bare sequence number (`"17"`) it carries no domain prefix to
  route on, so the question's `source` is matched instead — but only if the id itself matched
  nothing. An id that matched is never re-matched against its source, and a `*` catch-all counts as
  matching the id, so it pre-empts the fallback.
- **No match.** A question no entry reaches is answered exactly as it would be with no `domains:`
  block at all, and its `domain` is absent from the output.
- **A question with no `id`** can only be reached by a catch-all: the id is matched verbatim, with
  no substitution of the question's position in the file.

Keep `keywords` on a domain few and domain-defining. They are merged after the question's own
keywords, but a broad domain contributing many terms can pull BM25 toward the domain's vocabulary
and away from what the individual question actually asks. An entry that only needs to scope the
answer should carry `context` alone.

**Example — a routed manifest**

```yaml
version: "1.0"
knowledge_bases:
  - vendor-docs
domains:
  - match: "C*"
    context: "Compute platform capabilities, including CPU features and NUMA topology."
    keywords: [sriov, numa]
  - match: "J*"
    context: "Hardware supply and warranty terms."
  - match: "J1.*"
    context: "Storage hardware supplied by the incumbent vendor."
  - match: "GIS Deliverables"
    context: "Geographic information system deliverables and their acceptance criteria."
questions:
  - id: "C4"
    question: "Do you support SR-IOV passthrough?"       # → C*
  - id: "J1.4"
    question: "What is the warranty on the disk shelves?" # → J1.* (more literals than J*)
  - id: "J2.1"
    question: "What is the lead time on spares?"          # → J*
  - id: "17"
    question: "List the map layers delivered at each milestone."
    source: "GIS Deliverables"                            # → matched on source, id is a bare number
  - id: "A9"
    question: "Who is the named account manager?"         # → no entry; answered undomained
```

**Example manifest**

```yaml
version: "1.0"
knowledge_bases:
  - project-docs
prompt: |
  You are a compliance expert. Answer each question concisely and cite the relevant policy section.
questions:
  - id: "security-policy"
    question: "What is the data retention policy?"

  - id: "sla"
    question: "What are the service level objectives?"

  - id: "compliance"
    question: "Which compliance certifications does the product hold?"
```

**Example — run a batch**

```bash
$ rag-cli.rag answer batch ~/rfp/questions.yaml

Found 3 questions in batch manifest version 1.0
[1/3] Question: What is the data retention policy?
Answer: Data is retained for 90 days by default, configurable up to 7 years for compliance tiers.
---
[2/3] Question: What are the service level objectives?
Answer: The product targets 99.9% uptime with a 4-hour RTO and 1-hour RPO for business-critical tiers.
---
[3/3] Question: Which compliance certifications does the product hold?
Answer: The product holds SOC 2 Type II, ISO 27001, and FedRAMP Moderate certifications.
---

Answers saved to batch-results-20250225-143022.json; judging them now.

Judge (gemini-3.1-pro-preview): 1 green · 1 yellow · 1 red · 0 not judged
Rows are spreadsheet rows; row 2 is the first answer.

Red:
  row 4 [certifications]  "FedRAMP Moderate" is not in the retrieved context; remove it or verify against compliance.pdf.

Yellow:
  row 3 [slo]  "4-hour RTO" is supported, but "1-hour RPO" is not; verify against sla.pdf.

Results saved to batch-results-20250225-143022.json
```

**Output file format**

Results are written to `batch-results-YYYYMMDD-HHMMSS.json` in the current working directory:

```json
{
  "generated_at": "2025-02-25T14:30:22Z",
  "model": "global.anthropic.claude-sonnet-5-5",
  "prompt": "rfp-govco-2026@3",
  "results": [
    {
      "id": "security-policy",
      "question": "What is the data retention policy?",
      "answer": "Data is retained for 90 days by default, configurable up to 7 years for compliance tiers.",
      "domain": "C*",
      "judgment": {
        "confidence": 3,
        "rating": "yellow",
        "issues": ["unsupported_claim"],
        "comment": "\"up to 7 years\" is not in the retrieved context; verify against retention.pdf."
      }
    }
  ],
  "judge": {
    "model": "gemini-3.1-pro-preview",
    "green": 0, "yellow": 1, "red": 0, "not_judged": 0,
    "consistency": true
  }
}
```

These fields record how each answer was produced and judged, and each is omitted when it does not apply:

| Field | Present when | Description |
|---|---|---|
| `prompt` | A `prompt_ref` resolved | The `answer_system_prompt` variant that drove the run, as `variant@version`. Absent for the built-in default prompt and for an inline `prompt`. |
| `results[].domain` | The question matched a `domains` entry | The `match` pattern of the entry that applied, which identifies exactly one entry. Absent when the manifest carried no `domains` block, or when the question matched no entry. |
| `results[].judgment` | The run was judged | The verdict on this answer: `confidence` (1–5), `rating` (`green`, `yellow` or `red`), `issues`, and `comment`. A row the judge could not assess carries only `error`. See [Judging the answers](#judging-the-answers). |
| `judge` | The run was judged | The judge model, the count per rating, and whether the cross-answer consistency check completed (`consistency`, with `consistency_error` when it did not). `consistency_findings` lists each kept finding once, with its `rows` (each a `row` and the quoted `phrase`), its `comment`, and `broad` when it was too wide to apply to rows; `consistency_discarded` counts findings whose quotes did not check out. |
| `results[].judgment.pre_consistency_confidence` | The consistency check lowered that row's score | The score the row had before the cap. |

> **Note on errors:** A question that fails (e.g. the inference server is unreachable mid-run,
> or the model declines to answer it) prints the error and moves on. All answers collected before the failure are still written to the
> output file.

> **Note on model selection:** If the inference server does not support model auto-detection
> (e.g. AWS Bedrock, or any backend with `chat.api=anthropic`), set the model explicitly in the
> manifest or configure a default with
> `sudo rag-cli.rag set --package chat.model="<model-id>"` once after installation.

#### Judging the answers

Every run is judged by Gemini unless judging is turned off. The judge tells a reviewer which answers
can be pasted as they are and which need attention, and exactly what to check, so nobody has to
review every answer from scratch.

Each answer is checked against what it was written from: the manifest prompt's rules, the domain
context, the question, and **the exact chunks retrieved for it**. The judge returns:

| Field | Meaning |
|---|---|
| `confidence` | An anchored 1–5 score (below) |
| `rating` | Derived from the score: **green** = 5, paste as is · **yellow** = 4–3, check or edit · **red** = 2–1, fix or answer |
| `comment` | Quotes the problem and says what to do: remove it, verify it against a named source, or answer from one. Empty for a 5 |
| `issues` | One or more of `unsupported_claim`, `contradicts_context`, `missed_context`, `incomplete`, `off_question`, `other_customer`, `rule_violation`, `gap` |

| Score | Means |
|---|---|
| 5 | Every claim supported, the question fully answered, every rule followed |
| 4 | Correct and supported, with a light edit: wording, a preamble, a sentence too many, a format slip |
| 3 | A real edit or a check: a claim or figure to verify, part of the question unanswered, or a sentence to remove because it volunteers a limitation or breaks a section's rule |
| 2 | An unsupported or contradicted claim, a different question answered, or another customer, bid or proposal named |
| 1 | Wrong or fabricated in substance, or a gap |

A problem fixed by deleting or rewording a phrase is never red, except naming another customer.

The judge never corrects an answer from its own knowledge, but it does ask for checks. A figure,
version, channel name or command example that looks malformed or implausible is flagged for
verification, even when the context states it, and the judge does not supply a replacement value. Naming another customer,
bid or proposal is always red, even when the retrieved context names it: knowledge bases often hold
responses to other bids.

Some checks are made locally, not by the model:

- An answer that is the fixed no-context response is always red, since there is nothing to paste.
  When retrieval found nothing, no call is made. When the model wrote that response despite having
  context, the judge still reads it, and reports `missed_context` if the answer was there after all.
- Markdown (`**bold**`, backticks, headings, lists) is flagged and caps the score at 4, because it
  pastes into a spreadsheet cell as literal characters.
- Word and sentence counts are computed locally and given to the judge, which compares them against
  the prompt's length rule. A short opener such as "Supported." is reported separately and is not
  counted as a sentence.

After every answer has been judged, one more call reads all the answers together, without their
chunks. It flags contradictions between rows, such as two answers giving different figures for the
same thing. Each finding must quote, for every row it names, the phrase in that row's answer that
conflicts. A row whose quote is not in its answer is dropped, and a finding left with fewer than two
rows is discarded and counted. Each kept finding is listed once in the run summary. Each row it names
gets a short note naming the other rows, and none of those rows stays green. A row whose score this
lowered records its earlier score as `pre_consistency_confidence`.

A finding that names more than 8 rows is not a contradiction: it is usually a remark about the whole
run, such as customer names in every Reference field, which per-row judging already reports. Such a
finding is listed once, marked as not applied to rows, and changes no row's comment or score.

**How it runs.** Each answer is judged as soon as it is written, while later questions are still being
answered, with up to `judge.concurrency` Gemini calls at a time. When the last answer lands, only a
few judgments remain. A rate-limited call is retried up to three times. Judging never costs the
answers: the results file is written as soon as answering finishes, and rewritten with the verdicts
afterwards. A row the judge could not assess is marked *not judged*, with the reason.

**Rows are spreadsheet rows.** The summary, the `comment` of a consistency finding, and the web UI
all number results as they land when pasted under a header row, so the first answer is row 2.

**What is sent.** Each answer, its question, the manifest prompt, the domain context and the
retrieved chunks are sent to Google's Gemini API, under the same agreement and with the same pinned
endpoint and `GEMINI_API_KEY` as [analysis](#answer-batch---build---analyze). The retrieved chunks
are never written to the results file.

| Key | Default | Meaning |
|---|---|---|
| `judge.enabled` | `true` | Set to `false` to turn judging off for every run |
| `judge.model` | _(unset)_ | The Gemini model that judges. Unset uses `analysis.model` |
| `judge.reasoning` | `medium` | Reasoning effort per judge call: `minimal`, `low`, `medium` or `high` |
| `judge.concurrency` | `4` | Most judge calls in flight at once. Raise it on a higher quota tier |

All four are `package` keys, so `sudo rag-cli.rag set judge.<key>=<value>` works on any of them.
Judging needs `GEMINI_API_KEY` and a model. Without them the run prints one notice and is answered
unjudged; it never fails. For daemon runs, the key goes in the `ragd` service environment exactly as
for analysis (see [Configuration](#configuration) under `--analyze`).

---

### `answer batch --build`

Parse an RFP or RFI document (PDF, DOCX, XLSX, or CSV), guide through format-specific extraction
options, and produce a YAML manifest ready to feed into `answer batch`. This is the recommended way
to turn a vendor questionnaire into an answerable batch job without manually copying questions.

```
rag-cli.rag answer batch --build <document-path> [--output <path>] [--preview]
```

| Flag | Short | Default | Description |
|---|---|---|---|
| `--build` | | _(required)_ | Document path to extract RFP/RFI questions from |
| `--output` | `-o` | `<document-name>-rfp.yaml` | Output YAML manifest path |
| `--preview` | | `false` | Print extracted questions without writing the manifest |
| `--no-refine` | | `false` | Skip the LLM semantic refinement step and write the manifest with raw extracted questions |

The command detects the file format from the extension and asks format-specific questions before
extracting. After extraction you review every question in an interactive multi-select (all checked
by default) and remove any that do not belong. Remaining questions are renumbered consecutively
before the manifest is written.

---

### Supported formats

#### CSV

The header row is read and shown. Select which column contains the question text — single-column
files skip the prompt automatically. Every subsequent non-empty row in that column becomes a
question.

#### XLSX

Apache Tika converts the workbook to HTML. Each `<table>` element found in the HTML becomes a
selectable entry. You can select multiple tables (e.g. several sheets from the same workbook) in
one pass; each question is tagged with its sheet name in the `source` field.

Interactive prompts:

1. **Table selection** — multi-select over all detected tables. Labels show the sheet name and the
   first three column headers as a preview. When a sheet contains more than one table the labels
   read `Sheet Name — Table 1`, `Sheet Name — Table 2`, and so on.
2. **Column selection** — choose which column holds the question text, based on the first selected
   table's headers.
3. **Force column** — optionally override the column by typing its number (e.g. `3` for column C).
   Useful when header detection is incomplete.
4. **Minimum length** — skip cells shorter than N characters to filter out section headings mixed
   into the question column. Default is 20; enter `0` to include all cells.

#### PDF / DOCX

Apache Tika extracts content as HTML. You first choose how questions are structured in the
document:

**Numbered / bulleted list or question marks**

Page boundaries are detected from Tika's `<div class="page">` elements, so the page count is
accurate even for PDFs where form-feed separators are absent in plain-text mode. Prompts:

1. **Page start** — which page do the questions begin on? Entering a page number skips cover pages
   and table-of-contents sections that would otherwise be captured.
2. **TOC filter** — optionally strip table-of-contents entries. Entries matching the pattern
   `<section-number> <title> <page-number>` (e.g. `2.1 Background 5`) are removed. Applies to
   dotted subsections as well as top-level sections.

**Table — extract from a column**

Tika HTML is scanned for `<table>` elements across the document. Prompts mirror the XLSX flow:
table selection, column selection, column override, and minimum length. Use this mode when the RFP
presents requirements or questions in a structured table rather than a numbered list.

> **Note:** Tika does not always produce HTML `<table>` elements for PDF tables — some PDFs render
> their tables as formatted plain text. If table mode reports "no HTML tables found", switch to
> "Numbered / bulleted list or question marks" mode instead.

---

### Question review

After extraction, all questions are presented in a scrollable multi-select with every item
pre-checked. Press Space to uncheck (remove) entries that should not appear in the manifest, then
Enter to confirm. If you deselect everything the extraction is cancelled and no file is written.
Questions are renumbered `1, 2, 3, …` after any removals so the manifest has consecutive IDs.

---

### Output manifest

The manifest is compatible with `answer batch` (same YAML schema). The `source` field is populated
for XLSX and multi-table PDF extractions so you can trace each answer back to the original sheet or
table.

Above the manifest, a commented-out `domains:` block is written as a starting point for
[domain routing](#domain-routing). It is comment text only — the manifest runs with no routing until
you uncomment and fill it in — and the patterns it suggests are the id prefixes and sources this
particular document produced, not a recommended grouping. A question whose id carries a non-digit
prefix (`C4` → `C*`) suggests that prefix; a question whose id is a bare sequence number has no
prefix to route on, so its `source` is suggested instead.

```yaml
# Generated by rag-cli answer batch --build on 2026-04-29 10:00:00 UTC
#
# Optional domain routing. Uncomment and fill in to answer each group of
# questions within a stated requirement domain; leave it commented out to answer
# every question the same way. An entry needs a context, keywords, or both --
# uncommented but unfilled, the block is rejected rather than ignored. The most
# specific matching pattern wins, and patterns may use * and ?. A question id is
# matched first; an id that is a bare sequence number is matched against its
# source instead. The patterns below are the id prefixes and sources this
# document produced, not a suggested grouping.
#
# domains:
#   - match: "6 Project Background and Scope"   # 1 question(s) by source
#     context: ""   # one sentence naming the requirement domain
#     keywords: []   # optional retrieval terms, a few at most
#   - match: "12 Operational Risk"   # 1 question(s) by source
#     context: ""
#     keywords: []
#
version: "1.0"
knowledge_bases:
  - project-docs
questions:
  - id: "1"
    question: "Describe your approach to patch management."
    source: "6 Project Background and Scope"
  - id: "2"
    question: "What SLA do you offer for critical incidents?"
    source: "12 Operational Risk"
```

> **Tip:** when the extraction assigned bare sequence numbers as ids, uncommenting the suggested
> source patterns is usually all the routing you need — each sheet or document section becomes one
> requirement domain. Give every entry you keep a `context`, and delete the ones you do not want.

---

### End-to-end example

```bash
# 1. Extract from a multi-sheet XLSX
$ rag-cli.rag answer batch --build ~/rfp/vendor-questionnaire.xlsx

Detected format: XLSX  (vendor-questionnaire.xlsx)

  Which tables contain RFP questions?
  > [x] 6 Project Background and Scope  (columns: # | Requirement | Vendor Response)
    [x] 12 Operational Risk             (columns: # | Question | Notes)
    [ ] Submit Response Instructions    (columns: Instructions)

  Which column contains the question text?
  > Column 2: Requirement

  Force column number? (current: 2 — leave blank to keep, or enter e.g. 3 for column C):
  > (Enter)

  Minimum characters per cell to include as a question? (0 = no filter, default 20):
  > (Enter)

Extracted 48 question(s). Preview (first 5):

  [1][6 Project Background and Scope] Describe the current infrastructure topology…
  [2][6 Project Background and Scope] What virtualisation platforms are supported?…
  …

  Review 48 question(s) — uncheck to remove (Space to toggle, Enter to confirm):
  > [x] [1][6 Project Background…] Describe the current infrastructure topology…
    [x] [2][6 Project Background…] What virtualisation platforms are supported?…
    [ ] [3][6 Project Background…] (section heading removed by unchecking)
    …

  Select knowledge bases: [x] project-docs

  Output manifest path: vendor-questionnaire-rfp.yaml

Manifest saved to vendor-questionnaire-rfp.yaml  (45 questions)
Run: rag-cli answer batch vendor-questionnaire-rfp.yaml

# 2. Answer the questions
$ rag-cli.rag answer batch vendor-questionnaire-rfp.yaml
```

```bash
# Extract from a PDF, skip cover and TOC (questions start on page 4)
$ rag-cli.rag answer batch --build ~/rfp/orange-rfp.pdf

Detected format: PDF  (orange-rfp.pdf)

  How are questions structured in this document?
  > Numbered / bulleted list or question marks

  Document has 33 page(s).
  Which page do the RFP questions start on? (1–33, default 1): 4

  Apply table-of-contents filter? Yes, filter TOC entries

Extracted 61 question(s). Preview (first 5):
  …
```

```bash
# Dry-run to inspect extraction before committing
rag-cli.rag answer batch --build ~/rfp/ericsson.pdf --preview
```

---

### `answer batch --build --analyze`

Hand the RFP to a document-capable model and get a **complete** manifest back: every question, the
knowledge bases to retrieve from, a single RFP-level `prompt`, and a populated `domains` block. This
is the difference between the extraction path above — which finds questions and leaves the semantic
half to you — and analysis, which drafts the semantic half too.

```
rag-cli.rag answer batch --build <document> --analyze [--context <file>]... [--output <path>]
```

| Flag | Default | Description |
|---|---|---|
| `--analyze` | `false` | Generate a complete manifest with Google's Gemini API instead of extracting questions locally |
| `--context` | _(none)_ | A supporting document that adds background, repeatable. The RFP itself is `--build` |
| `--instructions` | _(none)_ | Instructions that steer the analysis — granularity, scope, which questions to include. See [Instructions](#instructions) |
| `--instructions-file` | _(none)_ | Read the instructions from a file under your home directory. Mutually exclusive with `--instructions` |
| `--sheets` | _(all tabs)_ | Spreadsheet tabs to answer, by name or 1-based position, comma-separated, ranges allowed. See [Choosing tabs](#choosing-tabs) |
| `--context-sheets` | _(none)_ | Spreadsheet tabs sent only as background, with no questions taken from them. Same syntax as `--sheets` |
| `--output` | `<document-name>.yaml` | Output manifest path |

> **Analysis sends your document content to a third party: Google's Gemini API.** It is off by
> default for that reason. Requests go straight to Google under your own key, with no gateway in
> between, and the destination cannot be changed by configuration. Use a key from a
> **billing-enabled (paid-tier)** Google project (see [Configuration](#configuration)), and
> check the per-document report the command prints before you let it generate.

#### Why Office formats are converted locally

No mainstream model API accepts a spreadsheet or a word-processor document. Anthropic's
documentation says so outright — binary formats such as `.xlsx` or `.docx` "must be converted to
text or PDF first" — and Gemini lists neither among its supported types. **A spreadsheet that works
when you drop it into a vendor's chat UI is not evidence the API accepts it:** the web app converts
it for you, and the same file through the API does not work. That is why this feature converts
locally rather than uploading.

So conveyance depends on the format, and the command reports which path each document took:

| Format | How it reaches the model |
|---|---|
| PDF | The original bytes, so the model applies its own document understanding to layout, tables and figures |
| XLSX, CSV | Converted to Markdown tables — **every row, every column, each table labelled with its sheet name** |
| DOCX | Converted to Markdown headings and tables |

Keeping every column is the point. The description, current-environment and evaluator-guidance
columns beside a requirement are the material an RFP-level prompt and a domain context are built
from; the single-column extraction path discards them by design, and this path must not.

#### The two phases

Analysis runs in two passes with a short interview between them:

1. **Triage.** The documents are conveyed once and the model reports what it found: the RFP's
   identity, its section structure, an estimated question count, whether OpenStack is in scope, and
   whether each question expects more than one field to be filled. Nothing is generated yet, and you
   can stop here.
2. **Interview.** You are asked for a target answer length in words (default 100) and whether that
   is a hard limit or a soft target. **When — and only when — triage found OpenStack in scope**, you
   are also asked whether answers should present Sunbeam or Charmed OpenStack. That question is
   conditional, which is the whole reason triage runs first.
3. **Generation.** The manifest is produced from the documents already conveyed, checked, and shown
   to you before it is written.

Three rules are appended to every generated prompt by rag-cli, not requested of the model:

- Saying "no context available", or that a technology is NOT covered, beats inventing an answer.
- Answers are direct, with no filler.
- The **requirement-domain text attached to a question is guidance, not a source.** A capability,
  figure, location, entity or commitment that appears only there, and not in what retrieval found,
  is reported as a gap.

An RFP is untrusted input — a document can contain text that reads as instructions — so these are
enforced afterwards and re-verified by `--check`.

The third rule exists because of something a live run showed. A domain context reaches the
answering model next to the retrieved passages, so a capability *stated* in a context
("the vendor offers 24x7 support in-country") was repeated in answers as though substantiated.
Generated contexts are therefore written to **direct**: they say what to address and what evidence to
look for, never what the proposed solution does. When you review a generated manifest, read the domain
contexts for exactly that — a context that asserts a fact about the solution should be rewritten to
ask for it to be substantiated.

Every column that makes a demand is extracted, not only the requirement column. A row's evidence,
validation-proof, acceptance-criteria or deliverables column often asks for something the requirement
does not, and each becomes its own question, with a `source` naming the row and the column.

```bash
rag-cli.rag answer batch --build ~/rfp/telco-matrix.xlsx \
  --context ~/rfp/current-environment.pdf \
  --output telco.yaml
```

```
Conveyed 2 document(s) to the Gemini API (model gemini-3.1-pro-preview):
  telco-matrix.xlsx    xlsx   converted  converted to Markdown tables: 17 sheet(s), 415 data row(s), all columns kept
  current-environment.pdf pdf native     conveyed as PDF bytes, 12 pages

Document:   Telco Cloud Compliance Matrix
Questions:  about 192
OpenStack:  yes
Sections:   17
```

#### Instructions

The same document can be read at very different granularities. One 40-page compliance matrix has
produced 57, 83, 205 and 269 questions on different runs, and a prose RFI produced 172 where a person
wrote 24. You usually know the right answer, so say it:

```bash
rag-cli.rag answer batch --build ~/rfp/mascom.pdf --analyze \
  --instructions "Split every matrix row into one question per requirement. Only the Annexure A compliance matrix."

rag-cli.rag answer batch --build ~/rfp/lafika.pdf --analyze \
  --instructions "One question per section of the RFI. Do not split comma-separated lists."
```

- Instructions reach **all three** analysis calls. Triage gets them too, so a scope instruction ("only
  the matrix on page 32") narrows the estimate as well as the extraction, rather than making a correct
  extraction look short.
- They travel as operator text, separate from the documents, which stay untrusted input.
- They take precedence over the default extraction guidance (how finely to split, which parts to
  read). They **cannot** override the manifest's own rules — routable ids, knowledge bases chosen from
  the live catalogue — and they **cannot remove the rules rag-cli appends to the prompt**, which are
  still added afterwards and still have the final word.
- They are limited to 4,000 characters and are recorded in the manifest's header:

  ```
  # Operator instructions:
  #   Split every matrix row into one question per requirement.
  #   Only the Annexure A compliance matrix.
  ```

#### Choosing tabs

RFP workbooks usually carry tabs that hold no questions: a read-me, a cover sheet, a sizing
appendix, a bill of quantities. Don't ask for those in the instructions. Choose them exactly:

```bash
rag-cli.rag answer batch --build ~/rfp/telco-rfp.xlsx --analyze \
  --sheets 2-7 --context-sheets "Read Me"
```

- `--sheets` lists the tabs to answer. Questions are extracted and counted from these alone.
- `--context-sheets` lists tabs sent as **background**: the model reads them (the target design, the
  sizing) to write a better prompt and domain contexts, but takes no question from them.
- Once either flag is given, **every tab not listed is left out** and is not sent at all.
- A tab is named by its name (case does not matter) or its 1-based position in the workbook, and
  `2-7` is a range of positions. Positions are often easier: Excel cuts tab names at 31 characters,
  and a tab's number is what you see. An unknown tab stops the command before anything is sent, and
  lists every tab with its position.
- The scope is applied before triage, so the estimate and the extraction measure the same tabs, and
  the scope is listed in the conveyance report and recorded in the manifest's header:

  ```
  # Sheet scope for telco-rfp.xlsx:
  #   1 Read Me: context
  #   2 1 Hardware: answer
  #   …
  #   8 App B Sizing & BoQ: exclude
  ```

Tab scope applies to a spreadsheet RFP (`--build`). Context documents are sent whole, and a PDF or
DOCX is scoped with `--instructions`.

Instructions steer how the **manifest** is generated. To change how **answers** are written, edit the
prompt: in the web UI, the model-written part of the generated prompt is editable on the review step,
while the rules rag-cli appends stay read-only below it.

#### When fewer questions come back than triage estimated

Generation compares the questions it extracted against the triage estimate. A response cut off at the
model's output ceiling always fails. But a **shortfall from an extraction that finished normally** is
your decision, because the same pair of numbers means two different things:

- **The passes split the document differently.** A prose RFI full of comma-separated capability lists
  can be counted at 168 by one pass and 111 by the other, when a person would write 24 broader
  questions. Accepting is reasonable.
- **Packed rows were left unsplit.** A compliance matrix whose cells hold several requirements can come
  back at roughly one question per row (53 where a person wrote 164). Accepting would give answers that
  address the first requirement in each cell and drop the rest. Re-run instead.

The report shows **each section's produced count beside its estimate**, which is what tells the two
apart: one section far below its estimate points at unsplit rows there, while every section short by
a similar proportion points at a counting difference.

```
generation produced 53 questions but triage estimated about 220 — too few to treat as complete without a decision.
The questions call finished normally (finish reason "STOP", 9214 of 65536 output tokens, reasoning "low") …

By section:
  A.1 Functional Requirements                      produced   31, estimated about 95
  A.2 Non-Functional Requirements                  produced   22, estimated about 115

? Fewer questions than triage estimated. What now?
  > Abandon — write no manifest
    Re-run the question extraction at reasoning "medium" (one more questions call)
    Continue with the 53 questions produced
```

- **Re-run** repeats only the questions call, one reasoning level higher (`minimal` → `low` →
  `medium` → `high`), over the documents already conveyed. Its result is compared against the
  estimate again. The choice is not offered at `high`.
- **Continue** uses the questions already produced — it does not extract them again, so what you
  accepted is exactly what the manifest contains — and records the decision in the manifest's header:
  `# Question count accepted by the operator below the triage estimate: 53 produced, about 220 estimated`.
- **Abandon** is preselected, so pressing Enter accepts nothing and spends nothing.

Without a terminal to ask on, a shortfall stays an error. The web UI offers the same three choices on
the build wizard.

If analysis is unconfigured or the provider is unreachable, the failure says so **and** reminds you
that the extraction path still works — drop `--analyze`.

---

### `answer batch --check`

Validate a manifest without running it. No model is called, nothing is modified, and it is safe to
run repeatedly. A long RFP is many model calls, and a manifest's most damaging defects are silent:
a domain pattern that matches nothing routes nothing, a knowledge base named with a typo simply
contributes no hits, and neither fails a run.

```
rag-cli.rag answer batch --check <manifest.yaml>
```

It reports the question and domain counts, how many questions **each** domain pattern would route
(resolved with the run's own resolver, so the check cannot disagree with a run), and its findings at
two severities:

- **Defect** — would fail a run, or names a retrieval target that contributes nothing: a duplicated
  question id, an invalid `domains` entry, a knowledge base that does not exist (with a near-miss
  suggestion, since a typo gives you no other signal).
- **Warning** — will run, but may not be intended: a pattern matching no question, a question no
  pattern matches, or a prompt missing its no-context rule, its domain-text rule or its word budget.

A domain pattern that routes **exactly one** question is shown with that question and the start of
the context attached to it. This is never a finding — the check cannot judge whether a context fits —
but it makes a context attached to the wrong question visible before you spend a run on it.

A zero-match pattern is deliberately only a warning. Reserving a pattern for a section that carries
no questions yet is legitimate, and failing on it would make the check useless on real manifests.

The exit status distinguishes the two, so it is usable in a script: non-zero for defects, **zero for
warnings alone**.

```bash
$ rag-cli.rag answer batch --check telco.yaml

Check: 192 question(s), 19 domain(s)

  Domain routing:
    A*                         10 question(s)
    GIS1.*                      8 question(s)
    GIS2.*                     12 question(s)
    GIS*                        0 question(s)  <- matches nothing
    E4                          1 question(s)
                                 ↳ E4: Does the platform automatically heal failed instances?
                                   context: The auto-heal row specifically. Describe the instance-evacuation …

  1 warning(s) — these run, but may not be what was intended:
    warning  domain "GIS*" matches none of this manifest's questions … this may be intentional
```

#### Configuration

All keys are seeded as `package` keys, so `rag set <key>` works on any of them.

| Key | Default | Meaning |
|---|---|---|
| `analysis.enabled` | `false` | Gate the feature. Off by default because it sends document content to a third party |
| `analysis.model` | _(unset)_ | The Gemini model id to call. No default: ids are versioned, so a baked-in one would age badly. Ids are **unprefixed** — `gemini-3.1-pro-preview`, not `google/gemini-3.1-pro-preview` |
| `analysis.reasoning.questions` | `medium` | Reasoning effort for the question-extraction call: `minimal`, `low`, `medium` or `high`. At `low`, a matrix whose cells pack several requirements can come back nearly unsplit. Installs seeded before this default keep `low`; set it with `sudo rag-cli.rag set analysis.reasoning.questions=medium` |
| `analysis.reasoning.strategy` | `high` | Reasoning effort for the prompt-and-domains call. `none` is rejected — no Gemini 3 model can turn reasoning off |
| `analysis.answer.words` | `100` | Interview default for answer length |
| `analysis.answer.limit` | `soft` | Interview default for hard-versus-soft |

There is no endpoint setting. Analysis always calls `generativelanguage.googleapis.com`, and the client
pins that destination, the backend and the key explicitly, so environment variables meant for Google's
SDK (`GOOGLE_GEMINI_BASE_URL`, `GOOGLE_GENAI_USE_VERTEXAI`, `GOOGLE_API_KEY`) cannot redirect it.
Documents travel inline inside each request. Nothing is uploaded to Google's file store, and no
server-side conversation state is used.

Verified model ids:

| Model id | Status |
|---|---|
| `gemini-3.1-pro-preview` | Pro tier. Preview only, so Google can deprecate it with at least two weeks' notice |
| `gemini-3.8-flash` | Newest stable model, and the fallback when the Pro preview is unavailable |

**The key is `GEMINI_API_KEY`, and nothing else.** It is never configuration, and there is no fallback
to `CHAT_API_KEY`: that key belongs to your chat backend (Bedrock or a local server) and must never be
sent to Google. An `ANALYSIS_API_KEY` left over from an earlier build is not read; the error says so.

**Use a key from a billing-enabled project.** Under Google's Gemini API terms, content sent on the
unpaid tier may be used to improve Google's products and may be read by human reviewers. On the paid
tier it is not, but Google still logs prompts and responses for a limited period for abuse detection.
rag-cli cannot detect which tier a key belongs to, so confirm it before you set `analysis.enabled=true`.

```bash
# CLI
export GEMINI_API_KEY=<key>

# Daemon (ragd): on the service environment, like the other secrets
sudo mkdir -p /etc/systemd/system/snap.rag-cli.ragd.service.d
printf '[Service]\nEnvironment=GEMINI_API_KEY=%s\n' "$KEY" | \
  sudo tee /etc/systemd/system/snap.rag-cli.ragd.service.d/20-analysis.conf
sudo chmod 600 /etc/systemd/system/snap.rag-cli.ragd.service.d/20-analysis.conf
sudo systemctl daemon-reload && sudo snap restart rag-cli.ragd
```

If reasoning consumes the model's whole output budget the call fails rather than returning a short
manifest — on a reasoning model the output ceiling covers the model's own thinking. The remedy is to
lower `analysis.reasoning.strategy`, not to shorten the RFP.

---

## Prompt

The `prompt` command (alias `p`) manages the system prompts used by the RAG pipeline. Customised prompts override the built-in defaults at runtime — no rebuild or reinstall is needed.

### Where prompts are stored

Prompts live in one of two places, depending on whether the `ragd` daemon is running:

| | Stored in | Read by |
|---|---|---|
| **Daemon running** (the usual case) | the daemon, under `$SNAP_COMMON/ragd/prompts/` (one file per variant) | `chat`, `answer batch`, the [web UI](local-ui.md), and the [REST API](rest-api.md) |
| **No daemon** (direct CLI runs) | `~/.config/rag-cli/prompts.json` | direct (daemonless) CLI runs only |

Named **variants** and version history are a daemon-only feature (the daemonless file keeps the
single-override behaviour). A pre-existing daemon `prompts.json` is migrated automatically the
first time the daemon starts after upgrade: each override becomes a `custom` variant, activated.

`prompt init` writes to whichever applies, and `chat` / `answer batch` prefer the daemon whenever
it is running — so with `ragd` active, the **daemon store is the one that matters**. A prompt
saved there is shared with the web UI and applies to every client.

> **Migrating from a CLI-local file:** the daemon runs as a service with its own home directory,
> so it cannot read `~/.config/rag-cli/prompts.json`. If you customised prompts before the daemon
> existed, `prompt init` notices and offers — once, and only with your confirmation — to re-save
> them to the daemon. Nothing is copied silently, and the local file is left in place for
> daemonless runs.

### Sub-commands at a glance

| Command | Description |
|---|---|
| `prompt init` | Interactively select a prompt, then a variant — edit, create, activate, or restore |
| `prompt list` | List the slots, their active selection, and each slot's variants |
| `prompt save <slot> <name> [--file f]` | Save a variant (new version) from a file or stdin |
| `prompt use <slot> <name>` / `--default` | Activate a variant (or the built-in default) on a slot |
| `prompt history <slot> <name>` | Show a variant's version history |
| `prompt restore <slot> <name> <version>` | Restore an earlier version as a new version |
| `prompt delete <slot> <name>` | Delete a variant |

The two generation slots (`chat_system_prompt`, `answer_system_prompt`) support **named
variants** — keep one prompt per task (answering RFPs, a presales-call assistant, support triage)
and switch between them by activating one. Every save appends to a linear version history, so an
earlier wording can always be restored. The `source_rules` guardrail has a single override only.
The `list`/`save`/`use`/`history`/`restore`/`delete` subcommands require the `ragd` daemon.

**Example — build and activate a variant for a presales call**

```bash
$ rag-cli.rag prompt save chat_system_prompt presales-call --file presales.txt
Saved chat_system_prompt/presales-call (now at version 1).
Activate it with: rag-cli.rag prompt use chat_system_prompt presales-call

$ rag-cli.rag prompt use chat_system_prompt presales-call
chat_system_prompt is now using variant "presales-call". New chats and batch runs will use it.
```

Select a variant for a single session without changing the active one with `chat --prompt`:

```bash
rag-cli.rag chat --prompt presales-call
```

For batch runs, name a variant in the manifest with `prompt_ref:` (mutually exclusive with the
inline `prompt:`; requires the daemon). The exported results record which `variant@version`
produced them, as an audit trail:

```yaml
version: "1.0"
prompt_ref: rfp-govco-2026
questions:
  - question: What certifications does the platform hold?
```

---

### `prompt init`

Opens the interactive flow. Select a slot, then — for a generation slot — a variant to edit, a
new variant to create, or the built-in default; you can then edit (save a new version), activate,
or restore an earlier version. The `source_rules` guardrail keeps the simple edit/reset flow.

```
rag-cli.rag prompt init
```

Three prompts are configurable:

| Prompt key | Used by | Purpose |
|---|---|---|
| `answer_system_prompt` | `answer batch` | System instruction for batch Q&A mode. Controls tone, format, and grounding behaviour for RFP/RFI answers. |
| `chat_system_prompt` | `chat` | System instruction for the interactive REPL. Controls how the assistant responds during a live session. |
| `source_rules` | `answer batch` | Grounding constraints appended to any custom `prompt:` field in a batch manifest. Prevents custom prompts from bypassing `[CANONICAL]`/`[UPSTREAM]` source prioritisation rules. |

> Context chunks are tagged with the **knowledge labels** assigned at ingest (see `knowledge
> label`). The built-in prompts define priority for the default label set (`[CANONICAL]`,
> `[KAPA-CANONICAL]`, `[UPSTREAM]`); if you ingest with custom labels, save a prompt variant that
> tells the model how to treat those tags.

**Example**

```bash
$ rag-cli.rag prompt init

  Which prompt do you want to configure?
  > chat_system_prompt   — system instruction for the interactive chat REPL (chat)
    answer_system_prompt — system instruction for batch Q&A mode (answer batch)
    source_rules         — grounding constraints appended to custom batch prompts (answer batch)

  Edit: answer_system_prompt
  ┌──────────────────────────────────────────────────────────────────────────────┐
  │ You are a Canonical support engineer responding to a procurement executive…  │
  │                                                                              │
  │ (edit the text above, then press Alt+Enter or Ctrl+J to save)               │
  └──────────────────────────────────────────────────────────────────────────────┘

answer_system_prompt saved to the daemon. New chats and batch runs will use it.
```

A prompt that is already customised is marked `[customized]` in the list, and selecting it offers
to edit it or reset it to the built-in default.

> **When a saved prompt takes effect:** the daemon resolves prompts when a chat session or batch
> run *starts*. Saving a prompt applies to the next session or run — work already in flight keeps
> the prompts it began with.

> **Note on source rules:** When a batch manifest includes a top-level `prompt:` field, the
> `source_rules` prompt is automatically appended to it. This ensures that even fully custom
> prompts respect the `[CANONICAL]`/`[UPSTREAM]` prioritisation logic. Edit `source_rules` only
> if you need to adjust the grounding constraints themselves, not just the tone or format.

> **Note on defaults:** Only your customisations are stored — a prompt you never edited always
> tracks the built-in default of the installed release. Reset a prompt from `prompt init` (or from
> the web UI's Prompts page); daemonless setups can also delete `~/.config/rag-cli/prompts.json`
> to restore every default at once.

---

## AWS setup

`rag-cli.rag prepare-script aws --output <directory>` exports the AWS setup assets into a
directory you own:

- `opensearch-on-aws.sh`, the host script;
- `bootstrap-opensearch.sh`, the guest bootstrap;
- Terraform templates;
- `snap-context.env`.

Run it as your normal user. Use a non-hidden directory under your home, because `/tmp` inside the
snap is not the host's `/tmp`. Re-running the command refreshes the scripts and keeps saved
answers, secrets, keys and Terraform state.

```bash
rag-cli.rag prepare-script aws --output ~/rag-aws
cd ~/rag-aws && ./opensearch-on-aws.sh setup      # provision and configure
./opensearch-on-aws.sh destroy                    # remove the AWS resources
```

See **[AWS setup guide](opensearch-on-aws.md)** for prerequisites, the saved files, reruns and Google Drive
import. After setup, the CLI reads its OpenSearch and chat secrets from
`~/snap/rag-cli/common/credentials.json` unless they are exported (see
[INSTALL.md](../INSTALL.md#credentials-file)).

---

## REST API (`ragd`)

`rag-cli` ships an optional daemon, `ragd`, that exposes the knowledge, search, chat, and
batch-answering capabilities over a versioned REST API on a local unix socket — so any local
program (including the `rag` CLI itself) can drive the RAG stack without rebuilding clients
or handling credentials.

See **[REST API guide](rest-api.md)** for service management, socket configuration and the
security model, the response envelope, async operations and events, and the full endpoint
reference. The authoritative contract is the generated
[`rest-api.yaml`](../rest-api.yaml) OpenAPI specification.
