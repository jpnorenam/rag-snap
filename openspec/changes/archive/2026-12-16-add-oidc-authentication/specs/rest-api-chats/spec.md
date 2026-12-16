## ADDED Requirements

### Requirement: Saved chats are scoped to the principal that saved them

Saved chats SHALL be stored per principal:
- Local principals SHALL keep the existing store under the daemon state directory (`ragd/chats`).
- Each OIDC principal SHALL have a private store at `ragd/users/<key>/chats`, where `<key>` is the hex SHA-256 of the issuer, a zero byte, and the subject.

`GET /1.0/chats`, `GET /1.0/chats/<id>`, `DELETE /1.0/chats/<id>`, saving from a chat session, and resuming a saved chat SHALL resolve only within the caller's own store. Administrators SHALL NOT be able to read or delete other principals' chats through the API. A chat id that is not in the caller's store SHALL return `404`.

#### Scenario: Users see only their own chats

- **WHEN** two OIDC principals each save a chat and one of them requests `GET /1.0/chats`
- **THEN** the response lists only that principal's chat

#### Scenario: Another user's chat id is not found

- **WHEN** a principal requests `GET /1.0/chats/<id>` for a chat saved by another principal
- **THEN** the API answers `404`

#### Scenario: Local store unchanged

- **WHEN** a local principal lists chats after this change is deployed
- **THEN** the chats saved before the change are still listed
