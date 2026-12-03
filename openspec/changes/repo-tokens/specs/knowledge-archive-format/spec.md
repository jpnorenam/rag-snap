# Spec Delta

## ADDED Requirements

### Requirement: Archives carry no token labels

An exported archive SHALL NOT carry a repository ingest's token label. A base imported from an
archive SHALL have its repository ingests use the default tokens until a label is assigned.

#### Scenario: Exporting a base with a labeled ingest

- **GIVEN** a base whose repository ingest uses the token label `canonical`
- **WHEN** the base is exported
- **THEN** the archive's repository ingest record has no token label
