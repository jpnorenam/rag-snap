## Why

rag-cli is being packaged as an OCI image (a rock, `charmed-rag-snap-rock`) for a Juju
Kubernetes charm. The image stages the published snap's binaries, but `ragd` cannot start
in a container. All configuration goes through `snapctl`, and there is no snapd in the
container. `storage.NewConfig()` hardcodes the snapctl backend, so the first config read at
startup fails.

Two smaller snapd assumptions follow from it:

- Every persistent path the daemon owns (unix socket, localhost token, prompt store, chat
  store) and the socket path the CLI dials are derived from `$SNAP_COMMON`. They fall back
  to `os.TempDir()`, which is not a persistent volume.
- `rag status` calls `snapctl services` unconditionally and fails outside a snap.

The rock currently bridges the paths by exporting `SNAP_COMMON` itself, and cannot bridge
the config store at all. This change makes both explicit, supported runtime options without
changing how the snap behaves.

## What Changes

- **Selectable, read-only file config store.** `storage.NewConfig()` uses a new **file
  store** when `RAG_CONFIG_FILE` is set, and the snapctl store otherwise. The default is
  unchanged. The file holds the same nested `config.package.*` / `config.user.*` document
  that snapctl holds, so layering, flattening and provenance read identically. The file
  store is **read-only**: it is rendered by whatever manages the deployment (for the
  Kubernetes charm, `juju config` is the single source of truth). `rag set`, `PUT` and
  `DELETE /1.0/config/{key}`, and `knowledge init`'s model-ID persistence all fail cleanly
  with a "managed externally" error instead of writing.
- **Config writability is advertised.** `GET /1.0/config` reports `writable` from the
  selected store instead of a hard-coded `true`, so the browser UI renders a read-only view.
  `PUT` and `DELETE` return `409 Conflict` when the store is read-only. `knowledge init`
  keeps reporting resolved model IDs in its operation metadata with `_persisted: false`,
  which is how a charm collects them.
- **State directory override.** A single resolver returns the directory for daemon state:
  `RAG_STATE_DIR` if set, else `$SNAP_COMMON`, else the temp dir as today. The socket, token,
  prompt store, chat store and the CLI's daemon client all use it.
- **`rag status` outside a snap.** When `$SNAP` is unset, `status` skips the snap service
  listing instead of failing, and reports the other sections as usual.
- **Spec correction.** The `rest-api-server` requirement still says configuration comes
  only from snapctl and that the API exposes no writable config resource. `rest-api-config`
  added `PUT`/`DELETE /1.0/config/{key}` since. The requirement is rewritten to name the
  selected config store and to defer writes to `rest-api-config`.
- **Reload.** `ragd` already re-reads config on `SIGHUP`. After re-rendering the file, a
  manager signals it (`pebble signal HUP ragd`) or restarts it.

External services touched: none. OpenSearch, the inference server and Tika are reached
exactly as before. Only where their addresses are stored changes.

New config keys: none. Two new **environment variables**, neither of them a secret:

- `RAG_CONFIG_FILE`: path of the config file. Selects the read-only file store.
- `RAG_STATE_DIR`: daemon state directory.

User-facing surface: no new commands or flags. `rag status` output changes only outside a
snap (no services section). Documentation to update: `docs/usage.md` (a "Running outside a
snap" section covering both variables), `CLAUDE.md` and `CONTRIBUTING.md` (both say config
is snapctl-only), and `openspec/config.yaml`'s project context.

### Out of scope

- Network reachability of `ragd` from other pods. It stays unix socket plus an opt-in
  loopback listener. A non-loopback listener is a separate, security-reviewed change.
- Socket access for non-root clients in a container (`api.socket.group` must name an
  existing group). That is image configuration, not code.
- Any change to the snap's hooks, `snapcraft.yaml`, or the snapctl backend.

## Capabilities

### New Capabilities

- `runtime-environment`: how rag-cli selects its config store and resolves its state
  directory, inside and outside a snap. This includes the file store's on-disk contract
  (format, read-only semantics, error cases) and the `RAG_CONFIG_FILE` / `RAG_STATE_DIR`
  precedence.

### Modified Capabilities

- `rest-api-server`: "Configuration is read from snapctl, not the API" becomes
  backend-neutral (the selected config store). Its writable-config statement is aligned with
  `rest-api-config`. The socket path requirement names the resolved state directory instead
  of `$SNAP_COMMON`.
- `rest-api-config`: `writable` reflects the selected store, and writes against a read-only
  store are rejected with a conflict error.

## Impact

- `pkg/storage/`: new `file_storage.go` implementing the `storage` interface (writes return
  `ErrReadOnly`), a `Writable()` method on `Config`, and backend selection in `NewConfig()`.
  The existing debug `NewFileConfig` reports `Writable() == false`.
- `internal/api/handlers_config.go`: `writable` from the store, with `409` on a read-only store.
- `cmd/cli/config/set.go`: a clear error naming `RAG_CONFIG_FILE` when the store is read-only.
- New `pkg/paths` (or similar) state-dir resolver. Its call sites:
  `internal/api/config.go` (`ResolveSocketConfig`), `internal/api/token.go`,
  `internal/api/prompts.go`, `internal/api/chats.go`, `internal/apiclient/client.go`.
- `cmd/cli/basic/status.go`: services lookup guarded by `$SNAP`.
- No dependency changes. No locking is needed: rag-cli never writes the file.
- Consumers: the `charmed-rag-snap-rock` image drops its `SNAP_COMMON` bridge and sets
  `RAG_CONFIG_FILE=/etc/rag-cli/config.json` and `RAG_STATE_DIR=/var/lib/rag-cli`. The charm
  renders that file from `juju config`, and collects model IDs from `knowledge init`
  operation metadata.
