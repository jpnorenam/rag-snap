## ADDED Requirements

### Requirement: Drive endpoints are restricted to administrators for remote principals

Because the Google Drive connection is shared by the whole instance, all `/1.0/knowledge/gdrive/*` endpoints SHALL be served only to administrators when the caller is an OIDC principal. A non-admin OIDC principal SHALL receive `403`. Local principals SHALL be unaffected.

#### Scenario: Non-admin cannot import from Drive

- **WHEN** a non-admin OIDC principal calls `POST /1.0/knowledge/gdrive/import`
- **THEN** the API answers `403` and starts no operation

#### Scenario: Administrator can use Drive

- **WHEN** an OIDC principal in an admin group calls `GET /1.0/knowledge/gdrive/status`
- **THEN** the connection status is returned
