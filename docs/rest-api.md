# REST API (`ragd`)

`ragd` is an optional long-running daemon that exposes the same knowledge-management,
search, chat, and batch-answering capabilities over a **versioned REST API on a local unix
socket**. It owns the long-lived OpenSearch, inference, and Tika clients and holds the
backend secrets, so any local program — including the `rag` CLI itself — can drive the RAG
stack without rebuilding clients or handling credentials.

The surface is deliberately small: a unix socket (access gated by socket group membership),
an **opt-in loopback TCP listener** for local clients that cannot dial a unix socket (gated by
a per-installation bearer token), async operations with a progress events websocket, and an
auto-generated OpenAPI specification. Remote HTTPS access is intentionally **not** part of this
surface — the loopback listener binds `127.0.0.1` only and refuses any non-loopback address.

- [Security model](#security-model)
- [Service management](#service-management)
- [Socket configuration](#socket-configuration)
- [Loopback (local REST API over TCP)](#loopback-local-rest-api-over-tcp)
- [CLI integration](#cli-integration)
- [Quick start over the socket](#quick-start-over-the-socket)
- [Response envelope](#response-envelope)
- [Async operations and events](#async-operations-and-events)
- [Endpoint reference](#endpoint-reference)

---

## Security model

> **⚠️ Group membership is root-equivalent for the RAG stack.**
> A connection over the socket is granted **full, unscoped access** to every endpoint —
> there is no per-endpoint authorization. Any user in the configured access group (default
> `rag`) can create and delete knowledge bases, ingest and export data, run chat and batch
> answering, and read the daemon's effective configuration. Treat membership in this group
> as equivalent to root access over the RAG stack and grant it accordingly.

Access is decided per connection from the peer's operating-system credentials
(`SO_PEERCRED`). A peer is admitted only if its effective user is `root` or a member of the
configured access group. These credentials are stamped by the kernel and cannot be spoofed.

---

## Service management

The daemon is opt-in. Like `tika-server`, it is installed but **disabled by default** and
must be started explicitly:

```bash
# Start the daemon (and enable it across reboots)
sudo snap start --enable rag-cli.ragd

# Check status
snap services rag-cli

# Stop / restart
sudo snap stop rag-cli.ragd
sudo snap restart rag-cli.ragd

# Follow logs
sudo snap logs -f rag-cli.ragd
```

Backend secrets (`OPENSEARCH_USERNAME`, `OPENSEARCH_PASSWORD`, `CHAT_API_KEY`, and
`GEMINI_API_KEY` for RFP analysis) are set on the **daemon's** service environment, not on each CLI invocation and never in `snapctl`
config. The daemon reads the rest of its configuration (`chat.*`, `knowledge.*`, `tika.*`,
`api.socket.*`) from `snapctl` at startup.

To give the daemon an inference API key (e.g. for AWS Bedrock) and/or your real OpenSearch
credentials, inject them via a root-only systemd drop-in, then restart the daemon:

```bash
sudo mkdir -p /etc/systemd/system/snap.rag-cli.ragd.service.d
printf '[Service]\nEnvironment=CHAT_API_KEY=%s\nEnvironment=OPENSEARCH_USERNAME=%s\nEnvironment=OPENSEARCH_PASSWORD=%s\n' \
  "$YOUR_CHAT_KEY" "$YOUR_OPENSEARCH_USER" "$YOUR_OPENSEARCH_PASSWORD" | \
  sudo tee /etc/systemd/system/snap.rag-cli.ragd.service.d/10-secrets.conf >/dev/null
sudo chmod 600 /etc/systemd/system/snap.rag-cli.ragd.service.d/10-secrets.conf
sudo systemctl daemon-reload
sudo snap restart rag-cli.ragd
```

To enable RFP analysis on the daemon, add `Environment=GEMINI_API_KEY=<key>` to the same drop-in.
It is the only variable analysis reads (there is no fallback to `CHAT_API_KEY`), and the key must
belong to a billing-enabled Google project — see [`answer batch --analyze`](usage.md#configuration).

The drop-in file is `root:root 0600`, so the secrets are never world-readable and never pass
through the `snapctl` config store or the `GET /1.0` config summary. `ragd`'s app definition
declares no hardcoded `environment:` values for any of these three keys — a hardcoded value
would be reapplied by `snap run` after systemd and silently override the drop-in, so leaving
them undeclared is what lets this recipe work for a non-default OpenSearch username/password
too, not just the chat key.

> **Applying config changes:** the daemon snapshots config at startup. After changing config
> with `rag set ...`, reload the daemon to pick up the new values — either `sudo snap restart
> rag-cli.ragd`, or send it `SIGHUP` for an in-place reload (re-reads config and rebuilds the
> backend clients without dropping the socket). In-flight operations and chat sessions do not
> survive a full restart.

---

## Socket configuration

Two package-scoped config keys (user-overridable) control the socket:

| Key | Default | Purpose |
|---|---|---|
| `api.socket.group` | `rag` | Host group whose members (plus `root`) are granted access. Enforced by the daemon's `SO_PEERCRED` check, **not** by the socket's file ownership. |
| `api.socket.mode` | `0666` | Octal file mode for the socket. Defaults to world-connectable; the peercred check is the access gate. |

The daemon creates the socket at `$SNAP_COMMON/ragd/unix.socket`
(`/var/snap/rag-cli/common/ragd/unix.socket`) and `chmod`s it to `api.socket.mode`. It does
**not** change the socket's group owner: under strict confinement the snap's seccomp profile
forbids `chown`ing the socket to an arbitrary group, so the socket stays `root`-owned and
world-connectable, and **access is gated entirely by the peer-credential check** — a
connecting process is admitted only if its effective user is `root` or a member of
`api.socket.group` (resolved from the host's passwd/group databases at connect time).

> **Note:** because there is no file-permission (DAC) backstop, any local process can `connect()`
> to the socket — but an unauthenticated peer can do nothing beyond receive an immediate `403`.
> The peer credentials are stamped by the kernel and cannot be spoofed.

To grant a user access, add them to the group and start a fresh login session (or use `newgrp`)
so the new membership is visible to the peercred check:

```bash
# Override the access group if desired (must already exist as a package key)
sudo rag set api.socket.group=rag

# Add a user to the group, then start a new session so the membership takes effect.
# No daemon restart is needed — the peercred check reads group membership live.
sudo usermod -aG rag "$USER"
newgrp rag   # or log out and back in
```

A connection from a user outside the group and not `root` is rejected with HTTP `403` and a
message naming the group to join.

### Using the CLI without `sudo`

The default group, `rag`, usually doesn't exist on a fresh host, so until you act only `root`
can reach the daemon. Running the CLI as `sudo` is **not** a workaround: the snap's `home`
interface doesn't let `root` read files in another user's home directory, so any command that
takes a file from your home fails:

```
$ sudo rag-cli.rag answer batch ./prompt.yaml
Error: loading batch manifest: reading manifest file: open ./prompt.yaml: permission denied
```

Run without `sudo` and give your own user access instead. The quickest way is to point
`api.socket.group` at a group you're already in. The daemon reads this key at startup, so
restart it after the change:

```bash
sudo rag-cli.rag set --package api.socket.group=sudo   # any existing group you belong to
sudo snap restart rag-cli.ragd
rag-cli.rag -v answer batch ./prompt.yaml              # no sudo
```

To keep access narrower than `sudo`, create the dedicated group instead:
`sudo groupadd rag && sudo usermod -aG rag "$USER"`, then start a new login session.

> **Symptom of missing access:** a CLI user who can't reach the daemon falls back to **direct
> mode** without a warning. Direct mode talks to OpenSearch and the inference server itself,
> using `OPENSEARCH_USERNAME`/`OPENSEARCH_PASSWORD`/`CHAT_API_KEY` from your shell, not the
> daemon's drop-in. If those aren't exported, `chat` may work under `sudo` (via `ragd`) while
> `answer batch` without `sudo` can't reach the knowledge base. Older builds then answered every
> question with *"The provided context does not contain enough information to answer this
> question."* without calling the model. Behind a proxy you'd see only the keyword-extraction
> request and no answer request. Current builds stop with a `knowledge base not available in
> direct mode` error instead. Exporting the credentials also makes direct mode work, but routing
> through the daemon keeps the secrets out of your shell and runs the same path as chat and the UI.

---

## Loopback (local REST API over TCP)

The unix socket is unreachable by a browser and awkward for non-CLI local clients (scripts,
another process). `ragd` can **optionally** serve the exact same `/1.0` API over a loopback TCP
listener bound to `127.0.0.1`. This is off by default and controlled by two package-scoped,
user-overridable config keys:

| Key | Default | Purpose |
|---|---|---|
| `api.loopback.enabled` | `false` | Whether the daemon opens the loopback listener at all. |
| `api.loopback.address` | `127.0.0.1:0` | Loopback bind address. `:0` means an OS-assigned port, discovered at runtime. A non-loopback host (e.g. `0.0.0.0:8080` or an empty host `:8080`) is **refused** — the daemon fails to start rather than exposing the API on a LAN. |

```bash
# Enable the loopback listener and restart the daemon to pick it up.
sudo rag set api.loopback.enabled=true
sudo snap restart rag-cli.ragd
```

### Token model

Because `SO_PEERCRED` is unavailable for TCP peers, loopback requests authenticate with a
**per-installation bearer token** rather than by group membership. On first enable the daemon
generates a high-entropy (256-bit) token, persists it owner-only (`0600`) under
`$SNAP_COMMON/ragd/ui.token` so it survives restarts, and reuses it thereafter. The comparison
is constant-time.

The token value is **never read off disk by clients**. Instead the daemon returns it in the
`GET /1.0` config summary, which is already peercred-gated to `root` and access-group members
— exactly the principals the token is scoped to grant. (This mirrors why the token file is not
made group-readable: under strict confinement the daemon cannot `chown` it to a group without
crashing, so delivery over the trusted socket is used instead.)

### Discovering the port and token over the socket

A trusted unix-socket client reads both the resolved port and the token from `GET /1.0` under
`config.loopback`:

```bash
SOCK=/var/snap/rag-cli/common/ragd/unix.socket

# The config summary's loopback section carries enabled/address/url/token/token_path.
curl --unix-socket "$SOCK" http://ragd/1.0 | jq '.metadata.config.loopback'
# {
#   "enabled": true,
#   "address": "127.0.0.1:38283",
#   "url": "http://127.0.0.1:38283",
#   "token": "…64 hex chars…",
#   "token_path": "/var/snap/rag-cli/common/ragd/ui.token"
# }
```

### Calling the API over loopback

Present the token as an `Authorization: Bearer` header (a browser websocket upgrade that
cannot set headers may instead carry it as the `rag_ui_token` cookie):

```bash
SOCK=/var/snap/rag-cli/common/ragd/unix.socket
URL=$(curl -s --unix-socket "$SOCK" http://ragd/1.0 | jq -r '.metadata.config.loopback.url')
TOKEN=$(curl -s --unix-socket "$SOCK" http://ragd/1.0 | jq -r '.metadata.config.loopback.token')

# Authenticated request over the loopback port.
curl -H "Authorization: Bearer $TOKEN" "$URL/1.0"

# The same request without the token is rejected with 403.
curl -i "$URL/1.0"
```

The unix socket and its `SO_PEERCRED` gate are unchanged when the loopback listener is enabled;
the two transports share one handler set and never diverge. To turn the listener back off, `sudo
rag set api.loopback.enabled=false` and restart the daemon; the owner-only token file is inert
while disabled.

> **Inference API key:** the loopback listener serves the same RAG stack, so giving the daemon
> a chat/inference key works exactly as for the socket — via the root-only systemd drop-in in
> [Service management](#service-management), never through config or the token.

---

## CLI integration

The `rag` CLI **detects a running `ragd` automatically**: if the socket exists and the caller
is trusted, knowledge, search, chat, and `answer batch` commands route through the daemon;
otherwise they fall back to constructing backend clients directly (the original behaviour).
No flags or extra steps are required. Detection is skipped under `--debug`, which forces the
direct/offline path.

---

## Quick start over the socket

Any HTTP client that can speak to a unix socket works. With `curl`:

```bash
SOCK=/var/snap/rag-cli/common/ragd/unix.socket

# Discover the API: version, auth state, and feature extensions
curl --unix-socket "$SOCK" http://ragd/

# Server info: snap version and build commit, effective (secret-free) config
# summary, and backend readiness
curl --unix-socket "$SOCK" http://ragd/1.0

# List knowledge bases (sync)
curl --unix-socket "$SOCK" http://ragd/1.0/knowledge

# Hybrid search (sync)
curl --unix-socket "$SOCK" -X POST http://ragd/1.0/search \
  -H 'Content-Type: application/json' \
  -d '{"bases":["project-docs"],"query":"how do I rotate credentials?"}'
```

A trusted root response reports `"auth":"trusted"`; an untrusted caller sees `"untrusted"`.

---

## Response envelope

Every JSON response is one of three shapes. Clients switch on the numeric
`status_code` / `error_code`, not the text status.

```jsonc
// sync — HTTP 200
{ "type": "sync", "status": "Success", "status_code": 200, "metadata": { ... } }

// async — HTTP 202, with Location: /1.0/operations/<uuid>
{ "type": "async", "status": "Operation created", "status_code": 100,
  "operation": "/1.0/operations/<uuid>", "metadata": { /* operation object */ } }

// error — HTTP 4xx/5xx
{ "type": "error", "error_code": 404, "error": "knowledge base not found" }
```

---

## Async operations and events

Long-running work — knowledge-engine init, ingest, export/import, and batch answering —
returns `202` with an operation URL. Poll, long-poll, or cancel it:

```bash
SOCK=/var/snap/rag-cli/common/ragd/unix.socket

# Poll an operation
curl --unix-socket "$SOCK" http://ragd/1.0/operations/<uuid>

# Long-poll until it reaches a terminal state (or N seconds elapse)
curl --unix-socket "$SOCK" "http://ragd/1.0/operations/<uuid>/wait?timeout=30"

# Cancel a cancellable operation
curl --unix-socket "$SOCK" -X DELETE http://ragd/1.0/operations/<uuid>
```

For live progress, subscribe to the events websocket (`GET /1.0/events?type=operation,logging`)
**before** launching the operation to avoid a poll race. Chat is an interactive
websocket-class operation: `POST /1.0/chat` returns an operation whose metadata carries the
websocket URL to dial for streamed tokens and `<think>` blocks.

---

## Endpoint reference

| Method & path | Kind | Purpose |
|---|---|---|
| `GET /` | sync | API discovery: version, auth state, `api_extensions` |
| `GET /1.0` | sync | Server info: snap `version` and build `commit`, config summary, backend readiness |
| `GET /1.0/operations`, `GET /1.0/operations/{id}` | sync | List / inspect operations |
| `GET /1.0/operations/{id}/wait` | sync | Long-poll an operation to completion |
| `DELETE /1.0/operations/{id}` | sync | Cancel a cancellable operation |
| `GET /1.0/operations/{id}/websocket` | ws | Chat session stream |
| `GET /1.0/events` | ws | Operation/logging event stream |
| `GET`/`POST /1.0/knowledge` | sync | List / create knowledge bases |
| `GET`/`DELETE /1.0/knowledge/{name}` | sync | Inspect / delete a base |
| `PATCH /1.0/knowledge/{name}` | sync / async | Set a base's default label (async when backfilling existing data) or review interval |
| `GET`/`DELETE /1.0/knowledge/{name}/sources[/{id}]` | sync | List / inspect / forget sources |
| `POST /1.0/knowledge/{name}/sources/{id}/verify` | sync | Mark an uploaded file as still right ("Looks good"), restarting its review clock |
| `POST /1.0/knowledge/{name}/check` | async | Check URL sources and repository ingests against their origin |
| `POST /1.0/knowledge/{name}/refresh` | async | Re-ingest what changed at the origin, add new repository files, forget removed ones |
| `GET /1.0/knowledge/{name}/groups` | sync | List a base's repository ingests with their token and last check |
| `PATCH /1.0/knowledge/{name}/groups/{id}` | sync | Set a repository ingest's `token_label` without re-ingesting |
| `DELETE /1.0/knowledge/{name}/groups/{id}` | sync | Forget a repository ingest and every file ingested from it |
| `GET /1.0/repo-tokens` | sync | List the daemon's labeled repository tokens (never their values) |
| `PUT`/`DELETE /1.0/repo-tokens/{label}` | sync | Add or replace / remove a repository token (unix socket only) |
| `PUT`/`DELETE /1.0/repo-token-defaults/{forge}` | sync | Set / clear the forge's default repository token |
| `POST /1.0/knowledge/{name}/sources` | async | Ingest (file/URL/batch) |
| `POST /1.0/knowledge/{name}/export` | async | Export a base |
| `POST /1.0/knowledge/import` | async | Import a base |
| `GET`/`POST /1.0/knowledge-subscriptions` | sync / async | List Drive subscriptions / subscribe (first sync as an operation) |
| `POST /1.0/knowledge-subscriptions/check` | sync | Check subscriptions for a newer archive |
| `GET`/`DELETE /1.0/knowledge-subscriptions/{name}` | sync | Inspect / remove a subscription (removing deletes its base) |
| `POST /1.0/knowledge-subscriptions/{name}/sync` | async | Sync a subscription from Drive |
| `POST /1.0/knowledge-engine` | async | Initialise models/pipelines/indexes |
| `GET /1.0/knowledge-engine/models` | sync | List registered models with state, size, and role |
| `DELETE /1.0/knowledge-engine/models/{id}` | sync | Undeploy and delete a model (`?force=true` if in use) |
| `POST /1.0/search` | sync | Hybrid search |
| `POST /1.0/chat` | async (ws) | Start an interactive chat session |
| `POST /1.0/answer/batch` | async | Run a prepared batch manifest (optionally with `kapa_source_groups`) |
| `GET /1.0/kapa/source-groups` | sync | List the kapa.ai project's source groups |
| `POST /1.0/answer/build` | async | Extract questions from a document (spreadsheets return a column choice) |
| `POST /1.0/answer/build/extract` | async | Extract questions from a chosen spreadsheet column |
| `POST /1.0/answer/analyze` | async | Triage RFP documents for manifest generation |
| `POST /1.0/answer/analyze/generate` | async | Generate a complete manifest from a triage token |
| `POST /1.0/answer/check` | sync | Check a manifest without running it |
| `GET /1.0/prompts`, `GET /1.0/prompts/{name}` | sync | Read the prompt templates |
| `PUT /1.0/prompts/{name}` | sync | Customize a prompt template |
| `DELETE /1.0/prompts/{name}` | sync | Reset a prompt to its built-in default |
| `GET /1.0/status` | sync | Live service health, endpoints, and deployed models |
| `GET /1.0/config` | sync | Read the configuration with layer provenance |
| `PUT /1.0/config/{key}` | sync | Set a value in the user layer |
| `DELETE /1.0/config/{key}` | sync | Revert a key to its package value |

The full, authoritative contract is the generated [`rest-api.yaml`](../rest-api.yaml)
OpenAPI specification at the repository root.

---

## Knowledge bases

### Base flags

`GET /1.0/knowledge` and `GET /1.0/knowledge/{name}` report two flags per base, and a
`subscription` object for a base kept in step with a Drive archive:

```json
{ "name": "partner-docs", "index": "rag-snap-context-partner-docs", "health": "yellow", "status": "open",
  "docs_count": "2", "store_size": "35.7kb", "source_count": 2, "legacy": false, "read_only": true }
{ "name": "lxd", "index": "rag-snap-context-lxd", "health": "yellow", "status": "open",
  "docs_count": "3559", "store_size": "41.4mb", "source_count": 0, "legacy": true, "read_only": false }
```

- **`legacy`** — the base was created before v1 knowledge storage. It can only be deleted
  (`DELETE /1.0/knowledge/{name}`, which also removes its v0 source records); every other request
  on it fails with `409`. It lists no sources. See the upgrade steps in
  [INSTALL.md](../INSTALL.md#upgrading-to-v1-knowledge-storage).
- **`read_only`** — the base is maintained by the feature that owns it. It can be searched, used
  in chat and exported; ingest, forget, label changes, delete and import into it fail with `409`.
  OpenSearch itself also rejects document writes to it.
- **`subscription`** — present only for a subscribed base (see
  [Drive subscriptions](#drive-subscriptions)): its `state` (`synced`, `syncing` or `failed`),
  `synced_at` (the last sync) and `synced_modified_at` (the synced archive's modified time in
  Drive). A subscribed base is always `read_only`.

  ```json
  { "name": "maas", "read_only": true, …,
    "subscription": { "state": "synced", "synced_at": "2026-11-20 18:02:11", "synced_modified_at": "2026-11-20 16:29:31" } }
  ```

### Source health

Every source in a custom base has a health state, computed when it is read from its age against
its base's review interval:

| State | When |
|---|---|
| `fresh` | Up to 75% of the interval old |
| `aging` | In the last quarter of the interval |
| `stale` | Older than the interval |
| `update_available` | Its last [check](#check-and-refresh) found the origin changed, or the file gone upstream; until refreshed, whatever its age |
| `error` | Its ingest failed, or its last check or refresh could not read its origin |

Age runs from the later of `last_changed_at` and `last_verified_at` (else `ingested_at`), in
whole days. A source still being ingested has no state. The interval is the base's own, when
set, else the `knowledge.review.days` config value (default `30`); with 30 days a source is
fresh up to 22 days old, aging from 23 to 30, and stale from 31.

Each custom base in the list and detail carries `source_health` (`health` is OpenSearch's index
health, unchanged):

```json
{ "name": "pricing", "health": "yellow", …,
  "source_health": { "review_interval_days": 14, "interval_overridden": true,
                     "counts": { "fresh": 12, "aging": 1, "stale": 1, "update_available": 0, "error": 0 }, "worst": "stale",
                     "auto_check_hours": 24 } }
```

`worst` is absent when no source has a state. `auto_check_hours` is how often `ragd` checks the
base's web pages and repositories on its own (the `knowledge.check.hours` setting), `0` when
automatic checks are off. An automatic check is an ordinary check operation, described
`Checking knowledge base "<name>" (automatic)`; it never refreshes. Each source in the sources list and detail
carries `health`:

```json
"health": { "state": "aging", "age_days": 25, "due_at": "2026-12-01 08:30:00" }
```

Subscribed (Google Drive) bases have neither: their `subscription` state is their health signal.

**Verify a source** — `POST /1.0/knowledge/{name}/sources/{id}/verify` records that someone
checked the source and it is still right. `last_verified_at` becomes now, which restarts its
clock; `verified_by` stays empty (only the time is recorded, so no personal data travels in
exported archives). Returns the source record with its `health`. `404` for an unknown base or
source; `409` for a read-only or legacy base, a source still being ingested, or a source from a web page
or repository (check it against its origin instead: an unchanged source restarts its clock).

```bash
curl -s --unix-socket "$SOCK" -X POST http://ragd/1.0/knowledge/pricing/sources/sku-book.pdf/verify
```

**Set a base's review interval** — `PATCH /1.0/knowledge/{name}` is a partial update: send
`review_interval_days` (1 to 3650) to set the base's own interval, or `null` to return to
`knowledge.review.days`. Fields left out, such as `default_label`, are unchanged; a body with
no field, or an invalid value, is `400`.

```bash
curl -s --unix-socket "$SOCK" -X PATCH http://ragd/1.0/knowledge/pricing \
  -H 'Content-Type: application/json' -d '{"review_interval_days": 14}'
```

### Check and refresh

URL sources and the files of a repository ingest can be compared with their origin and
updated. Uploaded files cannot: they have no origin to read again.

**Check** — `POST /1.0/knowledge/{name}/check` compares without re-embedding anything: a
repository ingest is listed again (one listing per ingest) and each file's blob hash compared;
a web page is fetched and the checksum of its extracted main content compared. Each source
records the result in `check`; a source found unchanged is also verified (its review clock
restarts). **Refresh** — `POST /1.0/knowledge/{name}/refresh` re-ingests what changed: a changed
source's new chunks are written before its old ones are removed, so a failure leaves it serving
its previous content and records the error; files new to a repository ingest's selection are
ingested and files gone from it are forgotten (never on a truncated listing). Unchanged sources
are not re-embedded.

Both take an optional body: `{"source": "<id>"}` for one source, `{"sources": ["<id>", …]}` for
a list of sources (each repository file is compared on its own, so no new files are found, and
uploads among them are counted as `skipped`), `{"group": "<group_id>"}` for one repository
ingest, or nothing for every refreshable source of the base (uploads are counted as `skipped`). Both run as operations, one at a time per base, with `sources_done` / `sources_total`
progress; the finished operation's metadata is the report:

```json
{ "action": "refresh", "base": "docs", "updated": 2, "added": 1, "removed": 1, "unchanged": 14,
  "skipped": 3, "failed": 1,
  "failures": [ { "source": "pricing-page", "error": "fetching https://example.com/pricing: HTTP 503 Service Unavailable" } ] }
```

A check reports `up_to_date`, `update_available`, `removed_upstream`, `added_upstream`, `skipped`,
`failed` and `failures` instead. Errors before the operation starts: `404` for an unknown base,
source or group; `400` for an uploaded source given as `source` or for more than one field; `409` for a read-only or legacy
base, or while a check or refresh of the base runs.

```bash
curl -s --unix-socket "$SOCK" -X POST http://ragd/1.0/knowledge/docs/check
curl -s --unix-socket "$SOCK" -X POST http://ragd/1.0/knowledge/docs/refresh \
  -H 'Content-Type: application/json' -d '{"source": "pricing-page"}'
```

A checked source carries:

```json
"check": { "result": "update_available", "checked_at": "2026-11-24 09:12:03" }
```

with `result` `up_to_date`, `update_available` or `removed_upstream`, and `error` when the last
check or refresh of it failed (the previous `result` is kept). A refresh that replaces the source
clears `check`.

**Repository ingests** — `GET /1.0/knowledge/{name}/groups` lists each repository ingest with its
`group_id`, `origin` (repository), `token_label` (absent when it is read without a token), `branch`,
`path_filter`, `extensions`, `files` (sources it holds) and, once checked, `check` (`checked_at`,
`added_upstream` — matching files not yet ingested — and `error`). `PATCH .../groups/{id}` with
`{"token_label": "canonical"}` (or `""` for no token) sets the token its next check and refresh
use; `400` for a label the daemon does not hold or that is not bound to the repository, `404` for
an unknown base or ingest, `409` for a read-only or legacy base.

**Repository tokens** — labeled tokens, each bound to a forge, host and optional owner, that
repository ingests name with `token_label` (in a batch entry, the repo preview and the PATCH
above). A labeled token is only ever sent within its binding, over https; outside it the entry
fails before any request. Without a label, a repository is read with its forge's default token
where the default's binding fits, and without a token otherwise; `token_label: "none"` always
reads it without one. Repository ingest views carry `token_label`, `token_in_use` (the label
sent, empty for none) and `token_default`.

- `GET /1.0/repo-tokens` lists `label`, `forge`, `host`, `owner`, `last4`, `added_at` and, for
  each forge's default, `default: true`. No response ever contains a token.
- `PUT /1.0/repo-tokens/{label}` with `{"forge": "github", "owner": "canonical", "token": "…"}`
  (or `"forge": "gitea", "host": "git.example.com"`) adds or replaces one and returns its listing;
  `400` for an invalid label, forge, host or token.
- `DELETE /1.0/repo-tokens/{label}` removes one; `404` if unknown.
- `PUT` and `DELETE` are refused with `403` on the loopback listener: tokens are entered from the
  CLI over the unix socket, never through the browser.
- `PUT /1.0/repo-token-defaults/{forge}` with `{"label": "canonical"}` makes a stored token of that
  forge (`github` or `gitea`) the default; `400` for a token of another forge, `404` for an
  unknown label. `DELETE /1.0/repo-token-defaults/{forge}` clears it. Both are allowed on the
  loopback listener: they only choose among stored tokens.

### Source records

`GET /1.0/knowledge/{name}/sources/{id}` (and each entry of the sources list) returns the source
record. Source IDs are unique per base: the same ID in two bases is two independent sources.

```json
{
  "record_type": "source",
  "kb": "partner-docs",
  "generation": "rag-snap-gen-partner-docs-1795057624512",
  "source_id": "pricing",
  "file_name": "pricing.md",
  "content_type": "text/plain; charset=ISO-8859-1",
  "checksum": "a1e39ee5044a21d3a48451dcf4a21399afc52ba3f3a83236fa7557a9bc7ce0f8",
  "index_name": "rag-snap-context-partner-docs",
  "chunk_count": 1,
  "chunk_size": 1024,
  "chunk_overlap": 200,
  "content_length": 56,
  "label": "upstream",
  "status": "completed",
  "language": "en",
  "origin": { "kind": "upload", "location": "pricing.md" },
  "ingested_at": "2026-11-19 03:07:04",
  "updated_at": "2026-11-19 03:07:04",
  "last_checked_at": "2026-11-19 03:07:04",
  "last_changed_at": "2026-11-19 03:07:04",
  "last_verified_at": null,
  "verified_by": "",
  "review_interval_days": null,
  "description": "",
  "description_source": ""
}
```

| Field | Meaning |
|---|---|
| `origin.kind` | `upload`, `url`, `github` or `gitea` |
| `origin.location` | The file name, the URL, or `<repository>:<path>` (`owner/repo` on GitHub, `host/owner/repo` on Gitea) |
| `origin.version` | For a repository file, its blob hash at ingest time |
| `origin.group_id` | For a repository file, the repository ingest (branch, path filter, extensions) it came from |
| `ingested_at` | First ingest; kept across re-ingests |
| `last_checked_at` | Last ingest of this source |
| `last_changed_at` | Last ingest that changed its content (checksum) |
| `last_verified_at` | When the source was last verified ("Looks good"); `null` until then; kept across re-ingests |
| `verified_by`, `review_interval_days`, `description`, `description_source` | Kept across re-ingests and empty for now: `verified_by` is never recorded, and the review interval is set per base, not per source |
| `health` | The source's health state (see [Source health](#source-health)); absent while it is being ingested and in a subscribed base |
| `check` | The last [check or refresh](#check-and-refresh) against the origin, for URL and repository sources; absent until the first |
| `generation` | The index holding the base's content right now; changes when the base is replaced |

Times are `yyyy-MM-dd HH:mm:ss` in UTC. `file_path` is no longer returned; `origin` replaces it.

### Conflicts (`409`)

| Request | When |
|---|---|
| `POST /1.0/knowledge` | The base exists, a legacy base of that name exists (delete it first), or a Drive subscription uses the name |
| `POST /1.0/knowledge/{name}/sources` | The base is read-only or legacy; or a single file/URL source already exists and `force` is not set |
| `DELETE /1.0/knowledge/{name}/sources/{id}` | The base is read-only or legacy |
| `PATCH /1.0/knowledge/{name}` | The base is read-only or legacy |
| `POST /1.0/knowledge/{name}/sources/{id}/verify` | The base is read-only or legacy, the source is still being ingested, or it comes from a web page or repository |
| `POST /1.0/knowledge/{name}/check`, `…/refresh` | The base is read-only or legacy, or a check or refresh of it is running |
| `DELETE /1.0/knowledge/{name}` | The base is subscribed to a Drive archive (remove the subscription instead), or read-only |
| `GET /1.0/knowledge/{name}/sources/{id}` | The base is legacy |
| `POST /1.0/knowledge/import`, `POST /1.0/knowledge/gdrive/import` | The named target base is read-only, or a Drive subscription uses the name |
| `POST /1.0/knowledge-subscriptions` | The name is used by a base or another subscription |
| `POST /1.0/knowledge-subscriptions/{name}/sync` | A sync of the subscription is running |
| `DELETE /1.0/knowledge-subscriptions/{name}` | A sync of the subscription is running |
| `POST /1.0/search` | One of `bases` is legacy (checked before anything is searched) |

These conflicts are returned before any operation starts. The error names the base and what to do:

```json
{ "type": "error", "error_code": 409,
  "error": "knowledge base 'partner-docs' is read-only: it can be searched, used in chat and exported, but its sources, labels and the base itself cannot be changed or deleted" }
{ "type": "error", "error_code": 409,
  "error": "knowledge base was created before v1: delete 'lxd' with 'knowledge delete lxd' and re-create it" }
```

### Export and import

`POST /1.0/knowledge/{name}/export` writes an archive in format version 2: `data.json` (chunks with
their embeddings), `sources.json` (source and repository-group records) and `manifest.json`
(counts, the embedding model that produced the vectors, and the base's settings such as its
default label). The layout is described in [usage.md](usage.md#knowledge-export).

`POST /1.0/knowledge/import` (and `POST /1.0/knowledge/gdrive/import`) **replace** rather than
merge:

- A new base is created with the archive's content, and the archive's default label is applied.
- An existing base with content is refused unless `force` is `true`. With `force`, the archive is
  loaded beside the current content and the base switches to it in one step once it is complete,
  so afterwards the base holds exactly the archive's sources. Until then, searches keep using the
  previous content; if the import fails or is cancelled, the base is left unchanged.
- A read-only target is refused with `409` before the operation starts.

The operation fails before anything is written when the archive is refused. Each error starts
with `incompatible archive:`:

- the manifest is not version `2` (an archive from before v1, or with no version): re-export it
  with the current release;
- the archive was built with a different embedding model or model version (the error names both);
- `data.json` or `sources.json` holds a different number of chunks or sources than the manifest
  records, or `manifest.json` is missing (an incomplete export).

Only one import or other rebuild of a base runs at a time. A second one fails, naming the process
that holds the base and since when.

---

## Drive subscriptions

A subscription keeps a local base in step with an archive in a Google Drive folder, so a team can
publish a pre-built knowledge base (a `knowledge export` archive) and everyone syncs it instead of
building it. The daemon uses its own Drive connection (made with
`POST /1.0/knowledge/gdrive/connect`, or from the UI); every endpoint that talks to Drive
answers `412` with `not connected to Google Drive: connect a Google account first` until it has
one.

- **Matching:** a subscription follows a folder and an exact archive file name. When the folder
  holds several files with that name, the one uploaded last wins, whether it was uploaded as a new
  file or as a new version of the old one.
- **Updates:** an archive counts as new when its Drive checksum differs from the one last synced,
  so uploading the same archive again is not an update.
- **Read-only:** a subscribed base is read-only. It can be searched, used in chat and exported,
  and only its sync changes it. `DELETE /1.0/knowledge/{name}` refuses it with `409`; remove the
  subscription instead, which deletes the base.
- **Names:** a subscription's name and the base names share one namespace. Creating, importing
  into or subscribing under a name used by a base or a subscription is refused with `409`, even
  when that subscription's first sync failed and no base exists yet.

### Subscribe

```bash
curl --unix-socket "$SOCK" -X POST http://ragd/1.0/knowledge-subscriptions \
  -H 'Content-Type: application/json' \
  -d '{"url": "https://drive.google.com/drive/folders/1HQn…", "archive": "maas-export.tar.gz"}'
```

`name` is optional and defaults to the archive name without `-export.tar.gz` (`maas` above). The
request is checked before anything is recorded: a taken name is `409`, a folder holding no archive
of that name is `404` (the error names the folder and the archive), and Drive access errors are
reported as for resolve (`404` not found, `403` no access, `502` otherwise). The response is an
operation running the first sync, which creates the base. If the first sync fails, the
subscription stays, in state `failed` with its error, and keeps the name; sync it again to retry.

### List and inspect

`GET /1.0/knowledge-subscriptions` lists every subscription, and
`GET /1.0/knowledge-subscriptions/{name}` returns one (`404` for an unknown name):

```json
{
  "name": "maas",
  "folder_id": "1HQn…",
  "folder_url": "https://drive.google.com/drive/folders/1HQn…",
  "folder_name": "Product archives",
  "archive_name": "maas-export.tar.gz",
  "state": "synced",
  "synced_file_id": "15lH…",
  "synced_md5": "9c050883…",
  "synced_modified_at": "2026-11-20 16:29:31",
  "synced_exported_at": "2026-11-20 16:25:02",
  "synced_at": "2026-11-20 18:02:11",
  "last_check_result": "up_to_date",
  "last_checked_at": "2026-11-20 18:02:11",
  "created_at": "2026-11-20 18:01:40"
}
```

| Field | Meaning |
|---|---|
| `folder_name` | The folder's name in Drive, recorded when subscribing and refreshed by each check; absent when Drive could not name it |
| `state` | `synced`, `syncing` (a sync holds the base) or `failed` (see `last_error`) |
| `synced_*` | The archive last synced: its Drive file ID, checksum and modified time, and when it was exported (from its manifest); absent until a sync succeeds |
| `synced_at` | When the last sync succeeded |
| `last_check_result` | `up_to_date`, `update_available` or `archive_missing`, from the last check or sync |
| `last_error` | Why the last sync failed; the base keeps its previous content |

A sync that stopped without recording its outcome (the daemon was killed mid-sync) is reported as
`failed` with `the last sync was interrupted`.

### Check

`POST /1.0/knowledge-subscriptions/check` checks the subscriptions named in `names` (all when the
body is empty) against Drive, records each result and returns it. A subscription that cannot be
checked carries its `error`, and the others are still checked:

```json
[
  { "name": "maas", "result": "update_available",
    "archive": { "id": "1Abc…", "name": "maas-export.tar.gz", "size": 52428800,
                 "modified": "2026-11-27T09:12:00.000Z", "md5": "4f1e…", "created": "2026-11-27T09:12:03.000Z" } },
  { "name": "lxd", "error": "the connected Google account cannot access this URL — reconnect with an account that has access" }
]
```

### Sync

`POST /1.0/knowledge-subscriptions/{name}/sync` (body `{"force": true}` optional) returns an
operation that downloads the newest archive, checks it as an import does, and switches the base to
it in one step: until then searches use the previous content, and a failed sync leaves it in
place. When the newest archive is the one already synced, the operation succeeds at once with
`"up_to_date": true` in its metadata and downloads nothing, unless `force` is set. A second sync,
or a remove, while one runs is refused with `409` (`'maas' is already syncing: …`).

### Remove

`DELETE /1.0/knowledge-subscriptions/{name}` deletes the base and then the subscription, and
returns `{"name": …, "sources_removed": …}`. If the base cannot be deleted, the subscription is
kept so the request can be retried.


### Publish

Publishing uploads a base as `<name>-export.tar.gz` to a Drive folder, for others to subscribe
to. It uses a separate publish connection with the `drive.file` scope (only files this app
creates), so the read-only connection never gains write access:

```bash
# Start the publish consent; open consent_url in a browser.
curl --unix-socket "$SOCK" -X POST http://ragd/1.0/knowledge/gdrive/publish/connect
# GET /1.0/knowledge/gdrive/status now reports it under "publish".
curl --unix-socket "$SOCK" -X POST http://ragd/1.0/knowledge/docs/publish \
  -H 'Content-Type: application/json' \
  -d '{"folder_url": "https://drive.google.com/drive/folders/1HQn…"}'
```

`POST /1.0/knowledge/{name}/publish` returns an operation that reports `bytes_done` /
`bytes_total` while uploading and ends with `file` (`id`, `name`, `size`, `web_link`),
`removed` (this account's older uploads of the archive moved to the Drive trash, keeping the
newest two) and `warnings` (the base's health warning, and any upload that could not be trashed).
It is refused before starting: `404` for an unknown base; `400` for a missing or non-folder
`folder_url`, a base with no sources, or no publish connection; `409` for a subscribed or legacy
base, or one locked by a check, refresh, rebuild or another publish; `412` when Google Drive is
not configured (`gdrive.client.id` / `gdrive.client.secret` unset).
`POST /1.0/knowledge/gdrive/publish/disconnect` deletes only the publish token.

---

## Search

`POST /1.0/search` takes a `query`, the `bases` to search, and an optional `count` (default 15).
It returns hits ordered by relevance score, highest first:

```bash
curl --unix-socket "$SOCK" -X POST http://ragd/1.0/search \
  -H 'Content-Type: application/json' \
  -d '{"bases":["default","docs"],"query":"kafka","count":4}' | jq '.metadata'
```

```json
[
  { "score": 9.1,  "base": "docs",    "source_id": "b1", "created_at": "2026-11-01", "label": "canonical", "content": "…", "matched": true },
  { "score": 7.5,  "base": "default", "source_id": "a1", "created_at": "2026-11-01", "label": "canonical", "content": "…", "matched": true },
  { "score": 0,    "base": "default", "source_id": "a2", "created_at": "2026-11-01", "label": "canonical", "content": "…", "matched": false },
  { "score": -1.0, "base": "docs",    "source_id": "b2", "created_at": "2026-11-01", "label": "canonical", "content": "…", "matched": false }
]
```

- **`count` caps the total across all bases.** Searching two bases with `count: 4` returns at most
  4 hits: the best 4 across both, not 4 from each. To see more, raise `count`.
- **`matched` tells whether a hit matches the query.** It's `true` when the relevance score is
  above 0. The score comes from the cross-encoder reranker, and a positive score means the reranker
  judges the passage relevant. Search always returns the nearest chunks, even for a term that
  appears nowhere in the bases, so read `matched` rather than assuming every hit is relevant.
  The CLI and the web UI show matched hits and hide the rest as "similar results".
- **kapa.ai hits always match.** With `kapa_groups` (see [kapa.ai source groups](#kapaai-source-groups)),
  up to `count` kapa.ai hits follow the local ones with `"matched": true`. Their scores are
  rank-derived (1, ½, ⅓, …), not reranker scores, so the threshold below doesn't apply to them.
- Clients should use `matched` rather than comparing scores themselves: the threshold belongs to
  the server and may change with the reranker. A hit without `matched` comes from an older daemon;
  treat it as matching.

### The match threshold

`matched` is `true` when `score > 0`. The threshold is exclusive, so a score of exactly 0 does
not match.

The score is the output of the cross-encoder reranker (by default
`ms-marco-MiniLM-L-12-v2`, deployed by `knowledge init`). It reads the query and the chunk together
and outputs a **relevance logit**: sigmoid(score) is its estimate of the probability that the
chunk is relevant to the query. That makes 0 the reranker's own decision boundary, not a tuned
number:

| Score | Probability of relevant | Typical meaning |
|---|---|---|
| +8 | ~99.9% | Clearly answers the query |
| +2 | ~88% | Relevant |
| 0 | 50% | Boundary: does not match |
| −4 | ~2% | Unrelated |
| −10 | ~0% | Noise |

Scores are not normalized to 0–1 and can't be compared across rerankers. Some things to know:

- Short keyword queries tend to score lower than full questions, so a relevant chunk can land
  just below 0 and show up as a similar result.
- The reranker reads about the first 512 tokens of each chunk.
- The threshold only filters the candidates retrieval found; it can't add results.

---

## kapa.ai source groups

kapa.ai is a remote retrieval source used alongside the local knowledge bases. `ragd` builds its
kapa.ai client once at startup from `kapa.enabled` and `kapa.project.id` (config) and
`KAPA_API_KEY` (environment; `KAPA_PROJECT_ID` overrides the project). The key is never read from
config: give it to the daemon in the same root-only systemd drop-in as `CHAT_API_KEY`, then
`sudo snap restart rag-cli.ragd`.

```bash
curl --unix-socket "$SOCK" http://ragd/1.0/kapa/source-groups
# {"type":"sync", …, "metadata": {"configured": true,
#   "groups": [{"id": "74e10295-…", "name": "MAAS"}, {"id": "2ac5de52-…", "name": "Landscape"}]}}
```

- `configured: false` with an empty `groups` list means kapa.ai is disabled or its project id or
  API key is missing. `configured: true` with an empty list is a project with no groups.
- A failing kapa.ai request (rejected key, unreachable host) returns **502** instead of an empty list.

A batch manifest selects groups by id with `kapa_source_groups`; absent or empty means no kapa.ai
retrieval:

```json
{"version": "1.0", "knowledge_bases": ["maas"],
 "kapa_source_groups": ["74e10295-…"],
 "questions": [{"id": "Q1", "question": "How does MAAS commission servers?"}]}
```

Chat sessions and search take a selection the same way. `POST /1.0/chat` accepts
`"kapa_source_groups": [...]` (a session otherwise starts with none), and its operation metadata
reports the effective `kapa_groups` and `kapa_unavailable` (also inside `chat` when resuming a saved
chat, which restores its selection). On the websocket, `{"type": "set-active-kapa-groups",
"kapa_groups": [...]}` changes the selection and is acknowledged by an `active-kapa-groups` frame
carrying the effective selection, or an `error` when kapa.ai is not configured. A non-fatal
`warning` frame reports a kapa.ai request that failed during a turn; the turn still completes.
`POST /1.0/search` accepts `"kapa_groups": [...]`, with or without `bases`. kapa.ai hits follow the
local ones, with base `kapa.ai` and label `kapa-canonical`. When kapa.ai cannot be applied, the
local hits are returned and the response's top-level `warnings` says why.

Each result records what grounded it under `retrieved`, for example
`"retrieved": {"local": 30, "kapa": 14}`, so you can confirm kapa.ai took part in a daemon run
(the CLI's results file carries the same counts). Problems that degrade a run without failing it are
listed under the operation metadata's `warnings` key: groups selected while kapa.ai is not configured, or a kapa.ai request failing for
one question. The run continues on local knowledge in both cases. A problem that recurs across
questions is one entry naming them (`questions Q1, Q3: …`, with ids past the tenth counted as
`and N more`), so an outage does not produce one entry per question.

---

## Prompt templates

Three templates drive generation: `chat_system_prompt` (interactive chat),
`answer_system_prompt` (batch answering), and `source_rules` (the grounding block appended to a
batch manifest's custom prompt). The daemon owns them, stores customizations in
`$SNAP_COMMON/ragd/prompts.json`, and seeds every chat session and batch run it starts from that
store — so a prompt saved here is what `rag-cli.rag chat`, `answer batch`, and the web UI all use.

Each prompt is returned with its effective `value`, the built-in `default` it falls back to, and a
`customized` flag, so a client can show the default for comparison and offer a meaningful reset
without a second request.

```bash
# Read all three (in the order the CLI presents them).
sudo curl -s --unix-socket /var/snap/rag-cli/common/ragd/unix.socket \
  http://localhost/1.0/prompts | jq '.metadata[] | {name, customized}'

# Customize one.
sudo curl -s --unix-socket /var/snap/rag-cli/common/ragd/unix.socket -X PUT \
  -H 'Content-Type: application/json' \
  -d '{"value": "You are a terse assistant. Answer in one sentence."}' \
  http://localhost/1.0/prompts/chat_system_prompt

# Reset it to the built-in default (idempotent).
sudo curl -s --unix-socket /var/snap/rag-cli/common/ragd/unix.socket -X DELETE \
  http://localhost/1.0/prompts/chat_system_prompt
```

Semantics worth knowing:

- **Prompts are resolved when work starts.** A chat session or batch operation keeps the prompts
  it began with; an edit applies to the *next* session or run, never to one already in flight.
- **Empty values are rejected** (400). Resetting is an explicit `DELETE`, so clearing an editor
  cannot silently discard a customization.
- **A value equal to the default clears the override**, so `customized` never lies and a future
  release's improved default is not shadowed by a stale identical copy.
- **Only overrides are stored.** A prompt you never customized always resolves to the built-in
  default of the installed release.
- Prompts are machine-global, like knowledge bases: any caller authorized to reach the API can
  change them.

---

## Status

`GET /1.0/status` probes the three external services **at request time** and reports the daemon
itself. It is the API behind the web UI's Status page and the analogue of `rag-cli.rag status`.

Each service reports a `state` of `running`, `unreachable`, or `not configured` (no endpoint
resolved — nothing is broken, nothing is configured), plus its resolved `endpoint`. Services
degrade **independently**: an unreachable OpenSearch never fails the request or hides Tika's
version. Probes run concurrently under a short timeout, so a fully-down stack answers in seconds.

```bash
sudo curl -s --unix-socket /var/snap/rag-cli/common/ragd/unix.socket \
  http://localhost/1.0/status | jq '.metadata'
```

Per-service detail:

- **`opensearch`** — the configured embedding and rerank model IDs (`models`), and the models
  OpenSearch actually has deployed (`deployed_models`, from `_plugins/_ml/models/_search` filtered
  to `model_state: DEPLOYED`). Each configured model carries a `deployed` flag. **A configured
  model ID that is not deployed breaks retrieval, and nothing else reports it until a search
  fails** — this flag is how you see it. Fix it with `rag-cli.rag knowledge init`.
- **`inference`** — the LLM model name the chat backend serves (`llm_model`). When the backend
  cannot list models (AWS Bedrock's OpenAI-compatible route, or any `chat.api=anthropic` setup),
  this is the configured `chat.model`, and with `chat.api=anthropic` health is a connection check
  only, so no tokens are spent. With no `chat.model` configured there, the entry is `unreachable`
  with guidance. Under `chat.api=anthropic`, the optional `temperature` in chat and
  answer-batch request bodies is accepted but ignored.
- **`tika`** — the Tika server version (`version`).
- **`ragd`** — the API version and the enabled listeners (unix socket, and the loopback address
  when the loopback listener is on). The localhost token is never included.

## Configuration

`GET /1.0/config` returns the effective configuration, sorted by key, each entry naming the
`layer` it resolves from: `user` when an override exists, otherwise `package`. Deprecated keys are
hidden, exactly as `rag-cli.rag get` hides them. An overridden entry also carries the
`package_value` a revert would restore.

Writes go to the **user** layer — the same override `sudo rag-cli.rag set <key>=<value>` writes —
and follow the same rules: a key that does not already exist is rejected (the API overrides keys,
it never creates them), and deprecated keys are read-only.

```bash
# Read the configuration with its layer provenance.
sudo curl -s --unix-socket /var/snap/rag-cli/common/ragd/unix.socket \
  http://localhost/1.0/config | jq '.metadata.keys[] | {key, value, layer}'

# Override a key (user layer).
sudo curl -s --unix-socket /var/snap/rag-cli/common/ragd/unix.socket -X PUT \
  -H 'Content-Type: application/json' -d '{"value": "9000"}' \
  http://localhost/1.0/config/chat.http.port

# Revert it to the packaged value.
sudo curl -s --unix-socket /var/snap/rag-cli/common/ragd/unix.socket -X DELETE \
  http://localhost/1.0/config/chat.http.port
```

**Secrets never come back out.** The service credentials (`OPENSEARCH_USERNAME`,
`OPENSEARCH_PASSWORD`, `CHAT_API_KEY`, `KAPA_API_KEY`) are environment variables and are not config keys at all.
The config keys that *are* secrets — any key whose last segment is `secret`, `password`, or
`token`, today `gdrive.client.secret` — are redacted on read: the key is listed and stays
writable, but its value is replaced with `<redacted>`. They are write-only through the API.
### `POST /1.0/answer/batch`

Runs a prepared batch manifest, in the JSON shape of the CLI's YAML manifest, as an async
operation. While it runs, the metadata carries `questions_total`, `questions_done`, and `results`,
which grows as each answer is produced. On completion it adds `generated_at`, `model` and `prompt`.

**Judging.** Unless the body sets `"judge": false`, each answer is judged by Gemini as it is
produced, against the chunks it was grounded on (see [Judging the answers](usage.md#judging-the-answers)).
A judged run adds the following to the metadata:

| Key | When | Meaning |
|---|---|---|
| `phase` | Always | `answering`, then `judging` once every question is answered, then `done` |
| `judged_done`, `judged_total` | Judged runs | Verdicts so far, against answers so far |
| `results[].judgment` | Once that row is judged | `{confidence, rating, issues, comment}`, or `{error}` for a row that could not be judged |
| `judge` | On completion of a judged run | `{model, green, yellow, red, not_judged, consistency, consistency_error?, consistency_findings?, consistency_discarded?}`. Each finding is `{rows: [{row, phrase}], comment, broad?}`, listed once for the run; a `broad` one was applied to no row. A verdict whose score the consistency check lowered carries `pre_consistency_confidence` |
| `judge_unavailable` | Judging is on but cannot run | Why, for example a missing `GEMINI_API_KEY` in the daemon's service environment. The run proceeds unjudged |

Results are published before their verdicts, so a client can show answers while they are judged.
Judging never fails the operation. A daemon that will judge advertises `answer_judge` in
`api_extensions`. Turning judging off with `judge.enabled=false` removes the entry and adds no
`judge_unavailable`, since that is a choice, not a fault.

### `POST /1.0/answer/build`

Derives a batch manifest from an uploaded RFP/RFI document. Accepts
`multipart/form-data` with a `file` field (PDF, DOCX, XLSX, or CSV) and an
optional `refine` field (`"false"` to skip the LLM refinement pass; refinement
is on by default). Runs as an async operation whose completion metadata depends
on the document kind:

- **Free-text (PDF, DOCX):** questions are extracted in one pass and published
  under the `questions` key (each `{id, question, source?}`), for interactive
  client-side review.
- **Spreadsheet/CSV (XLSX, CSV):** the question column cannot be reliably
  guessed, so the operation does **not** extract on this pass. It parses the
  document into tables and completes with a discriminated response —
  `needs_column: true`, an opaque `build_token`, the parsed `tables` (each with
  its `header` row and, per column, `sample` cells and `avg_len`), and a
  heuristic `suggested` `{table_index, column_index}`. The client picks a column
  and calls `POST /1.0/answer/build/extract`.

This endpoint does **not** persist a manifest or run the batch. Tika parses XLSX
(and PDF/DOCX); CSV is parsed directly. Advertised via the `answer_build` entry
in `api_extensions`; the two-pass spreadsheet flow via `answer_build_columns`.

### `POST /1.0/answer/build/extract`

Extracts questions from one column of a table parsed and staged by a prior
`POST /1.0/answer/build` call — no re-upload, no re-parse. JSON body:
`{build_token, table_index, column_index, id_column_index?, min_length?, refine?}`
(`id_column_index` defaults to `-1` = auto-number; `min_length` defaults to 20).
Runs as an async operation and publishes the questions under the `questions` key
— the same shape a free-text build produces. An unknown or expired `build_token`
returns `400` (re-upload the document); a column that yields no questions after
the `min_length` filter fails the operation with a column-naming message so the
client can pick a different column or lower the minimum without starting a batch
run.

### `POST /1.0/answer/analyze/sheets`

Lists a document's sheets so a client can offer a tab scope before analysis.
`multipart/form-data` with the document in `file`. Synchronous: returns `{format, sheets}`, where
each sheet has `position` (1-based, workbook order), `name` and `data_rows`. It makes no model
call, needs no API key and stages nothing. A CSV is one sheet; a PDF or DOCX returns an empty
`sheets` list. An unsupported file type, a workbook with no tables or a CSV that does not
parse is a `400`; a workbook that cannot be converted because
Tika is unavailable is a `500` saying so.

### `POST /1.0/answer/analyze`

First of the two RFP-analysis passes. `multipart/form-data`: `file` is the RFP, and any
number of repeated `context` fields are supporting documents. An optional `instructions`
field carries the operator's free-text instructions (granularity, scope, which questions to
include). They are applied to every analysis call for the session, including generation,
without being sent again. Over 4,000 characters is a `400` before any operation starts.
An optional `sheets` field scopes a spreadsheet RFP's tabs: a JSON object mapping sheet names
(matched ignoring case) or 1-based positions to `answer`, `context` or `exclude`, for example
`{"1":"context","2":"answer","3":"answer"}`. A key is matched against sheet names before
positions, so a client that has the sheet list should send names: in a workbook with tabs
named `1` or `2`, a position key can name a different tab. Once any sheet is named, unnamed sheets are
excluded. A malformed `sheets` value, or one sent with a primary document that is not an `.xlsx`,
is a `400` before any operation starts. A sheet the workbook lacks, or a scope with nothing to
answer, fails the operation before any model call, with a message listing the sheets.
Runs as an async operation and publishes `analysis_token`, `expires_at`, `model`, `triage`,
`report`, `instructions` (the instructions the session is working to, empty when none) and,
for a spreadsheet, `sheets`: every sheet with `position`, `name`, `data_rows` and its resolved
`scope`. The scope is staged with the token, so generation applies it without it being sent again.

`triage` is what the model found without generating anything: the RFP's identity, its
section structure with the id prefix each section uses, an estimated question count,
`openstack_in_scope`, and `multi_field_answers`. `report` says per document whether it was
read `native`ly (a PDF, as bytes) or `converted` — no model API accepts a spreadsheet or a
word-processor document, so those become table-preserving Markdown first, and a client
should show which happened.

Returns `400` when analysis is not configured or no API key is present in the environment;
the key never appears in any response. An upload larger than the staging bound is rejected
before anything is conveyed, naming the limit and the measured value.

The staged entry holds the conveyed document **content**, not a reference to it — base64
PDF bytes have no server-side handle to point at — so the session is bounded by bytes as
well as by count, and its TTL is short. `expires_at` is published so a client can tell the
operator their session has a lifetime.

### `POST /1.0/answer/analyze/generate`

Second pass. JSON body: `{analysis_token, answer_words, answer_limit, openstack?, accept_shortfall?, retry_questions?}` —
`answer_limit` is `"hard"` or `"soft"`, and `openstack` (`"sunbeam"` or `"charmed"`) is
meaningful only when the triage reported OpenStack in scope. The documents are **not**
re-uploaded; generation runs against the set the token refers to.

Publishes `manifest` (in the shape `POST /1.0/answer/batch` accepts, so a client can post
it back unchanged), `check` (see below) and `model`. An unknown or expired token returns
`400` stating that the session expired and the documents must be uploaded again — a
recoverable error, so a client should return to its upload step rather than dead-ending.

The metadata also carries the prompt's two halves: `prompt_generated`, the part the model
wrote, and `prompt_appended`, the rules rag-cli adds. `prompt_generated` (trimmed) +
`"\n\n"` + `prompt_appended` is exactly `manifest.prompt`, so a client can let the first be
edited and re-join it without being able to touch the rules. Both are omitted together when
the prompt does not end with the exact rules block; show the prompt whole and read-only
then.

A truncated response, or an **empty** response at the model's output ceiling, fails the
operation rather than completing with a short manifest, and **cannot be accepted**. On a
reasoning model the output ceiling covers the model's own reasoning, so an empty response is
a budget failure and must never be read as "the model found nothing".

A question count materially short of the triage estimate, from an extraction that finished
normally, also fails the operation — but as a decision for the operator, not a dead end. The
failed operation's metadata carries a `shortfall` object; read it rather than parsing the
error text:

```json
{
  "expected": 220, "produced": 53,
  "finish_reason": "STOP", "answer_tokens": 9214, "ceiling": 65536,
  "effort": "low", "next_effort": "medium",
  "sections": [
    {"name": "A.1 Functional Requirements", "id_prefix": "FR_", "estimated": 95, "produced": 31},
    {"name": "A.2 Non-Functional Requirements", "id_prefix": "NFR_", "estimated": 115, "produced": 22}
  ]
}
```

A section's `produced` is `-1` when it has no id prefix to attribute questions by. The
produced questions stay on the session (they are not sent to the client). Post the same token
and interview answers again with **one** of:

- `"accept_shortfall": true` — continue from the retained questions without extracting them
  again. The completed metadata carries `shortfall_accepted: {expected, produced}`, which a
  client should record with the manifest.
- `"retry_questions": true` — re-run only the extraction, at `next_effort`. Refused when
  `next_effort` is empty (already at the highest effort).

Either flag on a session holding no shortfall, or both together, is a `400`. The session's
lifetime is unchanged, so an expired token is still the expired-session `400`.

### `POST /1.0/answer/check`

Checks a manifest without running it. Accepts the same JSON body as
`POST /1.0/answer/batch`; answers no question, calls no model, and stores nothing.
Synchronous.

Returns the question and domain counts, `domain_matches` (how many questions each pattern
would route, resolved with the run's own routing so the check cannot disagree with a run),
`prompt` assertions (`no_context_rule`, `directness_rule`, `domain_text_rule`,
`length_stated`, `length_hard`), and `findings` at two severities. An entry in
`domain_matches` routing exactly one question also carries `only_question: {id, text}` and
`context_preview`, so a client can show the question beside the context attached to it —
informational only, never a finding:

- `defect` — would fail a run, or names a retrieval target that contributes nothing.
- `warning` — will run, but may not be intended. A pattern reserved for a section with no
  questions yet is the canonical example, so a zero-match pattern is never a defect.

`references_checked` and `kapa_checked` are reported **separately**, and each is `false`
when that check did not run: the knowledge store may be unreachable, and this daemon does
not wire kapa retrieval at all, so it cannot report whether a source group exists. A client
must present a check that did not run as such rather than implying it passed.
