## Context

`pkg/storage` has two layers:

- `storage` (unexported interface: `Set`, `SetDocument`, `Get`, `Unset` on dot-paths) is
  the raw key-value backend. `SnapctlStorage` is the only implementation that is wired up.
- `config` sits over a `storage`. It nests keys under `config.<layer>.`, flattens on read,
  applies `package` → `user` precedence, and rejects `user` writes for keys absent from the
  merged view.

Writers today:

- `rag set` / `rag set --package` (`cmd/cli/config/set.go`)
- `PUT` / `DELETE /1.0/config/{key}`, user layer (`internal/api/handlers_config.go`).
  `GET /1.0/config` returns `writable: true` unconditionally.
- `knowledge init` through the daemon: `recordModelID` (`internal/api/handlers_engine.go`)
  writes model IDs at the package layer. A failed write is already non-fatal: the ID is
  still published in operation metadata, with `<key>_persisted: false`.
- the snap hooks, which call `snapctl` directly and are unaffected by this change

The first consumer outside snapd is a Juju Kubernetes charm, where **`juju config` is the
single source of truth** for every setting. The charm renders the config, and nothing inside
the workload may change it. A value written by `ragd` would either be overwritten on the
next `config-changed`, or diverge silently from what `juju config` reports.

`storage.NewFileConfig` already exists. It is a read-only flat `key="value"` reader behind
the CLI's `--debug --config` flags. It does not implement the layered model, and it stays
as it is.

## Goals / Non-Goals

**Goals:**

- `ragd` and the CLI run unmodified in a container given two environment variables.
- Reads on the file store are indistinguishable from snapctl through the `Config`
  interface: same layers, precedence, flattening and value types.
- Every write path fails cleanly and visibly on the file store, and clients can find out in
  advance that config is read-only.
- The snap is unchanged: with neither variable set, every code path is what it is today.

**Non-Goals:**

- A writable file store. If a non-charm container use case needs one later, it can be added
  behind its own variable without changing the format.
- Watching the file for changes. A reload stays SIGHUP (`pebble signal HUP ragd`) or a
  restart.
- Remote access to `ragd`, or container user and group provisioning.

## Decisions

### D1. The file store implements `storage`, not `Config`

`fileStorage` implements the four `storage` methods over one JSON document. `config` stays
as it is, so layering has exactly one implementation.
*Alternative rejected:* a second `Config` implementation, as `NewFileConfig` does. That
would duplicate the precedence logic, and the copies would drift.

### D2. Selection by `RAG_CONFIG_FILE`, defaulting to snapctl

`NewConfig()` returns the file store when `RAG_CONFIG_FILE` is non-empty, else snapctl.
No auto-detection by probing for `snapctl` or `$SNAP`: an explicit variable is
unambiguous, and a snap install never sets it.

### D3. On-disk format: JSON, same shape as snapctl's `config` document

```json
{"config": {"package": {"chat": {"http": {"host": "opensearch"}}}, "user": {}}}
```

The format is JSON so that `Get` returns exactly the value types snapctl's JSON output
yields, and `config.GetString` callers see no difference. Both layers are kept, so that
`GET /1.0/config` provenance keeps meaning something. The suggested mapping for a charm is:
charm defaults go in `package`, and options the operator set explicitly with `juju config`
go in `user`. A file that is missing or fails to parse is a startup error naming the path.
An externally rendered file that is absent is a deployment bug, and must not quietly become
an empty config.

### D4. The file store is read-only

`Set`, `SetDocument` and `Unset` return `storage.ErrReadOnly` without touching the file.
`storage.IsWritable(cfg)` reports whether a store accepts writes. It checks for an optional
`Writable() bool` method and defaults to true, so existing `Config` implementations and test
fakes need no change. The layered config implements it from its storage (the file store opts
out), and the debug `NewFileConfig` reports false. Each write path then handles it:

- **`GET /1.0/config`** reports `writable: s.ctx.Config.Writable()`.
- **`PUT` / `DELETE /1.0/config/{key}`** respond `409 Conflict` with
  "configuration is managed externally (RAG_CONFIG_FILE) and cannot be changed through
  rag-cli". The read-only check comes before the unknown-key and deprecated-key checks, so
  the caller gets the reason that actually applies.
- **`rag set`** (both layers) fails with the same message.
- **`knowledge init`**: no change. `recordModelID` already logs the failed write and
  publishes `embedding_model_id` / `rerank_model_id` with `_persisted: false`. The charm
  collects the IDs from the operation metadata. Where they are kept is charm design: peer
  relation data, or an action result the operator copies into `juju config`.

*Alternative rejected:* a writable store with `flock` and atomic rename. It costs locking
and crash-safety code, and its writes would be clobbered by the next charm render anyway.

### D5. One state-dir resolver

A new `paths.StateDir()` returns `RAG_STATE_DIR`, else `$SNAP_COMMON`, else `os.TempDir()`.
It replaces the five copies of the `env.SnapCommon()`-with-temp-fallback pattern. Relative
locations (`ragd/unix.socket`, `ragd/ui.token`, `ragd/prompts`, `ragd/chats`) are unchanged,
so a snap install resolves byte-identical paths. The CLI's `apiclient.SocketPath` uses the
same resolver, so `rag` inside the container finds the daemon's socket.
`handlers_engine.go`'s export scratch directory stays on `os.TempDir()`, because it is
ephemeral by design.

The prompt store and chat store stay writable under the state dir. They are user data, not
config.

### D6. `rag status` without snapd

`statusStruct` calls `snapctl.Services()` only when `env.Snap()` is non-empty, matching the
guard `cmd/cli/main.go` already uses for its usage text. Outside a snap the services map is
empty and the rest of the status is reported.

## Snap packaging

No new plugs, interfaces, bundled binaries or hook changes. `snapcraft.yaml` gains no
`environment:` entries. Setting `RAG_CONFIG_FILE` in the snap would make its config
read-only and move it off snapctl, so the snap must never set it. That is documented next
to the `ragd` app's existing environment comment.

## Secrets

No new secrets. `OPENSEARCH_USERNAME`, `OPENSEARCH_PASSWORD`, `CHAT_API_KEY`,
`GEMINI_API_KEY` and `KAPA_API_KEY` stay environment-only, and must not be rendered into the
config file. The redaction of secret-shaped values in `GET /1.0/config` applies unchanged.

## Risks / Trade-offs

- **[The browser UI's settings page assumes it can write]** → It already reads `writable`.
  Task 4.3 verifies it renders the read-only state correctly.
- **[Model IDs are not persisted after `knowledge init` in a container]** → This is
  intended. They are reported in operation metadata, which already exists for this case.
  The charm owns persisting them.
- **[A secret is rendered into the file by mistake]** → Same exposure as snapctl. The
  documentation states that secrets are environment-only.

## Migration Plan

None for snap users. Nothing changes unless the variables are set. The rock adopts the
variables and removes its `SNAP_COMMON` bridge in a follow-up to `charmed-rag-snap-rock`.
Rollback is to unset the variables.
