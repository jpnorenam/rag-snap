# Spec Delta

## MODIFIED Requirements

### Requirement: Report Google Drive connection status

The daemon SHALL expose `GET /1.0/knowledge/gdrive/status` (authenticated) returning whether Drive import is `configured` (both `gdrive.client.id` and `gdrive.client.secret` are set), whether a valid token is `connected`, whether an OAuth flow is `pending`, and, when available, the connected `account` and any last-flow `error`. It SHALL also return a `publish` object with the same `connected`, `pending`, `account` and `error` fields for the separate publish connection. The response SHALL NOT include the access token, refresh token, or any OAuth URL containing a secret.

#### Scenario: Credentials not configured

- **WHEN** `gdrive.client.id` or `gdrive.client.secret` is unset and the UI requests status
- **THEN** the response reports `configured: false` so the UI can render the not-configured state

#### Scenario: Connected

- **WHEN** a valid Drive token is stored and the UI requests status
- **THEN** the response reports `configured: true` and `connected: true`, with the account when the API exposes it

#### Scenario: No token stored

- **WHEN** credentials are configured but no valid token is stored and no flow is pending
- **THEN** the response reports `configured: true`, `connected: false`, `pending: false`

#### Scenario: Read-only connected, publishing not

- **WHEN** a read-only token is stored but no publish token
- **THEN** the response reports `connected: true` and `publish.connected: false`

## ADDED Requirements

### Requirement: Connect and disconnect publishing

The daemon SHALL expose `POST /1.0/knowledge/gdrive/publish/connect` and `POST
/1.0/knowledge/gdrive/publish/disconnect` (authenticated). Connect SHALL start the same loopback
OAuth flow as `gdrive/connect` but for the `drive.file` scope, return a `consent_url`, and store
the resulting token as the publish token; its progress SHALL be reported under `publish` in the
status. A publish flow and a read-only flow SHALL NOT supersede each other. Disconnect SHALL
delete only the publish token.

#### Scenario: Connecting for publishing

- **WHEN** credentials are configured and a client posts to `gdrive/publish/connect`
- **THEN** the daemon returns a `consent_url`, and after consent the status reports `publish.connected: true`

#### Scenario: Disconnecting publishing

- **WHEN** a client posts to `gdrive/publish/disconnect`
- **THEN** status reports `publish.connected: false` and `connected` is unchanged

### Requirement: Publish a base as an operation

The daemon SHALL expose `POST /1.0/knowledge/{name}/publish` (authenticated) with body
`{"folder_url": "<drive folder link>"}`, running the publish as an operation (resource
`knowledge: /1.0/knowledge/<name>`) that reports `bytes_done` / `bytes_total` while uploading and
puts the result (`file_id`, `file_name`, `size`, `web_link`, `removed`, `warnings`) in its
metadata. It SHALL respond 404 for an unknown base, 400 for a missing or non-folder URL, an empty
base, or a missing publish connection, 409 for a subscribed or legacy base, and 412 when Google
Drive is not configured (no OAuth client), before starting the operation.

#### Scenario: Publishing

- **WHEN** a client posts a folder URL for a base with sources and publishing is connected
- **THEN** the daemon returns an operation that ends with the uploaded file's id, name, size and link

#### Scenario: Not connected for publishing

- **WHEN** no publish token is stored
- **THEN** the daemon responds 400 saying to connect for publishing, without starting an operation
