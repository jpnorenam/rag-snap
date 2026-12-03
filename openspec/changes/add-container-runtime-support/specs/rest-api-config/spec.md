## MODIFIED Requirements

### Requirement: Write access follows API authentication and is advertised

Config mutations SHALL be gated by the same authentication as other mutating endpoints (socket
peercred or the localhost bearer token) — both listener's authenticated callers may write. The
`writable` field in `GET /1.0/config` SHALL report the caller's effective write permission so
clients can render a read-only view instead of offering writes that would fail. When the
selected config store is read-only (the file store defined by `runtime-environment`),
`writable` SHALL be false for every caller, and `PUT /1.0/config/{key}` and
`DELETE /1.0/config/{key}` SHALL respond with `409 Conflict`, stating that configuration is
managed externally, and SHALL change nothing. The read-only check SHALL take precedence over
unknown-key, deprecated-key and missing-override validation.

#### Scenario: Authenticated caller may write

- **WHEN** a caller authenticated via the loopback token requests `GET /1.0/config` and the snapctl store is selected
- **THEN** `writable` is true and `PUT`/`DELETE` requests from the same caller are accepted

#### Scenario: Unauthenticated caller rejected

- **WHEN** a client without valid credentials sends `PUT /1.0/config/{key}`
- **THEN** the daemon responds with the standard authentication error and nothing is written

#### Scenario: Read-only store is advertised

- **WHEN** an authenticated caller requests `GET /1.0/config` while the file store is selected
- **THEN** `writable` is false

#### Scenario: Write against a read-only store

- **WHEN** an authenticated caller sends `PUT /1.0/config/chat.http.port` while the file store is selected
- **THEN** the daemon responds with `409 Conflict` and a "managed externally" message
- **AND** the config file is unchanged
