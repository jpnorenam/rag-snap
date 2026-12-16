## ADDED Requirements

### Requirement: UI is served on the remote listener behind OIDC login

When the remote listener is enabled, the embedded UI SHALL be served under `/ui/` on the remote listener, same-origin with its `/1.0/...` API, and `/` SHALL redirect to `/ui/`. Static UI assets SHALL remain reachable without authentication.

When an API call from the UI returns `401` with `error_reason: "login_required"`, the UI SHALL navigate to `/oidc/login?next=<current relative path>`. When the caller is an OIDC principal, the UI SHALL show the signed-in display name from `GET /1.0` `identity`, and a *Sign out* action that posts to `/oidc/logout`. The localhost token handoff (`/ui/login`) SHALL NOT be available on the remote listener.

#### Scenario: Unauthenticated visit redirects to login

- **WHEN** a browser without a session opens `/ui/knowledge` on the remote listener
- **THEN** the UI's first API call returns `401 login_required` and the browser is sent to `/oidc/login?next=/ui/knowledge`

#### Scenario: Signed-in user sees their name and can sign out

- **WHEN** a signed-in OIDC principal opens the UI
- **THEN** the header shows their display name and a *Sign out* action
- **AND** choosing *Sign out* ends the session

#### Scenario: Loopback UI unchanged

- **WHEN** the UI is opened on the loopback listener through `rag ui`
- **THEN** it authenticates with the localhost token handoff as before and shows no OIDC user menu
