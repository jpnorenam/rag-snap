package processing

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeGiteaTree serves a branch and a recursive tree split over pages, the
// way Gitea does: "truncated" stays true until the last page.
func fakeGiteaTree(t *testing.T, pages [][]string, treeRequests *atomic.Int32) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/repos/o/r/branches/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"commit":{"id":"abc123"}}`)
	})
	mux.HandleFunc("/api/v1/repos/o/r/git/trees/abc123", func(w http.ResponseWriter, r *http.Request) {
		treeRequests.Add(1)
		page := 1
		if p := r.URL.Query().Get("page"); p != "" {
			if _, err := fmt.Sscan(p, &page); err != nil {
				t.Errorf("bad page %q", p)
			}
		}
		var items []string
		if page <= len(pages) {
			for _, path := range pages[page-1] {
				items = append(items, fmt.Sprintf(`{"path":%q,"type":"blob","sha":"s-%s"}`, path, path))
			}
		}
		_, _ = fmt.Fprintf(w, `{"sha":"abc123","tree":[%s],"truncated":%t,"page":%d}`,
			strings.Join(items, ","), page < len(pages), page)
	})
	return httptest.NewServer(mux)
}

func TestListGiteaRepoFilesReadsEveryTreePage(t *testing.T) {
	var requests atomic.Int32
	srv := fakeGiteaTree(t, [][]string{
		{"api/a.py", "api/b.py"},
		{"cinder/c.py", "README.rst"},
		{"doc/source/index.rst", "doc/source/install.rst", "doc/logo.png"},
	}, &requests)
	defer srv.Close()

	listing, err := ListGiteaRepoFiles(srv.URL, "o", "r", "stable/2026.1", "doc", []string{".rst"}, "")
	if err != nil {
		t.Fatal(err)
	}
	paths := make([]string, 0, len(listing.Entries))
	for _, e := range listing.Entries {
		paths = append(paths, e.Path)
	}
	if got, want := strings.Join(paths, ","), "doc/source/index.rst,doc/source/install.rst"; got != want {
		t.Errorf("paths = %s, want %s", got, want)
	}
	if listing.Truncated {
		t.Error("Truncated = true after reading every page")
	}
	if n := requests.Load(); n != 3 {
		t.Errorf("tree requests = %d, want 3", n)
	}
}

func TestListGiteaRepoFilesSinglePage(t *testing.T) {
	var requests atomic.Int32
	srv := fakeGiteaTree(t, [][]string{{"README.md", "docs/x.md"}}, &requests)
	defer srv.Close()

	listing, err := ListGiteaRepoFiles(srv.URL, "o", "r", "main", "", []string{".md"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Entries) != 2 || listing.Truncated {
		t.Errorf("entries = %d, truncated = %t; want 2, false", len(listing.Entries), listing.Truncated)
	}
	if n := requests.Load(); n != 1 {
		t.Errorf("tree requests = %d, want 1", n)
	}
}
