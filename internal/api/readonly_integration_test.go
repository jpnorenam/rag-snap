//go:build integration

// Run against a real OpenSearch:
//
//	OPENSEARCH_URL=https://127.0.0.1:9200 OPENSEARCH_USERNAME=admin OPENSEARCH_PASSWORD=... \
//	  go test -tags integration ./internal/api/ -run Integration -v
package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

// TestIntegrationReadOnlyRefusals marks a base read-only by setting its
// generation _meta directly, then checks every mutating endpoint answers 409
// naming the base, before any operation starts, and that reads still work.
func TestIntegrationReadOnlyRefusals(t *testing.T) {
	osURL := os.Getenv("OPENSEARCH_URL")
	if osURL == "" {
		t.Skip("OPENSEARCH_URL not set")
	}
	ctx := context.Background()
	c, err := knowledge.NewClient(osURL)
	if err != nil {
		t.Fatal(err)
	}
	kb := fmt.Sprintf("itest-api-ro-%d", time.Now().UnixNano())
	index := knowledge.FullIndexName(kb)
	if err := c.CreateIndex(ctx, index); err != nil {
		t.Fatal(err)
	}
	gen, err := c.ResolveGeneration(ctx, index)
	if err != nil || gen == "" {
		t.Fatalf("resolving generation: %q, %v", gen, err)
	}
	t.Cleanup(func() { _ = c.DeleteIndex(ctx, gen) })

	// Mark read-only the way a test may: set _meta directly.
	req, _ := http.NewRequest(http.MethodPut, osURL+"/"+gen+"/_mapping", strings.NewReader(`{"_meta":{"read_only":true}}`))
	req.SetBasicAuth(os.Getenv("OPENSEARCH_USERNAME"), os.Getenv("OPENSEARCH_PASSWORD"))
	req.Header.Set("Content-Type", "application/json")
	resp, err := insecureHTTP().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("setting _meta: HTTP %d", resp.StatusCode)
	}

	sock, _ := startTestServer(t, map[string]string{backendOpenSearch: osURL})
	client := dialSocket(sock)
	base := "http://unix/1.0/knowledge/" + kb

	cases := []struct {
		name, method, url, body string
	}{
		{"ingest", http.MethodPost, base + "/sources", `{"source_id":"s","url":"https://example.com/"}`},
		{"forget", http.MethodDelete, base + "/sources/s", ""},
		{"set label", http.MethodPatch, base, `{"default_label":"upstream"}`},
		{"delete", http.MethodDelete, base, ""},
		{"import", http.MethodPost, "http://unix/1.0/knowledge/import", fmt.Sprintf(`{"name":%q,"input_dir":"/nonexistent","force":true}`, kb)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var body io.Reader
			if tc.body != "" {
				body = bytes.NewReader([]byte(tc.body))
			}
			req, _ := http.NewRequest(tc.method, tc.url, body)
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var env struct {
				Type      string `json:"type"`
				ErrorCode int    `json:"error_code"`
				Error     string `json:"error"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&env)
			if resp.StatusCode != http.StatusConflict || env.Type != "error" {
				t.Fatalf("status %d type %q (%s), want a 409 error", resp.StatusCode, env.Type, env.Error)
			}
			want := (&knowledge.ReadOnlyError{KB: kb}).Error()
			if env.Error != want {
				t.Errorf("error = %q, want %q", env.Error, want)
			}
		})
	}

	// Reads still work.
	resp, err = client.Get(base)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET %s: HTTP %d, want 200", base, resp.StatusCode)
	}
	if exists, _ := c.IndexExists(ctx, gen); !exists {
		t.Error("the read-only base was deleted")
	}
}

// insecureHTTP talks to the test cluster's self-signed endpoint.
func insecureHTTP() *http.Client {
	return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} //nolint:gosec // test cluster
}
