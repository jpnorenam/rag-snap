## 1. Principal seam

- [x] 1.1 Introduce `Principal` (kind, issuer, subject, name, groups, admin) and `principalKey()` in `internal/api`. Change `authenticate()` to return a principal; peercred and loopback-token callers become local admins.
- [x] 1.2 Make `requireAuth` store the principal in the request context, and add a `principalFrom(ctx)` helper. Keep existing peercred and loopback tests passing unchanged.
- [x] 1.3 Add `transportRemote` to `connContext`. Reject the localhost token and the `rag_ui_token` cookie on the remote transport, and OIDC credentials on the socket and loopback transports.

## 2. Remote listener

- [x] 2.1 Add config resolution for `api.remote.enabled|address|url|egress.allow`, `auth.oidc.issuer|client.id|audience|scopes|groups.claim|groups.filter` and `auth.admin.groups`, with code defaults. Keep the keys out of `apps/package-config.sh`.
- [x] 2.2 Implement fail-closed validation (https URL, issuer, client id, `OIDC_CLIENT_SECRET`, admin groups). Report the outcome in the listener state of `GET /1.0/status`.
- [x] 2.3 Bind the remote listener with the shared `registerAPI` mux plus `/oidc/*` and `/ui/`, and rebind it on `SIGHUP` like the loopback listener.
- [x] 2.4 Write tests covering: disabled by default; each missing key prevents binding while the local listeners keep serving; non-https URL refused; reload binds after a fix.

## 3. OIDC verification and sessions

- [x] 3.1 Add `coreos/go-oidc/v3` and `golang.org/x/oauth2`. Implement lazy discovery with retry, and answer `503` until it succeeds.
- [x] 3.2 Implement bearer JWT verification (signature, `iss`, `aud` defaulting to the client id, `exp`/`nbf` with 60 s skew), groups-claim parsing (array or string, optional prefix filter), and a clear rejection for non-JWT tokens.
- [x] 3.3 Implement session-key loading: `RAG_SESSION_KEY`, otherwise a `0600` key generated under `paths.StateDir()/ragd/session.key`.
- [x] 3.4 Implement `/oidc/login` (PKCE S256, state, nonce, flow cookie, relative-only `next`), `/oidc/callback` (code exchange, ID-token and nonce verification, groups from the ID token with userinfo as fallback), `POST /oidc/logout` (clear the cookie; go through the end-session endpoint when advertised, with `post_logout_redirect_uri=<url>/oidc/login?logged_out=1`), and `prompt=login` on `/oidc/login?logged_out=1`.
- [x] 3.5 Implement the AES-256-GCM session cookie (`HttpOnly`, `Secure`, `SameSite=Lax`, 8 h max), refresh after 10 min with recomputed groups and admin status, end the session when a refresh fails, and refuse cookies over 4 KB.
- [x] 3.6 Enforce the `Origin` check for cookie-authenticated non-GET requests and websocket upgrades.
- [x] 3.7 Implement admin-only admission: `401 login_required` when unauthenticated, `403` when authenticated but outside `auth.admin.groups`.
- [x] 3.8 Add the audit-log line for mutating OIDC requests (method, route pattern, iss, sub, name, status; never bodies or tokens).
- [x] 3.9 Write tests against a local test IdP (`httptest` with JWKS and a token endpoint) covering: valid, expired, wrong-audience and opaque tokens; state mismatch; open-redirect attempt; tampered cookie; refresh that drops admin; groups filter keeps only prefixed groups; logout lands on login with `prompt=login`, with and without an end-session endpoint; cross-site POST and websocket upgrade.

## 4. Ownership and scoping

- [x] 4.1 Record the owner on `operations.create`, and add `owner{kind,name}` to the operation JSON.
- [x] 4.2 Scope list, get, wait, cancel and the websocket to owner-or-admin, returning `404` otherwise.
- [x] 4.3 Filter the events hub per subscriber principal (owned operation events only for non-admins, no logging events).
- [x] 4.4 Resolve the chat store per principal (`ragd/chats` for local, `ragd/users/<key>/chats` for OIDC), including save and resume from chat sessions.
- [x] 4.5 Make `/1.0/knowledge/gdrive/*` and `/1.0/config` admin-only for OIDC principals, never include the localhost token in `GET /1.0` for OIDC principals, and refuse daemon-local directory import for OIDC principals.
- [x] 4.6 Add the `identity` object to `GET /1.0` (the existing `auth` string stays, for compatibility).
- [x] 4.7 Write tests covering ownership visibility, event filtering, chat isolation, token omission and the admin-only routes, using a non-admin test principal injected through the seam.

## 5. Egress guard

- [x] 5.1 Let `processing` URL, GitHub and Gitea fetchers and `repo-preview` accept an injected `*http.Client`.
- [x] 5.2 Implement a dialer `Control` hook that blocks loopback, RFC 1918, RFC 6598, link-local, ULA, unspecified and multicast addresses unless they match `api.remote.egress.allow`, and use it for OIDC principals only.
- [x] 5.3 Write tests covering: metadata IP blocked; a redirect to a private IP blocked; an allowlisted hostname allowed; local principals unrestricted.

## 6. UI

- [x] 6.1 Handle `401 login_required` in `ui/lib/api/envelope.ts` by navigating to `/oidc/login?next=<path>`.
- [x] 6.2 Add a user menu with display name and *Sign out* (POST `/oidc/logout`), shown only for OIDC principals.
- [x] 6.3 Disable the Drive import option, with the reason shown, for non-admin OIDC principals (the `ui-conventions` chooser pattern keeps an unavailable option visible). It is reachable only once `add-openfga-authorization` admits non-admins, but gating on the `auth.admin` flag now avoids rework.
- [ ] 6.4 Verify compliance with the `ui-conventions` skill: both themes, a keyboard-only pass, `--vf-*` tokens, and all four view states.

## 7. Docs, spec and validation

- [x] 7.1 Regenerate `rest-api.yaml` with the `/oidc/*` routes, the `identity` object and the `owner` field, and pass `make spec-check`.
- [x] 7.2 Add a "Remote access and OIDC" section under "Running outside a snap" in `docs/usage.md`: keys, secrets, the OAuth client registration the charm needs (JWT access tokens, redirect URI `<url>/oidc/callback`, post-logout URI `<url>/oidc/login?logged_out=1`), the groups filter, the revocation window, the egress allowlist, and the shared OpenSearch account caveat.
- [x] 7.3 Update the rock's `docs/porting-gaps.md` (G4/G5 resolved by the remote listener) and the compose example with a local IdP, in `../charmed-rag-snap-rock`.
- [x] 7.4 Run `make all`.
- [x] 7.5 Build and install the snap. Verify that `rag set api.remote.enabled=true` is rejected, and that the socket, loopback and UI behave as before.
- [x] 7.6 Rebuild the rock against the new snap. Verify the existing smoke test, then an end-to-end login against a test IdP in compose (UI sign-in, bearer-token API call, non-admin `403`).
