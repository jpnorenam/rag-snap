//go:build integration

// Integration tests run against a real OpenSearch. They are excluded from
// `make test`; run them explicitly:
//
//	OPENSEARCH_URL=https://127.0.0.1:9200 OPENSEARCH_USERNAME=admin OPENSEARCH_PASSWORD=... \
//	  go test -tags integration ./cmd/cli/basic/knowledge/ -run Integration -v
//
// They create and delete their own bases named "itest-*", and install the
// current index template, exactly as `knowledge init` does.
package knowledge

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	opensearchapi "github.com/opensearch-project/opensearch-go/v4/opensearchapi"
)

func integrationClient(t *testing.T) *OpenSearchClient {
	t.Helper()
	url := os.Getenv("OPENSEARCH_URL")
	if url == "" {
		t.Skip("OPENSEARCH_URL not set")
	}
	c, err := newClient(url)
	if err != nil {
		t.Fatalf("connecting to OpenSearch: %v", err)
	}
	return c
}

// rawRequest sends a request and returns the HTTP status.
func rawRequest(t *testing.T, c *OpenSearchClient, method, path, body string) int {
	t.Helper()
	var reader *bytes.Reader
	if body != "" {
		reader = bytes.NewReader([]byte(body))
	}
	var req *http.Request
	var err error
	if reader != nil {
		req, err = c.newAuthenticatedRequest(method, path, reader)
	} else {
		req, err = c.newAuthenticatedRequest(method, path, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(context.Background()))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func TestIntegrationGenerationLayout(t *testing.T) {
	c := integrationClient(t)
	ctx := context.Background()
	kb := fmt.Sprintf("itest-%d", time.Now().UnixNano())
	alias := FullIndexName(kb)
	orphan := GenerationName(kb+"-orphan", time.Now())
	t.Cleanup(func() {
		_ = c.DeleteIndex(ctx, alias)
		_ = c.DeleteIndex(ctx, orphan)
	})

	// Template targets generations only.
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatalf("installing template: %v", err)
	}
	tmpl, err := c.getIndexTemplate(ctx)
	if err != nil || tmpl == nil || len(tmpl.IndexTemplates) == 0 {
		t.Fatalf("reading template: %v", err)
	}
	if got := tmpl.IndexTemplates[0].IndexTemplate.IndexPatterns; len(got) != 1 || got[0] != generationPattern {
		t.Fatalf("template patterns = %v, want [%s]", got, generationPattern)
	}

	// Creating a base makes an alias over one generation; creating it again is a no-op.
	for i := 0; i < 2; i++ {
		if err := c.getOrCreateIndex(ctx, alias); err != nil {
			t.Fatalf("create #%d: %v", i+1, err)
		}
	}
	aliases, err := c.resolveAliases(ctx, alias)
	if err != nil {
		t.Fatal(err)
	}
	gens := aliases[alias]
	if len(gens) != 1 || !strings.HasPrefix(gens[0], generationPrefix) {
		t.Fatalf("alias %s points at %v, want one generation", alias, gens)
	}

	// The template applied to the generation (knn enabled).
	if code := rawRequest(t, c, http.MethodGet, "/"+gens[0]+"/_settings/index.knn", ""); code != http.StatusOK {
		t.Fatalf("reading generation settings: HTTP %d", code)
	}

	// Writes and label reads/writes go through the alias.
	if code := rawRequest(t, c, http.MethodPut, "/"+alias+"/_doc/1?refresh=true",
		`{"content":"hello","source_id":"s1","created_at":"2026-11-18 12:00:00"}`); code != http.StatusCreated {
		t.Fatalf("writing through alias: HTTP %d", code)
	}
	if n, err := c.CountDocuments(ctx, alias); err != nil || n != 1 {
		t.Fatalf("count through alias = %d, %v; want 1", n, err)
	}
	if err := c.SetDefaultLabel(ctx, alias, "upstream"); err != nil {
		t.Fatalf("set label: %v", err)
	}
	if label, stored, err := c.GetDefaultLabel(ctx, alias); err != nil || !stored || label != "upstream" {
		t.Fatalf("get label = %q, %v, %v; want upstream, true", label, stored, err)
	}

	// A generation with no alias (being built, or orphaned) is not listed.
	resp, err := c.client.Client.Do(ctx, opensearchapi.IndicesCreateReq{Index: orphan}, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	list, err := c.ListIndexes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, row := range list {
		if row.Name == alias {
			found++
			if row.Generation != gens[0] || row.Legacy {
				t.Fatalf("listing row for %s = %+v", alias, row)
			}
		}
		if row.Name == orphan || row.Generation == orphan {
			t.Fatalf("unaliased generation %s was listed", orphan)
		}
	}
	if found != 1 {
		t.Fatalf("base %s listed %d times, want 1", alias, found)
	}

	// Deleting the base removes its generation and alias.
	if err := c.DeleteIndex(ctx, alias); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if code := rawRequest(t, c, http.MethodHead, "/"+gens[0], ""); code != http.StatusNotFound {
		t.Fatalf("generation still exists after delete: HTTP %d", code)
	}
	if code := rawRequest(t, c, http.MethodHead, "/_alias/"+alias, ""); code != http.StatusNotFound {
		t.Fatalf("alias still exists after delete: HTTP %d", code)
	}
}
