package knowledge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestSearchHitsReportTheSearchedBase checks a hit is attributed to the base
// that was searched, not to the generation OpenSearch reports in _index:
// generation names are not base names and change on every rebuild.
func TestSearchHitsReportTheSearchedBase(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_alias/"+aliasPattern { // the legacy-base check
			_, _ = w.Write([]byte(`{"rag-snap-gen-openstack-upstream-1763496000000":{"aliases":{"` + FullIndexName("openstack-upstream") + `":{}}}}`))
			return
		}
		paths = append(paths, r.URL.Path)
		_, _ = w.Write([]byte(`{"hits":{"hits":[{"_index":"rag-snap-gen-openstack-upstream-1763496000000","_score":2.5,
			"_source":{"content":"c","source_id":"s1","created_at":"2026-11-18 12:00:00"}}]}}`))
	}))
	t.Cleanup(srv.Close)

	t.Setenv(envOpenSearchUsername, "user")
	t.Setenv(envOpenSearchPassword, "pass")
	c, err := newClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	base := FullIndexName("openstack-upstream")
	hits, err := c.search(context.Background(), []string{base}, "q", "q", "model", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || !strings.HasPrefix(paths[0], "/"+base+"/_search") {
		t.Fatalf("searched %v, want the alias %s", paths, base)
	}
	if len(hits) != 1 {
		t.Fatalf("got %d hits, want 1", len(hits))
	}
	if hits[0].Index != base {
		t.Errorf("hit index = %q, want %q", hits[0].Index, base)
	}
	if name, err := KnowledgeBaseNameFromIndex(hits[0].Index); err != nil || name != "openstack-upstream" {
		t.Errorf("base name = %q, %v; want openstack-upstream", name, err)
	}
	if hits[0].Label != LabelUpstream {
		t.Errorf("label = %q, want %q (inferred from the base name)", hits[0].Label, LabelUpstream)
	}
}
