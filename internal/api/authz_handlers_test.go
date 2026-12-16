package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	fgaclient "github.com/openfga/go-sdk/client"
	"github.com/openfga/go-sdk/credentials"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/internal/authz"
)

// fakeIndexOpenSearch is a stateful OpenSearch fake serving what knowledge-base
// listing, inspection, creation, deletion and search need.
type fakeIndexOpenSearch struct {
	mu      sync.Mutex
	indexes map[string]bool
}

func newFakeIndexOpenSearch(t *testing.T, bases ...string) (fake *fakeIndexOpenSearch, baseURL string) {
	t.Helper()
	t.Setenv("OPENSEARCH_USERNAME", "admin")
	t.Setenv("OPENSEARCH_PASSWORD", "admin")
	f := &fakeIndexOpenSearch{indexes: map[string]bool{}}
	for _, b := range bases {
		f.indexes[knowledge.FullIndexName(b)] = true
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_cluster/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "green"})
	})
	mux.HandleFunc("GET /_cat/indices/{pattern}", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		out := make([]map[string]any, 0, len(f.indexes))
		for name := range f.indexes {
			out = append(out, map[string]any{"index": name, "health": "green", "status": "open", "docs.count": "0", "store.size": "0b"})
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("/{index}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		idx := r.PathValue("index")
		switch r.Method {
		case http.MethodHead:
			if f.indexes[idx] {
				w.WriteHeader(http.StatusOK)
			} else {
				w.WriteHeader(http.StatusNotFound)
			}
		case http.MethodPut:
			f.indexes[idx] = true
			writeJSON(w, http.StatusOK, map[string]any{"acknowledged": true, "index": idx})
		case http.MethodDelete:
			delete(f.indexes, idx)
			writeJSON(w, http.StatusOK, map[string]any{"acknowledged": true})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	mux.HandleFunc("GET /{index}/_count", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"count": 0})
	})
	mux.HandleFunc("GET /{index}/_mapping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{r.PathValue("index"): map[string]any{"mappings": map[string]any{}}})
	})
	mux.HandleFunc("POST /{index}/_delete_by_query", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"deleted": 0})
	})
	mux.HandleFunc("/{index}/_search", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"hits":         map[string]any{"total": map[string]any{"value": 0}, "hits": []any{}},
			"aggregations": map[string]any{"by_index": map[string]any{"buckets": []any{}}},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func (f *fakeIndexOpenSearch) has(base string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.indexes[knowledge.FullIndexName(base)]
}

// fgaProxy fronts the real OpenFGA test server so a test can make it fail:
// down answers everything with 503, failWrites only tuple writes.
type fgaProxy struct {
	down       atomic.Bool
	failWrites atomic.Bool
}

// startFGA creates a store on the OpenFGA server at OPENFGA_TEST_URL (or skips)
// and returns a config pointing at a proxy in front of it, plus the proxy and
// a direct client for seeding and inspecting tuples.
func startFGA(t *testing.T) (authz.Config, *fgaProxy) {
	t.Helper()
	target := os.Getenv("OPENFGA_TEST_URL")
	if target == "" {
		t.Skip("OPENFGA_TEST_URL not set; skipping tests against a real OpenFGA server")
	}
	token := os.Getenv("OPENFGA_TEST_TOKEN")
	if token == "" {
		token = "testkey"
	}
	c, err := fgaclient.NewSdkClient(&fgaclient.ClientConfiguration{ApiUrl: target, Credentials: &credentials.Credentials{
		Method: credentials.CredentialsMethodApiToken, Config: &credentials.Config{ApiToken: token},
	}})
	if err != nil {
		t.Fatal(err)
	}
	store, err := c.CreateStore(context.Background()).Body(fgaclient.ClientCreateStoreRequest{Name: t.Name()}).Execute()
	if err != nil {
		t.Fatalf("creating store: %v", err)
	}
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	p := &fgaProxy{}
	rp := httputil.NewSingleHostReverseProxy(u)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p.down.Load() || (p.failWrites.Load() && strings.HasSuffix(r.URL.Path, "/write")) {
			http.Error(w, `{"code":"unavailable","message":"injected failure"}`, http.StatusServiceUnavailable)
			return
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return authz.Config{APIURL: srv.URL, StoreID: store.Id, Token: token}, p
}

// authzHarness is a remote listener with OIDC and OpenFGA, and helpers to act
// as each test user.
type authzHarness struct {
	*remoteHarness
	os     *fakeIndexOpenSearch
	fga    *fgaProxy
	tokens map[string]string
}

func startAuthz(t *testing.T, bases ...string) *authzHarness {
	t.Helper()
	fgaCfg, proxy := startFGA(t)
	fake, osURL := newFakeIndexOpenSearch(t, bases...)
	idp := newTestIDP(t, false)
	users := map[string][]string{
		"root":  {"rag-admins"},
		"alice": {"rag-users"},
		"bob":   {"rag-users"},
		"carol": {"rag-users"},
		"dave":  {"rag-users", "creators"},
		"erin":  {"rag-users", "rag-docs"},
	}
	cfg := testRemoteConfig(idp)
	cfg.Authz = fgaCfg
	inference := stubInference(t)
	h := &authzHarness{
		remoteHarness: startRemote(t, idp, cfg, func(o *Options) {
			o.BackendURLs = map[string]string{backendOpenSearch: osURL, backendOpenAI: inference, backendTika: "http://127.0.0.1:1"}
		}),
		os: fake, fga: proxy, tokens: map[string]string{},
	}
	if h.base == "" {
		h.srv.remoteSt.mu.Lock()
		defer h.srv.remoteSt.mu.Unlock()
		t.Fatalf("remote listener did not start: %s", h.srv.remoteSt.err)
	}
	for sub, groups := range users {
		idp.setUser(sub, strings.ToUpper(sub[:1])+sub[1:], groups...)
		h.tokens[sub] = idp.accessToken(sub, testClientID, time.Hour)
	}
	return h
}

// as sends a JSON request as user.
func (h *authzHarness) as(user, method, path string, body any) *testResponse {
	h.t.Helper()
	var rd *bytes.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			h.t.Fatal(err)
		}
		rd = bytes.NewReader(buf)
	} else {
		rd = bytes.NewReader(nil)
	}
	return h.do(method, path, rd, bearer(h.tokens[user]), withHeader("Content-Type", "application/json"))
}

// expect sends the request and fails unless it answers want.
func (h *authzHarness) expect(want int, user, method, path string, body any) map[string]any {
	h.t.Helper()
	resp := h.as(user, method, path, body)
	if resp.StatusCode != want {
		h.t.Fatalf("%s %s %s: status %d, want %d: %s", user, method, path, resp.StatusCode, want, resp.Body)
	}
	return decodeEnvelope(h.t, resp)
}

func errorOf(env map[string]any) string {
	s, _ := env["error"].(string)
	return s
}

// listNames returns the knowledge-base names user sees.
func (h *authzHarness) listNames(user string) []string {
	h.t.Helper()
	env := h.expect(http.StatusOK, user, http.MethodGet, "/1.0/knowledge", nil)
	bases := env["metadata"].([]any)
	names := make([]string, 0, len(bases))
	for _, b := range bases {
		names = append(names, b.(map[string]any)["name"].(string))
	}
	slices.Sort(names)
	return names
}

func TestAuthzIncompleteConfigFailsClosed(t *testing.T) {
	idp := newTestIDP(t, false)
	cfg := testRemoteConfig(idp)
	cfg.Authz = authz.Config{APIURL: "http://127.0.0.1:1", StoreID: "01H0000000000000000000000"}
	h := startRemote(t, idp, cfg)
	if h.base != "" {
		t.Fatal("remote listener bound with an incomplete OpenFGA configuration")
	}
	st := h.srv.remoteStatus()
	if st.Running || !strings.Contains(st.Error, authz.EnvAPIToken) {
		t.Fatalf("status = %+v, want not running naming %s", st, authz.EnvAPIToken)
	}
}

func TestAuthzUnreachableAtStartupFailsClosed(t *testing.T) {
	idp := newTestIDP(t, false)
	cfg := testRemoteConfig(idp)
	cfg.Authz = authz.Config{APIURL: "http://127.0.0.1:1", StoreID: "01H0000000000000000000000", Token: "x"}
	h := startRemote(t, idp, cfg)
	if h.base != "" {
		t.Fatal("remote listener bound although the model could not be synced")
	}
	if st := h.srv.remoteStatus(); !strings.Contains(st.Error, "authorization") {
		t.Fatalf("status error %q does not mention authorization", st.Error)
	}
}

func TestAuthzOffRejectsTeams(t *testing.T) {
	_, osURL := newFakeIndexOpenSearch(t)
	sock, _ := startTestServer(t, map[string]string{backendOpenSearch: osURL})
	c := dialSocket(sock)
	resp, err := c.Post("http://unix/1.0/knowledge", "application/json", strings.NewReader(`{"name":"x","team":"docs"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("create with team and no authorization: %d", resp.StatusCode)
	}
	resp2, err := c.Get("http://unix/1.0/teams")
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusBadRequest {
		t.Fatalf("GET /1.0/teams without authorization: %d", resp2.StatusCode)
	}
}

// TestAuthzTeamsAndKnowledge walks the rest-api-teams and
// rest-api-authorization scenarios against a real OpenFGA server.
func TestAuthzTeamsAndKnowledge(t *testing.T) {
	h := startAuthz(t, "finance")

	// Remote admission is now authorization-based: a non-admin is admitted and
	// sees nothing yet.
	if got := h.listNames("bob"); len(got) != 0 {
		t.Fatalf("bob sees %v before any grant", got)
	}
	// Administrators see unassigned bases, with team null.
	env := h.expect(http.StatusOK, "root", http.MethodGet, "/1.0/knowledge", nil)
	fin := env["metadata"].([]any)[0].(map[string]any)
	if v, ok := fin["team"]; !ok || v != nil {
		t.Fatalf("admin listing of an unassigned base: team = %v (present %v)", v, ok)
	}

	// Teams: creation needs team_creator; the creator becomes maintainer.
	h.expect(http.StatusForbidden, "carol", http.MethodPost, "/1.0/teams", map[string]any{"name": "nope"})
	h.expect(http.StatusOK, "root", http.MethodPost, "/1.0/teams", map[string]any{"name": "docs", "maintainers": []string{"user:alice"}})
	h.expect(http.StatusConflict, "root", http.MethodPost, "/1.0/teams", map[string]any{"name": "docs", "maintainers": []string{"user:alice"}})
	h.expect(http.StatusBadRequest, "root", http.MethodPost, "/1.0/teams", map[string]any{"name": "Bad_Name", "maintainers": []string{"user:alice"}})
	h.expect(http.StatusOK, "root", http.MethodPost, "/1.0/grants", map[string]any{"relation": "team_creator", "subject": "group:creators"})
	h.expect(http.StatusOK, "dave", http.MethodPost, "/1.0/teams", map[string]any{"name": "bids"})
	bids := h.expect(http.StatusOK, "dave", http.MethodGet, "/1.0/teams/bids", nil)["metadata"].(map[string]any)
	if !bids["access"].(map[string]any)["maintain"].(bool) {
		t.Fatalf("creator is not the maintainer: %v", bids)
	}
	// A team the caller is not a member of is hidden.
	h.expect(http.StatusNotFound, "bob", http.MethodGet, "/1.0/teams/docs", nil)

	// Knowledge bases: a non-admin must name a team it maintains.
	h.expect(http.StatusBadRequest, "alice", http.MethodPost, "/1.0/knowledge", map[string]any{"name": "ubuntu-docs"})
	h.expect(http.StatusNotFound, "bob", http.MethodPost, "/1.0/knowledge", map[string]any{"name": "ubuntu-docs", "team": "docs"})
	h.expect(http.StatusOK, "alice", http.MethodPost, "/1.0/knowledge", map[string]any{"name": "ubuntu-docs", "team": "docs"})
	h.expect(http.StatusConflict, "alice", http.MethodPost, "/1.0/knowledge", map[string]any{"name": "ubuntu-docs", "team": "docs"})
	if got := h.listNames("alice"); !slices.Equal(got, []string{"ubuntu-docs"}) {
		t.Fatalf("alice sees %v", got)
	}

	// Hidden versus denied.
	h.expect(http.StatusNotFound, "bob", http.MethodGet, "/1.0/knowledge/ubuntu-docs", nil)
	h.expect(http.StatusNotFound, "bob", http.MethodGet, "/1.0/knowledge/finance", nil)
	h.expect(http.StatusOK, "alice", http.MethodPost, "/1.0/knowledge/ubuntu-docs/grants", map[string]any{"relation": "viewer", "subject": "user:bob"})
	h.expect(http.StatusOK, "alice", http.MethodPost, "/1.0/knowledge/ubuntu-docs/grants", map[string]any{"relation": "viewer", "subject": "user:bob"})
	grants := h.expect(http.StatusOK, "bob", http.MethodGet, "/1.0/knowledge/ubuntu-docs/grants", nil)["metadata"].(map[string]any)
	if n := len(grants["direct"].([]any)); n != 1 {
		t.Fatalf("idempotent grant left %d direct grants", n)
	}
	if n := len(grants["inherited"].([]any)); n != 3 {
		t.Fatalf("inherited grants: %v", grants["inherited"])
	}
	detail := h.expect(http.StatusOK, "bob", http.MethodGet, "/1.0/knowledge/ubuntu-docs", nil)["metadata"].(map[string]any)
	if acc := detail["access"].(map[string]any); acc["view"] != true || acc["edit"] != false {
		t.Fatalf("viewer access flags: %v", acc)
	}
	env = h.expect(http.StatusForbidden, "bob", http.MethodPatch, "/1.0/knowledge/ubuntu-docs", map[string]any{"default_label": "x"})
	if !strings.Contains(errorOf(env), "editor") {
		t.Fatalf("403 does not name the editor relation: %v", env)
	}
	h.expect(http.StatusBadRequest, "alice", http.MethodPost, "/1.0/knowledge/ubuntu-docs/grants", map[string]any{"relation": "editor", "subject": "*"})
	h.expect(http.StatusNotFound, "alice", http.MethodDelete, "/1.0/knowledge/ubuntu-docs/grants", map[string]any{"relation": "editor", "subject": "user:nobody"})

	// A per-KB editor, and a group curator, can edit.
	h.expect(http.StatusOK, "alice", http.MethodPost, "/1.0/knowledge/ubuntu-docs/grants", map[string]any{"relation": "editor", "subject": "user:carol"})
	h.expect(http.StatusOK, "alice", http.MethodPost, "/1.0/teams/docs/grants", map[string]any{"relation": "curator", "subject": "group:rag-docs"})
	for _, u := range []string{"carol", "erin"} {
		d := h.expect(http.StatusOK, u, http.MethodGet, "/1.0/knowledge/ubuntu-docs", nil)["metadata"].(map[string]any)
		if d["access"].(map[string]any)["edit"] != true {
			t.Fatalf("%s should be able to edit: %v", u, d["access"])
		}
	}

	// Wildcard viewer.
	h.expect(http.StatusOK, "alice", http.MethodPost, "/1.0/knowledge", map[string]any{"name": "public-faq", "team": "docs"})
	h.expect(http.StatusOK, "alice", http.MethodPost, "/1.0/knowledge/public-faq/grants", map[string]any{"relation": "viewer", "subject": "*"})
	if got := h.listNames("dave"); !slices.Equal(got, []string{"public-faq"}) {
		t.Fatalf("dave sees %v, want only public-faq", got)
	}

	// Multi-resource requests are refused whole, naming the hidden base.
	env = h.expect(http.StatusNotFound, "bob", http.MethodPost, "/1.0/search", map[string]any{"query": "q", "bases": []string{"ubuntu-docs", "finance"}})
	if !strings.Contains(errorOf(env), "finance") {
		t.Fatalf("search refusal does not name finance: %v", env)
	}
	h.expect(http.StatusNotFound, "bob", http.MethodPost, "/1.0/chat", map[string]any{"bases": []string{"finance"}})
	batch := map[string]any{"knowledge_bases": []string{"ubuntu-docs"}, "questions": []map[string]any{{"question": "q?"}}}
	h.expect(http.StatusForbidden, "bob", http.MethodPost, "/1.0/answer/batch", batch)
	h.expect(http.StatusOK, "root", http.MethodPost, "/1.0/grants", map[string]any{"relation": "rfp_answerer", "subject": "user:bob"})
	batch["knowledge_bases"] = []string{"ubuntu-docs", "finance"}
	env = h.expect(http.StatusNotFound, "bob", http.MethodPost, "/1.0/answer/batch", batch)
	if !strings.Contains(errorOf(env), "finance") {
		t.Fatalf("batch refusal does not name finance: %v", env)
	}
	if ops := h.expect(http.StatusOK, "bob", http.MethodGet, "/1.0/operations", nil)["metadata"]; ops != nil && len(ops.([]any)) > 0 {
		t.Fatalf("a refused batch created operations: %v", ops)
	}

	// Capabilities.
	id := h.expect(http.StatusOK, "bob", http.MethodGet, "/1.0", nil)["metadata"].(map[string]any)["identity"].(map[string]any)
	caps := id["capabilities"].(map[string]any)
	if caps["rfp_answerer"] != true || caps["prompt_editor"] != false || caps["admin"] != false {
		t.Fatalf("bob's capabilities: %v", caps)
	}
	if caps := h.expect(http.StatusOK, "root", http.MethodGet, "/1.0", nil)["metadata"].(map[string]any)["identity"].(map[string]any)["capabilities"].(map[string]any); caps["prompt_editor"] != true {
		t.Fatalf("admin capabilities: %v", caps)
	}

	// Admin-only surfaces.
	h.expect(http.StatusForbidden, "alice", http.MethodPost, "/1.0/knowledge-engine", map[string]any{})
	h.expect(http.StatusForbidden, "alice", http.MethodPost, "/1.0/grants", map[string]any{"relation": "rfp_answerer", "subject": "user:alice"})
	h.expect(http.StatusForbidden, "alice", http.MethodPut, "/1.0/knowledge/finance/team", map[string]any{"team": "docs"})
	h.expect(http.StatusForbidden, "alice", http.MethodPut, "/1.0/prompts/chat_system_prompt", map[string]any{"value": "x"})

	// Adopting an unassigned base.
	h.expect(http.StatusOK, "root", http.MethodPut, "/1.0/knowledge/finance/team", map[string]any{"team": "docs"})
	if got := h.listNames("alice"); !slices.Equal(got, []string{"finance", "public-faq", "ubuntu-docs"}) {
		t.Fatalf("after adoption alice sees %v", got)
	}

	// Team protections.
	h.expect(http.StatusConflict, "alice", http.MethodDelete, "/1.0/teams/docs", nil)
	h.expect(http.StatusConflict, "alice", http.MethodDelete, "/1.0/teams/docs/grants", map[string]any{"relation": "maintainer", "subject": "user:alice"})
	h.expect(http.StatusForbidden, "erin", http.MethodPost, "/1.0/teams/docs/grants", map[string]any{"relation": "member", "subject": "user:bob"})

	// Deleting a base removes its grants; leftovers block reuse until an admin
	// cleans up.
	h.expect(http.StatusOK, "alice", http.MethodDelete, "/1.0/knowledge/public-faq", nil)
	tuples, err := h.srv.authz.Read(context.Background(), authz.Tuple{Object: authz.KnowledgeBase("public-faq")})
	if err != nil || len(tuples) != 0 {
		t.Fatalf("tuples left after delete: %v (%v)", tuples, err)
	}
	if err := h.srv.authz.Write(context.Background(), []authz.Tuple{{User: authz.User("bob"), Relation: authz.RelViewer, Object: authz.KnowledgeBase("public-faq")}}, nil); err != nil {
		t.Fatal(err)
	}
	h.expect(http.StatusConflict, "alice", http.MethodPost, "/1.0/knowledge", map[string]any{"name": "public-faq", "team": "docs"})
	h.expect(http.StatusOK, "root", http.MethodDelete, "/1.0/knowledge/public-faq", nil)
	h.expect(http.StatusOK, "alice", http.MethodPost, "/1.0/knowledge", map[string]any{"name": "public-faq", "team": "docs"})

	// Deleting an empty team removes the grants naming its members.
	h.expect(http.StatusOK, "root", http.MethodPost, "/1.0/grants", map[string]any{"relation": "rfp_answerer", "subject": "team:bids"})
	h.expect(http.StatusOK, "dave", http.MethodDelete, "/1.0/teams/bids", nil)
	left, err := h.srv.authz.Read(context.Background(), authz.Tuple{User: authz.TeamMembers("bids"), Object: authz.Instance})
	if err != nil || len(left) != 0 {
		t.Fatalf("grants naming a deleted team remain: %v (%v)", left, err)
	}
	h.expect(http.StatusNotFound, "root", http.MethodGet, "/1.0/teams/bids", nil)
}

// TestAuthzFailsClosed covers OpenFGA failures after startup.
func TestAuthzFailsClosed(t *testing.T) {
	h := startAuthz(t, "legacy")
	h.expect(http.StatusOK, "root", http.MethodPost, "/1.0/teams", map[string]any{"name": "docs", "maintainers": []string{"user:alice"}})

	// A failed team write rolls the new index back.
	h.fga.failWrites.Store(true)
	h.expect(http.StatusServiceUnavailable, "alice", http.MethodPost, "/1.0/knowledge", map[string]any{"name": "fresh", "team": "docs"})
	if h.os.has("fresh") {
		t.Fatal("the index survived a failed team write")
	}
	h.fga.failWrites.Store(false)

	// An outage: non-admins get 503, never a fallback; admins still list.
	h.fga.down.Store(true)
	h.expect(http.StatusServiceUnavailable, "alice", http.MethodGet, "/1.0/knowledge", nil)
	h.expect(http.StatusServiceUnavailable, "alice", http.MethodPost, "/1.0/search", map[string]any{"query": "q", "bases": []string{"legacy"}})
	h.expect(http.StatusOK, "root", http.MethodGet, "/1.0/knowledge", nil)
	h.expect(http.StatusServiceUnavailable, "root", http.MethodPost, "/1.0/knowledge", map[string]any{"name": "other"})

	// The local socket keeps working for reads (charm actions).
	resp, err := dialSocket(h.sock).Get("http://unix/1.0/knowledge")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("local listing during an outage: %d", resp.StatusCode)
	}
}

// TestAuthzRevocation covers revocation through IdP group removal (applies at
// the next token) and of a direct grant inside a running chat session (applies
// at the next question).
func TestAuthzRevocation(t *testing.T) {
	h := startAuthz(t)
	h.expect(http.StatusOK, "root", http.MethodPost, "/1.0/teams", map[string]any{"name": "docs", "maintainers": []string{"user:alice"}})
	h.expect(http.StatusOK, "alice", http.MethodPost, "/1.0/teams/docs/grants", map[string]any{"relation": "curator", "subject": "group:rag-docs"})
	h.expect(http.StatusOK, "alice", http.MethodPost, "/1.0/knowledge", map[string]any{"name": "ubuntu-docs", "team": "docs"})

	// erin edits through rag-docs; once the IdP drops the group, the next
	// token carries no access.
	if d := h.expect(http.StatusOK, "erin", http.MethodGet, "/1.0/knowledge/ubuntu-docs", nil)["metadata"].(map[string]any); d["access"].(map[string]any)["edit"] != true {
		t.Fatalf("erin cannot edit through her group: %v", d)
	}
	h.idp.setUser("erin", "Erin", "rag-users")
	h.tokens["erin"] = h.idp.accessToken("erin", testClientID, time.Hour)
	h.expect(http.StatusNotFound, "erin", http.MethodGet, "/1.0/knowledge/ubuntu-docs", nil)

	// bob chats with ubuntu-docs, then loses his grant.
	h.expect(http.StatusOK, "alice", http.MethodPost, "/1.0/knowledge/ubuntu-docs/grants", map[string]any{"relation": "viewer", "subject": "user:bob"})
	op := h.expect(http.StatusAccepted, "bob", http.MethodPost, "/1.0/chat", map[string]any{"bases": []string{"ubuntu-docs"}})
	ws := op["metadata"].(map[string]any)["metadata"].(map[string]any)["websocket"].(map[string]any)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, dresp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(h.base, "http")+ws["url"].(string)+"?secret="+ws["secret"].(string),
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + h.tokens["bob"]}}})
	if err != nil {
		t.Fatalf("dial chat websocket: %v", err)
	}
	if dresp != nil && dresp.Body != nil {
		_ = dresp.Body.Close()
	}
	defer conn.Close(websocket.StatusNormalClosure, "")

	h.expect(http.StatusOK, "alice", http.MethodDelete, "/1.0/knowledge/ubuntu-docs/grants", map[string]any{"relation": "viewer", "subject": "user:bob"})
	if err := wsjson.Write(ctx, conn, map[string]any{"type": "prompt", "content": "hi"}); err != nil {
		t.Fatal(err)
	}
	var msg chatServerMessage
	if err := wsjson.Read(ctx, conn, &msg); err != nil {
		t.Fatal(err)
	}
	if msg.Type != "error" || !strings.Contains(msg.Error, "ubuntu-docs") {
		t.Fatalf("question after revocation: %+v, want an error naming ubuntu-docs", msg)
	}

	// Switching to a hidden base is refused, leaving the set unchanged.
	if err := wsjson.Write(ctx, conn, map[string]any{"type": "set-active-kbs", "bases": []string{"secret-kb"}}); err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Read(ctx, conn, &msg); err != nil {
		t.Fatal(err)
	}
	if msg.Type != "active-kbs" || !strings.Contains(msg.Error, "secret-kb") || slices.Contains(msg.Bases, "secret-kb") {
		t.Fatalf("set-active-kbs to a hidden base: %+v", msg)
	}
}
