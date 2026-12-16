package api

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/jpnorenam/rag-snap/pkg/paths"
)

// Session and flow cookie parameters (design D4).
const (
	sessionCookie = "rag_session"
	flowCookie    = "rag_oidc_flow"

	sessionMaxAge   = 8 * time.Hour
	sessionRefresh  = 10 * time.Minute
	flowMaxAge      = 5 * time.Minute
	maxCookieBytes  = 4096
	clockSkew       = 60 * time.Second
	discoveryRetry  = 10 * time.Second
	discoveryTimout = 10 * time.Second

	sessionKeyRelPath = "ragd/session.key"
	sessionKeyBytes   = 32
)

// oidcAuth is the remote listener's OIDC resource server and relying party. It
// verifies bearer JWTs, runs the browser login, and seals session cookies.
type oidcAuth struct {
	cfg  RemoteConfig
	aead cipher.AEAD
	// client is the HTTP client for discovery, JWKS, token and userinfo calls
	// (nil means http.DefaultClient; tests inject one).
	client *http.Client
	// clockOffset shifts now() (tests simulate elapsed time with it).
	clockOffset atomic.Int64

	mu      sync.Mutex
	disc    *oidcDiscovery
	lastErr error

	// refreshes deduplicates session refreshes per refresh token: a browser
	// fires parallel API calls with the same cookie, and IdPs that rotate
	// refresh tokens (Hydra) treat a second use of the old one as theft and
	// revoke the session. Entries are kept briefly so late requests carrying the
	// old cookie reuse the outcome.
	refreshMu sync.Mutex
	refreshes map[string]*refreshEntry
}

// refreshEntry is one (possibly in-flight) refresh and its outcome.
type refreshEntry struct {
	done    chan struct{}
	p       Principal
	refresh string
	err     error
	at      time.Time
}

// refreshReuse is how long a refresh outcome is reused for the same token.
const refreshReuse = time.Minute

// oidcDiscovery is everything derived from a successful discovery.
type oidcDiscovery struct {
	provider   *oidc.Provider
	access     *oidc.IDTokenVerifier
	id         *oidc.IDTokenVerifier
	oauth      oauth2.Config
	endSession string
}

func newOIDCAuth(cfg RemoteConfig, key []byte, client *http.Client) (*oidcAuth, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("session key: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("session key: %w", err)
	}
	return &oidcAuth{cfg: cfg, aead: aead, client: client}, nil
}

// now is the current time, shifted by clockOffset.
func (a *oidcAuth) now() time.Time {
	return time.Now().Add(time.Duration(a.clockOffset.Load()))
}

// clientCtx attaches the injected HTTP client so go-oidc and oauth2 use it.
func (a *oidcAuth) clientCtx(ctx context.Context) context.Context {
	if a.client == nil {
		return ctx
	}
	ctx = oidc.ClientContext(ctx, a.client)
	return context.WithValue(ctx, oauth2.HTTPClient, a.client)
}

// discoverLoop retries discovery until it succeeds or ctx ends.
func (a *oidcAuth) discoverLoop(ctx context.Context) {
	for {
		err := a.discover(ctx)
		if err == nil {
			return
		}
		log.Printf("oidc: discovery of %s failed (retrying in %s): %v", a.cfg.Issuer, discoveryRetry, err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(discoveryRetry):
		}
	}
}

// discover fetches the issuer's metadata once and builds the verifiers.
func (a *oidcAuth) discover(ctx context.Context) error {
	dctx, cancel := context.WithTimeout(ctx, discoveryTimout)
	defer cancel()
	// The provider keeps only the HTTP client from this context (for later JWKS
	// fetches); its cancellation does not outlive discovery.
	provider, err := oidc.NewProvider(a.clientCtx(dctx), a.cfg.Issuer)
	if err != nil {
		a.mu.Lock()
		a.lastErr = err
		a.mu.Unlock()
		return err
	}
	var extra struct {
		EndSession string `json:"end_session_endpoint"`
	}
	_ = provider.Claims(&extra)

	skewed := func() time.Time { return a.now().Add(-clockSkew) }
	d := &oidcDiscovery{
		provider:   provider,
		access:     provider.Verifier(&oidc.Config{ClientID: a.cfg.Audience, Now: skewed}),
		id:         provider.Verifier(&oidc.Config{ClientID: a.cfg.ClientID, Now: skewed}),
		endSession: extra.EndSession,
		oauth: oauth2.Config{
			ClientID:     a.cfg.ClientID,
			ClientSecret: a.cfg.ClientSecret,
			Endpoint:     provider.Endpoint(),
			RedirectURL:  a.cfg.URL + "/oidc/callback",
			Scopes:       a.cfg.Scopes,
		},
	}
	a.mu.Lock()
	a.disc, a.lastErr = d, nil
	a.mu.Unlock()
	log.Printf("oidc: discovered issuer %s", a.cfg.Issuer)
	return nil
}

// discovery returns the discovered state, or a 503 error until it exists.
func (a *oidcAuth) discovery() (*oidcDiscovery, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.disc == nil {
		msg := "identity provider not yet available"
		if a.lastErr != nil {
			msg += ": " + a.lastErr.Error()
		}
		return nil, &authError{status: http.StatusServiceUnavailable, msg: msg}
	}
	return a.disc, nil
}

// state is the discovery state reported in GET /1.0/status.
func (a *oidcAuth) state() string {
	if _, err := a.discovery(); err != nil {
		return err.Error()
	}
	return "ready"
}

// checkNotBefore enforces nbf with at most clockSkew of tolerance (go-oidc's own
// nbf check allows five minutes).
func (a *oidcAuth) checkNotBefore(claims map[string]any) error {
	nbf, ok := claims["nbf"].(float64)
	if !ok {
		return nil
	}
	if a.now().Add(clockSkew).Before(time.Unix(int64(nbf), 0)) {
		return errors.New("token is not valid yet")
	}
	return nil
}

// verifyBearer authenticates a bearer access token as a JWT.
func (a *oidcAuth) verifyBearer(ctx context.Context, raw string) (Principal, error) {
	d, err := a.discovery()
	if err != nil {
		return Principal{}, err
	}
	if strings.Count(raw, ".") != 2 {
		return Principal{}, unauthenticated("bearer token is not a JWT: this server requires JWT access tokens " +
			"(register the OAuth client with access_token_strategy=jwt)")
	}
	tok, err := d.access.Verify(a.clientCtx(ctx), raw)
	if err != nil {
		return Principal{}, unauthenticated("invalid access token: " + err.Error())
	}
	var claims map[string]any
	if err := tok.Claims(&claims); err != nil {
		return Principal{}, unauthenticated("invalid access token claims: " + err.Error())
	}
	if err := a.checkNotBefore(claims); err != nil {
		return Principal{}, unauthenticated("invalid access token: " + err.Error())
	}
	p := a.principal(tok.Issuer, tok.Subject, claims)
	return p, nil
}

// principal builds an OIDC principal from verified claims.
func (a *oidcAuth) principal(iss, sub string, claims map[string]any) Principal {
	groups := filterGroups(parseGroups(claims[a.cfg.GroupsClaim]), a.cfg.GroupsFilter)
	return Principal{
		Kind:    PrincipalOIDC,
		Issuer:  iss,
		Subject: sub,
		Name:    displayName(claims, sub),
		Groups:  groups,
		Admin:   a.isAdmin(groups),
		Method:  authMethodOIDC,
	}
}

// isAdmin reports whether any of groups is listed in auth.admin.groups.
func (a *oidcAuth) isAdmin(groups []string) bool {
	for _, g := range groups {
		for _, admin := range a.cfg.AdminGroups {
			if g == admin {
				return true
			}
		}
	}
	return false
}

// displayName picks name > preferred_username > email > sub.
func displayName(claims map[string]any, sub string) string {
	for _, k := range []string{"name", "preferred_username", "email"} {
		if v, ok := claims[k].(string); ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return sub
}

// parseGroups reads a groups claim holding a string array or a single string.
// Anything else (including a missing claim) means no groups.
func parseGroups(v any) []string {
	switch g := v.(type) {
	case string:
		if g == "" {
			return nil
		}
		return []string{g}
	case []any:
		out := make([]string, 0, len(g))
		for _, e := range g {
			if s, ok := e.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return g
	}
	return nil
}

// filterGroups keeps only groups starting with prefix (all when prefix is "").
func filterGroups(groups []string, prefix string) []string {
	if prefix == "" {
		return groups
	}
	out := make([]string, 0, len(groups))
	for _, g := range groups {
		if strings.HasPrefix(g, prefix) {
			out = append(out, g)
		}
	}
	return out
}

// sessionData is the sealed content of the rag_session cookie.
type sessionData struct {
	Iss     string   `json:"iss"`
	Sub     string   `json:"sub"`
	Name    string   `json:"name"`
	Groups  []string `json:"groups,omitempty"`
	Admin   bool     `json:"admin"`
	Iat     int64    `json:"iat"`
	Exp     int64    `json:"exp"`
	Refresh string   `json:"rt,omitempty"`
}

// flowData is the sealed content of the rag_oidc_flow cookie.
type flowData struct {
	State    string `json:"state"`
	Nonce    string `json:"nonce"`
	Verifier string `json:"verifier"`
	Next     string `json:"next"`
	Exp      int64  `json:"exp"`
}

// seal encrypts and authenticates v, binding it to the cookie name so a flow
// cookie can never be replayed as a session cookie.
func (a *oidcAuth) seal(name string, v any) (string, error) {
	plain, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, a.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := a.aead.Seal(nonce, nonce, plain, []byte(name))
	return base64.RawURLEncoding.EncodeToString(out), nil
}

// open decrypts a sealed cookie value into v.
func (a *oidcAuth) open(name, value string, v any) error {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return err
	}
	ns := a.aead.NonceSize()
	if len(raw) < ns {
		return errors.New("cookie too short")
	}
	plain, err := a.aead.Open(nil, raw[:ns], raw[ns:], []byte(name))
	if err != nil {
		return err
	}
	return json.Unmarshal(plain, v)
}

// setCookie writes a sealed, Secure, HttpOnly, SameSite=Lax cookie, refusing an
// oversize one instead of letting the browser drop or truncate it.
func (a *oidcAuth) setCookie(w http.ResponseWriter, name, path string, v any, maxAge time.Duration) error {
	value, err := a.seal(name, v)
	if err != nil {
		return err
	}
	c := &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		MaxAge:   int(maxAge.Seconds()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	}
	if n := len(c.String()); n > maxCookieBytes {
		return fmt.Errorf("%s cookie would be %d bytes (limit %d); reduce the groups claim with %s",
			name, n, maxCookieBytes, confOIDCGroupsFilter)
	}
	http.SetCookie(w, c)
	return nil
}

// clearCookie expires a cookie.
func clearCookie(w http.ResponseWriter, name, path string) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: "", Path: path, MaxAge: -1,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

// issueSession seals a session for p and sets the cookie.
func (a *oidcAuth) issueSession(w http.ResponseWriter, p Principal, refresh string, iat, exp time.Time) error {
	return a.setCookie(w, sessionCookie, "/", sessionData{
		Iss: p.Issuer, Sub: p.Subject, Name: p.Name, Groups: p.Groups, Admin: p.Admin,
		Iat: iat.Unix(), Exp: exp.Unix(), Refresh: refresh,
	}, exp.Sub(a.now()))
}

// sessionPrincipal authenticates the session cookie. When the session is older
// than sessionRefresh and w is non-nil it is refreshed first: groups and admin
// status are re-read from the IdP and the cookie is reissued. A failed refresh
// ends the session.
func (a *oidcAuth) sessionPrincipal(w http.ResponseWriter, r *http.Request, c *http.Cookie) (Principal, error) {
	var sd sessionData
	if err := a.open(sessionCookie, c.Value, &sd); err != nil {
		return Principal{}, loginRequired("invalid session")
	}
	now := a.now()
	if now.After(time.Unix(sd.Exp, 0)) {
		if w != nil {
			clearCookie(w, sessionCookie, "/")
		}
		return Principal{}, loginRequired("session expired")
	}
	p := Principal{
		Kind: PrincipalOIDC, Issuer: sd.Iss, Subject: sd.Sub, Name: sd.Name,
		Groups: sd.Groups, Method: authMethodOIDC, viaCookie: true,
	}
	// Admin is recomputed from config so a change to auth.admin.groups applies
	// at once rather than at the next refresh.
	p.Admin = a.isAdmin(p.Groups)

	if w == nil || now.Sub(time.Unix(sd.Iat, 0)) < sessionRefresh {
		return p, nil
	}
	fresh, refresh, err := a.refreshShared(r.Context(), sd)
	if err != nil {
		log.Printf("oidc: session refresh for sub=%q failed, ending session: %v", sd.Sub, err)
		clearCookie(w, sessionCookie, "/")
		return Principal{}, loginRequired("session refresh failed")
	}
	fresh.viaCookie = true
	if err := a.issueSession(w, fresh, refresh, now, time.Unix(sd.Exp, 0)); err != nil {
		log.Printf("oidc: reissuing session for sub=%q: %v", sd.Sub, err)
		clearCookie(w, sessionCookie, "/")
		return Principal{}, loginRequired("session could not be reissued")
	}
	return fresh, nil
}

// refreshShared runs at most one refresh per refresh token, sharing its outcome
// with concurrent and shortly-later callers holding the same session.
func (a *oidcAuth) refreshShared(ctx context.Context, sd sessionData) (Principal, string, error) {
	sum := sha256.Sum256([]byte(sd.Refresh))
	key := hex.EncodeToString(sum[:])

	a.refreshMu.Lock()
	if a.refreshes == nil {
		a.refreshes = map[string]*refreshEntry{}
	}
	for k, e := range a.refreshes {
		if !e.at.IsZero() && time.Since(e.at) > refreshReuse {
			delete(a.refreshes, k)
		}
	}
	e, inFlight := a.refreshes[key]
	if !inFlight {
		e = &refreshEntry{done: make(chan struct{})}
		a.refreshes[key] = e
	}
	a.refreshMu.Unlock()

	if !inFlight {
		// Detached from this request: another caller may be waiting on it.
		e.p, e.refresh, e.err = a.refresh(context.WithoutCancel(ctx), sd)
		a.refreshMu.Lock()
		e.at = time.Now()
		a.refreshMu.Unlock()
		close(e.done)
	} else {
		select {
		case <-e.done:
		case <-ctx.Done():
			return Principal{}, "", ctx.Err()
		}
	}
	return e.p, e.refresh, e.err
}

// refresh redeems the session's refresh token and recomputes the principal from
// the new ID token, or from userinfo when the IdP returns no ID token.
func (a *oidcAuth) refresh(ctx context.Context, sd sessionData) (Principal, string, error) {
	if sd.Refresh == "" {
		return Principal{}, "", errors.New("no refresh token (request the offline_access scope)")
	}
	d, err := a.discovery()
	if err != nil {
		return Principal{}, "", err
	}
	ctx = a.clientCtx(ctx)
	tok, err := d.oauth.TokenSource(ctx, &oauth2.Token{RefreshToken: sd.Refresh, Expiry: time.Unix(1, 0)}).Token()
	if err != nil {
		return Principal{}, "", err
	}
	claims, iss, sub, err := a.tokenClaims(ctx, d, tok, "")
	if err != nil {
		return Principal{}, "", err
	}
	if iss != sd.Iss || sub != sd.Sub {
		return Principal{}, "", errors.New("refreshed identity does not match the session")
	}
	rt := tok.RefreshToken
	if rt == "" {
		rt = sd.Refresh
	}
	return a.principal(iss, sub, claims), rt, nil
}

// tokenClaims verifies the ID token in tok (checking nonce when non-empty) and
// returns its claims, falling back to userinfo for the groups claim. On refresh
// an IdP may omit the ID token, in which case userinfo provides the claims.
func (a *oidcAuth) tokenClaims(ctx context.Context, d *oidcDiscovery, tok *oauth2.Token, nonce string) (claims map[string]any, iss, sub string, err error) {
	claims = map[string]any{}
	rawID, _ := tok.Extra("id_token").(string)
	switch {
	case rawID != "":
		idt, err := d.id.Verify(ctx, rawID)
		if err != nil {
			return nil, "", "", fmt.Errorf("verifying ID token: %w", err)
		}
		if nonce != "" && idt.Nonce != nonce {
			return nil, "", "", errors.New("ID token nonce mismatch")
		}
		if err := idt.Claims(&claims); err != nil {
			return nil, "", "", err
		}
		if err := a.checkNotBefore(claims); err != nil {
			return nil, "", "", err
		}
		iss, sub = idt.Issuer, idt.Subject
	case nonce != "":
		return nil, "", "", errors.New("token response has no ID token")
	}

	if _, ok := claims[a.cfg.GroupsClaim]; !ok || sub == "" {
		ui, err := d.provider.UserInfo(ctx, oauth2.StaticTokenSource(tok))
		if err != nil {
			if sub == "" {
				return nil, "", "", fmt.Errorf("fetching userinfo: %w", err)
			}
		} else {
			var uc map[string]any
			if err := ui.Claims(&uc); err == nil {
				if sub == "" {
					sub, iss = ui.Subject, a.cfg.Issuer
					for k, v := range uc {
						claims[k] = v
					}
				} else if ui.Subject == sub {
					if g, ok := uc[a.cfg.GroupsClaim]; ok {
						claims[a.cfg.GroupsClaim] = g
					}
				}
			}
		}
	}
	return claims, iss, sub, nil
}

// loginRequired is a 401 carrying the "login_required" reason.
func loginRequired(msg string) error {
	return &authError{status: http.StatusUnauthorized, reason: errLoginRequired, msg: msg}
}

// authenticateRemote authenticates a remote request by bearer JWT or session
// cookie. The localhost token and the rag_ui_token cookie are never considered.
func (s *Server) authenticateRemote(w http.ResponseWriter, r *http.Request) (Principal, error) {
	if s.oidc == nil {
		return Principal{}, &authError{status: http.StatusServiceUnavailable, msg: "remote authentication is not configured"}
	}
	if _, err := s.oidc.discovery(); err != nil {
		return Principal{}, err
	}
	if raw := bearerToken(r); raw != "" {
		return s.oidc.verifyBearer(r.Context(), raw)
	}
	if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
		return s.oidc.sessionPrincipal(w, r, c)
	}
	return Principal{}, loginRequired("authentication required: sign in at /oidc/login or send an OIDC bearer token")
}

// loadSessionKey returns the 32-byte session key: RAG_SESSION_KEY (base64) when
// set, otherwise a key generated once and kept owner-only under the state dir
// (the same pattern as the localhost token).
func loadSessionKey() ([]byte, error) {
	if raw := strings.TrimSpace(os.Getenv(envSessionKey)); raw != "" {
		key, err := decodeKey(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", envSessionKey, err)
		}
		return key, nil
	}

	path := filepath.Join(paths.StateDir(), sessionKeyRelPath)
	if data, err := os.ReadFile(path); err == nil {
		if key, err := decodeKey(strings.TrimSpace(string(data))); err == nil {
			return key, nil
		}
		return nil, fmt.Errorf("session key file %s is not a base64 %d-byte key", path, sessionKeyBytes)
	}
	key := make([]byte, sessionKeyBytes)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generating session key: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("creating session key directory: %w", err)
	}
	if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(key)), 0o600); err != nil {
		return nil, fmt.Errorf("writing session key to %s: %w", path, err)
	}
	return key, nil
}

// decodeKey decodes a base64 (standard or URL, padded or not) 32-byte key.
func decodeKey(raw string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if key, err := enc.DecodeString(raw); err == nil {
			if len(key) != sessionKeyBytes {
				return nil, fmt.Errorf("key must be %d bytes, got %d", sessionKeyBytes, len(key))
			}
			return key, nil
		}
	}
	return nil, errors.New("key is not valid base64")
}
