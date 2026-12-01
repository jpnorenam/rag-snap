# Spec Delta

## ADDED Requirements

### Requirement: Publish to Drive from a base's page

A writable custom base's page SHALL offer "Publish to Drive" beside "Export". It SHALL open a
modal that asks for the Drive folder link, validates it as a folder link before submitting, and,
when publishing is not connected, offers "Connect for publishing" (opening Google's consent in a
new tab) instead of the submit action, updating once the connection completes. The modal SHALL
show the base's health warning, when it has one, before the user publishes. The browser SHALL
remember the last folder used for each base. Publishing SHALL run as a tracked operation with
upload progress, and end in a positive notification naming the uploaded file with a link to it
and how many older uploads were removed, or a negative one with the error. Subscribed, legacy and
read-only bases SHALL NOT offer the action.

#### Scenario: First publish

- **GIVEN** publishing is not connected
- **WHEN** the user opens "Publish to Drive" on `docs`
- **THEN** the modal offers "Connect for publishing", and once consent completes it offers "Publish"

#### Scenario: Publishing with stale sources

- **GIVEN** `docs` has 2 stale sources
- **WHEN** the user opens "Publish to Drive"
- **THEN** the modal shows the caution that subscribers will receive 2 stale sources, and publishing is still allowed

#### Scenario: Published

- **WHEN** the publish operation ends
- **THEN** a notification says "Published docs-export.tar.gz (12 MB) to Drive; 1 older upload removed" with a link to the file
