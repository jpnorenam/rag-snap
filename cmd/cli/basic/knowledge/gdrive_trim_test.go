package knowledge

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeOwnFiles is a Drive files endpoint holding n uploads of one archive,
// newest first, as the publish connection sees them. failTrash names an id
// whose trash request fails.
type fakeOwnFiles struct {
	mu        sync.Mutex
	ids       []string
	trashed   []string
	failTrash string
	query     string
}

func (f *fakeOwnFiles) serve(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/files":
			f.query = r.URL.Query().Get("q")
			if r.URL.Query().Get("orderBy") != "createdTime desc" {
				t.Errorf("listing order %q", r.URL.Query().Get("orderBy"))
			}
			parts := make([]string, 0, len(f.ids))
			for i, id := range f.ids {
				parts = append(parts, fmt.Sprintf(`{"id":%q,"createdTime":"2026-12-0%dT10:00:00Z"}`, id, 9-i))
			}
			_, _ = fmt.Fprintf(w, `{"files":[%s]}`, strings.Join(parts, ","))
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/files/"):
			id := strings.TrimPrefix(r.URL.Path, "/files/")
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"trashed":true}` {
				t.Errorf("trash body %s", body)
			}
			if id == f.failTrash {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":{"message":"insufficient permissions"}}`))
				return
			}
			f.trashed = append(f.trashed, id)
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	old := driveAPIBase
	driveAPIBase = srv.URL + "/files"
	t.Cleanup(func() { driveAPIBase = old })
}

func TestTrimOwnUploads(t *testing.T) {
	for _, tc := range []struct {
		uploads     int // including the one just made
		wantTrashed []string
	}{
		{1, nil},
		{2, nil},
		{3, []string{"u2"}},
		{5, []string{"u2", "u3", "u4"}},
	} {
		t.Run(fmt.Sprintf("%d uploads", tc.uploads), func(t *testing.T) {
			f := &fakeOwnFiles{}
			for i := 0; i < tc.uploads; i++ {
				f.ids = append(f.ids, fmt.Sprintf("u%d", i))
			}
			f.serve(t)
			removed, warnings := trimOwnUploads(context.Background(), "folder123", "docs-export.tar.gz", "tok")
			if removed != len(tc.wantTrashed) || len(warnings) != 0 || fmt.Sprint(f.trashed) != fmt.Sprint(tc.wantTrashed) {
				t.Errorf("removed %d, trashed %v, warnings %v; want %v", removed, f.trashed, warnings, tc.wantTrashed)
			}
			if !strings.Contains(f.query, "'folder123' in parents") || !strings.Contains(f.query, "name = 'docs-export.tar.gz'") ||
				!strings.Contains(f.query, "trashed = false") {
				t.Errorf("query %q", f.query)
			}
		})
	}
}

// A file that cannot be trashed is a warning; the others are still trashed.
func TestTrimOwnUploadsTrashFailure(t *testing.T) {
	f := &fakeOwnFiles{ids: []string{"u0", "u1", "u2", "u3"}, failTrash: "u2"}
	f.serve(t)
	removed, warnings := trimOwnUploads(context.Background(), "folder123", "docs-export.tar.gz", "tok")
	if removed != 1 || fmt.Sprint(f.trashed) != "[u3]" || len(warnings) != 1 || !strings.Contains(warnings[0], "insufficient permissions") {
		t.Errorf("removed %d, trashed %v, warnings %v", removed, f.trashed, warnings)
	}
}

func TestDriveQueryEscape(t *testing.T) {
	if got := driveQueryEscape(`o'brien\x`); got != `o\'brien\\x` {
		t.Errorf("escaped %q", got)
	}
}
