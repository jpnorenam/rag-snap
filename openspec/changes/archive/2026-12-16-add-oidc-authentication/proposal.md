## Why

The charmed rock (`../charmed-rag-snap-rock`) runs `ragd` in a Kubernetes pod, where neither of its listeners is reachable: the unix socket trusts `SO_PEERCRED` and the TCP listener refuses non-loopback binds (porting gaps G4/G5). Teams need to reach one shared instance from their browsers, which requires a remote listener and real user identities. Today `authenticate()` returns a bare `trusted` boolean, so every caller sees every operation, event stream and saved chat. That is harmless for a single local operator and a data leak for several users.

This is the first of two changes towards multiuser support. It establishes **who** the caller is (OIDC). `add-openfga-authorization` then decides **what** they may do (OpenFGA). Multiuser support targets the rock/charm only: the snap never registers the new keys, so it keeps its current behaviour.

## What Changes

- **New opt-in remote listener** (`api.remote.*`): plain HTTP inside the pod, with TLS terminated by the Kubernetes ingress. It refuses to start unless OIDC is fully configured and `api.remote.url` is an `https://` URL, so it fails closed.
- **OIDC authentication on the remote listener only, following LXD**:
  - ragd verifies bearer JWT access tokens itself, acting as a resource server for API clients.
  - ragd runs the browser authorization-code + PKCE flow itself (`/oidc/login`, `/oidc/callback`, `/oidc/logout`) and keeps an encrypted, `HttpOnly`, `Secure` session cookie.
  - No auth proxy sits in front of ragd.
- **The auth seam returns a `Principal`** instead of `trusted bool`. Unix-socket (peercred) and loopback-token callers become *local* principals with full access, unchanged. Remote callers become *OIDC* principals identified by `(iss, sub)`, with groups taken from a configurable claim.
- **Admin-only admission until authorization exists.** A remote principal is admitted only if one of its groups is listed in `auth.admin.groups`. Everyone else gets `403`. `add-openfga-authorization` widens this.
- **Operations are owned.** Each operation records the principal that created it. List, get, wait, cancel, the operation websocket and `/1.0/events` are scoped to the owner, and admins see everything. **BREAKING (behavioural):** a remote principal can no longer see operations or events created by other principals. Local principals are unaffected.
- **Saved chats are namespaced per principal.** Remote principals get a private store keyed by a hash of `(iss, sub)`. Local principals keep the existing shared store.
- **Egress guard for remote principals.** When a remote principal triggers `url`, `github` or `gitea` ingest or `repo-preview`, ragd refuses to connect to loopback, private, link-local and similar addresses, unless they are allowlisted in `api.remote.egress.allow`. This prevents SSRF into the cluster.
- **Google Drive endpoints** are admin-only on the remote listener, because the Drive connection is shared by the whole instance.
- **Never handed to remote callers:** `GET /1.0` never returns the localhost token to a remote principal.
- **`GET /1.0` reports the caller's identity** (`identity.method`, subject, display name, groups, admin) so the UI can show who is signed in.
- **UI**: on the remote listener, an unauthenticated visit redirects to `/oidc/login`. A signed-in user menu shows the identity and offers *Sign out*.
- **Audit log**: every mutating request from a remote principal is logged with its subject.

## Capabilities

### New Capabilities
- `rest-api-remote-listener`: the opt-in remote listener, its fail-closed startup validation, the external-URL contract, and egress restrictions for remote principals.
- `rest-api-oidc-auth`: bearer-token verification, the browser login/callback/logout flow, the session cookie, Origin checks, the `Principal` model, admin-group admission and audit logging.

### Modified Capabilities
- `rest-api-server`: the transport-aware authentication requirement now produces a principal, and covers the remote transport; server info reports the caller's identity.
- `rest-api-localhost-auth`: token discovery through `GET /1.0` is restricted to local principals.
- `rest-api-operations`: listing, inspecting and the events websocket are scoped to the operation's owner.
- `rest-api-chats`: saved chats are scoped to the principal that saved them.
- `rest-api-gdrive-import`: Drive endpoints are admin-only for remote principals.
- `rest-api-ui-serving`: the UI is also served on the remote listener, behind OIDC login.

## Impact

- **External services**:
  - OpenSearch, the inference server and Tika: no protocol or credential changes. ragd still uses one service account per backend, so all enforcement happens in ragd.
  - New external dependency: an OIDC provider, for example Canonical Identity Platform (Hydra), reached through the charm's `oauth` relation.
- **Config keys** (all `package` scope, rendered by the charm into `RAG_CONFIG_FILE`, and **not** registered by `apps/package-config.sh`, so a snap user cannot enable them):
  - `api.remote.enabled`, `api.remote.address`, `api.remote.url`, `api.remote.egress.allow`
  - `auth.oidc.issuer`, `auth.oidc.client.id`, `auth.oidc.audience`, `auth.oidc.scopes`, `auth.oidc.groups.claim`, `auth.oidc.groups.filter`, `auth.admin.groups`
- **Secrets (environment)**: `OIDC_CLIENT_SECRET`, and optionally `RAG_SESSION_KEY`.
- **Code**:
  - `internal/api`: auth seam, a new remote listener next to `loopback.go`, OIDC handlers, operations registry and events hub ownership, chat store resolution, ingest HTTP client wiring.
  - `cmd/cli/basic/processing`: fetchers accept an injected dialer.
  - `ui/`: login redirect and user menu.
- **Dependencies**: `github.com/coreos/go-oidc/v3`, `golang.org/x/oauth2`.
- **User-facing surfaces and docs**:
  - New UI sign-in, user menu and sign-out.
  - New REST routes `/oidc/*`.
  - `GET /1.0` gains an `identity` object (the existing `auth` string is unchanged).
  - Docs to update: `docs/usage.md` ("Running outside a snap" gains "Remote access and OIDC"), `rest-api.yaml` (regenerated), and the rock's `docs/porting-gaps.md` (G4/G5 resolved).
- **Out of scope** (follow-up change `add-cli-remote-login`): the CLI talking to a remote ragd (`rag remote add`, device-flow `rag login`, token cache). The CLI only uses ragd through a local socket and falls back to direct backend access (`cmd/cli/basic/daemon.go`), so making it remote-only is a change of its own. Remote API clients can still use any OIDC-issued bearer token.
