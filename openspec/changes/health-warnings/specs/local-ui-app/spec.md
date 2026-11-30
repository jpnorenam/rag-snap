# Spec Delta

## ADDED Requirements

### Requirement: Source health warnings where bases are used

Chat, search and the answer runner SHALL warn about each selected custom base that warrants a
health warning (see `knowledge-health-warnings`):

- the base's chip SHALL show, after its name, its worst warned state (error, then update
  available, then stale) with that state's icon and the count of sources in it, in words
  ("3 stale", "1 update available", "1 error");
- the screen's one caution banner SHALL list, after any sync lines, a line per warned base
  giving its warned counts out of its sources and a link to the base on the Knowledge page,
  and SHALL be a status (`role="status"`), not an alert;
- nothing SHALL be shown for a base with only fresh and aging sources.

The warning SHALL use the base listing the screen already loads, and update when the screen
reloads it.

#### Scenario: Chat with a stale base

- **GIVEN** base `docs` has 14 sources, 2 stale and 1 update available
- **WHEN** the user selects `docs` in chat
- **THEN** its chip reads "docs" followed by "1 update available"
- **AND** the banner says "“docs”: 2 of 14 sources stale, 1 with an update available" with a link to `docs` on the Knowledge page

#### Scenario: Sync and health together

- **WHEN** a search selects subscribed `commercial`, which is syncing, and `docs`, which has a
  failed ingest
- **THEN** one banner lists `commercial`'s sync line, then `docs`'s health line

#### Scenario: Healthy selection

- **WHEN** every selected base has only fresh and aging sources
- **THEN** no chip suffix and no banner are shown
