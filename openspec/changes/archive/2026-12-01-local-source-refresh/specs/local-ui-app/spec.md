# Spec Delta

## ADDED Requirements

### Requirement: Check and refresh a base from its page

The detail of a writable custom base with refreshable sources SHALL offer "Check for updates" and
"Refresh", each running as a tracked operation with the buttons disabled while it runs. A base
with only uploaded files, and a read-only base, SHALL NOT offer them.

#### Scenario: Checking a base

- **WHEN** the user clicks "Check for updates" on a base with URL sources
- **THEN** a check runs as an operation and, when it ends, the sources' health is reloaded

#### Scenario: Uploads only

- **WHEN** the user opens a base whose sources are all uploaded files
- **THEN** neither "Check for updates" nor "Refresh" is shown

### Requirement: Update available in the base detail

A source whose origin changed SHALL show "Update available" in its Health cell, with an icon
whose shape differs from the other states, and a "Refresh" action in place of "Looks good". The
Health filter SHALL include "Update available". A source removed upstream SHALL say so in the
cell's title.

#### Scenario: Refreshing one source

- **WHEN** the user clicks "Refresh" on a source that is "Update available"
- **THEN** that source is refreshed as an operation and its row shows its new state when it ends

### Requirement: Repository ingests in the base detail

The base detail SHALL list the base's repository ingests (repository, branch, path filter,
extensions, file count, last check and files added upstream), each with "Check for updates" and
"Refresh" for a writable base.

#### Scenario: New files upstream

- **WHEN** a check found 3 files added to a repository ingest's selection
- **THEN** its row says "3 new files upstream" and offers "Refresh"

### Requirement: Refresh summary

When a check or refresh ends, the page SHALL say what happened: the counts per outcome in a
positive notification, or a caution notification listing each failed source or ingest with its
error when any failed. A failure SHALL NOT hide the outcomes that succeeded.

#### Scenario: Partial failure

- **WHEN** a base refresh updates 2 sources and 1 source's page cannot be fetched
- **THEN** a caution notification says 2 were updated and names the failed source with its error
