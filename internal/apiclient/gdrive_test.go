package apiclient

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
)

// fakeDaemon serves the Drive routes over a unix socket with the daemon's
// envelopes, recording each request body.
type fakeDaemon struct {
	mu     sync.Mutex
	bodies map[string]map[string]any
}

func newFakeDaemon(t *testing.T) (*Client, *fakeDaemon) {
	t.Helper()
	fd := &fakeDaemon{bodies: map[string]map[string]any{}}
	mux := http.NewServeMux()
	record := func(r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		fd.mu.Lock()
		fd.bodies[r.Method+" "+r.URL.Path] = m
		fd.mu.Unlock()
	}
	reply := func(w http.ResponseWriter, meta string) {
		_, _ = io.WriteString(w, `{"type":"sync","status":"Success","status_code":200,"metadata":`+meta+`}`)
	}
	mux.HandleFunc("GET /1.0/knowledge/gdrive/status", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, `{"configured":true,"connected":true,"pending":false,"account":"me@example.com"}`)
	})
	mux.HandleFunc("POST /1.0/knowledge/gdrive/connect", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		reply(w, `{"consent_url":"https://accounts.google.com/o/oauth2/auth?x=1"}`)
	})
	mux.HandleFunc("POST /1.0/knowledge/gdrive/resolve", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		if fd.body("POST /1.0/knowledge/gdrive/resolve")["url"] == "bad" {
			w.WriteHeader(http.StatusPreconditionFailed)
			_, _ = io.WriteString(w, `{"type":"error","error":"not connected to Google Drive: connect a Google account first","error_code":412}`)
			return
		}
		reply(w, `{"kind":"folder","archives":[
			{"id":"a1","name":"kb-export.tar.gz","size":10,"modified":"2026-11-19T18:27:18.763Z","md5":"aaa"},
			{"id":"b2","name":"kb-export.tar.gz","size":10,"modified":"2026-11-20T16:34:18.768Z","md5":"aaa"}]}`)
	})
	mux.HandleFunc("POST /1.0/knowledge/gdrive/import", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"type":"async","status":"Operation created","status_code":100,"operation":"/1.0/operations/op1"}`)
	})

	sock := filepath.Join(t.TempDir(), "unix.socket")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(mux)
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)
	return New(sock), fd
}

func (fd *fakeDaemon) body(route string) map[string]any {
	fd.mu.Lock()
	defer fd.mu.Unlock()
	return fd.bodies[route]
}

func TestGdriveStatusAndConnect(t *testing.T) {
	c, _ := newFakeDaemon(t)
	ctx := context.Background()

	st, err := c.GdriveStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Configured || !st.Connected || st.Account != "me@example.com" {
		t.Errorf("status = %+v", st)
	}
	u, err := c.GdriveConnect(ctx)
	if err != nil || u != "https://accounts.google.com/o/oauth2/auth?x=1" {
		t.Errorf("consent url = %q, %v", u, err)
	}
}

func TestGdriveResolveReturnsChecksums(t *testing.T) {
	c, fd := newFakeDaemon(t)

	res, err := c.GdriveResolve(context.Background(), "https://drive.google.com/drive/folders/f1")
	if err != nil {
		t.Fatal(err)
	}
	if got := fd.body("POST /1.0/knowledge/gdrive/resolve")["url"]; got != "https://drive.google.com/drive/folders/f1" {
		t.Errorf("sent url = %v", got)
	}
	if res.Kind != "folder" || len(res.Archives) != 2 {
		t.Fatalf("resolution = %+v", res)
	}
	if a := res.Archives[1]; a.ID != "b2" || a.MD5 != "aaa" || a.Modified != "2026-11-20T16:34:18.768Z" {
		t.Errorf("archive = %+v", a)
	}
}

func TestGdriveResolveReportsDaemonError(t *testing.T) {
	c, _ := newFakeDaemon(t)

	_, err := c.GdriveResolve(context.Background(), "bad")
	if err == nil || err.Error() != "ragd: not connected to Google Drive: connect a Google account first" {
		t.Errorf("err = %v", err)
	}
}

func TestGdriveImportSendsArchiveAndTarget(t *testing.T) {
	c, fd := newFakeDaemon(t)
	ctx := context.Background()
	archive := GdriveArchive{ID: "b2", Name: "kb-export.tar.gz"}

	op, err := c.GdriveImport(ctx, archive, "", false)
	if err != nil || op != "/1.0/operations/op1" {
		t.Fatalf("op = %q, %v", op, err)
	}
	body := fd.body("POST /1.0/knowledge/gdrive/import")
	if body["id"] != "b2" || body["name"] != "kb-export.tar.gz" || body["force"] != false {
		t.Errorf("body = %v", body)
	}
	if _, ok := body["target"]; ok {
		t.Error("an empty target must be left out so the daemon derives the name")
	}

	if _, err := c.GdriveImport(ctx, archive, "team-kb", true); err != nil {
		t.Fatal(err)
	}
	body = fd.body("POST /1.0/knowledge/gdrive/import")
	if body["target"] != "team-kb" || body["force"] != true {
		t.Errorf("body = %v", body)
	}
}
