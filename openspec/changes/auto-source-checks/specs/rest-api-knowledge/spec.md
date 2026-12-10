# Spec Delta

## ADDED Requirements

### Requirement: Automatic check interval in source health

A custom base's `source_health`, in the knowledge list and in a base's detail, SHALL include
`auto_check_hours`: the interval of ragd's automatic checks in hours, or 0 when they are off.

#### Scenario: Default interval

- **WHEN** a client gets `/1.0/knowledge/docs` with `knowledge.check.hours` at its default
- **THEN** `source_health.auto_check_hours` is 24
