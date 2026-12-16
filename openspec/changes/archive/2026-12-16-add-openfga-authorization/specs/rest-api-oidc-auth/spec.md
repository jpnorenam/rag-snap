## MODIFIED Requirements

### Requirement: Remote admission is limited to administrators

When no authorization backend is configured, the daemon SHALL admit an OIDC principal only if at least one of its groups is listed in `auth.admin.groups` (comma-separated). An authenticated principal outside those groups SHALL receive `403` with a message stating that the account is not authorized for this instance.

When authorization is configured (see `authorization-model`), every authenticated OIDC principal SHALL be admitted, and each request SHALL be authorized per route as defined by `rest-api-authorization`.

In both modes, an unauthenticated remote request to `/1.0/...` SHALL receive `401` with `error_reason: "login_required"` (`error_code` stays the numeric status).

#### Scenario: Admin group member admitted

- **WHEN** a principal whose groups include an entry of `auth.admin.groups` calls `GET /1.0/knowledge`
- **THEN** the request is served

#### Scenario: Other authenticated user denied without authorization backend

- **WHEN** authorization is not configured and a validly authenticated principal with no admin group calls `GET /1.0/knowledge`
- **THEN** the daemon answers `403`

#### Scenario: Other authenticated user admitted with authorization backend

- **WHEN** authorization is configured and a validly authenticated principal with no admin group calls `GET /1.0/knowledge`
- **THEN** the request is served with the list filtered to the bases they can view

#### Scenario: Unauthenticated request asks for login

- **WHEN** a remote request has neither a bearer token nor a session cookie
- **THEN** the daemon answers `401` with `error_reason: "login_required"` (`error_code` stays the numeric status)
