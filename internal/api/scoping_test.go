package api

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jpnorenam/rag-snap/internal/chatstore"
)

// Test principals injected through the seam (withPrincipal), standing in for
// non-admin remote callers that add-openfga-authorization will admit.
var (
	alice      = Principal{Kind: PrincipalOIDC, Issuer: "https://idp", Subject: "alice-sub", Name: "Alice", Method: authMethodOIDC}
	bob        = Principal{Kind: PrincipalOIDC, Issuer: "https://idp", Subject: "bob-sub", Name: "Bob", Method: authMethodOIDC}
	remoteRoot = Principal{Kind: PrincipalOIDC, Issuer: "https://idp", Subject: "root-sub", Name: "Root", Admin: true, Method: authMethodOIDC}
	local      = localPrincipal(authMethodPeercred)
)

// as returns a request carrying p, as requireAuth would have stored it.
func as(p Principal, method, target string, body []byte) *http.Request {
	r := httptest.NewRequest(method, target, bytes.NewReader(body))
	return r.WithContext(withPrincipal(r.Context(), p))
}

func TestPrincipalKey(t *testing.T) {
	if principalKey(local) != localOwnerKey {
		t.Fatal("local key")
	}
	a := principalKey(alice)
	if len(a) != 64 || a == principalKey(bob) {
		t.Fatalf("alice key = %q", a)
	}
	// Same (iss, sub), different email/name: same principal.
	renamed := alice
	renamed.Name = "Alice Renamed"
	if principalKey(renamed) != a {
		t.Fatal("key depends on the display name")
	}
	// The separator keeps ("ab","c") and ("a","bc") apart.
	x := Principal{Kind: PrincipalOIDC, Issuer: "ab", Subject: "c"}
	y := Principal{Kind: PrincipalOIDC, Issuer: "a", Subject: "bc"}
	if principalKey(x) == principalKey(y) {
		t.Fatal("issuer/subject boundary collision")
	}
}

func TestOperationOwnershipVisibility(t *testing.T) {
	reg := newOperations(context.Background(), newEventsHub())
	aliceOp, _ := reg.create(alice, operationClassTask, "alice", nil, true)
	bobOp, _ := reg.create(bob, operationClassTask, "bob", nil, true)
	localOp, _ := reg.create(local, operationClassTask, "local", nil, true)

	if got := reg.list(alice); len(got) != 1 || got[0].ID != aliceOp.id {
		t.Fatalf("alice sees %v", got)
	}
	for _, admin := range []Principal{local, remoteRoot} {
		if got := reg.list(admin); len(got) != 3 {
			t.Fatalf("%s sees %d operations, want 3", admin.Name, len(got))
		}
	}
	if reg.getFor(bob, aliceOp.id) != nil || reg.getFor(bob, localOp.id) != nil {
		t.Fatal("bob can see others' operations")
	}
	if reg.getFor(bob, bobOp.id) == nil || reg.getFor(remoteRoot, aliceOp.id) == nil {
		t.Fatal("owner or admin cannot see an operation")
	}

	// The operation shows the owner's kind and name, never the subject or key.
	raw, _ := json.Marshal(aliceOp.view())
	if !strings.Contains(string(raw), `"owner":{"kind":"oidc","name":"Alice"}`) {
		t.Fatalf("owner field: %s", raw)
	}
	if strings.Contains(string(raw), "alice-sub") || strings.Contains(string(raw), principalKey(alice)) {
		t.Fatalf("operation leaks the subject: %s", raw)
	}
}

func TestOperationHandlersScoped(t *testing.T) {
	_, srv := startTestServer(t, testBackends())
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	op, err := srv.ops.runTask(alice, "alice work", nil, true, func(ctx context.Context, _ *Operation) error {
		select {
		case <-block:
		case <-ctx.Done():
		}
		return ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	path := "/1.0/operations/" + op.id

	call := func(h http.HandlerFunc, p Principal, method, target string) int {
		r := as(p, method, target, nil)
		r.SetPathValue("id", op.id)
		w := httptest.NewRecorder()
		h(w, r)
		return w.Code
	}
	for name, h := range map[string]struct {
		fn     http.HandlerFunc
		method string
		target string
	}{
		"get":       {srv.handleOperationGet, http.MethodGet, path},
		"wait":      {srv.handleOperationWait, http.MethodGet, path + "/wait?timeout=1"},
		"websocket": {srv.handleChatConnect, http.MethodGet, path + "/websocket"},
		"cancel":    {srv.handleOperationDelete, http.MethodDelete, path},
	} {
		if code := call(h.fn, bob, h.method, h.target); code != http.StatusNotFound {
			t.Fatalf("%s by another user: %d, want 404", name, code)
		}
	}
	if code := call(srv.handleOperationGet, alice, http.MethodGet, path); code != http.StatusOK {
		t.Fatalf("owner get: %d", code)
	}
	// An administrator can cancel someone else's operation.
	if code := call(srv.handleOperationDelete, remoteRoot, http.MethodDelete, path); code != http.StatusOK {
		t.Fatalf("admin cancel: %d", code)
	}

	w := httptest.NewRecorder()
	srv.handleOperationsList(w, as(bob, http.MethodGet, "/1.0/operations", nil))
	var env struct {
		Metadata []operationView `json:"metadata"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	if len(env.Metadata) != 0 {
		t.Fatalf("bob lists %d operations", len(env.Metadata))
	}
}

func TestEventsFilteredPerSubscriber(t *testing.T) {
	hub := newEventsHub()
	reg := newOperations(context.Background(), hub)
	bobSub, unsubBob := hub.subscribe(bob, nil)
	defer unsubBob()
	adminSub, unsubAdmin := hub.subscribe(remoteRoot, nil)
	defer unsubAdmin()

	aliceOp, _ := reg.create(alice, operationClassTask, "alice", nil, false)
	bobOp, _ := reg.create(bob, operationClassTask, "bob", nil, false)
	hub.log("info", "daemon log line")

	drain := func(sub *subscriber) []event {
		var out []event
		for {
			select {
			case e := <-sub.ch:
				out = append(out, e)
			case <-time.After(50 * time.Millisecond):
				return out
			}
		}
	}
	got := drain(bobSub)
	if len(got) != 1 || got[0].Type != eventTypeOperation || got[0].Metadata.(operationView).ID != bobOp.id {
		t.Fatalf("bob received %+v", got)
	}
	got = drain(adminSub)
	if len(got) != 3 {
		t.Fatalf("admin received %d events, want 3 (two operations and a log)", len(got))
	}
	_ = aliceOp
}

func TestChatsIsolatedPerPrincipal(t *testing.T) {
	_, srv := startTestServer(t, testBackends())
	turns := []chatstore.Turn{{Role: "user", Content: "hello"}}

	localChat, err := srv.chatStore(local).Save(chatstore.Chat{Title: "local", Turns: turns})
	if err != nil {
		t.Fatal(err)
	}
	aliceChat, err := srv.chatStore(alice).Save(chatstore.Chat{Title: "alice", Turns: turns})
	if err != nil {
		t.Fatal(err)
	}
	if srv.chatStore(local) != srv.chats {
		t.Fatal("local principals do not use the existing store")
	}
	first, second := srv.chatStore(alice), srv.chatStore(alice)
	if first != second {
		t.Fatal("per-principal store is not cached")
	}

	list := func(p Principal) []chatstore.Summary {
		w := httptest.NewRecorder()
		srv.handleChatsList(w, as(p, http.MethodGet, "/1.0/chats", nil))
		var env struct {
			Metadata []chatstore.Summary `json:"metadata"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &env)
		return env.Metadata
	}
	if got := list(alice); len(got) != 1 || got[0].ID != aliceChat.ID {
		t.Fatalf("alice lists %+v", got)
	}
	if got := list(bob); len(got) != 0 {
		t.Fatalf("bob lists %+v", got)
	}
	if got := list(local); len(got) != 1 || got[0].ID != localChat.ID {
		t.Fatalf("local lists %+v", got)
	}
	// Administrators cannot read other principals' chats either.
	if got := list(remoteRoot); len(got) != 0 {
		t.Fatalf("remote admin lists %+v", got)
	}

	for _, h := range []http.HandlerFunc{srv.handleChatGet, srv.handleChatDelete} {
		r := as(bob, http.MethodGet, "/1.0/chats/"+aliceChat.ID, nil)
		r.SetPathValue("id", aliceChat.ID)
		w := httptest.NewRecorder()
		h(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("bob reaching alice's chat: %d", w.Code)
		}
	}
	want := filepath.Join(os.Getenv("SNAP_COMMON"), usersRelDir, principalKey(alice), "chats", aliceChat.ID+".json")
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("alice's chat is not under her own store: %v", err)
	}
}

func TestAdminRuleRejectsNonAdmins(t *testing.T) {
	h := (&Server{}).authorize(adminRule(), func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	for p, want := range map[*Principal]int{&alice: http.StatusForbidden, &remoteRoot: http.StatusTeapot, &local: http.StatusTeapot} {
		w := httptest.NewRecorder()
		h(w, as(*p, http.MethodGet, "/1.0/config", nil))
		if w.Code != want {
			t.Fatalf("%s: %d, want %d", p.Name, w.Code, want)
		}
	}
}

func TestRemoteAdminNeverGetsLocalhostToken(t *testing.T) {
	idp := newTestIDP(t, false)
	idp.setUser("root", "Root", "rag-admins")
	h := startRemote(t, idp, testRemoteConfig(idp), func(o *Options) {
		o.Loopback = LoopbackConfig{Enabled: true, Address: "127.0.0.1:0"}
	})
	resp := h.do(http.MethodGet, "/1.0", nil, bearer(idp.accessToken("root", testClientID, time.Hour)))
	expectStatus(t, resp, http.StatusOK)
	loopback := decodeEnvelope(t, resp)["metadata"].(map[string]any)["config"].(map[string]any)["loopback"].(map[string]any)
	if _, ok := loopback["token"]; ok || loopback["token_path"] != nil {
		t.Fatalf("remote admin received the localhost token: %v", loopback)
	}

	// A local caller still gets it.
	r, err := dialSocket(h.sock).Get("http://ragd/1.0")
	if err != nil {
		t.Fatal(err)
	}
	loopback = decodeEnvelope(t, readResponse(t, r))["metadata"].(map[string]any)["config"].(map[string]any)["loopback"].(map[string]any)
	if loopback["token"] != h.srv.token {
		t.Fatal("local caller lost the localhost token")
	}
}

func TestRemoteDaemonPathsRefused(t *testing.T) {
	idp := newTestIDP(t, false)
	idp.setUser("root", "Root", "rag-admins")
	h := startRemote(t, idp, testRemoteConfig(idp))
	tok := idp.accessToken("root", testClientID, time.Hour)

	resp := h.do(http.MethodPost, "/1.0/knowledge/import", strings.NewReader(`{"input_dir":"/etc"}`),
		bearer(tok), withHeader("Content-Type", "application/json"))
	expectStatus(t, resp, http.StatusForbidden)
	if msg := decodeEnvelope(t, resp)["error"].(string); !strings.Contains(msg, "upload") {
		t.Fatalf("message = %q", msg)
	}
	expectStatus(t, h.do(http.MethodPost, "/1.0/knowledge/kb/export", strings.NewReader(`{"output_dir":"/tmp/x"}`),
		bearer(tok)), http.StatusForbidden)

	// The upload form is not refused (it fails later, on the unreachable backend).
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "kb.tar.gz")
	_, _ = fw.Write([]byte("not really an archive"))
	_ = mw.Close()
	resp = h.do(http.MethodPost, "/1.0/knowledge/import", &body, bearer(tok), withHeader("Content-Type", mw.FormDataContentType()))
	if resp.StatusCode == http.StatusForbidden {
		t.Fatal("upload import refused for a remote admin")
	}
}

func TestServerInfoLocalIdentity(t *testing.T) {
	sock, _ := startTestServer(t, testBackends())
	r, err := dialSocket(sock).Get("http://ragd/1.0")
	if err != nil {
		t.Fatal(err)
	}
	meta := decodeEnvelope(t, readResponse(t, r))["metadata"].(map[string]any)
	id := meta["identity"].(map[string]any)
	if id["method"] != "peercred" || id["kind"] != "local" || id["admin"] != true || meta["auth"] != "trusted" {
		t.Fatalf("local identity = %v (auth %v)", id, meta["auth"])
	}
	if _, ok := id["subject"]; ok {
		t.Fatal("local identity has a subject")
	}
}
