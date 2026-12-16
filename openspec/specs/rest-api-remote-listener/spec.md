# rest-api-remote-listener Specification

## Purpose
An opt-in, non-loopback HTTP listener for `ragd`, meant to run behind a TLS ingress in the Kubernetes rock, that accepts only OIDC credentials and restricts what remote principals can reach.
## Requirements
### Requirement: Opt-in remote listener

The daemon SHALL provide an optional remote HTTP listener, enabled by `api.remote.enabled=true` and bound to `api.remote.address` (default `:8080`). It SHALL be disabled by default. The listener SHALL serve plain HTTP and SHALL expect TLS to be terminated by an ingress in front of it. It SHALL serve the same `/1.0/...` API surface as the other listeners (the same route registration), plus the `/oidc/*` endpoints and the embedded UI under `/ui/`. The new keys SHALL be `package`-scoped and SHALL NOT be registered by the snap's package-config script, so a snap user cannot enable the remote listener.

#### Scenario: Disabled by default

- **WHEN** `api.remote.enabled` is unset or `false`
- **THEN** the daemon does not bind a remote listener

#### Scenario: Same API surface as other listeners

- **WHEN** the remote listener is enabled and an authenticated remote principal requests a `/1.0/...` route
- **THEN** the route is the same handler the unix socket and loopback listeners serve

#### Scenario: Snap cannot enable the listener

- **WHEN** a snap user runs `rag set api.remote.enabled=true`
- **THEN** the set is rejected because the key is not a registered package key

### Requirement: Remote listener fails closed on incomplete configuration

When `api.remote.enabled=true`, the daemon SHALL validate its configuration before binding. Validation SHALL require all of the following:
- `api.remote.url` parses as an absolute `https://` URL;
- `auth.oidc.issuer` and `auth.oidc.client.id` are set;
- the `OIDC_CLIENT_SECRET` environment variable is non-empty;
- `auth.admin.groups` lists at least one group.

If validation fails, the daemon SHALL NOT bind the remote listener. It SHALL log the reason and report it in the listener state of `GET /1.0/status`, and SHALL continue serving the unix socket and loopback listeners. A configuration reload SHALL re-run validation.

#### Scenario: Missing issuer prevents binding

- **WHEN** `api.remote.enabled=true` and `auth.oidc.issuer` is empty
- **THEN** the remote listener is not bound
- **AND** `GET /1.0/status` reports the remote listener as not running, with a reason naming the missing key

#### Scenario: Non-https external URL is refused

- **WHEN** `api.remote.url` is `http://rag.example.com`
- **THEN** the remote listener is not bound and the reason states that `api.remote.url` must be `https://`

#### Scenario: Local listeners keep serving

- **WHEN** remote validation fails
- **THEN** the unix socket and loopback listeners still start and serve requests

#### Scenario: Reload applies a fixed configuration

- **WHEN** the missing key is added to the config file and the daemon receives `SIGHUP`
- **THEN** validation passes and the remote listener is bound

### Requirement: External URL is the single source for redirects and origin

The daemon SHALL derive the OAuth redirect URI (`<api.remote.url>/oidc/callback`), post-login and post-logout redirects, and the expected request `Origin` exclusively from `api.remote.url`. It SHALL NOT read `X-Forwarded-Host`, `X-Forwarded-Proto`, `Forwarded`, or the request `Host` for these purposes.

#### Scenario: Forwarded headers do not change the redirect URI

- **WHEN** a request to `/oidc/login` carries `X-Forwarded-Host: evil.example`
- **THEN** the authorization request's `redirect_uri` is still `<api.remote.url>/oidc/callback`

### Requirement: Remote listener accepts only OIDC credentials

The remote listener SHALL authenticate requests only with OIDC credentials (a bearer access token or the session cookie). It SHALL NOT accept the localhost token, the `rag_ui_token` cookie, or `/ui/login?token=`. The loopback listener and unix socket SHALL NOT accept OIDC credentials.

#### Scenario: Localhost token rejected remotely

- **WHEN** a request to the remote listener presents the valid localhost token as a bearer header
- **THEN** the daemon rejects it with `401`

#### Scenario: Token login route absent remotely

- **WHEN** a browser requests `/ui/login?token=<valid token>` on the remote listener
- **THEN** the daemon does not set the `rag_ui_token` cookie

### Requirement: Outbound fetches by remote principals are restricted

When a remote principal triggers an outbound fetch (URL, GitHub or Gitea source ingest, or repository preview), the daemon SHALL refuse connections whose resolved destination IP is loopback, private (RFC 1918), shared (RFC 6598), link-local, unique-local (`fc00::/7`), unspecified or multicast. The check SHALL run at connection time, so it applies to each redirect and to every DNS answer. Destinations matching an entry of `api.remote.egress.allow` (comma-separated CIDRs and hostnames) SHALL be permitted. Fetches triggered by local principals SHALL NOT be restricted.

#### Scenario: Metadata endpoint blocked

- **WHEN** a remote principal ingests `http://169.254.169.254/latest/meta-data/`
- **THEN** the ingest fails with an error naming the blocked address and the `api.remote.egress.allow` key

#### Scenario: Redirect into the cluster blocked

- **WHEN** a remote principal ingests a public URL that redirects to `http://10.0.0.5/`
- **THEN** the connection to `10.0.0.5` is refused

#### Scenario: Allowlisted internal host permitted

- **WHEN** `api.remote.egress.allow` contains `gitea.internal` and a remote principal ingests a repository from `gitea.internal`
- **THEN** the fetch proceeds

#### Scenario: Local principals unrestricted

- **WHEN** a local principal ingests `http://10.0.0.5/doc.html`
- **THEN** the fetch proceeds as before

### Requirement: Remote principals cannot reference daemon-local paths

Any request form that names a path on the daemon's filesystem, such as the daemon-local directory form of knowledge-base import, SHALL be refused with `403` when the caller is an OIDC principal, including administrators. Remote principals SHALL use the upload forms instead.

#### Scenario: Directory import refused remotely

- **WHEN** an OIDC administrator calls `POST /1.0/knowledge/import` with a daemon-local directory
- **THEN** the API answers `403` with a message pointing to the archive upload form

#### Scenario: Upload import allowed remotely

- **WHEN** an OIDC administrator uploads an exported archive to `POST /1.0/knowledge/import`
- **THEN** the import operation starts

