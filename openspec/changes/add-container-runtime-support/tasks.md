## 1. Read-only file config store

- [x] 1.1 Add `pkg/storage/file_storage.go`: a `fileStorage` implementing `storage` over one JSON document shaped like snapctl's `config` (design D1, D3). `Get` returns `ErrorNotFound` for unset keys
- [x] 1.2 Fail with an error naming the path when the file is missing, unreadable or invalid JSON. Never treat it as empty
- [x] 1.3 Add `storage.ErrReadOnly`. `Set`, `SetDocument` and `Unset` return it without touching the file (design D4)
- [x] 1.4 Add `storage.IsWritable(cfg)`, which checks an optional `Writable() bool` method (true by default): false for the file store and for the debug `NewFileConfig`. An optional method rather than a `Config` interface change, so existing test fakes stay valid
- [x] 1.5 Select the backend in `storage.NewConfig()`: `RAG_CONFIG_FILE` non-empty → file store, else snapctl (design D2)

## 2. Tests

- [x] 2.1 `pkg/storage/file_storage_test.go`: nested reads, absent key → `ErrorNotFound`, missing file and invalid JSON errors name the path, every write returns `ErrReadOnly` and leaves the file byte-identical
- [x] 2.2 Run the existing `config_test.go` read cases (precedence, flattening, layer separation) against the file store as well as the in-memory fake
- [x] 2.3 Test `NewConfig()` selection with and without `RAG_CONFIG_FILE`

## 3. Write paths

- [x] 3.1 `internal/api/handlers_config.go`: set `writable` from `Config.Writable()`. `PUT`/`DELETE` return `409` "managed externally" when not writable, checked before the other validation
- [x] 3.2 Handler tests for `writable: false`, plus `409` on `PUT` and `DELETE`, against a read-only config
- [x] 3.3 `cmd/cli/config/set.go`: report the read-only error clearly for both `set` and `set --package`
- [x] 3.4 Confirm `recordModelID` reports `_persisted: false` against a read-only store, and add a test if none covers it
- [x] 3.5 Update the swagger annotations for the new `409` responses and run `make spec`

## 4. State directory and status

- [x] 4.1 Add a resolver (`pkg/paths.StateDir()`): `RAG_STATE_DIR` → `$SNAP_COMMON` → `os.TempDir()` (design D5), with a unit test for the precedence
- [x] 4.2 Use it in `internal/api/config.go` (`ResolveSocketConfig`), `internal/api/token.go`, `internal/api/prompts.go`, `internal/api/chats.go` and `internal/apiclient/client.go`. Keep the relative paths unchanged and update the `$SNAP_COMMON` comments. Leave the export scratch dir on `os.TempDir()`
- [ ] 4.3 (partial: `ConfigTable` already hides edit and revert when `writable` is false, and the read-only notice in `StatusScreen.tsx` now says the config is managed externally instead of suggesting `sudo rag-cli.rag set`. Not yet verified in a browser) Browser UI: verify the settings view renders `writable: false` as read-only (no edit or revert affordances, explanatory notice). Check compliance with the `ui-conventions` skill: both themes, a keyboard-only pass, `--vf-*` tokens, and all four view states
- [x] 4.4 Guard `snapctl.Services()` in `cmd/cli/basic/status.go` with `env.Snap() != ""` (design D6)

## 5. Documentation

- [x] 5.1 `docs/usage.md`: add a "Running outside a snap" section covering `RAG_CONFIG_FILE` (format, example, read-only, reload with SIGHUP, secrets stay in the environment) and `RAG_STATE_DIR`
- [x] 5.2 `docs/rest-api.md`: document `writable: false` and the `409` on config writes
- [x] 5.3 Update `CLAUDE.md` ("Runtime requirement: snapctl-backed config"), `CONTRIBUTING.md` and the project context in `openspec/config.yaml`: snapctl is the default store, not the only one
- [x] 5.4 Add a comment by the `ragd` app in `snap/snapcraft.yaml` saying the snap must never set `RAG_CONFIG_FILE`

## 6. Validation

- [x] 6.1 `make all` (tidy fmt vet lint spec-check test build). `pkg/snap_store`'s `TestSnapInfo` calls the live Snap Store and failed once with HTTP 429. It passed on rerun
- [ ] 6.2 Snap regression: build and install the snap, then confirm `rag get`/`rag set`, `ragd` start, socket path, `PUT /1.0/config` and `writable: true` are unchanged
- [x] 6.3 Off-snap: run `bin/ragd` with `RAG_CONFIG_FILE` and `RAG_STATE_DIR` set, then check `bin/cli get`, `status` (no services section), that `set` is refused, `GET /1.0/config` reports `writable: false`, and a SIGHUP after editing the file picks up the new value
- [ ] 6.4 In `charmed-rag-snap-rock`: drop the `SNAP_COMMON` bridge from `start-ragd.sh`, set both variables, and pass `tests/smoke.sh` with `EXPECT_RAGD=1`
