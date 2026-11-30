package apiclient

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"
)

// TestSearchHitIsMatched decodes the three shapes a daemon can send: matched
// true, matched false, and no matched field (a daemon that predates it).
func TestSearchHitIsMatched(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"matched true", `{"score": 3.1, "matched": true}`, true},
		{"matched false", `{"score": -2.4, "matched": false}`, false},
		{"field absent", `{"score": -2.4}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var h SearchHit
			if err := json.Unmarshal([]byte(tc.body), &h); err != nil {
				t.Fatalf("decoding: %v", err)
			}
			if got := h.IsMatched(); got != tc.want {
				t.Errorf("IsMatched() = %v, want %v", got, tc.want)
			}
		})
	}
}

// Repository source IDs contain slashes; each source call must reach the
// daemon's {id} route with the whole ID.
func TestSourceCallsEscapeSlashedIDs(t *testing.T) {
	const id = "octocat/Spoon-Knife/README.md"
	var got []string
	mux := http.NewServeMux()
	record := func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.PathValue("name")+" "+r.PathValue("id"))
		_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"status":"Success","metadata":{}}`))
	}
	mux.HandleFunc("GET /1.0/knowledge/{name}/sources/{id}", record)
	mux.HandleFunc("DELETE /1.0/knowledge/{name}/sources/{id}", record)
	mux.HandleFunc("POST /1.0/knowledge/{name}/sources/{id}/verify", record)
	sock := filepath.Join(t.TempDir(), "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(mux)
	srv.Listener = ln
	srv.Start()
	defer srv.Close()

	c := New(sock)
	ctx := context.Background()
	if _, err := c.GetSource(ctx, "docs", id); err != nil {
		t.Errorf("GetSource: %v", err)
	}
	if err := c.DeleteSource(ctx, "docs", id); err != nil {
		t.Errorf("DeleteSource: %v", err)
	}
	if _, err := c.VerifySource(ctx, "docs", id); err != nil {
		t.Errorf("VerifySource: %v", err)
	}
	want := []string{"GET docs " + id, "DELETE docs " + id, "POST docs " + id}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("routed %q, want %q", got, want)
	}
}
