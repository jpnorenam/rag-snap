## MODIFIED Requirements

### Requirement: Token discoverable by trusted clients

The daemon SHALL return the token value in the `GET /1.0` config summary when the loopback listener is enabled and the caller is a local principal, so that a trusted client reaching the daemon over the unix socket can obtain it without reading the owner-only file. Returning the token there is safe because `GET /1.0` is peercred-gated to `root` and members of the access group, which are exactly the principals the token is meant to grant. The daemon SHALL NOT include the token in any response to an OIDC principal, including administrators, because the token grants local-principal access.

#### Scenario: Trusted client reads the token over the socket

- **WHEN** a peercred-authorized client requests `GET /1.0` and the loopback listener is enabled
- **THEN** the config summary includes the current localhost token value

#### Scenario: Token absent when listener disabled

- **WHEN** the loopback listener is disabled
- **THEN** the config summary does not include a token value

#### Scenario: Token never returned to remote principals

- **WHEN** an OIDC principal with admin rights requests `GET /1.0` on the remote listener while the loopback listener is enabled
- **THEN** the response does not include the localhost token
