package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func tokenCall(t *testing.T, client *http.Client, base, method, path, body, bearer string) (status int, respBody string) {
	t.Helper()
	req, err := http.NewRequest(method, base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

// Tokens are added and removed over the unix socket only; listings never
// carry a token.
func TestRepoTokenEndpoints(t *testing.T) {
	base, srv := startTestServerWithLoopback(t, testBackends())
	sock := dialSocket(srv.socket.Path)
	const unix = "http://ragd"

	status, body := tokenCall(t, sock, unix, http.MethodPut, "/1.0/repo-tokens/canonical",
		`{"forge":"github","owner":"canonical","token":"ghp_supersecretWXYZ"}`, "")
	if status != http.StatusOK || strings.Contains(body, "supersecret") || !strings.Contains(body, `"last4":"WXYZ"`) {
		t.Fatalf("put over the socket: %d %s", status, body)
	}

	// The loopback (browser) listener can list but not write.
	for _, m := range []string{http.MethodPut, http.MethodDelete} {
		got, msg := tokenCall(t, http.DefaultClient, base, m, "/1.0/repo-tokens/canonical",
			`{"forge":"github","token":"ghp_other"}`, srv.token)
		if got != http.StatusForbidden {
			t.Errorf("%s over loopback: %d %s", m, got, msg)
		}
	}
	status, body = tokenCall(t, http.DefaultClient, base, http.MethodGet, "/1.0/repo-tokens", "", srv.token)
	if status != http.StatusOK || strings.Contains(body, "supersecret") || strings.Contains(body, `"token"`) {
		t.Fatalf("list over loopback: %d %s", status, body)
	}
	var env struct {
		Metadata []map[string]any `json:"metadata"`
	}
	_ = json.Unmarshal([]byte(body), &env)
	if len(env.Metadata) != 1 || env.Metadata[0]["label"] != "canonical" || env.Metadata[0]["host"] != "github.com" {
		t.Errorf("listing: %s", body)
	}

	for path, want := range map[string]int{
		`/1.0/repo-tokens/Bad Label`:    http.StatusBadRequest,
		`/1.0/repo-tokens/gitea-nohost`: http.StatusBadRequest,
	} {
		if status, body := tokenCall(t, sock, unix, http.MethodPut, strings.ReplaceAll(path, " ", "%20"),
			`{"forge":"gitea","token":"x"}`, ""); status != want {
			t.Errorf("PUT %s: %d %s, want %d", path, status, body, want)
		}
	}
	if status, _ := tokenCall(t, sock, unix, http.MethodDelete, "/1.0/repo-tokens/canonical", "", ""); status != http.StatusOK {
		t.Errorf("delete: %d", status)
	}
	if status, _ := tokenCall(t, sock, unix, http.MethodDelete, "/1.0/repo-tokens/canonical", "", ""); status != http.StatusNotFound {
		t.Errorf("delete again: %d", status)
	}
}

// A forge's default token can be set and cleared from the browser too: it
// only chooses among stored tokens, and never returns one.
func TestRepoTokenDefaultEndpoints(t *testing.T) {
	base, srv := startTestServerWithLoopback(t, testBackends())
	sock := dialSocket(srv.socket.Path)
	if status, body := tokenCall(t, sock, "http://ragd", http.MethodPut, "/1.0/repo-tokens/canonical",
		`{"forge":"github","token":"ghp_supersecretWXYZ"}`, ""); status != http.StatusOK {
		t.Fatalf("put: %d %s", status, body)
	}
	call := func(method, path, body string) (int, string) {
		return tokenCall(t, http.DefaultClient, base, method, path, body, srv.token)
	}
	for _, tc := range []struct {
		path, body string
		want       int
	}{
		{"/1.0/repo-token-defaults/gitea", `{"label":"canonical"}`, http.StatusBadRequest},
		{"/1.0/repo-token-defaults/github", `{"label":"missing"}`, http.StatusNotFound},
		{"/1.0/repo-token-defaults/github", `{}`, http.StatusBadRequest},
	} {
		if status, body := call(http.MethodPut, tc.path, tc.body); status != tc.want {
			t.Errorf("PUT %s %s: %d %s, want %d", tc.path, tc.body, status, body, tc.want)
		}
	}
	if status, body := call(http.MethodPut, "/1.0/repo-token-defaults/github", `{"label":"canonical"}`); status != http.StatusOK ||
		strings.Contains(body, "supersecret") || !strings.Contains(body, `"default":true`) {
		t.Fatalf("set default: %d %s", status, body)
	}
	if _, body := call(http.MethodGet, "/1.0/repo-tokens", ""); !strings.Contains(body, `"default":true`) {
		t.Errorf("listing lacks the default: %s", body)
	}
	if status, body := call(http.MethodDelete, "/1.0/repo-token-defaults/github", ""); status != http.StatusOK {
		t.Fatalf("clear default: %d %s", status, body)
	}
	if _, body := call(http.MethodGet, "/1.0/repo-tokens", ""); strings.Contains(body, `"default":true`) {
		t.Errorf("default still listed: %s", body)
	}
	if status, _ := call(http.MethodDelete, "/1.0/repo-token-defaults/bitbucket", ""); status != http.StatusBadRequest {
		t.Errorf("unknown forge: %d", status)
	}
}
