## Context

`ragd` has two listeners. The unix socket authenticates callers by `SO_PEERCRED` (root or `api.socket.group`). The optional loopback TCP listener authenticates them by a daemon-generated bearer token or the `rag_ui_token` cookie. Both feed one seam, `authenticate()` in `internal/api/auth.go`, which returns `authResult{trusted bool}`. `requireAuth` wraps all ~60 `/1.0` routes the same way (`registerAPI` in `server.go`).

In the rock, `ragd` runs as `_daemon_` under Pebble, with config from a read-only JSON file (`RAG_CONFIG_FILE`) rendered from `juju config`. Neither listener is reachable from outside the pod (rock `docs/porting-gaps.md`, G4/G5). The rock is about to get a Kubernetes charm, which can relate to the Canonical Identity Platform (`oauth` relation: issuer, client id, client secret) and to an ingress.

ragd is modelled on LXD, and LXD already solved this problem: OIDC on its HTTPS listener (bearer tokens for `lxc`, an auth-code flow plus cookie for the UI), with the unix socket left fully trusted. This design follows LXD unless noted.

Constraints:
- **One binary.** The snap and the rock share code. The snap must not gain a remote surface.
- **Single unit.** Operations live in an in-memory map (`internal/api/operations.go`), so the API already cannot be spread across replicas.
- **No database.** State is files under `paths.StateDir()`.

## Goals / Non-Goals

**Goals:**
- Make ragd reachable through a Kubernetes ingress, with every remote request tied to a verified OIDC identity.
- Close the cross-user leaks that appear when there is more than one caller: operations, events, chats, the localhost token, and SSRF through ingest.
- Shape the seam (`Principal`) so `add-openfga-authorization` can attach per-route checks without touching transports again.
- Keep the snap and every local path (socket, loopback, charm actions through Pebble exec) behaving exactly as today.

**Non-Goals:**
- Fine-grained authorization: roles, teams, per-KB grants. That is `add-openfga-authorization`.
- A remote-capable CLI (device flow, `rag remote`). That is the follow-up `add-cli-remote-login`.
- TLS termination inside ragd, multi-unit or HA deployments, per-user Google Drive connections, opaque (non-JWT) access tokens.
- An identity cache or user directory.

## Decisions

### D1. ragd terminates OIDC itself, as both resource server and relying party (LXD model)
API clients send `Authorization: Bearer <JWT access token>`. ragd verifies the signature against the issuer's JWKS (from discovery), and checks `iss`, `aud` (`auth.oidc.audience`, defaulting to `auth.oidc.client.id`), `exp` and `nbf`, with a small clock-skew allowance. Browsers use the authorization-code flow with PKCE, which ragd runs as a confidential client.

*Alternatives:*
- **An auth proxy in front** (`oauth2-proxy` or ingress auth, with ragd trusting a forwarded header). Less code, but ragd's security would depend on the ingress configuration, and any pod-network path to ragd could forge the header.
- **Browser-only sessions.** Would leave automation without a way in.

Rejected both.

*Library:* `coreos/go-oidc/v3` + `golang.org/x/oauth2`, over `zitadel/oidc`, which LXD uses. go-oidc covers discovery, JWKS caching and ID-token verification with a much smaller dependency tree, and we don't need zitadel's server-side pieces.

### D2. `Principal` replaces `trusted bool`
```go
type Principal struct {
    Kind    PrincipalKind // Local | OIDC
    Subject string        // OIDC sub ("" for local)
    Issuer  string
    Name    string        // display: name > preferred_username > email > sub
    Groups  []string      // from auth.oidc.groups.claim
    Admin   bool          // Local, or a group listed in auth.admin.groups
}
```
`authenticate()` returns `(Principal, error)`, and `requireAuth` stores the principal in the request context. Handlers that need ownership (operations, chats, events) read it with `principalFrom(ctx)`. Local principals (peercred, loopback token) are always `Admin`. Remote admission in this change is `Admin` only; `add-openfga-authorization` replaces that gate with per-route checks.

The principal's **stable key** is `(iss, sub)`, never email. Email can change and some IdPs reassign it. This differs slightly from LXD, which keys identities by email.

### D3. Remote listener: opt-in, plain HTTP, explicit external URL, fails closed
The new listener sits next to `loopback.go` and serves the same `registerAPI` mux plus `/oidc/*` and `/ui/`. Its connections are stamped `transportRemote` in `connContext`. It never accepts the localhost token or peercred, and the loopback listener never accepts OIDC.

At startup, if `api.remote.enabled=true`, ragd validates the configuration. If any check fails, the **remote listener is not started** and the reason is logged and reported in `GET /1.0/status`. The socket and loopback listeners still start. The checks:
- `api.remote.url` parses as an `https://` URL.
- `auth.oidc.issuer` and `auth.oidc.client.id` are set.
- `OIDC_CLIENT_SECRET` is present.
- `auth.admin.groups` is non-empty.

OIDC discovery runs lazily with retry, not at startup, so an IdP outage doesn't stop the daemon. Until discovery succeeds, remote requests get `503`.

`api.remote.url` is the **only** source for the OAuth redirect URI (`<url>/oidc/callback`), the post-login redirect, the expected `Origin`, and the cookie scope. ragd never reads `X-Forwarded-*`, so header spoofing can't steer redirects. The charm sets it from the ingress relation.

*Alternatives:*
- **TLS in ragd** (charm certificate through `tls-certificates`). More moving parts, and Kubernetes ingresses usually terminate TLS. Deferred. Adding it later doesn't change this contract.
- **Deriving the URL from request headers.** Spoofable. Rejected.

### D4. Browser session: encrypted, stateless cookie
At the callback, ragd:
1. exchanges the code,
2. verifies the ID token (and nonce),
3. reads groups from the ID token, falling back to userinfo,
4. sets `rag_session`: AES-256-GCM over `{iss, sub, name, groups, admin, iat, exp, refresh_token}`.

Lifetime and refresh:
- **Max lifetime:** `exp` = 8 hours.
- **Refresh:** once the cookie's `iat` is older than 10 minutes, ragd uses the refresh token, re-reads groups, and reissues the cookie. If the refresh fails, the session ends and the user goes back to login. This bounds how long removal from a group in the IdP takes to apply.

Cookie attributes are `HttpOnly; Secure; SameSite=Lax; Path=/`. `Lax` (not `Strict`) is needed because the IdP redirect is a cross-site navigation. The PKCE verifier, `state` and `nonce` travel in a short-lived (5 min) encrypted `rag_oidc_flow` cookie.

The key is `RAG_SESSION_KEY` (32 bytes, base64) when set, usually from a Juju secret. Otherwise ragd generates it once under `paths.StateDir()/ragd/session.key` (`0600`), the same pattern as `ui.token`.

*Alternative:* a server-side session store. Rejected: no database, single unit, and a stateless cookie survives pod restarts when the key comes from a Juju secret.

*Risk:* cookie size. A large groups claim plus a refresh token can approach the 4 KB limit. See Risks.

### D5. CSRF and cross-site websocket hijacking
When a request is authenticated by `rag_session` (cookie, not bearer), every non-`GET`/`HEAD` request and every websocket upgrade (`/1.0/events`, `/1.0/operations/{id}/websocket`) must carry an `Origin` equal to the origin of `api.remote.url`. Otherwise ragd answers `403`. Bearer-authenticated requests are exempt, since browsers don't attach bearer tokens automatically.

### D6. Groups claim and admin groups
`auth.oidc.groups.claim` (default `groups`) names a claim that may hold a string array or a single string. A missing claim means no groups. `auth.oidc.groups.filter` (optional, ships in v1) is a prefix: when it is set, only groups starting with it are kept, before admin evaluation, cookie encoding and (in `add-openfga-authorization`) contextual tuples. `auth.admin.groups` is a comma-separated list of group names, and a principal in any of them is `Admin`.

`juju config` stays the single source of truth for who is an admin: no tuples, no bootstrap action. `add-openfga-authorization` reuses this key unchanged.

### D7. Operation and event ownership
`operations.create` takes the creating principal and stores `owner = principalKey` (`"local"` for local principals, `sha256(iss‖0x00‖sub)` hex for OIDC principals). Visibility:

| Caller | Operations they can see | Events they receive |
|---|---|---|
| Admin | all | all |
| Local principal | (always admin) | — |
| Remote non-admin* | only those they own | only events for operations they own, plus no logging events |

\* Non-admin remote principals first appear in `add-openfga-authorization`, but the rule is defined and tested here.

Unknown and foreign operations both return `404`, so other users' operation IDs can't be enumerated. The operation JSON gains `owner: {kind, name}`, with the display name only and never the subject hash.

### D8. Chats are namespaced per principal
Local principals keep `paths.StateDir()/ragd/chats`. OIDC principals use `paths.StateDir()/ragd/users/<principalKey>/chats`. Admins **cannot** read other users' chats through the API, because chats are private conversations. Resuming a chat (`rest-api-chat`) resolves only within the caller's store.

### D9. Egress guard for remote principals
URL, GitHub and Gitea fetches and `repo-preview` currently use default HTTP clients inside `cmd/cli/basic/processing`. Handlers for remote principals pass in an `http.Client` whose `net.Dialer.Control` rejects the destination IP after DNS resolution. Checking at dial time covers redirects and DNS rebinding.

Blocked ranges: loopback, RFC 1918, RFC 6598 (CGNAT), link-local (including `169.254.169.254`), ULA `fc00::/7`, unspecified and multicast. `api.remote.egress.allow` is a comma-separated list of CIDRs and hostnames that are allowed anyway, for example an internal Gitea. Local principals keep the unrestricted client. Uploaded files are unaffected; local file paths are already refused over the API.

### D10. Admin-only surfaces on the remote listener
Several things in this change are restricted to admins (in this change only admins are admitted at all; the gate becomes meaningful once `add-openfga-authorization` lets non-admins in):
- `/1.0/knowledge/gdrive/*`, because the Drive connection belongs to the whole instance.
- `GET /1.0` never includes the localhost token for remote principals, admin or not. That token grants local-principal access, and returning it would let a remote admin escalate to full local access.
- `GET /1.0/config` stays readable by admins only. It can contain values such as `gdrive.client.secret`.

### D11. Config backends and the snap
All new keys are **package**-scoped, and ragd reads them with code-level defaults (`api.remote.enabled=false`).

**In the snap:**
- **Nothing to set.** `apps/package-config.sh` does not register these keys, and user `set` rejects unknown keys, so a snap user cannot enable the remote listener.
- **No snapcraft changes:** no new plugs, hooks or interfaces.

**In the rock:**
- **Where keys come from.** The charm renders the keys into the `package` (defaults) and `user` (operator-set) layers of `RAG_CONFIG_FILE`. That store is read-only, and nothing in this change writes config.
- **Reload.** `pebble signal HUP ragd` rebinds the remote listener and re-runs validation, as the loopback listener does today.

**Secrets** (`OIDC_CLIENT_SECRET`, `RAG_SESSION_KEY`) come only from the environment, set by the charm through the Pebble layer, and are never written to config.

### D12. UI
The UI already authenticates with cookies (`credentials: "include"` in `ui/lib/api/envelope.ts`).

**On the remote listener:**
- **Sign-in redirect.** A `401` with `error_reason: "login_required"` (`error_code` stays the numeric HTTP status) sends the browser to `/oidc/login?next=<path>`. `next` must be a relative path, which prevents open redirects.
- **User menu.** The header shows the display name from `GET /1.0` `identity`, with a *Sign out* entry that posts to `/oidc/logout`. Logout clears the cookie and sends the user back to the login page (D13).

**On the loopback listener**, behaviour is unchanged (`/ui/login?token=`).

UI work follows the `ui-conventions` skill.

### D13. Logout returns to the login page
After logout the user lands on the login page, not on the UI. ragd has no login page of its own (`/oidc/login` is a redirect), so "the login page" means the IdP's login form, reached through `<api.remote.url>/oidc/login?logged_out=1`. `POST /oidc/logout`:
1. clears `rag_session`;
2. when the IdP advertises `end_session_endpoint`, redirects there with `post_logout_redirect_uri=<api.remote.url>/oidc/login?logged_out=1` (and `client_id`), which ends the IdP session as well;
3. otherwise, redirects straight to `/oidc/login?logged_out=1`.

When `logged_out=1` is present, `/oidc/login` adds `prompt=login` to the authorization request. Without that, in case 3 (or with an IdP that ignores end-session), a still-valid IdP session would sign the user straight back in, and *Sign out* would look broken.

The ID token needed for `id_token_hint` is not kept in the session cookie, to save space. ragd omits the hint, and Hydra then asks the user to confirm the logout. That is acceptable. If it turns out to be annoying, keeping the token in the cookie is a later tweak.

*Charm requirement:* the post-logout URI must be registered on the OAuth client (Hydra rejects unregistered `post_logout_redirect_uri`s). The `oauth` relation's client config takes it next to the redirect URI.

*Alternative considered:* landing on `api.remote.url`. Rejected: the UI would immediately bounce to login anyway, with an extra redirect and a flash of the empty shell.

## Risks / Trade-offs

- **[Hydra issues opaque access tokens by default]** → The charm must register the client with `access_token_strategy: jwt`. Document this. ragd rejects non-JWT bearer tokens with a clear message. Opaque tokens via introspection can be added later.
- **[Cookie exceeds 4 KB with large group claims]** → Store only groups that matter: when `auth.oidc.groups.filter` (an optional prefix) is set, keep only matching groups. Refuse to issue an oversize cookie and log the reason, rather than silently truncating.
- **[Revoked users keep access until token or session expiry]** → Bearer tokens are bounded by their `exp`, which is IdP policy. Sessions refresh every 10 minutes (D4). Document the window.
- **[Anything on the pod network can reach plain HTTP]** → Still authenticated on every request, so not a bypass. The charm should add a NetworkPolicy restricting the port to the ingress (hardening).
- **[A single shared OpenSearch account]** → ragd is the enforcement point. Anyone who can reach OpenSearch directly bypasses it. Document it, and have the charm keep OpenSearch reachable from ragd only.
- **[The egress guard breaks legitimate internal sources]** → `api.remote.egress.allow`. The error message names the blocked address and the key.
- **[Ownership changes event behaviour]** → For local principals nothing changes, since they are admins. The UI is already single-user per session.

## Migration Plan

1. Ship in the snap with the keys unregistered: no behaviour change. Verify that the socket and loopback paths and the test suite are unchanged.
2. Bump the rock to the new snap revision. With `api.remote.enabled` unset the rock behaves as today, so the smoke test still passes.
3. The charm (follow-up) relates to `oauth` and `ingress`, renders the keys, and injects the secrets.
4. Rollback: unset `api.remote.enabled` and reload. Existing per-user chat directories stay on disk, untouched.

## Resolved Questions

- **Logout target:** the login page (D13).
- **Groups filter:** `auth.oidc.groups.filter` ships in v1 (D4, Risks).
