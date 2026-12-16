# rest-api-oidc-auth Specification

## Purpose
Authenticate remote callers of `ragd` with OpenID Connect: bearer access tokens for API clients, and an authorization-code login with encrypted session cookies for the browser UI.
## Requirements
### Requirement: Requests resolve to a principal

Every authenticated request SHALL resolve to a principal carrying a kind (`local` or `oidc`), and for OIDC principals the issuer, subject, display name, groups and an admin flag. Unix-socket (peercred) and loopback-token callers SHALL resolve to a `local` principal with admin rights. An OIDC principal's stable identity SHALL be the pair `(iss, sub)`, never the email address. The display name SHALL be the first non-empty value of `name`, `preferred_username`, `email`, `sub`.

#### Scenario: Peercred caller is a local admin

- **WHEN** a member of `api.socket.group` calls the API over the unix socket
- **THEN** the request's principal is `local` with admin rights

#### Scenario: Same subject, changed email

- **WHEN** an OIDC user's email changes at the IdP but `iss` and `sub` are unchanged
- **THEN** the daemon treats them as the same principal, including for owned operations and saved chats

### Requirement: Bearer access tokens are verified locally

On the remote listener, a request with an `Authorization: Bearer <token>` header SHALL be authenticated by verifying the token as a JWT against the issuer's published keys (from OIDC discovery of `auth.oidc.issuer`). Verification SHALL check the signature, `iss`, `aud` (equal to or containing `auth.oidc.audience`, defaulting to `auth.oidc.client.id`), `exp` and `nbf`, allowing at most 60 seconds of clock skew. Groups SHALL be read from the claim named by `auth.oidc.groups.claim` (default `groups`), which may hold a string array or a single string. A token that is not a JWT, or that fails any check, SHALL be rejected with `401`. Until discovery has succeeded, remote requests SHALL be answered with `503`.

#### Scenario: Valid token admitted

- **WHEN** an admin-group member presents a valid, unexpired JWT access token issued for the configured audience
- **THEN** the request is served with an OIDC principal carrying the token's subject and groups

#### Scenario: Wrong audience rejected

- **WHEN** a token's `aud` does not contain the configured audience
- **THEN** the daemon answers `401`

#### Scenario: Opaque token rejected with guidance

- **WHEN** a bearer token is not a JWT
- **THEN** the daemon answers `401` with a message stating that JWT access tokens are required

#### Scenario: IdP unreachable at startup

- **WHEN** OIDC discovery has not yet succeeded and a remote request arrives
- **THEN** the daemon answers `503` and keeps retrying discovery in the background

### Requirement: Browser login uses the authorization-code flow with PKCE

The remote listener SHALL expose the following unauthenticated endpoints:
- `GET /oidc/login`, which starts an authorization-code flow with PKCE (`S256`), `state` and `nonce`, requesting `auth.oidc.scopes` (default `openid email profile offline_access`);
- `GET /oidc/callback`, which validates `state`, exchanges the code using `OIDC_CLIENT_SECRET`, verifies the ID token and its `nonce`, and establishes a session;
- `POST /oidc/logout`.

The PKCE verifier, `state` and `nonce` SHALL be held in a short-lived encrypted cookie. An optional `next` parameter on `/oidc/login` SHALL be honoured only if it is a relative path; otherwise the user SHALL be redirected to `/ui/`.

#### Scenario: Successful login

- **WHEN** a user completes login at the IdP and is redirected to `/oidc/callback` with a valid code and matching `state`
- **THEN** the daemon sets the session cookie and redirects to the requested relative `next` path

#### Scenario: State mismatch rejected

- **WHEN** `/oidc/callback` is called with a `state` that does not match the flow cookie
- **THEN** the daemon answers `400` and sets no session

#### Scenario: Open redirect prevented

- **WHEN** `/oidc/login?next=https://evil.example/` is requested
- **THEN** after login the user is redirected to `/ui/`, not to the external URL

### Requirement: Browser sessions are encrypted, bounded and refreshed

The session cookie SHALL be `HttpOnly`, `Secure` and `SameSite=Lax`. It SHALL carry the principal's identity, groups and refresh token, encrypted and authenticated with AES-256-GCM. The key SHALL come from `RAG_SESSION_KEY` when set, or otherwise from a key generated once and persisted owner-only (`0600`) under the daemon state directory.

A session SHALL expire at most 8 hours after login. When a session is older than 10 minutes since its last refresh, the daemon SHALL use the refresh token to obtain fresh claims, recompute groups and admin status, and reissue the cookie. A failed refresh SHALL end the session. The daemon SHALL refuse to issue a cookie larger than 4096 bytes and SHALL log why, rather than truncating it. When `auth.oidc.groups.filter` is set, only groups starting with that prefix SHALL be kept.

`POST /oidc/logout` SHALL clear the session cookie and send the user back to the login page. The login page is `<api.remote.url>/oidc/login?logged_out=1`:
- When the IdP advertises an `end_session_endpoint`, the daemon SHALL redirect there first, with the login page as `post_logout_redirect_uri`.
- Otherwise, the daemon SHALL redirect straight to the login page.

When `/oidc/login` is reached with `logged_out=1`, the authorization request SHALL include `prompt=login`, so that a still-active IdP session cannot silently sign the user back in.

#### Scenario: Group removal takes effect on refresh

- **WHEN** a user is removed from the admin group at the IdP and their session is more than 10 minutes past its last refresh
- **THEN** their next request refreshes the session and is denied

#### Scenario: Tampered cookie rejected

- **WHEN** a request carries a session cookie whose ciphertext has been modified
- **THEN** the daemon treats the request as unauthenticated

#### Scenario: Session key survives restart

- **WHEN** the daemon restarts with the same persisted key or `RAG_SESSION_KEY`
- **THEN** existing unexpired sessions remain valid

#### Scenario: Logout clears the session

- **WHEN** a signed-in user posts to `/oidc/logout`
- **THEN** the session cookie is cleared and the user is redirected to the IdP end-session endpoint, with the login page as `post_logout_redirect_uri`

#### Scenario: Logout lands on the login page

- **WHEN** the IdP completes end-session and redirects back
- **THEN** the user arrives at the IdP's login form, because `/oidc/login?logged_out=1` sends `prompt=login`

#### Scenario: Logout without an end-session endpoint does not silently re-login

- **WHEN** the IdP advertises no `end_session_endpoint` and the user signs out while their IdP session is still active
- **THEN** the user is redirected to `/oidc/login?logged_out=1` and asked for credentials rather than signed straight back in

### Requirement: Cookie-authenticated requests are origin-checked

When a remote request is authenticated by the session cookie, every method other than `GET` and `HEAD`, and every websocket upgrade, SHALL carry an `Origin` header equal to the origin of `api.remote.url`. Otherwise the daemon SHALL answer `403`. Bearer-authenticated requests SHALL NOT require an `Origin`.

#### Scenario: Cross-site POST rejected

- **WHEN** a cookie-authenticated `POST /1.0/knowledge` carries `Origin: https://evil.example`
- **THEN** the daemon answers `403` and performs no action

#### Scenario: Cross-site websocket hijacking prevented

- **WHEN** a cookie-authenticated upgrade to `/1.0/events` carries a foreign `Origin`
- **THEN** the upgrade is refused with `403`

### Requirement: Remote admission is limited to administrators

When no authorization backend is configured, the daemon SHALL admit an OIDC principal only if at least one of its groups is listed in `auth.admin.groups` (comma-separated). An authenticated principal outside those groups SHALL receive `403` with a message stating that the account is not authorized for this instance.

When authorization is configured (see `authorization-model`), every authenticated OIDC principal SHALL be admitted, and each request SHALL be authorized per route as defined by `rest-api-authorization`.

In both modes, an unauthenticated remote request to `/1.0/...` SHALL receive `401` with `error_reason: "login_required"` (`error_code` stays the numeric status).

#### Scenario: Admin group member admitted

- **WHEN** a principal whose groups include an entry of `auth.admin.groups` calls `GET /1.0/knowledge`
- **THEN** the request is served

#### Scenario: Other authenticated user denied without authorization backend

- **WHEN** authorization is not configured and a validly authenticated principal with no admin group calls `GET /1.0/knowledge`
- **THEN** the daemon answers `403`

#### Scenario: Other authenticated user admitted with authorization backend

- **WHEN** authorization is configured and a validly authenticated principal with no admin group calls `GET /1.0/knowledge`
- **THEN** the request is served with the list filtered to the bases they can view

#### Scenario: Unauthenticated request asks for login

- **WHEN** a remote request has neither a bearer token nor a session cookie
- **THEN** the daemon answers `401` with `error_reason: "login_required"` (`error_code` stays the numeric status)

### Requirement: Remote mutating requests are audit-logged

The daemon SHALL log one line for every non-`GET`/`HEAD` request from an OIDC principal. The line SHALL include the method, the route pattern, the principal's issuer and subject, the display name, and the response status. Request bodies, tokens and cookies SHALL NOT be logged.

#### Scenario: Knowledge base creation is audited

- **WHEN** an OIDC principal creates a knowledge base
- **THEN** the daemon log contains a line with `POST /1.0/knowledge`, the principal's subject and the response status

