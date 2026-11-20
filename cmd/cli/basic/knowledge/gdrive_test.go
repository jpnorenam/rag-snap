package knowledge

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
)

// fakeDrive records each request's query and answers files.list, files.get
// and media downloads the way the Drive API does.
type fakeDrive struct {
	mu      sync.Mutex
	queries map[string]url.Values // keyed by "list", "get", "media"
}

func newFakeDrive(t *testing.T) *fakeDrive {
	t.Helper()
	fd := &fakeDrive{queries: map[string]url.Values{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		kind := "get"
		switch {
		case r.URL.Path == "/files":
			kind = "list"
		case q.Get("alt") == "media":
			kind = "media"
		}
		fd.mu.Lock()
		fd.queries[kind] = q
		fd.mu.Unlock()

		switch kind {
		case "list":
			_, _ = io.WriteString(w, `{"files":[
				{"id":"a1","name":"kb-export.tar.gz","size":"10","modifiedTime":"2026-11-19T18:27:18.763Z","md5Checksum":"aaa","createdTime":"2026-11-19T18:27:20.000Z"},
				{"id":"b2","name":"kb-export.tar.gz","size":"10","modifiedTime":"2026-11-20T16:34:18.768Z"}]}`)
		case "get":
			_, _ = io.WriteString(w, `{"id":"a1","name":"kb-export.tar.gz","size":"10","modifiedTime":"2026-11-19T18:27:18.763Z","md5Checksum":"aaa"}`)
		case "media":
			_, _ = io.WriteString(w, "archive-bytes")
		}
	}))
	t.Cleanup(srv.Close)

	old := driveAPIBase
	driveAPIBase = srv.URL + "/files"
	t.Cleanup(func() { driveAPIBase = old })
	return fd
}

func (fd *fakeDrive) query(kind string) url.Values {
	fd.mu.Lock()
	defer fd.mu.Unlock()
	return fd.queries[kind]
}

func TestListDriveArchivesIncludesSharedDrivesAndChecksums(t *testing.T) {
	fd := newFakeDrive(t)

	archives, err := ListDriveArchives(context.Background(), "folder1", "tok")
	if err != nil {
		t.Fatal(err)
	}
	q := fd.query("list")
	if q.Get("supportsAllDrives") != "true" || q.Get("includeItemsFromAllDrives") != "true" {
		t.Errorf("listing params = %v, want supportsAllDrives and includeItemsFromAllDrives true", q)
	}
	for _, field := range []string{"md5Checksum", "createdTime", "modifiedTime"} {
		if !strings.Contains(q.Get("fields"), field) {
			t.Errorf("fields = %q, want %s", q.Get("fields"), field)
		}
	}

	if len(archives) != 2 {
		t.Fatalf("archives = %d, want both files with the same name", len(archives))
	}
	if archives[0].ID == archives[1].ID {
		t.Error("two files with one name share an ID")
	}
	if archives[0].MD5 != "aaa" || archives[1].MD5 != "" {
		t.Errorf("md5 = %q, %q; want aaa and empty (no checksum)", archives[0].MD5, archives[1].MD5)
	}
	if archives[1].Modified != "2026-11-20T16:34:18.768Z" || archives[0].Created != "2026-11-19T18:27:20.000Z" {
		t.Errorf("modified = %q, created = %q", archives[1].Modified, archives[0].Created)
	}
}

func TestGetDriveFileSupportsSharedDrives(t *testing.T) {
	fd := newFakeDrive(t)

	a, err := GetDriveFile(context.Background(), "a1", "tok")
	if err != nil {
		t.Fatal(err)
	}
	q := fd.query("get")
	if q.Get("supportsAllDrives") != "true" {
		t.Errorf("get params = %v, want supportsAllDrives=true", q)
	}
	if q.Has("includeItemsFromAllDrives") {
		t.Error("files.get must not send includeItemsFromAllDrives (listing only)")
	}
	if !strings.Contains(q.Get("fields"), "md5Checksum") || a.MD5 != "aaa" {
		t.Errorf("fields = %q, md5 = %q; want md5Checksum requested and returned", q.Get("fields"), a.MD5)
	}
}

func TestDownloadDriveArchiveSupportsSharedDrives(t *testing.T) {
	fd := newFakeDrive(t)

	path, cleanup, err := DownloadDriveArchive(context.Background(), DriveArchive{ID: "a1", Name: "kb-export.tar.gz"}, "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if q := fd.query("media"); q.Get("supportsAllDrives") != "true" {
		t.Errorf("download params = %v, want supportsAllDrives=true", q)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "archive-bytes" {
		t.Errorf("downloaded %q, %v", b, err)
	}
}
