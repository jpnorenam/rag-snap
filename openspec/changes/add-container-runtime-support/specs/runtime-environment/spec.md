## ADDED Requirements

### Requirement: Config store is selected by RAG_CONFIG_FILE

The system SHALL use a file-backed config store when the `RAG_CONFIG_FILE` environment
variable is non-empty, and the snapctl-backed store otherwise. The selection SHALL apply
identically to the `rag` CLI and the `ragd` daemon. The system SHALL NOT infer the backend
from the presence of `snapctl` or `$SNAP`.

#### Scenario: Snap install is unaffected

- **WHEN** `rag` or `ragd` runs with `RAG_CONFIG_FILE` unset
- **THEN** all configuration is read and written through snapctl, as before this change

#### Scenario: File store selected in a container

- **WHEN** `ragd` starts with `RAG_CONFIG_FILE=/etc/rag-cli/config.json` and no snapd present
- **THEN** it reads its configuration from that file
- **AND** it makes no snapctl calls for configuration

### Requirement: File store preserves the layered config model on read

The file store SHALL hold the same nested document snapctl holds under `config`, with
`package` and `user` layers, serialised as JSON. Through the `Config` interface its reads
SHALL behave identically to the snapctl store: the same precedence (`user` over `package`),
the same flattened dot-keys and value types, and the same per-layer provenance.

#### Scenario: User layer takes precedence

- **WHEN** the file holds `chat.http.port=8324` at the `package` layer and `9000` at the `user` layer
- **THEN** reading `chat.http.port` returns `9000`
- **AND** `GET /1.0/config` reports it with layer `user` and package value `8324`

### Requirement: File store is read-only

The file store SHALL never modify the config file. Every write through the `Config`
interface (set, set-document, unset, at either layer) SHALL fail with a read-only error
stating that configuration is managed externally through `RAG_CONFIG_FILE`. The store SHALL
report itself as not writable, so callers can check before attempting a write.

#### Scenario: CLI set is refused

- **WHEN** an operator runs `rag set chat.http.port=9000` (or `rag set --package …`) with `RAG_CONFIG_FILE` set
- **THEN** the command fails with the "managed externally" error
- **AND** the config file is unchanged

#### Scenario: Model IDs are reported, not persisted

- **WHEN** `knowledge init` runs through `ragd` with the file store selected
- **THEN** the operation metadata reports `embedding_model_id` and `rerank_model_id` with `_persisted` false
- **AND** the operation does not fail and the config file is unchanged

### Requirement: File store fails loudly on a missing or invalid file

The file store SHALL fail every read with an error naming the path, and `ragd` SHALL fail
startup, when `RAG_CONFIG_FILE` names a file that does not exist, cannot be read, or does not
parse as the expected JSON document. The store SHALL NOT treat such a file as empty configuration.

#### Scenario: Missing file

- **WHEN** `ragd` starts with `RAG_CONFIG_FILE` naming a path that does not exist
- **THEN** startup fails with an error naming that path

#### Scenario: Invalid JSON

- **WHEN** the config file contains invalid JSON
- **THEN** config reads fail with an error naming the file

### Requirement: Config changes are applied by reload

When the config file is replaced, `ragd` SHALL apply the new values after it receives its
reload signal (SIGHUP) or is restarted, using the same reload path as the snapctl store.

#### Scenario: Re-rendered file is picked up on SIGHUP

- **WHEN** the file is rewritten with a new `knowledge.http.host` and `ragd` receives SIGHUP
- **THEN** `ragd` rebuilds its OpenSearch client against the new host

### Requirement: State directory is resolved from RAG_STATE_DIR

The system SHALL resolve one state directory for daemon-owned files: `RAG_STATE_DIR` when
non-empty, else `$SNAP_COMMON` when non-empty, else the system temporary directory. The unix
socket (`ragd/unix.socket`), the localhost token (`ragd/ui.token`), the prompt store
(`ragd/prompts`) and the chat store (`ragd/chats`) SHALL live under it. The CLI's daemon
client SHALL dial the socket at the same resolved location.

#### Scenario: Snap paths are unchanged

- **WHEN** `ragd` runs in the snap with `RAG_STATE_DIR` unset
- **THEN** the socket is at `$SNAP_COMMON/ragd/unix.socket`, as before this change

#### Scenario: Container state volume

- **WHEN** `ragd` and `rag` run with `RAG_STATE_DIR=/var/lib/rag-cli`
- **THEN** `ragd` creates its socket at `/var/lib/rag-cli/ragd/unix.socket`
- **AND** `rag` connects to the daemon at that path

### Requirement: Status reports without snapd

`rag status` SHALL query snap services only when `$SNAP` is set. Outside a snap it SHALL
report its remaining sections and omit the services listing, rather than failing.

#### Scenario: Status in a container

- **WHEN** `rag status` runs with `$SNAP` unset
- **THEN** it succeeds and reports backend and configuration status without a services section
