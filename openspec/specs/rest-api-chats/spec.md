# rest-api-chats Specification

## Purpose

Expose saved chats as a REST collection on the daemon so clients can list, search, fetch,
and delete persisted conversations. The store lives under `$SNAP_COMMON` alongside the
prompt store, keyed per chat so it survives snap refreshes and tolerates corrupt files.
## Requirements
### Requirement: Saved chats are a listable REST resource

The API SHALL provide `GET /1.0/chats` returning saved chat summaries newest-first by
last-updated time. A summary SHALL include the chat's id, title, created and last-updated
timestamps, model name, saved knowledge-base set, and turn count — but NOT the full
transcript. An optional `search` query parameter SHALL filter results by case-insensitive
substring match against title and transcript content. The endpoints SHALL follow the
daemon's standard response envelope and require the same authentication as other `/1.0`
resources.

#### Scenario: Listing saved chats

- **WHEN** a client sends `GET /1.0/chats` with three chats saved
- **THEN** the response lists three summaries ordered newest-first, each with id, title, timestamps, model, bases, and turn count

#### Scenario: Server-side search filter

- **WHEN** a client sends `GET /1.0/chats?search=tika`
- **THEN** only chats whose title or transcript contains "tika" (case-insensitive) are returned

#### Scenario: Empty store lists cleanly

- **WHEN** no chats have been saved and a client sends `GET /1.0/chats`
- **THEN** the response is a successful sync response with an empty list

### Requirement: A saved chat can be fetched with its transcript

The API SHALL provide `GET /1.0/chats/{id}` returning the full saved chat, including the
ordered transcript. An unknown id SHALL return a 404 error response.

#### Scenario: Fetching a chat

- **WHEN** a client sends `GET /1.0/chats/{id}` for an existing chat
- **THEN** the response contains the summary fields plus the full ordered transcript

#### Scenario: Unknown id

- **WHEN** a client requests a chat id that does not exist
- **THEN** the API returns a 404 error response

### Requirement: Saved chats can be deleted

The API SHALL provide `DELETE /1.0/chats/{id}` removing the saved chat. Deleting an
unknown id SHALL return 404. Deletion SHALL NOT affect any live session that was resumed
from that chat; a later `/save` from such a session SHALL recreate the record under the
same id.

#### Scenario: Deleting a chat

- **WHEN** a client sends `DELETE /1.0/chats/{id}` for an existing chat
- **THEN** the chat no longer appears in `GET /1.0/chats`

#### Scenario: Deleting does not break a resumed session

- **WHEN** a session resumed from a chat is live and that chat is deleted
- **THEN** the session continues unaffected and a subsequent save recreates the stored chat

### Requirement: Chat store persists under $SNAP_COMMON

The daemon SHALL persist saved chats under `$SNAP_COMMON/ragd/` (alongside the prompt
store) so they survive snap refreshes and revision rollbacks. Each chat SHALL be stored
as its own file keyed by id, so one corrupt file cannot take down the whole store: a
chat that fails to parse SHALL be skipped from listings with a logged warning, never a
failed request. If the store path cannot be resolved or created, saving SHALL fail with
a clear error while all other chat functionality keeps working.

#### Scenario: Chats survive a snap refresh

- **WHEN** chats are saved and the snap is refreshed to a new revision
- **THEN** `GET /1.0/chats` still lists the saved chats

#### Scenario: One corrupt file does not break listing

- **WHEN** one stored chat file is corrupt and a client sends `GET /1.0/chats`
- **THEN** the remaining chats are listed successfully and the corrupt file is logged and skipped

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

