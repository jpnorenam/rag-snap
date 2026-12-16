package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/common"
	"github.com/jpnorenam/rag-snap/pkg/storage"
)

const testRemoteURL = "https://rag.example.com"

// testRemoteConfig is a complete, valid remote configuration against idp, with
// "rag-admins" as the admin group.
func testRemoteConfig(idp *testIDP) RemoteConfig {
	return RemoteConfig{
		Enabled:      true,
		Address:      "127.0.0.1:0",
		URL:          testRemoteURL,
		Issuer:       idp.issuer(),
		ClientID:     testClientID,
		Audience:     testClientID,
		Scopes:       splitList(defaultOIDCScopes),
		GroupsClaim:  defaultGroupsClaim,
		AdminGroups:  []string{"rag-admins"},
		ClientSecret: testClientSecret,
	}
}

// remoteHarness is a running server with the remote listener, and the IdP.
type remoteHarness struct {
	t    *testing.T
	idp  *testIDP
	srv  *Server
	sock string
	base string // http://127.0.0.1:<port> of the remote listener
	http *http.Client
}

// startRemote starts a server with cfg as its remote config and waits until the
// remote listener has either started (and finished discovery) or failed.
func startRemote(t *testing.T, idp *testIDP, cfg RemoteConfig, mutate ...func(*Options)) *remoteHarness {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config")
	if err := os.WriteFile(cfgPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := storage.NewFileConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	mutate = append([]func(*Options){func(o *Options) { o.Remote = cfg }}, mutate...)
	sock, srv := startTestServerWithStore(t, dir, testBackends(), store, mutate...)

	h := &remoteHarness{t: t, idp: idp, srv: srv, sock: sock, http: &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       10 * time.Second,
	}}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		srv.remoteSt.mu.Lock()
		running, addr, errMsg := srv.remoteSt.running, srv.remoteSt.address, srv.remoteSt.err
		srv.remoteSt.mu.Unlock()
		if errMsg != "" {
			return h
		}
		if running && (idp == nil || srv.oidc.state() == "ready") {
			h.base = "http://" + addr
			return h
		}
		time.Sleep(20 * time.Millisecond)
	}
	if idp == nil {
		// An unreachable IdP: running without discovery is the expected state.
		srv.remoteSt.mu.Lock()
		h.base = "http://" + srv.remoteSt.address
		srv.remoteSt.mu.Unlock()
		return h
	}
	t.Fatalf("remote listener did not become ready")
	return nil
}

// testResponse is a response whose body has been read and closed.
type testResponse struct {
	StatusCode int
	Header     http.Header
	Body       []byte
	Request    *http.Request
	cookies    []*http.Cookie
}

// Cookies returns the cookies the response set.
func (r *testResponse) Cookies() []*http.Cookie { return r.cookies }

// readResponse reads and closes resp.
func readResponse(t *testing.T, resp *http.Response) *testResponse {
	t.Helper()
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusSwitchingProtocols {
		// An upgraded connection's body never ends: do not read it.
		return &testResponse{StatusCode: resp.StatusCode, Header: resp.Header, Request: resp.Request, cookies: resp.Cookies()}
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading response: %v", err)
	}
	return &testResponse{StatusCode: resp.StatusCode, Header: resp.Header, Body: body, Request: resp.Request, cookies: resp.Cookies()}
}

// do sends a request to the remote listener.
func (h *remoteHarness) do(method, path string, body io.Reader, mutate ...func(*http.Request)) *testResponse {
	h.t.Helper()
	req, err := http.NewRequest(method, h.base+path, body)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, m := range mutate {
		m(req)
	}
	resp, err := h.http.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	return readResponse(h.t, resp)
}

func bearer(tok string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
}

func withCookie(c *http.Cookie) func(*http.Request) {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value}) }
}

func withHeader(k, v string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set(k, v) }
}

func cookieNamed(resp *testResponse, name string) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// startLogin calls /oidc/login and returns the authorization request's query
// and the flow cookie.
func (h *remoteHarness) startLogin(query string) (url.Values, *http.Cookie) {
	h.t.Helper()
	resp := h.do(http.MethodGet, "/oidc/login"+query, nil)
	if resp.StatusCode != http.StatusFound {
		h.t.Fatalf("/oidc/login: status %d", resp.StatusCode)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		h.t.Fatal(err)
	}
	flow := cookieNamed(resp, flowCookie)
	if flow == nil {
		h.t.Fatal("/oidc/login set no flow cookie")
	}
	return loc.Query(), flow
}

// login runs the browser flow for sub and returns the session cookie and the
// post-login redirect.
func (h *remoteHarness) login(sub, next string) (session *http.Cookie, landing string) {
	h.t.Helper()
	q := ""
	if next != "" {
		q = "?next=" + url.QueryEscape(next)
	}
	authz, flow := h.startLogin(q)
	code := h.idp.issueCode(sub, authz.Get("nonce"), authz.Get("code_challenge"))
	resp := h.do(http.MethodGet, "/oidc/callback?code="+url.QueryEscape(code)+"&state="+url.QueryEscape(authz.Get("state")),
		nil, withCookie(flow))
	if resp.StatusCode != http.StatusFound {
		h.t.Fatalf("/oidc/callback: status %d: %s", resp.StatusCode, resp.Body)
	}
	session = cookieNamed(resp, sessionCookie)
	if session == nil || session.Value == "" {
		h.t.Fatal("callback set no session cookie")
	}
	if !session.HttpOnly || !session.Secure || session.SameSite != http.SameSiteLaxMode {
		h.t.Fatalf("session cookie attributes: %+v", session)
	}
	return session, resp.Header.Get("Location")
}

func decodeEnvelope(t *testing.T, resp *testResponse) map[string]any {
	t.Helper()
	var env map[string]any
	if err := json.Unmarshal(resp.Body, &env); err != nil {
		t.Fatalf("decoding envelope: %v", err)
	}
	return env
}

func expectStatus(t *testing.T, resp *testResponse, want int) {
	t.Helper()
	if resp.StatusCode != want {
		t.Fatalf("%s %s: status %d, want %d: %s", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, want, resp.Body)
	}
}

// --- 2.4 remote listener lifecycle -----------------------------------------

func TestRemoteDisabledByDefault(t *testing.T) {
	sock, srv := startTestServer(t, testBackends())
	if srv.remoteSrv != nil || srv.remoteStatus() != nil {
		t.Fatal("remote listener started without api.remote.enabled")
	}
	raw, err := dialSocket(sock).Get("http://ragd/1.0/status")
	if err != nil {
		t.Fatal(err)
	}
	env := decodeEnvelope(t, readResponse(t, raw))
	ragd := env["metadata"].(map[string]any)["ragd"].(map[string]any)
	if _, ok := ragd["listeners"].(map[string]any)["remote"]; ok {
		t.Fatal("status reports a remote listener while it is disabled")
	}
}

func TestRemoteIncompleteConfigNotBound(t *testing.T) {
	idp := newTestIDP(t, false)
	cases := map[string]struct {
		mutate func(*RemoteConfig)
		want   string
	}{
		"missing issuer":       {func(c *RemoteConfig) { c.Issuer = "" }, confOIDCIssuer},
		"missing client id":    {func(c *RemoteConfig) { c.ClientID = "" }, confOIDCClientID},
		"missing secret":       {func(c *RemoteConfig) { c.ClientSecret = "" }, envOIDCClientSecret},
		"missing admin groups": {func(c *RemoteConfig) { c.AdminGroups = nil }, confAuthAdminGroups},
		"missing url":          {func(c *RemoteConfig) { c.URL = "" }, confAPIRemoteURL},
		"non-https url":        {func(c *RemoteConfig) { c.URL = "http://rag.example.com" }, "must be an absolute https:// URL"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := testRemoteConfig(idp)
			tc.mutate(&cfg)
			h := startRemote(t, idp, cfg)
			st := h.srv.remoteStatus()
			if st == nil || st.Running || !strings.Contains(st.Error, tc.want) {
				t.Fatalf("remote status = %+v, want not running with an error naming %q", st, tc.want)
			}
			// The local listeners keep serving.
			resp, err := dialSocket(h.sock).Get("http://ragd/1.0")
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("socket GET /1.0 = %d with a failed remote listener", resp.StatusCode)
			}
		})
	}
}

// TestRemoteReloadBindsAfterFix mirrors ragd's reload: each SIGHUP re-resolves
// the config file and builds a new server, so a fixed key binds the listener.
func TestRemoteReloadBindsAfterFix(t *testing.T) {
	idp := newTestIDP(t, false)
	t.Setenv(envOIDCClientSecret, testClientSecret)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config")
	lines := make([]string, 0, 6)
	lines = append(lines,
		confAPIRemoteEnabled+"=true",
		confAPIRemoteAddress+"=127.0.0.1:0",
		confAPIRemoteURL+"="+testRemoteURL,
		confOIDCClientID+"="+testClientID,
		confAuthAdminGroups+"=rag-admins",
	)
	resolve := func() RemoteConfig {
		t.Helper()
		if err := os.WriteFile(cfgPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		store, err := storage.NewFileConfig(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		return ResolveRemoteConfig(&common.Context{Config: store})
	}

	first := resolve()
	if err := first.Validate(); err == nil || !strings.Contains(err.Error(), confOIDCIssuer) {
		t.Fatalf("validation without issuer = %v", err)
	}
	if h := startRemote(t, idp, first); h.srv.remoteStatus().Running {
		t.Fatal("remote listener bound without an issuer")
	}

	lines = append(lines, confOIDCIssuer+"="+idp.issuer())
	fixed := resolve()
	h := startRemote(t, idp, fixed)
	if st := h.srv.remoteStatus(); !st.Running || st.OIDC != "ready" {
		t.Fatalf("after reload: remote status = %+v", st)
	}
}

func TestRemoteDiscoveryPendingAnswers503(t *testing.T) {
	idp := newTestIDP(t, false)
	cfg := testRemoteConfig(idp)
	cfg.Issuer = "http://127.0.0.1:1" // nothing listens: discovery keeps failing
	h := startRemote(t, nil, cfg)
	expectStatus(t, h.do(http.MethodGet, "/1.0", nil), http.StatusServiceUnavailable)
	expectStatus(t, h.do(http.MethodGet, "/oidc/login", nil), http.StatusServiceUnavailable)
}

// --- 3.9 bearer tokens -------------------------------------------------------

func TestRemoteBearerTokens(t *testing.T) {
	idp := newTestIDP(t, false)
	idp.setUser("alice", "Alice", "rag-admins")
	idp.setUser("bob", "Bob", "staff")
	h := startRemote(t, idp, testRemoteConfig(idp))

	t.Run("valid admin token", func(t *testing.T) {
		resp := h.do(http.MethodGet, "/1.0", nil, bearer(idp.accessToken("alice", testClientID, time.Hour)))
		expectStatus(t, resp, http.StatusOK)
		id := decodeEnvelope(t, resp)["metadata"].(map[string]any)["identity"].(map[string]any)
		if id["method"] != "oidc" || id["kind"] != "oidc" || id["admin"] != true || id["subject"] != "alice" || id["name"] != "Alice" {
			t.Fatalf("identity = %v", id)
		}
	})
	t.Run("expired token", func(t *testing.T) {
		resp := h.do(http.MethodGet, "/1.0", nil, bearer(idp.accessToken("alice", testClientID, -2*time.Minute)))
		expectStatus(t, resp, http.StatusUnauthorized)
	})
	t.Run("expired within skew", func(t *testing.T) {
		resp := h.do(http.MethodGet, "/1.0", nil, bearer(idp.accessToken("alice", testClientID, -30*time.Second)))
		expectStatus(t, resp, http.StatusOK)
	})
	t.Run("wrong audience", func(t *testing.T) {
		resp := h.do(http.MethodGet, "/1.0", nil, bearer(idp.accessToken("alice", "someone-else", time.Hour)))
		expectStatus(t, resp, http.StatusUnauthorized)
	})
	t.Run("opaque token", func(t *testing.T) {
		resp := h.do(http.MethodGet, "/1.0", nil, bearer("ory_at_opaque-token-value"))
		expectStatus(t, resp, http.StatusUnauthorized)
		if msg := decodeEnvelope(t, resp)["error"].(string); !strings.Contains(msg, "JWT access tokens") {
			t.Fatalf("opaque token message = %q", msg)
		}
	})
	t.Run("forged signature", func(t *testing.T) {
		other := newTestIDP(t, false)
		other.setUser("alice", "Alice", "rag-admins")
		forged := other.accessToken("alice", testClientID, time.Hour)
		// Same claims, but iss is the other IdP: rewrite to look like ours is not
		// possible without the key, so the token fails either on iss or signature.
		expectStatus(t, h.do(http.MethodGet, "/1.0", nil, bearer(forged)), http.StatusUnauthorized)
	})
	t.Run("non-admin denied", func(t *testing.T) {
		resp := h.do(http.MethodGet, "/1.0", nil, bearer(idp.accessToken("bob", testClientID, time.Hour)))
		expectStatus(t, resp, http.StatusForbidden)
		if msg := decodeEnvelope(t, resp)["error"].(string); !strings.Contains(msg, "not authorized for this instance") {
			t.Fatalf("non-admin message = %q", msg)
		}
	})
	t.Run("unauthenticated asks for login", func(t *testing.T) {
		resp := h.do(http.MethodGet, "/1.0/knowledge", nil)
		expectStatus(t, resp, http.StatusUnauthorized)
		if env := decodeEnvelope(t, resp); env["error_reason"] != errLoginRequired || env["error_code"] != float64(401) {
			t.Fatalf("envelope = %v", env)
		}
	})
}

func TestRemoteRejectsLocalhostToken(t *testing.T) {
	idp := newTestIDP(t, false)
	h := startRemote(t, idp, testRemoteConfig(idp), func(o *Options) {
		o.Loopback = LoopbackConfig{Enabled: true, Address: "127.0.0.1:0"}
	})
	if h.srv.token == "" {
		t.Fatal("loopback token not generated")
	}
	expectStatus(t, h.do(http.MethodGet, "/1.0", nil, bearer(h.srv.token)), http.StatusUnauthorized)
	expectStatus(t, h.do(http.MethodGet, "/1.0", nil, withCookie(&http.Cookie{Name: uiTokenCookie, Value: h.srv.token})),
		http.StatusUnauthorized)
	resp := h.do(http.MethodGet, "/ui/login?token="+h.srv.token, nil)
	if cookieNamed(resp, uiTokenCookie) != nil {
		t.Fatal("/ui/login set the localhost-token cookie on the remote listener")
	}
}

func TestLoopbackRejectsOIDCToken(t *testing.T) {
	idp := newTestIDP(t, false)
	idp.setUser("alice", "Alice", "rag-admins")
	base, _ := startTestServerWithLoopback(t, testBackends())
	resp := getLoopback(t, base, bearer(idp.accessToken("alice", testClientID, time.Hour)))
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("OIDC token on loopback: status %d, want 403", resp.StatusCode)
	}
}

// --- 3.9 browser login, sessions, logout -------------------------------------

func TestRemoteBrowserLogin(t *testing.T) {
	idp := newTestIDP(t, false)
	idp.setUser("alice", "Alice", "rag-admins", "staff")
	h := startRemote(t, idp, testRemoteConfig(idp))

	t.Run("authorization request", func(t *testing.T) {
		authz, _ := h.startLogin("")
		if authz.Get("redirect_uri") != testRemoteURL+"/oidc/callback" ||
			authz.Get("code_challenge_method") != "S256" || authz.Get("code_challenge") == "" ||
			authz.Get("nonce") == "" || authz.Get("state") == "" || authz.Get("client_id") != testClientID {
			t.Fatalf("authorization request = %v", authz)
		}
		if authz.Get("prompt") != "" {
			t.Fatalf("prompt = %q on a normal login", authz.Get("prompt"))
		}
	})
	t.Run("forwarded headers ignored", func(t *testing.T) {
		resp := h.do(http.MethodGet, "/oidc/login", nil,
			withHeader("X-Forwarded-Host", "evil.example"), withHeader("X-Forwarded-Proto", "http"),
			withHeader("Forwarded", "host=evil.example"))
		loc, _ := url.Parse(resp.Header.Get("Location"))
		if got := loc.Query().Get("redirect_uri"); got != testRemoteURL+"/oidc/callback" {
			t.Fatalf("redirect_uri = %q", got)
		}
	})
	t.Run("successful login and session use", func(t *testing.T) {
		session, next := h.login("alice", "/ui/knowledge")
		if next != "/ui/knowledge" {
			t.Fatalf("post-login redirect = %q", next)
		}
		resp := h.do(http.MethodGet, "/1.0", nil, withCookie(session))
		expectStatus(t, resp, http.StatusOK)
		id := decodeEnvelope(t, resp)["metadata"].(map[string]any)["identity"].(map[string]any)
		if id["subject"] != "alice" || id["admin"] != true {
			t.Fatalf("identity = %v", id)
		}
	})
	t.Run("open redirect prevented", func(t *testing.T) {
		for _, next := range []string{"https://evil.example/", "//evil.example/", "/\\evil.example", "javascript:alert(1)"} {
			if _, got := h.login("alice", next); got != defaultNext {
				t.Fatalf("next=%q redirected to %q", next, got)
			}
		}
	})
	t.Run("state mismatch", func(t *testing.T) {
		authz, flow := h.startLogin("")
		code := idp.issueCode("alice", authz.Get("nonce"), authz.Get("code_challenge"))
		resp := h.do(http.MethodGet, "/oidc/callback?code="+code+"&state=wrong", nil, withCookie(flow))
		expectStatus(t, resp, http.StatusBadRequest)
		if c := cookieNamed(resp, sessionCookie); c != nil && c.Value != "" {
			t.Fatal("state mismatch set a session")
		}
	})
	t.Run("wrong PKCE verifier", func(t *testing.T) {
		authz, flow := h.startLogin("")
		code := idp.issueCode("alice", authz.Get("nonce"), "not-the-challenge")
		resp := h.do(http.MethodGet, "/oidc/callback?code="+code+"&state="+authz.Get("state"), nil, withCookie(flow))
		expectStatus(t, resp, http.StatusBadRequest)
	})
	t.Run("nonce mismatch", func(t *testing.T) {
		authz, flow := h.startLogin("")
		code := idp.issueCode("alice", "another-nonce", authz.Get("code_challenge"))
		resp := h.do(http.MethodGet, "/oidc/callback?code="+code+"&state="+authz.Get("state"), nil, withCookie(flow))
		expectStatus(t, resp, http.StatusBadRequest)
	})
	t.Run("tampered cookie", func(t *testing.T) {
		session, _ := h.login("alice", "")
		raw := []byte(session.Value)
		if raw[10] == 'A' {
			raw[10] = 'B'
		} else {
			raw[10] = 'A'
		}
		resp := h.do(http.MethodGet, "/1.0", nil, withCookie(&http.Cookie{Name: sessionCookie, Value: string(raw)}))
		expectStatus(t, resp, http.StatusUnauthorized)
	})
	t.Run("flow cookie is not a session", func(t *testing.T) {
		_, flow := h.startLogin("")
		resp := h.do(http.MethodGet, "/1.0", nil, withCookie(&http.Cookie{Name: sessionCookie, Value: flow.Value}))
		expectStatus(t, resp, http.StatusUnauthorized)
	})
}

func TestRemoteSessionRefresh(t *testing.T) {
	idp := newTestIDP(t, false)
	idp.setUser("alice", "Alice", "rag-admins")
	h := startRemote(t, idp, testRemoteConfig(idp))

	t.Run("refresh that drops admin", func(t *testing.T) {
		h.srv.oidc.clockOffset.Store(0)
		session, _ := h.login("alice", "")
		expectStatus(t, h.do(http.MethodGet, "/1.0", nil, withCookie(session)), http.StatusOK)

		idp.setUser("alice", "Alice", "staff")
		// Before the refresh interval the cookie's groups still apply.
		expectStatus(t, h.do(http.MethodGet, "/1.0", nil, withCookie(session)), http.StatusOK)

		h.srv.oidc.clockOffset.Store(int64(11 * time.Minute))
		resp := h.do(http.MethodGet, "/1.0", nil, withCookie(session))
		expectStatus(t, resp, http.StatusForbidden)
		if c := cookieNamed(resp, sessionCookie); c == nil || c.Value == "" {
			t.Fatal("refresh did not reissue the session cookie")
		}
	})
	t.Run("failed refresh ends the session", func(t *testing.T) {
		h.srv.oidc.clockOffset.Store(0)
		idp.setUser("alice", "Alice", "rag-admins")
		session, _ := h.login("alice", "")
		idp.mu.Lock()
		idp.failRefresh = true
		idp.mu.Unlock()
		t.Cleanup(func() { idp.mu.Lock(); idp.failRefresh = false; idp.mu.Unlock() })

		h.srv.oidc.clockOffset.Store(int64(11 * time.Minute))
		resp := h.do(http.MethodGet, "/1.0", nil, withCookie(session))
		expectStatus(t, resp, http.StatusUnauthorized)
		if c := cookieNamed(resp, sessionCookie); c == nil || c.MaxAge >= 0 {
			t.Fatal("failed refresh did not clear the session cookie")
		}
	})
	t.Run("concurrent requests share one refresh", func(t *testing.T) {
		h.srv.oidc.clockOffset.Store(0)
		idp.setUser("alice", "Alice", "rag-admins")
		session, _ := h.login("alice", "")
		idp.mu.Lock()
		idp.rotate, idp.refreshCalls = true, 0
		idp.mu.Unlock()
		t.Cleanup(func() { idp.mu.Lock(); idp.rotate = false; idp.mu.Unlock() })

		h.srv.oidc.clockOffset.Store(int64(11 * time.Minute))
		var wg sync.WaitGroup
		codes := make([]int, 8)
		for i := range codes {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				req, _ := http.NewRequest(http.MethodGet, h.base+"/1.0", http.NoBody)
				req.AddCookie(&http.Cookie{Name: session.Name, Value: session.Value})
				resp, err := h.http.Do(req)
				if err != nil {
					return
				}
				codes[i] = resp.StatusCode
				resp.Body.Close()
			}(i)
		}
		wg.Wait()
		for i, c := range codes {
			if c != http.StatusOK {
				t.Fatalf("request %d: status %d", i, c)
			}
		}
		idp.mu.Lock()
		calls := idp.refreshCalls
		idp.mu.Unlock()
		if calls != 1 {
			t.Fatalf("refresh grants = %d, want 1", calls)
		}
	})
	t.Run("session expires after 8 hours", func(t *testing.T) {
		h.srv.oidc.clockOffset.Store(0)
		session, _ := h.login("alice", "")
		h.srv.oidc.clockOffset.Store(int64(sessionMaxAge + time.Minute))
		expectStatus(t, h.do(http.MethodGet, "/1.0", nil, withCookie(session)), http.StatusUnauthorized)
	})
}

func TestRemoteGroupsFilter(t *testing.T) {
	idp := newTestIDP(t, false)
	idp.setUser("alice", "Alice", "rag-admins", "rag-editors", "unrelated", "rag")
	cfg := testRemoteConfig(idp)
	cfg.GroupsFilter = "rag-"
	h := startRemote(t, idp, cfg)

	check := func(resp *testResponse) {
		t.Helper()
		expectStatus(t, resp, http.StatusOK)
		id := decodeEnvelope(t, resp)["metadata"].(map[string]any)["identity"].(map[string]any)
		got, _ := json.Marshal(id["groups"])
		if string(got) != `["rag-admins","rag-editors"]` {
			t.Fatalf("groups = %s", got)
		}
	}
	check(h.do(http.MethodGet, "/1.0", nil, bearer(idp.accessToken("alice", testClientID, time.Hour))))
	session, _ := h.login("alice", "")
	check(h.do(http.MethodGet, "/1.0", nil, withCookie(session)))
}

func TestRemoteLogout(t *testing.T) {
	for _, endSession := range []bool{true, false} {
		name := "without end-session endpoint"
		if endSession {
			name = "with end-session endpoint"
		}
		t.Run(name, func(t *testing.T) {
			idp := newTestIDP(t, endSession)
			idp.setUser("alice", "Alice", "rag-admins")
			h := startRemote(t, idp, testRemoteConfig(idp))
			session, _ := h.login("alice", "")

			resp := h.do(http.MethodPost, "/oidc/logout", nil, withCookie(session), withHeader("Origin", testRemoteURL))
			expectStatus(t, resp, http.StatusSeeOther)
			if c := cookieNamed(resp, sessionCookie); c == nil || c.MaxAge >= 0 {
				t.Fatal("logout did not clear the session cookie")
			}
			loginPage := testRemoteURL + "/oidc/login?logged_out=1"
			loc := resp.Header.Get("Location")
			if endSession {
				u, _ := url.Parse(loc)
				if !strings.HasPrefix(loc, idp.issuer()+"/logout?") ||
					u.Query().Get("post_logout_redirect_uri") != loginPage || u.Query().Get("client_id") != testClientID {
					t.Fatalf("logout redirect = %q", loc)
				}
			} else if loc != loginPage {
				t.Fatalf("logout redirect = %q, want %q", loc, loginPage)
			}

			// The login page asks the IdP for credentials rather than reusing its session.
			authz, _ := h.startLogin("?logged_out=1")
			if authz.Get("prompt") != "login" {
				t.Fatalf("prompt = %q after logout", authz.Get("prompt"))
			}
		})
	}
}

func TestRemoteLogoutCrossSiteRefused(t *testing.T) {
	idp := newTestIDP(t, false)
	h := startRemote(t, idp, testRemoteConfig(idp))
	expectStatus(t, h.do(http.MethodPost, "/oidc/logout", nil, withHeader("Origin", "https://evil.example")), http.StatusForbidden)
}

// --- 3.9 origin checks -------------------------------------------------------

func TestRemoteOriginCheck(t *testing.T) {
	idp := newTestIDP(t, false)
	idp.setUser("alice", "Alice", "rag-admins")
	h := startRemote(t, idp, testRemoteConfig(idp))
	session, _ := h.login("alice", "")
	tok := idp.accessToken("alice", testClientID, time.Hour)

	// PUT /1.0/config/{key} reaches the read-only config store (409) once it is
	// admitted, so 409 means "admitted" and 403 means "refused by the check".
	const path = "/1.0/config/chat.http.host"
	body := func() io.Reader { return strings.NewReader(`{"value":"x"}`) }

	expectStatus(t, h.do(http.MethodPut, path, body(), withCookie(session), withHeader("Origin", "https://evil.example")),
		http.StatusForbidden)
	expectStatus(t, h.do(http.MethodPut, path, body(), withCookie(session)), http.StatusForbidden)
	expectStatus(t, h.do(http.MethodPut, path, body(), withCookie(session), withHeader("Origin", testRemoteURL)),
		http.StatusConflict)
	expectStatus(t, h.do(http.MethodPut, path, body(), bearer(tok)), http.StatusConflict)

	upgrade := func(origin string) *testResponse {
		mutators := []func(*http.Request){
			withCookie(session),
			withHeader("Connection", "Upgrade"), withHeader("Upgrade", "websocket"),
			withHeader("Sec-WebSocket-Version", "13"), withHeader("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ=="),
		}
		if origin != "" {
			mutators = append(mutators, withHeader("Origin", origin))
		}
		return h.do(http.MethodGet, "/1.0/events", nil, mutators...)
	}
	expectStatus(t, upgrade("https://evil.example"), http.StatusForbidden)
	expectStatus(t, upgrade(""), http.StatusForbidden)
	expectStatus(t, upgrade(testRemoteURL), http.StatusSwitchingProtocols)
}

// --- 3.9 audit log ------------------------------------------------------------

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestRemoteAuditLog(t *testing.T) {
	idp := newTestIDP(t, false)
	idp.setUser("alice", "Alice", "rag-admins")
	h := startRemote(t, idp, testRemoteConfig(idp))

	var buf syncBuffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	tok := idp.accessToken("alice", testClientID, time.Hour)
	h.do(http.MethodGet, "/1.0", nil, bearer(tok))
	h.do(http.MethodPut, "/1.0/config/chat.http.host", strings.NewReader(`{"value":"secret-value"}`), bearer(tok))

	out := buf.String()
	if !strings.Contains(out, `route="PUT /1.0/config/{key}"`) || !strings.Contains(out, `sub="alice"`) ||
		!strings.Contains(out, `name="Alice"`) || !strings.Contains(out, "status=409") {
		t.Fatalf("audit log missing the mutating request:\n%s", out)
	}
	if strings.Contains(out, `route="GET /1.0"`) {
		t.Fatal("audit log contains a read-only request")
	}
	if strings.Contains(out, "secret-value") || strings.Contains(out, tok) {
		t.Fatal("audit log leaked a body or token")
	}
}

// --- session key ---------------------------------------------------------------

func TestSessionKeyPersistsAndEnvOverrides(t *testing.T) {
	t.Setenv("SNAP_COMMON", t.TempDir())
	t.Setenv(envSessionKey, "")
	k1, err := loadSessionKey()
	if err != nil {
		t.Fatal(err)
	}
	k2, err := loadSessionKey()
	if err != nil || !bytes.Equal(k1, k2) {
		t.Fatalf("session key not persisted: %v", err)
	}
	path := filepath.Join(os.Getenv("SNAP_COMMON"), sessionKeyRelPath)
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("session key file mode: %v %v", fi.Mode(), err)
	}

	t.Setenv(envSessionKey, "c2hvcnQ=")
	if _, err := loadSessionKey(); err == nil {
		t.Fatal("a short RAG_SESSION_KEY was accepted")
	}
	t.Setenv(envSessionKey, "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=")
	k3, err := loadSessionKey()
	if err != nil || string(k3) != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("RAG_SESSION_KEY = %q, %v", k3, err)
	}
}

func TestOversizeCookieRefused(t *testing.T) {
	a, err := newOIDCAuth(RemoteConfig{}, make([]byte, sessionKeyBytes), nil)
	if err != nil {
		t.Fatal(err)
	}
	groups := make([]string, 300)
	for i := range groups {
		groups[i] = "some-rather-long-group-name"
	}
	rec := httptest.NewRecorder()
	p := Principal{Kind: PrincipalOIDC, Issuer: "iss", Subject: "sub", Groups: groups}
	if err := a.issueSession(rec, p, "rt", a.now(), a.now().Add(time.Hour)); err == nil ||
		!strings.Contains(err.Error(), confOIDCGroupsFilter) {
		t.Fatalf("oversize cookie error = %v", err)
	}
	if rec.Header().Get("Set-Cookie") != "" {
		t.Fatal("an oversize cookie was set")
	}
}
