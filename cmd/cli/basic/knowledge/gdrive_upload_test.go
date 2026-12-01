package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeUpload is a Drive resumable-upload endpoint. failChunk makes the PUT of
// the chunk starting at that offset fail once with failStatus (0 means drop
// the connection); folderMissing answers the session POST with 404.
type fakeUpload struct {
	mu            sync.Mutex
	received      bytes.Buffer
	meta          map[string]any
	failChunk     int64
	failStatus    int
	failed        bool
	folderMissing bool
	chunks        int
	queries       int
	// stall answers every chunk 308 without taking it.
	stall bool
	// staleToken is answered 401 on chunk PUTs.
	staleToken string
	// delay slows every chunk, for tests that act mid-upload.
	delay time.Duration
}

func (u *fakeUpload) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /upload", func(w http.ResponseWriter, r *http.Request) {
		if auth := r.Header.Get("Authorization"); (auth != "Bearer tok" && auth != "Bearer "+u.staleToken) || r.URL.Query().Get("uploadType") != "resumable" {
			t.Errorf("session request: auth %q, query %q", r.Header.Get("Authorization"), r.URL.RawQuery)
		}
		if u.folderMissing {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"File not found: folder123."}}`))
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&u.meta)
		w.Header().Set("Location", "http://"+r.Host+"/session")
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("PUT /session", func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		defer u.mu.Unlock()
		cr := r.Header.Get("Content-Range")
		var total int64
		if strings.HasPrefix(cr, "bytes */") {
			u.queries++
			_, _ = fmt.Sscanf(cr, "bytes */%d", &total)
		} else {
			if u.delay > 0 {
				u.mu.Unlock()
				time.Sleep(u.delay)
				u.mu.Lock()
			}
			if u.stall {
				w.WriteHeader(http.StatusPermanentRedirect)
				return
			}
			if u.staleToken != "" && r.Header.Get("Authorization") == "Bearer "+u.staleToken {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"message":"Invalid Credentials"}}`))
				return
			}
			var start, end int64
			if _, err := fmt.Sscanf(cr, "bytes %d-%d/%d", &start, &end, &total); err != nil {
				t.Errorf("bad Content-Range %q", cr)
			}
			if start == u.failChunk && !u.failed {
				u.failed = true
				if u.failStatus == 0 {
					hj, _ := w.(http.Hijacker)
					conn, _, _ := hj.Hijack()
					_ = conn.Close()
					return
				}
				w.WriteHeader(u.failStatus)
				_, _ = w.Write([]byte(`{"error":{"message":"injected"}}`))
				return
			}
			u.chunks++
			data, _ := io.ReadAll(r.Body)
			if start == int64(u.received.Len()) {
				u.received.Write(data)
			}
		}
		if int64(u.received.Len()) == total {
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, `{"id":"file1","name":%q,"size":"%d","webViewLink":"https://drive/file1"}`, u.meta["name"], total)
			return
		}
		if n := u.received.Len(); n > 0 {
			w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", n-1))
		}
		w.WriteHeader(http.StatusPermanentRedirect)
	})
	return mux
}

func uploadFixture(t *testing.T, u *fakeUpload, size int) (path string, want []byte) {
	t.Helper()
	srv := httptest.NewServer(u.handler(t))
	t.Cleanup(srv.Close)
	oldBase, oldChunk, oldBackoff := driveUploadBase, driveUploadChunk, driveUploadBackoff
	driveUploadBase, driveUploadChunk = srv.URL+"/upload", 1024
	driveUploadBackoff = func(int) time.Duration { return time.Millisecond }
	t.Cleanup(func() { driveUploadBase, driveUploadChunk, driveUploadBackoff = oldBase, oldChunk, oldBackoff })

	want = make([]byte, size)
	for i := range want {
		want[i] = byte(i % 251)
	}
	path = filepath.Join(t.TempDir(), "docs-export.tar.gz")
	if err := os.WriteFile(path, want, 0o600); err != nil {
		t.Fatal(err)
	}
	return path, want
}

func TestUploadDriveArchive(t *testing.T) {
	u := &fakeUpload{failChunk: -1}
	path, want := uploadFixture(t, u, 3000)
	var last [2]int64
	up, err := UploadDriveArchive(context.Background(), "folder123", "docs-export.tar.gz", path, StaticToken("tok"), func(done, total int64) {
		if done < last[0] {
			t.Errorf("progress went back from %d to %d", last[0], done)
		}
		last = [2]int64{done, total}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(u.received.Bytes(), want) {
		t.Errorf("received %d bytes, want the file's %d", u.received.Len(), len(want))
	}
	if up.ID != "file1" || up.Name != "docs-export.tar.gz" || up.Size != 3000 || up.WebLink == "" {
		t.Errorf("upload = %+v", up)
	}
	parents, _ := u.meta["parents"].([]any)
	if len(parents) != 1 || parents[0] != "folder123" || u.meta["mimeType"] != "application/gzip" {
		t.Errorf("file metadata = %v", u.meta)
	}
	if u.chunks != 3 || last != [2]int64{3000, 3000} {
		t.Errorf("%d chunks, last progress %v; want 3 and [3000 3000]", u.chunks, last)
	}
}

// A chunk that fails (5xx, or a dropped connection) resumes from what the
// session holds instead of starting over.
func TestUploadDriveArchiveResumes(t *testing.T) {
	for name, status := range map[string]int{"503": http.StatusServiceUnavailable, "dropped": 0} {
		t.Run(name, func(t *testing.T) {
			u := &fakeUpload{failChunk: 1024, failStatus: status}
			path, want := uploadFixture(t, u, 3000)
			if _, err := UploadDriveArchive(context.Background(), "folder123", "docs-export.tar.gz", path, StaticToken("tok"), nil); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(u.received.Bytes(), want) {
				t.Errorf("received %d bytes, want %d", u.received.Len(), len(want))
			}
			if u.queries != 1 || u.chunks != 3 {
				t.Errorf("%d status queries, %d chunks accepted; want 1 and 3 (no restart)", u.queries, u.chunks)
			}
		})
	}
}

func TestUploadDriveArchiveStops(t *testing.T) {
	u := &fakeUpload{failChunk: 1024, failStatus: http.StatusForbidden}
	path, _ := uploadFixture(t, u, 3000)
	if _, err := UploadDriveArchive(context.Background(), "folder123", "x", path, StaticToken("tok"), nil); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("a 403 chunk: err = %v, want it to end the upload", err)
	}
	if u.queries != 0 {
		t.Errorf("a 4xx was retried (%d status queries)", u.queries)
	}

	missing := &fakeUpload{folderMissing: true}
	path, _ = uploadFixture(t, missing, 10)
	_, err := UploadDriveArchive(context.Background(), "folder123", "x", path, StaticToken("tok"), nil)
	if !errors.Is(err, ErrDriveFolderNotFound) || !strings.Contains(err.Error(), "File not found") {
		t.Errorf("missing folder: err = %v", err)
	}
}

func TestReceivedUpTo(t *testing.T) {
	for header, want := range map[string]int64{"": 0, "bytes=0-1023": 1024, "bytes=0-0": 1, "junk": 0} {
		if got := receivedUpTo(header); got != want {
			t.Errorf("receivedUpTo(%q) = %d, want %d", header, got, want)
		}
	}
}

// A session that keeps answering 308 without taking any bytes gives up after
// the retries instead of resending forever.
func TestUploadDriveArchiveStalls(t *testing.T) {
	u := &fakeUpload{failChunk: -1, stall: true}
	path, _ := uploadFixture(t, u, 3000)
	_, err := UploadDriveArchive(context.Background(), "folder123", "x", path, StaticToken("tok"), nil)
	if err == nil || !strings.Contains(err.Error(), "giving up") {
		t.Errorf("a stalled session: err = %v", err)
	}
}

// A token that expires mid-upload (401) is replaced by asking the source
// again; the upload carries on.
func TestUploadDriveArchiveRefreshesToken(t *testing.T) {
	u := &fakeUpload{failChunk: -1, staleToken: "old"}
	path, want := uploadFixture(t, u, 3000)
	calls := 0
	source := func(context.Context) (string, error) {
		calls++
		if calls <= 2 { // the session and the first chunk use the old token
			return "old", nil
		}
		return "tok", nil
	}
	if _, err := UploadDriveArchive(context.Background(), "folder123", "x", path, source, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(u.received.Bytes(), want) {
		t.Errorf("received %d bytes, want %d", u.received.Len(), len(want))
	}
}
