## MODIFIED Requirements

### Requirement: Local authentication via socket group membership

The daemon SHALL authenticate every connection using a transport-aware check that resolves the request to a principal:
- Connections on the unix socket SHALL be authenticated by the peer's operating-system credentials (`SO_PEERCRED`). Access is granted if and only if the peer's effective user is `root` or is a member of the configured `api.socket.group`.
- Connections on the loopback listener SHALL be authenticated by the localhost bearer token (see the `rest-api-localhost-auth` capability), because `SO_PEERCRED` is unavailable for TCP peers.
- Connections on the remote listener SHALL be authenticated by OIDC (see the `rest-api-oidc-auth` capability).

A connection granted access through the unix socket or the loopback listener SHALL resolve to a local principal with access to all endpoints. Remote principals SHALL be admitted and scoped as defined by `rest-api-oidc-auth` and, where configured, the authorization capability. A denied unix-socket connection SHALL receive a `403` error with a message naming the group the user must join.

#### Scenario: Member of the access group is granted access

- **WHEN** a process owned by a user in the `api.socket.group` connects to the socket
- **THEN** the daemon grants the connection full access to the API as a local principal

#### Scenario: Root is granted access

- **WHEN** a process owned by `root` connects to the socket
- **THEN** the daemon grants the connection full access to the API as a local principal

#### Scenario: Non-member is denied with guidance

- **WHEN** a process owned by a user not in the access group and not `root` connects
- **THEN** the daemon returns a `403` error
- **AND** the error message states the user must be a member of the configured access group

#### Scenario: Loopback connection uses token authentication

- **WHEN** a request arrives on the loopback listener rather than the unix socket
- **THEN** the daemon authenticates it by the localhost token, not by `SO_PEERCRED`

#### Scenario: Remote connection uses OIDC authentication

- **WHEN** a request arrives on the remote listener
- **THEN** the daemon authenticates it by an OIDC bearer token or session cookie, not by `SO_PEERCRED` or the localhost token

## ADDED Requirements

### Requirement: Server info reports the caller's identity

`GET /1.0` SHALL include an `identity` object describing the caller (next to the existing `auth: "trusted"` string, which is unchanged for compatibility):
- `method`: one of `peercred`, `token`, `oidc`;
- `kind`: `local` or `oidc`;
- `admin`: a boolean;
- for OIDC principals only, `name` (the display name), `subject` and `groups`.

The object SHALL NOT include tokens, cookies or the refresh token.

#### Scenario: Remote user sees their identity

- **WHEN** a signed-in OIDC principal requests `GET /1.0`
- **THEN** `identity` reports `method: "oidc"`, their display name, subject, groups and admin flag

#### Scenario: Local caller

- **WHEN** a peercred-authorized client requests `GET /1.0` over the unix socket
- **THEN** `identity` reports `method: "peercred"`, `kind: "local"`, `admin: true`
