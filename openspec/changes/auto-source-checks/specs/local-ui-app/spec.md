# Spec Delta

## ADDED Requirements

### Requirement: Automatic checks shown in the knowledge UI

A writable custom base's page that offers "Check for updates" SHALL say how often its web pages
and repositories are checked automatically ("Checked automatically every 24 hours"), or that
automatic checks are off, beside its review interval. The Custom sources list's
"Check for updates" tooltip SHALL say the same. An automatic check running on a base SHALL
disable the base's check and update actions as a manual one does.

#### Scenario: Default interval

- **WHEN** the user opens a base with web pages and `knowledge.check.hours` is 24
- **THEN** the page says "Checked automatically every 24 hours"

#### Scenario: Turned off

- **WHEN** `knowledge.check.hours` is 0
- **THEN** the page says "Automatic checks are off"
