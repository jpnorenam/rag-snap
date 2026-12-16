## MODIFIED Requirements

### Requirement: Configuration is read from snapctl, not the API

The daemon SHALL read all of its configuration (service hosts, ports, TLS flags, model IDs,
and the `api.socket.*` keys) from the selected config store at startup, and SHALL re-read it
when it receives a reload signal. The selected store is the snapctl store by default, or the
file store when `RAG_CONFIG_FILE` is set, as defined by `runtime-environment`. Writes to
configuration through the API SHALL be limited to those defined by `rest-api-config`, and
SHALL go to the same selected store.

Secrets (`OPENSEARCH_USERNAME`, `OPENSEARCH_PASSWORD`, `CHAT_API_KEY`) SHALL be provided to the
daemon via environment variables, never via config or the API.

#### Scenario: Config is loaded at startup

- **WHEN** the daemon starts
- **THEN** it reads its configuration from the selected config store
- **AND** it constructs its OpenSearch, inference, and Tika clients from those values

#### Scenario: Config is re-read on reload

- **WHEN** the daemon receives its reload signal after the stored config has changed
- **THEN** it re-reads the configuration and rebuilds its service clients

#### Scenario: API config writes reach the selected store

- **WHEN** a client sets a user override through `rest-api-config` while the file store is selected
- **THEN** the override is written to the config file, not to snapctl
