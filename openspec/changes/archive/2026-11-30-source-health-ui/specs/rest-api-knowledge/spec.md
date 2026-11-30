# Spec Delta

## ADDED Requirements

### Requirement: Health on knowledge base responses

`GET /1.0/knowledge` and `GET /1.0/knowledge/<name>` SHALL include, for each custom base, a
`source_health` object with its review interval in days, whether that interval is the base's
own override, the count of sources per state and its worst state. Subscribed bases SHALL omit
`source_health`. The existing `health` field (OpenSearch index health) SHALL be unchanged.

#### Scenario: Listing bases with health

- **WHEN** a client requests `GET /1.0/knowledge`
- **THEN** each custom base carries `source_health` with `review_interval_days`,
  `interval_overridden`, `counts` (`fresh`, `aging`, `stale`, `error`) and `worst`

#### Scenario: Subscribed base omits health

- **WHEN** the list includes a subscribed base
- **THEN** that base has a `subscription` object and no `source_health` object

### Requirement: Health on source responses

`GET /1.0/knowledge/<name>/sources` and `GET /1.0/knowledge/<name>/sources/<id>` SHALL include
for each source in a custom base a `health` object with its state, age in whole days and due
date. A source still being ingested, or one in a subscribed base, SHALL omit `health`.

#### Scenario: Source health fields

- **WHEN** a client requests a source in a custom base
- **THEN** its `health` carries `state`, `age_days` and `due_at` (UTC "YYYY-MM-DD HH:MM:SS")

### Requirement: Verify a source

The API SHALL provide `POST /1.0/knowledge/<name>/sources/<id>/verify`, synchronous, which
verifies the source and returns its updated metadata including `health`. It SHALL return 404 for
an unknown base or source and 409 for a read-only base, a legacy base or a source still being
ingested.

#### Scenario: Verifying a source

- **WHEN** a client posts to `/1.0/knowledge/docs/sources/a.pdf/verify`
- **THEN** the response is 200 with the source's metadata, `last_verified_at` set to now,
  `verified_by` empty and `health.state` `fresh`

#### Scenario: Verifying in a read-only base

- **WHEN** a client posts to the verify endpoint of a source in a subscribed base
- **THEN** the API returns 409 stating the base is read-only

### Requirement: Set a base's review interval

`PATCH /1.0/knowledge/<name>` SHALL accept `review_interval_days`: a whole number from 1 to 3650
sets the base's override, and `null` clears it. The update SHALL be synchronous and SHALL be
refused with 409 for a read-only or legacy base and with 400 for an invalid value. A PATCH that
omits the field SHALL leave the override unchanged.

#### Scenario: Setting an override

- **WHEN** a client patches `pricing` with `{"review_interval_days": 14}`
- **THEN** the response is 200 and the base's `source_health.review_interval_days` is 14 with
  `interval_overridden` true

#### Scenario: Clearing an override

- **WHEN** a client patches `pricing` with `{"review_interval_days": null}`
- **THEN** the base falls back to `knowledge.review.days` and `interval_overridden` is false

#### Scenario: Label-only patch keeps the interval

- **GIVEN** `pricing` has a 14-day override
- **WHEN** a client patches it with only `{"default_label": "pricing"}`
- **THEN** the 14-day override is unchanged
